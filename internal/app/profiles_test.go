package app

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/ficaa1/micko/internal/auth"
	"github.com/ficaa1/micko/internal/config"
	"github.com/ficaa1/micko/internal/core"
	"github.com/ficaa1/micko/internal/testkit"
	"github.com/ficaa1/micko/internal/ui/profiles"
	"github.com/ficaa1/micko/internal/ui/workflowlist"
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

type fallbackReader struct {
	core.Reader
	denial core.ErrorKind
}

func (r *fallbackReader) List(ctx context.Context, q core.Query) (core.Page, error) {
	if r.denial != "" {
		core.ReportKubeFallback(ctx, r.denial)
	}
	return r.Reader.List(ctx, q)
}

func (r *fallbackReader) Get(ctx context.Context, ref core.Ref) (core.Workflow, error) {
	if r.denial != "" {
		core.ReportKubeFallback(ctx, r.denial)
	}
	return r.Reader.Get(ctx, ref)
}

// A profile switch drops everything from the old connection.
func TestSwitchProfileStartsAConnectionGeneration(t *testing.T) {
	conn := &fakeConnector{}
	m := profileRoot(t, conn)
	dev := mustConnect(t, conn, "dev")
	dev.FallbackKubeContext = "personal"
	reader := &fallbackReader{Reader: dev.Reader}
	dev.Reader = reader
	dev.SSO = &auth.SSO{}
	m.Adopt(dev)
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 24})
	for _, reason := range []core.ErrorKind{"", core.ErrUnauthenticated, "", core.ErrForbidden} {
		reader.denial = reason
		_, refresh := m.Update(workflowlist.RefreshListMsg{})
		m.Update(refresh())
		view := screen(m)
		if strings.Contains(view, "kube: personal") != (reason != "") ||
			strings.Contains(view, "Argo 401") != (reason == core.ErrUnauthenticated) ||
			!strings.Contains(view, "ns: dev-ns") {
			t.Errorf("unexpected source for %q, got %s", reason, view)
		}
	}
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
	if strings.Contains(screen(m), "kube: personal") {
		t.Error("the previous fallback context survived a switch")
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
	cmd := m.Init()
	resize(t, m, 100, 30)
	m.deps.clock.(*testkit.FakeClock).Advance(time.Second)
	m.Update(cmd())
	if got := screen(m); !strings.Contains(got, "timed out") || strings.Contains(got, "░") {
		t.Fatalf("connection error hidden:\n%s", got)
	}
	if !m.profileDialogOpen() {
		t.Fatal("the picker closed onto a session with no connection")
	}
	if m.connected() {
		t.Error("a failed switch installed a reader")
	}
}

