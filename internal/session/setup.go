package session

import (
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/ficaa1/micko/internal/argo"
	"github.com/ficaa1/micko/internal/config"
	"github.com/ficaa1/micko/internal/core"
	"github.com/ficaa1/micko/internal/kube"
	"github.com/ficaa1/micko/internal/ui/profiles"
)

// probeName is the profile name a draft is validated under before it has one.
const probeName = "new"

// KubeContexts lists the kubeconfig's contexts for the setup wizard.
func (c *Connector) KubeContexts(ctx context.Context) ([]string, string, error) {
	return kube.Contexts(ctx, c.kubectl)
}

// ArgoServers lists the Argo Server services in kubeContext.
func (c *Connector) ArgoServers(ctx context.Context, kubeContext string) ([]profiles.Server, error) {
	found, err := kube.ArgoServers(ctx, c.kubectl, kubeContext)
	servers := make([]profiles.Server, len(found))
	for i, s := range found {
		servers[i] = profiles.Server{Namespace: s.Namespace, Name: s.Name, Port: s.Port}
	}
	return servers, err
}

// Namespaces lists kubeContext's namespaces.
func (c *Connector) Namespaces(ctx context.Context, kubeContext string) ([]string, error) {
	return kube.Namespaces(ctx, c.kubectl, kubeContext)
}

// Probe forwards to the draft's server and lists one workflow, first over
// HTTPS and then, if the server speaks plain HTTP, over HTTP.
func (c *Connector) Probe(ctx context.Context, d profiles.Draft) profiles.Check {
	if d.TokenEnv != "" && os.Getenv(d.TokenEnv) == "" {
		return profiles.Check{Outcome: profiles.NeedsToken, Draft: d, Detail: "$" + d.TokenEnv + " is not set in micko's environment"}
	}
	cfg, err := draftConfig(d)
	if err != nil {
		return profiles.Check{Outcome: profiles.Failed, Draft: d, Detail: err.Error()}
	}
	endpoint, closeForward, err := c.forward(ctx, cfg)
	if err != nil {
		return profiles.Check{Outcome: profiles.Failed, Draft: d, Detail: err.Error()}
	}
	defer closeForward()

	err = c.listOne(ctx, cfg, endpoint)
	if err != nil && !d.HTTP && strings.Contains(err.Error(), "HTTP response to HTTPS client") {
		d.HTTP = true
		if cfg, err = draftConfig(d); err == nil {
			err = c.listOne(ctx, cfg, endpoint)
		}
	}
	var apiErr *core.APIError
	errors.As(err, &apiErr)
	switch {
	case err == nil:
		return profiles.Check{Outcome: profiles.Reachable, Draft: d}
	case apiErr != nil && apiErr.Kind == core.ErrUnauthenticated:
		detail := ""
		if d.AuthMode == "kube" {
			detail = apiErr.Message
		} else if d.AuthMode == "token" {
			detail = "the server rejected the token from " + tokenFrom(d)
		}
		return profiles.Check{Outcome: profiles.NeedsToken, Draft: d, Detail: detail}
	case untrusted(err):
		detail := "the certificate is signed by an unknown authority"
		var host x509.HostnameError
		if errors.As(err, &host) {
			detail = "the certificate does not name the forwarded address"
		}
		return profiles.Check{Outcome: profiles.Untrusted, Draft: d, Detail: detail}
	case apiErr != nil && apiErr.Kind == core.ErrForbidden:
		return profiles.Check{Outcome: profiles.Failed, Draft: d,
			Detail: "the server refused to list workflows in " + d.Namespace + ": " + apiErr.Message}
	default:
		return profiles.Check{Outcome: profiles.Failed, Draft: d, Detail: err.Error()}
	}
}

// Save appends the draft to the config file under name and re-reads the file,
// so the new profile can be connected to at once.
func (c *Connector) Save(name string, d profiles.Draft) ([]profiles.Item, error) {
	if c.path == "" {
		return nil, fmt.Errorf("no config path: set --config or $XDG_CONFIG_HOME")
	}
	if err := config.AddProfile(c.path, name, draftProfile(d)); err != nil {
		return nil, err
	}
	items, _, err := c.reloadProfiles()
	return items, err
}

// LoadProfile reads one named profile from the config file as it is now, so
// a save built on it keeps changes made to the file outside micko.
func (c *Connector) LoadProfile(name string) (config.Profile, error) {
	if c.path == "" {
		c.mu.Lock()
		defer c.mu.Unlock()
		return config.LoadProfile(c.data, name)
	}
	data, err := os.ReadFile(c.path)
	if err != nil {
		return config.Profile{}, fmt.Errorf("read config: %w", err)
	}
	return config.LoadProfile(data, name)
}

func (c *Connector) SaveProfile(oldName, newName string, p config.Profile) ([]profiles.Item, string, error) {
	if s := strings.TrimSpace(p.Skin); s != "" {
		if err := config.CheckSkin("skin", s, c.opts.Skins); err != nil {
			return nil, "", err
		}
	}
	if err := config.SaveProfile(c.path, oldName, newName, p); err != nil {
		return nil, "", err
	}
	return c.reloadProfiles()
}

