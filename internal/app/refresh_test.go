package app

import (
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/ficaa1/micko/internal/core"
	"github.com/ficaa1/micko/internal/testkit"
)

// The tick re-arms off the list route.
func TestTheTickSurvivesLeavingTheListRoute(t *testing.T) {
	wf := workflowFixture("wf-1")
	f := &testkit.FakeReader{Workflows: map[core.Ref]core.Workflow{wf.Summary.Ref: wf}}
	m := testRoot(t, f)
	m.listState.items = []core.Summary{wf.Summary}

	m.Update(OpenWorkflowMsg{Ref: wf.Summary.Ref})
	if m.route != RouteDetail {
		t.Fatalf("route = %v, want detail", m.route)
	}
	m.detailState.loading = false

	_, cmd := m.Update(tickMsg{})
	if cmd == nil {
		t.Fatal("a tick on the detail route produced no command: the poll chain is dead")
	}
	var rearmed bool
	for _, msg := range runCmd(cmd) {
		if _, ok := msg.(tickMsg); ok {
			rearmed = true
		}
	}
	if !rearmed {
		t.Fatal("the tick was not re-armed off the list route")
	}
}

// Only one tick chain is ever armed.
func TestTheTickChainNeverForks(t *testing.T) {
	m := testRoot(t, &testkit.FakeReader{})
	m.route = RouteDetail

	first := m.armTick()
	if first == nil {
		t.Fatal("the first arm produced no tick")
	}
	if second := m.armTick(); second != nil {
		t.Fatal("a second tick was armed while one was already scheduled")
	}
	m.Update(tickMsg{})
	if !m.tickArmed {
		t.Fatal("handling a tick must re-arm exactly one replacement")
	}
}

func TestLeavingDetailRefreshesTheList(t *testing.T) {
	wf := workflowFixture("wf-1")
	f := &testkit.FakeReader{Workflows: map[core.Ref]core.Workflow{wf.Summary.Ref: wf}}
	m := testRoot(t, f)
	m.listState.items = []core.Summary{wf.Summary}
	m.Update(OpenWorkflowMsg{Ref: wf.Summary.Ref})
	m.listState.loading = false

	cmd := m.back()
	if m.route != RouteList {
		t.Fatalf("route = %v, want list", m.route)
	}
	if cmd == nil {
		t.Fatal("returning to the list started no refresh")
	}
	if !m.listState.loading {
		t.Fatal("the list refresh was not started")
	}

	// With a live watch and fresh list, leaving detail skips the redundant list fetch.
	m.listState.loading = false
	m.watchMode = "watch"
	m.setInflight("watch", uint64(m.watchAttempt), func() {})
	m.Update(OpenWorkflowMsg{Ref: wf.Summary.Ref})
	if cmd := m.back(); cmd != nil || m.listState.loading {
		t.Fatalf("live watch back() refetched list: cmd=%v loading=%v", cmd != nil, m.listState.loading)
	}
}

// r refetches the open workflow.
func TestRRefreshesTheOpenWorkflow(t *testing.T) {
	wf := workflowFixture("wf-1")
	f := &testkit.FakeReader{Workflows: map[core.Ref]core.Workflow{wf.Summary.Ref: wf}}
	m := testRoot(t, f)
	m.listState.items = []core.Summary{wf.Summary}
	m.Update(OpenWorkflowMsg{Ref: wf.Summary.Ref})
	m.detailState.loading = false

	cmd := keys(m, "r")
	if cmd == nil {
		t.Fatal("r on the detail route produced no refetch")
	}
	var got bool
	for _, msg := range runCmd(cmd) {
		if d, ok := msg.(detailLoadedMsg); ok && d.Workflow.Summary.Ref.Name == "wf-1" {
			got = true
		}
	}
	if !got {
		t.Fatal("r did not fetch the open workflow")
	}
}

// Off the list, a tick recollects the snapshot only after a list failure or reconnect.
func TestATickRecollectsOnlyAStaleSnapshotOffTheList(t *testing.T) {
	for _, c := range []struct {
		name  string
		setup func(m *Root)
		want  bool
	}{
		{"fresh", func(*Root) {}, false},
		{"list failed", func(m *Root) {
			m.handleListLoaded(listLoadedMsg{
				genStamp: genStamp{Conn: m.connGen, Sel: m.selGen},
				Err:      &core.APIError{Kind: core.ErrUnavailable, Message: "stale"},
			})
		}, true},
		{"reconnected", func(m *Root) {
			m.SetConnectionState(false, "")
			m.SetConnectionState(true, "")
		}, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			wf := workflowFixture("wf-1")
			m := testRoot(t, fixtureReader(wf))
			m.listState.items = []core.Summary{wf.Summary}
			m.Update(OpenWorkflowMsg{Ref: wf.Summary.Ref})
			m.detailState.loading = false
			c.setup(m)

			m.Update(tickMsg{})
			if m.listState.loading != c.want {
				t.Fatalf("recollected %v, want %v", m.listState.loading, c.want)
			}
		})
	}
}

