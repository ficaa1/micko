// Package session builds a live connection to one Argo server from one named
// profile: the config merge, the owned port-forward, and the HTTP client on
// top of it.
//
// It exists because a profile is chosen more than once. The picker switches
// profile while the program runs, and every switch has to build the same
// things startup built. The root model must not know what a kubectl
// port-forward is, so it holds the Connector defined here behind the narrow
// app.Connector interface and asks it for a connection by name.
package session

import (
	"context"
	"fmt"
	"io"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ficaa1/micko/internal/app"
	"github.com/ficaa1/micko/internal/argo"
	"github.com/ficaa1/micko/internal/auth"
	"github.com/ficaa1/micko/internal/buildinfo"
	"github.com/ficaa1/micko/internal/config"
	"github.com/ficaa1/micko/internal/diagnostics"
	"github.com/ficaa1/micko/internal/kube"
	"github.com/ficaa1/micko/internal/portforward"
	"github.com/ficaa1/micko/internal/ui/profiles"
)

// readyTimeout bounds the wait for a port-forward to announce its local port.
// Past it the profile is reported as unreachable rather than hanging the
// picker, because the reader has another profile they could choose instead.
const readyTimeout = 30 * time.Second

// Options is the command-line layer. Every field is applied on top of whatever
// profile is chosen, so they keep their meaning across a switch.
type Options struct {
	ConfigPath            string
	Server                string
	Namespace             string
	AuthMode              string
	TokenFile             string
	CAFile                string
	RefreshInterval       time.Duration
	InsecureSkipTLSVerify bool
	Debug                 bool
	// Skin is the --skin flag, which outranks every skin in the file.
	Skin string
	// MascotSet distinguishes an explicit --mascot=false from an omitted flag.
	Mascot    config.Mascot
	MascotSet bool
	// Skins is the set of valid skin names. Every skin the file names is
	// checked against it when the file is read.
	Skins []string
	// RedactValues is the --redact-values flag, passed through to every
	// profile's configuration.
	RedactValues bool
	// Diagnostics receives debug lifecycle events, request timings, and spans; nil disables output.
	Diagnostics io.Writer
}

// Connector builds connections from one config file, and is the profile
// picker's Setup.
//
// The file is read at construction and again after the wizard saves a
// profile. An edit made in another program is not offered until the next run:
// re-reading it on every switch would let an edit halfway through saving break
// a switch that was working a second earlier.
type Connector struct {
	opts Options
	// path is the resolved config file, or empty when none was found.
	path string
	// data is the raw file, empty when there is none.
	data []byte

	items   []profiles.Item
	current string
	// listErr says why the file yielded no profiles.
	listErr string
	// A shared sink prevents concurrent connections and forwards from interleaving lines.
	sink *diagnostics.Sink

	// kubectl answers the setup wizard's discovery; forward starts the
	// port-forward a probe checks the server through.
	kubectl kube.Run
	forward func(context.Context, config.Config) (endpoint string, stop func(), err error)

	// mu guards live, the connection this connector last handed out, and
	// data and items, which a save replaces. The entrypoint closes live on the
	// way out, and Connect closes nothing: the root closes the connection it
	// is replacing before it asks for the next.
	mu   sync.Mutex
	live *app.Connection
}

