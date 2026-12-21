package argo

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/ficaa1/micko/internal/core"
)

func TestKubernetesWorkflowPages(t *testing.T) {
	t.Run("offloaded nodes still need the Argo gate scan", func(t *testing.T) {
		srv := serve(t, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Get("listOptions.labelSelector") == "workflows.argoproj.io/completed!=true" {
				_, _ = io.WriteString(w, `{"items":[{"metadata":{"uid":"job"},"status":{"nodes":{"gate":{"type":"Suspend","phase":"Running"}}}}]}`)
				return
			}
			w.WriteHeader(http.StatusForbidden)
		})
		k := &fakeKube{get: func(context.Context, string) ([]byte, error) {
			return []byte(`{"items":[{"metadata":{"uid":"job"},"status":{"phase":"Running","offloadNodeStatusVersion":"v1"}}]}`), nil
		}}
		c := newClientWith(t, Options{Server: srv.URL, Kubernetes: k})
		p, err := c.List(t.Context(), core.Query{Namespace: "ns"})
		if err != nil || len(p.Items) != 1 || !p.Items[0].Suspended {
			t.Fatalf("expected a suspended workflow, got %+v, %v", p, err)
		}
	})
	t.Run("no requested limit follows every batch and uses its node data", func(t *testing.T) {
		const path = "/apis/argoproj.io/v1alpha1/namespaces/ns/workflows?"
		k := &fakeKube{get: func(_ context.Context, target string) ([]byte, error) {
			switch target {
			case path + "limit=25":
				return []byte(`{"metadata":{"continue":"next"},"items":[{"metadata":{"uid":"first"},"status":{"phase":"Running"}}]}`), nil
			case path + "continue=next&limit=25":
				return []byte(`{"items":[{"metadata":{"uid":"last"},"status":{"nodes":{"gate":{"type":"Suspend","phase":"Running"}}}}]}`), nil
			}
			t.Fatalf("unexpected workflow list %s", target)
			return nil, nil
		}}
		c := newClientWith(t, Options{Server: serveBody(t, 403, "").URL, Kubernetes: k})
		p, err := c.List(t.Context(), core.Query{Namespace: "ns"})
		if err != nil || len(p.Items) != 2 || p.Items[1].Ref.UID != "last" || !p.Items[1].Suspended || p.Continue != "" {
			t.Fatalf("unexpected page %+v, %v", p, err)
		}
	})
	t.Run("oversized responses shrink the same batch", func(t *testing.T) {
		const path = "/apis/argoproj.io/v1alpha1/namespaces/ns/workflows?"
		k := &fakeKube{get: func(_ context.Context, target string) ([]byte, error) {
			switch target {
			case path + "limit=25":
				return []byte(`{"metadata":{"continue":"next"}}`), nil
			case path + "continue=next&limit=25":
				return nil, core.WrapAPIError(core.ErrProtocol, 0, "oversized", core.ErrResponseTooLarge)
			case path + "continue=next&limit=12":
				return []byte(`{"metadata":{"continue":"more"},"items":[{"metadata":{"uid":"last"}}]}`), nil
			}
			t.Fatalf("unexpected workflow list %s", target)
			return nil, nil
		}}
		c := newClientWith(t, Options{Server: serveBody(t, 403, "").URL, Kubernetes: k})
		q := core.Query{Namespace: "ns", Limit: 50, SkipGateScan: true}
		first, err := c.List(t.Context(), q)
		if err != nil || first.Continue != "kube:next" {
			t.Fatalf("first continuation = %q, %v", first.Continue, err)
		}
		q.Continue = first.Continue
		p, err := c.List(t.Context(), q)
		if err != nil || len(p.Items) != 1 || p.Items[0].Ref.UID != "last" || p.Continue != "kube:more" {
			t.Fatalf("unexpected page %+v, %v", p, err)
		}
	})
	t.Run("cyclic cursor", func(t *testing.T) {
		next := []string{"a", "b", "a"}
		k := &fakeKube{get: func(_ context.Context, target string) ([]byte, error) {
			if len(next) == 0 {
				t.Fatalf("retried a cyclic cursor on %s", target)
			}
			token := next[0]
			next = next[1:]
			return fmt.Appendf(nil, `{"metadata":{"continue":%q}}`, token), nil
		}}
		c := newClientWith(t, Options{Server: serveBody(t, 403, "").URL, Kubernetes: k})
		_, err := c.List(t.Context(), core.Query{Namespace: "ns"})
		wantAPIError(t, err, core.ErrProtocol, "continuation")
	})
	t.Run("cancellation stops before the next batch", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		k := &fakeKube{get: func(_ context.Context, target string) ([]byte, error) {
			if ctx.Err() != nil {
				t.Fatalf("read after cancellation: %s", target)
			}
			cancel()
			return []byte(`{"metadata":{"continue":"next"}}`), nil
		}}
		c := newClientWith(t, Options{Server: serveBody(t, 403, "").URL, Kubernetes: k})
		if _, err := c.List(ctx, core.Query{Namespace: "ns"}); !errors.Is(err, context.Canceled) {
			t.Fatalf("expected cancellation, got %v", err)
		}
	})
	t.Run("a paged refresh sees every Kubernetes continuation", func(t *testing.T) {
		const path = "/apis/argoproj.io/v1alpha1/namespaces/ns/workflows?"
		k := &fakeKube{get: func(_ context.Context, target string) ([]byte, error) {
			switch target {
			case path + "limit=25":
				return []byte(`{"metadata":{"continue":"a"},"items":[{"metadata":{"uid":"first"}}]}`), nil
			case path + "continue=a&limit=25":
				return []byte(`{"metadata":{"continue":"b"}}`), nil
			case path + "continue=b&limit=25":
				return []byte(`{"metadata":{"continue":"a"}}`), nil
			}
			t.Fatalf("unexpected workflow list %s", target)
			return nil, nil
		}}
		c := newClientWith(t, Options{Server: serveBody(t, 403, "").URL, Kubernetes: k})
		q := core.Query{Namespace: "ns", Limit: 50, SkipGateScan: true}
		for _, want := range []string{"kube:a", "kube:b", "kube:a"} {
			page, err := c.List(t.Context(), q)
			if err != nil || page.Continue != want || !page.HasGateData {
				t.Fatalf("after %q got %+v, %v, want %q", q.Continue, page, err, want)
			}
			q.Continue = page.Continue
		}
	})
	for name, viaKube := range map[string]bool{"Argo": false, "Kubernetes": true} {
		t.Run(name, func(t *testing.T) {
			const first = `{"metadata":{"continue":"kube:next/+","resourceVersion":"v1"},"items":[{"metadata":{"uid":"u","name":"job","namespace":"ns"},"status":{"phase":"Succeeded"}}]}`
			srv := serve(t, func(w http.ResponseWriter, r *http.Request) {
				token := r.URL.Query().Get("listOptions.continue")
				if viaKube {
					if token != "" {
						t.Errorf("Kubernetes continuation sent to Argo: %q", token)
					}
					w.WriteHeader(http.StatusForbidden)
				} else if token == "" {
					_, _ = io.WriteString(w, first)
				} else {
					if token != "kube:next/+" {
						t.Errorf("Argo continuation = %q", token)
					}
					w.WriteHeader(http.StatusUnauthorized)
				}
			})
			var paths []string
			k := &fakeKube{get: func(ctx context.Context, path string) ([]byte, error) {
				paths = append(paths, path)
				if len(paths) == 1 {
					return []byte(first), nil
				}
				return []byte(`{"items":[]}`), nil
			}}
			c := newClientWith(t, Options{Server: srv.URL, Kubernetes: k})
			q := core.Query{Namespace: "ns", LabelSelector: "team=a", Limit: 12}
			p, err := c.List(t.Context(), q)
			if err != nil || len(p.Items) != 1 || p.Items[0].Ref.Name != "job" || p.Continue == "" || p.ResourceVersion != "v1" {
				t.Fatalf("first page = %+v, %v", p, err)
			}
			q.Continue = p.Continue
			if viaKube {
				_, err = c.List(core.WithPrimaryReads(t.Context()), q)
				wantAPIError(t, err, core.ErrInvalid, "")
			}
			p, err = c.List(t.Context(), q)
			if !viaKube {
				wantAPIError(t, err, core.ErrUnauthenticated, "")
				if len(paths) != 0 {
					t.Fatalf("Argo continuation sent to Kubernetes: %q", paths)
				}
				return
			}
			const base = "/apis/argoproj.io/v1alpha1/namespaces/ns/workflows?"
			want := []string{base + "labelSelector=team%3Da&limit=12", base + "continue=kube%3Anext%2F%2B&labelSelector=team%3Da&limit=12"}
			if err != nil || p.Continue != "" || !slices.Equal(paths, want) {
				t.Fatalf("second page = %+v, %v, Kubernetes reads = %q", p, err, paths)
			}
		})
	}
}

