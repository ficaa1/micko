package shared

import (
	"fmt"
	"strings"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

const (
	wordmarkWidth = 52
	tracksAt      = 150 * time.Millisecond
	cursorAt      = 1150 * time.Millisecond
	cursorFull    = 1450 * time.Millisecond
	cursorBlink   = 530 * time.Millisecond
	perchAt       = 1500 * time.Millisecond
	riseStep      = 60 * time.Millisecond
	eyePeriod     = 4 * time.Second
	eyeClosed     = 150 * time.Millisecond
)

// perchColumn puts Mićko's feet, columns 7 to 9 of his drawing, on the middle
// of the wordmark's cursor.
const perchColumn = 40

var letters = [5][5]string{
	{"        ", "▄▄▄▄▄▄▄ ", "██▀██▀██", "██ ██ ██", "██ ██ ██"},
	{"   ██   ", " ▄▄▄▄   ", " ▀▀██   ", "   ██   ", " ██████ "},
	{"        ", " ▄▄▄▄▄▄ ", "██▀▀▀▀▀ ", "██      ", "▀██████ "},
	{"██      ", "██  ▄▄▄ ", "██▄██▀  ", "████▄   ", "██ ▀██▄ "},
	{"        ", " ▄▄▄▄▄  ", "██▀▀▀██ ", "██   ██ ", "▀█████▀ "},
}

const wordmarkCursor = "███████"

func (t Theme) wordmarkStyles() (text, cursor lipgloss.Style) {
	cursor = t.Accent
	if c := t.Cursor.GetBackground(); c != t.Band.GetBackground() {
		cursor = cursor.Foreground(c)
	}
	return t.Text.Bold(t.Skin != "plain"), cursor
}

// logoLines draws the wordmark at rest with Mićko on its cursor, or the wordmark
// alone when only that fits. It returns nil when neither does.
func logoLines(t Theme, width, height int) []string {
	if width < wordmarkWidth || height < len(letters[0]) {
		return nil
	}
	var lines []string
	if bird := MickoPerchLeft; width >= perchColumn+bird.Width() && height >= len(bird.Lines)+len(letters[0]) {
		for y := range bird.Lines {
			lines = append(lines, strings.Repeat(" ", perchColumn)+bird.RenderRow(t, y))
		}
	}
	text, cursor := t.wordmarkStyles()
	for y := range letters[0] {
		var b strings.Builder
		for _, letter := range letters {
			b.WriteString(text.Render(letter[y]))
			b.WriteByte(' ')
		}
		lines = append(lines, b.String()+cursor.Render(wordmarkCursor))
	}
	return lines
}

// Startup describes a frame of the initial connection and list wait.
type Startup struct {
	Width, Height int
	Elapsed       time.Duration
	Mascot        bool
}

func (s Startup) fits() bool { return s.Width > wordmarkWidth && s.Height >= 9 }
func (s Startup) top() int   { return (s.Height - 7) / 2 }
func (s Startup) left() int  { return (s.Width - wordmarkWidth) / 2 }

func (s Startup) perchX() int { return s.left() + perchColumn }

func (s Startup) perched() bool {
	return s.Mascot && s.top() >= 4 && s.perchX()+MickoPerchLeft.Width() <= s.Width
}

// Next returns the delay until the next visible change.
func (s Startup) Next() time.Duration {
	e := s.Elapsed
	second := max(5*time.Second, e.Truncate(time.Second)+time.Second) - e
	switch {
	case !s.fits():
		return second
	case e < tracksAt:
		return tracksAt - e
	case e < cursorFull:
		return min(40*time.Millisecond, cursorFull-e)
	case !s.perched():
		return min(second, cursorBlink-(e-cursorFull)%cursorBlink)
	case e < perchAt:
		return perchAt - e
	case e < perchAt+3*riseStep:
		return riseStep - (e-perchAt)%riseStep
	}
	phase := e % eyePeriod
	if phase < eyeClosed {
		return min(second, eyeClosed-phase)
	}
	return min(second, eyePeriod-phase)
}

// Lines draws the startup pane, including its current operation.
func (s Startup) Lines(t Theme, status string) []string {
	if s.Width <= 0 || s.Height <= 0 {
		return nil
	}
	lines := make([]string, s.Height)
	blank := strings.Repeat(" ", s.Width)
	for i := range lines {
		lines[i] = blank
	}
	row := s.Height / 2
	if s.fits() {
		row = s.top() + 6
	}
	lines[row] = s.statusLine(t, status)
	if !s.fits() || s.Elapsed < tracksAt {
		return lines
	}
	text, cursor := t.wordmarkStyles()
	for y := range 5 {
		var b strings.Builder
		b.WriteString(blank[:s.left()])
		for i, letter := range letters {
			switch edge := s.block(i, y); edge {
			case "":
				b.WriteString(text.Render(letter[y]))
			case "░":
				b.WriteString(t.BarEmpty.Render("░░░░░░░░"))
			default:
				b.WriteString(t.BarRunning.Render(strings.Repeat(edge, 8)))
			}
			b.WriteByte(' ')
		}
		switch {
		case s.Elapsed < cursorAt:
			b.WriteString(t.BarEmpty.Render("░░░░░░░"))
		case s.Elapsed < cursorFull:
			fill := int(10*(s.Elapsed-cursorAt)/(cursorFull-cursorAt)) - 2*y
			if fill <= 0 {
				b.WriteString(t.BarEmpty.Render("░░░░░░░"))
			} else {
				b.WriteString(cursor.Render(strings.Repeat(upperBlock(fill), 7)))
			}
		case s.perched() || (s.Elapsed-cursorFull)/cursorBlink%2 == 0:
			b.WriteString(cursor.Render(wordmarkCursor))
		}
		lines[s.top()+y] = padCells(b.String(), s.Width)
	}
	if s.perched() && s.Elapsed >= perchAt {
		pose := MickoPerchLeft
		if s.Elapsed%eyePeriod < eyeClosed {
			pose = closedEye(pose)
		}
		rows := min(4, 1+int((s.Elapsed-perchAt)/riseStep))
		for y := range rows {
			lines[s.top()-rows+y] = padCells(blank[:s.perchX()]+pose.RenderRow(t, y), s.Width)
		}
	}
	return lines
}

func (s Startup) statusLine(t Theme, status string) string {
	status = strings.ReplaceAll(strings.ReplaceAll(Sanitize(status), "\n", " "), "\t", " ")
	var suffix string
	if s.Elapsed >= 5*time.Second {
		suffix = ansi.Truncate(fmt.Sprintf(" · %ds", s.Elapsed/time.Second), s.Width, "")
	}
	status = ansi.Truncate(status, s.Width-ansi.StringWidth(suffix), "…") + suffix
	left := (s.Width - ansi.StringWidth(status)) / 2
	return padCells(strings.Repeat(" ", left)+t.Muted.Render(status), s.Width)
}

func upperBlock(halves int) string {
	if halves == 1 {
		return "▀"
	}
	return "█"
}

// block returns the track or moving edge, or "" where the letter is visible.
func (s Startup) block(i, y int) string {
	ms := float64(s.Elapsed) / float64(time.Millisecond)
	reveal := (ms - float64(820+55*i)) / 300
	if reveal < 0 {
		p := max(0, min(1, (ms-float64(tracksAt.Milliseconds())-float64(100*i))/240))
		fill := int(40*p*(2-p)) - 8*(4-y)
		if fill <= 0 {
			return "░"
		}
		return string('▁' + rune(min(8, fill)-1))
	}
	p := min(1, reveal)
	halves := 10 - int(10*p*p*(3-2*p)) - 2*y
	if halves <= 0 {
		return ""
	}
	return upperBlock(halves)
}
