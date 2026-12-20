package config

import (
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"
)

const yamlOneProfile = `
currentProfile: dev
refreshInterval: 5s
profiles:
  dev:
    server: https://argo.example.test/argo
    namespace: workflows
    tokenEnv: MICKO_TOKEN
`

const yamlTwoProfiles = `
currentProfile: dev
profiles:
  dev:
    server: https://dev.example.test/argo
    namespace: workflows
    tokenFile: /run/secrets/argo-dev-token
  prod:
    server: https://prod.example.test/argo
    namespace: prod-wf
    tokenEnv: PROD_TOKEN
`

// Server URLs reject unsafe transports and credential forms without exposing their values.
func TestLoadServerURLs(t *testing.T) {
	cases := []struct {
		name    string
		server  string
		wantErr string // substring of expected error; empty = valid
	}{
		{"userinfo rejected", "https://user:hunter2@argo.example.test/argo", "userinfo"},
		{"ftp scheme rejected", "ftp://argo.example.test", "scheme"},
		{"no host", "https:///argo", "host"},
		{"credential query rejected", "https://argo.example.test/?token=abc123", "credential"},
		{"password query rejected", "https://argo.example.test/?password=hunter2", "credential"},
		{"plain http non-loopback allowed", "http://argo.example.test", ""},
		{"valid https with base path", "https://argo.example.test/argo", ""},
		{"loopback http allowed", "http://127.0.0.1:2746", ""},
		{"localhost http allowed", "http://localhost:2746", ""},
		{"ipv6 loopback http allowed", "http://[::1]:2746", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			y := "currentProfile: dev\nprofiles:\n  dev:\n    server: \"" + c.server + "\"\n    namespace: workflows\n    tokenEnv: MICKO_TOKEN\n"
			_, err := Load([]byte(y), Options{})
			if c.wantErr == "" {
				if err != nil {
					t.Errorf("Load(%q) err = %v, want valid", c.server, err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), c.wantErr) {
				t.Errorf("Load(%q) err = %v, want substring %q", c.server, err, c.wantErr)
			}
			if err != nil && (strings.Contains(err.Error(), "hunter2") || strings.Contains(err.Error(), "abc123")) {
				t.Fatalf("error exposes credentials: %v", err)
			}
		})
	}
}

// Polling uses CLI, file or built-in defaults and rejects malformed or out-of-bounds durations.
func TestLoadRefreshInterval(t *testing.T) {
	base := `
currentProfile: dev
profiles:
  dev:
    server: https://argo.example.test
    namespace: workflows
    tokenEnv: MICKO_TOKEN
`
	cases := []struct {
		name     string
		fileInt  string
		optInt   time.Duration
		wantErr  string
		duration time.Duration
	}{
		{"unparseable file value", "refreshInterval: soon\n", 0, "refreshInterval", 0},
		{"below minimum", "refreshInterval: 200ms\n", 0, "out of bounds", 0},
		{"above maximum", "refreshInterval: 1h\n", 0, "out of bounds", 0},
		{"valid file value", "refreshInterval: 10s\n", 0, "", 10 * time.Second},
		{"CLI below minimum", "", 500 * time.Millisecond, "out of bounds", 0},
		{"CLI valid", "", 15 * time.Second, "", 15 * time.Second},
		{"built-in default", "", 0, "", 5 * time.Second},
		{"CLI overrides file", "refreshInterval: 10s\n", 15 * time.Second, "", 15 * time.Second},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cfg, err := Load([]byte(base+c.fileInt), Options{RefreshInterval: c.optInt})
			if c.wantErr == "" {
				if err != nil {
					t.Errorf("err = %v, want valid", err)
				}
				if cfg.RefreshInterval != c.duration {
					t.Errorf("refreshInterval = %v, want %v", cfg.RefreshInterval, c.duration)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), c.wantErr) {
				t.Errorf("err = %v, want substring %q", err, c.wantErr)
			}
		})
	}
}

