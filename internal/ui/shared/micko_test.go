package shared

import (
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
)

// Masks cover drawing characters with valid parts and leave blank cells unpainted.
func TestMickoMasksMatchTheirDrawings(t *testing.T) {
	for name, a := range map[string]Art{"perch": MickoPerch, "perch-left": MickoPerchLeft, "perch-right": MickoPerchRight, "floor": MickoFloor} {
		if len(a.Lines) != len(a.Mask) {
			t.Fatalf("%s: %d lines, %d mask rows", name, len(a.Lines), len(a.Mask))
		}
		for row, l := range a.Lines {
			line, mask := []rune(l), []rune(a.Mask[row])
			if len(mask) != len(line) {
				t.Fatalf("%s row %d: %d cells with a %d-cell mask", name, row, len(line), len(mask))
			}
			for col, r := range line {
				masked := mask[col] != ' '
				if masked && r == ' ' {
					t.Errorf("%s row %d col %d: mask on a blank", name, row, col)
				}
				if !masked && r != ' ' {
					t.Errorf("%s row %d col %d: %q is not masked", name, row, col, r)
				}
				if masked && !strings.ContainsRune("rbkwgh", mask[col]) {
					t.Errorf("%s row %d col %d: unknown part %q", name, row, col, mask[col])
				}
			}
		}
	}
}

// Perched beats keep their row widths, feet and positive hold durations.
func TestMickoPerchPosesShareAShape(t *testing.T) {
	w := MickoPerch.Width()
	last := len(MickoPerch.Lines) - 1
	feet := strings.Index(MickoPerch.Lines[last], "/_/")
	for i, b := range MickoPerchBeats {
		if len(b.Pose.Lines) != len(MickoPerch.Lines) || len(b.Pose.Mask) != len(MickoPerch.Lines) {
			t.Fatalf("beat %d has %d lines and %d mask rows", i, len(b.Pose.Lines), len(b.Pose.Mask))
		}
		for row, l := range b.Pose.Lines {
			if n, m := len([]rune(l)), len([]rune(b.Pose.Mask[row])); n != w || m != w {
				t.Errorf("beat %d row %d is %d cells with a %d-cell mask, want %d: %q", i, row, n, m, w, l)
			}
		}
		if got := strings.Index(b.Pose.Lines[last], "/_/"); got != feet {
			t.Errorf("beat %d: feet at column %d, want %d", i, got, feet)
		}
		if b.Hold <= 0 {
			t.Errorf("beat %d holds for %v", i, b.Hold)
		}
	}
}

// His routine rests his beak on the pane, blinks, and looks both ways.
func TestMickoPerchRoutine(t *testing.T) {
	seen := map[string]bool{}
	for _, b := range MickoPerchBeats {
		head := b.Pose.Lines[1] + b.Pose.Lines[2] + b.Pose.Lines[3]
		switch {
		case strings.Contains(head, `\v/`) && strings.Contains(head, " o "):
			seen["resting"] = true
		case strings.Contains(head, " - "):
			seen["blinking"] = true
		case strings.Contains(head, "<("):
			seen["looking left"] = true
		case strings.Contains(head, ")>"):
			seen["looking right"] = true
		}
	}
	for _, want := range []string{"resting", "blinking", "looking left", "looking right"} {
		if !seen[want] {
			t.Errorf("no beat has him %s", want)
		}
	}
	if MickoPerchBeats[0].Pose.Lines[3] != MickoPerch.Lines[3] {
		t.Error("the routine does not start at rest")
	}
}

// A themed row is the plain row coloured, with no character added or lost.
func TestMickoRenderRowOnlyStyles(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	th := skinTheme(t, "gruvbox-dark", false)
	for _, a := range []Art{MickoPerch, MickoPerchLeft, MickoPerchRight, MickoFloor} {
		for row, l := range a.Lines {
			got := a.RenderRow(th, row)
			if ansi.Strip(got) != l {
				t.Errorf("row %d: %q, want %q", row, ansi.Strip(got), l)
			}
			if a.RenderRow(NewTheme(true), row) != l {
				t.Errorf("row %d: plain render is not the line", row)
			}
		}
	}
}

