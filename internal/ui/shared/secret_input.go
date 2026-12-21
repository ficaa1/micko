package shared

import (
	"context"
	"time"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"

	"github.com/ficaa1/micko/internal/auth"
	"github.com/ficaa1/micko/internal/clipboard"
)

// SecretInput accepts a new Argo clipboard block or a hidden manual paste.
type SecretInput struct {
	SSO       *auth.SSO
	OpenURL   func(string) error
	Text      string
	Canceled  bool
	Submitted bool
	Warning   string
	ready     bool
	cancel    context.CancelFunc
}

type LoginReadyMsg struct {
	input *SecretInput
	wait  func() string
}

type LoginCopyMsg struct {
	input *SecretInput
	token string
}

func (m *SecretInput) Init() tea.Cmd {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	m.cancel = cancel
	return func() tea.Msg {
		return LoginReadyMsg{m, clipboard.Watch(ctx, m.SSO.ClipboardToken)}
	}
}

func (m *SecretInput) Stop() {
	if m.cancel != nil {
		m.cancel()
		m.cancel = nil
	}
}

func (m *SecretInput) openBrowser() {
	m.Warning = ""
	if m.OpenURL != nil && m.OpenURL(m.SSO.LoginURL) != nil {
		m.Warning = "Could not open a browser. Open the URL manually."
	}
}

func (m *SecretInput) edit(text string) {
	m.Stop()
	m.Text, m.Warning = text, ""
}

func (m *SecretInput) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if m.Submitted || m.Canceled {
		return m, nil
	}
	switch msg := msg.(type) {
	case LoginReadyMsg:
		if msg.input != m || m.cancel == nil {
			return m, nil
		}
		m.ready = true
		m.openBrowser()
		if msg.wait == nil {
			m.Stop()
			return m, nil
		}
		return m, func() tea.Msg { return LoginCopyMsg{m, msg.wait()} }
	case LoginCopyMsg:
		if msg.input != m || m.cancel == nil {
			return m, nil
		}
		m.Stop()
		if msg.token != "" {
			m.Text, m.Submitted = msg.token, true
			return m, tea.Quit
		}
	case tea.PasteMsg:
		m.edit(m.Text + msg.Content)
	case tea.KeyPressMsg:
		switch msg.String() {
		case "esc", "ctrl+c", "ctrl+d":
			m.Stop()
			m.Text, m.Canceled = "", true
			return m, tea.Quit
		case "enter":
			m.Stop()
			m.Submitted = true
			return m, tea.Quit
		case "ctrl+o":
			if m.ready || m.cancel == nil {
				m.openBrowser()
			}
		case "ctrl+u":
			m.edit("")
		case "backspace":
			if _, n := utf8.DecodeLastRuneInString(m.Text); n > 0 {
				m.edit(m.Text[:len(m.Text)-n])
			}
		default:
			if msg.Text != "" {
				m.edit(m.Text + msg.Text)
			}
		}
	}
	return m, nil
}

func (m *SecretInput) Prompt() string {
	if m.cancel != nil {
		if !m.ready {
			return "Preparing sign-in…"
		}
		return "Watching the clipboard. Copying finishes sign-in.\nOr paste here and press Enter. Input stays hidden."
	}
	if m.Text == "" {
		return "Paste here and press Enter. Input stays hidden."
	}
	if _, err := auth.ParseSSOToken(m.Text); err == nil {
		return "Token ready (hidden) — press Enter to save, Ctrl+U to clear"
	}
	return "Input hidden — paste the /userinfo block or token, then press Enter"
}

func (m *SecretInput) View() tea.View {
	if m.Submitted || m.Canceled {
		return tea.NewView("")
	}
	prompt := m.Prompt()
	if m.Warning != "" {
		prompt += "\n" + m.Warning
	}
	return tea.NewView(prompt)
}
