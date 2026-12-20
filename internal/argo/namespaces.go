package argo

import (
	"context"
	"encoding/json"
	"net/url"
	"sort"
	"strconv"

	"github.com/ficaa1/micko/internal/core"
)

var _ core.NamespaceLister = (*Client)(nil)

// Argo has no namespace-list endpoint. A bounded workflow scan misses
// namespaces with no workflows. Kubernetes can list namespaces directly.

// namespaceScanLimit bounds the single page read to derive namespaces, so
// the picker answers quickly.
const namespaceScanLimit = 500

// infoResponse is the consumed part of GET /api/v1/info.
type infoResponse struct {
	ManagedNamespace string `json:"managedNamespace"`
}

// namespaceEnvelope is the consumed projection of a cluster-wide list.
type namespaceEnvelope struct {
	Metadata struct {
		Continue string `json:"continue"`
	} `json:"metadata"`
	Items []struct {
		Metadata struct {
			Name      string `json:"name"`
			Namespace string `json:"namespace"`
		} `json:"metadata"`
	} `json:"items"`
}

// ListNamespaces implements core.NamespaceLister.
func (c *Client) ListNamespaces(ctx context.Context) ([]string, string, error) {
	ctx, cancel := c.withUnaryDeadline(ctx)
	defer cancel()
	if ns, err := c.serverScope(ctx); err == nil && ns != "" {
		return []string{ns}, "the server manages this namespace only", nil
	}
	query := url.Values{
		"listOptions.limit": []string{strconv.Itoa(namespaceScanLimit)},
		// A projection keeps the scan cheap: the node map of every workflow
		// on the cluster is a large payload to download for one field.
		"fields": []string{"items.metadata.namespace"},
	}
	fallback := kubeRead{resource: "namespaces"}
	body, err := c.readResource(ctx, endpointNamespaces, "/api/v1/workflows/", query, &fallback)
	if err != nil {
		return nil, "", err
	}
	var env namespaceEnvelope
	if err := json.Unmarshal(body, &env); err != nil {
		return nil, "", core.WrapAPIError(core.ErrProtocol, 0, "namespaces: unparseable list response", err)
	}
	seen := map[string]bool{}
	out := make([]string, 0, 8)
	for _, it := range env.Items {
		ns := it.Metadata.Namespace
		if fallback.direct {
			ns = it.Metadata.Name
		}
		ns = sanitizeLine(ns)
		if ns == "" || seen[ns] {
			continue
		}
		seen[ns] = true
		out = append(out, ns)
	}
	sort.Strings(out)
	if fallback.direct {
		if env.Metadata.Continue != "" {
			return out, "partial namespace list from Kubernetes", nil
		}
		return out, "read from Kubernetes using the fallback context", nil
	}
	return out, "read from the workflows this token can see", nil
}

// serverScope is managedNamespace asked once per client, deduplicating
// concurrent lookups so WarmScope and an immediate list share one request.
func (c *Client) serverScope(ctx context.Context) (string, error) {
	for {
		c.scopeMu.Lock()
		if c.scopeKnown {
			ns := c.scopeNS
			c.scopeMu.Unlock()
			return ns, nil
		}
		if wait := c.scopeWait; wait != nil {
			c.scopeMu.Unlock()
			select {
			case <-wait:
				c.scopeMu.Lock()
				known, ns, err := c.scopeKnown, c.scopeNS, c.scopeErr
				c.scopeMu.Unlock()
				if known {
					return ns, nil
				}
				return "", err
			case <-ctx.Done():
				return "", ctx.Err()
			}
		}
		wait := make(chan struct{})
		c.scopeWait = wait
		c.scopeMu.Unlock()

		ns, err := c.managedNamespace(ctx)
		c.scopeMu.Lock()
		c.scopeErr = err
		if err == nil {
			c.scopeKnown, c.scopeNS = true, ns
		}
		c.scopeWait = nil
		close(wait)
		c.scopeMu.Unlock()
		if err != nil {
			return "", err
		}
		return ns, nil
	}
}

// WarmScope caches a successful scope lookup for later lists and namespace pickers.
func (c *Client) WarmScope(ctx context.Context) {
	ctx, cancel := c.withUnaryDeadline(ctx)
	defer cancel()
	_, _ = c.serverScope(ctx)
}

// checkClusterScope refuses a cluster-wide list on a server that manages one
// namespace.
//
// Such a server watches its own namespace only. Asked for every namespace it
// answers from that one, or refuses outright, depending on the token; either
// way the reader would take the answer for the whole cluster. The refusal
// here names the namespace instead. A server that will not say its scope is
// asked anyway: its own answer, including a 403, is then the truth.
func (c *Client) checkClusterScope(ctx context.Context) error {
	ns, err := c.serverScope(ctx)
	if err != nil || ns == "" {
		return nil
	}
	return core.NewAPIError(core.ErrUnsupported, 0,
		"the server manages namespace "+ns+" only and cannot list all namespaces")
}

// managedNamespace asks the server whether it is scoped to one namespace. A
// failure is not an error for the caller: it only means this shortcut is
// unavailable and the list has to be derived instead.
func (c *Client) managedNamespace(ctx context.Context) (string, error) {
	body, err := c.getBody(ctx, endpointInfo, "/api/v1/info", nil)
	if err != nil {
		return "", err
	}
	var info infoResponse
	if err := json.Unmarshal(body, &info); err != nil {
		return "", core.WrapAPIError(core.ErrProtocol, 0, "info: unparseable response", err)
	}
	return sanitizeLine(info.ManagedNamespace), nil
}
