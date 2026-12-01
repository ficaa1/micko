package actions

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/ficaa1/micko/internal/core"
	"github.com/ficaa1/micko/internal/ui/shared"
)

const maxTypedNameLength = 256

// State is the explicit UI lifecycle for a guarded action.
type State uint8

const (
	StateIdle State = iota
	StateUnavailable
	StateMenu
	StateConfirm
	StateTypedName
	StateSubmitting
	StateOutcome
	// StateFinal is delete's second confirmation. It follows StateConfirm
	// and only a capital D leaves it towards a request; every other key
	// cancels.
	StateFinal
	// StateEditParam edits one parameter of a resubmit. It returns to
	// StateConfirm and never sends anything itself.
	StateEditParam
)

// maxParamLength bounds a typed parameter value. Values hold JSON lists and
// commit SHAs, so the bound is wider than a workflow name's.
const maxParamLength = 4096

// ActionIntentMsg is the output of a single-workflow action. The root
// application owns transport and must decide how to execute it.
type ActionIntentMsg struct{ Request core.ActionRequest }

// BulkIntentMsg is the output of a confirmed bulk action: one request per
// target the action applies to, in the order they are to be sent. The root
// sends them one at a time and never resends one.
type BulkIntentMsg struct{ Requests []core.ActionRequest }

// BulkItem is one target's result in a bulk action. Reason says why a
// refused or unknown target ended where it did; it is rendered sanitized.
type BulkItem struct {
	Result core.ActionResult
	Reason string
}

// Model is a child Tea model for safe workflow actions. It has no API client
// and never starts a goroutine.
//
// It acts on one workflow, or, after SetTargets with more than one, on a
// set of marked workflows. Every rule of the single path holds per target
// in the bulk path: explicit confirmation, one request per workflow, and
// an outcome that says what is known and nothing more.
type Model struct {
	resource                     *core.ResourceState
	destination                  string
	resourceIntent               *core.ResourceActionRequest
	ref                          core.Ref
	allowActions, readOnly, demo bool
	state                        State
	action                       core.Action
	typedName                    string
	intent                       *core.ActionRequest
	outcome                      *core.ActionResult
	reason                       string
	server, profile, phase       string
	width, height                int
	// theme styles the pane. The zero theme draws plain text; every state
	// is carried by its words, so the styling only repeats them.
	theme shared.Theme

	// targets is what the action reaches: the marked workflows, or the one
	// workflow a single action was opened on. Empty means the caller gave
	// only a Ref, and nothing is known about its phase.
	targets []core.Summary
	// bulk is set when more than one workflow is targeted.
	bulk bool
	// applies is the subset of targets the chosen action applies to, in
	// target order. It is what the confirmation lists and what is sent.
	applies []core.Summary
	// bulkIntent is the one-shot bulk request list, emitted by Update.
	bulkIntent []core.ActionRequest
	// sent counts the bulk requests the root has finished.
	sent int
	// stopRequested asks the root to send nothing after the request in
	// flight. It never cancels that request: it is already on the wire.
	stopRequested bool
	// items is the bulk outcome, one per applicable target.
	items []BulkItem

	// params are the arguments a single resubmit can override, in spec
	// order; paramsKnown separates "none" from "not loaded". edits holds the
	// overriding values by index, and only they are sent.
	params      []core.Argument
	paramsKnown bool
	hideValues  bool
	edits       map[int]string
	cursor      int
	menuCursor  int
	// menuTop is the first menu row drawn when the pane is too short for all.
	menuTop int
	// rows is the pane's body height; zero means unknown and a negative
	// count means the terminal has no room for the pane at all.
	rows     int
	editBuf  string
	memoized bool
}

var _ tea.Model = (*Model)(nil)

