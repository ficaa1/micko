package app

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/ficaa1/micko/internal/core"
	"github.com/ficaa1/micko/internal/testkit"
	"github.com/ficaa1/micko/internal/ui/profiles"
)

// fakeConnector records the profiles asked for and the connections closed.
type fakeConnector struct {
	asked   []string
	err     error
	closed  int
	states  chan ConnectionStateMsg
	lastCtx context.Context
	onStart func()
}

func (c *fakeConnector) Connect(ctx context.Context, profile string) (*Connection, error) {
	c.asked = append(c.asked, profile)
	c.lastCtx = ctx
	if c.onStart != nil {
		c.onStart()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if c.err != nil {
		return nil, c.err
	}
	wf := workflowFixture("wf")
	reader := &testkit.FakeReader{Workflows: map[core.Ref]core.Workflow{wf.Summary.Ref: wf}}
	return &Connection{
		Reader:    reader,
		Profile:   profile,
		Server:    "https://" + profile + ".example.com",
		Namespace: profile + "-ns",
		Interval:  time.Second,
		States:    c.states,
		Close:     func() { c.closed++ },
	}, nil
}

func profileRoot(t *testing.T, conn *fakeConnector) *Root {
	t.Helper()
	m := newRoot(nil, "", time.Second)
	m.SetConnector(conn)
	m.SetProfiles(ProfileList{
		Items:      []profiles.Item{{Name: "dev"}, {Name: "prod"}},
		ConfigPath: "/home/x/.config/micko/config.yaml",
		Current:    "prod",
	})
	return m
}

// Startup connects automatically to currentProfile or a sole profile, and
// opens the picker only when multiple profiles have no valid currentProfile.
func TestStartupProfileSelection(t *testing.T) {
	cases := []struct {
		name        string
		list        ProfileList
		wantConnect string
	}{
		{
			name: "currentProfile connects automatically",
			list: ProfileList{
				Items:   []profiles.Item{{Name: "dev"}, {Name: "prod"}},
				Current: "prod",
			},
			wantConnect: "prod",
		},
		{
			name: "sole profile connects automatically",
			list: ProfileList{
				Items: []profiles.Item{{Name: "dev"}},
			},
			wantConnect: "dev",
		},
		{
			name: "multiple profiles without currentProfile open picker",
			list: ProfileList{
				Items: []profiles.Item{{Name: "dev"}, {Name: "prod"}},
			},
		},
		{
			name: "unknown currentProfile with multiple profiles opens picker",
			list: ProfileList{
				Items:   []profiles.Item{{Name: "dev"}, {Name: "prod"}},
				Current: "missing",
			},
		},
		{
			name: "config error opens picker without connecting",
			list: ProfileList{
				Items:   []profiles.Item{{Name: "dev"}},
				Current: "dev",
				Err:     "invalid yaml",
			},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			conn := &fakeConnector{}
			m := newRoot(nil, "", time.Second)
			m.SetConnector(conn)
			m.SetProfiles(c.list)
			cmd := m.Init()
			if !m.profileDialogOpen() {
				t.Fatal("picker should be open while choosing or connecting")
			}
			for _, msg := range runCmd(cmd) {
				if p, ok := msg.(profileConnectedMsg); ok {
					m.Update(p)
				}
			}
			if c.wantConnect == "" {
				if len(conn.asked) != 0 || m.connected() {
					t.Fatalf("unexpected auto-connect to %v", conn.asked)
				}
				return
			}
			if len(conn.asked) != 1 || conn.asked[0] != c.wantConnect || !m.connected() || m.profileDialogOpen() {
				t.Fatalf("asked=%v connected=%v open=%v, want %q connected and picker closed", conn.asked, m.connected(), m.profileDialogOpen(), c.wantConnect)
			}
		})
	}
	t.Run("quit cancels in-flight startup connect", func(t *testing.T) {
		m := newRoot(nil, "", time.Second)
		conn := &fakeConnector{onStart: func() { m.quit() }}
		m.SetConnector(conn)
		m.SetProfiles(ProfileList{Items: []profiles.Item{{Name: "dev"}}})
		cmd := m.Init()
		for _, msg := range runCmd(cmd) {
			if p, ok := msg.(profileConnectedMsg); ok {
				m.Update(p)
			}
		}
		if conn.lastCtx == nil || conn.lastCtx.Err() == nil {
			t.Fatal("quit did not cancel the in-flight profile connect context")
		}
		if m.connected() {
			t.Fatal("a canceled startup connect installed a connection")
		}
	})
}

