package kube

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/ficaa1/micko/internal/auth"
	"github.com/ficaa1/micko/internal/ui/shared"
	"gopkg.in/yaml.v3"
)

// Credentials caches one context's bearer credential for one connection.
type Credentials struct {
	run         Run
	kubeContext string
	mu          sync.Mutex
	token       string
	refreshAt   time.Time
	pending     *credentialRead
}

type credentialRead struct {
	done  chan struct{}
	token string
	err   error
}

func NewCredentials(run Run, kubeContext string) *Credentials {
	return &Credentials{run: run, kubeContext: kubeContext}
}

func (c *Credentials) Token(ctx context.Context) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	c.mu.Lock()
	if c.token != "" && (c.refreshAt.IsZero() || time.Now().Before(c.refreshAt)) {
		token := c.token
		c.mu.Unlock()
		return token, nil
	}
	read := c.pending
	if read == nil {
		read = &credentialRead{done: make(chan struct{})}
		c.pending = read
		go c.refresh(context.WithoutCancel(ctx), read)
	}
	c.mu.Unlock()

	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case <-read.done:
		return read.token, read.err
	}
}

func (c *Credentials) refresh(ctx context.Context, read *credentialRead) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	token, expires, err := c.resolve(ctx)
	token = auth.BearerToken(token)
	if err == nil && (token == "" || strings.ContainsAny(token, "\r\n")) {
		err = errors.New("kubeconfig did not supply a usable bearer token")
	}
	if err == nil && !expires.IsZero() && !time.Now().Before(expires) {
		err = errors.New("kube credential plugin returned an expired token")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if err == nil {
		c.token, c.refreshAt = token, expires
		if !expires.IsZero() {
			margin := min(time.Minute, time.Until(expires)/10)
			c.refreshAt = expires.Add(-margin)
		}
		read.token = token
	}
	read.err = err
	c.pending = nil
	close(read.done)
}

func (c *Credentials) Invalidate(rejected string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.token == rejected {
		c.token = ""
	}
}

type execConfig struct {
	APIVersion         string
	Command            string
	Args               []string
	Env                []struct{ Name, Value string }
	InteractiveMode    string
	ProvideClusterInfo bool
}

type execCredential struct {
	APIVersion string `json:"apiVersion"`
	Kind       string `json:"kind"`
	Spec       struct {
		Interactive bool                       `json:"interactive"`
		Cluster     map[string]json.RawMessage `json:"cluster,omitempty"`
	} `json:"spec"`
	Status *struct {
		Token               string
		ExpirationTimestamp time.Time
	} `json:"status,omitempty"`
}

func (c *Credentials) resolve(ctx context.Context) (string, time.Time, error) {
	args := []string{"config", "view", "--minify", "--raw", "--flatten", "-o", "json"}
	if c.kubeContext != "" {
		args = append(args, "--context", c.kubeContext)
	}
	out, err := c.run(ctx, args...)
	if err != nil {
		if line := credentialErrorLine(err.Error()); line != "" {
			return "", time.Time{}, fmt.Errorf("kubectl could not read the selected context's kubeconfig: %s", line)
		}
		return "", time.Time{}, errors.New("kubectl could not read the selected context's kubeconfig")
	}
	var view struct {
		CurrentContext string `json:"current-context"`
		Users          []struct {
			Name string
			User struct {
				Token     string
				TokenFile string
				Exec      *execConfig
			}
		}
		Clusters []struct{ Cluster map[string]json.RawMessage }
	}
	if json.Unmarshal(out, &view) != nil || len(view.Users) != 1 {
		return "", time.Time{}, errors.New("kubectl did not return one kubeconfig user for the selected context")
	}
	// A connection keeps the context it started with, so switching kubectl's
	// current context never sends another cluster's credential to this server.
	if c.kubeContext == "" {
		c.kubeContext = view.CurrentContext
	}
	user := view.Users[0].User
	switch {
	case user.Token != "":
		return user.Token, time.Time{}, nil
	case user.TokenFile != "":
		path, err := userPath(view.Users[0].Name, user.TokenFile)
		if err != nil {
			return "", time.Time{}, err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return "", time.Time{}, errors.New("could not read kubeconfig tokenFile")
		}
		return string(data), time.Time{}, nil
	case user.Exec != nil:
		if strings.ContainsRune(filepath.ToSlash(user.Exec.Command), '/') {
			user.Exec.Command, err = userPath(view.Users[0].Name, user.Exec.Command)
			if err != nil {
				return "", time.Time{}, err
			}
		}
		var cluster map[string]json.RawMessage
		if user.Exec.ProvideClusterInfo && len(view.Clusters) == 1 {
			cluster = view.Clusters[0].Cluster
			var extensions []struct {
				Name      string
				Extension json.RawMessage
			}
			_ = json.Unmarshal(cluster["extensions"], &extensions)
			delete(cluster, "extensions")
			for _, e := range extensions {
				if e.Name == "client.authentication.k8s.io/exec" {
					cluster["config"] = e.Extension
				}
			}
		}
		return user.Exec.credential(ctx, cluster)
	default:
		return "", time.Time{}, errors.New("kubeconfig user needs token, tokenFile or a token-producing exec plugin")
	}
}

