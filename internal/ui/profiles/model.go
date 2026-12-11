// Package profiles is the profile picker: the dialog that chooses which
// cluster this session talks to.
//
// micko starts in it when no --profile was given, so the first screen asks
// which cluster rather than assuming one, and the P key reopens it at any
// time. A profile carries the server, the credentials and the port-forward
// target, so choosing one is a reconnection, not a filter.
//
// The picker is a dialog: while it is open it owns every
// key except Ctrl-C. It holds no client. The root loads the profile names into
// it and converts its SwitchMsg into a reconnection. Its "+ new profile" row
// starts the setup wizard (setup.go), which talks to the cluster only through
// the Setup it was given.
//
// Unlike the namespace picker, typed text only narrows the list. A namespace
// that appears in no list is still a namespace the server may hold, so that
// picker accepts typed text as a value; a profile that appears in no list does
// not exist in the config file, and nothing could be connected to.
package profiles

import (
	"fmt"
	"strings"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/ficaa1/micko/internal/ui/shared"
)

// SwitchMsg names the profile to connect to.
type SwitchMsg struct{ Profile string }

// Item is one row: the name to connect by, and enough of the profile to tell
// two clusters apart on screen. No token material is ever carried here,
// because every field of this struct is rendered.
type Item struct {
	Name      string
	Server    string
	Namespace string
}

// Model is the picker state.
type Model struct {
	open bool
	// current marks the live connection; defaultProfile marks the startup choice.
	current                  string
	defaultProfile, deleting string
	// items is the configured profile list, already sorted by the loader.
	items []Item
	// rows is items narrowed by the typed filter; the cursor indexes it.
	rows   []Item
	cursor int
	// filter is what the reader has typed.
	filter    string
	filtering bool
	// configPath is the file the items came from, named in the empty state so
	// a reader with no profiles learns where to write one.
	configPath string
	// lastErr explains why the file yielded nothing.
	lastErr string
	// connecting is the profile a reconnection is running for. The dialog
	// stays up during it, because a port-forward takes seconds and a blank
	// screen for those seconds looks like a crash.
	connecting string

	editor Editor
	edit   *editForm
	setup  Setup
	w      wizard

	theme         shared.Theme
	width, height int
}

// New builds a closed picker.
func New(theme shared.Theme) *Model { return &Model{theme: theme} }

// IsOpen reports whether the dialog owns the keyboard.
func (m *Model) IsOpen() bool { return m.open }

// Connecting reports whether a reconnection is running behind the dialog.
func (m *Model) Connecting() bool { return m.connecting != "" }

// Open shows the picker and clears the previous filter, so it never reopens
// narrowed by a search the reader has forgotten about. cursor is the profile
// to start on: the connected one, or the file's currentProfile before the
// first connection. With no profiles to list it starts the wizard.
func (m *Model) Open(current, cursor string) tea.Cmd {
	m.open = true
	m.current = current
	m.filter = ""
	m.filtering = false
	m.edit, m.deleting = nil, ""
	m.connecting = ""
	m.stopRequest()
	m.w = wizard{seq: m.w.seq}
	m.applyFilter()
	m.selectName(cursor)
	if len(m.items) == 0 && m.setup != nil {
		return m.startSetup()
	}
	return nil
}

// Close hides the picker and abandons the wizard.
func (m *Model) Close() {
	m.open = false
	m.edit, m.deleting = nil, ""
	m.filtering = false
	m.connecting = ""
	m.stopRequest()
	m.w = wizard{seq: m.w.seq}
}

// SetItems records the configured profiles and the file they came from.
func (m *Model) SetItems(items []Item, configPath string) {
	m.items = append([]Item(nil), items...)
	m.configPath = configPath
	m.applyFilter()
}

func (m *Model) SetDefault(name string) { m.defaultProfile = name }

type DefaultChangedMsg struct{ Profile string }
type DeletedMsg struct{ Profile, Default string }
type OpenSettingsMsg struct{}

