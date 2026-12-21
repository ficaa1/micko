package argo

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ficaa1/micko/internal/core"
)

// logRequest is the request every log test streams.
var logRequest = core.LogRequest{Ref: core.Ref{Namespace: "ns", Name: "wf", UID: "u"}, Container: "main"}

// logServer answers with status, then writes each chunk as its own flushed
// read, delay apart, until the client goes away.
func logServer(t *testing.T, status int, chunks []string, delay time.Duration) *Client {
	t.Helper()
	srv := serve(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(status)
		for _, ch := range chunks {
			if _, err := w.Write([]byte(ch)); err != nil {
				return
			}
			w.(http.Flusher).Flush()
			select {
			case <-r.Context().Done():
				return
			case <-time.After(delay):
			}
		}
	})
	return newTestClient(t, srv)
}

// line is one JSON-lines log record.
func line(content, pod string) string {
	return `{"result":{"content":"` + content + `","podName":"` + pod + `"}}` + "\n"
}

// Records decode from JSON lines and SSE frames, whole or split, and one
// past the size cap becomes a marker.
func TestStreamLogsRecords(t *testing.T) {
	fixture := []string{"line-one pod-a", "line-two pod-b", "line-�bad pod-b", "final-no-newline pod-c"}
	atCap := strings.Repeat("y", maxLogRecordBytes-len(line("", "p1")))
	cases := []struct {
		name   string
		chunks []string
		want   []string
	}{
		{"source time", []string{line("2026-09-07T10:00:03.123456789Z  indented", "p")}, []string{" indented p"}},
		{"json lines", []string{string(loadFixture(t, "logs_jsonl.txt"))}, fixture},
		{"sse", []string{string(loadFixture(t, "logs_sse.txt"))}, fixture},
		{"split across reads", []string{
			line("alpha", "p1") + `{"result":{"content":"bet`,
			`a","podName":"p1"}}` + "\n" + line("gamma", "p2"),
		}, []string{"alpha p1", "beta p1", "gamma p2"}},
		{"over the cap", []string{
			line("ok-line", "p1"), line(strings.Repeat("x", 3<<20), "p1"), line("after", "p1"),
		}, []string{"ok-line p1", oversizeRecordMarker + " ", "after p1"}},
		{"oversized SSE before a valid record", []string{"data: " + line(atCap+"extra", "p1"), line("after", "p1")}, []string{oversizeRecordMarker + " ", "after p1"}},
		{"oversized final line", []string{strings.Repeat("x", maxLogRecordBytes+1)}, []string{oversizeRecordMarker + " "}},
		{"at the cap", []string{line(atCap, "p1")}, []string{atCap + " p1"}},
		{"one byte over the cap", []string{line(atCap+"y", "p1")}, []string{oversizeRecordMarker + " "}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var got []string
			err := logServer(t, http.StatusOK, c.chunks, 5*time.Millisecond).StreamLogs(context.Background(), logRequest, func(r core.LogRecord) error {
				if r.Container != "main" || r.ReceivedAt.IsZero() {
					t.Errorf("record = %+v, want the requested container and a receive time", r)
				}
				if c.name == "source time" {
					want := time.Date(2026, 9, 7, 10, 0, 3, 123456789, time.UTC)
					if !r.SourceTime.Equal(want) {
						t.Errorf("source time = %v, want %v", r.SourceTime, want)
					}
				} else if !r.SourceTime.IsZero() {
					t.Errorf("unstamped record has source time %v", r.SourceTime)
				}
				got = append(got, r.Content+" "+r.PodName)
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			if strings.Join(got, "\n") != strings.Join(c.want, "\n") {
				t.Errorf("records =\n%.200s\nwant\n%.200s", strings.Join(got, "\n"), strings.Join(c.want, "\n"))
			}
		})
	}
}

// A failing log stream ends with a typed error after the records before it.
func TestStreamLogsErrors(t *testing.T) {
	before := line("before-error", "p1")
	cases := []struct {
		name   string
		status int
		chunk  string
		kind   core.ErrorKind
		code   int
		msg    string
	}{
		{"pod deleted", 200, `{"error":{"code":5,"message":"pod deleted"}}` + "\n", core.ErrNotFound, 0, "pod deleted"},
		{"forbidden", 200, `{"error":{"code":7,"message":"forbidden"}}` + "\n", core.ErrForbidden, 0, "forbidden"},
		{"too many open files", 200, `{"error":{"code":8,"message":"too many open files"}}` + "\n", core.ErrRateLimited, 0, "open files"},
		{"bad grep", 200, `{"error":{"code":3,"message":"invalid regexp"}}` + "\n", core.ErrInvalid, 0, "invalid regexp"},
		{"logs disabled", 200, `{"error":{"code":12,"message":"logs disabled"}}` + "\n", core.ErrUnsupported, 0, "logs disabled"},
		{"gateway shape", 200, `{"error":{"grpc_code":5,"http_code":404,"message":"pod gone","http_status":"Not Found"}}` + "\n",
			core.ErrNotFound, 0, "pod gone"},
		{"grpc code only", 200, `{"error":{"grpc_code":7,"message":"denied"}}` + "\n", core.ErrForbidden, 0, "denied"},
		{"http code only", 200, `{"error":{"http_code":403,"message":"denied"}}` + "\n", core.ErrForbidden, 0, "denied"},
		{"login page", 200, "<html><form>login</form></html>\n", core.ErrUnauthenticated, 401, "HTML page"},
		{"cut final record", 200, `{"result":{"content":"half`, core.ErrProtocol, 0, "truncated"},
		{"refused", 404, `{"code":5,"message":"workflow ns/ghost not found"}`, core.ErrNotFound, 404, "ghost"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			chunks := []string{before, c.chunk}
			wantRecords := 1
			if c.status != http.StatusOK {
				chunks, wantRecords = []string{c.chunk}, 0
			}
			var got int
			err := logServer(t, c.status, chunks, time.Millisecond).StreamLogs(context.Background(), logRequest, func(core.LogRecord) error {
				got++
				return nil
			})
			ae := wantAPIError(t, err, c.kind, c.msg)
			if ae.Status != c.code || got != wantRecords {
				t.Errorf("status %d after %d records, want %d after %d", ae.Status, got, c.code, wantRecords)
			}
		})
	}
}

