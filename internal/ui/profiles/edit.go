package profiles

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/ficaa1/micko/internal/config"
	"github.com/ficaa1/micko/internal/ui/shared"
)

// Editor reads and updates named profiles in the picker's config file.
type Editor interface {
	LoadProfile(name string) (config.Profile, error)
	SaveProfile(oldName, newName string, p config.Profile) ([]Item, string, error)
	DeleteProfile(name string) ([]Item, string, error)
	SetDefaultProfile(name string) (string, error)
	LoadSettings() (config.GlobalSettings, []string, error)
	UpdateSettings(config.GlobalSettings) (SettingsSnapshot, error)
	Skins() []string
}

type EditedMsg struct{ OldProfile, Profile, Default string }

// ProfileCosmeticMsg reports an immediate cosmetic save (skin or redaction) on
// one profile so the live session can update without reconnecting.
type ProfileCosmeticMsg struct {
	Profile      string
	Skin         string
	RedactValues *bool
}

func (m *Model) SetEditor(e Editor) { m.editor = e }

type profileEdit struct {
	oldName, name string
	saved         config.Profile
	profile       config.Profile
	port          string
	namespaces    string
	insecure      string
	redact        string
	skins         []string
}

type draft interface {
	fields() []editField
	saveCosmetic(*Model) (tea.Msg, error)
	save(*Model) (tea.Msg, error)
}

type editForm struct {
	draft
	title          string
	standalone     bool
	dirty          bool
	discardArmed   bool
	cursor         int
	typing         bool
	input, warning string
}

type editField struct {
	label    string
	value    *string
	choices  []string
	cosmetic bool
}

func (m *Model) openEdit(name string) {
	p, err := m.editor.LoadProfile(name)
	if err != nil {
		m.SetError(err.Error())
		return
	}
	e := &profileEdit{
		oldName: name, name: name, saved: p, profile: p,
		namespaces: strings.Join(p.Namespaces, ", "),
		insecure:   strconv.FormatBool(p.InsecureSkipTLSVerify),
		skins:      append([]string{""}, m.editor.Skins()...),
	}
	if p.RemotePort != 0 {
		e.port = strconv.Itoa(p.RemotePort)
	}
	if p.RedactValues != nil {
		e.redact = strconv.FormatBool(*p.RedactValues)
	}
	m.edit = &editForm{draft: e, title: "edit profile — " + shared.Sanitize(name)}
}

func (e *profileEdit) fields() []editField {
	p := &e.profile
	fields := []editField{{label: "name", value: &e.name}, {label: "authMode", value: &p.AuthMode, choices: []string{"kube", "sso", "token", "server"}}}
	if p.AuthMode == "token" || p.AuthMode == "" {
		fields = append(fields, editField{label: "tokenEnv", value: &p.TokenEnv}, editField{label: "tokenFile", value: &p.TokenFile})
	} else if p.AuthMode == "sso" {
		fields = append(fields, editField{label: "fallbackKubeContext", value: &p.FallbackKubeContext})
	}
	return append(fields, []editField{
		{label: "webURL", value: &p.WebURL},
		{label: "server", value: &p.Server},
		{label: "namespace", value: &p.Namespace},
		{label: "namespaces", value: &e.namespaces},
		{label: "kubeContext", value: &p.KubeContext},
		{label: "service", value: &p.Service},
		{label: "serviceNamespace", value: &p.ServiceNamespace},
		{label: "remotePort", value: &e.port},
		{label: "caFile", value: &p.CAFile},
		{label: "insecureSkipTLSVerify", value: &e.insecure, choices: []string{"false", "true"}},
		{label: "skin", value: &p.Skin, choices: e.skins, cosmetic: true},
		{label: "redactValues", value: &e.redact, choices: []string{"", "true", "false"}, cosmetic: true},
		{label: "pipeCommand", value: &p.PipeCommand},
	}...)
}

func (f editField) display(global bool) string {
	if *f.value == "" {
		switch {
		case f.label == "authMode":
			return "token"
		case f.label == "fallbackKubeContext":
			return "(off)"
		case f.label == "currentProfile":
			return "(none)"
		case f.label == "refreshInterval":
			return "(default: 5s)"
		case f.label == "notifications.sound":
			return "(default: " + config.DefaultNotifySound + ")"
		case global && f.label == "skin":
			return "(default)"
		case f.choices != nil:
			return "(inherit)"
		}
	}
	return *f.value
}

