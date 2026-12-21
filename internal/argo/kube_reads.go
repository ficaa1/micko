package argo

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"

	"github.com/ficaa1/micko/internal/core"
)

// A list keeps its first page's source until its continuation is exhausted.
type kubeRead struct {
	resource, namespace string
	fromKube            bool
}

// Kubernetes returns full workflows, including node maps.
const kubeWorkflowBatch = 25

// List exposes its continuation to the caller. Other readers collect all pages here.
func (c *Client) readList(ctx context.Context, ep endpoint, path string, query url.Values, target *kubeRead, limit int64, decode func([]byte) (string, error)) error {
	seen := map[string]bool{}
	for !target.fromKube {
		body, denied, err := c.tryArgo(ctx, ep, path, query, true)
		if err != nil {
			return err
		}
		if denied {
			target.fromKube = true
			break
		}
		next, err := decode(body)
		if err != nil || next == "" || ep == endpointList {
			return err
		}
		if seen[next] {
			return core.ErrProtocalf("Argo repeated a list continuation")
		}
		seen[next] = true
		query.Set("listOptions.continue", next)
	}
	path, err := kubePath(target.resource, target.namespace, "", nil)
	if err != nil {
		return err
	}
	opts := kubeQuery(query)
	if target.resource == "workflows" {
		opts.Set("limit", strconv.Itoa(kubeWorkflowBatch))
	}
	return c.kubePages(ctx, path, opts, limit, decode)
}

// Paged callers need every continuation to detect cycles across the whole refresh.
// A zero caller limit collects the whole list here.
func (c *Client) kubePages(ctx context.Context, path string, query url.Values, limit int64, decode func([]byte) (string, error)) error {
	if core.PrimaryReadsOnly(ctx) {
		return core.ErrInvalidf("cannot use a Kubernetes continuation for an Argo-only request")
	}
	batch, _ := strconv.ParseInt(query.Get("limit"), 10, 64)
	if limit > 0 {
		batch = min(batch, limit)
	}
	seen := map[string]bool{query.Get("continue"): true}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		query.Set("limit", strconv.FormatInt(batch, 10))
		body, err := c.kube.Get(ctx, path+"?"+query.Encode())
		if batch > 1 && errors.Is(err, core.ErrResponseTooLarge) {
			batch /= 2
			continue
		}
		if err != nil {
			return err
		}
		next, err := decode(body)
		if err != nil || next == "" {
			return err
		}
		if seen[next] {
			return core.ErrProtocalf("Kubernetes repeated a list continuation")
		}
		if limit > 0 {
			return nil
		}
		seen[next] = true
		query.Set("continue", next)
	}
}

// getBody performs one bounded GET and returns the body of a 200 answer. Every
// other answer, and a login page served as 200, becomes a typed error.
func (c *Client) getBody(ctx context.Context, ep endpoint, path string, query url.Values) ([]byte, error) {
	body, _, err := c.tryArgo(ctx, ep, path, query, false)
	return body, err
}

// tryArgo reports a denial separately only when a Kubernetes read is available.
func (c *Client) tryArgo(ctx context.Context, ep endpoint, path string, query url.Values, allowKube bool) ([]byte, bool, error) {
	req, err := c.newRequest(ctx, path, query)
	if err != nil {
		return nil, false, err
	}
	resp, err := c.do(ctx, req, ep)
	if err != nil {
		return nil, false, err
	}
	if accessDenied(resp.StatusCode) && allowKube && c.kube != nil &&
		!core.PrimaryReadsOnly(ctx) && !query.Has("listOptions.continue") {
		_ = resp.Body.Close()
		if err := ctx.Err(); err != nil {
			return nil, false, err
		}
		core.ReportKubeFallback(ctx, core.KindOf(resp.StatusCode))
		return nil, true, nil
	}
	defer drainAndClose(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return nil, false, mapHTTPError(resp, http.MethodGet, path, readBody(resp.Body), nil, c.now)
	}
	body, err := readAllBody(resp.Body)
	if err != nil {
		return nil, false, err
	}
	if len(body) == 0 {
		return nil, false, core.ErrProtocalf("GET %s: empty response body", path)
	}
	if isHTMLBody(body, resp) {
		return nil, false, mapHTTPError(resp, http.MethodGet, path, body, nil, c.now)
	}
	return body, false, nil
}
