package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ficaa1/micko/internal/config"
	"github.com/ficaa1/micko/internal/ui/actions"
)

// Every command line that ends before the TUI starts exits with its code:
// 0 for a fast path, 2 for a usage error, 1 for a start that fails.
func TestRunExitCodes(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	oneProfile := write("one.yaml", "profiles:\n  dev:\n    server: https://argo.example.com\n")
	badSkin := write("skin.yaml", "profiles:\n  dev:\n    server: https://argo.example.com\n    skin: neon\n")
	missing := filepath.Join(dir, "none.yaml")

	cases := []struct {
		name string
		args []string
		want int
	}{
		{"login help", []string{"login", "--help"}, 0},
		{"version", []string{"--version"}, 0},
		{"help", []string{"--help"}, 0},
		{"allow-actions still parses", []string{"--allow-actions", "--version"}, 0},
		{"read-only", []string{"--read-only", "--version"}, 0},
		{"positional argument", []string{"stray-argument"}, 2},
		{"unknown flag", []string{"--nope"}, 2},
		{"unknown skin flag in the demo", []string{"--demo", "--skin", "neon"}, 2},
		{"unknown skin flag", []string{"--skin", "neon", "--config", missing}, 2},
		{"unknown mascot", []string{"--mascot=roof", "--version"}, 2},
		{"unknown skin in the file", []string{"--config", badSkin}, 1},
		{"profile not in the file", []string{"--config", oneProfile, "--profile", "missing"}, 1},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := run(c.args); got != c.want {
				t.Errorf("run(%q) = %d, want %d", c.args, got, c.want)
			}
		})
	}
}

// Only the two flags that name a destination connect; the rest change how a
// profile is used, not which one, so they leave the choice to the picker.
func TestOnlyADestinationFlagSkipsThePicker(t *testing.T) {
	cases := []struct {
		name            string
		profile, server string
		want            bool
	}{
		{name: "no flags", want: false},
		{name: "profile", profile: "dev", want: true},
		{name: "server", server: "https://argo.example.com", want: true},
		{name: "both", profile: "dev", server: "https://argo.example.com", want: true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := directConnect(c.profile, c.server); got != c.want {
				t.Errorf("directConnect(%q, %q) = %v, want %v", c.profile, c.server, got, c.want)
			}
		})
	}
}

// The demo reads no config file, so its skin is the flag or the default.
func TestTheDemoSkinIsTheFlag(t *testing.T) {
	for flag, want := range map[string]string{"": "default", "nord": "nord"} {
		if got := demoSkin(flag); got != want {
			t.Errorf("demoSkin(%q) = %q, want %q", flag, got, want)
		}
	}
}

// A frozen clock belongs to the demo alone, whose dataset is built from the
// same clock. A real run reads the wall clock, or every age on screen freezes.
func TestOnlyTheDemoGetsAFrozenClock(t *testing.T) {
	wall, demoClock := newClock(false)
	if demoClock != nil {
		t.Fatal("a real run was given the demo's frozen clock")
	}
	first := wall.Now()
	deadline := time.Now().Add(time.Second)
	for wall.Now().Equal(first) {
		if time.Now().After(deadline) {
			t.Fatal("the clock wired into a real run does not advance")
		}
	}

	demo, frozen := newClock(true)
	if frozen == nil {
		t.Fatal("the demo needs its own clock to generate the dataset")
	}
	if !demo.Now().Equal(frozen.Now()) {
		t.Fatal("the demo dataset and the views read different clocks")
	}
	if at := demo.Now(); !demo.Now().Equal(at) {
		t.Fatal("the demo clock moved on its own")
	}
}

// Actions are on unless --read-only turns them off; the demo never writes.
func TestActionsAreOnUnlessReadOnly(t *testing.T) {
	cases := []struct {
		name           string
		readOnly, demo bool
		want           actions.Options
	}{
		{"default", false, false, actions.Options{AllowActions: true}},
		{"read-only", true, false, actions.Options{ReadOnly: true}},
		{"demo", false, true, actions.Options{ReadOnly: true, Demo: true}},
		{"read-only demo", true, true, actions.Options{ReadOnly: true, Demo: true}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := actionOptions(c.readOnly, c.demo); got != c.want {
				t.Errorf("actionOptions(%v, %v) = %+v, want %+v", c.readOnly, c.demo, got, c.want)
			}
		})
	}
}

// A commit injected with -X, as the Makefile and the release workflow do, is
// the one --version reports.
func TestVersionReportsTheInjectedCommit(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the binary")
	}
	bin := filepath.Join(t.TempDir(), "micko.exe")
	build := exec.Command("go", "build", "-ldflags", "-X github.com/ficaa1/micko/internal/buildinfo.Commit=feedfac", "-o", bin, ".")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	out, err := exec.Command(bin, "--version").Output()
	if err != nil {
		t.Fatalf("--version: %v", err)
	}
	if !strings.Contains(string(out), "(feedfac)") {
		t.Errorf("--version = %q, want the injected commit feedfac", out)
	}
}

