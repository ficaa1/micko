//go:build !windows

package clipboard

import (
	"context"
	"crypto/sha256"
	"os"
	"os/exec"
	"runtime"
)

func changes(ctx context.Context) func() (string, error) {
	cmd := reader()
	if cmd == nil {
		return nil
	}
	initial, err := read(ctx, cmd)
	if err != nil {
		return nil
	}
	previous := sha256.Sum256([]byte(initial))
	return func() (string, error) {
		text, err := read(ctx, cmd)
		if err != nil {
			return "", err
		}
		current := sha256.Sum256([]byte(text))
		if current == previous {
			return "", nil
		}
		previous = current
		return text, nil
	}
}

func reader() []string {
	switch runtime.GOOS {
	case "darwin":
		return []string{"pbpaste"}
	case "linux":
		if os.Getenv("WAYLAND_DISPLAY") != "" {
			if tool, err := exec.LookPath("wl-paste"); err == nil {
				return []string{tool, "--type", "text", "--no-newline"}
			}
		}
		if os.Getenv("DISPLAY") != "" {
			if tool, err := exec.LookPath("xclip"); err == nil {
				return []string{tool, "-selection", "clipboard", "-out"}
			}
			if tool, err := exec.LookPath("xsel"); err == nil {
				return []string{tool, "--clipboard", "--output"}
			}
		}
	}
	return nil
}
