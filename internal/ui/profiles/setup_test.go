package profiles

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

// fakeSetup answers the wizard from fixed data and records what it was asked.
type fakeSetup struct {
	servers    []Server
	contextErr error
	// checks answers each probe in turn; the last one repeats.
	checks     []Outcome
	probed     []Draft
	saved      []string
	savedDraft Draft
}

func (f *fakeSetup) KubeContexts(context.Context) ([]string, string, error) {
	if f.contextErr != nil {
		return nil, "", f.contextErr
	}
	return []string{"kind-dev", "arn:aws:eks:eu-west-1:1:cluster/prod"}, "kind-dev", nil
}

func (f *fakeSetup) ArgoServers(context.Context, string) ([]Server, error) { return f.servers, nil }

func (f *fakeSetup) Namespaces(context.Context, string) ([]string, error) {
	return nil, errors.New(`namespaces is forbidden`)
}

func (f *fakeSetup) Probe(_ context.Context, d Draft) Check {
	f.probed = append(f.probed, d)
	out := f.checks[min(len(f.probed), len(f.checks))-1]

	return Check{Outcome: out, Draft: d}
}

func (f *fakeSetup) Save(name string, d Draft) ([]Item, error) {
	f.saved = append(f.saved, name)
	f.savedDraft = d
	return []Item{{Name: name}}, nil
}

// drive sends keys like keys does, but runs each wizard request to its reply
// at once, and returns only what leaves the dialog.
func drive(m *Model, cmd tea.Cmd, seq string) []tea.Msg {
	var out []tea.Msg
	run := func(cmd tea.Cmd) {
		for cmd != nil {
			msg := cmd()
			if r, ok := msg.(ReplyMsg); ok {
				cmd = m.Update(r)
				continue
			}
			out = append(out, msg)
			cmd = nil
		}
	}
	run(cmd)
	for _, k := range strings.Fields(seq) {
		key, ok := namedKeys[k]
		if !ok {
			key = tea.KeyPressMsg{Code: []rune(k)[0], Text: k}
		}
		run(m.Update(key))
	}
	return out
}

var argoServer = Server{Namespace: "argo", Name: "argo-server", Port: 2746}