func (c *Connector) DeleteProfile(name string) ([]profiles.Item, string, error) {
	if err := config.DeleteProfile(c.path, name); err != nil {
		return nil, "", err
	}
	return c.reloadProfiles()
}

func (c *Connector) SetDefaultProfile(name string) (string, error) {
	if err := config.SetCurrentProfile(c.path, name); err != nil {
		return "", err
	}
	_, current, err := c.reloadProfiles()
	return current, err
}

func (c *Connector) LoadSettings() (config.GlobalSettings, []string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	s, err := config.LoadGlobalSettings(c.data)
	var names []string
	for _, it := range c.items {
		names = append(names, it.Name)
	}
	return s, names, err
}

func (c *Connector) UpdateSettings(s config.GlobalSettings) (profiles.SettingsSnapshot, error) {
	if err := config.UpdateGlobalSettings(c.path, s, c.opts.Skins); err != nil {
		return profiles.SettingsSnapshot{}, err
	}
	if _, _, err := c.reloadProfiles(); err != nil {
		return profiles.SettingsSnapshot{}, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	var f config.File
	if err := yaml.Unmarshal(c.data, &f); err != nil {
		return profiles.SettingsSnapshot{}, err
	}
	interval := c.opts.RefreshInterval
	if interval == 0 {
		interval = config.DefaultRefreshInterval
		if f.RefreshIntervalRaw != "" {
			var err error
			interval, err = time.ParseDuration(f.RefreshIntervalRaw)
			if err != nil {
				return profiles.SettingsSnapshot{}, err
			}
		}
	}
	return profiles.SettingsSnapshot{CurrentProfile: f.CurrentProfile, Interval: interval,
		Skin: c.Skin(), Mascot: c.Mascot(), MascotOverridden: c.opts.MascotSet || c.opts.Mascot != config.MascotOff,
		Notify: c.Notify(), Journal: c.JournalEnabled(),
		RedactValues: c.opts.RedactValues || f.RedactValues}, nil
}

// Skins lists the palette names available to profile editors.
func (c *Connector) Skins() []string {
	return append([]string(nil), c.opts.Skins...)
}

func (c *Connector) reloadProfiles() ([]profiles.Item, string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	data, err := os.ReadFile(c.path)
	if err != nil {
		return nil, "", fmt.Errorf("read config: %w", err)
	}
	summaries, current, err := config.ListProfiles(data)
	if err != nil {
		return nil, "", err
	}
	items := make([]profiles.Item, len(summaries))
	for i, s := range summaries {
		items[i] = profiles.Item{Name: s.Name, Server: s.Server, Namespace: s.Namespace}
	}
	c.data, c.items, c.current, c.listErr = data, items, current, ""
	return items, current, nil
}

func (c *Connector) listOne(ctx context.Context, cfg config.Config, endpoint string) error {
	opts := c.clientOptions(cfg)
	opts.Server = forwardEndpoint(cfg.Server, endpoint)
	client, err := argo.NewClient(opts)
	if err != nil {
		return err
	}
	_, err = client.List(ctx, core.Query{Namespace: cfg.Namespace, Limit: 1})
	return err
}

// untrusted reports a certificate the client could not verify.
func untrusted(err error) bool {
	var authority x509.UnknownAuthorityError
	var invalid x509.CertificateInvalidError
	var host x509.HostnameError
	return errors.As(err, &authority) || errors.As(err, &invalid) || errors.As(err, &host)
}

func tokenFrom(d profiles.Draft) string {
	if d.TokenFile != "" {
		return d.TokenFile
	}
	return "$" + d.TokenEnv
}

// draftProfile is the profile a draft is saved as.
func draftProfile(d profiles.Draft) config.Profile {
	scheme := "https"
	if d.HTTP {
		scheme = "http"
	}
	p := config.Profile{
		KubeContext:           d.Context,
		AuthMode:              d.AuthMode,
		WebURL:                d.WebURL,
		Service:               d.Server.Name,
		RemotePort:            d.Server.Port,
		Server:                (&url.URL{Scheme: scheme, Host: "127.0.0.1:" + strconv.Itoa(d.Server.Port)}).String(),
		Namespace:             d.Namespace,
		TokenEnv:              d.TokenEnv,
		TokenFile:             d.TokenFile,
		CAFile:                d.CAFile,
		InsecureSkipTLSVerify: d.Insecure,
	}
	if d.Server.Namespace != d.Namespace {
		p.ServiceNamespace = d.Server.Namespace
	}
	return p
}

// draftConfig validates a draft the way a saved profile is validated.
func draftConfig(d profiles.Draft) (config.Config, error) {
	data, err := yaml.Marshal(config.File{Profiles: map[string]config.Profile{probeName: draftProfile(d)}})
	if err != nil {
		return config.Config{}, err
	}
	return config.Load(data, config.Options{Profile: probeName})
}