func followingClient(t *testing.T, kube *fakeKube) *Client {
	t.Helper()
	cl := newClientWith(t, Options{Server: "https://argo.example.test", Kubernetes: kube})
	cl.streamHTTP.Transport = resourceRoundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 401, Body: http.NoBody}, nil
	})
	cl.unaryHTTP.Transport = resourceRoundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"metadata":{"namespace":"ns","name":"wf","uid":"u"},"status":{"phase":"Running"}}`))}, nil
	})
	return cl
}

// Only an access denial before the first record can switch log sources.
func TestStreamLogsFallback(t *testing.T) {
	const pod = `{"metadata":{"name":"pod","namespace":"ns","uid":"p","labels":{"workflows.argoproj.io/workflow":"wf"},"ownerReferences":[{"apiVersion":"argoproj.io/v1alpha1","kind":"Workflow","name":"wf","uid":"u","controller":true}]},"spec":{"containers":[{"name":"main"}]}}`
	denied := `{"error":{"code":7,"message":"forbidden"}}` + "\n"
	first := line("argo", "pod")
	stop := core.NewAPIError(core.ErrForbidden, 0, "consumer stopped")
	for _, c := range []struct {
		name   string
		status int
		body   string
		want   string
		kind   core.ErrorKind
		stop   error
	}{
		{"unauthorized", 401, "", "alternate", "", nil},
		{"forbidden", 403, "", "alternate", "", nil},
		{"permission denied", 200, ": keepalive\n" + denied, "alternate", "", nil},
		{"unauthenticated", 200, `{"error":{"code":16}}`, "alternate", "", nil},
		{"fallback error", 403, "", "alternate", "", stop},
		{"allowed", 200, first, "argo", "", nil},
		{"not found", 404, "", "", core.ErrNotFound, nil},
		{"login page", 200, "<html>login</html>", "", core.ErrUnauthenticated, nil},
		{"proxy error", 503, "<html>unavailable</html>", "", core.ErrUnauthenticated, nil},
		{"late denial", 200, first + denied, "argo", core.ErrForbidden, nil},
		{"consumer error", 200, first, "argo", "", stop},
	} {
		t.Run(c.name, func(t *testing.T) {
			req := logRequest
			req.PodName, req.Follow, req.TailLines, req.SinceTime = "pod", true, 10, time.Now()
			cl := newClientWith(t, Options{
				Server: serveBody(t, c.status, c.body).URL,
				Kubernetes: &fakeKube{
					get: func(context.Context, string) ([]byte, error) { return []byte(pod), nil },
					stream: func(_ context.Context, path string, consume func(io.Reader) error) error {
						want := "/api/v1/namespaces/ns/pods/pod/log?container=main&follow=true&sinceTime=" +
							url.QueryEscape(req.SinceTime.UTC().Format(time.RFC3339Nano)) + "&tailLines=10&timestamps=true"
						if path != want {
							t.Errorf("log request = %s, want %s", path, want)
						}
						return consume(strings.NewReader("alternate"))
					},
				},
			})
			var got []string
			var source core.ReadSource
			err := cl.StreamLogs(source.Track(t.Context()), req, func(r core.LogRecord) error {
				got = append(got, r.Content)
				return c.stop
			})
			if (source.FallbackReason() != "") != (c.want == "alternate") {
				t.Errorf("unexpected source for %q: %v", c.name, source.FallbackReason())
			}
			if strings.Join(got, ",") != c.want {
				t.Fatalf("records = %q, want %q (err = %v)", got, c.want, err)
			}
			if c.kind != "" {
				wantAPIError(t, err, c.kind, "")
			} else if err != c.stop {
				t.Fatalf("err = %v, want %v", err, c.stop)
			}
		})
	}

	t.Run("follow resumes a running pod after an early EOF", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			const first = "2026-03-01T10:00:00Z first\n"
			const next = "2026-03-01T10:00:01Z next\n"
			k := &fakeKube{
				get: func(context.Context, string) ([]byte, error) {
					return []byte(`{"items":[` + pod + `]}`), nil
				},
				stream: func(_ context.Context, path string, read func(io.Reader) error) error {
					if strings.Contains(path, "sinceTime=") {
						return read(strings.NewReader(first + next))
					}
					return read(strings.NewReader(first))
				},
			}
			ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
			defer cancel()
			req := logRequest
			req.Follow = true
			var got []string
			err := followingClient(t, k).StreamLogs(ctx, req, func(r core.LogRecord) error {
				got = append(got, r.Content)
				return nil
			})
			if !errors.Is(err, context.DeadlineExceeded) || strings.Join(got, ",") != "first,next" {
				t.Fatalf("resumed logs = %v, %v", got, err)
			}
		})
	})

	t.Run("follow discovers new pods once", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			lists := 0
			k := &fakeKube{
				get: func(context.Context, string) ([]byte, error) {
					lists++
					items := pod
					if lists > 1 {
						items += "," + strings.NewReplacer(`"pod"`, `"next"`, `"uid":"p"`, `"uid":"p2"`).Replace(pod)
					}
					return []byte(`{"items":[` + items + `]}`), nil
				},
				stream: func(_ context.Context, _ string, read func(io.Reader) error) error {
					return read(strings.NewReader("line"))
				},
			}
			cl := newClientWith(t, Options{Server: "https://argo.example.test", Kubernetes: k})
			cl.streamHTTP.Transport = resourceRoundTripFunc(func(*http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: 401, Body: http.NoBody}, nil
			})
			cl.unaryHTTP.Transport = resourceRoundTripFunc(func(*http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"metadata":{"namespace":"ns","name":"wf","uid":"u"},"status":{"phase":"Succeeded"}}`))}, nil
			})
			req := logRequest
			req.Follow = true
			got := map[string]int{}
			err := cl.StreamLogs(t.Context(), req, func(r core.LogRecord) error { got[r.PodName]++; return nil })
			if err != nil || len(got) != 2 || got["pod"] != 1 || got["next"] != 1 {
				t.Fatalf("followed pods = %v, %v", got, err)
			}
		})
	})

	t.Run("a missing pod does not lose its siblings or the line after an oversized record", func(t *testing.T) {
		gone := strings.NewReplacer(`"pod"`, `"gone"`, `"uid":"p"`, `"uid":"p2"`).Replace(pod)
		k := &fakeKube{
			get: func(context.Context, string) ([]byte, error) {
				return []byte(`{"items":[` + gone + "," + pod + `]}`), nil
			},
			stream: func(_ context.Context, path string, read func(io.Reader) error) error {
				if strings.Contains(path, "/gone/") {
					return core.ErrNotFoundf("pod disappeared")
				}
				return read(strings.NewReader(strings.Repeat("x", maxLogRecordBytes+1) + "\nafter\n"))
			},
		}
		cl := newClientWith(t, Options{Server: serveBody(t, 403, "").URL, Kubernetes: k})
		got := map[string][]string{}
		err := cl.StreamLogs(t.Context(), logRequest, func(r core.LogRecord) error {
			got[r.PodName] = append(got[r.PodName], r.Content)
			return nil
		})
		if err != nil || !strings.Contains(strings.Join(got["gone"], ""), "pod disappeared") ||
			strings.Join(got["pod"], ",") != oversizeRecordMarker+",after" {
			t.Fatalf("got %v, %v", got, err)
		}
	})

	t.Run("a workflow with no readable logs returns the Kubernetes denial", func(t *testing.T) {
		k := &fakeKube{
			get: func(context.Context, string) ([]byte, error) {
				return []byte(`{"items":[` + pod + `]}`), nil
			},
			stream: func(context.Context, string, func(io.Reader) error) error {
				return core.KubeAccessError(core.ErrUnauthenticated)
			},
		}
		cl := newClientWith(t, Options{Server: serveBody(t, 401, "").URL, Kubernetes: k})
		err := cl.StreamLogs(t.Context(), logRequest, func(core.LogRecord) error { return nil })
		if !errors.Is(err, core.ErrKubeAccess) {
			t.Fatalf("expected the fallback login error, got %v", err)
		}
	})

	t.Run("follow waits for a selected pod to be created", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			attempts := 0
			k := &fakeKube{
				get: func(context.Context, string) ([]byte, error) {
					attempts++
					if attempts == 1 {
						return nil, core.ErrNotFoundf("not created yet")
					}
					return []byte(pod), nil
				},
				stream: func(_ context.Context, path string, read func(io.Reader) error) error {
					if !strings.Contains(path, "follow=true") {
						t.Errorf("missing follow in %s", path)
					}
					return read(strings.NewReader("ready"))
				},
			}
			cl := followingClient(t, k)
			req := logRequest
			req.PodName, req.Follow = "pod", true
			var got string
			err := cl.StreamLogs(t.Context(), req, func(r core.LogRecord) error { got = r.Content; return nil })
			if err != nil || got != "ready" {
				t.Fatalf("followed selected pod = %q, %v", got, err)
			}
		})
	})

	t.Run("busy workflow follows every pod without replaying snapshots", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			var pods []string
			for i := range 12 {
				pods = append(pods, strings.NewReplacer(`"pod"`, fmt.Sprintf(`"pod-%d"`, i), `"uid":"p"`, fmt.Sprintf(`"uid":"p%d"`, i)).Replace(pod))
			}
			const stamp = "2026-03-01T10:00:00.123Z "
			k := &fakeKube{
				get: func(context.Context, string) ([]byte, error) {
					return []byte(`{"items":[` + strings.Join(pods, ",") + `]}`), nil
				},
				stream: func(ctx context.Context, path string, read func(io.Reader) error) error {
					q, _ := url.Parse(path)
					lines := stamp + "first\n"
					if q.Query().Has("sinceTime") {
						if q.Query().Has("tailLines") {
							t.Error("resuming with a tail can drop new lines")
						}
						lines = "2026-03-01T10:00:00Z older\n" + lines + stamp + "next\n"
					}
					if err := read(strings.NewReader(lines)); err != nil {
						return err
					}
					if q.Query().Has("follow") {
						<-ctx.Done()
						return ctx.Err()
					}
					return nil
				},
			}
			cl := followingClient(t, k)
			ctx, cancel := context.WithTimeout(t.Context(), 18*time.Second)
			defer cancel()
			req := logRequest
			req.Follow, req.TailLines = true, 1
			got := map[string][]string{}
			err := cl.StreamLogs(ctx, req, func(r core.LogRecord) error {
				got[r.PodName] = append(got[r.PodName], r.Content)
				return nil
			})
			if !errors.Is(err, context.DeadlineExceeded) || len(got) != len(pods) {
				t.Fatalf("got %d of %d pods, %v", len(got), len(pods), err)
			}
			resumed := 0
			for name, lines := range got {
				switch strings.Join(lines, ",") {
				case "first":
				case "first,next":
					resumed++
				default:
					t.Fatalf("%s got %v", name, lines)
				}
			}
			if resumed == 0 || resumed == len(pods) {
				t.Fatalf("got %d resumed snapshots, want a mix of live and resumed pods", resumed)
			}
		})
	})

	t.Run("gateway keeps the denied stream open", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		defer cancel()
		closed := make(chan struct{})
		srv := serve(t, func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(denied))
			w.(http.Flusher).Flush()
			<-r.Context().Done()
			close(closed)
		})
		cl := newClientWith(t, Options{
			Server: srv.URL,
			Kubernetes: &fakeKube{
				get: func(context.Context, string) ([]byte, error) {
					select {
					case <-closed:
						return []byte(pod), nil
					case <-ctx.Done():
						return nil, ctx.Err()
					}
				},
				stream: func(context.Context, string, func(io.Reader) error) error { return nil },
			},
		})
		req := logRequest
		req.PodName = "pod"
		if err := cl.StreamLogs(ctx, req, func(core.LogRecord) error { return nil }); err != nil {
			t.Fatal(err)
		}
	})
	unexpected := &fakeKube{get: func(context.Context, string) ([]byte, error) {
		t.Error("unexpected fallback")
		return nil, errors.New("unexpected log fallback")
	}}
	t.Run("missing credentials", func(t *testing.T) {
		cl := newClientWith(t, Options{
			Server:     serveBody(t, 401, "").URL,
			TokenFn:    func(context.Context) (string, error) { return "", errors.New("no token") },
			Kubernetes: unexpected,
		})
		err := cl.StreamLogs(t.Context(), logRequest, func(core.LogRecord) error { return nil })
		wantAPIError(t, err, core.ErrUnauthenticated, "no token")
	})
	t.Run("canceled before denial", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		cl := newClientWith(t, Options{Server: "https://argo.example.test", Kubernetes: unexpected})
		cl.streamHTTP.Transport = resourceRoundTripFunc(func(*http.Request) (*http.Response, error) {
			cancel()
			return &http.Response{StatusCode: http.StatusForbidden, Body: http.NoBody}, nil
		})
		if err := cl.StreamLogs(ctx, logRequest, func(core.LogRecord) error { return nil }); !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want cancellation", err)
		}
	})
}

// The stream stops at the first record when the callback fails or the
// context is canceled, and returns that cause.
func TestStreamLogsStops(t *testing.T) {
	full := errors.New("consumer full")
	cases := []struct {
		name string
		stop func(cancel context.CancelFunc) error
		want error
	}{
		{"callback error", func(context.CancelFunc) error { return full }, full},
		{"cancel", func(cancel context.CancelFunc) error { cancel(); return nil }, context.Canceled},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cl := logServer(t, http.StatusOK, []string{line("first", "p1"), line("second", "p1"), line("third", "p1")}, 200*time.Millisecond)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var got int
			done := make(chan error, 1)
			go func() {
				done <- cl.StreamLogs(ctx, logRequest, func(core.LogRecord) error {
					got++
					return c.stop(cancel)
				})
			}()
			select {
			case err := <-done:
				if !errors.Is(err, c.want) || got != 1 {
					t.Fatalf("err = %v after %d records, want %v after 1", err, got, c.want)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("the stream did not stop")
			}
		})
	}
}
