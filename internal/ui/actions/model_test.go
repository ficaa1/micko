package actions

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/ficaa1/micko/internal/core"
)

// Safety modes refuse single and bulk actions before confirmation can emit a request.
func TestSafetyModesBlockActions(t *testing.T) {
	for _, c := range []struct {
		name    string
		options Options
		reason  string
	}{
		{"disabled", Options{}, "actions disabled"},
		{"read-only", Options{AllowActions: true, ReadOnly: true}, "read-only"},
		{"demo", Options{AllowActions: true, Demo: true}, "demo mode"},
	} {
		t.Run(c.name, func(t *testing.T) {
			for _, bulk := range []bool{false, true} {
				for _, menu := range []bool{false, true} {
					m := NewWithOptions(summary("wf", "Running", false).Ref, c.options)
					if bulk {
						m.SetTargets(mixed())
					}
					if menu {
						m.OpenMenu()
					} else {
						m.Open(core.ActionTerminate)
					}
					if m.State() != StateUnavailable || !strings.Contains(m.View().Content, c.reason) {
						t.Fatalf("bulk=%v menu=%v: state=%v, want unavailable naming %q:\n%s", bulk, menu, m.State(), c.reason, m.View().Content)
					}
					if bulk && !strings.Contains(m.View().Content, "targets: 3 marked workflows") {
						t.Fatalf("view lacks the marked target count:\n%s", m.View().Content)
					}
					for _, key := range []string{"s", "y", "D", "enter"} {
						if cmd := press(m, key); cmd != nil {
							t.Fatalf("%s emitted a request, want none", key)
						}
					}
				}
			}
		})
	}
}

// Cancel keys dismiss confirmation without sending; enter and y confirm once,
// including for terminate, delete, and long workflow names in narrow panes.
func TestConfirmationKeys(t *testing.T) {
	for _, key := range []string{"c", "esc"} {
		t.Run("cancel menu "+key, func(t *testing.T) {
			m := NewWithOptions(core.Ref{Namespace: "workflows", Name: "train", UID: "uid-1"}, Options{AllowActions: true})
			m.OpenMenu()
			if cmd := press(m, key); cmd != nil || m.State() != StateIdle {
				t.Fatalf("menu state=%v command=%v, want idle and no command", m.State(), cmd != nil)
			}
		})
		t.Run("cancel "+key, func(t *testing.T) {
			m := NewWithOptions(core.Ref{Namespace: "workflows", Name: "train", UID: "uid-1"}, Options{AllowActions: true})
			m.Open(core.ActionStop)
			for _, want := range []string{"workflows/train (UID: uid-1)", "[enter] Confirm", "[esc/c] Cancel"} {
				if !strings.Contains(m.View().Content, want) {
					t.Fatalf("confirmation lacks %q: %s", want, m.View().Content)
				}
			}
			if cmd := press(m, key); cmd != nil || m.State() != StateIdle {
				t.Fatalf("state=%v command=%v, want idle and no command", m.State(), cmd != nil)
			}
		})
	}
	for _, c := range []struct {
		name   string
		action core.Action
		key    string
		width  int
		wfName string
	}{
		{"retry with enter", core.ActionRetry, "enter", 100, "wf"},
		{"retry with y", core.ActionRetry, "y", 100, "wf"},
		{"terminate with enter", core.ActionTerminate, "enter", 100, "Wf-01"},
		{"delete with enter", core.ActionDelete, "enter", 100, "Wf-01"},
		{"long name in narrow pane", core.ActionDelete, "enter", 60, strings.Repeat("long-workflow-", 6)},
	} {
		t.Run(c.name, func(t *testing.T) {
			ref := core.Ref{Namespace: "ns", Name: c.wfName, UID: "uid"}
			m := NewWithOptions(ref, Options{AllowActions: true})
			m.Update(tea.WindowSizeMsg{Width: c.width, Height: 12})
			m.SetRows(8)
			m.Open(c.action)
			if m.State() != StateConfirm {
				t.Fatalf("state=%v, want confirm", m.State())
			}
			cmd := press(m, c.key)
			if cmd == nil || m.State() != StateSubmitting {
				t.Fatalf("state=%v command=%v, want submitting and a command", m.State(), cmd != nil)
			}
			msg, ok := cmd().(ActionIntentMsg)
			want := core.ActionRequest{Ref: ref, Action: c.action, Confirmation: core.Confirmation{Confirmed: true}}
			if !ok || msg.Request.Ref != want.Ref || msg.Request.Action != want.Action || msg.Request.Confirmation != want.Confirmation {
				t.Fatalf("intent = %+v, want %+v", msg.Request, want)
			}
			for _, key := range []string{"y", "enter", "c", "esc"} {
				if cmd := press(m, key); cmd != nil || m.State() != StateSubmitting {
					t.Fatalf("%s: state=%v command=%v, want submitting and no command", key, m.State(), cmd != nil)
				}
			}
		})
	}
}