// NewConnector reads the config file and lists the profiles in it. A missing
// file is not an error: the picker opens empty and says where to write one.
func NewConnector(opts Options) (*Connector, error) {
	c := &Connector{opts: opts, path: opts.ConfigPath, kubectl: kube.Kubectl}
	c.forward = func(ctx context.Context, cfg config.Config) (string, func(), error) {
		fwd, _, endpoint, err := c.startForward(ctx, cfg)
		if err != nil {
			return "", nil, err
		}
		return endpoint, fwd.Close, nil
	}
	if opts.Debug && opts.Diagnostics != nil {
		c.sink = diagnostics.New(opts.Diagnostics)
	}
	if c.path == "" {
		c.path, _ = config.DefaultConfigPath()
	}
	if c.path != "" {
		data, err := os.ReadFile(c.path)
		switch {
		case err == nil:
			c.data = data
		case os.IsNotExist(err):
			// Nothing to read. The picker names the path so the reader knows
			// where the file they do not have should go.
		default:
			return nil, fmt.Errorf("read config: %w", err)
		}
	}
	// A misspelled skin is a startup error, including one on a profile the
	// reader has not chosen yet: finding out at the switch would mean a
	// session that cannot be drawn the way the file asks.
	if err := config.ValidateSkins(c.data, opts.Skins); err != nil {
		return nil, err
	}
	summaries, current, err := config.ListProfiles(c.data)
	if err != nil {
		c.listErr = err.Error()
	}
	c.current = current
	for _, s := range summaries {
		c.items = append(c.items, profiles.Item{Name: s.Name, Server: s.Server, Namespace: s.Namespace})
	}
	return c, nil
}

// ProfileList is what the root needs to render the picker.
func (c *Connector) ProfileList() app.ProfileList {
	c.mu.Lock()
	defer c.mu.Unlock()
	return app.ProfileList{Items: c.items, ConfigPath: c.path, Current: c.current, Err: c.listErr}
}

// Skin is the skin to draw in before a profile is chosen: the flag, else the
// file's top-level skin, else the default. A connected profile may name its
// own, which arrives with its connection.
func (c *Connector) Skin() string {
	if c.opts.Skin != "" {
		return c.opts.Skin
	}
	if s := config.FileSkin(c.data); s != "" {
		return s
	}
	return config.DefaultSkin
}

// Mascot reports where the mascot sits: the --mascot flag, else the config
// file's top-level mascot key.
func (c *Connector) Mascot() config.Mascot {
	if c.opts.MascotSet || c.opts.Mascot != config.MascotOff {
		return c.opts.Mascot
	}
	return config.FileMascot(c.data)
}

// Notify reports the config file's notifications section.
func (c *Connector) Notify() config.Notify { return config.FileNotify(c.data) }

// JournalEnabled reports whether the config file leaves the action journal
// on (the top-level `journal` key).
func (c *Connector) JournalEnabled() bool { return config.JournalEnabled(c.data) }

// HasProfiles reports whether the config file named any profile.
func (c *Connector) HasProfiles() bool { return len(c.items) > 0 }

// Close releases the connection this connector last handed out. The entrypoint
// defers it, so a port-forward is never left running by an exit path the model
// did not take.
func (c *Connector) Close() {
	c.mu.Lock()
	live := c.live
	c.live = nil
	c.mu.Unlock()
	if live != nil && live.Close != nil {
		live.Close()
	}
}

