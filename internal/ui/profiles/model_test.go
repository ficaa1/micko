package profiles

import (
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/ficaa1/micko/internal/config"
	"github.com/ficaa1/micko/internal/ui/shared"
)

const configPath = "/home/x/.config/micko/config.yaml"

func testModel(items ...Item) *Model {
	m := New(shared.NewTheme(true))
	m.SetItems(items, configPath)
	return m
}

var namedKeys = map[string]tea.KeyPressMsg{
	"enter":     {Code: tea.KeyEnter},
	"esc":       {Code: tea.KeyEscape},
	"up":        {Code: tea.KeyUp},
	"down":      {Code: tea.KeyDown},
	"backspace": {Code: tea.KeyBackspace},
	"right":     {Code: tea.KeyRight},
	"left":      {Code: tea.KeyLeft},
	"space":     {Code: tea.KeySpace, Text: " "},
	"ctrl+u":    {Code: 'u', Mod: tea.ModCtrl},
	"ctrl+n":    {Code: 'n', Mod: tea.ModCtrl},
	"ctrl+p":    {Code: 'p', Mod: tea.ModCtrl},
}

// keys sends each space-separated key and returns every message they emitted.
func keys(m *Model, seq string) []tea.Msg {
	var msgs []tea.Msg
	for _, k := range strings.Fields(seq) {
		key, ok := namedKeys[k]
		if !ok {
			key = tea.KeyPressMsg{Code: []rune(k)[0], Text: k}
		}
		if cmd := m.Update(key); cmd != nil {
			msgs = append(msgs, cmd())
		}
	}
	return msgs
}

func body(m *Model) string { return ansi.Strip(strings.Join(m.BodyLines(), "\n")) }

// rows are the dialog's profile rows as drawn, the connected one starred.
func rows(m *Model) []string {
	var out []string
	for _, l := range strings.Split(body(m), "\n") {
		if l = strings.TrimRight(l, " "); strings.HasPrefix(l, "  ") || strings.HasPrefix(l, "* ") {
			out = append(out, l)
		}
	}
	return out
}

// Enter emits only a configured profile other than the connected one; typed
// text narrows the list and names nothing to connect to; esc and enter on the
// connected profile close.
func TestPicker(t *testing.T) {
	three := []Item{{Name: "dev"}, {Name: "prod"}, {Name: "Dev-EU"}}
	cases := []struct {
		name       string
		current    string
		cursor     string
		keys       string
		wantRows   []string
		wantSwitch string
		wantOpen   bool
	}{
		{"starts on the cursor profile", "", "prod", "", []string{"  dev", "  prod", "  Dev-EU"}, "", true},
		{"enter switches to the row", "dev", "dev", "down enter", nil, "prod", true},
		{"enter before the first connection connects", "", "prod", "enter", nil, "prod", true},
		{"enter on the connected profile closes", "dev", "dev", "enter", nil, "", false},
		{"up wraps", "dev", "dev", "up enter", nil, "Dev-EU", true},
		{"ctrl+n and ctrl+p", "dev", "dev", "ctrl+n ctrl+n ctrl+p enter", nil, "prod", true},
		{"typing narrows and keeps the mark", "dev", "dev", "/ d e v", []string{"* dev", "  Dev-EU"}, "", true},
		{"typing ignores case", "dev", "dev", "/ P R O", []string{"  prod"}, "", true},
		{"backspace widens", "dev", "dev", "/ p r o backspace backspace backspace", []string{"* dev", "  prod", "  Dev-EU"}, "", true},
		{"typed text that matches nothing connects nothing", "dev", "dev", "/ z z z enter enter", []string{}, "", false},
		{"vim navigation", "dev", "dev", "k j j enter", nil, "prod", true},
		{"filter enter keeps selection", "dev", "dev", "/ p enter enter", nil, "prod", true},
		{"esc clears applied filter", "dev", "dev", "/ p enter esc", []string{"* dev", "  prod", "  Dev-EU"}, "", true},
		{"typing outside filter keeps rows", "dev", "dev", "p", []string{"* dev", "  prod", "  Dev-EU"}, "", true},
		{"esc closes", "dev", "dev", "down esc", nil, "", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			m := testModel(three...)
			m.Open(c.current, c.cursor)
			var want []tea.Msg
			if c.wantSwitch != "" {
				want = []tea.Msg{SwitchMsg{Profile: c.wantSwitch}}
			}
			if got := keys(m, c.keys); !reflect.DeepEqual(got, want) {
				t.Errorf("messages = %#v, want %#v", got, want)
			}
			if m.IsOpen() != c.wantOpen {
				t.Errorf("open = %v, want %v", m.IsOpen(), c.wantOpen)
			}
			if c.wantRows != nil && !slices.Equal(rows(m), c.wantRows) {
				t.Errorf("rows = %q, want %q", rows(m), c.wantRows)
			}
		})
	}
}

