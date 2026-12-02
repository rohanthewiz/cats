package app

// The wire vocabulary (package wire) is dependency-free by design: it is what
// an out-of-tree client such as the phone imports, and it must build for
// GOOS=js and under gomobile with nothing but the standard library. These four
// helpers are the only places the vocabulary touches internal/layout or
// internal/flags, so they live here on the server side of the seam rather
// than in wire. Each maps a wire value onto the model type the orchestrator
// actually operates on.

import (
	"maps"

	"github.com/rohanthewiz/cats/internal/flags"
	"github.com/rohanthewiz/cats/internal/layout"
	"github.com/rohanthewiz/cats/internal/workspace"
)

// SplitDirection maps a wire direction value onto layout.Direction.
func SplitDirection(s string) (layout.Direction, bool) {
	switch s {
	case SplitH:
		return layout.Horizontal, true
	case SplitV:
		return layout.Vertical, true
	}
	return 0, false
}

// NavDirection maps a wire cardinal value onto layout.NavDirection.
func NavDirection(s string) (layout.NavDirection, bool) {
	switch s {
	case DirLeft:
		return layout.Left, true
	case DirRight:
		return layout.Right, true
	case DirUp:
		return layout.Up, true
	case DirDown:
		return layout.Down, true
	}
	return 0, false
}

// NewFlagInfo projects a model flag onto the wire; a nil flag yields the zero
// FlagInfo, which is the unflagged encoding.
func NewFlagInfo(f *flags.Flag) FlagInfo {
	if f == nil {
		return FlagInfo{}
	}
	return FlagInfo{Flag: string(f.Kind), FlagNote: f.Note, FlagAtMs: f.AtMs}
}

// NewWorkspaceSettings projects a workspace's settings onto the wire. A
// field-by-field copy rather than a shared type because the model's Settings
// and the wire's are different contracts: wire is the stdlib-only package
// other repositories pin, and a field added to the model is not on the wire
// until it is added here on purpose.
//
// Env is cloned: the result goes into a broadcast built on the loop goroutine
// and may be marshalled after the model has moved on, so it must not share the
// model's map.
func NewWorkspaceSettings(s workspace.Settings) WorkspaceSettings {
	return WorkspaceSettings{
		DevBranch:  s.DevBranch,
		SyncRemote: s.SyncRemote,
		IdleAgents: s.IdleAgents,
		StartDir:   s.StartDir,
		Env:        maps.Clone(s.Env),
	}
}

// optPaneID converts an optional wire pane id into an optional layout.PaneID
// (nil = the focused pane).
func optPaneID(p *uint32) *layout.PaneID {
	if p == nil {
		return nil
	}
	id := layout.PaneID(*p)
	return &id
}

// ParkedInfo is the wire view of a workspace's parked agents: label and former
// pane only. The session ids stay on the server — a client has no use for
// them, and workspace.list is what an automation client reads most.
func ParkedInfo(parked []workspace.ParkedAgent) []ParkedAgentInfo {
	if len(parked) == 0 {
		return nil
	}
	out := make([]ParkedAgentInfo, 0, len(parked))
	for _, p := range parked {
		out = append(out, ParkedAgentInfo{Agent: p.Agent, Pane: p.Pane})
	}
	return out
}
