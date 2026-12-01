package app

import (
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/ficaa1/micko/internal/core"
	"github.com/ficaa1/micko/internal/testkit"
	"github.com/ficaa1/micko/internal/ui/actions"
)

func rawRoot(t *testing.T) (*Root, core.Workflow) {
	t.Helper()
	wf := workflowFixture("deploy-multi-layer-abc")
	f := &testkit.FakeReader{Workflows: map[core.Ref]core.Workflow{wf.Summary.Ref: wf}}
	m := NewRoot(f, testkit.NewFakeClock(testkit.FixtureEpoch), "ns", time.Second,
		actions.Options{ReadOnly: true, Server: "http://127.0.0.1:2746", Profile: "team-prod"})
	resize(t, m, 120, 30)
	m.listView.SetItems([]core.Summary{wf.Summary}, testkit.FixtureEpoch)
	return m, wf
}

// The raw view drops the border and the bands.
func TestRawViewDropsEveryBorderAndBand(t *testing.T) {
	m, wf := rawRoot(t)
	framed := screen(m)
	if !strings.Contains(framed, "│") {
		t.Fatal("the normal view is expected to be bordered")
	}

	keys(m, "F")
	if !m.rawMode {
		t.Fatal("F did not enter the raw view")
	}
	raw := screen(m)
	if strings.Contains(raw, "│") || strings.Contains(raw, "┌") {
		t.Fatalf("the raw view still draws a border:\n%s", raw)
	}
	if !strings.Contains(raw, wf.Summary.Ref.Name) {
		t.Fatalf("the raw view lost the content:\n%s", raw)
	}
	if !strings.Contains(raw, "F or esc leaves") {
		t.Fatal("the raw view must say how to leave it")
	}

	keys(m, "esc")
	if m.rawMode {
		t.Fatal("esc did not leave the raw view")
	}
}

// A line wider than the screen pans into view, tabs counted to their stops.
func TestRawViewPansAcrossLinesWiderThanTheScreen(t *testing.T) {
	m, wf := rawRoot(t)
	a, b, c := strings.Repeat("a", 30), strings.Repeat("b", 30), strings.Repeat("c", 10)
	uid := strings.Repeat("d", 40)
	wf.Summary.Ref.Name = a + b + c
	wf.Summary.Ref.UID = uid
	m.listView.SetItems([]core.Summary{wf.Summary}, testkit.FixtureEpoch)
	resize(t, m, 60, 12)
	keys(m, "F")
	firstRow := func() string { return strings.SplitN(screen(m), "\n", 2)[0] }

	if !strings.HasPrefix(firstRow(), a+b) {
		t.Fatalf("first row = %q", firstRow())
	}
	if !strings.Contains(screen(m), "h/l pan") {
		t.Fatal("the hint must offer panning when a line is cut")
	}
	middle := b + c + "  Running " + strings.Repeat("d", 10)
	end := c + "  Running " + uid
	for _, step := range []struct{ key, want string }{
		{"l", middle},
		{"l", end},
		{"h", middle},
		{"$", end},
		{"l", end},
	} {
		keys(m, step.key)
		if got := firstRow(); got != step.want {
			t.Fatalf("after %s the first row = %q, want %q", step.key, got, step.want)
		}
	}
	keys(m, "0")
	if !strings.HasPrefix(firstRow(), a+b) {
		t.Fatalf("after 0 the first row = %q", firstRow())
	}

	keys(m, "$")
	resize(t, m, 120, 30)
	if !strings.HasPrefix(firstRow(), wf.Summary.Ref.Name) {
		t.Fatalf("after widening the first row = %q, want the line's start", firstRow())
	}
}

// w wraps a line wider than the screen onto rows of the screen's width.
func TestRawViewWrapsLinesWiderThanTheScreen(t *testing.T) {
	m, wf := rawRoot(t)
	prefix := strings.Repeat("a", 60)
	wf.Summary.Ref.Name = prefix + "wf"
	wf.Summary.Ref.UID = "uid-abc"
	m.listView.SetItems([]core.Summary{wf.Summary}, testkit.FixtureEpoch)
	resize(t, m, 60, 12)
	keys(m, "F", "w", "l")
	rows := strings.Split(screen(m), "\n")
	want := []string{prefix, "wf  Running uid-abc"}
	for i, w := range want {
		if rows[i] != w {
			t.Fatalf("wrapped row %d = %q, want %q\n%s", i, rows[i], w, screen(m))
		}
	}
	if !strings.Contains(screen(m), "w unwrap") {
		t.Fatal("the hint must say how to unwrap")
	}

	keys(m, "w")
	if rows := strings.Split(screen(m), "\n"); !strings.HasPrefix(rows[0], wf.Summary.Ref.Name) {
		t.Fatalf("w did not unwrap: %q", rows[0])
	}

	// G reaches the last wrapped row and widening the screen keeps the content in view.
	items := make([]core.Summary, 12)
	for i := range items {
		items[i] = wf.Summary
		items[i].Ref.Name += strconv.Itoa(i)
		items[i].Ref.UID = "uid-" + strconv.Itoa(i) + "-abc"
	}
	for _, w := range []int{60, 64} {
		for _, h := range []int{12, 14} {
			m, _ := rawRoot(t)
			m.listView.SetItems(items, testkit.FixtureEpoch)
			resize(t, m, w, h)
			keys(m, "F", "w", "G")
			body := strings.TrimRight(strings.Join(strings.Split(screen(m), "\n")[:h-1], "\n"), "\n")
			if !strings.HasSuffix(body, "-abc") {
				t.Fatalf("%dx%d: G did not reach the last wrapped row\n%s", w, h, screen(m))
			}
			resize(t, m, 120, 30)
			if rows := strings.Split(screen(m), "\n"); !strings.HasPrefix(rows[0], wf.Summary.Ref.Name) {
				t.Fatalf("%dx%d widened: first row = %q", w, h, rows[0])
			}
		}
	}
}

