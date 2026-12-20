package app

import (
	"errors"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/ficaa1/micko/internal/core"
	"github.com/ficaa1/micko/internal/ui/shared"
)

const ssoLoginHint = " — press Ctrl+L or run :login to sign in with SSO"

func (m *Root) startLogin() tea.Cmd {
	if m.conn == nil || m.conn.SSO == nil {
		m.flash = "this profile has no SSO webURL; press P then e to edit it"
		return nil
	}
	m.loginInput = &shared.SecretInput{}
	m.flash = ""
	m.openLoginURL()
	return nil
}

func (m *Root) openLoginURL() {
	m.loginWarning = ""
	if err := m.openBrowser(m.conn.SSO.LoginURL); err != nil {
		m.loginWarning = "Could not open a browser. Open the URL manually."
	}
}

func (m *Root) updateLogin(msg tea.Msg) tea.Cmd {
	m.flash = ""
	if key, ok := msg.(tea.KeyPressMsg); ok {
		switch key.String() {
		case "ctrl+o":
			m.openLoginURL()
			return nil
		case "ctrl+y":
			m.flash = "SSO login URL copied"
			return tea.SetClipboard(m.conn.SSO.LoginURL)
		}
	}
	input := m.loginInput
	previous := input.Text
	_, done := input.Update(msg)
	if input.Text != previous {
		m.loginWarning = ""
	}
	if done == nil {
		return nil
	}
	if input.Canceled {
		m.loginInput = nil
		return nil
	}
	if _, err := m.conn.SSO.Save(input.Text); err != nil {
		m.loginWarning = shared.Sanitize(err.Error())
		return nil
	}
	m.loginInput, m.flash = nil, "SSO token saved"
	if m.conn.EnableSSO != nil {
		if err := m.conn.EnableSSO(); err != nil {
			m.flash = "SSO token saved; live session switched, but config update failed: " + shared.Sanitize(err.Error())
		} else {
			m.conn.EnableSSO = nil
			m.flash = "SSO token saved; profile switched to authMode: sso"
		}
	}
	m.watchMode, m.watchRetries = "", 0
	m.cancelInflight("watch")
	list := m.startListGeneration()
	switch m.route {
	case RouteLogs:
		return tea.Batch(list, m.refreshLogs())
	case RouteDetail:
		return tea.Batch(list, m.startDetailFetch(), m.restartEvents())
	default:
		if m.kind(m.route) != nil {
			return tea.Batch(list, m.startKindFetch(m.route))
		}
		return list
	}
}

func (m *Root) loginLines(width int) []string {
	th := m.theme
	lines := []string{
		"1. Sign in in your browser",
		th.Accent.Render(m.conn.SSO.LoginURL),
		`2. Click "Copy to clipboard" on /userinfo`,
		"3. Paste here and press Enter",
	}
	for _, line := range splitLines(shared.Wrap(m.loginInput.View().Content, width)) {
		lines = append(lines, th.Dim.Render(line))
	}
	if m.loginWarning != "" {
		for _, line := range splitLines(shared.Wrap(m.loginWarning, width)) {
			lines = append(lines, th.Warning.Render(line))
		}
	}
	return lines
}

func (m *Root) showLoginHint() bool {
	if m.conn == nil || m.conn.SSO == nil {
		return false
	}
	var err *core.APIError
	switch m.route {
	case RouteList:
		switch m.watchMode {
		case watchKubeLogin, watchKubeDenied:
			return false
		case watchAuthRequired + ssoLoginHint:
			return true
		}
		err = m.listState.lastErr
	case RouteDetail:
		err = m.detailState.lastErr
	case RouteLogs:
		err = core.AsAPIError(m.logState.lastErr)
	default:
		if st := m.kindStates[m.route]; st != nil {
			err = st.lastErr
		}
	}
	if err != nil && errors.Is(err, core.ErrKubeAccess) {
		return false
	}
	return m.conn.EnableSSO == nil || err != nil && err.Kind == core.ErrUnauthenticated
}

func (m *Root) ssoAuthText(err error, text string) string {
	ae := core.AsAPIError(err)
	if ae != nil && errors.Is(ae, core.ErrKubeAccess) {
		return ae.Message
	}
	if ae != nil && ae.Kind == core.ErrUnauthenticated && m.conn != nil && m.conn.SSO != nil && !strings.Contains(text, ":login") {
		return text + ssoLoginHint
	}
	return text
}