// Every state of the dialog says what it is: rows that tell clusters apart, a
// missing file with where to write one, a config error, a filter with no
// match, a running reconnection and a reopened picker.
func TestStates(t *testing.T) {
	cases := []struct {
		name  string
		items []Item
		setup func(*Model)
		want  []string
		not   []string
	}{
		{"rows identify the cluster", []Item{
			{Name: "dev", Server: "https://argo.dev", Namespace: "argo"},
			{Name: "production", Server: "https://argo.prod.example", Namespace: "wf"},
		}, func(m *Model) { m.Open("", "dev") }, []string{
			"choose a profile",
			"  dev         https://argo.dev           ns=argo",
			"  production  https://argo.prod.example  ns=wf",
			configPath,
		}, nil},
		{"no profiles", nil, func(m *Model) { m.Open("", "") }, []string{
			"no profiles configured", "write them to:\n  " + configPath,
			"  profiles:\n    dev:\n      server: https://argo.example.com\n      namespace: argo\n      tokenEnv: ARGO_TOKEN",
			"micko --demo looks around without a cluster",
		}, nil},
		{"config error", nil, func(m *Model) { m.SetError("profiles: not a map"); m.Open("", "") },
			[]string{"config: profiles: not a map", "no profiles configured"}, nil},
		{"no match", []Item{{Name: "dev"}}, func(m *Model) { m.Open("dev", "dev"); keys(m, "/ z z z") },
			[]string{"switch profile — current: dev", "filter: zzz_", "no profile matches zzz"}, []string{"* dev"}},
		{"connecting", []Item{{Name: "dev"}, {Name: "prod"}}, func(m *Model) { m.Open("dev", "dev"); m.SetConnecting("prod") },
			[]string{"connecting to prod…", "a port-forward can take a few seconds"}, []string{"filter:"}},
		{"reopened", []Item{{Name: "dev"}, {Name: "prod"}}, func(m *Model) {
			m.Open("dev", "dev")
			keys(m, "/ p r o")
			m.Close()
			m.Open("dev", "dev")
		}, []string{"* dev", "  prod"}, []string{"filter:"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			m := testModel(c.items...)
			c.setup(m)
			got := body(m)
			for _, want := range c.want {
				if !strings.Contains(got, want) {
					t.Errorf("dialog lacks %q:\n%s", want, got)
				}
			}
			for _, bad := range c.not {
				if strings.Contains(got, bad) {
					t.Errorf("dialog shows %q:\n%s", bad, got)
				}
			}
		})
	}
}

