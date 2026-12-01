package app

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/ficaa1/micko/internal/core"
	"github.com/ficaa1/micko/internal/journal"
	"github.com/ficaa1/micko/internal/testkit"
	"github.com/ficaa1/micko/internal/ui/actions"
)

// fleet applies actions like a server and records every request.
type fleet struct {
	*testkit.FakeReader
	// sent is every Execute call, in order.
	sent []core.ActionRequest
	// failSend makes Execute fail for these names, after "sending".
	failSend map[string]error
	// replaced names answer Get with a new UID, as after a re-create.
	replaced map[string]bool
}

func (f *fleet) Get(ctx context.Context, ref core.Ref) (core.Workflow, error) {
	wf, err := f.FakeReader.Get(ctx, ref)
	if err == nil && f.replaced[ref.Name] {
		wf.Summary.Ref.UID = "replacement-" + ref.UID
	}
	return wf, err
}

func (f *fleet) Execute(_ context.Context, req core.ActionRequest) (core.ActionResult, error) {
	f.sent = append(f.sent, req)
	if err := f.failSend[req.Ref.Name]; err != nil {
		return core.ActionResult{Action: req.Action, Target: req.Ref, Outcome: core.ActionUnknown}, err
	}
	wf, ok := f.Workflows[req.Ref]
	if !ok {
		return core.ActionResult{}, core.ErrNotFoundf("workflow %s not found", req.Ref.Name)
	}
	switch req.Action {
	case core.ActionStop, core.ActionTerminate:
		wf.Summary.Phase = "Failed"
	case core.ActionSuspend:
		wf.Summary.Suspended = true
	case core.ActionResume:
		wf.Summary.Suspended = false
	case core.ActionRetry:
		wf.Summary.Phase = "Running"
	case core.ActionDelete:
		delete(f.Workflows, req.Ref)
		return core.ActionResult{Action: req.Action, Target: req.Ref, Outcome: core.ActionAccepted}, nil
	}
	f.Workflows[req.Ref] = wf
	ref := req.Ref
	return core.ActionResult{Action: req.Action, Target: req.Ref, Affected: &ref, Outcome: core.ActionAccepted, Workflow: &wf}, nil
}

func (f *fleet) sentNames() []string {
	var out []string
	for _, r := range f.sent {
		out = append(out, r.Ref.Name)
	}
	return out
}

// newFleet is an armed root on a fresh list of workflows, running unless a
// name ends in =Phase; =Suspended is a suspended running workflow.
func newFleet(t *testing.T, names ...string) (*Root, *fleet) {
	t.Helper()
	f := &fleet{FakeReader: &testkit.FakeReader{Workflows: map[core.Ref]core.Workflow{}}, failSend: map[string]error{}, replaced: map[string]bool{}}
	var items []core.Summary
	for i, name := range names {
		name, phase, _ := strings.Cut(name, "=")
		suspended := phase == "Suspended"
		if phase == "" || suspended {
			phase = "Running"
		}
		wf := testkit.SyntheticWorkflow("ns", name, phase, testkit.FixtureEpoch.Add(-time.Duration(i)*time.Minute))
		wf.Summary.Suspended = suspended
		f.Workflows[wf.Summary.Ref] = wf
		f.Order = append(f.Order, wf.Summary.Ref)
		items = append(items, wf.Summary)
	}
	m := armedRoot(f, actions.Options{Server: "https://argo.test", Profile: "dev"})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	m.handleListLoaded(listLoadedMsg{Page: core.Page{Items: items}})
	shortObservation(t)
	return m, f
}

// drive feeds action commands back until the chain ends, calling before ahead of each bulk step.
func drive(m *Root, cmd tea.Cmd, before func(step int)) {
	step := 0
	for i := 0; cmd != nil && i < 100; i++ {
		msg := cmd()
		switch msg.(type) {
		case bulkStepMsg:
			if before != nil {
				before(step)
			}
			step++
		case actions.BulkIntentMsg, actions.ActionIntentMsg, actionResultMsg:
		default:
			return
		}
		_, cmd = m.Update(msg)
	}
}

// wantOutcomes fails unless the screen shows every outcome line.
func wantOutcomes(t *testing.T, m *Root, lines ...string) {
	t.Helper()
	view := screen(m)
	for _, line := range lines {
		if !strings.Contains(view, line) {
			t.Errorf("outcome lacks %q:\n%s", line, view)
		}
	}
}

