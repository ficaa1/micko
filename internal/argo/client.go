// Package argo implements core.Reader against the Argo Server v4.1.2 REST
// API.
//
//   - It uses the standard library only, with no Argo or Kubernetes client.
//   - It never retries: Execute writes, and a retried write could act twice.
//   - Tokens never appear in URLs, errors or logs; the Authorization header
//     is rebuilt per request so credentials can rotate.
//   - Redirects are rejected so credentials never reach another origin, and
//     TLS verification is on unless disabled.
package argo

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/ficaa1/micko/internal/auth"
	"github.com/ficaa1/micko/internal/core"
	"github.com/ficaa1/micko/internal/diagnostics"
)

// Client is the production core.Reader. It is safe for concurrent use.
type Client struct {
	// base is the server base URL, scheme://host[/prefix]; endpoint paths are
	// appended verbatim.
	base *url.URL
	// tokenFn reloads credential material per request (rotation support).
	// Never stored, never logged.
	tokenFn         func(context.Context) (string, error)
	invalidateToken func(string)
	kube            Kubernetes
	// tokenSource describes where credentials come from ("env var FOO",
	// "token file /path") for sanitized error guidance — names only,
	// never values.
	tokenSource string
	// caFile records the CA bundle path for error guidance only.
	caFile string
	// insecureSkipTLSVerify mirrors the explicit user opt-in.
	insecureSkipTLSVerify bool
	// resolveBase, when set, returns the currently valid base URL. A managed
	// port-forward re-binds an ephemeral loopback port on every recovery, so
	// a base captured once at startup goes stale. Resolving per request keeps
	// the transport pointed at the owned endpoint across reconnects while the
	// configured scheme, path prefix and TLS material stay fixed.
	resolveBase func() string
	// unaryHTTP performs non-streaming requests (HTTP/2 enabled for
	// multiplexing over TLS/port-forwards); streamHTTP keeps HTTP/1.1 for
	// long-lived watch, event, and log streams. Redirects are rejected on both.
	unaryHTTP  *http.Client
	streamHTTP *http.Client
	// clock enables deterministic Retry-After parsing in tests.
	now func() time.Time
	// userAgent is the resolved User-Agent header value.
	userAgent string
	// unaryTimeout bounds one non-streaming request end to end.
	unaryTimeout time.Duration
	diagnostics  *diagnostics.Sink

	// scopeMu guards the cached answer and in-flight call of serverScope.
	// scopeKnown is set only by a successful answer, so a failed lookup is
	// retried next time.
	scopeMu    sync.Mutex
	scopeKnown bool
	scopeNS    string
	scopeWait  chan struct{}
	scopeErr   error
}

// assert the frozen read and optional fast-path contracts are satisfied.
var (
	_ core.Reader        = (*Client)(nil)
	_ core.GateScanner   = (*Client)(nil)
	_ core.SummaryReader = (*Client)(nil)
	_ core.NodesReader   = (*Client)(nil)
)

// Options configures the client. All credential material flows through a
// callback; no token field exists on this struct.
type Options struct {
	Server  string // full base URL including any path prefix
	TokenFn func(context.Context) (string, error)
	// InvalidateToken discards a cached credential rejected by the server.
	InvalidateToken func(string)
	// Kubernetes reads live resources when Argo denies access.
	Kubernetes Kubernetes
	// TokenSource is the sanitized description used in error messages
	// ("token file /path", "env var ARGO_TOKEN"). Empty means unknown.
	TokenSource string
	CAFile      string
	// InsecureSkipTLSVerify must be set only from an explicit user opt-in;
	// when true, verification is disabled and a permanent UI warning is the
	// caller's obligation.
	InsecureSkipTLSVerify bool
	// Now overrides time.Now for deterministic Retry-After parsing.
	Now func() time.Time
	// DialTimeout bounds opening the connection (default 10s). Streaming
	// reads are NOT bounded by it.
	DialTimeout time.Duration
	// ResolveServer optionally supplies the live base URL per request. It
	// must return an endpoint equivalent to Server (same scheme and path
	// prefix); only the host and port may change, as they do when a managed
	// port-forward recovers onto a new ephemeral local port. An empty or
	// unparseable return fails the request: the previous port is released
	// when the forward drops, so reusing it would send the request, and the
	// credential with it, to whatever now listens there.
	ResolveServer func() string
	// UserAgent is sent on every request; the caller owns the version
	// string. Empty falls back to defaultUserAgent.
	UserAgent string
	// RequestTimeout bounds one non-streaming request end to end,
	// including reading the body. Empty uses unaryTimeout. Streaming calls
	// ignore it.
	RequestTimeout time.Duration
	// Diagnostics receives request timings; nil disables tracing.
	Diagnostics *diagnostics.Sink
}