// JournalEnabled defaults on unless the file explicitly disables the journal.
func TestJournalEnabled(t *testing.T) {
	cases := []struct {
		name string
		data string
		want bool
	}{
		{"no file", "", true},
		{"key absent", "currentProfile: dev\n", true},
		{"turned on", "journal: true\n", true},
		{"turned off", "journal: false\nprofiles: {}\n", false},
		{"broken file", "journal: [\n", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := JournalEnabled([]byte(tc.data)); got != tc.want {
				t.Errorf("JournalEnabled = %v, want %v", got, tc.want)
			}
		})
	}
	if _, err := Load([]byte("journal: false\n"+yamlOneProfile), Options{}); err != nil {
		t.Fatalf("Load with journal key: %v", err)
	}
}

// FileMascot defaults off; Load accepts known positions and rejects unknown ones.
func TestFileMascot(t *testing.T) {
	cases := []struct {
		name string
		data string
		want Mascot
	}{
		{"no file", "", MascotOff},
		{"key absent", "currentProfile: dev\n", MascotOff},
		{"turned on", "mascot: true\n", MascotPerch},
		{"perched", "mascot: perch\n", MascotPerch},
		{"on the floor", "mascot: floor\n", MascotFloor},
		{"turned off", "mascot: false\n", MascotOff},
		{"unknown spot", "mascot: ceiling\n", MascotOff},
		{"broken file", "mascot: [\n", MascotOff},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := FileMascot([]byte(tc.data)); got != tc.want {
				t.Errorf("FileMascot = %v, want %v", got, tc.want)
			}
		})
	}
	data := []byte("mascot: true\ncurrentProfile: dev\nprofiles:\n  dev:\n    server: https://argo.example.com\n    namespace: ns\n    tokenEnv: MICKO_TOKEN_MASCOT\n")
	if _, err := Load(data, Options{}); err != nil {
		t.Fatalf("Load with mascot set: %v", err)
	}
	bad := []byte(strings.Replace(string(data), "mascot: true", "mascot: ceiling", 1))
	if _, err := Load(bad, Options{}); err == nil || !strings.Contains(err.Error(), "floor") {
		t.Fatalf("Load with mascot: ceiling = %v, want an error naming the choices", err)
	}
}

// FileNotify keeps watched workflows on by default; Load rejects an unknown method.
func TestFileNotify(t *testing.T) {
	def := DefaultNotify()
	cases := []struct {
		name string
		data string
		want Notify
	}{
		{"no file", "", def},
		{"section absent", "currentProfile: dev\n", def},
		{"suspended on", "notifications:\n  suspended: true\n", Notify{Suspended: true, Watched: true, Via: def.Via, Sound: "Glass"}},
		{"watched off, sound only", "notifications:\n  watched: false\n  via: [sound]\n  sound: Ping\n", Notify{Via: []NotifyVia{NotifySound}, Sound: "Ping"}},
		{"terminal, clicks to Alacritty", "notifications:\n  via: [desktop, terminal]\n  activate: org.alacritty\n", Notify{Watched: true, Via: []NotifyVia{NotifyDesktop, NotifyTerminal}, Sound: "Glass", Activate: "org.alacritty"}},
		{"unknown method", "notifications:\n  suspended: true\n  via: [pager]\n", def},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := FileNotify([]byte(tc.data)); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("FileNotify = %+v, want %+v", got, tc.want)
			}
		})
	}
	data := []byte("notifications:\n  via: [pager]\ncurrentProfile: dev\nprofiles:\n  dev:\n    server: https://argo.example.com\n    namespace: ns\n    tokenEnv: MICKO_TOKEN_NOTIFY\n")
	if _, err := Load(data, Options{}); err == nil || !strings.Contains(err.Error(), "notifications.via") {
		t.Fatalf("Load with via: [pager] = %v, want an error naming the key", err)
	}
}