func TestKubernetesLiveReads(t *testing.T) {
	const prefix = "/apis/argoproj.io/v1alpha1/"
	const workflow = `{"metadata":{"name":"job","namespace":"ns","uid":"u"},"status":{"phase":"Running","nodes":{"gate":{"type":"Suspend","phase":"Running"}}}}`
	const item = `{"metadata":{"name":"item"}}`
	srv := serve(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/info" {
			_, _ = io.WriteString(w, "{}")
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
	})
	k := &fakeKube{get: func(ctx context.Context, path string) ([]byte, error) {
		if _, bounded := ctx.Deadline(); !bounded {
			t.Error("unbounded Kubernetes read")
		}
		switch path {
		case prefix + "namespaces/ns/workflows/job":
			return []byte(workflow), nil
		case prefix + "workflows?labelSelector=team%3Da%2Cworkflows.argoproj.io%2Fcompleted%21%3Dtrue&limit=25":
			return []byte(`{"metadata":{"continue":"gate"},"items":[]}`), nil
		case prefix + "workflows?continue=gate&labelSelector=team%3Da%2Cworkflows.argoproj.io%2Fcompleted%21%3Dtrue&limit=25":
			return []byte(`{"items":[` + workflow + `]}`), nil
		case prefix + "namespaces/ns/cronworkflows?limit=200":
			return []byte(`{"metadata":{"continue":"next"},"items":[]}`), nil
		case prefix + "namespaces/ns/cronworkflows?continue=next&limit=200",
			prefix + "namespaces/ns/workflowtemplates?limit=200",
			prefix + "clusterworkflowtemplates?limit=200":
			return []byte(`{"items":[` + item + `]}`), nil
		case "/api/v1/namespaces?limit=500":
			return []byte(`{"metadata":{"continue":"more"},"items":[{"metadata":{"name":"z"}}]}`), nil
		case "/api/v1/namespaces?continue=more&limit=500":
			return []byte(`{"items":[{"metadata":{"name":"z"}},{"metadata":{"name":"a"}}]}`), nil
		default:
			t.Fatalf("unexpected Kubernetes path %q", path)
			return nil, nil
		}
	}}
	c := newClientWith(t, Options{Server: srv.URL, Kubernetes: k})
	ctx := t.Context()
	ref := core.Ref{Namespace: "ns", Name: "job", UID: "u"}
	if wf, err := c.Get(ctx, ref); err != nil || wf.Summary.Ref != ref {
		t.Fatalf("Get = %+v, %v", wf, err)
	}
	if s, err := c.GetSummary(ctx, ref); err != nil || !s.Suspended {
		t.Fatalf("GetSummary = %+v, %v", s, err)
	}
	if wf, err := c.GetNodes(ctx, ref); err != nil || len(wf.Nodes) != 1 {
		t.Fatalf("GetNodes = %+v, %v", wf, err)
	}
	ref.UID = "other"
	_, err := c.Get(ctx, ref)
	wantAPIError(t, err, core.ErrConflict, "")
	if ids, err := c.SuspendedUIDs(ctx, "", "team=a"); err != nil || !ids["u"] {
		t.Fatalf("SuspendedUIDs = %v, %v", ids, err)
	}
	if list, err := c.ListCronWorkflows(ctx, "ns"); err != nil || len(list) != 1 || list[0].Name != "item" {
		t.Fatalf("cron workflows = %v, %v", list, err)
	}
	if list, err := c.ListWorkflowTemplates(ctx, "ns"); err != nil || len(list) != 1 || list[0].Name != "item" {
		t.Fatalf("templates = %v, %v", list, err)
	}
	if list, err := c.ListClusterWorkflowTemplates(ctx); err != nil || len(list) != 1 || list[0].Name != "item" {
		t.Fatalf("cluster templates = %v, %v", list, err)
	}
	if ns, note, err := c.ListNamespaces(ctx); err != nil || !slices.Equal(ns, []string{"a", "z"}) || !strings.Contains(note, "Kubernetes") {
		t.Errorf("namespaces = %v, %q, %v", ns, note, err)
	}
	t.Run("long template and gate scans", func(t *testing.T) {
		pages := 0
		k.get = func(_ context.Context, target string) ([]byte, error) {
			pages++
			if pages <= 100 {
				return fmt.Appendf(nil, `{"metadata":{"continue":"%d"}}`, pages), nil
			}
			return []byte(`{"items":[` + workflow + `]}`), nil
		}
		if list, err := c.ListWorkflowTemplates(ctx, "ns"); err != nil || len(list) != 1 || list[0].Name != "job" {
			t.Errorf("templates = %v, %v", list, err)
		}
		pages = 0
		if ids, err := c.SuspendedUIDs(ctx, "ns", ""); err != nil || !ids["u"] {
			t.Errorf("SuspendedUIDs = %v, %v", ids, err)
		}
	})
}