// The footer offers only what the keys do: quit before the first connection,
// cancel after it, and nothing while a reconnection runs, when every key is
// ignored.
func TestHintsAndConnecting(t *testing.T) {
	cases := []struct {
		name       string
		current    string
		connecting string
		want       string
	}{
		{"before the first connection", "", "", "↑↓ move  enter connect  / filter  esc quit"},
		{"connected", "dev", "", "↑↓ move  enter switch  / filter  esc cancel"},
		{"connecting", "dev", "prod", "connecting to prod…"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			m := testModel(Item{Name: "dev"}, Item{Name: "prod"})
			m.Open(c.current, "dev")
			if c.connecting != "" {
				m.SetConnecting(c.connecting)
			}
			if got := m.Hints(); got != c.want {
				t.Errorf("Hints() = %q, want %q", got, c.want)
			}
		})
	}

	for _, seq := range []string{"enter", "down enter", "up enter", "p r o d enter", "esc", "down esc"} {
		t.Run("while connecting "+seq, func(t *testing.T) {
			m := testModel(Item{Name: "dev"}, Item{Name: "prod"})
			m.Open("dev", "dev")
			if msgs := keys(m, "down enter"); len(msgs) != 1 {
				t.Fatalf("enter on prod emitted %#v, want one switch", msgs)
			}
			m.SetConnecting("prod")
			for _, k := range strings.Fields(seq) {
				if msgs := keys(m, k); msgs != nil || !m.IsOpen() || !m.Connecting() {
					t.Fatalf("%s acted: emitted %#v, open %v, connecting %v", k, msgs, m.IsOpen(), m.Connecting())
				}
			}
		})
	}
}

type memoryEditor struct {
	profile  config.Profile
	settings config.GlobalSettings
	deleted  string
	err      error
}

func (e *memoryEditor) LoadProfile(string) (config.Profile, error) { return e.profile, nil }
func (e *memoryEditor) Skins() []string                            { return []string{"nord", "dracula"} }
func (e *memoryEditor) SaveProfile(oldName, name string, p config.Profile) ([]Item, string, error) {
	if e.err != nil {
		return nil, "", e.err
	}
	e.profile = p
	return []Item{{Name: "dev"}, {Name: name, Namespace: p.Namespace}}, e.settings.CurrentProfile, nil
}

func (e *memoryEditor) SetDefaultProfile(name string) (string, error) {
	e.settings.CurrentProfile = name
	return name, nil
}
func (e *memoryEditor) DeleteProfile(name string) ([]Item, string, error) {
	e.deleted = name
	return []Item{{Name: "dev"}}, "", nil
}
func (e *memoryEditor) LoadSettings() (config.GlobalSettings, []string, error) {
	return e.settings, []string{"dev", "prod"}, e.err
}
func (e *memoryEditor) UpdateSettings(s config.GlobalSettings) (SettingsSnapshot, error) {
	if e.err != nil {
		return SettingsSnapshot{}, e.err
	}
	e.settings = s
	return SettingsSnapshot{CurrentProfile: s.CurrentProfile, Skin: s.Skin}, nil
}