// Marked workflows are acted on one at a time, in display order, once each.
func TestBulkStopRunsOncePerTargetInOrder(t *testing.T) {
	m, f := newFleet(t, "wf-a", "wf-b", "wf-c")
	keys(m, "space", "j", "space", "j", "space")
	if m.listView.MarkCount() != 3 {
		t.Fatalf("marks = %d", m.listView.MarkCount())
	}
	keys(m, "a")
	if m.actionView == nil || !m.actionView.Bulk() || m.actionView.State() != actions.StateMenu {
		t.Fatalf("a did not open the bulk menu")
	}
	drive(m, keys(m, "s", "y"), nil)
	rows := m.listView.Rows()
	want := []string{rows[0].Ref.Name, rows[1].Ref.Name, rows[2].Ref.Name}
	if got := f.sentNames(); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("sent %v, want %v", got, want)
	}
	if m.actionView.State() != actions.StateOutcome {
		t.Fatalf("state = %v, want the outcome pane", m.actionView.State())
	}
	wantOutcomes(t, m, "CONFIRMED  ns/wf-a", "CONFIRMED  ns/wf-b", "CONFIRMED  ns/wf-c")
	view := screen(m)
	if !strings.Contains(view, "total: 3 confirmed, 0 accepted, 0 refused, 0 unknown (3 workflows)") ||
		!strings.Contains(view, "CONFIRMED  ns/wf-b — phase Failed") {
		t.Fatalf("outcome pane:\n%s", view)
	}
}

// A replaced target is refused unsent; the rest run.
func TestBulkRefusesAReplacedTargetAndContinues(t *testing.T) {
	m, f := newFleet(t, "wf-a", "wf-b", "wf-c")
	f.replaced["wf-b"] = true
	keys(m, "space", "j", "space", "j", "space", "a")
	drive(m, keys(m, "s", "y"), nil)
	for _, name := range f.sentNames() {
		if name == "wf-b" {
			t.Fatal("a request was sent for the replaced workflow")
		}
	}
	wantOutcomes(t, m, "CONFIRMED  ns/wf-a", "REFUSED    ns/wf-b", "CONFIRMED  ns/wf-c")
	if !strings.Contains(screen(m), "REFUSED    ns/wf-b — not sent: workflow UID mismatch") {
		t.Fatalf("the refusal reason is not shown:\n%s", screen(m))
	}
}

// A target whose send failed is UNKNOWN and never resent.
func TestBulkNeverResendsAnUnknownTarget(t *testing.T) {
	m, f := newFleet(t, "wf-a", "wf-b")
	f.failSend["wf-a"] = errors.New("connection reset after send")
	keys(m, "space", "j", "space", "a")
	drive(m, keys(m, "s", "y"), nil)
	counts := map[string]int{}
	for _, name := range f.sentNames() {
		counts[name]++
	}
	if counts["wf-a"] != 1 || counts["wf-b"] != 1 {
		t.Fatalf("sends = %v, want exactly one each", counts)
	}
	wantOutcomes(t, m, "UNKNOWN    ns/wf-a", "CONFIRMED  ns/wf-b")
}

// A target that no longer applies is refused unsent.
func TestBulkRefusesATargetThatNoLongerApplies(t *testing.T) {
	m, f := newFleet(t, "wf-a", "wf-b")
	keys(m, "space", "j", "space", "a")
	cmd := keys(m, "s", "y")
	// wf-b finishes on its own while the run is in progress.
	for ref, wf := range f.Workflows {
		if ref.Name == "wf-b" {
			wf.Summary.Phase = "Succeeded"
			f.Workflows[ref] = wf
		}
	}
	drive(m, cmd, nil)
	wantOutcomes(t, m, "REFUSED    ns/wf-b")
	if len(f.sent) != 1 {
		t.Fatalf("sent %v, want only wf-a", f.sentNames())
	}
}

// Data going stale mid-run refuses every target not yet sent.
func TestBulkStopsWhenTheDataGoesStale(t *testing.T) {
	m, f := newFleet(t, "wf-a", "wf-b", "wf-c")
	keys(m, "space", "j", "space", "j", "space", "a")
	drive(m, keys(m, "s", "y"), func(step int) {
		if step == 0 {
			m.SetConnectionState(false, "")
		}
	})
	if len(f.sent) != 1 {
		t.Fatalf("sent %v after the connection was lost", f.sentNames())
	}
	wantOutcomes(t, m, "CONFIRMED  ns/wf-a", "REFUSED    ns/wf-b", "REFUSED    ns/wf-c")
	if !strings.Contains(screen(m), "REFUSED    ns/wf-b — not sent: actions blocked before it was sent (connection lost") {
		t.Fatalf("missing connection refusal: %s", screen(m))
	}
}