func TestCapitalPOpensThePickerOnEveryRoute(t *testing.T) {
	for _, route := range []Route{RouteList, RouteDetail, RouteLogs} {
		m := profileRoot(t, &fakeConnector{})
		m.Adopt(mustConnect(t, &fakeConnector{}, "dev"))
		m.route = route
		m.Update(tea.KeyPressMsg{Code: 'P', Text: "P"})
		if !m.profileDialogOpen() {
			t.Errorf("P did not open the picker on the %s route", route)
		}
	}
}

// p is the phase filter, not the profile picker.
func TestLowercasePDoesNotOpenTheProfilePicker(t *testing.T) {
	m := profileRoot(t, &fakeConnector{})
	m.Adopt(mustConnect(t, &fakeConnector{}, "dev"))
	m.Update(tea.KeyPressMsg{Code: 'p', Text: "p"})
	if m.profileDialogOpen() {
		t.Fatal("p opened the profile picker; it is the phase filter")
	}
}

// A profile switch drops everything from the old connection.
func TestSwitchProfileStartsAConnectionGeneration(t *testing.T) {
	conn := &fakeConnector{}
	m := profileRoot(t, conn)
	m.Adopt(mustConnect(t, conn, "dev"))
	gen := m.connGen
	m.listState = listState{items: []core.Summary{workflowFixture("wf").Summary}}
	m.route = RouteDetail
	m.selection = core.Ref{UID: "old"}

	cmd := m.switchProfile("prod")
	if cmd == nil {
		t.Fatal("the switch started nothing")
	}
	if m.connGen == gen {
		t.Error("the connection generation did not move; stale replies would be accepted")
	}
	if m.route != RouteList {
		t.Errorf("route = %v, want the list", m.route)
	}
	if len(m.listState.items) != 0 {
		t.Error("the previous cluster's workflows survived the switch")
	}
	if m.selection.UID != "" {
		t.Error("a workflow from the previous cluster is still selected")
	}
	if m.connected() {
		t.Error("the old reader is still installed during the switch")
	}

	msg, ok := cmd().(profileConnectedMsg)
	if !ok {
		t.Fatalf("message = %T, want profileConnectedMsg", cmd())
	}
	if conn.closed != 1 {
		t.Errorf("closed %d connections, want the old one closed exactly once", conn.closed)
	}
	m.Update(msg)
	if !m.connected() {
		t.Fatal("the new connection was not installed")
	}
	if m.deps.namespace != "prod-ns" {
		t.Errorf("namespace = %q, want the new profile's", m.deps.namespace)
	}
	if m.actionOpts.Server != "https://prod.example.com" {
		t.Errorf("server label = %q, want the new profile's", m.actionOpts.Server)
	}
	if m.profileDialogOpen() {
		t.Error("the dialog stayed open after a successful switch")
	}
}

// An overtaken switch closes the connection it carries.
func TestAnOvertakenSwitchClosesTheConnectionItCarries(t *testing.T) {
	conn := &fakeConnector{}
	m := profileRoot(t, conn)
	stale := mustConnect(t, conn, "dev")
	m.Update(profileConnectedMsg{Conn: m.connGen - 1, Profile: "dev", Connection: stale})
	if conn.closed != 1 {
		t.Errorf("closed %d connections, want the overtaken one released", conn.closed)
	}
	if m.connected() {
		t.Error("an overtaken reply installed its connection")
	}
}

func TestAFailedSwitchKeepsThePickerOpen(t *testing.T) {
	conn := &fakeConnector{err: errors.New("port-forward readiness: timed out")}
	m := profileRoot(t, conn)
	m.Init()
	cmd := m.switchProfile("prod")
	msg := cmd().(profileConnectedMsg)
	m.Update(msg)
	if !m.profileDialogOpen() {
		t.Fatal("the picker closed onto a session with no connection")
	}
	if m.connected() {
		t.Error("a failed switch installed a reader")
	}
}

func TestEscQuitsBeforeTheFirstConnection(t *testing.T) {
	m := newRoot(nil, "", time.Second)
	m.SetConnector(&fakeConnector{})
	m.SetProfiles(ProfileList{
		Items:      []profiles.Item{{Name: "dev"}, {Name: "prod"}},
		ConfigPath: "/home/x/.config/micko/config.yaml",
	})
	m.Init()
	m.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	if !m.quitting {
		t.Fatal("esc left the reader in a dialog with nothing behind it")
	}
}