func TestEscQuitsBeforeTheFirstConnection(t *testing.T) {
	m := newRoot(nil, "", time.Second)
	m.SetConnector(editableConnector{&fakeConnector{}})
	m.SetProfiles(ProfileList{
		Items:      []profiles.Item{{Name: "dev"}, {Name: "prod"}},
		ConfigPath: "/home/x/.config/micko/config.yaml",
	})
	m.Init()
	for _, seq := range [][]string{{"/"}, {"/", "p", "enter"}, {"e"}, {"x"}} {
		keys(m, seq...)
		keys(m, "esc")
		if m.quitting || !m.profileDialogOpen() || !strings.Contains(screen(m), "choose a profile") || strings.Contains(screen(m), "filter:") {
			t.Fatalf("esc after %v did not return to the unfiltered picker", seq)
		}
	}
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

func TestSSOLogin(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("MICKO_NO_CLIPBOARD", "1")
	login, err := auth.NewSSO("prod", "", "https://argo.test")
	if err != nil {
		t.Fatal(err)
	}
	reader := fixtureReader(workflowFixture("after-login"))
	m := testRoot(t, reader)
	m.Adopt(&Connection{Reader: reader, SSO: login, Namespace: "ns", Profile: "prod"})
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 32})
	var opened []string
	m.openURL = func(url string) error {
		opened = append(opened, url)
		if len(opened) == 1 {
			return errors.New("browser unavailable")
		}
		return nil
	}
	if !strings.Contains(screen(m), ":login") {
		t.Fatal("missing SSO action")
	}
	t.Run("expired fallback credentials", func(t *testing.T) {
		m := testRoot(t, reader)
		m.Adopt(&Connection{Reader: reader, SSO: login, Namespace: "ns", Profile: "prod"})
		m.Update(tea.WindowSizeMsg{Width: 100, Height: 32})
		m.Update(listLoadedMsg{genStamp: genStamp{Conn: m.connGen, Sel: m.selGen}, Done: true,
			Err: core.KubeAccessError(core.ErrUnauthenticated)})
		if got := screen(m); !strings.Contains(got, "sign in to the fallback kube context") || strings.Contains(got, ":login") {
			t.Error("a Kubernetes credential error should only suggest signing in to the kube context")
		}
	})
	attempts := 0
	m.conn.EnableSSO = func() error {
		attempts++
		if attempts == 1 {
			return errors.New("config locked")
		}
		return nil
	}
	if strings.Contains(screen(m), ":login") {
		t.Fatal("an authenticated token profile advertised SSO")
	}
	for _, tc := range []struct{ message, want string }{
		{"SSO token expired", "SSO token expired — press Ctrl+L or run :login to sign in with SSO"},
		{"no cached token; use :login", "no cached token; use :login"},
	} {
		m.Update(listLoadedMsg{genStamp: genStamp{Conn: m.connGen, Sel: m.selGen}, Done: true,
			Err: core.NewAPIError(core.ErrUnauthenticated, 401, tc.message)})
		got := screen(m)
		if !strings.Contains(got, tc.want) || strings.Contains(got, "use :login — press") || !strings.Contains(got, "ctrl+l / :login SSO") {
			t.Errorf("missing or repeated login guidance for %q", tc.message)
		}
	}
	_, begin := m.Update(tea.KeyPressMsg{Code: 'l', Mod: tea.ModCtrl})
	deliver(m, begin)
	const loginURL = "https://argo.test/oauth2/redirect?redirect=/userinfo"
	if len(opened) != 1 || opened[0] != loginURL {
		t.Fatal("login did not launch the profile's URL")
	}
	got := screen(m)
	for _, want := range []string{"SSO login — prod", "1. Sign in in your browser", loginURL,
		`2. Click "Copy to clipboard" on /userinfo`, "Paste here and press Enter",
		"Could not open a browser", "enter save  ctrl+o open browser  ctrl+y copy url  ctrl+u clear  esc cancel"} {
		if !strings.Contains(got, want) {
			t.Errorf("login view is missing %q", want)
		}
	}
	m.Update(tea.KeyPressMsg{Code: 'o', Mod: tea.ModCtrl})
	if len(opened) != 2 || opened[1] != loginURL || strings.Contains(screen(m), "Could not open a browser") {
		t.Fatal("reopening did not launch the login URL and clear the warning")
	}
	_, copyURL := m.Update(tea.KeyPressMsg{Code: 'y', Mod: tea.ModCtrl})
	if copyURL == nil || copyURL() != tea.SetClipboard(loginURL)() || !strings.Contains(screen(m), "SSO login URL copied") {
		t.Fatal("copy did not put the login URL on the clipboard")
	}
	m.Update(tea.PasteMsg{Content: "private invalid paste"})
	if got := screen(m); !strings.Contains(got, "Input hidden — paste the /userinfo block or token") || strings.Contains(got, "private invalid paste") {
		t.Fatal("unrecognized paste did not show a masked prompt")
	}
	m.Update(key("enter"))
	if !strings.Contains(screen(m), "paste the ARGO_TOKEN assignment") {
		t.Fatal("rejected paste did not show inline guidance")
	}
	m.Update(tea.KeyPressMsg{Code: 'u', Mod: tea.ModCtrl})
	if !strings.Contains(screen(m), "Paste here and press Enter") {
		t.Fatal("clear did not reset the masked input")
	}
	m.Update(tea.PasteMsg{Content: "export ARGO_TOKEN='Bearer v2:hidden'\nargo list"})
	if got := screen(m); !strings.Contains(got, "Token ready (hidden)") || strings.Contains(got, "v2:") {
		t.Fatal("recognized paste did not show masked confirmation")
	}
	_, retry := m.Update(key("enter"))
	if retry == nil || m.loginInput != nil || m.flash != "SSO token saved; live session switched, but config update failed: config locked" {
		t.Fatalf("saving with a locked config: %q, refresh %v", m.flash, retry != nil)
	}
	for _, msg := range runCmd(retry) {
		m.Update(msg)
	}
	token, err := login.Token()
	if err != nil || token != "v2:hidden" || !strings.Contains(screen(m), "after-login") {
		t.Fatal("paste did not save the token and refresh the view")
	}
	runLine(m, "login")
	m.Update(tea.PasteMsg{Content: "v2:renewed"})
	_, retry = m.Update(key("enter"))
	if retry == nil || attempts != 2 || m.conn.EnableSSO != nil || m.flash != "SSO token saved; profile switched to authMode: sso" {
		t.Fatalf("retrying the upgrade: %q, attempts %d", m.flash, attempts)
	}
	for _, msg := range runCmd(retry) {
		m.Update(msg)
	}
	runLine(m, "login")
	m.Update(tea.PasteMsg{Content: "v2:discard"})
	m.Update(key("esc"))
	if token, err := login.Token(); err != nil || token != "v2:renewed" {
		t.Fatal("cancel replaced the saved token")
	}
}