func TestLogin(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", dir)
	path := filepath.Join(dir, "config.yaml")
	data := []byte("currentProfile: dev\nprofiles:\n  dev:\n    server: https://dev.test/base\n    namespace: ns\n    authMode: sso\n  prod:\n    server: https://prod.test\n    namespace: ns\n    authMode: sso\n")
	data = append(data, []byte("  legacy:\n    webURL: https://ui.test\n    server: http://127.0.0.1:2746\n    namespace: ns\n    tokenEnv: OLD_TOKEN\n  local:\n    server: http://127.0.0.1:2746\n    namespace: ns\n    authMode: server\n")...)
	flags := []string{"--config", path, "--no-browser"}
	for _, tc := range []struct {
		name, profile, input, url string
		args                      []string
		want                      int
	}{
		{"upgrade token profile", "legacy", "v2:hidden\n", "https://ui.test/oauth2/redirect?redirect=/userinfo", append(flags, "legacy"), 0},
		{"missing browser address", "local", "", "", append(flags, "local"), 1},
		{"current profile", "dev", "\nexport ARGO_SERVER=dev.test\nexport ARGO_HTTP1=true\nexport ARGO_TOKEN='Bearer v2:hidden'\nargo list\n", "https://dev.test/base/oauth2/redirect?redirect=/base/userinfo", flags, 0},
		{"profile flag", "prod", "Bearer v2:hidden\n", "https://prod.test/oauth2/redirect?redirect=/userinfo", append(flags, "--profile", "prod"), 0},
		{"positional profile", "prod", "Bearer v2:hidden\n", "https://prod.test/oauth2/redirect?redirect=/userinfo", append(flags, "prod"), 0},
		{"positional before flags", "prod", "Bearer v2:hidden\n", "https://prod.test/oauth2/redirect?redirect=/userinfo", append([]string{"prod"}, flags...), 0},
		{"invalid paste", "prod", "Bearer v2:hidden\x01\n", "https://prod.test/oauth2/redirect?redirect=/userinfo", append(flags, "prod"), 1},
		{"both profile forms", "", "", "", append(flags, "--profile", "dev", "prod"), 2},
		{"too many profiles", "", "", "", append(flags, "prod", "dev"), 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.WriteFile(path, data, 0600); err != nil {
				t.Fatal(err)
			}
			in, err := os.CreateTemp(dir, "stdin")
			if err != nil {
				t.Fatal(err)
			}
			defer in.Close()
			if _, err := in.WriteString(tc.input); err != nil {
				t.Fatal(err)
			}
			if _, err := in.Seek(0, 0); err != nil {
				t.Fatal(err)
			}
			var out strings.Builder
			if got := login(tc.args, in, &out); got != tc.want {
				t.Fatalf("exit %d, want %d", got, tc.want)
			}
			if tc.want == 2 {
				if !strings.Contains(out.String(), "usage: micko login") {
					t.Fatal("invalid arguments did not show usage")
				}
				return
			}
			if tc.profile == "local" {
				if !strings.Contains(out.String(), "set webURL") || !strings.Contains(out.String(), "press P then e") {
					t.Fatal("missing instructions for configuring a browser address")
				}
				return
			}
			if strings.Contains(out.String(), "v2:hidden") {
				t.Fatal("login output exposed the pasted token")
			}
			for _, want := range []string{fmt.Sprintf("Signing in to %q", tc.profile), tc.url,
				"Open the URL above in your browser.", `/userinfo page, click "Copy to clipboard"`} {
				if !strings.Contains(out.String(), want) {
					t.Errorf("login output lacks %q", want)
				}
			}
			if tc.want == 0 {
				saved, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				cfg, err := config.Load(saved, config.Options{Profile: tc.profile})
				if err != nil {
					t.Fatal(err)
				}
				if cfg.AuthMode != "sso" || cfg.TokenEnv != "" || cfg.TokenFile != "" || cfg.SSO == nil {
					t.Fatal("saved profile did not select cached SSO credentials")
				}
				updated := fmt.Sprintf("Updated profile %q to authMode: sso in %s\n", tc.profile, path)
				if strings.Contains(out.String(), updated) != (tc.profile == "legacy") {
					t.Fatalf("unexpected profile update report: %s", out.String())
				}
				token, err := cfg.SSO.Token()
				if err != nil || token != "v2:hidden" || !strings.Contains(out.String(), fmt.Sprintf("Saved SSO token for %q to %s", cfg.ProfileName, filepath.Join(dir, "micko", "tokens"))) {
					t.Fatal("login did not save and report the selected profile's token")
				}
			}
		})
	}
}
