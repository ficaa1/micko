package app

import (
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/ficaa1/micko/internal/core"
	"github.com/ficaa1/micko/internal/testkit"
	"github.com/ficaa1/micko/internal/ui/namespaces"
)

func nsRoot(t *testing.T, extra ...string) (*Root, *testkit.FakeReader) {
	t.Helper()
	wf := workflowFixture("wf")
	f := &testkit.FakeReader{
		Workflows:  map[core.Ref]core.Workflow{wf.Summary.Ref: wf},
		Namespaces: extra,
	}
	m := newRoot(f, "ns", time.Second)
	return m, f
}

// n opens the picker on the list and the fetch fills it in.
func TestNamespaceKeyOpensThePickerAndLoadsNames(t *testing.T) {
	m, _ := nsRoot(t, "other-ns")
	_, cmd := m.Update(tea.KeyPressMsg{Code: 'n', Text: "n"})
	if !m.namespaceDialogOpen() {
		t.Fatal("n did not open the namespace picker")
	}
	if cmd == nil {
		t.Fatal("the picker opened without asking the server")
	}
	msg, ok := cmd().(namespacesLoadedMsg)
	if !ok {
		t.Fatalf("fetch message = %T", cmd())
	}
	m.Update(msg)
	if v := screen(m); !strings.Contains(v, "  other-ns") || !strings.Contains(v, "* ns") {
		t.Fatalf("the picker does not list both namespaces:\n%s", v)
	}
	// Reopening within the cache TTL shows cached names immediately without refetching.
	keys(m, "esc")
	_, cmd = m.Update(tea.KeyPressMsg{Code: 'n', Text: "n"})
	if cmd != nil {
		t.Fatal("reopening picker within TTL started an unnecessary fetch")
	}
	if v := screen(m); !strings.Contains(v, "  other-ns") {
		t.Fatalf("cached picker lacks other-ns:\n%s", v)
	}
	// After the TTL elapses, reopening refreshes in the background.
	keys(m, "esc")
	m.deps.clock.(*testkit.FakeClock).Advance(namespaceCacheTTL)
	_, cmd = m.Update(tea.KeyPressMsg{Code: 'n', Text: "n"})
	if cmd == nil {
		t.Fatal("reopening picker after TTL did not refresh")
	}
}

// A namespace switch discards stale replies and starts again on the list.
func TestSwitchNamespaceStartsAConnectionGeneration(t *testing.T) {
	m, _ := nsRoot(t, "other-ns")
	wf := workflowFixture("wf")
	m.handleListLoaded(listLoadedMsg{genStamp: genStamp{}, Page: core.Page{Items: []core.Summary{wf.Summary}}})
	m.openWorkflow(wf.Summary.Ref)
	before := m.connGen

	cmd := m.switchNamespace("other-ns")
	if cmd == nil {
		t.Fatal("the switch did not start a list collection")
	}
	if m.connGen == before {
		t.Fatal("the switch did not bump the connection generation")
	}
	if m.deps.namespace != "other-ns" {
		t.Fatalf("namespace = %q", m.deps.namespace)
	}
	if m.route != RouteList {
		t.Fatal("the switch left the reader on the old namespace's workflow")
	}
	if len(m.listState.items) != 0 {
		t.Fatal("the old namespace's workflows survived the switch")
	}

	// A reply that was already in flight belongs to the old namespace.
	m.handleListLoaded(listLoadedMsg{genStamp: genStamp{Conn: before}, Page: core.Page{Items: []core.Summary{wf.Summary}}})
	if len(m.listState.items) != 0 {
		t.Fatal("a reply from the old generation was accepted")
	}
}

// Switching to the namespace already in use must change nothing.
func TestSwitchToTheSameNamespaceIsInert(t *testing.T) {
	m, _ := nsRoot(t)
	if cmd := m.switchNamespace("ns"); cmd != nil {
		t.Fatal("re-selecting the current namespace restarted the session")
	}
}

// The picker's intent reaches the switch through the update loop.
func TestSwitchMessageIsRouted(t *testing.T) {
	m, _ := nsRoot(t, "other-ns")
	_, cmd := m.Update(namespaces.SwitchMsg{Namespace: "other-ns"})
	if cmd == nil {
		t.Fatal("the switch message did not start a list collection")
	}
	if m.deps.namespace != "other-ns" {
		t.Fatalf("namespace = %q", m.deps.namespace)
	}
}