// Profile redaction overrides the file; the flag only enables it, including in demo mode.
func TestRedactValuesLayers(t *testing.T) {
	const top = "redactValues: true\n"
	const optOut = "    redactValues: false\n"
	const optIn = "    redactValues: true\n"
	cases := []struct {
		name string
		yaml string
		flag bool
		want bool
	}{
		{"unset", yamlOneProfile, false, false},
		{"top level", top + yamlOneProfile, false, true},
		{"profile opts in", yamlOneProfile + optIn, false, true},
		{"profile opts out of the top level", top + yamlOneProfile + optOut, false, false},
		{"flag", yamlOneProfile, true, true},
		{"flag beats a profile opt-out", top + yamlOneProfile + optOut, true, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cfg, err := Load([]byte(c.yaml), Options{RedactValues: c.flag})
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			if cfg.RedactValues != c.want {
				t.Errorf("RedactValues = %v, want %v", cfg.RedactValues, c.want)
			}
		})
	}
	demo, err := Load(nil, Options{Demo: true, RedactValues: true})
	if err != nil || !demo.RedactValues {
		t.Errorf("demo with --redact-values: RedactValues = %v, err = %v", demo.RedactValues, err)
	}
}

// Connection flags override the selected profile; an explicit profile overrides currentProfile.
func TestLoadLayers(t *testing.T) {
	cases := []struct {
		name, data                        string
		opts                              Options
		server, namespace, profile, token string
	}{
		{"server auth", strings.Replace(yamlOneProfile, "tokenEnv: MICKO_TOKEN", "authMode: server", 1), Options{}, "https://argo.example.test/argo", "workflows", "dev", ""},
		{"kube current context", "", Options{AuthMode: "kube", Server: "https://argo.test", Namespace: "workflows"}, "https://argo.test", "workflows", "", ""},
		{"SSO retains a direct kube context", strings.Replace(yamlOneProfile, "tokenEnv: MICKO_TOKEN", "authMode: sso\n    kubeContext: ctx", 1), Options{}, "https://argo.example.test/argo", "workflows", "dev", ""},
		{"kube direct context", strings.Replace(yamlOneProfile, "tokenEnv: MICKO_TOKEN", "authMode: kube\n    kubeContext: ctx", 1), Options{}, "https://argo.example.test/argo", "workflows", "dev", ""},
		{"sso CLI override", strings.Replace(yamlOneProfile, "tokenEnv: MICKO_TOKEN", "authMode: server", 1), Options{AuthMode: "sso"}, "https://argo.example.test/argo", "workflows", "dev", ""},
		{"explicit token auth", yamlOneProfile + "    authMode: token\n", Options{}, "https://argo.example.test/argo", "workflows", "dev", "MICKO_TOKEN"},
		{"profile", yamlOneProfile, Options{}, "https://argo.example.test/argo", "workflows", "dev", "MICKO_TOKEN"},
		{"connection flags", yamlOneProfile, Options{Server: "https://cli.example.test/argo", Namespace: "cli-ns"}, "https://cli.example.test/argo", "cli-ns", "dev", "MICKO_TOKEN"},
		{"profile flag", yamlTwoProfiles, Options{Profile: "prod"}, "https://prod.example.test/argo", "prod-wf", "prod", "PROD_TOKEN"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := Load([]byte(c.data), c.opts)
			if err != nil {
				t.Fatal(err)
			}
			if got.Server != c.server || got.Namespace != c.namespace || got.ProfileName != c.profile || got.TokenEnv != c.token || got.TokenFile != "" {
				t.Fatalf("connection = %+v, want server=%q namespace=%q profile=%q tokenEnv=%q and no tokenFile", got, c.server, c.namespace, c.profile, c.token)
			}
		})
	}
}

