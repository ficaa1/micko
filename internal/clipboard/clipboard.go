// Package clipboard watches for a new copy during interactive sign-in.
package clipboard

import (
	"context"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"
)

// Watch samples the clipboard before the browser opens. The returned function
// waits for a new matching copy, or is nil when clipboard access is unavailable.
func Watch(ctx context.Context, match func(string) string) func() string {
	if os.Getenv("MICKO_NO_CLIPBOARD") != "" || os.Getenv("SSH_CONNECTION") != "" ||
		os.Getenv("SSH_TTY") != "" || os.Getenv("SSH_CLIENT") != "" {
		return nil
	}
	next := changes(ctx)
	if next == nil {
		return nil
	}
	return func() string {
		for {
			select {
			case <-ctx.Done():
				return ""
			case <-time.After(500 * time.Millisecond):
			}
			text, err := next()
			if err != nil || ctx.Err() != nil {
				return ""
			}
			if text == "" {
				continue
			}
			if token := match(text); token != "" {
				return token
			}
		}
	}
}

func read(ctx context.Context, args []string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, args[0], args[1:]...)
	cmd.WaitDelay = 100 * time.Millisecond
	var text, diagnostic limitedText
	cmd.Stdout, cmd.Stderr = &text, &diagnostic
	err := cmd.Run()
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if text.oversize {
		return "", nil
	}
	if err != nil {
		// wl-paste and xclip report empty or non-text selections as failures.
		if text.Len() == 0 {
			switch strings.TrimSpace(diagnostic.String()) {
			case "No selection", "No suitable type of content copied", "Error: target STRING not available":
				return "", nil
			}
		}
		return "", err
	}
	return text.String(), nil
}

type limitedText struct {
	strings.Builder
	oversize bool
}

func (b *limitedText) Write(p []byte) (int, error) {
	if b.Len()+len(p) > 64<<10 {
		b.oversize = true
		return 0, io.ErrShortWrite
	}
	return b.Builder.Write(p)
}