// Esc after a connection returns to the session it was opened from.
func TestEscReturnsToTheSessionAfterAConnection(t *testing.T) {
	conn := &fakeConnector{}
	m := profileRoot(t, conn)
	m.Adopt(mustConnect(t, conn, "dev"))
	m.Update(tea.KeyPressMsg{Code: 'P', Text: "P"})
	m.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	if m.quitting {
		t.Fatal("esc quit a session that had a connection")
	}
	if m.profileDialogOpen() {
		t.Error("esc left the dialog open")
	}
}

func TestTransportEventsFollowTheirOwnedConnection(t *testing.T) {
	for _, c := range []string{"stale generation", "namespace switch", "profile switch"} {
		t.Run(c, func(t *testing.T) {
			states := make(chan ConnectionStateMsg, 1)
			conn := &fakeConnector{states: states}
			m := profileRoot(t, conn)
			m.Adopt(mustConnect(t, conn, "dev"))
			states <- ConnectionStateMsg{Ready: false}
			messages := runCmd(m.waitConnStates())
			switch c {
			case "stale generation":
				messages = []tea.Msg{ConnectionStateMsg{Conn: -1, Ready: false}}
			case "namespace switch":
				runLine(m, "ns reports")
			case "profile switch":
				conn.states = nil
				runLine(m, "profile prod")
			}
			for _, msg := range messages {
				m.Update(msg)
			}
			if m.connectionReady != (c != "namespace switch") {
				t.Fatalf("connection ready=%v after %s", m.connectionReady, c)
			}
			m.quit()
		})
	}
}

// Quitting closes the connection's port-forward.
func TestQuitClosesTheConnection(t *testing.T) {
	conn := &fakeConnector{}
	m := profileRoot(t, conn)
	m.Adopt(mustConnect(t, conn, "dev"))
	m.quit()
	if conn.closed != 1 {
		t.Errorf("closed %d connections, want the live one released on quit", conn.closed)
	}
}

func mustConnect(t *testing.T, c *fakeConnector, name string) *Connection {
	t.Helper()
	conn, err := c.Connect(context.Background(), name)
	if err != nil {
		t.Fatal(err)
	}
	return conn
}

// P says why it does nothing when there is no connector.
func TestPIsRefusedWithNothingToConnectTo(t *testing.T) {
	m := newRoot(&testkit.FakeReader{}, "demo", time.Second)
	m.Update(tea.KeyPressMsg{Code: 'P', Text: "P"})
	if m.profileDialogOpen() {
		t.Fatal("P opened a picker with nothing to connect to")
	}
	if m.flash == "" {
		t.Error("P did nothing and said nothing")
	}
}

// setupConnector is a connector that can also set up profiles.
type setupConnector struct{ fakeConnector }

func (setupConnector) KubeContexts(context.Context) ([]string, string, error) {
	return []string{"kind-dev"}, "kind-dev", nil
}
func (setupConnector) ArgoServers(context.Context, string) ([]profiles.Server, error) {
	return nil, nil
}
func (setupConnector) Namespaces(context.Context, string) ([]string, error) { return nil, nil }
func (setupConnector) Probe(context.Context, profiles.Draft) profiles.Check {
	return profiles.Check{}
}
func (setupConnector) Save(string, profiles.Draft) ([]profiles.Item, error) { return nil, nil }

// With no profiles the session starts in the setup wizard, whose replies
// reach it and whose esc steps back; esc quits only from the picker itself.
func TestStartWithNoProfilesOpensSetup(t *testing.T) {
	m := newRoot(nil, "", time.Second)
	m.SetConnector(&setupConnector{})
	m.SetProfiles(ProfileList{ConfigPath: "/home/x/.config/micko/config.yaml"})
	var pending []tea.Cmd
	pending = append(pending, m.Init())
	for len(pending) > 0 {
		cmd := pending[0]
		pending = pending[1:]
		if cmd == nil {
			continue
		}
		switch msg := cmd().(type) {
		case tea.BatchMsg:
			pending = append(pending, msg...)
		case profiles.ReplyMsg:
			_, next := m.Update(msg)
			pending = append(pending, next)
		}
	}
	if !m.profView.InSetup() || !strings.Contains(ansi.Strip(m.View().Content), "kind-dev  (current)") {
		t.Fatalf("the session did not start in setup over the kube contexts:\n%s", m.View().Content)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	if m.quitting || !m.profileDialogOpen() || m.profView.InSetup() {
		t.Fatalf("esc in setup: quitting %v, dialog %v, setup %v", m.quitting, m.profileDialogOpen(), m.profView.InSetup())
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	if !m.quitting {
		t.Fatal("esc from the picker with nothing connected did not quit")
	}
}
