package app

import (
	"fmt"
	"strconv"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/ficaa1/micko/internal/config"
	"github.com/ficaa1/micko/internal/core"
	"github.com/ficaa1/micko/internal/testkit"
	"github.com/ficaa1/micko/internal/ui/shared"
)

// The frame fills the window exactly on every route and size, with the header and help hint.
func TestFrameFillsTheWholeWindow(t *testing.T) {
	m := loadDemoList(t)
	var items []core.Summary
	for i, wf := range testkit.FixtureWorkflowList("demo", 60) {
		s := wf.Summary
		s.Ref.UID = "uid-" + strconv.Itoa(i)
		items = append(items, s)
	}
	m.listState.items = items
	m.listView.SetItems(items, testkit.FixtureEpoch)
	for _, route := range []Route{RouteList, RouteDetail, RouteLogs} {
		m.route = route
		for _, tc := range []struct{ w, h int }{{100, 30}, {80, 24}, {120, 12}, {60, 12}, {64, 20}, {120, 40}} {
			m = resize(t, m, tc.w, tc.h)
			got := viewLines(m)
			if len(got) != tc.h {
				t.Fatalf("%v %dx%d: %d lines, want %d:\n%s", route, tc.w, tc.h, len(got), tc.h, screen(m))
			}
			for i, l := range got {
				if w := ansi.StringWidth(l); w != tc.w {
					t.Fatalf("%v %dx%d line %d is %d cells: %q", route, tc.w, tc.h, i, w, l)
				}
			}
			for _, want := range []string{"demo", "READ ONLY"} {
				if !strings.Contains(got[0], want) {
					t.Fatalf("%v %dx%d header lost %q: %q", route, tc.w, tc.h, want, got[0])
				}
			}
			if !strings.Contains(got[len(got)-1], "help") {
				t.Fatalf("%v %dx%d footer lost the help hint: %q", route, tc.w, tc.h, got[len(got)-1])
			}
			if !strings.Contains(screen(m), "┌") {
				t.Fatalf("%v %dx%d: missing border", route, tc.w, tc.h)
			}
		}
	}
}

// Below 60×12 every screen gives way to the resize notice, which takes only the quit keys.
func TestTerminalSizeFloor(t *testing.T) {
	for _, state := range []struct {
		name, marker string
		open         []string
	}{
		{name: "list", marker: "Workflows"},
		{name: "confirmation", marker: "action: DELETE", open: []string{"a", "d"}},
		{name: "final delete", marker: "DELETE (final confirmation)", open: []string{"a", "d", "y"}},
		{name: "help", marker: "Help", open: []string{"?", "j"}},
		{name: "raw", marker: "RAW", open: []string{"F", "j"}},
		{name: "palette", marker: ": cr", open: []string{":", "c", "r"}},
	} {
		for _, size := range []struct {
			w, h   int
			notice string
		}{
			{59, 24, "micko: terminal too small (59x24)\nResize to at least 60×12.\nq quit  ctrl+c quit"},
			{80, 11, "micko: terminal too small (80x11)\nResize to at least 60×12.\nq quit  ctrl+c quit"},
			{10, 2, "micko: te…\nq quit  c…"},
			{60, 12, ""},
		} {
			t.Run(fmt.Sprintf("%s/%dx%d", state.name, size.w, size.h), func(t *testing.T) {
				m, _ := newFleet(t, "wf-a", "wf-b", "wf-c", "wf-d", "wf-e", "wf-f", "wf-g", "wf-h", "wf-i", "wf-j", "wf-k", "wf-l", "wf-m")
				resize(t, m, 100, 12)
				keys(m, "space", "j", "space")
				keys(m, state.open...)
				before := screen(m)
				if !strings.Contains(before, state.marker) {
					t.Fatalf("missing %q before resizing:\n%s", state.marker, before)
				}
				ref, marks := m.listView.SelectedRef(), m.listView.MarkCount()
				resize(t, m, size.w, size.h)
				got := screen(m)
				if size.notice == "" {
					if !strings.Contains(got, state.marker) || strings.Contains(got, "micko: terminal too small") {
						t.Fatalf("missing %q at the minimum size:\n%s", state.marker, got)
					}
					if state.name == "list" {
						keys(m, "j")
						if m.listView.SelectedRef() == ref {
							t.Fatal("j did not move the cursor at the minimum size")
						}
					}
					return
				}
				if got != size.notice || !m.View().AltScreen {
					t.Fatalf("resize screen = %q, want %q in the alternate screen", got, size.notice)
				}
				for _, k := range []string{"enter", "y", "D", "j", "space", "esc"} {
					if cmd := keys(m, k); cmd != nil {
						t.Fatalf("%q emitted a command while the screen was hidden", k)
					}
					resize(t, m, 100, 12)
					if got := screen(m); got != before || m.listView.SelectedRef() != ref || m.listView.MarkCount() != marks {
						t.Fatalf("%q changed the restored screen or selection:\n%s\nwant:\n%s", k, got, before)
					}
					resize(t, m, size.w, size.h)
				}

				cmd := keys(m, "q")
				if cmd == nil || !m.quitting {
					t.Fatal("q failed to quit with the screen hidden")
				}
				if _, ok := cmd().(tea.QuitMsg); !ok {
					t.Fatal("q emitted a command other than Quit")
				}
			})
		}
	}

	t.Run("bulk outcome while hidden", func(t *testing.T) {
		m, f := newFleet(t, "wf-a", "wf-b", "wf-c")
		keys(m, "space", "j", "space", "a", "s")
		drive(m, keys(m, "y"), func(step int) {
			if step == 0 {
				resize(t, m, 80, 11)
			}
		})
		if len(f.sent) != 2 || !strings.Contains(screen(m), "micko: terminal too small") {
			t.Fatalf("hidden bulk run sent %v and showed:\n%s", f.sentNames(), screen(m))
		}
		resize(t, m, 120, 40)
		wantOutcomes(t, m, "CONFIRMED  ns/wf-a", "CONFIRMED  ns/wf-b")
	})
}