func TestEditProfile(t *testing.T) {
	for _, size := range []struct {
		name          string
		width, height int
	}{
		{"compact", 76, 8}, {"standard", 76, 18}, {"large", 116, 32},
	} {
		t.Run(size.name, func(t *testing.T) {
			m := testModel(Item{Name: "dev"}, Item{Name: "prod"})
			m.SetSize(size.width, size.height)
			store := &memoryEditor{profile: config.Profile{TokenEnv: "PROD_TOKEN", Namespace: "old"}}
			m.SetEditor(store)
			m.Open("dev", "dev")
			keys(m, "/")
			m.Update(tea.PasteMsg{Content: "prod"})
			if !strings.Contains(body(m), "filter: prod_") || m.Hints() != "type to filter  enter done  esc clear" {
				t.Fatalf("filter: %s (%s)", body(m), m.Hints())
			}
			keys(m, "enter")
			if strings.Contains(body(m), "prod_") || !strings.Contains(m.Hints(), "e edit") {
				t.Fatalf("applied filter: %s (%s)", body(m), m.Hints())
			}
			keys(m, "e")
			if !strings.Contains(body(m), "PROD_TOKEN") || !strings.Contains(body(m), "tokenFile") {
				t.Fatalf("implicit token profile: %s", body(m))
			}
			keys(m, "enter ctrl+u stage enter j right")
			if strings.Contains(body(m), "tokenEnv") || !strings.Contains(body(m), "server") {
				t.Fatal("cycling away from token kept its credential fields")
			}
			keys(m, "right space")
			if !strings.Contains(body(m), "fallbackKubeContext") || !strings.Contains(body(m), "(off)") {
				t.Fatalf("SSO read fallback should default to off: %s", body(m))
			}
			keys(m, "j enter personal enter")
			keys(m, "j enter")
			m.Update(tea.PasteMsg{Content: "https://argo.test"})
			keys(m, "enter j j enter ctrl+u n e w backspace w enter")
			keys(m, "enter ctrl+u x esc")
			keys(m, "j enter")
			m.Update(tea.PasteMsg{Content: " x, y ,x, ,"})
			keys(m, "enter j j j j enter")
			m.Update(tea.PasteMsg{Content: "65536"})
			keys(m, "enter esc")
			if !strings.Contains(body(m), "1 to 65535") || !strings.Contains(body(m), "65536") || !strings.Contains(m.Hints(), "esc again to discard") {
				t.Fatalf("invalid port: %s (%s)", body(m), m.Hints())
			}
			keys(m, "enter ctrl+u 2746 enter j j enter j")
			cosmetic := keys(m, "right")
			if !reflect.DeepEqual(cosmetic, []tea.Msg{ProfileCosmeticMsg{Profile: "prod", Skin: "nord"}}) || store.profile.Skin != "nord" || m.edit == nil {
				t.Fatalf("cosmetic skin auto-save: %v, %+v", cosmetic, store.profile)
			}
			keys(m, "j")
			show := false
			cosmetic = keys(m, "left")
			if !reflect.DeepEqual(cosmetic, []tea.Msg{ProfileCosmeticMsg{Profile: "prod", Skin: "nord", RedactValues: &show}}) || store.profile.RedactValues == nil || *store.profile.RedactValues {
				t.Fatalf("cosmetic redact auto-save: %v, %+v", cosmetic, store.profile)
			}
			keys(m, "j enter")
			m.Update(tea.PasteMsg{Content: "jq ."})
			if !strings.Contains(body(m), "jq ._") || len(m.BodyLines()) > size.height || !strings.Contains(m.Hints(), "esc revert") {
				t.Fatalf("editing last field: %s", body(m))
			}
			keys(m, "enter")
			if !strings.Contains(m.Hints(), "esc save & back") {
				t.Fatalf("dirty hints: %s", m.Hints())
			}
			got := keys(m, "esc")
			if !reflect.DeepEqual(got, []tea.Msg{EditedMsg{OldProfile: "prod", Profile: "stage"}}) || m.Selected() != "stage" || !strings.Contains(body(m), "ns=new") {
				t.Fatalf("saved picker: %v, %s", got, body(m))
			}
			want := config.Profile{
				AuthMode: "sso", FallbackKubeContext: "personal", Namespace: "new", WebURL: "https://argo.test",
				Namespaces: []string{"x", "y"}, RemotePort: 2746, InsecureSkipTLSVerify: true,
				Skin: "nord", RedactValues: &show, PipeCommand: "jq .",
			}
			if !reflect.DeepEqual(store.profile, want) {
				t.Fatalf("stored profile = %+v, want %+v", store.profile, want)
			}
			// A failed save on exit keeps the editor open; a second esc discards.
			store.err = errors.New("config is locked")
			keys(m, "e j left esc")
			if !strings.Contains(body(m), "config is locked") || m.edit == nil {
				t.Fatalf("failed exit save: %s", body(m))
			}
			keys(m, "esc")
			store.err = nil
			if store.profile.AuthMode != "sso" || m.edit != nil || !m.IsOpen() {
				t.Fatal("second esc did not discard failed changes")
			}
			keys(m, "e j left")
			if strings.Contains(body(m), "fallbackKubeContext") {
				t.Fatal("kube profile still offers the SSO fallback context")
			}
			keys(m, "esc")
			if store.profile.AuthMode != "kube" || store.profile.FallbackKubeContext != "" {
				t.Fatal("switching away from SSO kept the fallback context")
			}
		})
	}
}