// New creates an action model. flags are allowActions, readOnly, demo;
// missing flags retain their safe false values.
func New(ref core.Ref, flags ...bool) *Model {
	m := &Model{ref: ref}
	if len(flags) > 0 {
		m.allowActions = flags[0]
	}
	if len(flags) > 1 {
		m.readOnly = flags[1]
	}
	if len(flags) > 2 {
		m.demo = flags[2]
	}
	return m
}

func (m *Model) Init() tea.Cmd { return nil }
func (m *Model) State() State  { return m.state }
func (m *Model) Ref() core.Ref { return m.ref }

// SetTargets records the workflows the action reaches, with the state the
// menu's availability is judged from. One target is a single action on that
// workflow; more than one is a bulk action.
func (m *Model) SetTargets(targets []core.Summary) {
	m.targets = append([]core.Summary(nil), targets...)
	m.bulk = len(m.targets) > 1
	if len(m.targets) == 1 {
		m.ref = m.targets[0].Ref
	}
}

// SetParameters records the workflow's arguments for a resubmit to
// override. hidden shows the current values as redacted.
func (m *Model) SetParameters(args []core.Argument, hidden bool) {
	m.params = append([]core.Argument(nil), args...)
	m.paramsKnown = true
	m.hideValues = hidden
}

// editsParams reports whether the confirmation offers parameter edits.
func (m *Model) editsParams() bool {
	return (m.action == core.ActionResubmit || m.action == core.ActionSubmit) && !m.bulk
}

// overrides returns the edited parameters as Argo's name=value pairs.
func (m *Model) overrides() []string {
	var out []string
	for i, p := range m.params {
		if v, ok := m.edits[i]; ok {
			out = append(out, p.Name+"="+v)
		}
	}
	return out
}

// Bulk reports whether the action reaches more than one workflow.
func (m *Model) Bulk() bool { return m.bulk }

// Targets returns the workflows the action reaches.
func (m *Model) Targets() []core.Summary { return append([]core.Summary(nil), m.targets...) }

// Action is the chosen action, empty before one is chosen.
func (m *Model) Action() core.Action { return m.action }

// Availability is one menu entry: an action and the number of targets it
// applies to.
type Availability struct {
	Action  core.Action
	Applies int
}

// Available lists the actions that apply to at least one target, in menu
// order. With no known target state every action is listed: the phase is
// unknown, and hiding a verb on a guess would make it unreachable.
func (m *Model) Available() []Availability {
	var out []Availability
	for _, a := range m.menuActions() {
		if n := len(m.applicable(a)); n > 0 {
			out = append(out, Availability{Action: a, Applies: n})
		}
	}
	return out
}

// Unavailable lists the actions that apply to no target, in menu order.
func (m *Model) Unavailable() []core.Action {
	var out []core.Action
	for _, a := range m.menuActions() {
		if len(m.applicable(a)) == 0 {
			out = append(out, a)
		}
	}
	return out
}

// applicable returns the targets action applies to.
func (m *Model) applicable(action core.Action) []core.Summary {
	if m.resource != nil {
		valid := action == core.ActionSubmit || (m.resource.Kind == core.KindCronWorkflow && ((action == core.ActionSuspend && !m.resource.Suspended) || (action == core.ActionResume && m.resource.Suspended)))
		if valid {
			return []core.Summary{{Ref: m.ref}}
		}
		return nil
	}
	if len(m.targets) == 0 {
		return []core.Summary{{Ref: m.ref, Phase: m.phase}}
	}
	var out []core.Summary
	for _, t := range m.targets {
		if action.AppliesTo(t) {
			out = append(out, t)
		}
	}
	return out
}

