package argo

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/ficaa1/micko/internal/core"
)

// Kubernetes reads from one explicitly selected kubeconfig context.
type Kubernetes interface {
	ContextName() string
	Get(context.Context, string) ([]byte, error)
	Stream(context.Context, string, func(io.Reader) error) error
}

func accessDenied(status int) bool {
	return status == http.StatusUnauthorized || status == http.StatusForbidden
}

// A proxy login page has a synthetic 401. Only a stream error has status zero.
func inBandAccessDenied(err error) bool {
	ae := core.AsAPIError(err)
	return ae != nil && ae.Status == 0 && (ae.Kind == core.ErrUnauthenticated || ae.Kind == core.ErrForbidden)
}

// A stream may change sources only before the consumer has seen any records.
func (c *Client) tryStream(ctx context.Context, ep endpoint, path string, query url.Values, consume func(*http.Response) (bool, error)) (bool, error) {
	req, err := c.newRequest(ctx, path, query)
	if err != nil {
		return false, err
	}
	lastRV := query.Get("listOptions.resourceVersion")
	resp, err := c.do(ctx, req, ep)
	if err != nil {
		if ep != endpointLogs {
			err = watchTransportError(ctx, lastRV, err)
		}
		return false, err
	}
	defer resp.Body.Close()
	allowKube := c.kube != nil && !core.PrimaryReadsOnly(ctx)
	var reason core.ErrorKind
	switch {
	case resp.StatusCode == http.StatusOK:
		delivered, err := consume(resp)
		if delivered || !allowKube || !inBandAccessDenied(err) {
			return false, err
		}
		reason = core.AsAPIError(err).Kind
	case allowKube && accessDenied(resp.StatusCode):
		reason = core.KindOf(resp.StatusCode)
	default:
		ae := mapHTTPError(resp, http.MethodGet, path, readBody(resp.Body), nil, c.now)
		if ep != endpointLogs {
			return false, classifyWatchHTTP(ep, lastRV, ae)
		}
		return false, ae
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	core.ReportKubeFallback(ctx, reason)
	return true, nil
}

func kubeQuery(query url.Values) url.Values {
	q := url.Values{}
	for key, values := range query {
		if k, ok := strings.CutPrefix(key, "listOptions."); ok {
			q[k] = values
		}
	}
	return q
}

var kubeName = regexp.MustCompile(`^[a-z0-9]([-a-z0-9.]*[a-z0-9])?$`)

func kubePath(resource, namespace, name string, query url.Values) (string, error) {
	var path string
	switch resource {
	case "pods", "events", "namespaces":
		path = "/api/v1"
	case "workflows", "cronworkflows", "workflowtemplates", "clusterworkflowtemplates":
		path = "/apis/argoproj.io/v1alpha1"
	default:
		return "", core.ErrInvalidf("unsupported Kubernetes resource")
	}
	if namespace != "" {
		if !kubeName.MatchString(namespace) {
			return "", core.ErrInvalidf("invalid Kubernetes namespace")
		}
		path += "/namespaces/" + namespace
	}
	path += "/" + resource
	if name != "" {
		if !kubeName.MatchString(name) {
			return "", core.ErrInvalidf("invalid Kubernetes resource name")
		}
		path += "/" + name
	}
	if len(query) > 0 {
		path += "?" + query.Encode()
	}
	return path, nil
}
