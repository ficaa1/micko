package clipboard

import (
	"context"
	"os/exec"

	"golang.org/x/sys/windows"
)

// Check the sequence number so PowerShell runs only when the clipboard changes.
func changes(ctx context.Context) func() (string, error) {
	tool, err := exec.LookPath("powershell.exe")
	if err != nil {
		return nil
	}
	sequence := windows.NewLazySystemDLL("user32.dll").NewProc("GetClipboardSequenceNumber")
	if err := sequence.Find(); err != nil {
		return nil
	}
	previous, _, _ := sequence.Call()
	if previous == 0 {
		return nil
	}
	return func() (string, error) {
		current, _, _ := sequence.Call()
		if current == 0 || current == previous {
			return "", nil
		}
		previous = current
		return read(ctx, []string{tool, "-NoProfile", "-NonInteractive", "-Command", "Get-Clipboard -Raw"})
	}
}