// Open begins the consequence-aware confirmation flow. A single terminate
// requires the typed-name gate and a bulk terminate the typed-count gate;
// delete requires an explicit yes and then its final screen; every other
// action requires an explicit yes.
func (m *Model) Open(action core.Action) {
	m.action = action
	m.outcome = nil
	m.typedName = ""
	m.edits, m.cursor, m.editBuf, m.memoized = nil, 0, "", false
	if !m.allowActions || m.readOnly || m.demo {
		m.state = StateUnavailable
		if !m.allowActions {
			m.reason = "actions disabled"
		}
		if m.readOnly {
			m.reason = "read-only mode: actions unavailable"
		}
		if m.demo {
			m.reason = "demo mode: actions unavailable"
		}
		return
	}
	if m.bulk {
		m.applies = m.applicable(action)
	} else {
		m.applies = nil
	}
	if action == core.ActionTerminate {
		m.state = StateTypedName
	} else {
		m.state = StateConfirm
	}
}

// OpenUnavailable shows the action pane in its blocked state with an explicit
// reason. A key that silently does nothing reads as a broken key, and the
// operator needs to know the data is stale rather than the action unsupported.
func (m *Model) OpenUnavailable(reason string) {
	m.action = ""
	m.outcome = nil
	m.typedName = ""
	m.state = StateUnavailable
	m.reason = reason
}

// Close returns the pane to idle from any reporting state. The root calls it
// when it has taken the outcome over: a pane that only closes on a key press
// leaves the reader one press away from the workflow they just changed.
func (m *Model) Close() {
	m.state = StateIdle
	m.typedName = ""
}

// OutcomeLine is the one-line report of the finished action, for the footer
// of the route the root returns to. Empty when there is no outcome yet.
func (m *Model) OutcomeLine() string {
	if m.bulk && m.items != nil {
		return strings.ToLower(string(m.action)) + ": " + m.bulkTotals()
	}
	if m.outcome == nil {
		return ""
	}
	verb := strings.ToLower(string(m.outcome.Action))
	switch m.outcome.Outcome {
	case core.ActionConfirmed:
		s := verb + " confirmed"
		if wf := m.outcome.Workflow; wf != nil && wf.Summary.Phase != "" {
			s += " — phase " + shared.Sanitize(wf.Summary.Phase)
		}
		if ref := m.outcome.Affected; ref != nil && ref.Name != "" && ref.Name != m.ref.Name {
			s += " — new workflow " + shared.Sanitize(ref.Name)
		}
		return s
	case core.ActionAccepted:
		s := verb + " accepted — the server applied it, it has not finished"
		if wf := m.outcome.Workflow; wf != nil && wf.Summary.Phase != "" {
			s += " (phase " + shared.Sanitize(wf.Summary.Phase) + ")"
		}
		return s
	case core.ActionRefused:
		return verb + " refused — nothing was sent"
	default:
		return verb + " outcome unknown"
	}
}

func (m *Model) Cancel() {
	if m.state == StateMenu || m.state == StateConfirm || m.state == StateTypedName || m.state == StateFinal || m.state == StateEditParam {
		m.state = StateIdle
		m.typedName = ""
	}
}

// OpenMenu presents the actions that apply to the targets.
func (m *Model) OpenMenu() {
	if !m.allowActions || m.readOnly || m.demo {
		m.Open(core.ActionResume)
		return
	}
	m.state = StateMenu
	m.menuCursor, m.menuTop = 0, 0
	m.reason = ""
}

// Confirm passes the yes step. For delete it leads to the final screen
// instead of sending anything.
func (m *Model) Confirm() bool {
	if m.state != StateConfirm {
		return false
	}
	if m.action == core.ActionDelete {
		m.state = StateFinal
		return false
	}
	return m.submitConfirmed("")
}

// ConfirmFinal passes delete's final screen. It is the only way a delete
// request is ever built.
func (m *Model) ConfirmFinal() bool {
	if m.state != StateFinal || m.action != core.ActionDelete {
		return false
	}
	return m.submitConfirmed("")
}

func (m *Model) SetContext(server, profile, phase string) {
	m.server, m.profile, m.phase = server, profile, phase
}

// typedGate is what the terminate gate expects to be typed: the workflow's
// name when it reaches one workflow, the number of workflows otherwise.
func (m *Model) typedGate() string {
	if m.bulk {
		if len(m.applies) == 1 {
			return m.applies[0].Ref.Name
		}
		return strconv.Itoa(len(m.applies))
	}
	return m.ref.Name
}

