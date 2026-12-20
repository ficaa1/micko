package kube

import (
	"context"
	"errors"
	"io"
	"os/exec"
	"strings"
	"time"

	"github.com/ficaa1/micko/internal/core"
)

// API reads the Kubernetes API through kubectl, which owns all credential handling.
type API struct {
	Context string
}

func (a API) ContextName() string { return a.Context }

func (a API) Get(ctx context.Context, path string) ([]byte, error) {
	const limit = 16 << 20
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var data []byte
	err := a.Stream(ctx, path, func(r io.Reader) error {
		var err error
		data, err = io.ReadAll(io.LimitReader(r, limit+1))
		if err != nil {
			return core.NewAPIError(core.ErrUnavailable, 0, "could not read kubectl output")
		}
		if len(data) > limit {
			return core.ErrProtocalf("Kubernetes response exceeds 16 MiB")
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return data, nil
}

func (a API) Stream(ctx context.Context, path string, consume func(io.Reader) error) error {
	if a.Context == "" {
		return core.ErrInvalidf("a fallback kube context is required")
	}
	child, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := exec.CommandContext(child, "kubectl", "--context="+a.Context, "get", "--raw="+path)
	cmd.WaitDelay = 2 * time.Second
	var stderr commandError
	cmd.Stderr = &stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return core.NewAPIError(core.ErrUnavailable, 0, "cannot open kubectl output")
	}
	if err := cmd.Start(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return core.NewAPIError(core.ErrUnavailable, 0, "cannot start kubectl for the Kubernetes fallback, check PATH")
	}
	out := &commandOutput{Reader: stdout}
	readErr := consume(out)
	if !out.ended {
		cancel()
	}
	waitErr := cmd.Wait()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if out.ended && waitErr != nil {
		return stderr.failure()
	}
	return readErr
}

// A short read stops kubectl. At EOF its exit status distinguishes a quiet stream from a denial.
type commandOutput struct {
	io.Reader
	ended bool
}

func (o *commandOutput) Read(p []byte) (int, error) {
	n, err := o.Reader.Read(p)
	o.ended = errors.Is(err, io.EOF)
	return n, err
}

// Plugin stderr can contain credentials. Only report recognized error categories.
type commandError struct{ prefix strings.Builder }

func (e *commandError) Write(p []byte) (int, error) {
	e.prefix.Write(p[:min(len(p), 4096-e.prefix.Len())])
	return len(p), nil
}

func (e *commandError) failure() error {
	msg := e.prefix.String()
	switch {
	case strings.Contains(msg, "(Forbidden)"):
		return core.NewAPIError(core.ErrForbidden, 0, "Kubernetes also denied the read, check the fallback context's permissions")
	case strings.Contains(msg, "(Unauthorized)"), strings.Contains(msg, "must be logged in"):
		return core.NewAPIError(core.ErrForbidden, 0, "sign in to the fallback kube context")
	case strings.Contains(msg, "(NotFound)"):
		return core.NewAPIError(core.ErrNotFound, 0, "resource not found in the fallback kube context")
	case strings.Contains(msg, "(Gone)"), strings.Contains(msg, "(Expired)"):
		return core.NewWatchError(core.WatchExpired, "Kubernetes resource version expired", "", nil)
	}
	return core.NewAPIError(core.ErrUnavailable, 0, "Argo denied the read and kubectl failed, check the fallback context and permissions")
}