// The wizard validates each choice and saves the completed profile.
func TestSetupWizard(t *testing.T) {
	cases := []struct {
		name     string
		items    []Item
		checks   []Outcome
		keys     string
		want     []string
		wantSave string
		// wantDraft is the saved draft, or the last draft probed.
		wantDraft Draft
		inSetup   bool
	}{
		{"no profiles: server auth", nil, []Outcome{Reachable}, "enter enter enter enter",
			[]string{"new profile"}, "kind-dev",
			Draft{Context: "kind-dev", Server: argoServer, Namespace: "argo", AuthMode: "server"}, false},
		{"from the list, an EKS context", []Item{{Name: "dev"}}, []Outcome{Reachable}, "down enter down enter enter enter enter",
			nil, "prod",
			Draft{Context: "arn:aws:eks:eu-west-1:1:cluster/prod", Server: argoServer, Namespace: "argo", AuthMode: "server"}, false},
		{"typed namespace", nil, []Outcome{Reachable}, "enter enter w f enter",
			[]string{"connected, no token needed", "profile name: kind-dev_", "auth       server"}, "",
			Draft{Context: "kind-dev", Server: argoServer, Namespace: "wf", AuthMode: "server"}, true},
		{"auth choices", nil, []Outcome{NeedsToken}, "enter enter enter",
			[]string{"kube — kubeconfig credentials", "sso — browser login via Argo /userinfo", "token — environment variable or token file", "server — no bearer token"}, "",
			Draft{Context: "kind-dev", Server: argoServer, Namespace: "argo", AuthMode: "server"}, true},
		{"kube by default", nil, []Outcome{NeedsToken, Reachable}, "enter enter enter enter enter",
			nil, "kind-dev", Draft{Context: "kind-dev", Server: argoServer, Namespace: "argo", AuthMode: "kube"}, false},
		{"sso", nil, []Outcome{NeedsToken}, "enter enter enter sso enter https://ui.test enter enter",
			nil, "kind-dev", Draft{Context: "kind-dev", Server: argoServer, Namespace: "argo", AuthMode: "sso", WebURL: "https://ui.test"}, false},
		{"sso URL missing scheme", nil, []Outcome{NeedsToken}, "enter enter enter sso enter ui.test enter enter",
			[]string{"auth       sso", "https://workflows.example.com", "Argo UI webURL: ui.test_", "HTTP(S) webURL required"}, "",
			Draft{Context: "kind-dev", Server: argoServer, Namespace: "argo", AuthMode: "server"}, true},
		{"sso URL with user information", nil, []Outcome{NeedsToken}, "enter enter enter sso enter https://user@ui.test enter",
			[]string{"Argo UI webURL: https://user@ui.test_", "omit user information, query and fragment"}, "",
			Draft{Context: "kind-dev", Server: argoServer, Namespace: "argo", AuthMode: "server"}, true},
		{"sso URL with query", nil, []Outcome{NeedsToken}, "enter enter enter sso enter https://ui.test?next=/w enter",
			[]string{"Argo UI webURL: https://ui.test?next=/w_", "omit user information, query and fragment"}, "",
			Draft{Context: "kind-dev", Server: argoServer, Namespace: "argo", AuthMode: "server"}, true},
		{"sso URL with fragment", nil, []Outcome{NeedsToken}, "enter enter enter sso enter https://ui.test#top enter",
			[]string{"Argo UI webURL: https://ui.test#top_", "omit user information, query and fragment"}, "",
			Draft{Context: "kind-dev", Server: argoServer, Namespace: "argo", AuthMode: "server"}, true},
		{"token", nil, []Outcome{NeedsToken, Reachable}, "enter enter enter token enter $ T O K enter",
			[]string{"connected with the token from $TOK"}, "",
			Draft{Context: "kind-dev", Server: argoServer, Namespace: "argo", AuthMode: "token", TokenEnv: "TOK"}, true},
		{"token from a file", nil, []Outcome{NeedsToken, Reachable}, "enter enter enter token enter / t enter enter",
			nil, "kind-dev",
			Draft{Context: "kind-dev", Server: argoServer, Namespace: "argo", AuthMode: "token", TokenFile: "/t"}, false},
		{"not a token source", nil, []Outcome{NeedsToken}, "enter enter enter token enter - enter",
			[]string{"the server wants a token", "give an environment variable name or an absolute file path"}, "",
			Draft{Context: "kind-dev", Server: argoServer, Namespace: "argo", AuthMode: "server"}, true},
		{"trust the certificate", nil, []Outcome{Untrusted, Reachable}, "enter enter enter t",
			[]string{"connected, no token needed"}, "",
			Draft{Context: "kind-dev", Server: argoServer, Namespace: "argo", AuthMode: "server", Insecure: true}, true},
		{"a CA file", nil, []Outcome{Untrusted, Reachable}, "enter enter enter c / c a enter",
			[]string{"connected"}, "",
			Draft{Context: "kind-dev", Server: argoServer, Namespace: "argo", AuthMode: "server", CAFile: "/ca"}, true},
		{"failed check, back to the namespace", nil, []Outcome{Failed}, "enter enter enter esc",
			[]string{"workflow namespace", "filter: _"}, "",
			Draft{Context: "kind-dev", Server: argoServer, Namespace: "argo", AuthMode: "server"}, true},
		{"no Argo Server in the context", nil, nil, "enter",
			[]string{"no Argo Server service found in kind-dev", "labels and names the Argo manifests"}, "", Draft{}, true},
		{"esc from the server list", nil, []Outcome{Reachable}, "enter esc",
			[]string{"kube context", "kind-dev  (current)"}, "", Draft{}, true},
		{"esc from the first step", []Item{{Name: "dev"}}, []Outcome{Reachable}, "down enter esc",
			[]string{"choose a profile", "  dev", "+ new profile"}, "", Draft{}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			setup := &fakeSetup{checks: c.checks}
			if c.checks != nil {
				setup.servers = []Server{argoServer}
			}
			m := testModel(c.items...)
			m.SetSize(76, 20)
			m.SetSetup(setup)
			out := drive(m, m.Open("", ""), c.keys)
			got := body(m)
			for _, w := range c.want {
				if !strings.Contains(got, w) {
					t.Errorf("dialog lacks %q:\n%s", w, got)
				}
			}
			var wantOut []tea.Msg
			if c.wantSave != "" {
				wantOut = []tea.Msg{SwitchMsg{Profile: c.wantSave}}
			}
			if c.wantSave == "" && len(setup.saved) != 0 || c.wantSave != "" && !reflect.DeepEqual(setup.saved, []string{c.wantSave}) {
				t.Errorf("saved %q, want %q", setup.saved, c.wantSave)
			}
			if !reflect.DeepEqual(out, wantOut) {
				t.Errorf("emitted %#v, want %#v", out, wantOut)
			}
			if c.wantDraft != (Draft{}) {
				if len(setup.probed) == 0 {
					t.Fatal("nothing was probed")
				}
				last := setup.probed[len(setup.probed)-1]
				if c.wantSave != "" {
					last = setup.savedDraft
				}
				if last != c.wantDraft {
					t.Errorf("draft %+v, want %+v", last, c.wantDraft)
				}
			}
			if m.InSetup() != c.inSetup {
				t.Errorf("in setup = %v, want %v", m.InSetup(), c.inSetup)
			}
		})
	}
}

// A reply to a request the reader stepped away from changes nothing.
func TestSetupDropsAbandonedReplies(t *testing.T) {
	setup := &fakeSetup{servers: []Server{argoServer}, checks: []Outcome{Reachable}}
	m := testModel()
	m.SetSetup(setup)
	drive(m, m.Open("", ""), "enter enter")
	probe := m.Update(namedKeys["enter"])
	m.Update(namedKeys["esc"])
	m.Update(probe())
	if got := body(m); !strings.Contains(got, "workflow namespace") || strings.Contains(got, "profile name") {
		t.Errorf("an abandoned probe moved the wizard on:\n%s", got)
	}
}