// defaultUserAgent carries no version: a wrong version is worse than none.
const defaultUserAgent = "micko"

// NewClient validates the URL contract and builds the transport.
func NewClient(opts Options) (*Client, error) {
	if opts.Server == "" {
		return nil, fmt.Errorf("argo client: server endpoint missing")
	}
	u, err := url.Parse(opts.Server)
	if err != nil {
		return nil, fmt.Errorf("argo client: parse server URL: %w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, fmt.Errorf("argo client: server URL scheme %q rejected: only http/https allowed", u.Scheme)
	}
	if u.User != nil {
		return nil, fmt.Errorf("argo client: server URL userinfo rejected")
	}
	if u.Host == "" {
		return nil, fmt.Errorf("argo client: server URL host missing")
	}
	for k := range u.Query() {
		lk := strings.ToLower(k)
		if strings.Contains(lk, "token") || strings.Contains(lk, "password") ||
			strings.Contains(lk, "secret") || strings.Contains(lk, "credential") ||
			lk == "api_key" || lk == "apikey" || lk == "authorization" {
			return nil, fmt.Errorf("argo client: server URL query parameter %q looks like a credential and is rejected", k)
		}
	}
	if opts.TokenFn == nil {
		return nil, fmt.Errorf("argo client: credential source (TokenFn) required")
	}

	dialTimeout := opts.DialTimeout
	if dialTimeout <= 0 {
		dialTimeout = 10 * time.Second
	}

	tlsCfg := &tls.Config{InsecureSkipVerify: opts.InsecureSkipTLSVerify, MinVersion: tls.VersionTLS12} //nolint:gosec // explicit user opt-in only
	if !opts.InsecureSkipTLSVerify && opts.CAFile != "" {
		pemData, err := os.ReadFile(opts.CAFile)
		if err != nil {
			return nil, fmt.Errorf("argo client: read caFile: %w", err)
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pemData) {
			return nil, fmt.Errorf("argo client: caFile %q contains no PEM certificates", opts.CAFile)
		}
		tlsCfg.RootCAs = pool
	}

	newTransport := func(allowHTTP2 bool) *http.Transport {
		return &http.Transport{
			Proxy:               http.ProxyFromEnvironment,
			DialContext:         (&net.Dialer{Timeout: dialTimeout, KeepAlive: 30 * time.Second}).DialContext,
			MaxIdleConns:        32,
			MaxIdleConnsPerHost: 16,
			IdleConnTimeout:     120 * time.Second,
			TLSHandshakeTimeout: dialTimeout,
			ForceAttemptHTTP2:   allowHTTP2,
			TLSClientConfig:     tlsCfg.Clone(),
		}
	}

	// Redirects are rejected via CheckRedirect returning an error; any
	// credentials attached to the outstanding request are therefore never
	// re-sent to the redirect target.
	noRedirect := func(req *http.Request, via []*http.Request) error {
		return errRedirected{code: httpRespCodeFromRedirect(req.Response)}
	}
	unaryClient := &http.Client{Transport: newTransport(true), CheckRedirect: noRedirect}
	// Streaming responses stay on HTTP/1.1 so proxies and port-forwards flush
	// line by line without HTTP/2 buffering.
	streamClient := &http.Client{Transport: newTransport(false), CheckRedirect: noRedirect}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	userAgent := opts.UserAgent
	if userAgent == "" {
		userAgent = defaultUserAgent
	}
	return &Client{
		base:                  u,
		tokenFn:               opts.TokenFn,
		invalidateToken:       opts.InvalidateToken,
		kube:                  opts.Kubernetes,
		tokenSource:           opts.TokenSource,
		caFile:                opts.CAFile,
		insecureSkipTLSVerify: opts.InsecureSkipTLSVerify,
		unaryHTTP:             unaryClient,
		streamHTTP:            streamClient,
		now:                   now,
		resolveBase:           opts.ResolveServer,
		unaryTimeout:          opts.RequestTimeout,
		userAgent:             userAgent,
		diagnostics:           opts.Diagnostics,
	}, nil
}

// errRedirected marks a rejected redirect hop.
type errRedirected struct{ code int }

func (e errRedirected) Error() string {
	if e.code == 0 {
		return "server redirected the request"
	}
	return fmt.Sprintf("server redirected the request (HTTP %d)", e.code)
}

func httpRespCodeFromRedirect(resp *http.Response) int {
	if resp == nil {
		return 0
	}
	return resp.StatusCode
}

// baseURL returns the base URL to use for the next request. It preserves the
// configured scheme, path prefix and userinfo-free contract: only host and
// port are adopted from the resolver.
//
// A resolver that cannot name an endpoint fails the request. The endpoint it
// resolves is a local forwarded port, and the previous one is released as
// soon as the forward drops: the operating system is free to hand that port
// to any other program. Falling back to it would send a request, and with
// it a bearer token, to whatever now listens there.
func (c *Client) baseURL() (*url.URL, error) {
	if c.resolveBase == nil {
		return c.base, nil
	}
	raw := c.resolveBase()
	if raw == "" {
		return nil, core.NewAPIError(core.ErrUnavailable, 0,
			"server endpoint is not available (the connection is being re-established)")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil {
		return nil, core.NewAPIError(core.ErrUnavailable, 0,
			"server endpoint is not usable")
	}
	next := *c.base
	next.Host = u.Host
	return &next, nil
}

// Close releases idle connections after requests have stopped.
func (c *Client) Close() {
	c.unaryHTTP.CloseIdleConnections()
	c.streamHTTP.CloseIdleConnections()
}

// setAuthorization attaches the bearer credential. An empty token means the
// deployment authenticates by another means (for example an Argo server run
// with --auth-mode=server), so no header is sent at all: an empty "Bearer "
// value is malformed and some gateways reject it outright.
func setAuthorization(req *http.Request, token string) {
	token = auth.BearerToken(token)
	if token == "" {
		return
	}
	req.Header.Set("Authorization", "Bearer "+token)
}

// newRequest builds an authenticated GET to the appended path.
func (c *Client) newRequest(ctx context.Context, path string, query url.Values) (*http.Request, error) {
	base, err := c.baseURL()
	if err != nil {
		return nil, err
	}
	target := *base
	target.Path = strings.TrimSuffix(base.Path, "/") + path
	target.RawQuery = query.Encode()
	token, err := c.readToken(ctx)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequest(http.MethodGet, target.String(), nil)
	if err != nil {
		return nil, core.ErrProtocalf("building request: %v", err)
	}
	setAuthorization(req, token)
	req.Header.Set("User-Agent", c.userAgent)
	// No Accept header: it would hint at SSE, and the gateway ignores it.
	return req, nil
}

func (c *Client) readToken(ctx context.Context) (string, error) {
	token, err := c.tokenFn(ctx)
	if err != nil {
		return "", core.ErrUnauthenticatedf("reading credentials from %s: %s", c.describeTokenSource(), sanitizeLine(err.Error()))
	}
	return token, nil
}

func (c *Client) describeTokenSource() string {
	if c.tokenSource != "" {
		return c.tokenSource
	}
	return "configured credential source"
}

func (c *Client) httpClient(ep endpoint) *http.Client {
	switch ep {
	case endpointWatch, endpointEvents, endpointLogs:
		return c.streamHTTP
	default:
		return c.unaryHTTP
	}
}

// do returns a response with an open body; the caller must close it.
func (c *Client) do(ctx context.Context, req *http.Request, ep endpoint) (*http.Response, error) {
	resp, err := c.send(ctx, req, ep)
	if err != nil || resp.StatusCode != http.StatusUnauthorized || c.invalidateToken == nil {
		return resp, err
	}
	rejected := strings.TrimPrefix(req.Header.Get("Authorization"), "Bearer ")
	c.invalidateToken(rejected)
	if req.Method != http.MethodGet {
		return resp, nil
	}
	token, err := c.readToken(ctx)
	if err != nil {
		_ = resp.Body.Close()
		return nil, err
	}
	fresh := auth.BearerToken(token)
	if fresh == "" || fresh == rejected {
		return resp, nil
	}
	_ = resp.Body.Close()
	retry := req.Clone(ctx)
	retry.Header.Set("Authorization", "Bearer "+fresh)
	resp, err = c.send(ctx, retry, ep)
	if err == nil && resp.StatusCode == http.StatusUnauthorized {
		c.invalidateToken(fresh)
	}
	return resp, err
}

func (c *Client) send(ctx context.Context, req *http.Request, ep endpoint) (*http.Response, error) {
	timer := c.startTimer(ep)
	req = req.WithContext(timer.trace(ctx))
	resp, err := c.httpClient(ep).Do(req)
	if err != nil {
		timer.fail()
		var rerr errRedirected
		if errors.As(err, &rerr) {
			return nil, core.ErrProtocalf(
				"server attempted a redirect; refusing (credentials must never be sent to another origin); explain the response to your administrator (no credentials leaked)")
		}
		// Distinguish TLS failures from other transport errors for guidance
		// (name the problem class, not a raw dump).
		msg := err.Error()
		// Only an https request can fail a TLS handshake. Classifying a plain
		// http failure as a certificate problem sends the operator after the
		// wrong cause; a dead port-forward is the usual real reason.
		if req.URL != nil && req.URL.Scheme == "https" && isTLSFailure(msg) {
			return nil, core.WrapAPIError(core.ErrUnavailable, 0, fmt.Sprintf("TLS handshake with server failed: %s (check server certificate or configured caFile %s)", sanitizeLine(msg), c.caFileOr("none")), err)
		}
		return nil, core.WrapAPIError(core.ErrUnavailable, 0, fmt.Sprintf("server unreachable: %s", sanitizeLine(msg)), err)
	}
	timer.track(ctx, resp)
	// No redirect hop may ever carry our credentials.
	// A 3xx served as a *final* answer without a redirect hop (unusual
	// gateway/proxy behavior) is still readable — but its Location, if
	// present, must never be followed by us.
	if resp.StatusCode >= 300 && resp.StatusCode < 400 && resp.Header.Get("Location") != "" {
		drainAndClose(resp.Body)
		return nil, core.ErrProtocalf(
			"server responded HTTP %d with a redirect target; refusing to follow (credentials must never be sent to another origin); explain the response to your administrator", resp.StatusCode)
	}
	return resp, nil
}

func (c *Client) caFileOr(def string) string {
	if c.caFile != "" {
		return c.caFile
	}
	if c.insecureSkipTLSVerify {
		return "(insecure-skip-tls-verify is ON)"
	}
	return def
}

func isTLSFailure(msg string) bool {
	l := strings.ToLower(msg)
	for _, p := range []string{"tls:", "x509", "certificate", "handshake"} {
		if strings.Contains(l, p) {
			return true
		}
	}
	return false
}

// errorEnvelope is the gateway's unary error, {"code":N,"message":"..."};
// "error" and "details" are tolerated too.
type errorEnvelope struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Error   string `json:"error"`
	Details any    `json:"details"`
}

// grpcHTTPStatus is the HTTP status the gateway maps a gRPC code to, for
// in-band stream errors that carry no HTTP status.
func grpcHTTPStatus(code int) int {
	// Subset covering the codes the streams may emit (gateway v1.16.0
	// runtime.HTTPStatusFromCode).
	switch code {
	case 3: // InvalidArgument
		return 400
	case 5: // NotFound
		return 404
	case 6: // AlreadyExists
		return 409
	case 7: // PermissionDenied
		return 403
	case 8: // ResourceExhausted
		return 429
	case 12: // Unimplemented
		return 501
	case 14: // Unavailable
		return 503
	case 16: // Unauthenticated
		return 401
	case 1: // Canceled
		return 408
	case 4: // DeadlineExceeded
		return 504
	case 13: // Internal
		return 500
	default:
		return 500
	}
}

// classifyInBand maps a gRPC code from an in-band error envelope to a kind
// and the HTTP status the gateway would have used (kept for message
// context only; APIError.Status stays 0 per the frozen contract).
func classifyInBand(code int) (core.ErrorKind, int) {
	st := grpcHTTPStatus(code)
	return core.KindOf(st), st
}

// mapHTTPError builds a typed APIError from a non-200 response. The server's
// message passes through and nothing secret is added. now parses an HTTP-date
// Retry-After; nil means time.Now.
func mapHTTPError(resp *http.Response, method, path string, body []byte, rawErr error, now func() time.Time) *core.APIError {
	if now == nil {
		now = time.Now
	}
	status := resp.StatusCode
	// Login page / reverse proxy interception can
	// appear at any status (200 through 503 from SSO gateways). HTML
	// bodies get unauthenticated-style guidance with the content type
	// named, never retry-looped.
	if status != http.StatusForbidden && isHTMLBody(body, resp) {
		return core.NewAPIError(core.ErrUnauthenticated, http.StatusUnauthorized,
			"server returned an HTML page instead of API data (content-type "+
				sanitizeLine(headerGet(resp, "Content-Type"))+
				"); this endpoint expects interactive browser login — configure a server/service-account token; do not retry automatically")
	}
	env := errorEnvelope{}
	if isJSONBody(body, resp) {
		_ = json.Unmarshal(body, &env)
	}
	message := env.Message
	if message == "" {
		message = env.Error
	}
	if message == "" {
		message = fmt.Sprintf("%s %s failed", method, path)
	}
	if resp.Request != nil {
		if token, ok := strings.CutPrefix(resp.Request.Header.Get("Authorization"), "Bearer "); ok && token != "" {
			message = strings.ReplaceAll(message, token, "[REDACTED]")
		}
	}
	ae := core.NewAPIError(core.KindOf(status), status, redactMessage(message))
	if status == http.StatusTooManyRequests {
		ae.RetryAfter = retryAfterOf(resp, now)
	}
	if rawErr != nil {
		ae.Err = rawErr
	}
	return ae
}

func headerGet(resp *http.Response, key string) string {
	if resp == nil {
		return "" // byte-only probes (stream parser) pass nil resp
	}
	v := resp.Header.Get(key)
	return strings.TrimSpace(v)
}

// isJSONBody decides whether the error body should be JSON-decoded. The
// byte probe wins: real deployments may omit or lie about Content-Type
// (Go's server sniffs a JSON error body as text/plain; an SSO proxy may
// label JSON as text/html).
func isJSONBody(body []byte, resp *http.Response) bool {
	if len(body) == 0 {
		return false
	}
	if looksLikeJSON(body) {
		return true
	}
	ct := strings.ToLower(headerGet(resp, "Content-Type"))
	return ct != "" && strings.Contains(ct, "json")
}

func looksLikeJSON(body []byte) bool {
	i := 0
	for i < len(body) && (body[i] == ' ' || body[i] == '	' || body[i] == '\r' || body[i] == '\n') {
		i++
	}
	return i < len(body) && (body[i] == '{' || body[i] == '[')
}

// isHTMLBody reports whether the body is an HTML login/interception page.
func isHTMLBody(body []byte, resp *http.Response) bool {
	if ct := strings.ToLower(headerGet(resp, "Content-Type")); strings.Contains(ct, "text/html") {
		return true
	}
	if len(body) == 0 {
		return false
	}
	head := body
	if len(head) > 1024 {
		head = head[:1024]
	}
	s := strings.ToLower(string(head))
	return strings.Contains(s, "<html") || strings.Contains(s, "<!doctype html") ||
		(strings.Contains(s, "<form") && strings.Contains(s, "login"))
}

// readBody drains up to 64 KiB of an error response for message extraction.
func readBody(r io.Reader) []byte {
	if r == nil {
		return nil
	}
	b, _ := io.ReadAll(io.LimitReader(r, 64*1024))
	return b
}

// drainAndClose finishes reading (so the connection may be reused) and
// closes the body.
func drainAndClose(body io.ReadCloser) {
	if body == nil {
		return
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(body, 1<<20))
	_ = body.Close()
}

// listFields is the projection the list request asks the server for.
//
// A workflow object carries its whole definition: spec, storedTemplates,
// storedWorkflowTemplateSpec and the node map dwarf the fields a summary row
// needs. A page of a hundred of them is megabytes, fetched again on every
// poll, and over a port-forward that is the whole load time.
//
// The node map is left out here and fetched by the gate scan below for the
// few workflows it can still say something about. It cannot be narrowed by
// projection: its keys are node IDs, so a status.nodes.<field> path would
// name one node called <field>.
//
// A server that does not honour the parameter answers with the full objects,
// which decode exactly as before.
var listFields = strings.Join([]string{
	"metadata.continue",
	"metadata.resourceVersion",
	"items.metadata.name",
	"items.metadata.namespace",
	"items.metadata.uid",
	"items.metadata.resourceVersion",
	"items.metadata.labels",
	"items.metadata.annotations",
	"items.metadata.creationTimestamp",
	"items.spec.suspend",
	"items.spec.arguments.parameters",
	"items.status.phase",
	"items.status.message",
	"items.status.startedAt",
	"items.status.finishedAt",
	"items.status.progress",
	"items.status.estimatedDuration",
}, ",")

// gateFields is the projection of the gate scan: an identity and the node
// map the Suspend marker is read from.
var gateFields = strings.Join([]string{
	"metadata.continue",
	"items.metadata.uid",
	"items.status.nodes",
}, ",")

// incompleteSelector selects the workflows that can still be waiting for a
// human. Argo labels a workflow completed when it reaches a terminal phase,
// and a finished workflow never holds a running Suspend node, so the node
// maps of the history are never downloaded.
const incompleteSelector = "workflows.argoproj.io/completed!=true"

const gatePageSize = 500

// List collects one page. An empty q.Namespace lists every namespace the
// token may read: the path keeps its trailing slash, /api/v1/workflows/,
// because Argo's route matches that with an empty namespace and does not
// match /api/v1/workflows at all.
func (c *Client) List(ctx context.Context, q core.Query) (core.Page, error) {
	ctx, cancel := c.withUnaryDeadline(ctx)
	defer cancel()
	if q.Namespace == "" {
		if err := c.checkClusterScope(ctx); err != nil {
			return core.Page{}, err
		}
	}
	path := "/api/v1/workflows/" + url.PathEscape(q.Namespace)
	query := url.Values{}
	if q.Limit > 0 {
		// listOptions.limit is a string-encoded integer on the wire.
		query.Set("listOptions.limit", fmt.Sprintf("%d", q.Limit))
	}
	fallback := kubeRead{resource: "workflows", namespace: q.Namespace}
	if q.Continue != "" {
		token := q.Continue
		if c.kube != nil {
			token, fallback.fromKube = strings.CutPrefix(token, "kube:")
			if !fallback.fromKube {
				token = strings.TrimPrefix(token, "argo:")
			}
		}
		query.Set("listOptions.continue", token)
	}
	if q.LabelSelector != "" {
		query.Set("listOptions.labelSelector", q.LabelSelector)
	}
	query.Set("fields", listFields)
	page := core.Page{HasGateData: true}
	err := c.readList(ctx, endpointList, path, query, &fallback, q.Limit, func(body []byte) (string, error) {
		batch, err := decodeListPage(body)
		if err != nil {
			return "", core.WrapAPIError(core.ErrProtocol, 0, "list: unparseable response (protocol mismatch; see docs/development.md)", err)
		}
		page.Items = append(page.Items, batch.Items...)
		page.HasGateData = page.HasGateData && fallback.fromKube && batch.HasGateData
		page.ResourceVersion, page.Continue = batch.ResourceVersion, batch.Continue
		return batch.Continue, nil
	})
	if err != nil {
		return core.Page{}, err
	}
	if page.Continue != "" && c.kube != nil {
		// Tag both sources so an opaque Argo token can never select Kubernetes.
		if fallback.fromKube {
			page.Continue = "kube:" + page.Continue
		} else {
			page.Continue = "argo:" + page.Continue
		}
	}
	if !q.SkipGateScan && !page.HasGateData {
		if err := c.markSuspended(ctx, q, &page); err != nil {
			return core.Page{}, err
		}
		page.HasGateData = true
	}
	return page, nil
}

// hasUnmarkedIncomplete reports whether items contains any workflow that is
// not finished and not already marked suspended via spec.suspend.
func hasUnmarkedIncomplete(items []core.Summary) bool {
	for _, it := range items {
		if !core.FinishedPhase(it.Phase) && !it.Suspended {
			return true
		}
	}
	return false
}

// markSuspended fills Summary.Suspended for the page from a second, narrow
// request when the page contains any incomplete workflow not already marked.
func (c *Client) markSuspended(ctx context.Context, q core.Query, page *core.Page) error {
	if !hasUnmarkedIncomplete(page.Items) {
		return nil
	}
	suspended, err := c.SuspendedUIDs(ctx, q.Namespace, q.LabelSelector)
	if err != nil {
		return err
	}
	for i := range page.Items {
		if suspended[page.Items[i].Ref.UID] {
			page.Items[i].Suspended = true
		}
	}
	return nil
}

// SuspendedUIDs scans incomplete workflows in namespace (all namespaces when
// empty) and returns the UIDs holding a running Suspend node.
func (c *Client) SuspendedUIDs(ctx context.Context, namespace, labelSelector string) (map[string]bool, error) {
	ctx, cancel := c.withUnaryDeadline(ctx)
	defer cancel()
	if c.kube != nil && namespace == "" {
		if err := c.checkClusterScope(ctx); err != nil {
			return nil, err
		}
	}
	selector := incompleteSelector
	if labelSelector != "" {
		// A comma-separated selector is an AND of its requirements.
		selector = labelSelector + "," + incompleteSelector
	}
	path := "/api/v1/workflows/" + url.PathEscape(namespace)
	query := url.Values{
		"listOptions.limit":         []string{fmt.Sprintf("%d", gatePageSize)},
		"listOptions.labelSelector": []string{selector},
		"fields":                    []string{gateFields},
	}
	fallback := kubeRead{resource: "workflows", namespace: namespace}
	suspended := make(map[string]bool)
	err := c.readList(ctx, endpointGate, path, query, &fallback, 0, func(body []byte) (string, error) {
		next, err := decodeSuspendedUIDs(body, suspended)
		if err != nil {
			return "", core.WrapAPIError(core.ErrProtocol, 0, "list: unparseable gate scan (protocol mismatch; see docs/development.md)", err)
		}
		return next, nil
	})
	if err != nil {
		return nil, err
	}
	return suspended, nil
}

// maxBodyBytes bounds a unary response body. List and Get answers are small;
// anything past this is not a workflow list.
const maxBodyBytes = 16 * 1024 * 1024

// readAllBody reads a bounded response body and reports what went wrong.
//
// It reads one byte past the limit so a body that is exactly the limit is
// distinguishable from one that was cut short. A read error is returned
// rather than dropped: a connection that dies mid-body leaves valid-looking
// bytes, and reporting that as a parse failure sends the reader after a
// protocol mismatch that never happened.
func readAllBody(r io.Reader) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, maxBodyBytes+1))
	if err != nil {
		return b, core.WrapAPIError(core.ErrUnavailable, 0, fmt.Sprintf("reading the response body failed: %s", sanitizeLine(err.Error())), err)
	}
	if len(b) > maxBodyBytes {
		return b[:maxBodyBytes], core.ErrProtocalf("response body is larger than %d bytes", maxBodyBytes)
	}
	return b, nil
}

