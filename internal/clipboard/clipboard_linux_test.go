package clipboard

import (
	"os"
	"path/filepath"
	"testing"
)

// Empty or non-text selections can receive a new copy, but an inaccessible clipboard has no safe baseline.
func TestWatch(t *testing.T) {
	t.Setenv("SSH_CONNECTION", "")
	t.Setenv("SSH_CLIENT", "")
	t.Setenv("SSH_TTY", "")
	t.Setenv("MICKO_NO_CLIPBOARD", "")
	t.Setenv("WAYLAND_DISPLAY", "test")
	t.Setenv("DISPLAY", ":test")
	for _, c := range []struct {
		name, tool, command, disable string
		watch                        bool
	}{
		{"empty Wayland clipboard", "wl-paste", "echo 'No selection' >&2; exit 1", "", true},
		{"Wayland image", "wl-paste", "echo 'No suitable type of content copied' >&2; exit 1", "", true},
		{"empty X11 clipboard", "xclip", "echo 'Error: target STRING not available' >&2; exit 1", "", true},
		{"large unrelated copy", "xsel", "printf '%080000d' 1", "", true},
		{"unavailable display", "xclip", "echo 'No display' >&2; exit 1", "", false},
		{"permission denied", "wl-paste", "echo 'Permission denied' >&2; exit 1", "", false},
		{"SSH session", "xsel", "echo ready", "SSH_CONNECTION", false},
		{"disabled", "xsel", "echo ready", "MICKO_NO_CLIPBOARD", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("PATH", dir)
			if c.disable != "" {
				t.Setenv(c.disable, "1")
			}
			script := "#!/bin/sh\n" + c.command + "\n"
			if err := os.WriteFile(filepath.Join(dir, c.tool), []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			if wait := Watch(t.Context(), func(text string) string { return text }); (wait != nil) != c.watch {
				t.Fatalf("watching = %v, want %v", wait != nil, c.watch)
			}
		})
	}
}