// Outcome reports distinguish uncertainty from success and can be dismissed without sending again.
func TestSingleOutcome(t *testing.T) {
	for _, c := range []struct {
		name         string
		outcome      core.ActionOutcome
		want, footer string
	}{
		{"unknown", core.ActionUnknown, "not known whether", "retry outcome unknown"},
		{"confirmed", core.ActionConfirmed, "outcome: confirmed", "retry confirmed"},
		{"accepted", core.ActionAccepted, "has not finished yet", "retry accepted — the server applied it, it has not finished"},
		{"refused", core.ActionRefused, "nothing changed", "retry refused — nothing was sent"},
	} {
		t.Run(c.name, func(t *testing.T) {
			for _, key := range []string{"enter", "esc"} {
				m := NewWithOptions(core.Ref{Namespace: "ns", Name: "wf", UID: "uid"}, Options{AllowActions: true})
				m.Open(core.ActionRetry)
				press(m, "y")
				m.SetOutcome(core.ActionResult{Action: core.ActionRetry, Target: m.Ref(), Outcome: c.outcome})
				view := m.View().Content
				if m.State() != StateOutcome || !strings.Contains(view, c.want) {
					t.Fatalf("state=%v, want the outcome pane with %q:\n%s", m.State(), c.want, view)
				}
				if got := m.OutcomeLine(); got != c.footer {
					t.Fatalf("outcome line = %q, want %q", got, c.footer)
				}
				if c.outcome == core.ActionUnknown && strings.Contains(strings.ToLower(view), "success") {
					t.Fatalf("unknown outcome claims success:\n%s", view)
				}
				if cmd := press(m, key); cmd != nil || m.State() != StateIdle {
					t.Fatalf("%s: state=%v command=%v, want idle and no command", key, m.state, cmd != nil)
				}
			}
		})
	}
}

// Confirmation sanitizes terminal text and names the target, context and action consequences.
func TestRenderedActionTextSanitizesTargetAndStatesConsequences(t *testing.T) {
	for _, c := range []struct {
		action      core.Action
		consequence string
	}{
		{core.ActionRetry, "restart the existing workflow"},
		{core.ActionResubmit, "create a new workflow"},
		{core.ActionStop, "allowing exit handlers"},
		{core.ActionTerminate, "irreversible"},
		{core.ActionDelete, "permanently delete"},
	} {
		t.Run(string(c.action), func(t *testing.T) {
			m := NewWithOptions(core.Ref{Namespace: "ns\x1b[31m", Name: "wf\x1b]8;;evil", UID: "uid"}, Options{AllowActions: true, Server: "https://argo.test", Profile: "dev", Phase: "Running"})
			m.Open(c.action)
			view := m.View().Content
			if strings.Contains(view, "\x1b") {
				t.Fatalf("unsafe view=%q", view)
			}
			for _, want := range []string{"ns", "wf", "uid", c.consequence, "server: https://argo.test", "profile: dev", "phase: Running"} {
				if !strings.Contains(view, want) {
					t.Fatalf("missing %q: %s", want, view)
				}
			}
		})
	}
}