func TestFallbackContextPicker(t *testing.T) {
	const prod = "arn:aws:eks:eu-west-1:1:cluster/prod"
	open := func(height int, saved string, discoveryErr error) (*Model, *memoryEditor, tea.Cmd) {
		m := testModel(Item{Name: "prod"})
		m.SetSize(76, height)
		store := &memoryEditor{profile: config.Profile{AuthMode: "sso", FallbackKubeContext: saved}}
		m.SetEditor(store)
		m.SetSetup(&fakeSetup{contextErr: discoveryErr})
		drive(m, m.Open("", ""), "e j j")
		return m, store, m.Update(namedKeys["enter"])
	}
	for _, c := range []struct {
		name, saved  string
		discoveryErr error
		keys, want   string
	}{
		{"no implicit current context", "", nil, "enter", ""},
		{"filter", "", nil, "PROD enter", prod},
		{"move", "", nil, "ctrl+n enter", "kind-dev"},
		{"off", "kind-dev", nil, "up enter", ""},
		{"keep unlisted", "personal", nil, "enter", "personal"},
		{"cancel", "personal", nil, "dev esc", "personal"},
		{"manual despite partial match", "", nil, "kind down enter", "kind"},
		{"manual without kubectl", "", errors.New("kubectl unavailable"), "personal enter", "personal"},
	} {
		t.Run(c.name, func(t *testing.T) {
			m, store, discover := open(8, c.saved, c.discoveryErr)
			drive(m, discover, "")
			got := body(m)
			if !strings.Contains(got, "(off)") || !strings.Contains(m.Hints(), "filter") {
				t.Fatalf("fallback picker: %s (%s)", got, m.Hints())
			}
			if c.discoveryErr == nil && (!strings.Contains(got, "kind-dev  (current)") || !strings.Contains(got, prod)) {
				t.Fatalf("missing contexts: %s", got)
			}
			if c.discoveryErr != nil && !strings.Contains(got, c.discoveryErr.Error()) {
				t.Fatalf("missing discovery error: %s", got)
			}
			drive(m, nil, c.keys+" esc")
			if m.edit != nil || store.profile.FallbackKubeContext != c.want {
				t.Fatalf("saved %q, want %q; dialog: %s", store.profile.FallbackKubeContext, c.want, body(m))
			}
		})
	}

	t.Run("edit during discovery", func(t *testing.T) {
		m, store, abandoned := open(18, "", nil)
		keys(m, "esc")
		pending := m.Update(namedKeys["enter"])
		if abandoned == nil || pending == nil {
			t.Fatal("opening the picker did not start context discovery")
		}
		m.Update(tea.PasteMsg{Content: "personal"})
		m.Update(abandoned())
		if got := body(m); !strings.Contains(got, "personal_") || !strings.Contains(got, "reading the kubeconfig") {
			t.Fatalf("stale discovery changed the new picker: %s", got)
		}
		keys(m, "enter esc")
		m.Update(pending())
		if m.edit != nil || store.profile.FallbackKubeContext != "personal" || !strings.Contains(body(m), "choose a profile") {
			t.Fatalf("manual input while waiting: %s", body(m))
		}
	})

	t.Run("keep the selected name when discovery finishes", func(t *testing.T) {
		for _, height := range []int{4, 5, 18} {
			m, store, pending := open(height, "", nil)
			m.Update(tea.PasteMsg{Content: "kind"})
			m.Update(pending())
			drive(m, nil, "enter enter up")
			if got := body(m); !strings.Contains(got, "(off)") || len(m.BodyLines()) > height {
				t.Fatalf("height %d: off row out of view: %s", height, got)
			}
			keys(m, "up")
			if got := body(m); !strings.Contains(got, prod) || len(m.BodyLines()) > height {
				t.Fatalf("height %d: last context out of view: %s", height, got)
			}
			keys(m, "esc esc")
			if store.profile.FallbackKubeContext != "kind" {
				t.Fatalf("discovery changed the selected name to %q", store.profile.FallbackKubeContext)
			}
		}
	})
}