func (m *Model) Submit() bool {
	if m.state != StateTypedName || m.typedName != m.typedGate() {
		return false
	}
	return m.submitConfirmed(m.typedName)
}

func (m *Model) submitConfirmed(typed string) bool {
	if m.state == StateSubmitting || m.intent != nil || m.bulkIntent != nil {
		return false
	}
	if m.resource != nil {
		req := core.ResourceActionRequest{Resource: *m.resource, Namespace: m.destination, Action: m.action, Parameters: m.overrides(), Confirmation: core.Confirmation{Confirmed: true}}
		if err := req.ValidateParameters(*m.resource); err != nil {
			m.reason = err.Error()
			return false
		}
		m.resourceIntent = &req
		m.state = StateSubmitting
		return true
	}
	final := m.action == core.ActionDelete
	if m.bulk {
		if len(m.applies) == 0 {
			return false
		}
		reqs := make([]core.ActionRequest, 0, len(m.applies))
		for _, t := range m.applies {
			c := core.Confirmation{Confirmed: true, Final: final}
			if m.action == core.ActionTerminate {
				if len(m.applies) == 1 {
					c.TypedName = typed
				} else {
					c.BulkSize, c.TypedCount = len(m.applies), typed
				}
			}
			reqs = append(reqs, core.ActionRequest{Ref: t.Ref, Action: m.action, Confirmation: c})
		}
		m.bulkIntent = reqs
		m.sent = 0
		m.stopRequested = false
		m.items = nil
		m.state = StateSubmitting
		return true
	}
	req := core.ActionRequest{Ref: m.ref, Action: m.action, Confirmation: core.Confirmation{Confirmed: true, TypedName: typed, Final: final}}
	if m.editsParams() {
		req.Parameters, req.Memoized = m.overrides(), m.memoized
	}
	m.intent = &req
	m.state = StateSubmitting
	return true
}

// SetOutcome is called by the root after it has performed read-back. Unknown
// is intentionally rendered as possibly applied; it is never success.
func (m *Model) SetOutcome(result core.ActionResult) {
	if m.state != StateSubmitting {
		return
	}
	m.outcome = &result
	m.state = StateOutcome
}

// SetBulkProgress records how many bulk requests have finished.
func (m *Model) SetBulkProgress(done int) {
	if m.state == StateSubmitting {
		m.sent = done
	}
}

// StopRequested reports whether the reader asked to send nothing more.
func (m *Model) StopRequested() bool { return m.stopRequested }

// SetBulkOutcome records the per-target results of a finished bulk action.
func (m *Model) SetBulkOutcome(items []BulkItem) {
	if m.state != StateSubmitting || !m.bulk {
		return
	}
	m.items = append([]BulkItem{}, items...)
	m.state = StateOutcome
}

// Hints are the key hints for the footer while the pane is open.
func (m *Model) Hints() string {
	ak := shared.Keys.Actions
	gk := shared.Keys.Global
	nk := shared.Keys.Nav
	if !m.fits() {
		return "terminal too small  esc cancel"
	}
	switch m.state {
	case StateMenu:
		return shared.FooterHints(
			nk.Up.WithDesc("choose").WithFooter(true),
			ak.Select,
			gk.Back.WithDesc("cancel"),
		)
	case StateConfirm:
		if m.resource != nil {
			return shared.FooterHints(
				ak.Confirm,
				nk.Up.WithDesc("choose").WithFooter(true),
				ak.EditParam,
				ak.Cancel,
			)
		}
		return shared.FooterHints(
			ak.Confirm,
			nk.Up.WithDesc("choose").WithFooter(m.editsParams() && len(m.params) > 0),
			ak.EditParam.WithFooter(m.editsParams() && len(m.params) > 0),
			ak.Memoized.WithFooter(m.editsParams()),
			ak.Cancel,
		)
	case StateEditParam:
		return "type the value  enter keep  esc discard"
	case StateTypedName:
		return "type to confirm  enter submit  esc cancel"
	case StateFinal:
		return shared.FooterHints(ak.DeleteFinal) + "  any other key cancels"
	case StateSubmitting:
		if m.bulk {
			return "esc stop after the request in flight"
		}
		return "waiting for the server"
	default:
		return "enter/esc close"
	}
}

