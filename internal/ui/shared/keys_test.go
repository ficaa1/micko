package shared

import (
	"strings"
	"testing"
)

// Every scope's built-in keybindings stay free of duplicate keys and global collisions.
func TestDefaultKeysHaveNoCollisions(t *testing.T) {
	km := DefaultKeys()
	alwaysGlobal := []Binding{
		km.Global.QuitForce, km.Global.Quit, km.Global.Help,
		km.Global.Palette, km.Global.Profile, km.Global.Raw,
		km.Global.Copy, km.Global.OpenUI,
	}
	navVertical := []Binding{
		km.Nav.Down, km.Nav.Up, km.Nav.PageDown, km.Nav.PageUp,
		km.Nav.Top, km.Nav.Bottom,
	}
	navPan := []Binding{
		km.Nav.PanLeft, km.Nav.PanRight, km.Nav.PanStart, km.Nav.PanEnd,
	}
	// The detail pane jumps to a section by digit or by the list's letters.
	sectionJumps := []Binding{
		{Keys: []string{"1", "2", "3", "4", "5", "6"}, HelpKey: "1-6"},
		km.List.Timeline, km.List.Explain, km.List.Events,
	}

	scopes := []struct {
		name     string
		bindings []Binding
	}{
		{"workflow list", concat(alwaysGlobal, navVertical, []Binding{
			km.Global.Actions, km.Global.Refresh, km.Global.Namespace, km.Global.AllNS,
			km.List.Open, km.List.Filter, km.List.Mark, km.List.Logs,
			km.List.Timeline, km.List.Explain, km.List.Events,
			km.List.Sort, km.List.Phase, km.List.Watch, km.List.Wide, km.List.Clear,
		})},
		{"kind list", concat(alwaysGlobal, navVertical, []Binding{
			km.Global.Actions, km.Global.Refresh, km.Global.Namespace, km.Global.AllNS,
			km.Kind.Open, km.Kind.Info, km.Kind.Filter, km.Kind.Sort, km.Kind.Reveal, km.Kind.Clear,
		})},
		{"detail nodes", concat(alwaysGlobal, navVertical, sectionJumps, []Binding{
			km.Global.Actions, km.Global.Refresh, km.Global.Back,
			km.Detail.NextSection, km.Detail.PrevSection, km.Detail.Logs,
			km.Detail.Fold, km.Detail.FoldLeft, km.Detail.FoldRight,
			km.Detail.Info, km.Detail.Find, km.Detail.NextMatch, km.Detail.PrevMatch,
			km.Detail.Skipped, km.Detail.Sort, km.Detail.Phase, km.Detail.Reveal,
		})},
		{"detail summary", concat(alwaysGlobal, navVertical, navPan, sectionJumps, []Binding{
			km.Global.Actions, km.Global.Refresh, km.Global.Back,
			km.Detail.NextSection, km.Detail.PrevSection, km.Detail.Reveal, km.Detail.Wrap,
		})},
		{"logs", concat(alwaysGlobal, navVertical, navPan, []Binding{
			km.Global.Back,
			km.Logs.Follow, km.Logs.Pause, km.Logs.Search, km.Logs.Filter,
			km.Logs.Container, km.Logs.NextMatch, km.Logs.PrevMatch,
			km.Logs.Wrap, km.Logs.Labels, km.Logs.Timestamps, km.Logs.Pipe,
		})},
		{"workflow action menu", concat([]Binding{km.Global.QuitForce, km.Nav.Up, km.Nav.Down, km.Global.Back, km.Actions.Select}, []Binding{
			km.Actions.Resume, km.Actions.Suspend, km.Actions.Retry, km.Actions.Resubmit,
			km.Actions.Stop, km.Actions.Terminate, km.Actions.Delete,
		})},
		{"resource action menu", concat([]Binding{km.Global.QuitForce, km.Nav.Up, km.Nav.Down, km.Global.Back, km.Actions.Select}, []Binding{
			km.Actions.Submit, km.Actions.Suspend, km.Actions.Resume,
		})},
		{"workflow action confirmation", []Binding{
			km.Global.QuitForce, km.Nav.Up, km.Nav.Down, km.Global.Back, km.Actions.Select,
			km.Actions.Confirm, km.Actions.Cancel, km.Actions.EditParam, km.Actions.Memoized,
		}},
		{"final delete", []Binding{km.Global.QuitForce, km.Actions.DeleteFinal}},
		{"help overlay", concat([]Binding{km.Global.QuitForce, km.Global.Help, km.Global.Back, km.Global.Quit}, navVertical)},
		{"raw view", concat([]Binding{km.Global.QuitForce, km.Global.Quit, km.Global.Help, km.Global.Copy}, navPan, []Binding{
			km.Nav.Down, km.Nav.Up, km.Raw.PageDown, km.Nav.PageUp, km.Nav.Top, km.Nav.Bottom,
			km.Raw.Leave, km.Raw.Wrap,
		})},
	}

	for _, sc := range scopes {
		t.Run(sc.name, func(t *testing.T) {
			seen := map[string]string{}
			for _, b := range sc.bindings {
				for _, k := range b.Keys {
					if prev, dup := seen[k]; dup {
						t.Errorf("key %q bound to both %q and %q", k, prev, b.Hint())
					}
					seen[k] = b.Hint()
				}
			}
		})
	}

	// No action menu quick-key may share the confirmation key y, so a
	// double tap can never open and confirm an action in one burst.
	for _, b := range []Binding{
		km.Actions.Resume, km.Actions.Suspend, km.Actions.Retry, km.Actions.Resubmit,
		km.Actions.Stop, km.Actions.Terminate, km.Actions.Delete, km.Actions.Submit,
	} {
		// Confirmation dispatch lowercases the key, so Y confirms too.
		for _, k := range km.Actions.Confirm.Keys {
			if b.Matches(k) || b.Matches(strings.ToUpper(k)) {
				t.Errorf("action %q shares confirmation key %q", b.Desc, k)
			}
		}
	}
}

// FooterHints includes only enabled footer bindings and preserves order.
func TestFooterHintsAndDisabledBindings(t *testing.T) {
	a := Binding{Keys: []string{"r"}, Desc: "resume", Footer: true}
	b := Binding{Keys: []string{"R"}, Desc: "retry", Footer: false}
	c := Binding{Keys: []string{"a"}, Desc: "actions", Footer: true, Disabled: true}
	d := Binding{Keys: []string{"esc"}, Desc: "back", Footer: true}

	if got, want := FooterHints(a, b, c, d), "r resume  esc back"; got != want {
		t.Fatalf("FooterHints = %q, want %q", got, want)
	}
	if !a.Matches("r") || a.Matches("R") {
		t.Fatalf("Matches must compare case-sensitively")
	}
	if c.Matches("a") {
		t.Fatalf("disabled binding matched its key")
	}
}

func concat(groups ...[]Binding) []Binding {
	var out []Binding
	for _, g := range groups {
		out = append(out, g...)
	}
	return out
}