func TestReadsStayOnArgo(t *testing.T) {
	k := &fakeKube{get: func(_ context.Context, path string) ([]byte, error) {
		t.Fatalf("unexpected Kubernetes read %s", path)
		return nil, nil
	}}
	ctx := t.Context()
	ref := core.Ref{Namespace: "ns", Name: "job", UID: "u"}
	for _, tc := range []struct {
		name   string
		status int
		body   string
		kind   core.ErrorKind
	}{
		{"missing", 404, "{}", core.ErrNotFound},
		{"unavailable", 503, "{}", core.ErrUnavailable},
		{"intercepted", 200, "<html>login</html>", core.ErrUnauthenticated},
		{"proxy", 503, "<html>login</html>", core.ErrUnauthenticated},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newClientWith(t, Options{Server: serveBody(t, tc.status, tc.body).URL, Kubernetes: k})
			_, err := c.Get(ctx, ref)
			wantAPIError(t, err, tc.kind, "")
		})
	}
	srv := serveBody(t, http.StatusForbidden, "{}")
	c := newClientWith(t, Options{Server: srv.URL, Kubernetes: k})
	_, err := c.GetSummary(core.WithPrimaryReads(ctx), ref)
	wantAPIError(t, err, core.ErrForbidden, "")
	_, err = c.GetResource(ctx, core.KindCronWorkflow, ref)
	wantAPIError(t, err, core.ErrForbidden, "")
	_, err = c.GetArchivedWorkflow(ctx, ref.UID)
	wantAPIError(t, err, core.ErrForbidden, "")
	_, err = c.ListArchivedWorkflows(ctx, core.ArchiveQuery{Namespace: "ns"})
	wantAPIError(t, err, core.ErrForbidden, "")
	c = newClientWith(t, Options{Server: srv.URL, Kubernetes: k, TokenFn: func(context.Context) (string, error) { return "", errors.New("missing token") }})
	_, err = c.Get(ctx, ref)
	wantAPIError(t, err, core.ErrUnauthenticated, "")
	srv.Close()
	c = newClientWith(t, Options{Server: srv.URL, Kubernetes: k})
	_, err = c.Get(ctx, ref)
	wantAPIError(t, err, core.ErrUnavailable, "")
	c = newClientWith(t, Options{Server: serveBody(t, 200, `{"managedNamespace":"ns"}`).URL, Kubernetes: k})
	_, err = c.List(ctx, core.Query{})
	wantAPIError(t, err, core.ErrUnsupported, "")
}