func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if key, ok := msg.(tea.KeyPressMsg); ok && (m.fits() || shared.Keys.Global.Back.Matches(key.String()) || shared.Keys.Actions.Cancel.Matches(key.String())) {
		switch m.state {
		case StateMenu:
			m.updateMenu(key)
		case StateTypedName:
			m.updateTypedName(key)
		case StateFinal:
			m.updateFinal(key)
		case StateEditParam:
			m.updateEditParam(key)
		default:
			m.updateNonInput(key)
		}
	}
	switch msg := msg.(type) {
	case tea.PasteMsg:
		if m.state == StateEditParam {
			m.editBuf = appendLimited(m.editBuf, msg.Content, maxParamLength)
		}
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
	}
	if m.state == StateSubmitting && m.resourceIntent != nil {
		req := *m.resourceIntent
		m.resourceIntent = nil
		return m, func() tea.Msg { return ResourceIntentMsg{Request: req} }
	}
	if m.state == StateSubmitting && m.intent != nil {
		req := *m.intent
		m.intent = nil // one-shot command; state remains submitting to suppress duplicates
		return m, func() tea.Msg { return ActionIntentMsg{Request: req} }
	}
	if m.state == StateSubmitting && m.bulkIntent != nil {
		reqs := m.bulkIntent
		m.bulkIntent = nil // one-shot, like the single intent
		return m, func() tea.Msg { return BulkIntentMsg{Requests: reqs} }
	}
	return m, nil
}

// updateMenu handles navigation and quick-key selection in the actions menu.
// Keys are compared case-sensitively so r (resume) and R (retry) stay distinct.
func (m *Model) updateMenu(key tea.KeyPressMsg) {
	k := key.String()
	if shared.Keys.Global.Back.Matches(k) {
		m.Cancel()
		return
	}
	avail := m.Available()
	if len(avail) == 0 {
		return
	}
	switch {
	case shared.Keys.Nav.Up.Matches(k):
		if m.menuCursor > 0 {
			m.menuCursor--
		}
	case shared.Keys.Nav.Down.Matches(k):
		if m.menuCursor < len(avail)-1 {
			m.menuCursor++
		}
	case shared.Keys.Actions.Select.Matches(k):
		m.Open(avail[m.clampedMenuCursor(len(avail))].Action)
	default:
		for _, a := range avail {
			if menuBinding(a.Action).Matches(k) {
				m.Open(a.Action)
				return
			}
		}
	}
}

func (m *Model) clampedMenuCursor(n int) int {
	if n <= 0 || m.menuCursor < 0 {
		return 0
	}
	if m.menuCursor >= n {
		return n - 1
	}
	return m.menuCursor
}

// updateFinal handles delete's final screen: capital D confirms and every
// other key cancels. The key is compared as reported, never lowercased,
// because lowercasing it is exactly what would let the d that opened the
// delete finish it.
func (m *Model) updateFinal(key tea.KeyPressMsg) {
	if shared.Keys.Actions.DeleteFinal.Matches(key.String()) {
		m.ConfirmFinal()
		return
	}
	m.Cancel()
}

func (m *Model) updateTypedName(key tea.KeyPressMsg) {
	switch key.Code {
	case tea.KeyEscape:
		m.Cancel()
	case tea.KeyBackspace:
		if m.typedName != "" {
			r := []rune(m.typedName)
			m.typedName = string(r[:len(r)-1])
		}
	case tea.KeyEnter:
		m.Submit()
	default:
		m.typedName = appendInput(m.typedName, key.Text)
	}
}

