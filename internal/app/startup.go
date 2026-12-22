package app

import (
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/ficaa1/micko/internal/config"
	"github.com/ficaa1/micko/internal/ui/shared"
	"github.com/ficaa1/micko/internal/ui/shell"
)

type startupState struct {
	active  bool
	started time.Time
	gen     int
}

type startupFrameMsg struct {
	gen     int
	elapsed time.Duration
}

func (m *Root) beginStartup() tea.Cmd {
	m.startup.active = true
	m.startup.started = m.deps.clock.Now()
	m.mascotGen++
	return m.nextStartupFrame()
}

func (m *Root) endStartup() tea.Cmd {
	if !m.startup.active {
		return nil
	}
	m.startup.active = false
	return m.nextMascotBeat()
}

func (m *Root) startupFrame(f shell.Frame) shared.Startup {
	return shared.Startup{
		Width: f.BodyWidth(), Height: f.BodyHeight(),
		Elapsed: m.deps.clock.Now().Sub(m.startup.started),
		Mascot:  m.mascot != config.MascotOff,
	}
}

func (m *Root) nextStartupFrame() tea.Cmd {
	if !m.startup.active || !m.sizeKnown || m.terminalTooSmall() || m.quitting {
		return nil
	}
	m.startup.gen++
	frame := m.startupFrame(shell.Frame{Width: m.width, Height: m.height})
	msg := startupFrameMsg{gen: m.startup.gen, elapsed: frame.Elapsed}
	return tea.Tick(frame.Next(), func(time.Time) tea.Msg { return msg })
}