// SetError records why the config file yielded no profiles. It is not fatal:
// the dialog stays open and says what happened, because closing it would
// leave a session with no connection and no way to start one.
func (m *Model) SetError(msg string) { m.lastErr = shared.Sanitize(msg) }

// SetConnecting marks a running reconnection, so the dialog reports the wait
// instead of closing onto an empty list.
func (m *Model) SetConnecting(name string) {
	m.connecting = name
	if name != "" {
		m.current = ""
	}
}

// SetSize records the dialog box size.
func (m *Model) SetSize(w, h int) { m.width, m.height = w, h }

// SetTheme replaces the style set the dialog is drawn in.
func (m *Model) SetTheme(t shared.Theme) { m.theme = t }

// Items returns the configured profiles in picker order.
func (m *Model) Items() []Item { return append([]Item(nil), m.items...) }

// Selected returns the profile the picker would switch to right now, or the
// empty string when the filter matches no configured profile.
func (m *Model) Selected() string {
	if m.cursor >= 0 && m.cursor < len(m.rows) {
		return m.rows[m.cursor].Name
	}
	return ""
}

// Update routes input to the active picker, filter, editor, or setup wizard.
func (m *Model) Update(msg tea.Msg) tea.Cmd {
	if r, ok := msg.(ReplyMsg); ok {
		return m.reply(r)
	}
	if !m.open || m.connecting != "" {
		return nil
	}
	if m.InSetup() {
		return m.updateSetup(msg)
	}
	if m.deleting != "" {
		return m.confirmDelete(msg)
	}
	if m.edit != nil {
		return m.updateEdit(msg)
	}
	if m.filtering && editText(&m.filter, msg) {
		m.applyFilter()
		return nil
	}
	key, ok := msg.(tea.KeyPressMsg)
	if !ok {
		return nil
	}
	switch key.String() {
	case "esc":
		if m.filtering || m.filter != "" {
			m.filtering, m.filter = false, ""
			m.applyFilter()
		} else {
			m.Close()
		}
	case "enter":
		if m.filtering {
			m.filtering = false
			return nil
		}
		if m.onNewRow() {
			return m.startSetup()
		}
		name := m.Selected()
		if name == "" || name == m.current {
			if m.current != "" {
				m.Close()
			}
			return nil
		}
		return func() tea.Msg { return SwitchMsg{Profile: name} }
	case "/":
		m.filtering = true
	case "g":
		if m.editor != nil {
			return func() tea.Msg { return OpenSettingsMsg{} }
		}
	case "d", "x":
		name := m.Selected()
		if m.editor == nil || name == "" {
			return nil
		}
		if key.String() == "x" {
			m.deleting = name
			return nil
		}
		if name == m.defaultProfile {
			name = ""
		}
		current, err := m.editor.SetDefaultProfile(name)
		if err != nil {
			m.SetError(err.Error())
			return nil
		}
		m.SetDefault(current)
		m.lastErr = ""
		return func() tea.Msg { return DefaultChangedMsg{Profile: current} }
	case "e":
		if !m.filtering && m.editor != nil && m.Selected() != "" {
			m.openEdit(m.Selected())
		}
	case "up", "ctrl+p", "k":
		m.move(-1)
	case "down", "ctrl+n", "j":
		m.move(1)
	}
	return nil
}

func (m *Model) confirmDelete(msg tea.Msg) tea.Cmd {
	key, ok := msg.(tea.KeyPressMsg)
	if !ok {
		return nil
	}
	name := m.deleting
	switch key.String() {
	case "n", "esc":
		m.deleting = ""
	case "y":
		m.deleting = ""
		items, current, err := m.editor.DeleteProfile(name)
		if err != nil {
			m.SetError(err.Error())
			return nil
		}
		m.SetDefault(current)
		m.SetItems(items, m.configPath)
		if name == m.current {
			m.current = ""
		}
		m.lastErr = ""
		return func() tea.Msg { return DeletedMsg{Profile: name, Default: current} }
	}
	return nil
}

