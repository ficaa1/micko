package app

import (
	"context"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/ficaa1/micko/internal/config"
	"github.com/ficaa1/micko/internal/core"
	"github.com/ficaa1/micko/internal/journal"
	"github.com/ficaa1/micko/internal/ui/profiles"
	"github.com/ficaa1/micko/internal/ui/shared"
	"github.com/ficaa1/micko/internal/ui/workflowlist"
)

// ProfileList is the config file's profiles, as read by the entrypoint.
type ProfileList struct {
	Items []profiles.Item
	// ConfigPath is the file the items came from, or where one should be
	// written when there are none.
	ConfigPath string
	// Current is the profile named by currentProfile. Startup connects to it
	// automatically when no --profile or --server was passed.
	Current string
	// Err says why the file yielded no profiles, so an unreadable config does
	// not look like an empty one.
	Err string
}

// profileConnectedMsg carries the result of one reconnection.
type profileConnectedMsg struct {
	// Conn is the generation the switch was started for; an older one is stale.
	Conn       int
	Profile    string
	Connection *Connection
	Err        error
}

// SetConnector installs what builds connections; without it, choosing a
// profile does nothing. A connector that can also set up profiles enables the
// picker's new-profile wizard.
func (m *Root) SetConnector(c Connector) {
	m.connector = c
	if m.profView != nil {
		setup, _ := c.(profiles.Setup)
		editor, _ := c.(profiles.Editor)
		m.profView.SetSetup(setup)
		m.profView.SetEditor(editor)
	}
}

// SetProfiles loads the config file's profiles into the picker.
func (m *Root) SetProfiles(l ProfileList) {
	m.profileCursor = l.Current
	m.profileListErr = l.Err
	if m.profView == nil {
		return
	}
	m.profView.SetDefault(l.Current)
	m.profView.SetItems(l.Items, l.ConfigPath)
	if l.Err != "" {
		m.profView.SetError(l.Err)
	}
}

// startupProfile returns the profile Init connects to automatically:
// currentProfile if it names a configured profile, or the sole profile when
// only one is configured.
func (m *Root) startupProfile() string {
	if m.connector == nil || m.profileListErr != "" || m.profView == nil {
		return ""
	}
	items := m.profView.Items()
	if m.profileCursor != "" {
		for _, it := range items {
			if it.Name == m.profileCursor {
				return it.Name
			}
		}
	}
	if len(items) == 1 {
		return items[0].Name
	}
	return ""
}

// Adopt makes c the live connection. The caller has already canceled the old
// connection's work and closed its transport.
func (m *Root) Adopt(c *Connection) {
	if c == nil {
		return
	}
	m.stopLogin()
	m.conn = c
	m.readSources = nil
	m.deps.reader = c.Reader
	m.dropWatches()
	m.deps.watcher, _ = c.Reader.(core.Watcher)
	m.deps.actioner, _ = c.Reader.(core.Actioner)
	m.deps.nsLister, _ = c.Reader.(core.NamespaceLister)
	m.deps.eventWatcher, _ = c.Reader.(core.EventWatcher)
	m.deps.cronLister, _ = c.Reader.(core.CronLister)
	m.deps.templateLister, _ = c.Reader.(core.TemplateLister)
	m.deps.clusterTemplateLister, _ = c.Reader.(core.ClusterTemplateLister)
	m.deps.archive, _ = c.Reader.(core.ArchiveReader)
	m.deps.namespace = c.Namespace
	// A new connection starts in its profile's namespace, not all namespaces.
	m.deps.allNamespaces = false
	m.listView.SetAllNamespaces(false)
	m.nsDiscovered = nil
	m.nsDiscoveredNote = ""
	m.nsDiscoveredAt = time.Time{}
	if c.Interval > 0 {
		m.deps.interval = c.Interval
	}
	m.webURL = c.WebURL
	m.pipeCommand = c.PipeCommand
	if c.Skin != "" {
		// The name was validated on load; an unknown skin keeps the current one.
		_, _ = m.ApplySkin(c.Skin)
	}
	m.SetRedactValues(c.Redact)
	m.nsSeed = c.Namespaces
	m.actionOpts.Server = c.Server
	m.actionOpts.Profile = c.Profile
	m.profileCurrent = c.Profile
	// Without a port-forward there is no lifecycle event, so it starts ready.
	m.connectionReady = true
	m.listNeedsRefresh = false
	m.connectionTarget = ""
}