// A live watch slows polling only for workflows it covers.
func TestALiveWatchSlowsThePoll(t *testing.T) {
	wf := workflowFixture("wf-1")
	other := workflowFixture("wf-2")
	finished := workflowFixture("wf-done")
	finished.Summary.Phase = "Succeeded"
	cases := []struct {
		name     string
		open     *core.Workflow
		live     bool
		after    time.Duration
		wantPoll bool
	}{
		{"list, live watch", nil, true, 5 * time.Second, false},
		{"list, live watch, a minute on", nil, true, time.Minute, true},
		{"list, no watch", nil, false, 5 * time.Second, true},
		{"detail, live watch", &wf, true, 5 * time.Second, false},
		{"detail, live watch, a minute on", &wf, true, time.Minute, true},
		{"detail outside the snapshot", &other, true, 5 * time.Second, true},
		{"detail, no watch", &wf, false, 5 * time.Second, true},
		{"finished detail skipped", &finished, false, time.Minute, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			m := testRoot(t, fixtureReader(wf, other, finished))
			clock := m.deps.clock.(*testkit.FakeClock)
			m.listState.items = []core.Summary{wf.Summary, finished.Summary}
			purpose := "list"
			m.startListGeneration()
			m.cancelInflight("list")
			m.listState.loading = false
			if c.open != nil {
				purpose = "detail"
				m.Update(OpenWorkflowMsg{Ref: c.open.Summary.Ref})
				m.detailState.workflow = *c.open
				m.cancelInflight("detail")
				m.detailState.loading = false
			}
			if c.live {
				m.watchMode = "watch"
				m.setInflight("watch", uint64(m.watchAttempt), func() {})
			}
			clock.Advance(c.after)
			m.Update(tickMsg{})
			if got := m.hasInflight(purpose); got != c.wantPoll {
				t.Errorf("%s polled = %v, want %v", purpose, got, c.wantPoll)
			}
		})
	}
}