// Esc during a run stops it after the request in flight.
func TestBulkEscStopsAfterTheRequestInFlight(t *testing.T) {
	m, f := newFleet(t, "wf-a", "wf-b", "wf-c")
	keys(m, "space", "j", "space", "j", "space", "a")
	drive(m, keys(m, "s", "y"), func(step int) {
		if step == 0 {
			keys(m, "esc")
		}
	})
	if len(f.sent) != 1 {
		t.Fatalf("sent %v after esc", f.sentNames())
	}
	wantOutcomes(t, m, "CONFIRMED  ns/wf-a", "REFUSED    ns/wf-b", "REFUSED    ns/wf-c")
	if !strings.Contains(screen(m), "1 confirmed, 0 accepted, 2 refused, 0 unknown (3 workflows)") {
		t.Fatalf("screen lacks the stopped total:\n%s", screen(m))
	}
}

// Closing the bulk outcome clears the marks and refreshes the list, at any width.
func TestClosingTheBulkOutcomeRefreshesAndClearsTheMarks(t *testing.T) {
	for _, c := range []struct {
		key   string
		width int
	}{{"esc", 120}, {"enter", 120}, {"enter", 42}} {
		m, _ := newFleet(t, "wf-a", "wf-b")
		keys(m, "space", "j", "space", "a")
		drive(m, keys(m, "s", "y"), nil)
		m.Update(tea.WindowSizeMsg{Width: c.width, Height: 24})
		listsBefore := m.deps.reader.(*fleet).ListCalls
		cmd := keys(m, c.key)
		if m.actionView.State() != actions.StateIdle || m.listView.MarkCount() != 0 {
			t.Fatalf("%s at width %d: state=%v marks=%d", c.key, c.width, m.actionView.State(), m.listView.MarkCount())
		}
		if cmd == nil || !m.listState.loading {
			t.Fatalf("%s at width %d: closing the outcome did not refresh the list", c.key, c.width)
		}
		runCmd(cmd)
		if m.deps.reader.(*fleet).ListCalls == listsBefore {
			t.Fatalf("%s at width %d: no list request followed the close", c.key, c.width)
		}
	}
}

// a on the list acts on the selected row, behind the same freshness gate.
func TestListActionKeyActsOnTheSelectionBehindTheFreshnessGate(t *testing.T) {
	m, _ := newFleet(t, "wf-a", "wf-b")
	keys(m, "j", "a")
	if m.actionView.Bulk() || m.actionView.Ref() != m.listView.SelectedRef() || m.actionView.State() != actions.StateMenu {
		t.Fatalf("menu: bulk=%v ref=%v state=%v", m.actionView.Bulk(), m.actionView.Ref(), m.actionView.State())
	}
	keys(m, "esc")
	m.SetConnectionState(false, "")
	keys(m, "a")
	if m.actionView.State() != actions.StateUnavailable || !strings.Contains(m.actionView.View().Content, "connection lost") {
		t.Fatalf("stale list action: state=%v view=%s", m.actionView.State(), m.actionView.View().Content)
	}
}

func TestANamespaceSwitchClearsTheMarks(t *testing.T) {
	m, _ := newFleet(t, "wf-a", "wf-b")
	keys(m, "space")
	m.switchNamespace("other")
	if m.listView.MarkCount() != 0 {
		t.Fatalf("marks = %d after the switch", m.listView.MarkCount())
	}
}

// The demo refuses every write, bulk or single, and writes no journal.
func TestTheDemoRefusesBulkWritesAndJournalsNothing(t *testing.T) {
	m, f := newFleet(t, "wf-a", "wf-b")
	m.actionOpts = actions.Options{AllowActions: true, Demo: true}
	path := stateJournal(t)
	m.SetJournal(journal.Open())
	keys(m, "space", "j", "space", "a")
	if m.actionView.State() != actions.StateUnavailable || !strings.Contains(m.actionView.View().Content, "demo mode") {
		t.Fatalf("demo bulk menu: state=%v", m.actionView.State())
	}
	reqs := []core.ActionRequest{{Ref: m.listView.Marked()[0].Ref, Action: core.ActionStop, Confirmation: core.Confirmation{Confirmed: true}}}
	if cmd := m.startBulk(reqs); cmd != nil {
		t.Fatal("the demo started a bulk action")
	}
	if cmd := m.startAction(reqs[0]); cmd != nil {
		t.Fatal("the demo started an action")
	}
	if len(f.sent) != 0 {
		t.Fatalf("sent %v in the demo", f.sentNames())
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("the demo wrote a journal: %v", err)
	}
}