// The pane border stays in the same rows on every route, with or without Mićko.
func TestPaneGeometryIsStableAcrossRoutes(t *testing.T) {
	for _, spot := range []config.Mascot{config.MascotOff, config.MascotPerch, config.MascotFloor} {
		for _, h := range []int{24, 40} {
			m := loadDemoList(t)
			m.SetMascot(spot)
			m = resize(t, m, 100, h)
			listRows := borderRows(viewLines(m))

			for _, route := range []Route{RouteDetail, RouteLogs, RouteCron, RouteArchived} {
				m.route = route
				if got := borderRows(viewLines(m)); got != listRows {
					t.Fatalf("%q 100x%d: border moved on route %v: list %q, got %q", spot, h, route, listRows, got)
				}
			}
		}
	}
}

// borderRows reports which line indexes carry a horizontal pane border.
func borderRows(lines []string) string {
	var out []string
	for i, l := range lines {
		if strings.HasPrefix(l, "┌") || strings.HasPrefix(l, "└") {
			out = append(out, strconv.Itoa(i))
		}
	}
	return strings.Join(out, ",")
}

// :mascot cycles Mićko between perched, floor and off.
func TestMickoCommandTogglesThePerch(t *testing.T) {
	m, _ := demoRoot(t)
	m = resize(t, m, 100, 40)
	perched := func() bool { return strings.Contains(screen(m), "^v^v^v") }
	if perched() {
		t.Fatal("Mićko perched before being turned on")
	}
	top := borderRows(viewLines(m))

	runLine(m, "mascot")
	if !perched() {
		t.Fatalf(":mascot did not perch him:\n%s", screen(m))
	}
	if !strings.Contains(screen(m), "Mićko is perched") {
		t.Fatalf("no notice after :mascot:\n%s", screen(m))
	}
	if borderRows(viewLines(m)) == top {
		t.Fatal("the pane did not make room for him")
	}

	runLine(m, "mascot")
	floored := func() bool { return strings.Contains(screen(m), "╭─╮") }
	if perched() || !floored() || !strings.Contains(screen(m), "Mićko is on the floor") {
		t.Fatalf("second :mascot did not move him to the floor:\n%s", screen(m))
	}
	if got := borderRows(viewLines(m)); got != top {
		t.Fatalf("border rows %q with him on the floor, want %q", got, top)
	}

	runLine(m, "mascot")
	if perched() || floored() || !strings.Contains(screen(m), "Mićko flew off") {
		t.Fatalf("third :mascot did not send him off:\n%s", screen(m))
	}
	if got := borderRows(viewLines(m)); got != top {
		t.Fatalf("border rows %q after he left, want %q", got, top)
	}

	m = resize(t, m, 100, 24)
	runLine(m, "mascot")
	if perched() || !strings.Contains(screen(m), "80x40") {
		t.Fatalf("small terminal: want no perch and a notice naming the size:\n%s", screen(m))
	}
}

// Mićko steps through one routine at a time; a beat from an earlier routine is dropped.
func TestMickoMovesThroughHisRoutine(t *testing.T) {
	m, _ := demoRoot(t)
	m = resize(t, m, 100, 40)
	on := m.cycleMascot()
	if on == nil {
		t.Fatal("turning him on started no routine")
	}
	beat := on()
	if _, ok := beat.(mascotBeatMsg); !ok {
		t.Fatalf("routine sent %T, want a beat", beat)
	}
	_, next := m.Update(beat)
	if m.mascotBeat != 1 || next == nil {
		t.Fatalf("after one beat: at beat %d, next scheduled %v", m.mascotBeat, next != nil)
	}

	// Walk on until he looks away from the pane.
	for i := 0; i < len(shared.MickoPerchBeats) && !strings.Contains(screen(m), ")>") && !strings.Contains(screen(m), "<("); i++ {
		_, next = m.Update(next())
	}
	if !strings.Contains(screen(m), ")>") && !strings.Contains(screen(m), "<(") {
		t.Fatalf("a whole routine went by without him looking around:\n%s", screen(m))
	}

	stale := next()
	if cmd := m.cycleMascot(); cmd == nil || m.mascot != config.MascotFloor {
		t.Fatal("moving him to the floor started no routine")
	}
	if _, cmd := m.Update(stale); cmd != nil || m.mascotBeat != 0 {
		t.Fatalf("a beat from the perch routine moved him to beat %d", m.mascotBeat)
	}

	// On the floor he plays the floor routine, and gets to his mirror.
	next = m.nextMascotBeat()
	for i := 0; i < len(shared.MickoFloorBeats) && !strings.Contains(screen(m), "│<│"); i++ {
		_, next = m.Update(next())
	}
	if !strings.Contains(screen(m), "│<│") {
		t.Fatalf("a whole routine on the floor went by without a kiss:\n%s", screen(m))
	}

	m.cycleMascot()
	if m.mascot != config.MascotOff {
		t.Fatalf("third cycle left him at %q", m.mascot)
	}
	if cmd := m.nextMascotBeat(); cmd != nil {
		t.Fatal("a routine was scheduled while he is off")
	}
}