type editableConnector struct{ *fakeConnector }

func (editableConnector) LoadProfile(string) (config.Profile, error) {
	return config.Profile{AuthMode: "server"}, nil
}
func (editableConnector) SaveProfile(oldName, newName string, _ config.Profile) ([]profiles.Item, string, error) {
	names := []profiles.Item{{Name: "dev"}, {Name: "prod"}}
	current := "prod"
	for i, item := range names {
		if item.Name == oldName {
			names[i].Name = newName
		}
	}
	if current == oldName {
		current = newName
	}
	return names, current, nil
}
func (editableConnector) Skins() []string                               { return []string{"nord"} }
func (editableConnector) SetDefaultProfile(name string) (string, error) { return name, nil }
func (editableConnector) DeleteProfile(name string) ([]profiles.Item, string, error) {
	if name == "dev" {
		return []profiles.Item{{Name: "prod"}}, "prod", nil
	}
	return []profiles.Item{{Name: "dev"}}, "", nil
}
func (editableConnector) LoadSettings() (config.GlobalSettings, []string, error) {
	return config.GlobalSettings{RefreshInterval: "7s"}, []string{"dev", "prod"}, nil
}
func (editableConnector) UpdateSettings(s config.GlobalSettings) (profiles.SettingsSnapshot, error) {
	interval, err := time.ParseDuration(s.RefreshInterval)
	journal := s.Journal == nil || *s.Journal
	watched := s.NotifyWatched == nil || *s.NotifyWatched
	return profiles.SettingsSnapshot{CurrentProfile: s.CurrentProfile, Skin: s.Skin, Interval: interval, Mascot: config.Mascot(s.Mascot), Journal: journal, RedactValues: s.RedactValues, Notify: config.Notify{Suspended: s.NotifySuspended, Watched: watched}}, err
}

func TestSaveFromProfilePicker(t *testing.T) {
	for _, tc := range []struct{ old, name string }{{"dev", "dev"}, {"dev", "stage"}, {"prod", "prod"}, {"prod", "stage"}} {
		name := tc.name
		t.Run(tc.old+" to "+name, func(t *testing.T) {
			conn := &fakeConnector{}
			m := profileRoot(t, conn)
			m.SetConnector(editableConnector{conn})
			m.Adopt(mustConnect(t, conn, "dev"))
			keys(m, "P", "/")
			typeKeys(m, tc.old)
			keys(m, "enter", "e")
			if tc.old != name {
				keys(m, "enter")
				m.Update(tea.KeyPressMsg{Code: 'u', Mod: tea.ModCtrl})
				m.Update(tea.PasteMsg{Content: name})
				keys(m, "enter")
			} else {
				keys(m, "j", "right")
			}
			save := keys(m, "esc")
			if save == nil {
				t.Fatal("exiting after edits did not save the edited profile")
			}
			_, reconnect := m.Update(save())
			if tc.old == "dev" {
				if reconnect == nil {
					t.Fatal("saving the active profile did not reconnect")
				}
				m.Update(reconnect())
				if m.profileCurrent != name || m.profileDialogOpen() || conn.closed != 1 || len(conn.asked) != 2 || conn.asked[1] != name {
					t.Fatalf("after reconnect: closed %d, asked %v", conn.closed, conn.asked)
				}
			} else if reconnect != nil || !m.profileDialogOpen() || m.profView.Selected() != name || m.profileCursor != name || m.flash != "saved profile: "+name {
				t.Fatalf("after saving prod: picker %v, selection %q, flash %q", m.profileDialogOpen(), m.profView.Selected(), m.flash)
			}
		})
	}
}