// updateEditParam handles the value input. Enter keeps the value; the
// current value, or nothing typed over a hidden one, is no override. Esc
// leaves the parameter as it was.
func (m *Model) updateEditParam(key tea.KeyPressMsg) {
	if clearsField(key) {
		m.editBuf = ""
		return
	}
	switch key.Code {
	case tea.KeyEscape:
		m.state = StateConfirm
	case tea.KeyBackspace:
		if m.editBuf != "" {
			r := []rune(m.editBuf)
			m.editBuf = string(r[:len(r)-1])
		}
	case tea.KeyEnter:
		required := m.resource != nil && m.params[m.cursor].Required()
		if !required && (m.editBuf == m.params[m.cursor].Value || (m.hideValues && m.editBuf == "")) {
			delete(m.edits, m.cursor)
		} else {
			if m.edits == nil {
				m.edits = map[int]string{}
			}
			m.edits[m.cursor] = m.editBuf
		}
		m.state = StateConfirm
	default:
		m.editBuf = appendLimited(m.editBuf, key.Text, maxParamLength)
	}
}

// clearsField reports whether key empties a text field: ctrl or cmd with
// backspace, which a terminal without key reporting sends as ctrl+h or ctrl+u.
func clearsField(key tea.KeyPressMsg) bool {
	if key.Code == tea.KeyBackspace && key.Mod&(tea.ModCtrl|tea.ModSuper) != 0 {
		return true
	}
	switch key.String() {
	case "ctrl+h", "ctrl+u":
		return true
	}
	return false
}

// updateParamKeys handles the resubmit confirmation's parameter keys and
// reports whether key was one of them.
func (m *Model) updateParamKeys(k string) bool {
	if m.state != StateConfirm || !m.editsParams() {
		return false
	}
	switch {
	case shared.Keys.Nav.Up.Matches(k):
		if m.cursor > 0 {
			m.cursor--
		}
	case shared.Keys.Nav.Down.Matches(k):
		if m.cursor < len(m.params)-1 {
			m.cursor++
		}
	case shared.Keys.Actions.EditParam.Matches(k):
		if len(m.params) == 0 {
			return true
		}
		m.editBuf = m.paramValue(m.cursor)
		m.state = StateEditParam
	case shared.Keys.Actions.Memoized.Matches(k):
		if m.resource != nil {
			return true
		}
		m.memoized = !m.memoized
	default:
		return false
	}
	return true
}

// paramValue is the value parameter i is sent with, or the start of its
// edit. A hidden value starts empty, so editing never reveals it.
func (m *Model) paramValue(i int) string {
	if v, ok := m.edits[i]; ok {
		return v
	}
	if m.hideValues {
		return ""
	}
	return m.params[i].Value
}

func (m *Model) updateNonInput(key tea.KeyPressMsg) {
	k := strings.ToLower(key.String())
	if m.updateParamKeys(k) {
		return
	}
	switch {
	case shared.Keys.Global.Back.Matches(k):
		switch m.state {
		case StateOutcome, StateUnavailable:
			m.state = StateIdle
		case StateSubmitting:
			if m.bulk {
				m.stopRequested = true
			}
		default:
			m.Cancel()
		}
	case shared.Keys.Actions.Select.Matches(k):
		if m.state == StateOutcome || m.state == StateUnavailable || m.state == StateConfirm {
			m.state = StateIdle
		}
	case shared.Keys.Actions.Cancel.Matches(k):
		if m.state == StateConfirm {
			m.Cancel()
		}
	case shared.Keys.Actions.Confirm.Matches(k):
		if m.state == StateConfirm {
			m.Confirm()
		}
	}
}