// stateJournal points the default journal path into a temp dir and returns it.
func stateJournal(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("XDG_STATE_HOME", dir)
	return filepath.Join(dir, "micko", "actions.jsonl")
}

// readJournal is every entry the journal at path holds.
func readJournal(t *testing.T, path string) []journal.Entry {
	t.Helper()
	fh, err := os.Open(path)
	if err != nil {
		t.Fatalf("open journal: %v", err)
	}
	defer fh.Close()
	var out []journal.Entry
	sc := bufio.NewScanner(fh)
	for sc.Scan() {
		var e journal.Entry
		if err := json.Unmarshal(sc.Bytes(), &e); err != nil {
			t.Fatalf("journal line %q: %v", sc.Text(), err)
		}
		out = append(out, e)
	}
	return out
}

// Every attempt is journaled with its outcome, profile and server.
func TestEveryAttemptIsJournaled(t *testing.T) {
	m, f := newFleet(t, "wf-a", "wf-b")
	f.replaced["wf-b"] = true
	path := stateJournal(t)
	m.SetJournal(journal.Open())
	keys(m, "space", "j", "space", "a")
	drive(m, keys(m, "s", "y"), nil)
	entries := readJournal(t, path)
	if len(entries) != 2 {
		t.Fatalf("entries = %+v", entries)
	}
	byName := map[string]journal.Entry{}
	for _, e := range entries {
		byName[e.Name] = e
		if e.Profile != "dev" || e.Server != "https://argo.test" || e.Namespace != "ns" || e.Verb != "stop" || e.UID == "" || e.Time.IsZero() {
			t.Fatalf("entry = %+v", e)
		}
	}
	if byName["wf-a"].Outcome != "confirmed" || byName["wf-b"].Outcome != "refused" || !strings.Contains(byName["wf-b"].Error, "UID mismatch") {
		t.Fatalf("entries = %+v", entries)
	}
}

// A journal write failure is reported once and changes nothing else.
func TestAJournalFailureIsIsolatedAndReportedOnce(t *testing.T) {
	m, f := newFleet(t, "wf-a", "wf-b")
	if err := os.MkdirAll(stateJournal(t), 0o700); err != nil {
		t.Fatal(err)
	}
	m.SetJournal(journal.Open())

	keys(m, "space", "a")
	drive(m, keys(m, "s", "y"), nil)
	if len(f.sent) != 1 {
		t.Fatalf("sent %v", f.sentNames())
	}
	if !strings.Contains(m.flash, "action journal not written") || !strings.Contains(m.flash, "stop confirmed") {
		t.Fatalf("flash = %q", m.flash)
	}
	keys(m, "j", "a")
	drive(m, keys(m, "s", "y"), nil)
	if len(f.sent) != 2 {
		t.Fatalf("the second action was not sent: %v", f.sentNames())
	}
	if strings.Contains(m.flash, "journal") {
		t.Fatalf("the journal failure was reported twice: %q", m.flash)
	}
}

// Delete takes a second, distinct confirmation and is sent as final.
func TestDeleteIsSentFinal(t *testing.T) {
	m, fl := newFleet(t, "wf-a")
	keys(m, "a", "d", "y")
	drive(m, keys(m, "D"), nil)
	if len(fl.sent) != 1 || fl.sent[0].Action != core.ActionDelete || !fl.sent[0].Confirmation.Final {
		t.Fatalf("sent = %+v", fl.sent)
	}
	if !strings.Contains(m.flash, "delete confirmed") {
		t.Fatalf("flash = %q", m.flash)
	}
}

func TestDeletingFromTheDetailReturnsToTheList(t *testing.T) {
	m, f := newFleet(t, "wf-a", "wf-b")
	m.Update(OpenWorkflowMsg{Ref: m.listView.SelectedRef()})
	if m.route != RouteDetail {
		t.Fatalf("route = %v", m.route)
	}
	keys(m, "a", "d", "y")
	drive(m, keys(m, "D"), nil)
	if len(f.sent) != 1 || m.route != RouteList {
		t.Fatalf("sent=%v route=%v, want one delete and the list", f.sentNames(), m.route)
	}
}

