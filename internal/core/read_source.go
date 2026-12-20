package core

import (
	"context"
	"sync/atomic"
)

// ReadSource records why one operation switched to Kubernetes, including quiet watches.
type ReadSource struct{ reason atomic.Pointer[ErrorKind] }

type readSourceKey struct{}

func (s *ReadSource) Track(ctx context.Context) context.Context {
	return context.WithValue(ctx, readSourceKey{}, s)
}

func ReportKubeFallback(ctx context.Context, reason ErrorKind) {
	if s, ok := ctx.Value(readSourceKey{}).(*ReadSource); ok {
		s.reason.CompareAndSwap(nil, &reason)
	}
}

func (s *ReadSource) FallbackReason() ErrorKind {
	if s != nil {
		if reason := s.reason.Load(); reason != nil {
			return *reason
		}
	}
	return ""
}
