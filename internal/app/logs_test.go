package app

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/ficaa1/micko/internal/core"
	"github.com/ficaa1/micko/internal/testkit"
)

// requestLog records every log request a fake reader receives.
type requestLog struct {
	mu   sync.Mutex
	reqs []core.LogRequest
}

func (r *requestLog) hook(req core.LogRequest) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.reqs = append(r.reqs, req)
	return nil
}

func (r *requestLog) all() []core.LogRequest {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]core.LogRequest(nil), r.reqs...)
}

// demoLogsRoot opens the nightly report's logs, recording every request.
func demoLogsRoot(t *testing.T) (*Root, *requestLog, core.Ref) {
	t.Helper()
	f := testkit.DemoReader(testkit.NewFakeClock(testkit.FixtureEpoch))
	rl := &requestLog{}
	f.StreamHook = rl.hook
	m := testRoot(t, f)
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	var ref core.Ref
	for _, r := range f.Order {
		if r.Name == "demo-nightly-report" {
			ref = r
		}
	}
	_, cmd := m.Update(OpenLogsMsg{Ref: ref, Container: "main"})
	deliver(m, cmd)
	m.View() // sizes the pane to the frame, as a real render does
	return m, rl, ref
}

// Workflow-wide log lines are labelled by step, not pod.
func TestWorkflowLogsAreLabelledBySteps(t *testing.T) {
	m, _, _ := demoLogsRoot(t)
	body := strings.Join(m.logsView.BodyLines(), "\n")
	for _, want := range []string{"transform(0)", "transform(2)", "onExit", "extract"} {
		if !strings.Contains(body, want) {
			t.Fatalf("the pane does not label lines with %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, "demo-nightly-report-transform-") {
		t.Fatalf("a line is still labelled by its pod name:\n%s", body)
	}
}

// A sources answer for a pane that has since been replaced is dropped.
func TestAStaleSourcesAnswerIsIgnored(t *testing.T) {
	m, _, ref := demoLogsRoot(t)
	wf, err := m.deps.reader.Get(context.Background(), ref)
	if err != nil {
		t.Fatal(err)
	}
	renamed := map[string]string{}
	for pod := range podSources(wf.Nodes) {
		renamed[pod] = "renamed-step"
	}
	m.Update(logSourcesMsg{genStamp: genStamp{Conn: m.connGen, Sel: m.selGen - 1}, Ref: ref, Sources: renamed})
	if strings.Contains(strings.Join(m.logsView.BodyLines(), "\n"), "renamed-step") {
		t.Fatal("a stale sources answer was applied")
	}
	m.Update(logSourcesMsg{genStamp: genStamp{Conn: m.connGen, Sel: m.selGen}, Ref: ref, Sources: renamed})
	if !strings.Contains(strings.Join(m.logsView.BodyLines(), "\n"), "renamed-step") {
		t.Fatal("a current sources answer was not applied")
	}
}

// The stream follows; ctrl+t reopens it with timestamps and marks the switch.
func TestTimestampsReopenTheStream(t *testing.T) {
	m, rl, ref := demoLogsRoot(t)
	before := len(rl.all())
	if before != 1 || rl.all()[0].Timestamps || !rl.all()[0].Follow {
		t.Fatalf("the first request: %+v", rl.all())
	}
	retained := len(m.logsView.RawLines())
	_, cmd := m.Update(tea.KeyPressMsg{Code: 't', Mod: tea.ModCtrl})
	deliver(m, cmd)
	reqs := rl.all()
	if len(reqs) != 2 {
		t.Fatalf("ctrl+t sent %d requests, want one more", len(reqs)-before)
	}
	if !reqs[1].Timestamps || reqs[1].Ref != ref || !reqs[1].Follow || reqs[1].Container != "main" {
		t.Fatalf("reopen request = %+v", reqs[1])
	}
	raw := m.logsView.RawLines()
	if len(raw) <= retained {
		t.Fatalf("the reopen dropped lines: %d, had %d", len(raw), retained)
	}
	if raw[retained] != "── server timestamps on: stream reopened from the start ──" {
		t.Fatalf("switch point = %q", raw[retained])
	}
	// The demo stamps the replayed lines the way the API does.
	if !strings.Contains(raw[retained+1], ".137000000Z ") {
		t.Fatalf("replayed line has no server timestamp: %q", raw[retained+1])
	}
	// A container switch keeps the choice.
	_, cmd = m.Update(OpenLogsMsg{Ref: ref, Container: "wait"})
	deliver(m, cmd)
	if last := rl.all()[len(rl.all())-1]; !last.Timestamps {
		t.Fatal("switching container dropped the timestamps choice")
	}
}

// A replaced stream's late batches and cancellation are ignored.
func TestAReplacedStreamsRepliesAreIgnored(t *testing.T) {
	m, _, _ := demoLogsRoot(t)
	old := m.logState.streamID
	_, cmd := m.Update(tea.KeyPressMsg{Code: 't', Mod: tea.ModCtrl})
	// Start the reopen without draining it, so the new stream is live.
	intent := cmd()
	_, _ = m.Update(intent)
	if m.logState.streamID == old {
		t.Fatal("the reopen did not start a new stream")
	}
	lines := len(m.logsView.RawLines())
	g := genStamp{Conn: m.connGen, Sel: m.selGen}
	m.Update(logRecordMsg{genStamp: g, RequestID: old, Records: []core.LogRecord{{Content: "late line"}}})
	m.Update(logRecordMsg{genStamp: g, RequestID: old, Done: true, Canceled: true})
	if got := len(m.logsView.RawLines()); got != lines {
		t.Fatalf("a replaced stream's batch was applied: %d lines, had %d", got, lines)
	}
	if strings.HasPrefix(m.logsView.PaneStatus(), "CANCELED") || !m.logState.running {
		t.Fatal("a replaced stream's cancellation ended the live one")
	}
	m.Update(logRecordMsg{genStamp: g, RequestID: m.logState.streamID, Records: []core.LogRecord{{Content: "live line"}}})
	if got := len(m.logsView.RawLines()); got != lines+1 {
		t.Fatalf("the live stream's batch was not applied: %d lines", got)
	}
}

// Logs opened without a container read "main".
func TestLogsDefaultToTheMainContainer(t *testing.T) {
	rl := &requestLog{}
	f := fixtureReader()
	f.StreamHook = rl.hook
	m := testRoot(t, f)
	_, cmd := m.Update(OpenLogsMsg{Ref: core.Ref{Namespace: "ns", Name: "wf-1"}})
	deliver(m, cmd)
	if reqs := rl.all(); len(reqs) != 1 || reqs[0].Container != "main" {
		t.Fatalf("requests = %+v, want one for main", reqs)
	}
}

// Every record reaches the pane and the title counts them.
func TestAStreamIsDeliveredWhole(t *testing.T) {
	f := &testkit.FakeReader{StreamSequence: make([]core.LogRecord, 1000)}
	for i := range f.StreamSequence {
		f.StreamSequence[i] = core.LogRecord{Content: "line", ReceivedAt: testkit.FixtureEpoch}
	}
	m := testRoot(t, f)
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	_, cmd := m.Update(OpenLogsMsg{Ref: core.Ref{Namespace: "ns", Name: "wf-1"}, Container: "main"})
	deliver(m, cmd)
	if s := screen(m); !strings.Contains(s, "stream ended (1000 records)") {
		t.Fatalf("the title does not count 1000 records:\n%s", s)
	}
}

// A stream whose context is canceled ends as canceled, not as a failure.
func TestAStreamCancellationIsNotAFailure(t *testing.T) {
	f := &testkit.FakeReader{
		StreamDelay:    time.Hour,
		StreamSequence: []core.LogRecord{{Content: "only-one"}, {Content: "never"}},
	}
	m := testRoot(t, f)
	ctx, cancel := context.WithCancel(context.Background())
	cmd := m.deps.streamLogsCmd(ctx, genStamp{Conn: 1, Sel: 1}, 1, core.LogRequest{Ref: core.Ref{Namespace: "ns", Name: "wf"}, Container: "main"})
	go func() {
		time.Sleep(20 * time.Millisecond)
		cancel()
	}()
	for cmd != nil {
		lm, ok := cmd().(logRecordMsg)
		if !ok {
			break
		}
		if lm.Done {
			if !lm.Canceled || (lm.Err != nil && !errors.Is(lm.Err, context.Canceled)) {
				t.Fatalf("end = canceled %v, err %v", lm.Canceled, lm.Err)
			}
			return
		}
		cmd = lm.Next
	}
	t.Fatal("the stream never ended")
}

// Leaving the logs cancels the stream on the server side too.
func TestLeavingTheLogsCancelsTheStream(t *testing.T) {
	wf := workflowFixture("wf-1")
	f := fixtureReader(wf)
	f.StreamDelay = time.Hour
	f.StreamSequence = []core.LogRecord{{Content: "x"}, {Content: "y"}}
	m := testRoot(t, f)
	_, cmd := m.Update(OpenLogsMsg{Ref: wf.Summary.Ref, Container: "main"})
	go runCmd(cmd)
	m.Update(BackMsg{})
	if m.logState.running {
		t.Error("the stream is still marked running")
	}
	waitFor(t, "the stream to be canceled", func() bool { return f.StreamCancelCount() > 0 })
}

// Completed logs of finished nodes are cached by pod, container and timestamps
// choice; running nodes, r refresh and scope changes bypass or clear the cache.
func TestNodeLogCache(t *testing.T) {
	wf := workflowFixture("wf-1")
	wf.Summary.Phase = "Running"
	wf.Summary.ResourceVersion = "10"
	wf.NodesAvailable = true
	wf.Nodes = map[string]core.Node{
		"n-done": {ID: "n-done", DisplayName: "step-done", Type: "Pod", Phase: "Succeeded", PodName: "wf-1-done"},
		"n-run":  {ID: "n-run", DisplayName: "step-run", Type: "Pod", Phase: "Running", PodName: "wf-1-run"},
	}
	newCacheRoot := func(t *testing.T, wf core.Workflow) (*Root, *requestLog) {
		t.Helper()
		rl := &requestLog{}
		f := fixtureReader(wf)
		f.StreamHook = rl.hook
		f.StreamSequence = []core.LogRecord{{Content: "hello"}, {Content: "world"}}
		m := testRoot(t, f)
		m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
		m.listState.items = []core.Summary{wf.Summary}
		_, cmd := m.Update(OpenWorkflowMsg{Ref: wf.Summary.Ref})
		deliver(m, cmd)
		return m, rl
	}
	finishedPod := OpenLogsMsg{Ref: wf.Summary.Ref, PodName: "wf-1-done", Container: "main"}
	m, rl := newCacheRoot(t, wf)

	_, cmd := m.Update(finishedPod)
	if s := screen(m); !strings.Contains(s, "loading logs") || !strings.Contains(s, "[LOADING]") {
		t.Errorf("finished pod should show loading before EOF:\n%s", s)
	}
	deliver(m, cmd)
	if reqs := rl.all(); len(reqs) != 1 || reqs[0].Follow {
		t.Errorf("first finished pod requests = %+v, want one with Follow=false", reqs)
	}
	for _, key := range []string{"space", "f", "G"} {
		if cmd := keys(m, key); cmd != nil {
			t.Errorf("%q asked for a new command after EOF", key)
		}
		if s := screen(m); !strings.Contains(s, "[ENDED]") || !strings.Contains(s, "stream ended (2 records)") {
			t.Errorf("finished pod after %q should still show EOF:\n%s", key, s)
		}
	}
	m.Update(BackMsg{})
	_, cmd = m.Update(finishedPod)
	deliver(m, cmd)
	if got := len(rl.all()); got != 1 {
		t.Fatalf("cached reopen streams = %d, want 1", got)
	}
	if m.logState.received != 2 || !strings.Contains(strings.Join(m.logsView.RawLines(), "\n"), "hello") {
		t.Fatalf("cached view missing records: received=%d lines=%v", m.logState.received, m.logsView.RawLines())
	}

	// Toggling timestamps misses on the new variant, then hits when toggling back
	// and ignores any late records or cancellation from the replaced stream.
	_, cmd = m.Update(tea.KeyPressMsg{Code: 't', Mod: tea.ModCtrl})
	deliver(m, cmd)
	if reqs := rl.all(); len(reqs) != 2 || !reqs[1].Timestamps || reqs[1].Follow {
		t.Errorf("timestamps on requests = %+v, want a finite timestamped request", reqs)
	}
	oldID := m.logState.streamID
	_, cmd = m.Update(tea.KeyPressMsg{Code: 't', Mod: tea.ModCtrl})
	deliver(m, cmd)
	if got := len(rl.all()); got != 2 {
		t.Fatalf("timestamps off cache hit streams = %d, want 2", got)
	}
	if m.logState.streamID == oldID {
		t.Fatal("cached reopen kept the previous stream ID")
	}
	m.Update(logRecordMsg{genStamp: genStamp{Conn: m.connGen, Sel: m.selGen}, RequestID: oldID, Done: true, Canceled: true})
	if m.logState.canceled {
		t.Fatal("late cancellation from replaced stream marked cached reopen canceled")
	}

	// Explicit r drops the cached entry and streams fresh.
	deliver(m, keys(m, "r"))
	if reqs := rl.all(); len(reqs) != 3 || reqs[2].Follow {
		t.Errorf("r refresh requests = %+v, want a new finite request", reqs)
	}

	// Different container misses.
	deliver(m, m.openLogs(OpenLogsMsg{Ref: wf.Summary.Ref, PodName: "wf-1-done", Container: "wait"}))
	if got := len(rl.all()); got != 4 {
		t.Fatalf("different container streams = %d, want 4", got)
	}

	// A running node is never cached.
	runningPod := OpenLogsMsg{Ref: wf.Summary.Ref, PodName: "wf-1-run", Container: "main"}
	_, cmd = m.Update(runningPod)
	if s := screen(m); !strings.Contains(s, "streaming wf-1") || !strings.Contains(s, "[FOLLOWING]") {
		t.Errorf("running pod should show following:\n%s", s)
	}
	deliver(m, cmd)
	m.Update(BackMsg{})
	_, cmd = m.Update(runningPod)
	deliver(m, cmd)
	if reqs := rl.all(); len(reqs) != 6 || !reqs[4].Follow || !reqs[5].Follow {
		t.Fatalf("running node requests = %+v, want two new requests with Follow=true", reqs)
	}

	// A delayed old stream reply cannot repopulate the cache after invalidation.
	m.logCache.deleteUID(wf.Summary.Ref.UID)
	delayed := m.openLogs(OpenLogsMsg{Ref: wf.Summary.Ref, PodName: "wf-1-done", Container: "main"})
	staleID := m.logState.streamID
	// Drain the command without applying it so the goroutine exits cleanly before invalidation.
	runCmd(delayed)
	m.logCache.deleteUID(wf.Summary.Ref.UID)
	m.Update(logRecordMsg{
		genStamp:  genStamp{Conn: m.connGen, Sel: m.selGen},
		RequestID: staleID,
		Records:   []core.LogRecord{{Content: "stale-attempt", PodName: "wf-1-done", Container: "main"}},
		Done:      true,
	})
	if _, ok := m.logCache.get(logCacheKey{ref: wf.Summary.Ref, podName: "wf-1-done", container: "main"}); ok {
		t.Fatal("delayed stream repopulated log cache after invalidation")
	}

	// Switching namespace clears the log cache.
	deliver(m, m.openLogs(OpenLogsMsg{Ref: wf.Summary.Ref, PodName: "wf-1-done", Container: "main"}))
	beforeReset := len(rl.all())
	m.resetRoutes()
	deliver(m, m.openWorkflow(wf.Summary.Ref))
	deliver(m, m.openLogs(OpenLogsMsg{Ref: wf.Summary.Ref, PodName: "wf-1-done", Container: "main"}))
	if got := len(rl.all()); got != beforeReset+1 {
		t.Fatalf("after resetRoutes streams = %d, want %d", got, beforeReset+1)
	}

	t.Run("list resource version ahead", func(t *testing.T) {
		m, rl := newCacheRoot(t, wf)
		newer := wf.Summary
		newer.ResourceVersion = "11"
		m.Update(watchEventMsg{
			genStamp: genStamp{Conn: m.connGen, Attempt: m.watchAttempt},
			Event:    core.WatchEvent{Type: core.WatchModified, Summary: newer, ResourceVersion: newer.ResourceVersion},
		})
		_, cmd := m.Update(finishedPod)
		deliver(m, cmd)
		if reqs := rl.all(); len(reqs) != 1 || reqs[0].Follow {
			t.Errorf("first open with newer list requests = %+v, want one with Follow=false", reqs)
		}
		m.Update(BackMsg{})
		_, cmd = m.Update(finishedPod)
		if cmd != nil || len(rl.all()) != 1 || !strings.Contains(screen(m), "hello") {
			deliver(m, cmd)
			t.Fatalf("reopen with newer list made %d requests, want one total and cached records", len(rl.all()))
		}
	})

	t.Run("detail from before retry", func(t *testing.T) {
		finished := wf
		finished.Summary.Phase = "Failed"
		m, rl := newCacheRoot(t, finished)
		_, cmd := m.Update(finishedPod)
		deliver(m, cmd)
		m.Update(BackMsg{})

		// Keep the cached entry to exercise the retry guard independently of eviction.
		retried := wf.Summary
		retried.ResourceVersion = ""
		m.listState.items = []core.Summary{retried}
		_, cmd = m.Update(finishedPod)
		deliver(m, cmd)
		if reqs := rl.all(); len(reqs) != 2 || !reqs[1].Follow {
			t.Fatalf("reopen after retry requests = %+v, want a new request with Follow=true", reqs)
		}
	})
}
