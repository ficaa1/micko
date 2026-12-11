package kube

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func TestMain(m *testing.M) {
	if os.Getenv("MICKO_TEST_PLUGIN") == "1" {
		if stderr := os.Getenv("MICKO_TEST_STDERR"); stderr != "" {
			fmt.Fprint(os.Stderr, stderr)
			fmt.Print("plugin-stdout-secret")
			os.Exit(1)
		}
		var info execCredential
		if json.Unmarshal([]byte(os.Getenv("KUBERNETES_EXEC_INFO")), &info) != nil ||
			info.Kind != "ExecCredential" || info.Spec.Interactive || string(info.Spec.Cluster["server"]) != `"https://cluster.test"` ||
			os.Getenv("MICKO_TEST_PARENT") != "inherited" || len(os.Args) != 2 || os.Args[1] != "credential" {
			os.Exit(1)
		}
		fmt.Print(os.Getenv("MICKO_TEST_REPLY"))
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func TestKubeconfigCredentials(t *testing.T) {
	file := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(file, []byte("file-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(t.TempDir(), "config")
	owner := filepath.Join(filepath.Dir(file), "config")
	for path, user := range map[string]string{other: "other", owner: "dev"} {
		if err := os.WriteFile(path, []byte("users:\n- name: "+user+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("KUBECONFIG", other+string(os.PathListSeparator)+owner)
	for _, tc := range []struct{ name, context, user, want string }{
		{"static", "", `{"token":"static-token"}`, "static-token"},
		{"file", "other", fmt.Sprintf(`{"tokenFile":%q}`, file), "file-token"},
		{"relative file from merged config", "other", `{"tokenFile":"token"}`, "file-token"},
		{"certificate only", "", `{"client-certificate":"cert.pem"}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := "config view --minify --raw --flatten -o json"
			if tc.context != "" {
				args += " --context " + tc.context
			}
			run := fake(map[string]string{args: `{"users":[{"name":"dev","user":` + tc.user + `}]}`})
			got, err := NewCredentials(run, tc.context).Token(t.Context())
			if (err != nil) != (tc.want == "") || got != tc.want {
				t.Fatalf("unexpected credential or error: %v", err)
			}
		})
	}
}

// A refresh reads the context the connection started with, not kubectl's
// current context at the time of the refresh.
func TestCredentialsKeepStartingContext(t *testing.T) {
	view := "config view --minify --raw --flatten -o json"
	p := NewCredentials(fake(map[string]string{
		view:                      `{"current-context":"first","users":[{"user":{"token":"first-token"}}]}`,
		view + " --context first": `{"current-context":"first","users":[{"user":{"token":"first-token-2"}}]}`,
	}), "")
	for _, want := range []string{"first-token", "first-token-2"} {
		got, err := p.Token(t.Context())
		if err != nil || got != want {
			t.Fatalf("token = %q, %v; want %q", got, err, want)
		}
		p.Invalidate(got)
	}
}

func TestExecCredentialRefresh(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("MICKO_TEST_PARENT", "inherited")
	for _, version := range []string{"v1", "v1beta1"} {
		t.Run(version, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var calls atomic.Int32
				api := "client.authentication.k8s.io/" + version
				run := func(_ context.Context, _ ...string) ([]byte, error) {
					n := calls.Add(1)
					reply := fmt.Sprintf(`{"kind":"ExecCredential","apiVersion":%q,"status":{"token":"token-%d","expirationTimestamp":%q}}`, api, n, time.Now().Add(time.Hour).Format(time.RFC3339))
					return []byte(fmt.Sprintf(`{"clusters":[{"cluster":{"server":"https://cluster.test"}}],"users":[{"user":{"exec":{"apiVersion":%q,"command":%q,"args":["credential"],"provideClusterInfo":true,"env":[{"name":"MICKO_TEST_PLUGIN","value":"1"},{"name":"MICKO_TEST_REPLY","value":%q}]}}}]}`, api, exe, reply)), nil
				}
				p := NewCredentials(run, "")
				check := func(want string) {
					t.Helper()
					got, err := p.Token(t.Context())
					if err != nil || got != want {
						t.Errorf("unexpected exec credential or error: %v", err)
					}
				}
				var group sync.WaitGroup
				for range 8 {
					group.Go(func() { check("token-1") })
				}
				group.Wait()
				time.Sleep(58 * time.Minute)
				check("token-1")
				time.Sleep(time.Minute)
				check("token-2")
				p.Invalidate("token-1")
				check("token-2")
				if calls.Load() != 2 {
					t.Fatalf("resolved credentials %d times, want 2", calls.Load())
				}
			})
		})
	}
}

// Each caller can leave a shared refresh without canceling it for the others.
func TestCredentialRefreshSurvivesCallerCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		started, release := make(chan struct{}), make(chan struct{})
		var calls atomic.Int32
		p := NewCredentials(func(ctx context.Context, _ ...string) ([]byte, error) {
			if calls.Add(1) == 1 {
				close(started)
			}
			deadline, ok := ctx.Deadline()
			if !ok || time.Until(deadline) != 30*time.Second {
				t.Error("shared refresh is missing its own deadline")
			}
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-release:
				return []byte(`{"users":[{"user":{"token":"shared-token"}}]}`), nil
			}
		}, "")
		ctx, cancel := context.WithCancel(t.Context())
		first := make(chan error, 1)
		go func() {
			_, err := p.Token(ctx)
			first <- err
		}()
		<-started
		waited := make(chan struct{})
		go func() {
			defer close(waited)
			token, err := p.Token(t.Context())
			if err != nil || token != "shared-token" {
				t.Errorf("waiting caller did not get the shared credential: %v", err)
			}
		}()
		synctest.Wait()
		cancel()
		synctest.Wait()
		select {
		case err := <-first:
			if !errors.Is(err, context.Canceled) {
				t.Errorf("first caller got %v, want cancellation", err)
			}
		default:
			t.Error("first caller waited for the refresh after cancellation")
		}
		close(release)
		<-waited
		if calls.Load() != 1 {
			t.Errorf("resolved credentials %d times, want one shared refresh", calls.Load())
		}
	})
}

// Credential errors retain actionable stderr while leaving command output private.
func TestCredentialErrors(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", t.TempDir())
	t.Setenv("MICKO_TEST_STDERR", "\n\t \r\n\x1b[31mplease run gcloud auth login\x1b[0m (Bearer stderr-secret)\nsecond stderr line")
	plugin := func(command string) string {
		return fmt.Sprintf(`{"users":[{"user":{"exec":{"apiVersion":"client.authentication.k8s.io/v1","command":%q,"env":[{"name":"MICKO_TEST_PLUGIN","value":"1"}]}}}]}`, command)
	}
	for _, tc := range []struct {
		name, output string
		runErr       error
		want         string
	}{
		{"kubectl", "kubectl-stdout-secret", errors.New("\x1b[31mcontext not found\x1b[0m\nsecond stderr line"), "kubectl could not read the selected context's kubeconfig: context not found"},
		{"plugin stderr", plugin(exe), nil, "failed: please run gcloud auth login (Bearer [REDACTED])"},
		{"missing plugin", plugin("missing-kube-plugin"), nil, `kube credential plugin "missing-kube-plugin" not found on PATH`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := NewCredentials(func(context.Context, ...string) ([]byte, error) {
				return []byte(tc.output), tc.runErr
			}, "")
			token, err := p.Token(t.Context())
			if token != "" || err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("missing credential failure guidance: %v", err)
			}
			for _, hidden := range []string{"stdout-secret", "stderr-secret", "second stderr line", "\x1b"} {
				if strings.Contains(err.Error(), hidden) {
					t.Fatal("credential error contains private output or control characters")
				}
			}
		})
	}
}