func editText(value *string, msg tea.Msg) bool {
	switch msg := msg.(type) {
	case tea.PasteMsg:
		*value += msg.Content
	case tea.KeyPressMsg:
		switch msg.String() {
		case "backspace":
			_, n := utf8.DecodeLastRuneInString(*value)
			*value = (*value)[:len(*value)-n]
		case "ctrl+u":
			*value = ""
		default:
			if msg.Text == "" {
				return false
			}
			*value += msg.Text
		}
	default:
		return false
	}
	return true
}

// rowCount is the selectable rows: the profiles, and "+ new profile" when
// setup is available.
func (m *Model) rowCount() int {
	if m.setup != nil {
		return len(m.rows) + 1
	}
	return len(m.rows)
}

func (m *Model) onNewRow() bool { return m.setup != nil && m.cursor == len(m.rows) }

func (m *Model) move(delta int) {
	n := m.rowCount()
	if n == 0 {
		m.cursor = 0
		return
	}
	m.cursor = (m.cursor + delta + n) % n
}

func (m *Model) applyFilter() {
	q := strings.ToLower(strings.TrimSpace(m.filter))
	rows := make([]Item, 0, len(m.items))
	for _, it := range m.items {
		if q == "" || strings.Contains(strings.ToLower(it.Name), q) {
			rows = append(rows, it)
		}
	}
	m.rows = rows
	if m.cursor >= m.rowCount() {
		m.cursor = 0
	}
}

func (m *Model) selectName(name string) {
	for i, it := range m.rows {
		if it.Name == name {
			m.cursor = i
			return
		}
	}
	m.cursor = 0
}

func (m *Model) PaneTitle() string {
	if m.edit != nil {
		if _, ok := m.edit.draft.(*settingsEdit); ok {
			return "Settings"
		}
	}
	return "Profile"
}

// Hints is the dialog footer. It changes while connecting, because esc and
// enter do nothing then and a footer that offers them would be a lie.
func (m *Model) Hints() string {
	if m.connecting != "" {
		return "connecting to " + shared.Sanitize(m.connecting) + "…"
	}
	if m.InSetup() {
		return m.setupHints()
	}
	if m.deleting != "" {
		return "y confirm  n/esc cancel"
	}
	if m.edit != nil {
		if m.edit.typing {
			return "type or paste  ctrl+u clear  enter apply  esc revert"
		}
		if m.edit.discardArmed {
			return "fix error or esc again to discard"
		}
		if m.edit.dirty {
			return "↑↓ move  enter/←→ edit  esc save & back"
		}
		return "↑↓ move  enter/←→ edit  esc back"
	}
	if m.filtering {
		return "type to filter  enter done  esc clear"
	}
	action, back := "switch", "cancel"
	if m.current == "" {
		action, back = "connect", "quit"
	}
	edit := ""
	if m.editor != nil && m.Selected() != "" {
		edit = "  e edit  d default  x delete"
	}
	if m.onNewRow() {
		action = "new"
	}
	if m.editor != nil {
		edit += "  g settings"
	}
	return "↑↓ move  enter " + action + edit + "  / filter  esc " + back
}