// A relative path belongs to the first kubeconfig file defining this user.
func userPath(user, path string) (string, error) {
	if filepath.IsAbs(path) {
		return path, nil
	}
	files := filepath.SplitList(os.Getenv("KUBECONFIG"))
	if len(files) == 0 {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		files = []string{filepath.Join(home, ".kube", "config")}
	}
	for _, file := range files {
		if file == "" {
			continue
		}
		data, err := os.ReadFile(file)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		var config struct{ Users []struct{ Name string } }
		if err != nil || yaml.Unmarshal(data, &config) != nil {
			return "", errors.New("could not locate the kubeconfig defining the credential path")
		}
		for _, entry := range config.Users {
			if entry.Name == user {
				return filepath.Abs(filepath.Join(filepath.Dir(file), path))
			}
		}
	}
	return "", errors.New("relative credential path has no originating kubeconfig user")
}

func (e *execConfig) credential(ctx context.Context, cluster map[string]json.RawMessage) (string, time.Time, error) {
	if e.APIVersion != "client.authentication.k8s.io/v1" && e.APIVersion != "client.authentication.k8s.io/v1beta1" {
		return "", time.Time{}, errors.New("unsupported kube credential plugin apiVersion")
	}
	if e.InteractiveMode == "Always" {
		return "", time.Time{}, errors.New("kube credential plugin requires interactive stdin")
	}
	info := execCredential{APIVersion: e.APIVersion, Kind: "ExecCredential"}
	info.Spec.Cluster = cluster
	data, err := json.Marshal(info)
	if err != nil {
		return "", time.Time{}, errors.New("could not encode kube credential plugin input")
	}
	cmd := exec.CommandContext(ctx, e.Command, e.Args...)
	cmd.Env = os.Environ()
	for _, env := range e.Env {
		cmd.Env = append(cmd.Env, env.Name+"="+env.Value)
	}
	cmd.Env = append(cmd.Env, "KUBERNETES_EXEC_INFO="+string(data))
	out, err := cmd.Output()
	if err != nil {
		command := shared.RedactTokens(shared.Sanitize(e.Command))
		if errors.Is(err, exec.ErrNotFound) {
			return "", time.Time{}, fmt.Errorf("kube credential plugin %q not found on PATH", command)
		}
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			if line := credentialErrorLine(string(exit.Stderr)); line != "" {
				return "", time.Time{}, fmt.Errorf("kube credential plugin %q failed: %s", command, line)
			}
		}
		return "", time.Time{}, fmt.Errorf("kube credential plugin %q failed", command)
	}
	var reply execCredential
	if json.Unmarshal(out, &reply) != nil || reply.Kind != info.Kind || reply.APIVersion != info.APIVersion || reply.Status == nil {
		return "", time.Time{}, errors.New("kube credential plugin returned an invalid ExecCredential")
	}
	return reply.Status.Token, reply.Status.ExpirationTimestamp, nil
}

func credentialErrorLine(text string) string {
	for line := range strings.SplitSeq(shared.Sanitize(text), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			return shared.RedactTokens(strings.ReplaceAll(line, "\t", " "))
		}
	}
	return ""
}
