package auth

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestSSOTokenCache(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", dir)
	sso, err := NewSSO("../prod", "https://ui.test/argo/", "http://127.0.0.1:2746")
	if err != nil {
		t.Fatal(err)
	}
	if sso.LoginURL != "https://ui.test/argo/oauth2/redirect?redirect=/argo/userinfo" {
		t.Fatalf("unexpected login URL %q", sso.LoginURL)
	}
	if _, err := sso.Token(); err == nil || !strings.Contains(err.Error(), "micko login") {
		t.Fatal("an empty cache should explain how to log in")
	}

	var prev os.FileInfo
	last := ""
	for _, tc := range []struct{ name, paste, want string }{
		{"clipboard", "export ARGO_SERVER='ui.test:443'\r\nexport ARGO_TOKEN='Bearer v2:first'\r\nexport ARGO_NAMESPACE=argo\r\nargo list", "v2:first"},
		{"double quoted", `ARGO_TOKEN="beARer v2:second"`, "v2:second"},
		{"unquoted", "ARGO_TOKEN=v2:third", "v2:third"},
		{"raw", " v2:fourth \n", "v2:fourth"},
		{"quoted bearer", "  'Bearer v2:fifth'  ", "v2:fifth"},
		{"empty", " ", ""},
		{"empty assignment", "export ARGO_TOKEN='Bearer '", ""},
		{"embedded control", "export ARGO_TOKEN='Bearer v2:secret\x1bX'", ""},
		{"multiline raw", "Bearer v2:secret\nmore", ""},
		{"incomplete quote", "export ARGO_TOKEN='Bearer v2:secret", ""},
		{"shell substitution", "export ARGO_TOKEN=$(secret)", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path, err := sso.Save(tc.paste)
			if tc.want == "" {
				if err == nil || strings.Contains(err.Error(), "secret") {
					t.Fatal("invalid input should fail with a secret-free error")
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
				if filepath.Dir(path) != filepath.Join(dir, "micko", "tokens") {
					t.Fatal("cache file outside token directory")
				}
				info, err := os.Stat(path)
				if err != nil {
					t.Fatal(err)
				}
				parent, err := os.Stat(filepath.Dir(path))
				if err != nil {
					t.Fatal(err)
				}
				if runtime.GOOS != "windows" {
					if info.Mode().Perm() != 0o600 || parent.Mode().Perm() != 0o700 {
						t.Fatalf("file %v and directory %v must be owner-only", info.Mode(), parent.Mode())
					}
					if prev != nil && os.SameFile(prev, info) {
						t.Fatal("token file was overwritten in place")
					}
				}
				prev, last = info, tc.want
			}
			if got, err := sso.Token(); err != nil || got != last {
				t.Fatalf("cache did not retain the last valid credential: %v", err)
			}
		})
	}
	for _, tc := range []struct{ profile, server string }{
		{"another", "http://127.0.0.1:2746"}, {"../prod", "https://other.test"},
	} {
		other, err := NewSSO(tc.profile, "https://ui.test/argo/", tc.server)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := other.Token(); err == nil {
			t.Fatal("a different connection inherited the cached token")
		}
	}
}
