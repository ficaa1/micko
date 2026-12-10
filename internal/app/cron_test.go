package app

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/ficaa1/micko/internal/core"
	"github.com/ficaa1/micko/internal/testkit"
)

// queryRecorder records every workflow list query.
type queryRecorder struct {
	*testkit.FakeReader
	mu      sync.Mutex
	queries []core.Query
}

func (r *queryRecorder) List(ctx context.Context, q core.Query) (core.Page, error) {
	r.mu.Lock()
	r.queries = append(r.queries, q)
	r.mu.Unlock()
	return r.FakeReader.List(ctx, q)
}

func (r *queryRecorder) last() core.Query {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.queries) == 0 {
		return core.Query{}
	}
	return r.queries[len(r.queries)-1]
}

// cronRoot is a demo root on the cron route with its list loaded.
func cronRoot(t *testing.T) (*Root, *queryRecorder) {
	t.Helper()
	rec := &queryRecorder{FakeReader: testkit.DemoReader(testkit.NewFakeClock(testkit.FixtureEpoch))}
	m := newRoot(rec, "demo", time.Millisecond)
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	deliver(m, m.startListGeneration())
	runLine(m, "cron")
	if m.route != RouteCron {
		t.Fatalf("route = %v after :cron", m.route)
	}
	return m, rec
}

func cronCursor(m *Root) string {
	_, name := m.cronView.SelectedName()
	return name
}

// :cron, :cwf and :cronworkflows list the namespace's cron workflows.
func TestCronCommandShowsTheList(t *testing.T) {
	for _, word := range []string{"cron", "cwf", "cronworkflows"} {
		m, _ := demoRoot(t)
		deliver(m, m.openWorkflow(m.listView.SelectedRef()))
		runLine(m, word)
		if m.route != RouteCron {
			t.Fatalf(":%s: route %v", word, m.route)
		}
		v := screen(m)
		for _, want := range []string{"Cron workflows", "3 cron workflows", "demo-etl-hourly", "demo-weekly-compaction", "NEXT RUN"} {
			if !strings.Contains(v, want) {
				t.Fatalf(":%s: screen lacks %q:\n%s", word, want, v)
			}
		}
		if strings.Contains(v, "demo-ml-retrain") {
			t.Fatalf(":%s listed another namespace", word)
		}
	}
}

// The cron list refreshes on the tick once its calm interval has elapsed, and
// skips immediate refetches while its cached snapshot is fresh.
func TestCronPolledOnTheTick(t *testing.T) {
	m, rec := cronRoot(t)
	clock := m.deps.clock.(*testkit.FakeClock)
	before := rec.KindCalls
	_, cmd := m.Update(tickMsg{})
	deliver(m, cmd)
	if rec.KindCalls != before {
		t.Fatalf("tick polled immediately before calm interval elapsed: got %d extra calls", rec.KindCalls-before)
	}
	clock.Advance(15 * time.Second)
	_, cmd = m.Update(tickMsg{})
	deliver(m, cmd)
	if rec.KindCalls != before+1 {
		t.Fatalf("tick after 15s listed cron workflows %d times, want 1", rec.KindCalls-before)
	}
	// Off the route the cron list is not polled, and returning while fresh reuses cache.
	runLine(m, "wf")
	before = rec.KindCalls
	clock.Advance(5 * time.Second)
	_, cmd = m.Update(tickMsg{})
	deliver(m, cmd)
	if rec.KindCalls != before {
		t.Fatal("the cron list was polled from the workflow list")
	}
	runLine(m, "cron")
	if rec.KindCalls != before {
		t.Fatalf("returning to fresh cron list refetched %d times, want 0", rec.KindCalls-before)
	}
}

// enter lists a cron workflow's runs by label, in its namespace.
func TestCronDrillDown(t *testing.T) {
	m, rec := cronRoot(t)
	if got := cronCursor(m); got != "demo-etl-hourly" {
		t.Fatalf("cursor on %q, want the next run first", got)
	}
	deliver(m, pressKey(m, tea.KeyEnter))
	if m.route != RouteList || m.drill == nil {
		t.Fatalf("enter: route %v drill %v", m.route, m.drill)
	}
	q := rec.last()
	if q.LabelSelector != "workflows.argoproj.io/cron-workflow=demo-etl-hourly" || q.Namespace != "demo" {
		t.Fatalf("list query = %+v", q)
	}
	v := screen(m)
	if !strings.Contains(v, "Workflows ← cron demo-etl-hourly") || !strings.Contains(v, "list: 3 workflows") {
		t.Fatalf("drill-down screen:\n%s", v)
	}
	for _, r := range m.listView.Rows() {
		if !strings.HasPrefix(r.Ref.Name, "demo-etl-hourly-") {
			t.Fatalf("drill-down listed %s", r.Ref.Name)
		}
	}
}

