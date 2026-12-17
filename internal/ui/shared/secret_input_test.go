package shared

import (
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/ficaa1/micko/internal/auth"
)

// A clipboard reply can complete only the login still waiting for it.
func TestLoginCopyRace(t *testing.T) {
	sso, err := auth.NewSSO("dev", "", "https://dev.test")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name      string
		before    tea.Msg
		want      string
		canceled  bool
		submitted bool
	}{
		{"manual paste", tea.PasteMsg{Content: "v2:manual"}, "v2:manual", false, false},
		{"typed input", tea.KeyPressMsg{Code: 'a', Text: "a"}, "a", false, false},
		{"canceled", tea.KeyPressMsg{Code: tea.KeyEsc}, "", true, false},
		{"copy arrived first", nil, "v2:copied", false, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			input := &SecretInput{SSO: sso}
			input.Init()
			defer input.Stop()
			_, wait := input.Update(LoginReadyMsg{input, func() string { return "v2:copied" }})
			if wait == nil {
				t.Fatal("login did not wait for a copy")
			}
			copyMsg := wait()
			if c.before != nil {
				input.Update(c.before)
			}
			input.Update(copyMsg)
			if c.submitted {
				input.Update(tea.PasteMsg{Content: "v2:manual"})
			}
			if input.Text != c.want || input.Submitted != c.submitted || input.Canceled != c.canceled {
				t.Fatal("late input changed the login result")
			}
			next := &SecretInput{SSO: sso}
			next.Init()
			defer next.Stop()
			if _, cmd := next.Update(copyMsg); cmd != nil || next.Text != "" {
				t.Fatal("a new login accepted an old clipboard reply")
			}
		})
	}
}