// A resubmit sends only the parameters edited on its confirmation, and never
// shows a hidden value.
func TestResubmitParameterOverrides(t *testing.T) {
	args := []core.Argument{{Name: "revision", Value: "427c333"}, {Name: "layers", Value: `["monitoring-infra"]`}}
	clear := func(n int) []string {
		keys := []string{"e"}
		for range n {
			keys = append(keys, "\b")
		}
		return keys
	}
	edit := func(n int, value string) []string { return append(append(clear(n), value), "enter") }
	for _, c := range []struct {
		name     string
		hidden   bool
		keys     []string
		params   []string
		memoized bool
	}{
		{"untouched", false, nil, nil, false},
		{"one edit", false, edit(7, "main"), []string{"revision=main"}, false},
		{"second row", false, append([]string{"j"}, edit(20, `["dex"]`)...), []string{`layers=["dex"]`}, false},
		{"same value", false, []string{"e", "enter"}, nil, false},
		{"esc discards", false, append(clear(7), "main", "esc"), nil, false},
		{"memoized", false, []string{"m"}, nil, true},
		{"hidden kept", true, []string{"e", "enter"}, nil, false},
		{"hidden replaced", true, []string{"e", "main", "enter"}, []string{"revision=main"}, false},
		{"paste", false, []string{"e", "ctrl+u", "paste:sha-29137b6\n", "enter"}, []string{"revision=sha-29137b6"}, false},
		{"ctrl+backspace clears", false, []string{"e", "ctrl+backspace", "main", "enter"}, []string{"revision=main"}, false},
		{"cmd+backspace clears", false, []string{"e", "super+backspace", "main", "enter"}, []string{"revision=main"}, false},
		{"legacy ctrl+backspace clears", false, []string{"e", "ctrl+h", "main", "enter"}, []string{"revision=main"}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			m := NewWithOptions(core.Ref{Namespace: "ns", Name: "wf", UID: "uid"}, Options{AllowActions: true})
			m.SetParameters(args, c.hidden)
			m.Open(core.ActionResubmit)
			for _, k := range c.keys {
				switch {
				case k == "\b":
					m.Update(tea.KeyPressMsg{Code: tea.KeyBackspace})
				case k == "ctrl+backspace":
					m.Update(tea.KeyPressMsg{Code: tea.KeyBackspace, Mod: tea.ModCtrl})
				case k == "super+backspace":
					m.Update(tea.KeyPressMsg{Code: tea.KeyBackspace, Mod: tea.ModSuper})
				case k == "ctrl+h" || k == "ctrl+u":
					m.Update(tea.KeyPressMsg{Code: rune(k[5]), Mod: tea.ModCtrl})
				case strings.HasPrefix(k, "paste:"):
					m.Update(tea.PasteMsg{Content: strings.TrimPrefix(k, "paste:")})
				case k != "enter" && k != "esc" && len([]rune(k)) > 1:
					m.Update(tea.KeyPressMsg{Text: k})
				default:
					press(m, k)
				}
			}
			if c.hidden && strings.Contains(m.View().Content, "427c333") {
				t.Fatalf("hidden value shown:\n%s", m.View().Content)
			}
			cmd := press(m, "enter")
			if cmd == nil {
				t.Fatalf("state=%v, want a request:\n%s", m.State(), m.View().Content)
			}
			req := cmd().(ActionIntentMsg).Request
			if strings.Join(req.Parameters, "|") != strings.Join(c.params, "|") || req.Memoized != c.memoized {
				t.Fatalf("parameters=%q memoized=%v, want %q %v", req.Parameters, req.Memoized, c.params, c.memoized)
			}
		})
	}
}