// The help screen ends with the startup logo when Mićko is on, drops him
// before the wordmark, and never cuts the logo or hides a key for it.
func TestHelpLogoFitsBelowTheKeys(t *testing.T) {
	bird := []string{
		`                                              _.-~~~~-._ .-.`,
		`                                        ====-'^v^v^v^v^<( o )`,
		"                                              `-.\\\\\\\\\\__.-'",
		`                                               /_/`,
	}
	word := []string{
		"            ██             ██                ███████",
		"▄▄▄▄▄▄▄   ▄▄▄▄     ▄▄▄▄▄▄  ██  ▄▄▄   ▄▄▄▄▄   ███████",
		"██▀██▀██  ▀▀██    ██▀▀▀▀▀  ██▄██▀   ██▀▀▀██  ███████",
		"██ ██ ██    ██    ██       ████▄    ██   ██  ███████",
		"██ ██ ██  ██████  ▀██████  ██ ▀██▄  ▀█████▀  ███████",
	}
	full := append(append([]string{""}, bird...), word...)
	alone := append([]string{""}, word...)
	keys := len(helpLines())
	for _, c := range []struct {
		name        string
		mascot      bool
		width, room int
		want        []string
	}{
		{"mascot off", false, 100, 60, nil},
		{"unsized", true, 0, 0, nil},
		{"80x40 terminal", true, helpFitWidth, helpFitHeight, nil},
		{"room for all of it", true, 62, keys + 10, full},
		{"a row short of him", true, 62, keys + 9, alone},
		{"a column short of him", true, 61, keys + 10, alone},
		{"room for the wordmark", true, 52, keys + 6, alone},
		{"a row short", true, 52, keys + 5, nil},
		{"a column short", true, 51, keys + 6, nil},
	} {
		h := HelpOverlay{open: true, mascot: c.mascot}
		got := strings.Split(ansi.Strip(h.View(c.width, c.room)), "\n")[keys:]
		for i := range got {
			got[i] = strings.TrimRight(got[i], " ")
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("%s:\n%s\nwant:\n%s", c.name, strings.Join(got, "\n"), strings.Join(c.want, "\n"))
		}
	}
}

// Floor beats keep their shared geometry, resting direction and mirror position.
func TestMickoFloorPosesShareAShape(t *testing.T) {
	for _, c := range []struct {
		row  int
		want string
	}{{2, " <( o  )    "}, {4, " `-^-^-'===="}} {
		if got := MickoFloor.Lines[c.row][:12]; got != c.want {
			t.Errorf("resting floor row %d = %q, want %q", c.row, got, c.want)
		}
	}

	w := MickoFloor.Width()
	for i, b := range MickoFloorBeats {
		if len(b.Pose.Lines) != len(MickoFloor.Lines) || len(b.Pose.Mask) != len(MickoFloor.Lines) {
			t.Fatalf("beat %d has %d lines and %d mask rows", i, len(b.Pose.Lines), len(b.Pose.Mask))
		}
		for row, l := range b.Pose.Lines {
			if n, m := len([]rune(l)), len([]rune(b.Pose.Mask[row])); n != w || m != w {
				t.Errorf("beat %d row %d is %d cells with a %d-cell mask, want %d: %q", i, row, n, m, w, l)
			}
			if got, want := []rune(l)[w-3], []rune(MickoFloor.Lines[row])[w-3]; got != want {
				t.Errorf("beat %d row %d: mirror edge %q, want %q", i, row, got, want)
			}
		}
		if b.Hold <= 0 {
			t.Errorf("beat %d holds for %v", i, b.Hold)
		}
	}
}

// Floor hops lift and tuck the bird, kiss only at the mirror, and return to rest quickly.
func TestMickoHopsToHisMirror(t *testing.T) {
	var lifted, tucked, kissedAway bool
	var quick time.Duration
	for i, b := range MickoFloorBeats {
		for row, l := range b.Pose.Lines {
			for col, r := range []rune(l) {
				if m := []rune(b.Pose.Mask[row]); r != ' ' && m[col] == ' ' || r == ' ' && m[col] != ' ' {
					t.Fatalf("beat %d row %d col %d: %q masked %q", i, row, col, r, m[col])
				}
			}
		}
		air := strings.TrimSpace(b.Pose.Lines[0]) != ""
		lifted = lifted || air
		if air {
			floor := strings.TrimSpace(b.Pose.Lines[len(b.Pose.Lines)-1])
			if floor != "┴" {
				t.Errorf("beat %d: off the floor, but the floor holds %q", i, floor)
			}
			tucked = tucked || strings.Contains(b.Pose.Lines[3], "`-----'") || strings.Contains(b.Pose.Lines[3], "'-----`")
		}
		if strings.Contains(b.Pose.Lines[2], "│<│") && !strings.Contains(b.Pose.Lines[2], ")>│<│") {
			kissedAway = true
		}
		if b.Hold < 100*time.Millisecond {
			quick += b.Hold
		}
	}
	if !lifted || !tucked {
		t.Errorf("no beat has him in the air (lifted %v) with his feet tucked (%v)", lifted, tucked)
	}
	if kissedAway {
		t.Error("he kisses the mirror from across the floor")
	}
	// Four hops, each well under a second in the air.
	if quick <= 0 || quick > 2*time.Second {
		t.Errorf("hops spend %v in quick frames, want some and under 2s", quick)
	}
	first, last := MickoFloorBeats[0].Pose, MickoFloorBeats[len(MickoFloorBeats)-1].Pose
	if !reflect.DeepEqual(first, MickoFloor) || !reflect.DeepEqual(last, MickoFloor) {
		t.Error("the routine does not start and end where he watches you")
	}
}