func TestDeleteFromProfilePicker(t *testing.T) {
	for _, name := range []string{"dev", "prod"} {
		t.Run(name, func(t *testing.T) {
			conn := &fakeConnector{}
			m := profileRoot(t, conn)
			m.SetConnector(editableConnector{conn})
			m.Adopt(mustConnect(t, conn, "dev"))
			list := m.Init()
			_, tick := m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
			keys(m, "P", "/")
			typeKeys(m, name)
			keys(m, "enter", "x")
			deliver(m, keys(m, "y"))
			if !m.profileDialogOpen() || m.flash != "deleted profile: "+name || m.connected() != (name == "prod") {
				t.Fatalf("after deleting %s: %q, connected %v", name, m.flash, m.connected())
			}
			m.deps.clock.(*testkit.FakeClock).Advance(time.Second)
			_, next := m.Update(tick())
			if (next != nil) != (name == "prod") {
				t.Fatalf("after deleting %s: startup tick scheduled %v", name, next != nil)
			}
			reply := list().(listLoadedMsg)
			if name == "dev" && (conn.closed != 1 || !reply.Canceled || m.profileCurrent != "" || m.conn != nil) {
				t.Fatal("deleted connection still active")
			}
			if name == "prod" && (reply.Canceled || conn.closed != 0 || m.profileCurrent != "dev") {
				t.Fatal("deleting another profile disconnected the session")
			}
		})
	}
}

func TestSettingsFromPalette(t *testing.T) {
	for _, tc := range []struct {
		command          string
		pinned, readOnly bool
	}{{"settings", false, false}, {"config", true, true}} {
		t.Run(tc.command, func(t *testing.T) {
			conn := &fakeConnector{}
			m := profileRoot(t, conn)
			m.SetConnector(editableConnector{conn})
			live := mustConnect(t, conn, "dev")
			live.ProfileSkin, live.ProfileRedact = tc.pinned, tc.pinned
			live.Skin = "dracula"
			m.Adopt(live)
			m.actionOpts.ReadOnly = tc.readOnly
			runLine(m, tc.command)
			if !strings.Contains(screen(m), "global settings") {
				t.Fatal("command did not open settings")
			}
			// Select currentProfile (non-cosmetic), then cycle skin and mascot (live cosmetic auto-save).
			keys(m, "space", "j", "j")
			deliver(m, keys(m, "space"))
			if !m.profileDialogOpen() {
				t.Fatal("cosmetic skin change closed settings")
			}
			if tc.pinned && m.Skin() != "dracula" || !tc.pinned && m.Skin() != "nord" {
				t.Fatalf("skin did not switch live: %q", m.Skin())
			}
			deliver(m, keys(m, "j", "space"))
			if m.mascot != config.MascotPerch {
				t.Fatalf("mascot did not switch live: %v", m.mascot)
			}
			keys(m, "j", "j")
			deliver(m, keys(m, "space"))
			keys(m, "j", "space")
			save := keys(m, "esc")
			if save == nil {
				t.Fatal("exiting after non-cosmetic edits did not save")
			}
			m.Update(save())
			if m.profileDialogOpen() || m.flash != "settings saved" || m.profileCursor != "dev" || m.deps.interval != 7*time.Second || m.mascot != config.MascotPerch || !m.notify.Suspended || !m.notify.Watched || (m.deps.journal != nil) == tc.readOnly {
				t.Fatalf("saved settings: %q, %v, %v, %+v", m.flash, m.deps.interval, m.mascot, m.notify)
			}
			if tc.pinned && (m.Skin() != "dracula" || m.redact) || !tc.pinned && (m.Skin() != "nord" || !m.redact) {
				t.Fatalf("skin %q, redact %v", m.Skin(), m.redact)
			}
			keys(m, "P")
			deliver(m, keys(m, "g"))
			keys(m, "esc")
			if !m.profileDialogOpen() || !strings.Contains(screen(m), "(default)") {
				t.Fatal("returning from settings lost the default in the picker")
			}
		})
	}
	m, _ := demoRoot(t)
	runLine(m, "config")
	if m.flash != "this session has no config file to edit" {
		t.Fatalf("demo flash = %q", m.flash)
	}
}