// Kubernetes reads require SSO and an explicit fallback context.
func TestSSOReadFallback(t *testing.T) {
	sso := strings.Replace(yamlOneProfile, "tokenEnv: MICKO_TOKEN", "authMode: sso", 1)
	forward := sso + "    kubeContext: tunnel\n    service: argo-server\n    remotePort: 2746\n"
	const fallback = "    fallbackKubeContext: personal\n"
	for _, c := range []struct {
		name, data       string
		opts             Options
		target, fallback string
	}{
		{"forward alone", forward, Options{}, "tunnel", ""},
		{"separate contexts", forward + fallback, Options{}, "tunnel", "personal"},
		{"blank context", forward + "    fallbackKubeContext: '   '\n", Options{}, "tunnel", ""},
		{"direct URL", sso + fallback, Options{}, "", "personal"},
		{"auth override", forward + fallback, Options{AuthMode: "server"}, "tunnel", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, err := Load([]byte(c.data), c.opts)
			if err != nil {
				t.Fatal(err)
			}
			if got.Target.Context != c.target || got.FallbackKubeContext != c.fallback {
				t.Fatalf("contexts = %q for forward, %q for fallback, want %q and %q", got.Target.Context, got.FallbackKubeContext, c.target, c.fallback)
			}
		})
	}
}

// Invalid profile and credential inputs fail before a session starts.
func TestLoadRejectedInputs(t *testing.T) {
	cases := []struct {
		name, data string
		opts       Options
		want       string
	}{
		{"kube with env", yamlOneProfile, Options{AuthMode: "kube"}, "authMode kube"},
		{"sso with env", yamlOneProfile, Options{AuthMode: "sso"}, "authMode sso"},
		{"kube with file", yamlTwoProfiles, Options{AuthMode: "kube"}, "authMode kube"},
		{"sso with file", yamlTwoProfiles, Options{AuthMode: "sso"}, "authMode sso"},
		{"sso without profile", "", Options{Server: "https://argo.test", Namespace: "ns", AuthMode: "sso"}, "named profile"},
		{"sso with loopback", strings.Replace(yamlOneProfile, "tokenEnv: MICKO_TOKEN", "authMode: sso", 1), Options{Server: "https://[::1]:2746"}, "requires webURL"},
		{"sso plain http", strings.Replace(yamlOneProfile, "tokenEnv: MICKO_TOKEN", "authMode: sso", 1), Options{Server: "http://example.test"}, "requires webURL"},
		{"sso invalid webURL", strings.Replace(yamlOneProfile, "tokenEnv: MICKO_TOKEN", "authMode: sso\n    webURL: file:///tmp", 1), Options{}, "HTTP(S) webURL"},
		{"kube incomplete forward", strings.Replace(yamlOneProfile, "tokenEnv: MICKO_TOKEN", "authMode: kube\n    service: svc", 1), Options{}, "target requires"},
		{"server auth with token", yamlOneProfile + "    authMode: server\n", Options{}, "authMode server"},
		{"invalid auth mode", yamlOneProfile + "    authMode: password\n", Options{}, "authMode must"},
		{"missing token source", strings.Replace(yamlOneProfile, "    tokenEnv: MICKO_TOKEN\n", "", 1), Options{}, "token source missing"},
		{"unknown profile", yamlTwoProfiles, Options{Profile: "nope"}, `profile "nope" not found`},
		{"missing namespace", strings.Replace(yamlOneProfile, "    namespace: workflows\n", "", 1), Options{}, "namespace missing"},
		{"missing server", strings.Replace(yamlOneProfile, "    server: https://argo.example.test/argo\n", "", 1), Options{}, "endpoint missing"},
		{"no file", "", Options{}, "endpoint missing"},
		{"profile secret conflict", yamlOneProfile + "    tokenFile: /run/secrets/token\n", Options{}, "mutually exclusive"},
		{"flag secret conflict", yamlOneProfile, Options{TokenFile: "/run/secrets/cli-token"}, "mutually exclusive"},
		{"relative token file", strings.Replace(yamlOneProfile, "tokenEnv: MICKO_TOKEN", "tokenFile: relative/path", 1), Options{}, "absolute path"},
		{"newline env", strings.Replace(yamlOneProfile, "MICKO_TOKEN", `"ARGO\nTOKEN"`, 1), Options{}, "newline"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := Load([]byte(c.data), c.opts)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("Load error = %v, want %q", err, c.want)
			}
		})
	}
}

