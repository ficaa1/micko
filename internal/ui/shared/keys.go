package shared

import "strings"

// Binding defines one keyboard action: the keys that trigger it, its help
// label, and whether it appears in the compact footer bar.
type Binding struct {
	Keys     []string
	HelpKey  string
	Desc     string
	Footer   bool
	Disabled bool
}

// Matches reports whether key triggers b. A disabled binding never matches.
func (b Binding) Matches(key string) bool {
	if b.Disabled {
		return false
	}
	for _, k := range b.Keys {
		if k == key {
			return true
		}
	}
	return false
}

// Primary returns the binding's first key string, or empty when none is set.
func (b Binding) Primary() string {
	if len(b.Keys) == 0 {
		return ""
	}
	return b.Keys[0]
}

// Hint returns "key desc" for footer and help rendering.
func (b Binding) Hint() string {
	key := b.HelpKey
	if key == "" {
		key = b.Primary()
	}
	if b.Desc == "" {
		return key
	}
	return key + " " + b.Desc
}

// WithDesc returns a copy of b with its description replaced.
func (b Binding) WithDesc(desc string) Binding {
	b.Desc = desc
	return b
}

// WithFooter returns a copy of b with its footer visibility set.
func (b Binding) WithFooter(show bool) Binding {
	b.Footer = show
	return b
}

// WithDisabled returns a copy of b with its disabled flag set.
func (b Binding) WithDisabled(disabled bool) Binding {
	b.Disabled = disabled
	return b
}

// FooterHints joins the enabled bindings marked for the footer as "key desc"
// pairs separated by two spaces.
func FooterHints(bindings ...Binding) string {
	out := make([]string, 0, len(bindings))
	for _, b := range bindings {
		if b.Disabled || !b.Footer {
			continue
		}
		if h := b.Hint(); h != "" {
			out = append(out, h)
		}
	}
	return strings.Join(out, "  ")
}

// KeyMap holds the built-in keybindings for every scope in micko.
type KeyMap struct {
	Global  GlobalKeys
	Nav     NavKeys
	List    ListKeys
	Kind    KindKeys
	Detail  DetailKeys
	Logs    LogsKeys
	Actions ActionsKeys
	Raw     RawKeys
}

// GlobalKeys are the app-wide bindings active outside modals and text entry.
type GlobalKeys struct {
	QuitForce Binding
	Quit      Binding
	Help      Binding
	Back      Binding
	Palette   Binding
	Profile   Binding
	Raw       Binding
	Copy      Binding
	OpenUI    Binding
	Actions   Binding
	Refresh   Binding
	Namespace Binding
	AllNS     Binding
}

// NavKeys are the movement, scrolling and panning keys shared across panes.
type NavKeys struct {
	Down     Binding
	Up       Binding
	PageDown Binding
	PageUp   Binding
	Top      Binding
	Bottom   Binding
	PanLeft  Binding
	PanRight Binding
	PanStart Binding
	PanEnd   Binding
}

// ListKeys are the workflow list bindings.
type ListKeys struct {
	Open     Binding
	Filter   Binding
	Mark     Binding
	Logs     Binding
	Timeline Binding
	Explain  Binding
	Events   Binding
	Sort     Binding
	Phase    Binding
	Watch    Binding
	Wide     Binding
	Clear    Binding
}

// KindKeys are the cron, template and archive list bindings.
type KindKeys struct {
	Open   Binding
	Info   Binding
	Filter Binding
	Sort   Binding
	Reveal Binding
	Clear  Binding
}

// DetailKeys are the workflow detail bindings across its sections.
type DetailKeys struct {
	NextSection Binding
	PrevSection Binding
	Logs        Binding
	Fold        Binding
	FoldLeft    Binding
	FoldRight   Binding
	Info        Binding
	Find        Binding
	NextMatch   Binding
	PrevMatch   Binding
	Skipped     Binding
	Sort        Binding
	Phase       Binding
	Reveal      Binding
	Wrap        Binding
}

// LogsKeys are the log viewer bindings.
type LogsKeys struct {
	Follow     Binding
	Pause      Binding
	Search     Binding
	Filter     Binding
	Container  Binding
	NextMatch  Binding
	PrevMatch  Binding
	Wrap       Binding
	Labels     Binding
	Timestamps Binding
	Pipe       Binding
}