func (m *Model) updateEdit(msg tea.Msg) tea.Cmd {
	e := m.edit
	fields := e.fields()
	f := fields[e.cursor]
	key, ok := msg.(tea.KeyPressMsg)
	action := key.String()
	if e.typing {
		switch action {
		case "esc":
			e.typing = false
		case "enter":
			e.apply(f, e.input)
		default:
			if editText(&e.input, msg) {
				e.warning, e.discardArmed = "", false
			}
		}
		return nil
	}
	if !ok {
		return nil
	}
	switch action {
	case "esc":
		if !e.dirty || e.discardArmed {
			m.closeEdit()
			return nil
		}
		result, err := e.save(m)
		if err != nil {
			e.warning = shared.Sanitize(err.Error())
			e.discardArmed = true
			return nil
		}
		m.closeEdit()
		m.lastErr = ""
		return func() tea.Msg { return result }
	case "up", "ctrl+p", "k":
		e.cursor = (e.cursor + len(fields) - 1) % len(fields)
	case "down", "ctrl+n", "j":
		e.cursor = (e.cursor + 1) % len(fields)
	case "enter", "space", "left", "right":
		if f.label == "fallbackKubeContext" {
			return m.pickFallback(*f.value)
		}
		if f.choices == nil {
			if action == "enter" {
				e.typing, e.input = true, *f.value
			}
			break
		}
		current := *f.value
		if f.label == "authMode" && current == "" {
			current = "token"
		}
		delta := 1
		if action == "left" {
			delta = -1
		}
		i := slices.Index(f.choices, current)
		next := f.choices[(i+delta+len(f.choices))%len(f.choices)]
		if next == *f.value {
			break
		}
		*f.value = next
		e.warning, e.discardArmed = "", false
		if f.cosmetic {
			result, err := e.saveCosmetic(m)
			if err != nil {
				e.warning = shared.Sanitize(err.Error())
				return nil
			}
			return func() tea.Msg { return result }
		}
		e.dirty = true
		if p, ok := e.draft.(*profileEdit); ok && f.label == "authMode" && *f.value != "token" {
			p.profile.TokenEnv, p.profile.TokenFile = "", ""
		}
	}
	return nil
}

func (e *editForm) apply(f editField, value string) {
	if value != *f.value {
		*f.value = value
		e.dirty = true
	}
	e.typing, e.warning, e.discardArmed = false, "", false
}

func (m *Model) closeEdit() {
	if m.edit.standalone {
		m.Close()
	} else {
		m.edit = nil
	}
}

func (e *profileEdit) redactPtr() *bool {
	if e.redact == "" {
		return nil
	}
	v := e.redact == "true"
	return &v
}

func (e *profileEdit) saveCosmetic(m *Model) (tea.Msg, error) {
	p := e.saved
	p.Skin = e.profile.Skin
	p.RedactValues = e.redactPtr()
	items, current, err := m.editor.SaveProfile(e.oldName, e.oldName, p)
	if err != nil {
		return nil, err
	}
	e.saved = p
	m.SetDefault(current)
	m.SetItems(items, m.configPath)
	m.selectName(e.oldName)
	return ProfileCosmeticMsg{Profile: e.oldName, Skin: p.Skin, RedactValues: p.RedactValues}, nil
}

func (e *profileEdit) save(m *Model) (tea.Msg, error) {
	p := e.profile
	if p.AuthMode != "sso" {
		p.FallbackKubeContext = ""
	}
	p.RemotePort = 0
	if port := strings.TrimSpace(e.port); port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 {
			return nil, fmt.Errorf("remotePort must be empty or an integer from 1 to 65535")
		}
		p.RemotePort = n
	}
	p.Namespaces = nil
	for part := range strings.SplitSeq(e.namespaces, ",") {
		if ns := strings.TrimSpace(part); ns != "" && !slices.Contains(p.Namespaces, ns) {
			p.Namespaces = append(p.Namespaces, ns)
		}
	}
	p.InsecureSkipTLSVerify = e.insecure == "true"
	p.RedactValues = e.redactPtr()
	items, current, err := m.editor.SaveProfile(e.oldName, e.name, p)
	if err != nil {
		return nil, err
	}
	e.saved = p
	m.SetDefault(current)
	if e.name != e.oldName {
		m.filter = ""
	}
	m.SetItems(items, m.configPath)
	m.selectName(e.name)
	return EditedMsg{OldProfile: e.oldName, Profile: e.name, Default: current}, nil
}

func (m *Model) editLines() []string {
	e, th := m.edit, m.theme
	lines := []string{th.Title.Render(e.title)}
	if e.warning != "" {
		for line := range strings.SplitSeq(shared.Wrap(e.warning, m.width), "\n") {
			if m.height > 0 && len(lines) >= m.height-1 {
				break
			}
			lines = append(lines, th.Warning.Render(line))
		}
	}
	fields := e.fields()
	count := len(fields)
	if m.height > 0 {
		count = min(count, max(1, m.height-len(lines)))
	}
	first := min(max(0, e.cursor-count/2), len(fields)-count)
	width := 22
	for _, f := range fields {
		width = max(width, len(f.label)+2)
	}
	_, global := e.draft.(*settingsEdit)
	for i, f := range fields[first : first+count] {
		label := fmt.Sprintf("%-*s", width, f.label)
		value := f.display(global)
		selected := first+i == e.cursor
		if selected && e.typing {
			value = e.input + "_"
		}
		value = strings.ReplaceAll(shared.Sanitize(value), "\n", "↵")
		if selected && e.typing && m.width > len(label) {
			value = ansi.TruncateLeft(value, max(0, ansi.StringWidth(value)-(m.width-len(label))), "")
		}
		row := th.Muted.Render(label) + value
		if selected {
			row = th.SelectRow(label+value, m.width)
		}
		lines = append(lines, row)
	}
	return m.clamp(lines)
}
