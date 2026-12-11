package profiles

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/ficaa1/micko/internal/config"
)

// SettingsSnapshot carries the saved defaults with command-line overrides applied.
type SettingsSnapshot struct {
	CurrentProfile, Skin  string
	Interval              time.Duration
	Mascot                config.Mascot
	MascotOverridden      bool
	Journal, RedactValues bool
	Notify                config.Notify
	// Cosmetic marks an immediate in-place auto-save (skin, mascot, redaction).
	Cosmetic bool
}

type settingsEdit struct {
	saved                               config.GlobalSettings
	settings                            config.GlobalSettings
	names, skins                        []string
	journal, redact, suspended, watched string
	channels                            [4]string
}

var channels = [...]config.NotifyVia{config.NotifyDesktop, config.NotifySound, config.NotifyBell, config.NotifyTerminal}

func (m *Model) OpenSettings() error {
	if m.editor == nil || m.configPath == "" {
		return fmt.Errorf("this session has no config file to edit")
	}
	s, names, err := m.editor.LoadSettings()
	if err != nil {
		return err
	}
	e := &settingsEdit{
		saved:     s,
		settings:  s,
		names:     append([]string{""}, names...),
		skins:     append([]string{""}, m.editor.Skins()...),
		journal:   strconv.FormatBool(s.Journal == nil || *s.Journal),
		redact:    strconv.FormatBool(s.RedactValues),
		suspended: strconv.FormatBool(s.NotifySuspended),
		watched:   strconv.FormatBool(s.NotifyWatched == nil || *s.NotifyWatched),
	}
	if spot, err := config.ParseMascot(s.Mascot); err == nil {
		e.settings.Mascot = string(spot)
	}
	if e.settings.Mascot == "" {
		e.settings.Mascot = "off"
	}
	via := s.NotifyVia
	if via == nil {
		via = config.DefaultNotify().Via
	}
	for i, channel := range channels {
		e.channels[i] = strconv.FormatBool(slices.ContainsFunc(via, func(v config.NotifyVia) bool {
			return strings.EqualFold(strings.TrimSpace(string(v)), string(channel))
		}))
	}
	m.edit = &editForm{draft: e, title: "global settings", standalone: !m.open}
	m.open = true
	return nil
}

func (e *settingsEdit) fields() []editField {
	s := &e.settings
	toggle := []string{"false", "true"}
	fields := []editField{
		{label: "currentProfile", value: &s.CurrentProfile, choices: e.names},
		{label: "refreshInterval", value: &s.RefreshInterval},
		{label: "skin", value: &s.Skin, choices: e.skins, cosmetic: true},
		{label: "mascot", value: &s.Mascot, choices: []string{"off", "perch", "floor"}, cosmetic: true},
		{label: "journal", value: &e.journal, choices: toggle},
		{label: "redactValues", value: &e.redact, choices: toggle, cosmetic: true},
		{label: "notifications.suspended", value: &e.suspended, choices: toggle},
		{label: "notifications.watched", value: &e.watched, choices: toggle},
	}
	for i, channel := range channels {
		fields = append(fields, editField{label: "notifications.via." + string(channel), value: &e.channels[i], choices: toggle})
	}
	return append(fields, editField{label: "notifications.sound", value: &s.NotifySound}, editField{label: "notifications.activate", value: &s.NotifyActivate})
}

func (e *settingsEdit) saveCosmetic(m *Model) (tea.Msg, error) {
	s := e.saved
	s.Skin = e.settings.Skin
	s.Mascot = e.settings.Mascot
	if s.Mascot == "off" {
		s.Mascot = ""
	}
	s.RedactValues = e.redact == "true"
	snapshot, err := m.editor.UpdateSettings(s)
	if err != nil {
		return nil, err
	}
	e.saved = s
	snapshot.Cosmetic = true
	return snapshot, nil
}

func (e *settingsEdit) save(m *Model) (tea.Msg, error) {
	s := e.settings
	if s.Mascot == "off" {
		s.Mascot = ""
	}
	journal, watched := e.journal == "true", e.watched == "true"
	s.Journal, s.NotifyWatched = &journal, &watched
	s.RedactValues, s.NotifySuspended = e.redact == "true", e.suspended == "true"
	s.NotifyVia = []config.NotifyVia{}
	for i, channel := range channels {
		if e.channels[i] == "true" {
			s.NotifyVia = append(s.NotifyVia, channel)
		}
	}
	if e.settings.NotifyVia == nil && slices.Equal(s.NotifyVia, config.DefaultNotify().Via) {
		s.NotifyVia = nil
	}
	snapshot, err := m.editor.UpdateSettings(s)
	if err != nil {
		return nil, err
	}
	e.saved = s
	m.SetDefault(snapshot.CurrentProfile)
	return snapshot, nil
}