// Connect builds a connection for one profile. An empty name uses only the
// command-line options, which is how --server without a profile connects.
//
// It blocks: starting a port-forward and waiting for it to bind a local port
// takes seconds. Every caller runs it off the update loop.
func (c *Connector) Connect(ctx context.Context, profile string) (*app.Connection, error) {
	c.mu.Lock()
	data := c.data
	c.mu.Unlock()
	cfg, err := config.Load(data, config.Options{
		ConfigPath:            c.path,
		Profile:               profile,
		Server:                c.opts.Server,
		Namespace:             c.opts.Namespace,
		AuthMode:              c.opts.AuthMode,
		TokenFile:             c.opts.TokenFile,
		CAFile:                c.opts.CAFile,
		RefreshInterval:       c.opts.RefreshInterval,
		InsecureSkipTLSVerify: c.opts.InsecureSkipTLSVerify,
		Debug:                 c.opts.Debug,
		Skin:                  c.opts.Skin,
		Skins:                 c.opts.Skins,
		RedactValues:          c.opts.RedactValues,
	})
	if err != nil {
		return nil, err
	}

	serverURL := cfg.Server
	var forwarder *portforward.Manager
	var states chan app.ConnectionStateMsg
	var resolveServer func() string
	if cfg.Target.Service != "" {
		forwarder, states, serverURL, err = c.startForward(ctx, cfg)
		if err != nil {
			return nil, err
		}
		// resolveServer keeps the transport pointed at the currently owned
		// local port. The configured scheme, path prefix and TLS material are
		// fixed at construction and are not affected by recovery.
		resolveServer = func() string { return forwardEndpoint(cfg.Server, forwarder.Endpoint()) }
	}

	opts := c.clientOptions(cfg)
	sso := cfg.SSO
	var enableSSO func() error
	if sso == nil && cfg.ProfileName != "" {
		if candidate, err := auth.NewSSO(cfg.ProfileName, cfg.WebURL, cfg.Server); err == nil {
			sso = candidate
			var useSSO atomic.Bool
			baseTokenFn := opts.TokenFn
			baseInvalidate := opts.InvalidateToken
			opts.TokenFn = func(ctx context.Context) (string, error) {
				if useSSO.Load() {
					return candidate.Token()
				}
				return baseTokenFn(ctx)
			}
			if baseInvalidate != nil {
				opts.InvalidateToken = func(rejected string) {
					if !useSSO.Load() {
						baseInvalidate(rejected)
					}
				}
			}
			profName := cfg.ProfileName
			enableSSO = func() error {
				useSSO.Store(true)
				p, err := c.LoadProfile(profName)
				if err != nil {
					return err
				}
				p.AuthMode = "sso"
				p.TokenEnv, p.TokenFile = "", ""
				_, _, err = c.SaveProfile(profName, profName, p)
				return err
			}
		}
	}
	opts.Server, opts.ResolveServer = serverURL, resolveServer
	opts.Diagnostics = c.sink
	client, err := argo.NewClient(opts)
	if err != nil {
		if forwarder != nil {
			forwarder.Close()
		}
		return nil, err
	}

	// The client's deadline bounds this lookup even if the connection is replaced.
	go client.WarmScope(context.Background())

	var once sync.Once
	conn := &app.Connection{
		Reader:              client,
		Profile:             cfg.ProfileName,
		Server:              cfg.Server,
		Namespace:           cfg.Namespace,
		WebURL:              cfg.WebURL,
		SSO:                 sso,
		FallbackKubeContext: cfg.FallbackKubeContext,
		EnableSSO:           enableSSO,
		PipeCommand:         cfg.PipeCommand,
		Skin:                cfg.Skin,
		Redact:              cfg.RedactValues,
		ProfileSkin:         cfg.ProfileSkin, ProfileRedact: cfg.ProfileRedact,
		Namespaces:  cfg.Namespaces,
		Interval:    cfg.RefreshInterval,
		States:      states,
		Diagnostics: c.sink,
	}
	if forwarder != nil {
		// Close is idempotent: the root closes a connection it replaces, and
		// the entrypoint closes whatever is live on the way out. Those are the
		// same connection whenever the program exits without a switch.
		conn.Close = func() { once.Do(forwarder.Close) }
	}
	c.mu.Lock()
	c.live = conn
	c.mu.Unlock()
	return conn, nil
}

func (c *Connector) clientOptions(cfg config.Config) argo.Options {
	opts := argo.Options{
		Server:                cfg.Server,
		CAFile:                cfg.CAFile,
		InsecureSkipTLSVerify: cfg.InsecureSkipTLSVerify,
		UserAgent:             buildinfo.UserAgent(),
		TokenSource:           cfg.AuthMode,
	}
	switch cfg.AuthMode {
	case "kube":
		provider := kube.NewCredentials(c.kubectl, cfg.Target.Context)
		opts.TokenFn, opts.InvalidateToken = provider.Token, provider.Invalidate
	case "sso":
		if cfg.FallbackKubeContext != "" {
			opts.Kubernetes = kube.API{Context: cfg.FallbackKubeContext}
		}
		opts.TokenFn = func(context.Context) (string, error) { return cfg.SSO.Token() }
	case "token":
		opts.TokenFn = func(context.Context) (string, error) {
			if cfg.TokenFile != "" {
				b, err := os.ReadFile(cfg.TokenFile)
				return string(b), err
			}
			return os.Getenv(cfg.TokenEnv), nil
		}
	case "server":
		opts.TokenFn = func(context.Context) (string, error) { return "", nil }
	}
	return opts
}