// unaryTimeout bounds a whole non-streaming request: connection, headers and
// body. Streaming calls (logs, watch) never use it.
const unaryTimeout = 30 * time.Second

// withUnaryDeadline bounds ctx for one non-streaming request. A caller that
// set its own deadline keeps it.
func (c *Client) withUnaryDeadline(ctx context.Context) (context.Context, context.CancelFunc) {
	if _, ok := ctx.Deadline(); ok {
		return context.WithCancel(ctx)
	}
	d := c.unaryTimeout
	if d <= 0 {
		d = unaryTimeout
	}
	return context.WithTimeout(ctx, d)
}

// summaryFields projects only the summary and Suspend-gate fields needed for
// action preflight/read-back and watched-workflow checks.
var summaryFields = strings.Join([]string{
	"metadata.name",
	"metadata.namespace",
	"metadata.uid",
	"metadata.resourceVersion",
	"metadata.labels",
	"metadata.annotations",
	"metadata.creationTimestamp",
	"spec.suspend",
	"spec.arguments.parameters",
	"status.phase",
	"status.message",
	"status.startedAt",
	"status.finishedAt",
	"status.progress",
	"status.estimatedDuration",
	"status.nodes",
}, ",")

// nodesFields projects only the identity, pod naming annotation, and node map
// needed to label workflow-wide log lines by step name.
const nodesFields = "metadata.name,metadata.namespace,metadata.uid,metadata.annotations,status.nodes,status.compressedNodes,status.offloadNodeStatusVersion"

