package app

import (
	"context"

	"github.com/ficaa1/micko/internal/core"
	"github.com/ficaa1/micko/internal/ui/shared"
)

// Each request owns its source so late replies cannot relabel a newer view.
func (m *Root) readContext(purpose string) context.Context {
	ctx := context.Background()
	if m.conn == nil || m.conn.FallbackKubeContext == "" {
		return ctx
	}
	if m.readSources == nil {
		m.readSources = make(map[string]*core.ReadSource)
	}
	source := &core.ReadSource{}
	m.readSources[purpose] = source
	return source.Track(ctx)
}

func (m *Root) fallbackReason() core.ErrorKind {
	if m.conn == nil || m.conn.FallbackKubeContext == "" {
		return ""
	}
	var purposes []string
	switch {
	case m.namespaceDialogOpen():
		purposes = []string{"namespaces"}
	case m.route == RouteList:
		purposes = []string{"list"}
		if m.watchLive() {
			purposes = append(purposes, "watch")
		}
	case m.route == RouteDetail:
		if !m.detailState.archived {
			purposes = []string{"detail"}
		}
		if m.events.active {
			purposes = append(purposes, eventPurposes[:]...)
		}
		if m.detailView != nil && m.detailView.Section() == shared.SectionExplain {
			purposes = append(purposes, "explain")
		}
	case m.route == RouteLogs:
		purposes = []string{"logs"}
	default:
		purposes = []string{kindPurpose(m.route)}
	}
	var reason core.ErrorKind
	for _, purpose := range purposes {
		if r := m.readSources[purpose].FallbackReason(); r != "" {
			reason = r
			if reason == core.ErrUnauthenticated {
				break
			}
		}
	}
	return reason
}