// Forwarding targets the service namespace while the session stays in the
// workflow namespace, and may accept the server's self-signed certificate.
func TestLoadForwardTarget(t *testing.T) {
	for _, c := range []struct {
		name, extra, want string
		insecure          bool
	}{
		{"separate service namespace", "    serviceNamespace: argo-server-ns\n", "argo-server-ns", false},
		{"workflow namespace fallback", "", "workflows", false},
		{"self-signed certificate", "    insecureSkipTLSVerify: true\n", "workflows", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			data := yamlOneProfile + "    kubeContext: ctx\n    service: argo-server\n    remotePort: 2746\n" + c.extra
			got, err := Load([]byte(data), Options{})
			if err != nil {
				t.Fatal(err)
			}
			if got.Namespace != "workflows" || got.Target != (Target{Context: "ctx", Namespace: c.want, Service: "argo-server", RemotePort: 2746}) {
				t.Fatalf("workflow namespace=%q target=%+v, want workflows and ctx/%s/argo-server:2746", got.Namespace, got.Target, c.want)
			}
			if got.InsecureSkipTLSVerify != c.insecure {
				t.Fatalf("InsecureSkipTLSVerify = %v, want %v", got.InsecureSkipTLSVerify, c.insecure)
			}
		})
	}
	t.Run("direct URL with self-signed certificate", func(t *testing.T) {
		got, err := Load([]byte(yamlOneProfile+"    insecureSkipTLSVerify: true\n"), Options{})
		if err != nil {
			t.Fatal(err)
		}
		if !got.InsecureSkipTLSVerify {
			t.Fatal("InsecureSkipTLSVerify = false, want true")
		}
	})
}

