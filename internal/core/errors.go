package core

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"
)

// ErrResponseTooLarge allows a list reader to retry with a smaller page.
var ErrResponseTooLarge = errors.New("response too large")

// ErrKubeAccess distinguishes a fallback context's denial from an Argo login failure.
var ErrKubeAccess = errors.New("Kubernetes access denied")

// ErrorKind classifies a server or transport failure for UI state selection.
type ErrorKind string

const (
	// ErrUnauthenticated: HTTP 401 / auth challenge. Do not retry; surface
	// token guidance.
	ErrUnauthenticated ErrorKind = "unauthenticated"
	// ErrForbidden: HTTP 403, authoritative; action availability is only
	// advisory.
	ErrForbidden ErrorKind = "forbidden"
	// ErrNotFound: the resource is absent from both live and archived data.
	ErrNotFound ErrorKind = "not_found"
	// ErrConflict: HTTP 409 (AlreadyExists); not expected on reads.
	ErrConflict ErrorKind = "conflict"
	// ErrRateLimited: HTTP 429 or a watch ending with a rate-limit response.
	ErrRateLimited ErrorKind = "rate_limited"
	// ErrUnavailable: 503/504/408 or network-level failure; transient,
	// bounded backoff ok.
	ErrUnavailable ErrorKind = "unavailable"
	// ErrInvalid: HTTP 400, including invalid selectors or timestamps.
	ErrInvalid ErrorKind = "invalid"
	// ErrUnsupported: HTTP 501, feature disabled server-side.
	ErrUnsupported ErrorKind = "unsupported"
	// ErrProtocol: malformed wire data in an otherwise successful response.
	ErrProtocol ErrorKind = "protocol"
)

// APIError is the frozen typed error returned by every Reader failure.
// Message is already sanitized: it must never contain credentials, and it
// names the affected resource/endpoint, not the token source secret value
// (error messages identify the source variable/file, never the
// secret).
type APIError struct {
	Kind    ErrorKind
	Message string
	// Status is the HTTP status when one applied; 0 for stream and transport errors.
	Status int
	// RetryAfter is the server-requested delay from a Retry-After header
	// (seconds form or HTTP-date form); nil when absent.
	RetryAfter *time.Duration
	// Err is the wrapped cause, if any. Its Error() is never included
	// automatically — Message stays the single sanitized surface.
	Err error
}

func (e *APIError) Error() string {
	if e == nil {
		return "<nil>"
	}
	if e.Status != 0 {
		return fmt.Sprintf("%s: %s (HTTP %d)", e.Kind, e.Message, e.Status)
	}
	return fmt.Sprintf("%s: %s", e.Kind, e.Message)
}

func (e *APIError) Unwrap() error { return e.Err }

// NewAPIError builds an APIError with a sanitized message.
func NewAPIError(kind ErrorKind, status int, message string) *APIError {
	return &APIError{Kind: kind, Status: status, Message: message}
}

// WrapAPIError attaches a cause; the cause is never printed by Error().
func WrapAPIError(kind ErrorKind, status int, message string, cause error) *APIError {
	return &APIError{Kind: kind, Status: status, Message: message, Err: cause}
}

func KubeAccessError(kind ErrorKind) *APIError {
	message := "check the fallback kube context's permissions"
	if kind == ErrUnauthenticated {
		message = "sign in to the fallback kube context"
	}
	return WrapAPIError(kind, 0, message, ErrKubeAccess)
}

// KindOf maps an HTTP status to its ErrorKind.
func KindOf(status int) ErrorKind {
	switch status {
	case http.StatusUnauthorized:
		return ErrUnauthenticated
	case http.StatusForbidden:
		return ErrForbidden
	case http.StatusNotFound:
		return ErrNotFound
	case http.StatusConflict:
		return ErrConflict
	case http.StatusTooManyRequests:
		return ErrRateLimited
	case http.StatusBadRequest:
		return ErrInvalid
	case http.StatusNotImplemented:
		return ErrUnsupported
	case http.StatusServiceUnavailable, http.StatusGatewayTimeout,
		http.StatusRequestTimeout:
		return ErrUnavailable
	default:
		if status >= 500 {
			return ErrUnavailable
		}
		return ErrProtocol
	}
}

// ParseRetryAfter interprets a Retry-After header value (delay-seconds or
// HTTP-date). It returns nil for empty/invalid input; negative results are
// clamped to zero. Parsing never fails a request.
func ParseRetryAfter(v string, now time.Time) *time.Duration {
	if v == "" {
		return nil
	}
	if secs, err := strconv.Atoi(v); err == nil {
		if secs < 0 {
			secs = 0
		}
		d := time.Duration(secs) * time.Second
		return &d
	}
	if t, err := http.ParseTime(v); err == nil {
		d := t.Sub(now)
		if d < 0 {
			d = 0
		}
		return &d
	}
	return nil
}

func ErrUnauthenticatedf(format string, args ...any) *APIError {
	return NewAPIError(ErrUnauthenticated, http.StatusUnauthorized, fmt.Sprintf(format, args...))
}

func ErrNotFoundf(format string, args ...any) *APIError {
	return NewAPIError(ErrNotFound, http.StatusNotFound, fmt.Sprintf(format, args...))
}

// AsAPIError extracts an *APIError from an error chain, else nil.
func AsAPIError(err error) *APIError {
	var ae *APIError
	if errors.As(err, &ae) {
		return ae
	}
	return nil
}
