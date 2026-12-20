package argo

import (
	"context"
	"net/http"
	"net/url"
	"strconv"

	"github.com/ficaa1/micko/internal/core"
)

// A list keeps its first page's source until its continuation is exhausted.
type kubeRead struct {
	resource, namespace, name string
	direct                    bool
}

// Kubernetes returns full workflows, including node maps. Decode smaller batches
// so a projected Argo page does not have to fit in memory as full objects.
const kubeWorkflowBatch = 25

func (c *Client) workflowBatches(ctx context.Context, ep endpoint, path string, query url.Values, target *kubeRead, decode func([]byte) (string, error)) error {
	remaining, _ := strconv.Atoi(query.Get("listOptions.limit"))
	for range kindMaxPages {
		body, err := c.readResource(ctx, ep, path, query, target)
		if err != nil {
			return err
		}
		next, err := decode(body)
		if err != nil || !target.direct || next == "" || remaining <= kubeWorkflowBatch {
			return err
		}
		if next == query.Get("listOptions.continue") {
			return core.ErrProtocalf("Kubernetes repeated a workflow continuation")
		}
		remaining -= kubeWorkflowBatch
		query.Set("listOptions.continue", next)
		query.Set("listOptions.limit", strconv.Itoa(remaining))
	}
	return core.ErrProtocalf("too many Kubernetes workflow batches")
}

func (c *Client) readKubernetes(ctx context.Context, target *kubeRead, query url.Values) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if core.PrimaryReadsOnly(ctx) {
		return nil, core.ErrInvalidf("cannot use a Kubernetes continuation for an Argo-only request")
	}
	opts := kubeQuery(query)
	if target.resource == "workflows" && target.name == "" {
		if limit, _ := strconv.Atoi(opts.Get("limit")); limit > kubeWorkflowBatch || limit == 0 {
			opts.Set("limit", strconv.Itoa(kubeWorkflowBatch))
		}
	}
	path, err := kubePath(target.resource, target.namespace, target.name, opts)
	if err != nil {
		return nil, err
	}
	return c.kube.Get(ctx, path)
}

// getBody performs one bounded GET and returns the body of a 200 answer. Every
// other answer, and a login page served as 200, becomes a typed error.
func (c *Client) getBody(ctx context.Context, ep endpoint, path string, query url.Values) ([]byte, error) {
	return c.readResource(ctx, ep, path, query, nil)
}

func (c *Client) readResource(ctx context.Context, ep endpoint, path string, query url.Values, fallback *kubeRead) ([]byte, error) {
	if fallback != nil && fallback.direct {
		return c.readKubernetes(ctx, fallback, query)
	}
	req, err := c.newRequest(ctx, path, query)
	if err != nil {
		return nil, err
	}
	resp, err := c.do(ctx, req, ep)
	if err != nil {
		return nil, err
	}
	if accessDenied(resp.StatusCode) && fallback != nil && c.kube != nil &&
		!core.PrimaryReadsOnly(ctx) && !query.Has("listOptions.continue") {
		_ = resp.Body.Close()
		fallback.direct = true
		return c.readKubernetes(ctx, fallback, query)
	}
	defer drainAndClose(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return nil, mapHTTPError(resp, http.MethodGet, path, readBody(resp.Body), nil, c.now)
	}
	body, err := readAllBody(resp.Body)
	if err != nil {
		return nil, err
	}
	if len(body) == 0 {
		return nil, core.ErrProtocalf("GET %s: empty response body", path)
	}
	if isHTMLBody(body, resp) {
		return nil, mapHTTPError(resp, http.MethodGet, path, body, nil, c.now)
	}
	return body, nil
}
