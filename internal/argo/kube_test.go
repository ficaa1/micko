package argo

import (
	"context"
	"io"
)

type fakeKube struct {
	get    func(context.Context, string) ([]byte, error)
	stream func(context.Context, string, func(io.Reader) error) error
}

func (k *fakeKube) Get(ctx context.Context, path string) ([]byte, error) {
	return k.get(ctx, path)
}

func (k *fakeKube) Stream(ctx context.Context, path string, consume func(io.Reader) error) error {
	return k.stream(ctx, path, consume)
}

func (k *fakeKube) ContextName() string { return "test" }