func TestManageProfiles(t *testing.T) {
	for _, tc := range []struct {
		keys, deleted, def string
		msg                tea.Msg
	}{
		{"d", "", "prod", DefaultChangedMsg{Profile: "prod"}},
		{"d d", "", "", DefaultChangedMsg{}},
		{"x n", "", "", nil}, {"x esc", "", "", nil},
		{"x y", "prod", "", DeletedMsg{Profile: "prod"}},
		{"j x y", "", "", nil}, {"j d", "", "", nil},
		{"j g", "", "", OpenSettingsMsg{}},
	} {
		t.Run(tc.keys, func(t *testing.T) {
			m := testModel(Item{Name: "dev"}, Item{Name: "prod"})
			store := &memoryEditor{}
			m.SetEditor(store)
			m.SetSetup(&fakeSetup{})
			m.Open("dev", "prod")
			var msgs []tea.Msg
			for _, k := range strings.Fields(tc.keys) {
				msgs = append(msgs, keys(m, k)...)
				if k == "x" && m.Selected() == "prod" && (!strings.Contains(body(m), `delete profile "prod"?`) || !strings.Contains(m.Hints(), "n/esc cancel")) {
					t.Fatal("missing confirmation")
				}
			}
			var last tea.Msg
			if len(msgs) > 0 {
				last = msgs[len(msgs)-1]
			}
			if !reflect.DeepEqual(last, tc.msg) || store.deleted != tc.deleted || store.settings.CurrentProfile != tc.def || !m.IsOpen() || m.deleting != "" {
				t.Fatalf("after %s: %v, %s", tc.keys, last, body(m))
			}
			if strings.Contains(body(m), "(default)") != (tc.def != "") || (tc.deleted != "" && strings.Contains(body(m), "prod")) {
				t.Fatalf("picker: %s", body(m))
			}
		})
	}
}

func TestSettingsEditor(t *testing.T) {
	for _, height := range []int{4, 8, 24} {
		m := testModel(Item{Name: "dev"}, Item{Name: "prod"})
		m.SetSize(70, height)
		store := &memoryEditor{settings: config.GlobalSettings{NotifyVia: []config.NotifyVia{config.NotifySound}}}
		m.SetEditor(store)
		m.Open("dev", "dev")
		if err := m.OpenSettings(); err != nil {
			t.Fatal(err)
		}
		keys(m, "right j enter")
		m.Update(tea.PasteMsg{Content: "15s"})
		keys(m, "enter j")
		skinMsg := keys(m, "right")
		if len(skinMsg) != 1 || store.settings.Skin != "nord" || m.edit == nil {
			t.Fatalf("height %d: skin did not auto-save live: %v, %+v", height, skinMsg, store.settings)
		}
		if snap, ok := skinMsg[0].(SettingsSnapshot); !ok || !snap.Cosmetic || snap.Skin != "nord" {
			t.Fatalf("height %d: unexpected cosmetic snapshot %#v", height, skinMsg[0])
		}
		keys(m, "j left j space j space j space j space j j space j j j enter")
		m.Update(tea.PasteMsg{Content: "Ping"})
		keys(m, "enter j enter")
		m.Update(tea.PasteMsg{Content: "com.example.Terminal"})
		if !strings.Contains(body(m), "com.example.Terminal_") || len(m.BodyLines()) > height {
			t.Fatalf("height %d: %s", height, body(m))
		}
		keys(m, "enter")
		store.err = errors.New("invalid refresh interval")
		keys(m, "esc")
		if !strings.Contains(body(m), "invalid refresh interval") || m.edit == nil {
			t.Fatal("failed save lost warning or editor")
		}
		keys(m, "enter ctrl+u")
		if strings.Contains(body(m), "invalid refresh interval") {
			t.Fatal("editing retained warning")
		}
		keys(m, "esc")
		store.err = nil
		got := keys(m, "esc")
		off := false
		want := config.GlobalSettings{CurrentProfile: "dev", RefreshInterval: "15s", Skin: "nord", Mascot: "floor", Journal: &off, RedactValues: true, NotifySuspended: true, NotifyWatched: &off, NotifyVia: []config.NotifyVia{}, NotifySound: "Ping", NotifyActivate: "com.example.Terminal"}
		if !reflect.DeepEqual(store.settings, want) || len(got) != 1 || m.edit != nil || !m.IsOpen() {
			t.Fatalf("height %d: %+v, %v", height, store.settings, got)
		}
	}
}