// BodyLines renders the dialog. The empty state is the important one: a reader
// with no config file gets the path to write and a file to write into it,
// rather than an empty box that looks like a broken program.
func (m *Model) BodyLines() []string {
	if m.InSetup() && m.connecting == "" {
		return m.clamp(m.setupLines())
	}
	if m.deleting != "" {
		return []string{m.theme.Warning.Render(fmt.Sprintf("delete profile %q?", shared.Sanitize(m.deleting)))}
	}
	if m.edit != nil && m.connecting == "" {
		return m.editLines()
	}
	var lines []string
	if m.current != "" {
		lines = append(lines, m.theme.Title.Render("switch profile")+m.theme.Muted.Render(" — current: ")+shared.Sanitize(m.current))
	} else {
		lines = append(lines, m.theme.Title.Render("choose a profile"))
	}
	if m.connecting != "" {
		lines = append(lines, "", "connecting to "+shared.Sanitize(m.connecting)+"…",
			m.theme.Dim.Render("a port-forward can take a few seconds"))
		return m.clamp(lines)
	}
	if m.filtering {
		lines = append(lines, "filter: "+shared.Sanitize(m.filter)+"_")
	} else if m.filter != "" {
		lines = append(lines, m.theme.Dim.Render("filter: "+shared.Sanitize(m.filter)))
	}
	if m.lastErr != "" {
		lines = append(lines, "", m.theme.Warning.Render("config: "+m.lastErr))
	}
	if len(m.items) == 0 {
		lines = append(lines, m.newRow()...)
		return m.clamp(append(lines, m.emptyLines()...))
	}
	typed := strings.TrimSpace(m.filter)
	if len(m.rows) == 0 && typed != "" {
		lines = append(lines, "", "no profile matches "+shared.Sanitize(typed))
	}
	// Each column is as wide as the longest value on screen, so two clusters
	// are compared by reading down a column rather than across a row.
	nameWidth, serverWidth := 0, 0
	for _, it := range m.rows {
		nameWidth = maxWidth(nameWidth, shared.Sanitize(it.Name))
		serverWidth = maxWidth(serverWidth, shared.Sanitize(it.Server))
	}
	for i, it := range m.rows {
		mark := "  "
		if it.Name == m.current {
			mark = "* "
		}
		row := mark + pad(shared.Sanitize(it.Name), nameWidth)
		if it.Server != "" || it.Namespace != "" {
			row += "  " + pad(shared.Sanitize(it.Server), serverWidth)
		}
		if it.Namespace != "" {
			row += "  ns=" + shared.Sanitize(it.Namespace)
		}
		row = strings.TrimRight(row, " ")
		if it.Name == m.defaultProfile {
			row += m.theme.Dim.Render("  (default)")
		}
		switch {
		case i == m.cursor:
			row = m.theme.SelectRow(row, m.width)
		case it.Name == m.current:
			row = m.theme.Accent.Render(row)
		}
		lines = append(lines, row)
	}
	lines = append(lines, m.newRow()...)
	if m.configPath != "" {
		lines = append(lines, "", m.theme.Dim.Render(shared.Sanitize(m.configPath)))
	}
	return m.clamp(lines)
}

// newRow is the "+ new profile" row, drawn when setup is available.
func (m *Model) newRow() []string {
	if m.setup == nil {
		return nil
	}
	row := "  + new profile"
	if m.onNewRow() {
		row = m.theme.SelectRow(row, m.width)
	} else {
		row = m.theme.Muted.Render(row)
	}
	return []string{"", row}
}

// emptyLines is what a reader with no profiles sees: where the file goes, what
// goes in it, and the one command that works without any of it.
func (m *Model) emptyLines() []string {
	path := m.configPath
	if path == "" {
		path = "~/.config/micko/config.yaml"
	}
	lines := []string{"", "no profiles configured", "", "write them to:", "  " + shared.Sanitize(path), "", "a file that connects:"}
	for _, l := range strings.Split(sampleConfig, "\n") {
		lines = append(lines, "  "+l)
	}
	return append(lines, "", m.theme.Dim.Render("micko --demo looks around without a cluster"))
}

// sampleConfig is the smallest config file that connects. It is duplicated
// from no other source on purpose: the picker must render the same keys the
// config loader requires, and a sample assembled from the loader's structs
// would print the optional keys too.
const sampleConfig = `currentProfile: dev
profiles:
  dev:
    server: https://argo.example.com
    namespace: argo
    tokenEnv: ARGO_TOKEN`

func (m *Model) clamp(lines []string) []string {
	if m.height > 0 {
		return shared.ClampLines(lines, m.height)
	}
	return lines
}

// pad widens s to width display cells. Padding is measured in cells rather
// than bytes, so a name with a wide rune in it does not push its row out of
// the column.
func pad(s string, width int) string {
	if w := ansi.StringWidth(s); w < width {
		return s + strings.Repeat(" ", width-w)
	}
	return s
}

func maxWidth(cur int, s string) int {
	if w := ansi.StringWidth(s); w > cur {
		return w
	}
	return cur
}