// The selected action row stays on screen at every terminal height.
func TestTheSelectedActionStaysVisible(t *testing.T) {
	cases := []struct {
		name string
		open func(t *testing.T) *Root
	}{
		{"bulk", func(t *testing.T) *Root {
			m, _ := newFleet(t, "wf-a", "wf-b")
			keys(m, "space", "j", "space")
			return m
		}},
		{"mixed bulk", func(t *testing.T) *Root {
			m, _ := newFleet(t, "wf-a", "wf-b=Suspended", "wf-c=Failed")
			keys(m, "space", "j", "space", "j", "space")
			return m
		}},
		{"single", func(t *testing.T) *Root {
			m, _ := newFleet(t, "wf-a")
			return m
		}},
		{"cron", func(t *testing.T) *Root {
			m, _ := demoRoot(t)
			m.actionOpts = actions.Options{AllowActions: true}
			runLine(m, "cron")
			return m
		}},
	}
	for _, c := range cases {
		shownBefore := 0
		for h := 3; h <= 30; h++ {
			m := c.open(t)
			m.Update(tea.WindowSizeMsg{Width: 80, Height: h})
			deliver(m, typeKeys(m, "a"))
			avail := m.actionView.Available()
			if len(avail) < 2 {
				t.Fatalf("%s: the menu offers %d actions", c.name, len(avail))
			}
			shown := 0
			for _, a := range avail {
				if strings.Contains(screen(m), "] "+menuLabel(a.Action)) {
					shown++
				}
			}
			if shown < shownBefore {
				t.Fatalf("%s: %d choices at height %d, %d one row shorter:\n%s", c.name, shown, h, shownBefore, screen(m))
			}
			shownBefore = shown
			if shown == 0 && h >= 4 {
				t.Fatalf("%s: no choice at height %d, which has a body row:\n%s", c.name, h, screen(m))
			}
			if shown == 0 {
				keys(m, "j", "enter", "d")
				if m.actionView.State() != actions.StateMenu {
					t.Fatalf("%s at height %d: a key acted on a menu with no visible row", c.name, h)
				}
				continue
			}
			for i, a := range avail {
				if i > 0 {
					keys(m, "j")
				}
				if got := selectedLine(screen(m)); !strings.Contains(got, "] "+menuLabel(a.Action)) {
					t.Fatalf("%s at height %d: %s is selected, the screen shows %q:\n%s", c.name, h, a.Action, got, screen(m))
				}
			}
			m.Update(tea.WindowSizeMsg{Width: 80, Height: h + 1})
			if got := selectedLine(screen(m)); !strings.Contains(got, "] "+menuLabel(avail[len(avail)-1].Action)) {
				t.Fatalf("%s: growing from height %d hid the selection:\n%s", c.name, h, screen(m))
			}
			// A confirmation that does not show its verb and target takes no y.
			keys(m, "enter")
			view, opened := screen(m), m.actionView.State()
			named := strings.Contains(view, "action:") || strings.Contains(view, "Create one new workflow") || strings.Contains(view, "scheduled runs")
			if keys(m, "y"); !named && m.actionView.State() != opened {
				t.Fatalf("%s at height %d: y confirmed an unnamed action:\n%s", c.name, h+1, view)
			}
		}
		// Too narrow to name the action, the menu takes no key but esc.
		m := c.open(t)
		deliver(m, typeKeys(m, "a"))
		m.Update(tea.WindowSizeMsg{Width: 12, Height: 30})
		keys(m, "j", "enter", "y", "D")
		if m.actionView.State() != actions.StateMenu {
			t.Fatalf("%s: a key acted on a menu too narrow to read", c.name)
		}
		// Narrow but readable, the first action confirms.
		m = c.open(t)
		m.Update(tea.WindowSizeMsg{Width: 42, Height: 24})
		deliver(m, typeKeys(m, "a"))
		keys(m, "enter")
		opened := m.actionView.State()
		if keys(m, "y"); opened == actions.StateMenu || m.actionView.State() == opened {
			t.Fatalf("%s: a readable confirmation at 42x24 ignored enter or y:\n%s", c.name, screen(m))
		}
	}
}

// menuLabel is how the menu names action; a cron workflow's submit reads "run now".
func menuLabel(a core.Action) string {
	if a == core.ActionSubmit {
		return "run now"
	}
	return string(a)
}

// selectedLine is the screen line drawing the selected menu row, or "".
func selectedLine(view string) string {
	for _, l := range strings.Split(view, "\n") {
		if strings.Contains(l, "> [") {
			return l
		}
	}
	return ""
}
