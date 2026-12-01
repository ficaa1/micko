package shared

import (
	"strings"

	"github.com/charmbracelet/x/ansi"
)

// HelpOverlay documents the keys available on each route.
type HelpOverlay struct {
	open  bool
	theme Theme
	// mascot signs the overlay with the mascot's wordmark when there is room.
	mascot bool
	// top is the first line shown when the overlay is taller than its box;
	// rows is the box height of the last render, which bounds it.
	top, rows int
}

// SetTheme replaces the style set the overlay is drawn in. The zero theme
// draws plain text.
func (h *HelpOverlay) SetTheme(t Theme) { h.theme = t }

// SetMascot turns the mascot's wordmark at the foot of the overlay on or off.
func (h *HelpOverlay) SetMascot(on bool) { h.mascot = on }

// IsOpen reports whether the overlay is currently shown.
func (h *HelpOverlay) IsOpen() bool { return h.open }

// Toggle opens a closed overlay and closes an open one (the `?` key).
func (h *HelpOverlay) Toggle() { h.open, h.top = !h.open, 0 }

// Open shows the overlay whatever its state (the palette's help command).
func (h *HelpOverlay) Open() {
	if !h.open {
		h.open, h.top = true, 0
	}
}

// Scroll moves the shown lines by delta, within the overlay.
func (h *HelpOverlay) Scroll(delta int) { h.top = h.clampTop(h.top + delta) }

// Scrolls reports whether the last render left lines out of the box.
func (h *HelpOverlay) Scrolls() bool { return h.rows > 0 && len(helpLines()) > h.rows }

func (h *HelpOverlay) clampTop(top int) int {
	if h.rows <= 0 {
		return 0
	}
	return min(max(top, 0), max(0, len(helpLines())-h.rows))
}

// Close hides the overlay (Esc, or `q` within the dialog).
func (h *HelpOverlay) Close() { h.open = false }

// ClampLines enforces a height budget on an assembled frame. It keeps the top
// of the frame and always keeps the final line.
func ClampLines(lines []string, height int) []string {
	if height < 1 {
		return nil
	}
	if len(lines) <= height {
		return lines
	}
	if height == 1 {
		return lines[len(lines)-1:]
	}
	out := make([]string, 0, height)
	out = append(out, lines[:height-1]...)
	return append(out, lines[len(lines)-1])
}