// esc returns to the cron list with the cursor in place and the plain list after.
func TestCronDrillEscReturns(t *testing.T) {
	m, rec := cronRoot(t)
	typeKeys(m, "j")
	want := cronCursor(m)
	deliver(m, pressKey(m, tea.KeyEnter))
	if !strings.Contains(screen(m), "no workflows in this namespace yet") {
		t.Fatalf("a cron with no runs:\n%s", screen(m))
	}
	deliver(m, pressKey(m, tea.KeyEscape))
	if m.route != RouteCron || m.drill != nil {
		t.Fatalf("esc: route %v drill %v", m.route, m.drill)
	}
	if got := cronCursor(m); got != want {
		t.Fatalf("cursor on %q after esc, want %q", got, want)
	}
	runLine(m, "wf")
	if q := rec.last(); q.LabelSelector != "" {
		t.Fatalf("the plain list still sends selector %q", q.LabelSelector)
	}
	if n := len(m.listView.Rows()); n != 12 {
		t.Fatalf("plain list shows %d workflows, want 12", n)
	}
}

// A workflow opened from the drill-down: esc twice lands on the cron list.
func TestCronDrillDetailEscTwice(t *testing.T) {
	m, _ := cronRoot(t)
	deliver(m, pressKey(m, tea.KeyEnter))
	deliver(m, pressKey(m, tea.KeyEnter))
	if m.route != RouteDetail || !strings.HasPrefix(m.selection.Name, "demo-etl-hourly-") {
		t.Fatalf("enter on the drill-down: route %v selection %v", m.route, m.selection)
	}
	deliver(m, pressKey(m, tea.KeyEscape))
	if m.route != RouteList || m.drill == nil {
		t.Fatalf("first esc: route %v drill %v", m.route, m.drill)
	}
	deliver(m, pressKey(m, tea.KeyEscape))
	if m.route != RouteCron {
		t.Fatalf("second esc: route %v", m.route)
	}
}

// In a drill-down, esc clears the marks before it leaves for the cron list.
func TestCronDrillEscClearsMarksFirst(t *testing.T) {
	m, _ := cronRoot(t)
	deliver(m, pressKey(m, tea.KeyEnter))
	deliver(m, pressKey(m, tea.KeySpace))
	if m.listView.MarkCount() != 1 {
		t.Fatalf("marks = %d, want 1", m.listView.MarkCount())
	}
	deliver(m, pressKey(m, tea.KeyEscape))
	if m.route != RouteList || m.drill == nil || m.listView.MarkCount() != 0 {
		t.Fatalf("first esc: route %v drill %v marks %d", m.route, m.drill, m.listView.MarkCount())
	}
	deliver(m, pressKey(m, tea.KeyEscape))
	if m.route != RouteCron {
		t.Fatalf("second esc: route %v", m.route)
	}
}

// 0 lists every namespace; a drill-down asks the row's namespace.
func TestCronAllNamespaces(t *testing.T) {
	m, rec := cronRoot(t)
	deliver(m, typeKeys(m, "0"))
	if m.route != RouteCron || !m.deps.allNamespaces {
		t.Fatalf("0: route %v all %v", m.route, m.deps.allNamespaces)
	}
	v := screen(m)
	if !strings.Contains(v, "NAMESPACE") || !strings.Contains(v, "demo-ml-retrain") || !strings.Contains(v, "ns: all") {
		t.Fatalf("all-namespaces cron list:\n%s", v)
	}
	for cronCursor(m) != "demo-ml-retrain" {
		typeKeys(m, "j")
	}
	deliver(m, pressKey(m, tea.KeyEnter))
	if q := rec.last(); q.Namespace != "demo-ml" {
		t.Fatalf("drill from demo-ml asked namespace %q", q.Namespace)
	}
	if !strings.Contains(screen(m), "ns: demo-ml") {
		t.Fatalf("header does not name the owner's namespace:\n%s", screen(m))
	}
	deliver(m, pressKey(m, tea.KeyEscape))
	if !strings.Contains(screen(m), "ns: all") {
		t.Fatalf("header after esc:\n%s", screen(m))
	}
}

// A namespace switch from a drilled list ends the drill-down.
func TestNamespaceSwitchEndsDrill(t *testing.T) {
	m, rec := cronRoot(t)
	deliver(m, pressKey(m, tea.KeyEnter))
	deliver(m, m.switchNamespace("demo-ml"))
	if m.drill != nil || m.route != RouteList || m.deps.labelSelector != "" {
		t.Fatalf("switch kept the drill-down: route %v drill %v", m.route, m.drill)
	}
	if q := rec.last(); q.LabelSelector != "" || q.Namespace != "demo-ml" {
		t.Fatalf("list after the switch = %+v", q)
	}
}

