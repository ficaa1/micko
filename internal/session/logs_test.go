package session

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ficaa1/micko/internal/core"
)

const podsPath = "/api/v1/namespaces/jobs/pods"

func TestMain(m *testing.M) {
	if os.Getenv("MICKO_TEST_KUBECTL") == "1" {
		if len(os.Args) != 4 || os.Args[1] != "--context=personal" || os.Args[2] != "get" {
			os.Exit(1)
		}
		raw := strings.TrimPrefix(os.Args[3], "--raw=")
		switch raw {
		case podsPath + "/one":
			fmt.Print(workflowPod("one", "run"))
		case podsPath + "/other":
			fmt.Print(workflowPod("other", "previous"))
		case podsPath + "/expired":
			fmt.Fprintln(os.Stderr, "error: You must be logged in to the server (Unauthorized): private plugin error")
			os.Exit(1)
		case podsPath + "/denied":
			fmt.Fprintln(os.Stderr, "Error from server (Forbidden): private plugin error")
			os.Exit(1)
		case podsPath + "?labelSelector=workflows.argoproj.io%2Fworkflow%3Dbuild&limit=100":
			fmt.Print(`{"items":[` + workflowPod("one", "run") + "," + workflowPod("other", "previous") + "," + workflowPod("two", "run") + `]}`)
		case podsPath + "/one/log?container=main&timestamps=true", podsPath + "/two/log?container=main&timestamps=true", podsPath + "/one/log?container=main&follow=true&timestamps=true":
			fmt.Println("2026-02-01T10:00:00.123456789Z  first")
			if strings.Contains(raw, "follow=true") {
				time.Sleep(time.Minute)
			}
		default:
			fmt.Fprintln(os.Stderr, "private plugin error")
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func installKubectl(t *testing.T) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	name := "kubectl"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	if err := os.Link(exe, filepath.Join(dir, name)); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	t.Setenv("MICKO_TEST_KUBECTL", "1")
}

func workflowPod(name, uid string) string {
	return fmt.Sprintf(`{"metadata":{"namespace":"jobs","name":%q,"uid":"pod-%s",
		"labels":{"workflows.argoproj.io/workflow":"build"},
		"ownerReferences":[{"apiVersion":"argoproj.io/v1alpha1","kind":"Workflow","name":"build","uid":%q,"controller":true}]},
		"spec":{"containers":[{"name":"main"}]},"status":{"phase":"Running"}}`, name, name, uid)
}

func TestSSOLogFallback(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	installKubectl(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer v2:browser" {
			t.Error("Argo request did not use SSO")
		}
		if r.URL.Path == "/api/v1/workflows/jobs/build" {
			t.Error("a mismatched pod should be rejected without polling the workflow")
		}
		http.Error(w, "denied", http.StatusUnauthorized)
	}))
	t.Cleanup(srv.Close)
	ref := core.Ref{Namespace: "jobs", Name: "build", UID: "run"}
	stop := errors.New("stop reading")
	for _, tc := range []struct {
		name, pod      string
		optOut, follow bool
		want           []string
		kind           core.ErrorKind
		kubeAccess     bool
	}{
		{name: "off by default", pod: "one", optOut: true, kind: core.ErrUnauthenticated},
		{name: "single pod", pod: "one", want: []string{"one"}},
		{name: "all owned pods", want: []string{"one", "two"}},
		{name: "different run", pod: "other", follow: true, kind: core.ErrNotFound},
		{name: "unknown pod", pod: "missing", kind: core.ErrUnavailable},
		{name: "kube login expired", pod: "expired", kind: core.ErrUnauthenticated, kubeAccess: true},
		{name: "kube forbidden", pod: "denied", kind: core.ErrForbidden, kubeAccess: true},
		{name: "invalid pod", pod: "../secrets", kind: core.ErrInvalid},
		{name: "callback stops follow", pod: "one", follow: true, want: []string{"one"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := "profiles:\n  ui:\n    server: " + srv.URL + "\n    webURL: https://ui.test\n    namespace: argo\n    authMode: sso\n    kubeContext: tunnel\n"
			if !tc.optOut {
				data += "    fallbackKubeContext: personal\n"
			}
			c, err := NewConnector(Options{ConfigPath: writeConfig(t, data)})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(c.Close)
			conn, err := c.Connect(t.Context(), "ui")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := conn.SSO.Save("v2:browser"); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			req := core.LogRequest{Ref: ref, PodName: tc.pod, Container: "main", Follow: tc.follow}
			var got []string
			err = conn.Reader.StreamLogs(ctx, req, func(r core.LogRecord) error {
				got = append(got, r.PodName)
				if r.KubeContext != "personal" || r.Container != "main" || r.Content != " first" || r.ReceivedAt.IsZero() ||
					r.SourceTime.Format(time.RFC3339Nano) != "2026-02-01T10:00:00.123456789Z" {
					t.Errorf("unexpected record %+v", r)
				}
				if tc.follow {
					return stop
				}
				return nil
			})
			slices.Sort(got)
			if !slices.Equal(got, tc.want) {
				t.Fatalf("got pods %v, want %v (error %v)", got, tc.want, err)
			}
			if err != nil && strings.Contains(err.Error(), "private plugin error") {
				t.Fatal("kubectl stderr leaked")
			}
			if tc.kind != "" {
				if ae := core.AsAPIError(err); ae == nil || ae.Kind != tc.kind {
					t.Fatalf("error %v, want %v", err, tc.kind)
				}
				if got := errors.Is(err, core.ErrKubeAccess); got != tc.kubeAccess {
					t.Errorf("Kubernetes access error = %v, want %v", got, tc.kubeAccess)
				}
			} else if tc.follow && err != stop || !tc.follow && err != nil {
				t.Fatalf("unexpected stream result %v", err)
			}
		})
	}
}