// startForward owns the kubectl port-forward for one profile and returns the
// endpoint it bound.
//
// LocalPort stays empty so kubectl binds an ephemeral loopback port. Nothing
// is ever sent to a guessed or reused port: the endpoint comes only from the
// readiness line of the process we own, and it is re-read per request because
// every recovery binds a new port.
func (c *Connector) startForward(ctx context.Context, cfg config.Config) (*portforward.Manager, chan app.ConnectionStateMsg, string, error) {
	fwd, err := portforward.New(portforward.Target{
		Context:    cfg.Target.Context,
		Namespace:  cfg.Target.Namespace,
		Service:    cfg.Target.Service,
		RemotePort: strconv.Itoa(cfg.Target.RemotePort),
		LocalPort:  "",
	})
	if err != nil {
		return nil, nil, "", fmt.Errorf("port-forward: %w", err)
	}
	fwd.Start(context.Background())

	// Drain lifecycle events from the moment forwarding starts, before waiting
	// for readiness: a stalled consumer must never be able to hold back the
	// recovery loop. The channel buffers the transitions until the update loop
	// starts reading them.
	states := make(chan app.ConnectionStateMsg, 32)
	go func() {
		defer close(states)
		for e := range fwd.Events() {
			c.sink.Emit(diagnostics.StageForward, string(e.State), e.Attempt-1, e.State == portforward.StateLost, 0, "")
			switch e.State {
			// Only a change in whether the transport can carry a request
			// reaches the model. StateStarting sits between two of those,
			// and StateWarning is an error line from a forward that still
			// serves: reporting either as a lost connection would block
			// actions while every request still succeeds.
			case portforward.StateReady, portforward.StateLost, portforward.StateFailed, portforward.StateStopped:
			default:
				continue
			}
			msg := app.ConnectionStateMsg{Ready: e.State == portforward.StateReady}
			if msg.Ready {
				msg.Target = forwardEndpoint(cfg.Server, fwd.Endpoint())
			}
			select {
			case states <- msg:
			default: // never block forwarding on the UI
			}
		}
	}()

	readyCtx, cancel := context.WithTimeout(ctx, readyTimeout)
	err = fwd.Ready(readyCtx)
	cancel()
	if err != nil {
		fwd.Close()
		return nil, nil, "", fmt.Errorf("port-forward readiness: %w", err)
	}
	endpoint := forwardEndpoint(cfg.Server, fwd.Endpoint())
	if endpoint == "" {
		fwd.Close()
		return nil, nil, "", fmt.Errorf("port-forward announced readiness without an endpoint")
	}
	return fwd, states, endpoint, nil
}

// forwardEndpoint combines the announced loopback address of the owned
// port-forward with the scheme and path prefix of the configured server. The
// forward moves the transport to a new host and port; it must not silently
// downgrade a configured https endpoint to plain http, and it must not discard
// a configured base path.
func forwardEndpoint(configured, announced string) string {
	if announced == "" {
		return ""
	}
	a, err := url.Parse(announced)
	if err != nil || a.Host == "" {
		return ""
	}
	cu, err := url.Parse(configured)
	if err != nil || cu.Scheme == "" {
		return announced
	}
	out := url.URL{Scheme: cu.Scheme, Host: a.Host, Path: strings.TrimSuffix(cu.Path, "/")}
	return out.String()
}