// Reopening a finished workflow reuses the detail cache without a Get, and
// watch events arriving during an in-flight detail fetch coalesce into one follow-up.
func TestDetailCacheAndWatchCoalescing(t *testing.T) {
	done := workflowFixture("wf-done")
	done.Summary.Phase = "Succeeded"
	done.Summary.ResourceVersion = "10"
	t.Run("cached details keep their Kubernetes context until refreshed", func(t *testing.T) {
		f := fixtureReader(done)
		reader := &fallbackReader{Reader: f, denial: core.ErrForbidden}
		m := testRoot(t, f)
		m.Adopt(&Connection{Reader: reader, Namespace: "ns", FallbackKubeContext: "personal"})
		m.Update(tea.WindowSizeMsg{Width: 120, Height: 24})
		open := func() {
			_, cmd := m.Update(OpenWorkflowMsg{Ref: done.Summary.Ref})
			deliver(m, cmd)
		}
		open()
		keys(m, "esc")
		reader.denial = ""
		open()
		if f.GetCalls != 1 || !strings.Contains(screen(m), "kube: personal") {
			t.Fatalf("cached detail lost its source or fetched again (%d requests)", f.GetCalls)
		}
		deliver(m, keys(m, "r"))
		if strings.Contains(screen(m), "kube: personal") {
			t.Fatal("Argo refresh kept the cached Kubernetes context")
		}
	})

	running := workflowFixture("wf-run")
	running.Summary.Phase = "Running"
	running.Summary.ResourceVersion = "20"

	f := fixtureReader(done, running)
	m := testRoot(t, f)
	m.listState.items = []core.Summary{done.Summary, running.Summary}

	// First open fetches; reopening the finished run hits the cache.
	deliver(m, m.openWorkflow(done.Summary.Ref))
	if f.GetCalls != 1 {
		t.Fatalf("first open GetCalls = %d, want 1", f.GetCalls)
	}
	m.back()
	m.listState.loading = false
	deliver(m, m.openWorkflow(done.Summary.Ref))
	if f.GetCalls != 1 {
		t.Fatalf("cached reopen GetCalls = %d, want 1", f.GetCalls)
	}
	// Explicit r still refreshes.
	deliver(m, keys(m, "r"))
	if f.GetCalls != 2 {
		t.Fatalf("r GetCalls = %d, want 2", f.GetCalls)
	}

	// Watch events during an in-flight detail fetch mark dirty instead of canceling it.
	cmd := m.openWorkflow(running.Summary.Ref)
	firstID := m.inflight["detail"].id
	m.applyWatchEvent(watchEventMsg{
		genStamp: genStamp{Conn: m.connGen, Attempt: m.watchAttempt},
		Event:    core.WatchEvent{Type: core.WatchModified, Summary: running.Summary, ResourceVersion: "21"},
	})
	if m.inflight["detail"].id != firstID || !m.detailState.dirty {
		t.Fatalf("watch event replaced in-flight detail fetch: id=%d want=%d dirty=%v", m.inflight["detail"].id, firstID, m.detailState.dirty)
	}
	// Completing the in-flight fetch triggers exactly one follow-up fetch.
	beforeGets := f.GetCalls
	deliver(m, cmd)
	if f.GetCalls != beforeGets+2 {
		t.Fatalf("coalesced follow-up GetCalls = %d, want %d", f.GetCalls, beforeGets+2)
	}

	// A list refresh started before opening a workflow still applies, clears
	// list loading, and refreshes open detail when the workflow changed.
	listCmd := m.startListGeneration()
	running.Summary.ResourceVersion = "22"
	running.Summary.Suspended = true
	f.Workflows[running.Summary.Ref] = running
	deliver(m, m.openWorkflow(done.Summary.Ref))
	deliver(m, m.openWorkflow(running.Summary.Ref))
	running.Summary.ResourceVersion = "23"
	running.Summary.Suspended = false
	f.Workflows[running.Summary.Ref] = running
	beforeGets = f.GetCalls
	deliver(m, listCmd)
	if m.listState.loading {
		t.Fatal("list loading stayed true after reply arrived under a new selection")
	}
	if f.GetCalls != beforeGets+1 || m.detailState.workflow.Summary.ResourceVersion != "23" {
		t.Fatalf("list refresh did not update open detail: gets=%d want=%d rv=%q", f.GetCalls, beforeGets+1, m.detailState.workflow.Summary.ResourceVersion)
	}

	// Watch events arriving while viewing logs mark detail dirty and refetch on esc,
	// even if an older detail fetch was in flight when logs opened.
	m.startDetailFetch()
	deliver(m, m.openLogs(OpenLogsMsg{Ref: running.Summary.Ref, Container: "main"}))
	running.Summary.ResourceVersion = "24"
	f.Workflows[running.Summary.Ref] = running
	m.applyWatchEvent(watchEventMsg{
		genStamp: genStamp{Conn: m.connGen, Attempt: m.watchAttempt},
		Event:    core.WatchEvent{Type: core.WatchModified, Summary: running.Summary, ResourceVersion: "24"},
	})
	beforeGets = f.GetCalls
	deliver(m, m.back())
	if f.GetCalls != beforeGets+1 || m.detailState.workflow.Summary.ResourceVersion != "24" {
		t.Fatalf("returning from logs did not refresh dirty detail: gets=%d want=%d rv=%q", f.GetCalls, beforeGets+1, m.detailState.workflow.Summary.ResourceVersion)
	}

	// A superseded list reply with an older request ID is dropped even under the same listGen.
	older := m.startListGeneration()
	newer := m.startListGeneration()
	deliver(m, newer)
	oldMsg := runCmd(older)[0].(listLoadedMsg)
	oldMsg.Page.Items = nil
	m.Update(oldMsg)
	if len(m.listState.items) == 0 {
		t.Fatal("superseded list reply overwrote newer snapshot")
	}

	// Archived detail never reuses a cached live running workflow.
	archivedCopy := running
	archivedCopy.Summary.Phase = "Succeeded"
	f.ArchivedWorkflows = []core.Workflow{archivedCopy}
	deliver(m, m.openArchived(running.Summary.Ref))
	if m.detailState.workflow.Summary.Phase != "Succeeded" {
		t.Fatalf("openArchived reused live cached phase %q, want Succeeded", m.detailState.workflow.Summary.Phase)
	}
}