func (c *Client) Get(ctx context.Context, ref core.Ref) (core.Workflow, error) {
	return c.getWorkflow(ctx, ref, "")
}

// GetSummary reads a workflow's summary without template definitions.
func (c *Client) GetSummary(ctx context.Context, ref core.Ref) (core.Summary, error) {
	wf, err := c.getWorkflow(ctx, ref, summaryFields)
	if err != nil {
		return core.Summary{}, err
	}
	return wf.Summary, nil
}

// GetNodes reads a workflow's identity and node map without its spec.
func (c *Client) GetNodes(ctx context.Context, ref core.Ref) (core.Workflow, error) {
	return c.getWorkflow(ctx, ref, nodesFields)
}

func (c *Client) getWorkflow(ctx context.Context, ref core.Ref, fields string) (core.Workflow, error) {
	ctx, cancel := c.withUnaryDeadline(ctx)
	defer cancel()
	path := "/api/v1/workflows/" + url.PathEscape(ref.Namespace) + "/" + url.PathEscape(ref.Name)
	query := url.Values{}
	if ref.UID != "" {
		// The UID lets the server fall back to the archive for a same-name workflow.
		query.Set("uid", ref.UID)
	}
	if fields != "" {
		query.Set("fields", fields)
	}
	body, denied, err := c.tryArgo(ctx, endpointGet, path, query, ref.Namespace != "" && ref.Name != "")
	if err != nil {
		return core.Workflow{}, err
	}
	if denied {
		path, err := kubePath("workflows", ref.Namespace, ref.Name, nil)
		if err != nil {
			return core.Workflow{}, err
		}
		body, err = c.kube.Get(ctx, path)
		if err != nil {
			return core.Workflow{}, err
		}
	}
	wf, err := decodeWorkflowDetail(body)
	if err != nil {
		return core.Workflow{}, core.WrapAPIError(core.ErrNotFound, http.StatusNotFound,
			fmt.Sprintf("workflow %s/%s not found", ref.Namespace, ref.Name), nil)
	}
	// UID mismatch is same-name replacement detection:
	// returned UID differs from the requested one ⇒ typed conflict, never
	// silently swapped.
	if ref.UID != "" && wf.Summary.Ref.UID != ref.UID {
		return core.Workflow{}, core.ErrConflictf(
			"workflow %s/%s: response UID %q does not match selected UID %q (same-name replacement?) — reselect the workflow",
			ref.Namespace, ref.Name, wf.Summary.Ref.UID, ref.UID)
	}
	return wf, nil
}

// sanitizeLine strips control characters from text embedded into error
// messages so server-provided strings cannot inject terminal sequences or
// log-forgery newlines, the same protection every other surface gets.
func sanitizeLine(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r == '\n' || r == '\r' || (r >= 0x00 && r <= 0x1F) || (r >= 0x7F && r <= 0x9F) {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}