// menuBinding returns the keybinding for action in the actions menu.
func menuBinding(action core.Action) shared.Binding {
	ak := shared.Keys.Actions
	switch action {
	case core.ActionResume:
		return ak.Resume
	case core.ActionSuspend:
		return ak.Suspend
	case core.ActionRetry:
		return ak.Retry
	case core.ActionResubmit:
		return ak.Resubmit
	case core.ActionStop:
		return ak.Stop
	case core.ActionTerminate:
		return ak.Terminate
	case core.ActionDelete:
		return ak.Delete
	case core.ActionSubmit:
		return ak.Submit
	default:
		return shared.Binding{}
	}
}

// menuKey is the display letter for action.
func menuKey(action core.Action) string {
	if k := menuBinding(action).Primary(); k != "" {
		return k
	}
	return "?"
}

func appendInput(current, input string) string {
	return appendLimited(current, input, maxTypedNameLength)
}

// appendLimited appends input's printable runes to current, up to limit runes.
func appendLimited(current, input string, limit int) string {
	runes := []rune(current)
	for _, r := range input {
		if unicode.IsControl(r) || len(runes) >= limit {
			continue
		}
		runes = append(runes, r)
	}
	return string(runes)
}

func (m *Model) View() tea.View {
	if m.resource != nil {
		return tea.NewView(renderResource(m))
	}
	return tea.NewView(render(m))
}

// SetTheme replaces the style set the pane is drawn in.
func (m *Model) SetTheme(t shared.Theme) { m.theme = t }

// SetRows sets the pane's visible body rows, which bound the menu. Below
// zero, nothing of the pane is visible.
func (m *Model) SetRows(n int) { m.rows = n }

// fits reports whether the pane shows what a key would act on, unclipped:
// a menu its selected row, a confirmation the target's name and the line
// naming the action. When it does not, only the cancel keys are taken.
// Outcomes and refusals act on nothing, so they always fit.
func (m *Model) fits() bool {
	switch m.state {
	case StateMenu, StateConfirm, StateEditParam, StateTypedName, StateFinal:
	default:
		return true
	}
	if m.rows < 0 {
		return false
	}
	lines := strings.Split(ansi.Strip(m.View().Content), "\n")
	for _, n := range m.namingLines(lines) {
		if n.index < 0 || (m.rows > 0 && n.index >= m.rows) {
			return false
		}
		// The border and its padding take four columns.
		if m.width > 0 && n.width > m.width-4 {
			return false
		}
	}
	return true
}

// namingLine is a pane line that must be seen, by index (-1 when missing),
// and the columns of it that must be seen.
type namingLine struct{ index, width int }

// namingLines are the pane lines that say what a key would act on.
func (m *Model) namingLines(lines []string) []namingLine {
	whole := func(p string) namingLine {
		for i, l := range lines {
			if strings.HasPrefix(l, p) {
				return namingLine{i, ansi.StringWidth(l)}
			}
		}
		return namingLine{-1, 0}
	}
	// A target line ends in its UID; the namespace and name are what must show.
	name := func() namingLine {
		n := whole("target:")
		n.width = min(n.width, ansi.StringWidth("target: "+shared.Sanitize(m.ref.Namespace)+"/"+shared.Sanitize(m.ref.Name)))
		return n
	}
	switch {
	case m.state == StateMenu:
		return []namingLine{whole("> [")}
	case m.resource != nil:
		// Kind, target, server and profile, then the line saying what happens.
		n := namingLine{-1, 0}
		if len(lines) > 4 {
			n = namingLine{4, ansi.StringWidth(lines[4])}
		}
		return []namingLine{name(), n}
	case m.bulk:
		return []namingLine{whole("targets:"), whole("action:")}
	default:
		return []namingLine{name(), whole("action:")}
	}
}

func actionLabel(a core.Action) string { return strings.ToUpper(string(a)) }
func target(ref core.Ref) string {
	return fmt.Sprintf("%s/%s (UID: %s)", shared.Sanitize(ref.Namespace), shared.Sanitize(ref.Name), shared.Sanitize(ref.UID))
}