// helpLines is the overlay body, derived from Keys, most global first.
func helpLines() []string {
	gk, lk, kk := Keys.Global, Keys.List, Keys.Kind
	dk, logk, ak := Keys.Detail, Keys.Logs, Keys.Actions
	return []string{
		"KEYS                                       ? or esc to close",
		"Global    " + gk.Quit.Hint() + "  " + gk.QuitForce.Hint() + "  " + gk.Help.Hint() + "  " + gk.Back.Primary() + " back / close  " + gk.Palette.Hint(),
		"          " + gk.Profile.Hint() + "  " + gk.Raw.Primary() + " / ctrl+f raw full screen  " + gk.Copy.Hint() + "  " + gk.OpenUI.Hint(),
		"Move      j / k  pgup / pgdn  gg / home top  G / end bottom",
		"",
		"List      " + lk.Open.Hint() + "  " + lk.Logs.Hint() + "  " + lk.Sort.Hint() + "  " + lk.Phase.Hint() + "  " + gk.Refresh.Hint() + "  " + gk.Namespace.Primary() + " namespace",
		"          " + gk.AllNS.Hint() + "  " + lk.Timeline.Primary() + " / " + lk.Explain.Primary() + " / " + lk.Events.Primary() + " open on the timeline / explanation / events",
		"          " + lk.Mark.Hint() + "  " + lk.Watch.Hint() + "  " + gk.Actions.Hint() + " (marked or selected)  " + lk.Wide.Hint(),
		"          esc clear marks, then filter  /: tab complete  ↑ history  ↓ clear",
		"          / filter: word  a|b  !word  /regex/  ~fuzzy  (spaces: AND)",
		"          phase=failed  age<2h  dur>10m  tmpl=x  cron=x  label:k=v  label:!k",
		"Command   : command  tab completes  enter runs  ctrl+p / n history",
		"          wf  cron  tmpl  cwftmpl  aw  ns [name]  all  ctx [name]  help  q",
		"Kinds     :cron :tmpl :cwftmpl :aw  enter its workflows",
		"          " + kk.Info.Primary() + " info panel  " + kk.Reveal.Primary() + " hide / reveal values  " + gk.Raw.Primary() + " manifest",
		"",
		"Detail    " + dk.NextSection.Primary() + " / " + dk.PrevSection.Primary() + " section  1-9 section  " + lk.Timeline.Primary() + " / " + lk.Explain.Primary() + " / " + lk.Events.Primary() + " jump  " + gk.Refresh.Hint(),
		"          " + gk.Actions.Hint() + "  " + dk.Reveal.Primary() + " hide / reveal values  " + gk.Copy.Hint() + "  " + gk.Raw.Hint(),
		"Nodes     enter / " + dk.Logs.Hint() + "  " + dk.Fold.Hint() + "  left / right fold / unfold",
		"          " + dk.Info.Hint() + "  " + dk.Find.Hint() + "  " + dk.NextMatch.Primary() + " / " + dk.PrevMatch.Primary() + " next / previous  " + dk.Skipped.Hint() + "  " + dk.Sort.Hint() + "  " + dk.Phase.Hint(),
		"Timeline  " + dk.Logs.Hint() + "  " + dk.Info.Hint() + "  " + dk.Fold.Hint(),
		"Explain   " + gk.Copy.Primary() + " copy report  " + dk.Logs.Primary() + " open failing pod's log  " + dk.NextMatch.Primary() + " / " + dk.PrevMatch.Primary() + " pick failure",
		"Events    " + dk.Sort.Primary() + " warnings first  " + dk.Find.Primary() + " filter",
		"Logs      " + logk.Follow.Hint() + "  " + logk.Pause.Hint() + "  " + logk.Container.Hint() + "  G newest  " + gk.Back.Hint(),
		"          " + logk.Search.Hint() + "  " + logk.NextMatch.Primary() + " / " + logk.PrevMatch.Primary() + " next / previous match  " + logk.Filter.Primary() + " only matching lines",
		"          " + logk.Wrap.Primary() + " wrap long lines  " + logk.Labels.Primary() + " source labels  " + logk.Pipe.Primary() + " pipe to a program",
		"          " + logk.Timestamps.Primary() + " server timestamps (reopens the stream, keeps the lines)",
		"Actions   " + gk.Actions.Primary() + " open actions  ↑/↓ or j/k choose  " + ak.Select.Hint() + "  esc cancel",
		"          " + ak.Resume.Hint() + "  " + ak.Suspend.Hint() + "  " + ak.Retry.Hint() + "  " + ak.Resubmit.Hint() + "  " + ak.Stop.Hint() + " / submit",
		"          " + ak.Terminate.Hint() + " (type the name)  " + ak.Delete.Hint() + " (then only " + ak.DeleteFinal.Primary() + " deletes)",
		"          marked: one request per workflow, in order; results stay until esc",
	}
}

// styleLine draws one overlay line: the title and each section's name stand
// out, the keys and their meanings stay plain.
func (h *HelpOverlay) styleLine(i int, l string) string {
	if l == "" || strings.HasPrefix(l, " ") {
		return l
	}
	label, rest, _ := strings.Cut(l, " ")
	if i == 0 {
		return h.theme.Title.Render(label) + h.theme.Muted.Render(" "+rest)
	}
	if rest == "" {
		return h.theme.Accent.Render(label)
	}
	return h.theme.Accent.Render(label) + " " + rest
}

const (
	helpFitWidth  = 76
	helpFitHeight = 32
)

// View renders the overlay clipped to the given box. A closed overlay renders
// nothing, so callers can concatenate it unconditionally.
func (h *HelpOverlay) View(width, height int) string {
	if !h.open {
		return ""
	}
	lines := helpLines()
	h.rows = height
	h.top = h.clampTop(h.top)
	first := 0
	if height > 0 && len(lines) > height {
		first = h.top
		lines = lines[first : first+height]
	}
	styled := make([]string, len(lines))
	for i, l := range lines {
		if width > 0 {
			l = ansi.Truncate(l, width, "…")
		}
		styled[i] = h.styleLine(first+i, l)
	}
	return strings.Join(append(styled, h.wordmark(width, height-len(lines))...), "\n")
}

// wordmark signs the overlay with Mićko and the project name.
func (h *HelpOverlay) wordmark(width, room int) []string {
	art := MickoWordmark
	if !h.mascot || width < art.Width() || room < len(art.Lines)+1 {
		return nil
	}
	out := []string{""}
	for row := range art.Lines {
		out = append(out, art.RenderRow(h.theme, row, h.theme.Title))
	}
	return out
}