// Existing conventional files are found; XDG supplies the default when no file exists.
func TestDefaultConfigPath(t *testing.T) {
	for _, c := range []struct {
		name          string
		xdg, existing bool
	}{
		{"existing conventional file", false, true}, {"XDG default", true, false},
		{"existing home file after missing XDG candidate", true, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			home := t.TempDir()
			homeKey := "HOME"
			if runtime.GOOS == "windows" {
				homeKey = "USERPROFILE"
			}
			t.Setenv(homeKey, home)
			t.Setenv("XDG_CONFIG_HOME", "")
			base := filepath.Join(home, ".config")
			if c.xdg {
				xdg := t.TempDir()
				t.Setenv("XDG_CONFIG_HOME", xdg)
				if !c.existing {
					base = xdg
				}
			}
			want := filepath.Join(base, "micko", "config.yaml")
			if c.existing {
				if err := os.MkdirAll(filepath.Dir(want), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(want, []byte("currentProfile: p\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			got, err := DefaultConfigPath()
			if err != nil {
				t.Fatal(err)
			}
			if got != want {
				t.Fatalf("DefaultConfigPath = %q, want %q", got, want)
			}
		})
	}
}

// The picker lists sorted summaries without validating connections, and accepts an absent file.
func TestListProfiles(t *testing.T) {
	cases := []struct {
		name, data, current string
		want                []ProfileSummary
		rejected            string // a listed profile Load refuses
	}{
		{"sorted profiles", `currentProfile: prod
profiles:
  prod:
    server: https://prod.example.com
    namespace: argo
  dev:
    server: https://dev.example.com
    namespace: workflows
`, "prod", []ProfileSummary{{"dev", "https://dev.example.com", "workflows"}, {"prod", "https://prod.example.com", "argo"}}, ""},
		{"invalid connection remains visible", `profiles:
  broken:
    namespace: argo
  good:
    server: https://argo.example.com
    namespace: argo
    tokenEnv: ARGO_TOKEN
`, "", []ProfileSummary{{"broken", "", "argo"}, {"good", "https://argo.example.com", "argo"}}, "broken"},
		{"absent file", "", "", nil, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, current, err := ListProfiles([]byte(c.data))
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, c.want) || current != c.current {
				t.Fatalf("ListProfiles = %+v, %q; want %+v, %q", got, current, c.want, c.current)
			}
			if c.rejected != "" {
				if _, err := Load([]byte(c.data), Options{Profile: c.rejected}); err == nil {
					t.Fatalf("Load accepted profile %q, want an error", c.rejected)
				}
			}
		})
	}
}

func TestUpdateProfile(t *testing.T) {
	data := []byte("# shared defaults\nskin: nord\n" + strings.Replace(yamlOneProfile, "namespace: workflows", "namespace: workflows # team namespace\n    extension: 42 # extra", 1) +
		"  # production settings\n  prod:\n    server: https://prod.test\n    namespace: production # workflows\n    authMode: server\n")
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	p, err := LoadProfile(data, "dev")
	if err != nil || p.AuthMode != "" || p.Skin != "" || p.TokenEnv != "MICKO_TOKEN" {
		t.Fatalf("raw dev profile = %+v, %v", p, err)
	}
	p.AuthMode = "sso"
	if err := UpdateProfile(path, "dev", p); err == nil || !strings.Contains(err.Error(), "tokenEnv") {
		t.Fatalf("conflicting credential sources: %v", err)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != string(data) {
		t.Fatal("validation failure changed the file")
	}
	p.TokenEnv = ""
	if err := UpdateProfile(path, "missing", p); err == nil {
		t.Fatal("update created a missing profile")
	}
	if err := UpdateProfile(path, "dev", p); err != nil {
		t.Fatal(err)
	}
	updated, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	wantProd, err := LoadProfile(data, "prod")
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]Profile{"dev": p, "prod": wantProd} {
		got, err := LoadProfile(updated, name)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("%s = %+v, %v; want %+v", name, got, err, want)
		}
	}
	for _, keep := range []string{"# shared defaults", "skin: nord", "# production settings", "# team namespace", "# workflows", "extension: 42 # extra", "currentProfile: dev"} {
		if !strings.Contains(string(updated), keep) {
			t.Errorf("update lost %q", keep)
		}
	}
}

func TestProfileNamesAndDefault(t *testing.T) {
	for _, tc := range []struct {
		name, current string
		mutate        func(string, Profile) error
		wantNames     []string
		wantDefault   string
		fail          bool
	}{
		{"rename default", "dev", func(path string, p Profile) error { return SaveProfile(path, "dev", "stage", p) }, []string{"prod", "stage"}, "stage", false},
		{"rename other", "prod", func(path string, p Profile) error { return SaveProfile(path, "dev", "stage", p) }, []string{"prod", "stage"}, "prod", false},
		{"name taken", "dev", func(path string, p Profile) error { return SaveProfile(path, "dev", "prod", p) }, nil, "", true},
		{"invalid name", "dev", func(path string, p Profile) error { return SaveProfile(path, "dev", "bad name", p) }, nil, "", true},
		{"set default", "dev", func(path string, _ Profile) error { return SetCurrentProfile(path, "prod") }, []string{"dev", "prod"}, "prod", false},
		{"clear default", "dev", func(path string, _ Profile) error { return SetCurrentProfile(path, "") }, []string{"dev", "prod"}, "", false},
		{"unknown default", "dev", func(path string, _ Profile) error { return SetCurrentProfile(path, "missing") }, nil, "", true},
		{"delete default", "dev", func(path string, _ Profile) error { return DeleteProfile(path, "dev") }, []string{"prod"}, "", false},
		{"delete other", "prod", func(path string, _ Profile) error { return DeleteProfile(path, "dev") }, []string{"prod"}, "prod", false},
		{"missing profile", "dev", func(path string, _ Profile) error { return DeleteProfile(path, "missing") }, nil, "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.yaml")
			before := []byte(strings.Replace(yamlOneProfile, "currentProfile: dev", "defaultName: &name "+tc.current+"\ncurrentProfile: *name", 1) + "  prod: {namespace: prod} # other profile\n")
			if err := os.WriteFile(path, before, 0600); err != nil {
				t.Fatal(err)
			}
			p, err := LoadProfile(before, "dev")
			if err != nil {
				t.Fatal(err)
			}
			p.Namespace = "renamed"
			err = tc.mutate(path, p)
			if (err != nil) != tc.fail {
				t.Fatalf("mutation error: %v", err)
			}
			after, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if tc.fail {
				if string(after) != string(before) {
					t.Fatal("failed mutation changed the file")
				}
				return
			}
			items, current, err := ListProfiles(after)
			if err != nil {
				t.Fatal(err)
			}
			var names []string
			for _, item := range items {
				names = append(names, item.Name)
				if item.Name == "stage" && item.Namespace != "renamed" {
					t.Errorf("renamed profile = %+v", item)
				}
			}
			if !reflect.DeepEqual(names, tc.wantNames) || current != tc.wantDefault || !strings.Contains(string(after), "# other profile") {
				t.Fatalf("unexpected config:\n%s", after)
			}
		})
	}
}

