package app

import (
	"os"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/ficaa1/micko/internal/config"
	"github.com/ficaa1/micko/internal/core"
	"github.com/ficaa1/micko/internal/testkit"
	"github.com/ficaa1/micko/internal/ui/profiles"
	"github.com/ficaa1/micko/internal/ui/shared"
)

// The first list result ends the wait, whatever it is.
func TestStartupList(t *testing.T) {
	for _, c := range []struct {
		name   string
		reader core.Reader
		want   string
	}{
		{"populated", fixtureReader(workflowFixture("ready")), "ready"},
		{"empty", fixtureReader(), "no workflows in this namespace yet"},
		{"error", &testkit.FakeReader{ListErr: core.ErrUnavailablef("unreachable")}, "unreachable"},
	} {
		t.Run(c.name, func(t *testing.T) {
			m := newRoot(c.reader, "ns", time.Second)
			cmd := m.Init()
			clock := m.deps.clock.(*testkit.FakeClock)
			clock.Advance(149 * time.Millisecond)
			_, tick := m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
			if got := screen(m); strings.ContainsAny(got, "█░") || !strings.Contains(got, "loading workflows in ns") {
				t.Fatalf("fast start:\n%s", got)
			}
			clock.Advance(time.Millisecond)
			_, tick = m.Update(tick())
			if tick == nil || !strings.Contains(screen(m), "░") {
				t.Fatalf("tracks did not start:\n%s", screen(m))
			}
			m.Update(cmd())
			if got := screen(m); strings.Contains(got, "░") || !strings.Contains(got, c.want) {
				t.Fatalf("after first result, want %q:\n%s", c.want, got)
			}
			clock.Advance(time.Second)
			if _, more := m.Update(tick()); more != nil {
				t.Fatal("late tick scheduled another startup frame")
			}
		})
	}
	t.Run("frozen clock", func(t *testing.T) {
		m := testRoot(t, fixtureReader())
		cmd := m.Init()
		_, tick := m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
		if _, next := m.Update(tick()); next != nil {
			t.Fatal("frozen clock kept scheduling frames")
		}
		m.Update(cmd())
		if !strings.Contains(screen(m), "no workflows in this namespace yet") {
			t.Fatalf("frozen clock hid the result:\n%s", screen(m))
		}
	})
}

// Only the first profile gets the wordmark, whether selected automatically or in the picker.
func TestStartupProfileAnimation(t *testing.T) {
	for _, current := range []string{"dev", ""} {
		t.Run("current="+current, func(t *testing.T) {
			m := profileRoot(t, &fakeConnector{})
			m.SetProfiles(ProfileList{Items: []profiles.Item{{Name: "dev"}, {Name: "prod"}}, Current: current})
			clock := m.deps.clock.(*testkit.FakeClock)
			cmd := m.Init()
			if current == "" {
				clock.Advance(time.Minute)
				_, cmd = m.Update(keys(m, "enter")())
			}
			resize(t, m, 100, 30)
			clock.Advance(800 * time.Millisecond)
			if got := screen(m); !strings.Contains(got, "connecting to dev ") || !strings.Contains(got, "░░░░░░░") {
				t.Fatalf("first connection:\n%s", got)
			}
			_, list := m.Update(cmd())
			clock.Advance(700 * time.Millisecond)
			if got := screen(m); !strings.Contains(got, "loading workflows in dev-ns") || !strings.Contains(got, "██▀██▀██") {
				t.Fatalf("animation did not continue into the list:\n%s", got)
			}
			m.Update(list())
			_, cmd = m.Update(keys(m, "P", "j", "enter")())
			clock.Advance(time.Second)
			if got := screen(m); !strings.Contains(got, "connecting to prod…") || strings.ContainsAny(got, "░█") {
				t.Fatalf("subsequent connection:\n%s", got)
			}
			m.Update(cmd())
			if got := screen(m); strings.Contains(got, "loading workflows in prod-ns") {
				t.Fatalf("animation restarted on profile switch:\n%s", got)
			}
		})
	}
}

func TestStartupFrames(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	m := newRoot(fixtureReader(), "", time.Second)
	m.Init()
	clock := m.deps.clock.(*testkit.FakeClock)
	clock.Advance(1500 * time.Millisecond)
	resize(t, m, 84, 21)
	got := m.View().Content
	const path = "testdata/startup.golden"
	if os.Getenv("UPDATE_GOLDEN") == "1" {
		if err := os.WriteFile(path, []byte(got), 0644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got != string(want) || strings.Contains(got, "\x1b") {
		t.Fatalf("resting wordmark:\n%s", got)
	}
	for _, h := range []int{12, 13, 18, 30, 40} {
		resize(t, m, 100, h)
		got := screen(m)
		if strings.Contains(got, "██") != (h >= 13) || !strings.Contains(got, "loading workflows in all namespaces") {
			t.Fatalf("height %d:\n%s", h, got)
		}
	}
	clock.Advance(500 * time.Millisecond)
	if got := screen(m); strings.Contains(got, "███████") || strings.Contains(got, "░") {
		t.Fatalf("cursor did not blink off:\n%s", got)
	}
	clock.Advance(5 * time.Second)
	if !strings.Contains(screen(m), "in all namespaces · 7s") {
		t.Fatalf("missing elapsed time:\n%s", screen(m))
	}
	t.Run("long namespace", func(t *testing.T) {
		m := newRoot(fixtureReader(), strings.Repeat("x", 63), time.Second)
		m.Init()
		resize(t, m, 60, 12)
		m.deps.clock.(*testkit.FakeClock).Advance(5 * time.Second)
		if got := screen(m); !strings.Contains(got, "… · 5s") {
			t.Fatalf("elapsed time clipped:\n%s", got)
		}
	})
	t.Setenv("NO_COLOR", "")
	for _, name := range shared.SkinNames() {
		theme := applySkin(t, m, name)
		cursor := theme.Accent
		if name == "micko-light" || name == "micko-dark" {
			cursor = cursor.Foreground(theme.Cursor.GetBackground())
		}
		if !strings.Contains(m.View().Content, cursor.Render("███████")) {
			t.Fatalf("wrong cursor colour in %s", name)
		}
		for _, line := range viewLines(m) {
			if ansi.StringWidth(line) != 100 {
				t.Fatalf("%s width: %q", name, line)
			}
		}
	}
}

func TestStartupMascot(t *testing.T) {
	m := testRoot(t, fixtureReader())
	m.SetMascot(config.MascotPerch)
	m.Init()
	clock := m.deps.clock.(*testkit.FakeClock)
	clock.Advance(2 * time.Second)
	for _, h := range []int{18, 19, 30, 40} {
		resize(t, m, 100, h)
		got := screen(m)
		if strings.Count(got, "/_/") > 1 || strings.Contains(got, "/_/") != (h >= 19) || strings.Contains(got, "███████") != (h >= 19) {
			t.Fatalf("perch at height %d:\n%s", h, got)
		}
	}
	clock.Advance(2 * time.Second)
	if !strings.Contains(screen(m), "<( - )") {
		t.Fatalf("missing blink:\n%s", screen(m))
	}
}
