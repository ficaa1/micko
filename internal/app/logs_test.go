package app

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/ficaa1/micko/internal/core"
	"github.com/ficaa1/micko/internal/testkit"
	"github.com/ficaa1/micko/internal/ui/logs"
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

// The timestamp toggle updates retained lines in place.
func TestTimestampsToggleInPlace(t *testing.T) {
	m, rl, _ := demoLogsRoot(t)
	before := m.logsView.RawLines()
	for _, on := range []bool{true, false} {
		_, cmd := m.Update(tea.KeyPressMsg{Code: 't', Mod: tea.ModCtrl})
		deliver(m, cmd)
		lines := m.logsView.RawLines()
		if len(rl.all()) != 1 || len(lines) != len(before) || strings.Contains(strings.Join(lines, " "), ".137000000Z ") != on {
			t.Fatalf("timestamps on=%v: %d requests, %d lines, first record %q", on, len(rl.all()), len(lines), lines[1])
		}
	}
}

// A replaced stream's late batches and cancellation are ignored.
func TestAReplacedStreamsRepliesAreIgnored(t *testing.T) {
	m, _, _ := demoLogsRoot(t)
	old := m.logState.streamID
	cmd := keys(m, "r")
	defer runCmd(cmd)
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
	if got := m.logsView.RawLines(); !slices.Contains(got, "live line") {
		t.Fatalf("the live stream's batch was not applied: %v", got)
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

// Saved log tails resume until a clean EOF makes an immutable stream final.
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

	// Explicit r drops the cached entry and streams fresh.
	deliver(m, keys(m, "r"))
	if reqs := rl.all(); len(reqs) != 2 || reqs[1].Follow || !reqs[1].SinceTime.IsZero() {
		t.Errorf("r refresh requests = %+v, want a new finite request", reqs)
	}

	deliver(m, keys(m, "c", "x", "enter"))
	if reqs := rl.all(); len(reqs) != 3 || reqs[2].Container != "mainx" {
		t.Fatalf("container switch requests = %+v, want a stream for mainx", reqs)
	}

	// A running node follows on each open.
	runningPod := OpenLogsMsg{Ref: wf.Summary.Ref, PodName: "wf-1-run", Container: "main"}
	_, cmd = m.Update(runningPod)
	if s := screen(m); !strings.Contains(s, "streaming wf-1") || !strings.Contains(s, "[FOLLOWING]") {
		t.Errorf("running pod should show following:\n%s", s)
	}
	deliver(m, cmd)
	m.Update(BackMsg{})
	_, cmd = m.Update(runningPod)
	deliver(m, cmd)
	if reqs := rl.all(); len(reqs) != 5 || !reqs[3].Follow || !reqs[4].Follow {
		t.Fatalf("running node requests = %+v, want two new requests with Follow=true", reqs)
	}

	_, cmd = m.Update(finishedPod)
	deliver(m, cmd)
	delayed := keys(m, "r")
	runCmd(delayed)
	g := genStamp{Conn: m.connGen, Sel: m.selGen}
	retried := wf
	retried.Nodes = maps.Clone(wf.Nodes)
	node := retried.Nodes["n-done"]
	node.Phase = "Running"
	retried.Nodes["n-done"] = node
	m.Update(detailLoadedMsg{genStamp: g, Ref: wf.Summary.Ref, Workflow: retried})
	m.Update(logRecordMsg{genStamp: g, RequestID: m.logState.streamID,
		Records: []core.LogRecord{{Content: "stale-attempt", SourceTime: testkit.FixtureEpoch, PodName: finishedPod.PodName}}, Done: true})
	m.Update(BackMsg{})
	_, cmd = m.Update(finishedPod)
	if slices.Contains(m.logsView.RawLines(), "stale-attempt") {
		t.Error("a delayed stream repopulated the cache after a retry")
	}
	deliver(m, cmd)

	// Switching namespace clears the log cache.
	beforeReset := len(rl.all())
	m.resetRoutes()
	deliver(m, m.openWorkflow(wf.Summary.Ref))
	deliver(m, m.openLogs(OpenLogsMsg{Ref: wf.Summary.Ref, PodName: "wf-1-done", Container: "main"}))
	if got := len(rl.all()); got != beforeReset+1 {
		t.Fatalf("after resetRoutes streams = %d, want %d", got, beforeReset+1)
	}

	for _, pod := range []string{"wf-1-run", ""} {
		name := "pod"
		if pod == "" {
			name = "all pods"
		}
		t.Run("resume "+name, func(t *testing.T) {
			m, rl := newCacheRoot(t, wf)
			request := OpenLogsMsg{Ref: wf.Summary.Ref, PodName: pod, Container: "main"}
			f := m.deps.reader.(*testkit.FakeReader)
			at := time.Date(2026, 9, 7, 10, 0, 40, 137000000, time.UTC)
			record := func(p string, offset time.Duration, content string) core.LogRecord {
				return core.LogRecord{PodName: p, SourceTime: at.Add(offset), Content: content}
			}
			first := []core.LogRecord{
				record("wf-1-run", -time.Millisecond, "before"),
				record("wf-1-run", 0, "first"),
				record("wf-1-run", 0, "second"),
			}
			wantSince := at.Truncate(time.Second)
			if pod == "" {
				first = append(first, record("quiet", -15*time.Second, "quiet line"))
				wantSince = wantSince.Add(-30 * time.Second)
			}
			_, cmd := m.Update(request)
			runCmd(cmd)
			g := genStamp{Conn: m.connGen, Sel: m.selGen}
			m.Update(logRecordMsg{genStamp: g, RequestID: m.logState.streamID, Records: first})
			if pod == "" {
				_, cmd = m.Update(finishedPod)
				deliver(m, cmd)
			} else {
				m.Update(detailLoadedMsg{genStamp: g, Ref: request.Ref, Workflow: wf})
			}
			m.Update(BackMsg{})
			m.Update(detailLoadedMsg{genStamp: genStamp{Conn: m.connGen, Sel: m.selGen}, Ref: request.Ref, Workflow: wf})
			replay := append(slices.Clone(first), record("wf-1-run", -time.Millisecond, "older overlap"), record("wf-1-run", 0, "same time new"), record("wf-1-run", time.Second, "next"))
			want := []string{"before", "first", "second"}
			if pod == "" {
				replay = append(replay, record("new pod", -20*time.Second, "new pod line"))
				want = append(want, "quiet line")
			}
			want = append(want, "same time new", "next")
			if pod == "" {
				want = append(want, "new pod line")
			}
			f.StreamSequence = replay
			_, cmd = m.Update(request)
			if got := m.logsView.RawLines(); len(got) != len(first)+1 || !strings.Contains(screen(m), "before") {
				t.Errorf("before delivery: %v, want %d saved records", got, len(first))
			}
			deliver(m, cmd)
			reqs := rl.all()
			if last := reqs[len(reqs)-1]; !last.SinceTime.Equal(wantSince) || !last.Follow {
				t.Errorf("resume = %+v, want since %v and follow", last, wantSince)
			}
			if got := m.logsView.RawLines(); len(got) == 0 || !slices.Equal(got[1:], want) {
				t.Errorf("caught up = %v, want %v", got, want)
			}
			m.Update(BackMsg{})
			finished := wf.Summary
			finished.Phase = "Succeeded"
			watch := func(summary core.Summary) {
				m.Update(watchEventMsg{genStamp: genStamp{Conn: m.connGen, Attempt: m.watchAttempt}, Event: core.WatchEvent{Type: core.WatchModified, Summary: summary}})
			}
			if pod == "" {
				watch(finished)
			} else {
				done := wf
				done.Nodes = maps.Clone(wf.Nodes)
				node := done.Nodes["n-run"]
				node.Phase = "Succeeded"
				done.Nodes["n-run"] = node
				m.Update(detailLoadedMsg{genStamp: genStamp{Conn: m.connGen, Sel: m.selGen}, Ref: request.Ref, Workflow: done})
			}
			_, cmd = m.Update(request)
			deliver(m, cmd)
			reqs = rl.all()
			if last := reqs[len(reqs)-1]; last.Follow || last.SinceTime.IsZero() {
				t.Errorf("final catch-up = %+v", last)
			}
			m.Update(BackMsg{})
			_, cmd = m.Update(request)
			deliver(m, cmd)
			if len(rl.all()) != len(reqs) || !strings.Contains(screen(m), "[ENDED]") {
				t.Error("finished reopen did not serve final logs")
			}
			m.Update(BackMsg{})
			if pod == "" {
				watch(wf.Summary)
			} else {
				m.Update(detailLoadedMsg{genStamp: genStamp{Conn: m.connGen, Sel: m.selGen}, Ref: request.Ref, Workflow: wf})
			}
			_, cmd = m.Update(request)
			if strings.Contains(screen(m), "same time new") {
				t.Error("retry displayed a previous attempt")
			}
			deliver(m, cmd)
			reqs = rl.all()
			if last := reqs[len(reqs)-1]; !last.SinceTime.IsZero() || !last.Follow {
				t.Errorf("after retry = %+v", last)
			}
		})
	}

	for _, invalidate := range []string{"watch retry", "detail retry", "refresh", "missing source time"} {
		t.Run("discard partial on "+invalidate, func(t *testing.T) {
			m, rl := newCacheRoot(t, wf)
			request := OpenLogsMsg{Ref: wf.Summary.Ref, Container: "main"}
			_, cmd := m.Update(request)
			deliver(m, cmd)
			if invalidate == "refresh" {
				cmd = keys(m, "r")
			} else {
				m.Update(BackMsg{})
				g := genStamp{Conn: m.connGen, Sel: m.selGen, Attempt: m.watchAttempt}
				if invalidate == "missing source time" {
					_, cmd = m.Update(request)
					runCmd(cmd)
					m.Update(logRecordMsg{genStamp: genStamp{Conn: m.connGen, Sel: m.selGen}, RequestID: m.logState.streamID,
						Records: []core.LogRecord{{Content: "unstamped"}}})
					m.Update(BackMsg{})
				} else {
					finished := wf.Summary
					finished.Phase = "Failed"
					m.Update(watchEventMsg{genStamp: g, Event: core.WatchEvent{Type: core.WatchModified, Summary: finished}})
					if invalidate == "watch retry" {
						m.Update(watchEventMsg{genStamp: g, Event: core.WatchEvent{Type: core.WatchModified, Summary: wf.Summary}})
					} else {
						m.Update(detailLoadedMsg{genStamp: g, Ref: wf.Summary.Ref, Workflow: wf})
					}
				}
				_, cmd = m.Update(request)
			}
			if lines := m.logsView.RawLines(); len(lines) != 0 {
				t.Errorf("previous logs visible: %v", lines)
			}
			deliver(m, cmd)
			reqs := rl.all()
			if last := reqs[len(reqs)-1]; !last.SinceTime.IsZero() {
				t.Errorf("resumed discarded logs at %v", last.SinceTime)
			}
		})
	}

	for _, c := range []struct {
		name    string
		count   int
		content string
	}{
		{"wide lines", logs.MaxLines, strings.Repeat("x", 600)},
		{"bytes", 600, strings.Repeat("x", 20<<10)},
		{"lines", logs.MaxLines, "middle"},
	} {
		t.Run("retain tail at "+c.name+" cap", func(t *testing.T) {
			m, rl := newCacheRoot(t, wf)
			f := m.deps.reader.(*testkit.FakeReader)
			records := []core.LogRecord{{Content: "oldest"}}
			for range c.count {
				records = append(records, core.LogRecord{Content: c.content})
			}
			f.StreamSequence = append(records, core.LogRecord{Content: "newest"})
			_, cmd := m.Update(finishedPod)
			deliver(m, cmd)
			want := m.logsView.RawLines()
			m.View()
			countLine := m.logsView.BodyLines()[1]

			m.Update(BackMsg{})
			_, cmd = m.Update(finishedPod)
			deliver(m, cmd)
			got := m.logsView.RawLines()
			if !slices.Equal(got, want) || len(rl.all()) != 1 {
				t.Errorf("reopened %d lines with %d requests, want the same %d lines with one request total", len(got), len(rl.all()), len(want))
			}
			m.View()
			if got := m.logsView.BodyLines()[1]; got != countLine {
				t.Errorf("reopened count = %q, want %q", got, countLine)
			}
		})
	}

	t.Run("empty EOF is fetched again", func(t *testing.T) {
		m, rl := newCacheRoot(t, wf)
		f := m.deps.reader.(*testkit.FakeReader)
		f.StreamSequence = nil
		_, cmd := m.Update(finishedPod)
		deliver(m, cmd)
		m.Update(BackMsg{})
		f.StreamSequence = []core.LogRecord{{Content: "recovered log"}}
		_, cmd = m.Update(finishedPod)
		deliver(m, cmd)
		if !slices.Contains(m.logsView.RawLines(), "recovered log") || len(rl.all()) != 2 {
			t.Errorf("reopen after empty EOF made %d requests and showed %v", len(rl.all()), m.logsView.RawLines())
		}
	})

	t.Run("unrelated workflow deletion preserves the open tail", func(t *testing.T) {
		m, rl := newCacheRoot(t, wf)
		request := OpenLogsMsg{Ref: wf.Summary.Ref, PodName: "wf-1-run", Container: "main"}
		at := testkit.FixtureEpoch
		f := m.deps.reader.(*testkit.FakeReader)
		f.StreamSequence = []core.LogRecord{
			{Content: "live tail", SourceTime: at, PodName: request.PodName},
			{Content: "next line", SourceTime: at.Add(time.Second), PodName: request.PodName},
		}
		f.StreamDelay = time.Hour
		_, cmd := m.Update(request)
		for _, msg := range runCmd(cmd) {
			if batch, ok := msg.(logRecordMsg); ok {
				m.Update(batch)
				defer runCmd(batch.Next)
			}
		}
		other := workflowFixture("wf-2")
		m.Update(watchEventMsg{
			genStamp: genStamp{Conn: m.connGen, Attempt: m.watchAttempt},
			Event:    core.WatchEvent{Type: core.WatchDeleted, Summary: other.Summary},
		})
		m.Update(BackMsg{})
		f.StreamDelay = 0
		_, cmd = m.Update(request)
		deliver(m, cmd)
		reqs := rl.all()
		if len(reqs) != 2 || !reqs[1].SinceTime.Equal(at.Truncate(time.Second)) {
			t.Errorf("requests = %+v, want the second stream to resume the same tail", reqs)
		}
	})

	t.Run("refused single retry preserves final logs", func(t *testing.T) {
		m, f := newFleet(t, "wf=Failed")
		ref := f.Order[0]
		f.StreamSequence = []core.LogRecord{{Content: "original attempt"}}
		request := OpenLogsMsg{Ref: ref, PodName: "pod", Container: "main"}
		_, cmd := m.Update(request)
		deliver(m, cmd)
		m.Update(BackMsg{})

		f.replaced[ref.Name] = true
		drive(m, keys(m, "a", "R", "y"), nil)
		_, cmd = m.Update(request)
		if cmd != nil || !slices.Contains(m.logsView.RawLines(), "original attempt") {
			deliver(m, cmd)
			t.Error("refused retry cleared the original log")
		}
	})

	t.Run("each successful bulk retry evicts final logs", func(t *testing.T) {
		m, f := newFleet(t, "wf-a=Failed", "wf-b=Failed")
		f.StreamSequence = []core.LogRecord{{Content: "original attempt"}}
		for _, ref := range f.Order {
			_, cmd := m.Update(OpenLogsMsg{Ref: ref, PodName: "pod", Container: "main"})
			deliver(m, cmd)
			m.Update(BackMsg{})
		}
		intent := keys(m, "space", "j", "space", "a", "R", "y")
		if intent == nil {
			t.Fatal("bulk retry did not emit an intent")
		}
		_, cmd := m.Update(intent())
		for _, outcome := range []core.ActionOutcome{core.ActionConfirmed, core.ActionAccepted} {
			if cmd == nil {
				t.Fatal("bulk retry did not start a step")
			}
			msg := cmd().(bulkStepMsg)
			msg.Result.Outcome = outcome
			_, cmd = m.Update(msg)
			key := logCacheKey{ref: msg.Result.Target, podName: "pod", container: "main"}
			if _, ok := m.logCache.get(key); ok {
				t.Errorf("%s retry left %s's original log in the cache", outcome, msg.Result.Target.Name)
			}
		}
	})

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