// A reply for the namespace the reader has left is discarded.
func TestCronStaleReplyDiscarded(t *testing.T) {
	m, _ := cronRoot(t)
	old := m.startKindFetch(RouteCron)
	deliver(m, m.switchNamespace("demo-ml"))
	if m.route != RouteCron {
		t.Fatalf("switch left the cron route: %v", m.route)
	}
	deliver(m, old)
	if ns, name := m.cronView.SelectedName(); m.cronView.Len() != 1 || ns != "demo-ml" {
		t.Fatalf("after a stale reply: %d rows, cursor on %s/%s; want demo-ml's one", m.cronView.Len(), ns, name)
	}
}

// A refusal, a 404 and a reader without a cron lister each say so on the pane.
func TestCronErrors(t *testing.T) {
	f := testkit.DemoReader(testkit.NewFakeClock(testkit.FixtureEpoch))
	f.CronErr = core.NewAPIError(core.ErrForbidden, 403, `cronworkflows.argoproj.io is forbidden: cannot list resource "cronworkflows"`)
	m := newRoot(f, "demo", time.Millisecond)
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	runLine(m, "cron")
	v := screen(m)
	if !strings.Contains(v, "list forbidden") || !strings.Contains(v, "cannot list resource") {
		t.Fatalf("403 on the cron list:\n%s", v)
	}

	f.CronErr = core.NewAPIError(core.ErrNotFound, 404, "Not Found")
	m = newRoot(f, "demo", time.Millisecond)
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	runLine(m, "cron")
	if v := screen(m); !strings.Contains(v, "no cron workflows on this server") || !strings.Contains(v, "HTTP 404") {
		t.Fatalf("404 on the cron list:\n%s", v)
	}

	plain := &testkit.FakeReader{Workflows: map[core.Ref]core.Workflow{}}
	m = newRoot(onlyReader{plain}, "demo", time.Millisecond)
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	runLine(m, "cron")
	if v := screen(m); !strings.Contains(v, "cannot list cron workflows") {
		t.Fatalf("no lister:\n%s", v)
	}
}

// onlyReader hides every optional interface of the reader it wraps.
type onlyReader struct{ r core.Reader }

func (o onlyReader) List(ctx context.Context, q core.Query) (core.Page, error) {
	return o.r.List(ctx, q)
}
func (o onlyReader) Get(ctx context.Context, ref core.Ref) (core.Workflow, error) {
	return o.r.Get(ctx, ref)
}
func (o onlyReader) StreamLogs(ctx context.Context, req core.LogRequest, cb func(core.LogRecord) error) error {
	return o.r.StreamLogs(ctx, req, cb)
}

// F shows the manifest, redacted under redactValues until v; y copies the name.
func TestCronRawManifest(t *testing.T) {
	m, _ := cronRoot(t)
	typeKeys(m, "F")
	if !m.rawMode {
		t.Fatal("F did not enter the raw manifest view")
	}
	if raw := strings.Join(m.rawLines(), "\n"); !strings.Contains(raw, "demo-token-not-a-real-secret") {
		t.Fatalf("values hidden by default:\n%s", raw)
	}
	typeKeys(m, "F")
	m.SetRedactValues(true)
	typeKeys(m, "F")
	raw := strings.Join(m.rawLines(), "\n")
	if !strings.Contains(raw, "kind: CronWorkflow") || !strings.Contains(raw, "name: demo-etl-hourly") {
		t.Fatalf("raw view:\n%s", raw)
	}
	if strings.Contains(raw, "demo-token-not-a-real-secret") || !strings.Contains(raw, "[REDACTED]") {
		t.Fatalf("raw view not redacted:\n%s", raw)
	}
	typeKeys(m, "F")
	typeKeys(m, "v")
	if raw := strings.Join(m.rawLines(), "\n"); !strings.Contains(raw, "demo-token-not-a-real-secret") {
		t.Fatalf("v did not reveal the manifest:\n%s", raw)
	}
	if got := m.copyText(); got != "demo-etl-hourly" {
		t.Fatalf("copy = %q", got)
	}
}

// o opens the cron workflow's page in the Argo UI.
func TestCronOpenInBrowser(t *testing.T) {
	m, _ := cronRoot(t)
	m.SetWebURL("https://argo.example/")
	if got := m.workflowURL(); got != "https://argo.example/cron-workflows/demo/demo-etl-hourly" {
		t.Fatalf("url = %q", got)
	}
}

// Keys typed into the cron filter are letters, not commands.
func TestCronFilterIsolation(t *testing.T) {
	m, _ := cronRoot(t)
	typeKeys(m, "/q0n")
	if m.quitting || m.route != RouteCron || m.deps.allNamespaces || m.namespaceDialogOpen() {
		t.Fatal("a key typed into the filter acted as a command")
	}
	if v := screen(m); !strings.Contains(v, "no cron workflows match the current filter") {
		t.Fatalf("filter q0n matched rows:\n%s", v)
	}
}