// connected reports whether a reader is installed.
func (m *Root) connected() bool { return m.deps.reader != nil }

// openProfilePicker shows the dialog over the profiles the entrypoint read.
func (m *Root) openProfilePicker() tea.Cmd {
	if m.profView == nil {
		return nil
	}
	// Without a connector, as in the demo, there is nothing to connect to.
	if m.connector == nil {
		m.flash = "this session has no profiles to switch between"
		return nil
	}
	cursor := m.profileCurrent
	if cursor == "" {
		cursor = m.profileCursor
	}
	return m.profView.Open(m.profileCurrent, cursor)
}

// switchProfile moves the session to another cluster. The dialog stays open
// while the port-forward binds, so the wait does not look like a lost server.
func (m *Root) switchProfile(name string) tea.Cmd {
	if name == "" || m.connector == nil {
		return nil
	}
	var frame tea.Cmd
	if m.connGen == 0 && !m.connected() {
		frame = m.beginStartup()
	} else {
		frame = m.endStartup()
	}
	old := m.disconnect()
	if m.profView != nil {
		m.profView.SetConnecting(name)
	}
	gen := m.connGen
	connector := m.connector
	ctx, cancel := context.WithCancel(context.Background())
	m.setInflight("profile", uint64(gen), cancel)
	connect := func() tea.Msg {
		defer cancel()
		// Close the old forward first, so two clusters are never forwarded at once.
		if old != nil && old.Close != nil {
			old.Close()
		}
		c, err := connector.Connect(ctx, name)
		if ctx.Err() != nil {
			if c != nil && c.Close != nil {
				c.Close()
			}
			return profileConnectedMsg{Conn: gen, Profile: name, Err: ctx.Err()}
		}
		return profileConnectedMsg{Conn: gen, Profile: name, Connection: c, Err: err}
	}
	return tea.Batch(connect, frame)
}

func (m *Root) disconnect() *Connection {
	// Everything in flight belongs to the old server; the generation bump drops
	// late replies.
	m.cancelAll()
	m.connGen++
	m.selGen++
	old := m.conn
	m.conn = nil
	m.stopLogin()
	m.deps.reader = nil
	m.deps.watcher, m.deps.actioner, m.deps.nsLister, m.deps.eventWatcher = nil, nil, nil, nil
	m.deps.cronLister = nil
	m.deps.templateLister, m.deps.clusterTemplateLister = nil, nil
	m.deps.archive = nil
	m.profileCurrent, m.actionOpts.Profile, m.actionOpts.Server = "", "", ""
	m.connectionReady, m.connectionTarget = false, ""
	m.webURL, m.pipeCommand, m.deps.namespace = "", "", ""
	m.nsSeed, m.nsDiscovered = nil, nil
	m.deps.allNamespaces = false
	m.dropWatches()
	m.tickGen++
	m.tickArmed = false
	m.resetRoutes()
	return old
}

func (m *Root) openSettings() tea.Cmd {
	if err := m.profView.OpenSettings(); err != nil {
		m.flash = shared.Sanitize(err.Error())
	}
	return nil
}

func (m *Root) applySettings(s profiles.SettingsSnapshot) tea.Cmd {
	m.profileCursor = s.CurrentProfile
	var cmds []tea.Cmd
	if m.skin != s.Skin && (m.conn == nil || !m.conn.ProfileSkin) {
		cmd, _ := m.ApplySkin(s.Skin)
		cmds = append(cmds, cmd)
	}
	if !s.MascotOverridden && m.mascot != s.Mascot {
		m.SetMascot(s.Mascot)
		cmds = append(cmds, m.nextMascotBeat())
	}
	if m.redact != s.RedactValues && (m.conn == nil || !m.conn.ProfileRedact) {
		m.SetRedactValues(s.RedactValues)
	}
	m.SetNotify(s.Notify)
	if !s.Notify.Watched && len(m.watched) > 0 {
		m.dropWatches()
	}
	if m.deps.interval != s.Interval {
		m.deps.interval = s.Interval
		if m.tickArmed {
			m.tickGen++
			m.tickArmed = false
			cmds = append(cmds, m.armTick())
		}
		if m.watchedArmed {
			m.watchedGen++
			m.watchedArmed = false
			cmds = append(cmds, m.armWatchedCheck())
		}
	}
	if !s.Journal || m.actionOpts.ReadOnly {
		m.SetJournal(nil)
	} else if m.deps.journal == nil {
		m.SetJournal(journal.Open())
	}
	if !s.Cosmetic {
		m.flash = "settings saved"
	}
	return tea.Batch(cmds...)
}