// ActionsKeys are the action modal's quick-keys and confirmation controls.
type ActionsKeys struct {
	Resume      Binding
	Suspend     Binding
	Retry       Binding
	Resubmit    Binding
	Stop        Binding
	Terminate   Binding
	Delete      Binding
	Submit      Binding
	DeleteFinal Binding
	Select      Binding
	Confirm     Binding
	Cancel      Binding
	EditParam   Binding
	Memoized    Binding
}

// RawKeys are the borderless full-screen view bindings.
type RawKeys struct {
	Leave    Binding
	Wrap     Binding
	PageDown Binding
}

// Keys is the single built-in keymap used for dispatch, footers and help.
var Keys = DefaultKeys()

// DefaultKeys returns micko's built-in keybindings.
func DefaultKeys() KeyMap {
	return KeyMap{
		Global: GlobalKeys{
			QuitForce: Binding{Keys: []string{"ctrl+c"}, HelpKey: "ctrl+c", Desc: "quit"},
			Quit:      Binding{Keys: []string{"q"}, Desc: "quit"},
			Help:      Binding{Keys: []string{"?"}, Desc: "help"},
			Back:      Binding{Keys: []string{"esc"}, Desc: "back", Footer: true},
			Palette:   Binding{Keys: []string{":"}, Desc: "command"},
			Profile:   Binding{Keys: []string{"P"}, Desc: "profile"},
			Raw:       Binding{Keys: []string{"F", "ctrl+f"}, HelpKey: "F", Desc: "raw"},
			Copy:      Binding{Keys: []string{"y"}, Desc: "copy"},
			OpenUI:    Binding{Keys: []string{"o"}, Desc: "open in Argo UI"},
			Actions:   Binding{Keys: []string{"a"}, Desc: "actions", Footer: true},
			Refresh:   Binding{Keys: []string{"r"}, Desc: "refresh", Footer: true},
			Namespace: Binding{Keys: []string{"n"}, Desc: "ns", Footer: true},
			AllNS:     Binding{Keys: []string{"0"}, Desc: "all ns"},
		},
		Nav: NavKeys{
			Down:     Binding{Keys: []string{"j", "down"}, HelpKey: "j/k", Desc: "move"},
			Up:       Binding{Keys: []string{"k", "up"}, HelpKey: "↑/↓", Desc: "move"},
			PageDown: Binding{Keys: []string{"pgdown", "ctrl+d"}, HelpKey: "pgup/pgdn"},
			PageUp:   Binding{Keys: []string{"pgup", "ctrl+u"}},
			Top:      Binding{Keys: []string{"home"}, HelpKey: "gg/home", Desc: "top"},
			Bottom:   Binding{Keys: []string{"G", "end"}, HelpKey: "G/end", Desc: "bottom"},
			PanLeft:  Binding{Keys: []string{"h", "left"}, HelpKey: "h/l", Desc: "pan"},
			PanRight: Binding{Keys: []string{"l", "right"}},
			PanStart: Binding{Keys: []string{"0"}},
			PanEnd:   Binding{Keys: []string{"$"}},
		},
		List: ListKeys{
			Open:     Binding{Keys: []string{"enter"}, Desc: "open", Footer: true},
			Filter:   Binding{Keys: []string{"/"}, Desc: "filter", Footer: true},
			Mark:     Binding{Keys: []string{"space"}, Desc: "mark", Footer: true},
			Logs:     Binding{Keys: []string{"l"}, Desc: "logs"},
			Timeline: Binding{Keys: []string{"T"}, Desc: "timeline"},
			Explain:  Binding{Keys: []string{"X"}, Desc: "explain"},
			Events:   Binding{Keys: []string{"E"}, Desc: "events"},
			Sort:     Binding{Keys: []string{"s"}, Desc: "sort"},
			Phase:    Binding{Keys: []string{"p"}, Desc: "phase"},
			Watch:    Binding{Keys: []string{"W"}, Desc: "watch"},
			Wide:     Binding{Keys: []string{"w"}, Desc: "wide"},
			Clear:    Binding{Keys: []string{"esc"}, Desc: "clear"},
		},
		Kind: KindKeys{
			Open:   Binding{Keys: []string{"enter"}, Desc: "workflows", Footer: true},
			Info:   Binding{Keys: []string{"i"}, Desc: "info", Footer: true},
			Filter: Binding{Keys: []string{"/"}, Desc: "filter", Footer: true},
			Sort:   Binding{Keys: []string{"s"}, Desc: "sort"},
			Reveal: Binding{Keys: []string{"v"}, Desc: "reveal"},
			Clear:  Binding{Keys: []string{"esc"}, Desc: "clear"},
		},
		Detail: DetailKeys{
			NextSection: Binding{Keys: []string{"tab"}, Desc: "section", Footer: true},
			PrevSection: Binding{Keys: []string{"shift+tab"}, Desc: "prev section"},
			Logs:        Binding{Keys: []string{"l", "enter"}, HelpKey: "l", Desc: "logs", Footer: true},
			Fold:        Binding{Keys: []string{"space"}, Desc: "fold", Footer: true},
			FoldLeft:    Binding{Keys: []string{"left"}},
			FoldRight:   Binding{Keys: []string{"right"}},
			Info:        Binding{Keys: []string{"i"}, Desc: "info", Footer: true},
			Find:        Binding{Keys: []string{"/"}, Desc: "find", Footer: true},
			NextMatch:   Binding{Keys: []string{"n"}, Desc: "next"},
			PrevMatch:   Binding{Keys: []string{"N"}, Desc: "previous"},
			Skipped:     Binding{Keys: []string{"h"}, Desc: "skipped"},
			Sort:        Binding{Keys: []string{"s"}, Desc: "sort"},
			Phase:       Binding{Keys: []string{"p"}, Desc: "phase"},
			Reveal:      Binding{Keys: []string{"v"}, Desc: "reveal", Footer: true},
			Wrap:        Binding{Keys: []string{"w"}, Desc: "wrap"},
		},
		Logs: LogsKeys{
			Follow:     Binding{Keys: []string{"f"}, Desc: "follow", Footer: true},
			Pause:      Binding{Keys: []string{"space", " "}, HelpKey: "space", Desc: "pause", Footer: true},
			Search:     Binding{Keys: []string{"/"}, Desc: "search", Footer: true},
			Filter:     Binding{Keys: []string{"&"}, Desc: "only matches", Footer: true},
			Container:  Binding{Keys: []string{"c"}, Desc: "container", Footer: true},
			NextMatch:  Binding{Keys: []string{"n"}, Desc: "next match"},
			PrevMatch:  Binding{Keys: []string{"N"}, Desc: "prev match"},
			Wrap:       Binding{Keys: []string{"w"}, Desc: "wrap"},
			Labels:     Binding{Keys: []string{"L"}, Desc: "labels"},
			Timestamps: Binding{Keys: []string{"ctrl+t"}, Desc: "timestamps"},
			Pipe:       Binding{Keys: []string{"|"}, Desc: "pipe"},
		},
		Actions: ActionsKeys{
			Resume:      Binding{Keys: []string{"r"}, Desc: "resume"},
			Suspend:     Binding{Keys: []string{"z"}, Desc: "suspend"},
			Retry:       Binding{Keys: []string{"R"}, Desc: "retry"},
			Resubmit:    Binding{Keys: []string{"b"}, Desc: "resubmit"},
			Stop:        Binding{Keys: []string{"s"}, Desc: "stop"},
			Terminate:   Binding{Keys: []string{"t"}, Desc: "terminate"},
			Delete:      Binding{Keys: []string{"d"}, Desc: "delete"},
			Submit:      Binding{Keys: []string{"s"}, Desc: "submit"},
			DeleteFinal: Binding{Keys: []string{"D"}, Desc: "delete", Footer: true},
			Select:      Binding{Keys: []string{"enter"}, Desc: "select", Footer: true},
			Confirm:     Binding{Keys: []string{"y"}, Desc: "confirm", Footer: true},
			Cancel:      Binding{Keys: []string{"n"}, HelpKey: "n/enter/esc", Desc: "cancel", Footer: true},
			EditParam:   Binding{Keys: []string{"e"}, Desc: "edit", Footer: true},
			Memoized:    Binding{Keys: []string{"m"}, Desc: "memoized", Footer: true},
		},
		Raw: RawKeys{
			Leave:    Binding{Keys: []string{"F", "ctrl+f", "esc"}, HelpKey: "F or esc", Desc: "leaves"},
			Wrap:     Binding{Keys: []string{"w"}, Desc: "wrap"},
			PageDown: Binding{Keys: []string{"pgdown", "ctrl+d", "space"}},
		},
	}
}