// F and ctrl+f enter the raw view from the logs too; f stays in logs to follow.
func TestFEntersTheRawViewFromLogs(t *testing.T) {
	m, wf := rawRoot(t)
	m.Update(OpenLogsMsg{Ref: wf.Summary.Ref, Container: "main"})
	if m.route != RouteLogs {
		t.Fatalf("route = %v, want logs", m.route)
	}
	_, _ = m.Update(tea.KeyPressMsg{Code: 'f', Text: "f"})
	if m.rawMode {
		t.Fatal("lowercase f must follow logs, not enter raw view")
	}
	_, _ = m.Update(tea.KeyPressMsg{Code: 'f', ShiftedCode: 'F', Mod: tea.ModShift, Text: "F"})
	if !m.rawMode {
		t.Fatal("F must enter the raw view from the logs route")
	}
	_, _ = m.Update(tea.KeyPressMsg{Code: 'f', ShiftedCode: 'F', Mod: tea.ModShift, Text: "F"})
	if m.rawMode {
		t.Fatal("F must leave the raw view")
	}

	_, _ = m.Update(tea.KeyPressMsg{Code: 'f', Mod: tea.ModCtrl})
	if !m.rawMode {
		t.Fatal("ctrl+f must still enter the raw view")
	}
}

// y copies the selection and says so.
func TestCopyReportsWhatItPutOnTheClipboard(t *testing.T) {
	m, wf := rawRoot(t)
	cmd := keys(m, "y")
	if cmd == nil {
		t.Fatal("y produced no clipboard command")
	}
	if !strings.Contains(m.flash, "copied") {
		t.Fatalf("y did not report its result: %q", m.flash)
	}
	if got := m.copyText(); got != wf.Summary.Ref.Name {
		t.Fatalf("copied %q, want the selected workflow name", got)
	}
}

func TestTheReportClearsOnTheNextKey(t *testing.T) {
	m, _ := rawRoot(t)
	keys(m, "y")
	if m.flash == "" {
		t.Fatal("expected a report after copying")
	}
	keys(m, "j")
	if m.flash != "" {
		t.Fatalf("the report survived the next key: %q", m.flash)
	}
}

// o needs a webURL and says so without one.
func TestOpenInBrowserNeedsAConfiguredWebAddress(t *testing.T) {
	m, _ := rawRoot(t)
	var opened []string
	m.openURL = func(u string) error { opened = append(opened, u); return nil }

	keys(m, "o")
	if len(opened) != 0 {
		t.Fatalf("opened %v with no web address configured", opened)
	}
	if !strings.Contains(m.flash, "webURL") {
		t.Fatalf("the reason was not stated: %q", m.flash)
	}

	m.SetWebURL("https://argo.example.com/")
	keys(m, "o")
	want := "https://argo.example.com/workflows/ns/deploy-multi-layer-abc"
	if len(opened) != 1 || opened[0] != want {
		t.Fatalf("opened %v, want [%s]", opened, want)
	}
}

// If no browser starts, the link must still reach the reader.
func TestAFailedBrowserOpenStillCopiesTheLink(t *testing.T) {
	m, _ := rawRoot(t)
	m.SetWebURL("https://argo.example.com")
	m.openURL = func(string) error { return errors.New("no browser") }

	cmd := keys(m, "o")
	if cmd == nil {
		t.Fatal("a failed open must still return the clipboard command")
	}
	if !strings.Contains(m.flash, "clipboard") {
		t.Fatalf("the fallback was not stated: %q", m.flash)
	}
}

// The raw view only scrolls and leaves; no key there starts an action or opens help.
func TestTheRawViewOnlyScrollsAndLeaves(t *testing.T) {
	m, _ := rawRoot(t)
	keys(m, "F")
	for _, k := range []string{"a", "s", "u", "r", "enter", "?"} {
		keys(m, k)
		if m.actionView != nil && m.actionView.State() != actions.StateIdle {
			t.Fatalf("key %q opened the action pane from the raw view", k)
		}
		if m.help.IsOpen() {
			t.Fatalf("key %q opened help behind the raw view", k)
		}
		if !m.rawMode {
			t.Fatalf("key %q left the raw view", k)
		}
	}
}