func (m *Root) applyProfileCosmetic(msg profiles.ProfileCosmeticMsg) tea.Cmd {
	if msg.Profile != m.profileCurrent {
		return nil
	}
	if m.conn != nil {
		m.conn.ProfileSkin = msg.Skin != ""
		m.conn.ProfileRedact = msg.RedactValues != nil
	}
	skin := msg.Skin
	redact := false
	hasRedact := msg.RedactValues != nil
	if hasRedact {
		redact = *msg.RedactValues
	}
	if skin == "" || !hasRedact {
		if ed, ok := m.connector.(profiles.Editor); ok {
			if gs, _, err := ed.LoadSettings(); err == nil {
				if skin == "" {
					skin = gs.Skin
				}
				if !hasRedact {
					redact = gs.RedactValues
				}
			}
		}
		if skin == "" {
			skin = config.DefaultSkin
		}
	}
	var cmd tea.Cmd
	if m.skin != skin {
		cmd, _ = m.ApplySkin(skin)
	}
	if m.redact != redact {
		m.SetRedactValues(redact)
	}
	return cmd
}

// handleProfileConnected installs a finished reconnection, or reports its
// failure in the dialog, which stays open with no connection.
func (m *Root) handleProfileConnected(msg profileConnectedMsg) tea.Cmd {
	if msg.Conn != m.connGen {
		// A newer switch replaced this one, so release the connection it opened.
		if msg.Connection != nil && msg.Connection.Close != nil {
			msg.Connection.Close()
		}
		return nil
	}
	m.clearInflight("profile", uint64(msg.Conn))
	if m.profView != nil {
		m.profView.SetConnecting("")
	}
	if msg.Err != nil {
		if m.profView != nil {
			m.profView.SetError(msg.Err.Error())
		}
		return m.endStartup()
	}
	m.Adopt(msg.Connection)
	if m.profView != nil {
		m.profView.Close()
	}
	m.flash = "profile: " + msg.Profile
	list := m.startListGeneration()
	m.beginSpan("first_list", "list")
	return tea.Batch(list, m.waitConnStates(), m.backgroundQuery())
}

// resetRoutes drops everything the previous connection produced, so one
// cluster's workflows never show under another's name.
func (m *Root) resetRoutes() {
	m.readSources = nil
	m.route = RouteList
	m.selection = core.Ref{}
	m.bulk = nil
	m.actionFromMarks = false
	if m.actionView != nil {
		m.actionView.Close()
	}
	m.listState = listState{loading: true}
	m.detailState = detailState{}
	m.detailCache.clear()
	m.logCache.clear()
	m.logState = logState{}
	m.logsView = nil
	m.detailView = m.newDetailView()
	m.detailFrom = RouteList
	m.watchRV, m.watchMode, m.watchRetries = "", "", 0
	m.drill = nil
	m.deps.drillNamespace, m.deps.labelSelector = "", ""
	m.resetKinds()
	m.listView.SetAllNamespaces(m.listAcrossNamespaces())
	// Marks belong to the old scope; a bulk action must not cross a switch.
	m.listView.ClearMarks()
	m.listView.SetItems(nil, m.deps.clock.Now())
	m.listView.SetStatus(workflowlist.StatusLoading, "", 0)
}

// profileDialogOpen reports whether the picker owns the keyboard.
func (m *Root) profileDialogOpen() bool { return m.profView != nil && m.profView.IsOpen() }

// waitConnStates delivers the connection's next lifecycle event, stamped
// with its generation. Each event re-arms the wait; a closed channel ends it.
func (m *Root) waitConnStates() tea.Cmd {
	if m.conn == nil || m.conn.States == nil {
		return nil
	}
	source := m.conn
	ch := source.States
	gen := m.connGen
	return func() tea.Msg {
		msg, ok := <-ch
		if !ok {
			return nil
		}
		msg.Conn = gen
		msg.source = source
		return msg
	}
}