func TestGlobalSettings(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	off := false
	want := GlobalSettings{CurrentProfile: "dev", RefreshInterval: "7s", Skin: "nord", Mascot: "floor", Journal: &off, RedactValues: true, NotifySuspended: true, NotifyWatched: &off, NotifyVia: []NotifyVia{}, NotifySound: "Ping", NotifyActivate: "com.example.Terminal"}
	if got, err := LoadGlobalSettings(nil); err != nil || !reflect.DeepEqual(got, GlobalSettings{}) {
		t.Fatalf("absent file: %+v, %v", got, err)
	}
	const extra = "notifications:\n  custom: keep # delivery note\nother: keep\n"
	if err := os.WriteFile(path, []byte(yamlOneProfile+extra), 0600); err != nil {
		t.Fatal(err)
	}
	skins := []string{"nord", "default"}
	if err := UpdateGlobalSettings(path, want, skins); err != nil {
		t.Fatal(err)
	}
	read := func() []byte {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	saved := read()
	if got, err := LoadGlobalSettings(saved); err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("saved %+v, %v; want %+v", got, err, want)
	}
	for _, keep := range []string{"via: []", "journal: false", "watched: false", "custom: keep # delivery note", "other: keep", "tokenEnv: MICKO_TOKEN"} {
		if !strings.Contains(string(saved), keep) {
			t.Errorf("missing %q:\n%s", keep, saved)
		}
	}
	for _, invalid := range []GlobalSettings{{CurrentProfile: "unknown"}, {RefreshInterval: "abc"}, {RefreshInterval: "0s"}, {RefreshInterval: "999ms"}, {RefreshInterval: "11m"}, {Skin: "other"}, {Mascot: "roof"}, {NotifyVia: []NotifyVia{"email"}}} {
		if err := UpdateGlobalSettings(path, invalid, skins); err == nil || string(read()) != string(saved) {
			t.Fatalf("invalid edit %+v: %v", invalid, err)
		}
	}
	if err := UpdateGlobalSettings(path, GlobalSettings{}, skins); err != nil {
		t.Fatal(err)
	}
	data := read()
	if got, err := LoadGlobalSettings(data); err != nil || !reflect.DeepEqual(got, GlobalSettings{}) || !strings.Contains(string(data), "custom: keep") {
		t.Fatalf("cleared defaults: %s (%v)", data, err)
	}
	empty := filepath.Join(t.TempDir(), "config.yaml")
	if err := UpdateGlobalSettings(empty, GlobalSettings{}, skins); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(empty); err != nil || strings.TrimSpace(string(data)) != "{}" {
		t.Fatalf("empty config = %q, %v", data, err)
	}
}
