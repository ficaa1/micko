package auth

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/ficaa1/micko/internal/privatefile"
)

// BearerToken returns the credential without its HTTP authentication scheme.
func BearerToken(s string) string {
	s = strings.TrimSpace(s)
	if strings.EqualFold(s, "Bearer") {
		return ""
	}
	if len(s) >= 7 && strings.EqualFold(s[:7], "Bearer ") {
		return strings.TrimSpace(s[7:])
	}
	return s
}

type SSO struct {
	LoginURL string
	profile  string
	cacheKey string
}

func NewSSO(profile, webURL, server string) (*SSO, error) {
	if strings.TrimSpace(profile) == "" {
		return nil, errors.New("authMode sso requires a named profile")
	}
	base := webURL
	if base == "" {
		base = server
	}
	u, err := ParseSSOWebURL(base)
	if err != nil {
		return nil, err
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	ip, _ := netip.ParseAddr(host)
	if webURL == "" && (u.Scheme != "https" || host == "localhost" || strings.HasSuffix(host, ".localhost") || ip.Unmap().IsLoopback()) {
		return nil, errors.New("authMode sso requires webURL when server is loopback or uses plain HTTP")
	}
	redirect := strings.TrimSuffix(u.Path, "/") + "/userinfo"
	u = u.JoinPath("oauth2/redirect")
	u.RawQuery = "redirect=" + redirect
	// Profiles with the same name can point at different servers across config files.
	key := sha256.Sum256([]byte(profile + "\x00" + server + "\x00" + u.String()))
	return &SSO{LoginURL: u.String(), profile: profile, cacheKey: fmt.Sprintf("%x", key)}, nil
}

// ParseSSOWebURL validates the browser address used for SSO.
func ParseSSOWebURL(base string) (*url.URL, error) {
	u, err := url.Parse(base)
	if err != nil || u.Hostname() == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return nil, errors.New("HTTP(S) webURL required (e.g. https://argo.example.com)")
	}
	if u.User != nil || u.ForceQuery || u.RawQuery != "" || strings.Contains(base, "#") {
		return nil, errors.New("omit user information, query and fragment from the URL")
	}
	return u, nil
}

var (
	tokenAssignment = regexp.MustCompile(`(?m)^[ \t]*(?:export[ \t]+)?ARGO_TOKEN=([^\r\n]*)\r?$`)
	tokenValue      = regexp.MustCompile(`^[A-Za-z0-9._~+/:\-]+=*$`)
	errPaste        = errors.New("paste the ARGO_TOKEN assignment from /userinfo or a bearer token")
)

// ParseSSOToken reads a bearer token or an Argo /userinfo clipboard block.
func ParseSSOToken(input string) (string, error) {
	s := strings.TrimSpace(input)
	if match := tokenAssignment.FindStringSubmatch(s); match != nil {
		s = strings.TrimSpace(match[1])
	}
	if len(s) >= 2 && (s[0] == '"' || s[0] == '\'') && s[len(s)-1] == s[0] {
		s = s[1 : len(s)-1]
	}
	s = BearerToken(s)
	if s == "v2:" || !tokenValue.MatchString(s) {
		return "", errPaste
	}
	return s, nil
}

func (s *SSO) path() (string, error) {
	dir := os.Getenv("XDG_CACHE_HOME")
	if !filepath.IsAbs(dir) {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		dir = filepath.Join(home, ".cache")
	}
	return filepath.Join(dir, "micko", "tokens", s.cacheKey), nil
}

func (s *SSO) Token() (string, error) {
	path, err := s.path()
	if err != nil {
		return "", err
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("no cached SSO token for %q; use :login or run micko login --profile %q", s.profile, s.profile)
	}
	if err != nil {
		return "", err
	}
	return ParseSSOToken(string(data))
}

func (s *SSO) Save(paste string) (string, error) {
	token, err := ParseSSOToken(paste)
	if err != nil {
		return "", err
	}
	path, err := s.path()
	if err != nil {
		return "", err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	tmp, err := privatefile.WriteTemp(dir, ".token-*", []byte(token))
	if err != nil {
		return "", err
	}
	defer os.Remove(tmp)
	return path, os.Rename(tmp, path)
}
