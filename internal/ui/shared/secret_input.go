package shared

import (
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"

	"github.com/ficaa1/micko/internal/auth"
)

// SecretInput accepts a bracketed paste without rendering its contents.
type SecretInput struct {
	Text     string
	Canceled bool
}

func (m *SecretInput) Init() tea.Cmd { return nil }

func (m *SecretInput) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.PasteMsg:
		m.Text += msg.Content
	case tea.KeyPressMsg:
		switch msg.String() {
		case "esc", "ctrl+c", "ctrl+d":
			m.Text, m.Canceled = "", true
			return m, tea.Quit
		case "enter":
			return m, tea.Quit
		case "ctrl+u":
			m.Text = ""
		case "backspace":
			_, n := utf8.DecodeLastRuneInString(m.Text)
			m.Text = m.Text[:len(m.Text)-n]
		default:
			m.Text += msg.Text
		}
	}
	return m, nil
}

func (m *SecretInput) View() tea.View {
	if m.Text == "" {
		return tea.NewView("Input hidden — waiting for a paste")
	}
	if _, err := auth.ParseSSOToken(m.Text); err == nil {
		return tea.NewView("Token ready (hidden) — press Enter to save, Ctrl+U to clear")
	}
	return tea.NewView("Input hidden — paste the /userinfo block or token, then press Enter")
}
