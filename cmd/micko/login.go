package main

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/term"

	"github.com/ficaa1/micko/internal/auth"
	"github.com/ficaa1/micko/internal/browser"
	"github.com/ficaa1/micko/internal/config"
	"github.com/ficaa1/micko/internal/ui/shared"
)

func login(args []string, in *os.File, out io.Writer) int {
	fs := flag.NewFlagSet("micko login", flag.ContinueOnError)
	fs.SetOutput(out)
	profile := fs.String("profile", "", "profile to sign in to (defaults to currentProfile)")
	path := fs.String("config", "", "configuration file path")
	noBrowser := fs.Bool("no-browser", false, "print the login URL without opening it")
	const usage = "usage: micko login [--config PATH] [--no-browser] [PROFILE | --profile NAME]"
	fs.Usage = func() {
		fmt.Fprintln(out, usage)
		fmt.Fprintln(out, "Interactive login watches for a new Argo clipboard copy for up to three minutes.")
		fmt.Fprintln(out, "Set MICKO_NO_CLIPBOARD=1 to paste manually.")
		fs.PrintDefaults()
	}
	var positional []string
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		positional = append(positional, args[0])
		args = args[1:]
	}
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	positional = append(positional, fs.Args()...)
	var profileSet bool
	fs.Visit(func(f *flag.Flag) { profileSet = profileSet || f.Name == "profile" })
	if len(positional) > 1 || (len(positional) == 1 && profileSet) {
		fmt.Fprintln(out, usage)
		return 2
	}
	if len(positional) == 1 {
		*profile = positional[0]
	}
	err := loginProfile(*profile, *path, *noBrowser, in, out)
	if err != nil {
		fmt.Fprintln(out, "micko login:", err)
		return 1
	}
	return 0
}

func loginProfile(profile, path string, noBrowser bool, in *os.File, out io.Writer) error {
	if path == "" {
		var err error
		path, err = config.DefaultConfigPath()
		if err != nil {
			return err
		}
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if profile == "" {
		_, profile, err = config.ListProfiles(data)
		if err != nil {
			return err
		}
		if profile == "" {
			return errors.New("pass a profile name or set currentProfile in the config")
		}
	}
	cfg, err := config.Load(data, config.Options{Profile: profile, ConfigPath: path})
	if err != nil {
		return err
	}
	sso := cfg.SSO
	if sso == nil {
		sso, err = auth.NewSSO(cfg.ProfileName, cfg.WebURL, cfg.Server)
		if err != nil {
			return fmt.Errorf("%w; set webURL in %s or press P then e to edit the profile in micko", err, path)
		}
	}
	fmt.Fprintf(out, "Signing in to %q\n%s\n", cfg.ProfileName, sso.LoginURL)
	paste, err := readLoginInput(sso, noBrowser, in, out)
	if err != nil {
		return err
	}
	saved, err := sso.Save(paste)
	if err != nil {
		return err
	}
	if cfg.AuthMode != "sso" {
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		prof, err := config.LoadProfile(data, cfg.ProfileName)
		if err != nil {
			return err
		}
		if prof.Server != cfg.Server || strings.TrimSuffix(prof.WebURL, "/") != cfg.WebURL {
			return errors.New("profile address changed during sign-in; run micko login again")
		}
		prof.AuthMode, prof.TokenEnv, prof.TokenFile = "sso", "", ""
		if err := config.UpdateProfile(path, cfg.ProfileName, prof); err != nil {
			return fmt.Errorf("SSO token saved, updating profile: %w", err)
		}
		fmt.Fprintf(out, "Updated profile %q to authMode: sso in %s\n", cfg.ProfileName, path)
	}
	fmt.Fprintf(out, "Saved SSO token for %q to %s\n", cfg.ProfileName, saved)
	return nil
}

func readLoginInput(sso *auth.SSO, noBrowser bool, in *os.File, out io.Writer) (string, error) {
	interactive := term.IsTerminal(in.Fd())
	if noBrowser || (!interactive && browser.Open(sso.LoginURL) != nil) {
		fmt.Fprintln(out, "Open the URL above in your browser.")
	} else {
		fmt.Fprintln(out, "Opening the URL in your browser.")
	}
	fmt.Fprintln(out, `On Argo's /userinfo page, click "Copy to clipboard".`)
	if interactive {
		input := &shared.SecretInput{SSO: sso}
		if !noBrowser {
			input.OpenURL = browser.Open
		}
		defer input.Stop()
		if _, err := tea.NewProgram(input, tea.WithInput(in), tea.WithOutput(out)).Run(); err != nil {
			return "", err
		}
		if input.Canceled {
			return "", errors.New("login canceled")
		}
		return input.Text, nil
	}
	scan := bufio.NewScanner(in)
	scan.Buffer(nil, 1024*1024)
	for scan.Scan() {
		line := strings.TrimSpace(scan.Text())
		if strings.HasPrefix(line, "export ") || strings.HasPrefix(line, "export\t") {
			line = strings.TrimSpace(line[len("export"):])
		}
		if line == "" || strings.HasPrefix(line, "#") || (strings.HasPrefix(line, "ARGO_") && !strings.HasPrefix(line, "ARGO_TOKEN=")) {
			continue
		}
		return line, nil
	}
	return "", scan.Err()
}
