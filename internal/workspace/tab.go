package workspace

import (
	"os"
	"strconv"

	"github.com/rohanthewiz/cats/internal/flags"
	"github.com/rohanthewiz/cats/internal/layout"
)

// PaneState is the viewport state for a pane (cf. pane/state.rs). Terminal
// identity, cwd, labels, and agent metadata live with the terminal backend.
type PaneState struct {
	AttachedTerminalID TerminalID
	// Seen is whether the user has seen this pane since its last state
	// change to Idle. False = "Done" (agent finished while the user was in
	// another workspace).
	Seen bool
	// CustomName, when non-empty, is a user-provided pane title that overrides
	// the terminal-reported title (pane.rename). It is durable session state, so
	// it survives a daemon restart (unlike the cached terminal title).
	CustomName string
	// HostID names the cathost this pane's terminal lives on ("" = the
	// backend's default host). Per-pane rather than per-workspace because
	// restore truth is per-pane: a workspace's default only decides where
	// *new* panes land, while an existing pane must come back on the machine
	// its process is (or was) actually running on.
	HostID string
	// Flag is the user's persistent annotation on this pane — the same glyph +
	// note a workspace carries (see internal/flags), pinned one level down.
	// nil = unflagged.
	//
	// On the PANE rather than on the detected agent, even though the AGENTS
	// sidebar is where most of these get set. An agent is not an addressable
	// thing: it is a process the runtime recognised inside a pane, it comes and
	// goes with a /clear or a crash, and it has no identity that survives a
	// restart. The pane does — it is what the layout, the snapshot and every
	// command already speak in — so flagging the pane is what makes "come back
	// to this agent" still true after the agent has been restarted in place.
	// It also means a plain shell can be flagged, which costs nothing extra.
	Flag *flags.Flag
	// PluginID is the plugin whose action this pane was launched to run — the
	// CATS_PLUGIN_ID the launch carried in its spawn environment ("" for every
	// pane started as a plain shell or an agent). The host stays plugin-
	// agnostic: this is the value the launcher already put in the child's
	// environment, recorded rather than interpreted, and no manifest is read to
	// obtain it.
	//
	// Durable, like CustomName and Flag, because catway can restart while
	// cathost keeps the PTY: the pane comes back adopted, with its plugin
	// process still running and nothing left in memory to say whose it is. The
	// runtime rewrites it whenever it decides a pane's child (createPane), so a
	// pane respawned as a plain shell after a cathost restart clears it rather
	// than keeping a claim that is no longer true.
	PluginID string
	// PluginType is the kind of plugin PluginID names (wire.PluginType*): the
	// CATS_PLUGIN_TYPE the same launch carried, recorded by the same code and
	// for the same reasons. It sits next to the id rather than being looked up
	// from it because catway reads no manifests. Kept on the pane, the type
	// is what decides after a restart whether the pane's row goes back
	// in AGENTS or in PLUGINS. "" when the manifest declared none.
	PluginType string
	// ExecCmd records that the pane was spawned to exec a command (a plugin,
	// a resumed agent, a tab.create Command) rather than a shell. The runtime
	// uses it for the "busy" half of a pane's activity. The daemon's job probe
	// cannot see such a child: the exec'd program is the session leader, so
	// there is no foreground process group other than it to report.
	//
	// Durable because the runtime's own copy dies with catway. A restarted
	// catway adopts the surviving pane with a fresh runtime, and without this
	// the pane would read as an idle shell. "Clean idle panes" would then
	// close a live editor or build. The runtime rewrites it whenever it
	// decides a pane's child (createPane), so a respawn as a plain shell
	// clears it.
	ExecCmd bool
}

// NewPaneState returns a pane state attached to the given terminal, marked seen.
func NewPaneState(attached TerminalID) *PaneState {
	return &PaneState{AttachedTerminalID: attached, Seen: true}
}

// newPaneStateOn is NewPaneState with the pane's host recorded — the single
// path used by every spawn, so a pane's host and its terminal are always set
// together.
func newPaneStateOn(attached TerminalID, hostID string) *PaneState {
	return &PaneState{AttachedTerminalID: attached, Seen: true, HostID: hostID}
}

// Tab is one pane tree within a workspace (cf. workspace/tab.rs). It holds
// pane identity and layout only; terminals live behind the PaneSpawner.
type Tab struct {
	// CustomName overrides the numeric display name; "" = auto-named.
	CustomName string
	// Number is the stable public tab number (not reused after close).
	Number int
	// RootPane is the identity source for this tab's pane tree.
	RootPane layout.PaneID
	Layout   *layout.TileLayout
	// Panes holds pane viewport state — always present, testable without PTYs.
	Panes  map[layout.PaneID]*PaneState
	Zoomed bool
	// Pinned protects the tab from being closed (tab.pin). While set, every
	// path that would make the tab disappear refuses instead: tab.close,
	// closing the tab's last pane, closing or sleeping its workspace, and the
	// runtime's own housekeeping (auto-close, reaper). workspace.clean skips a
	// pinned tab's panes outright — not even an idle shell in it is touched.
	//
	// The guard is on the tab's existence, not on its contents: splitting a
	// pinned tab or closing one of several panes in it is still allowed, since
	// the tab survives both. Moving it to another workspace is allowed too —
	// the flag travels with the *Tab — because a move is not a close.
	//
	// Durable (TabSnapshot.Pinned): a pin that a daemon restart quietly
	// dropped would be a guard that is only there until you need it.
	Pinned bool
}

// NewTab creates a tab with a single root pane, spawning its terminal via
// the seam (cf. Tab::new/new_with_runtime). spec.PaneID/Cwd are filled in.
func NewTab(s PaneSpawner, number int, initialCwd string, spec SpawnSpec) (*Tab, error) {
	lay, rootID := layout.New()
	spec.PaneID = rootID
	spec.Cwd = initialCwd
	terminalID, err := s.Spawn(spec)
	if err != nil {
		return nil, err
	}
	return &Tab{
		Number:   number,
		RootPane: rootID,
		Layout:   lay,
		Panes:    map[layout.PaneID]*PaneState{rootID: newPaneStateOn(terminalID, spec.HostID)},
	}, nil
}

// DisplayName returns the custom name, or the public tab number.
func (t *Tab) DisplayName() string {
	if t.CustomName != "" {
		return t.CustomName
	}
	return strconv.Itoa(t.Number)
}

// IsAutoNamed reports whether the tab still derives its name from its number.
func (t *Tab) IsAutoNamed() bool {
	return t.CustomName == ""
}

// SetCustomName pins the tab's display name.
func (t *Tab) SetCustomName(name string) {
	t.CustomName = name
}

// SetPinned sets or clears the tab's close guard (see Pinned). Reports whether
// the flag changed, so a no-op toggle can skip the layout broadcast.
func (t *Tab) SetPinned(pinned bool) bool {
	if t.Pinned == pinned {
		return false
	}
	t.Pinned = pinned
	return true
}

// SetFlag pins (or clears, with nil) a pane's user flag, cloning it in for the
// same reason Workspace.SetFlag does. Reports false when the pane is not in
// this tab, so a caller scanning tabs can tell "done" from "not here".
func (t *Tab) SetFlag(paneID layout.PaneID, f *flags.Flag) bool {
	st, ok := t.Panes[paneID]
	if !ok {
		return false
	}
	st.Flag = f.Clone()
	return true
}

// SplitFocused splits the focused pane 50/50 and spawns a terminal for the
// new pane.
func (t *Tab) SplitFocused(s PaneSpawner, direction layout.Direction, spec SpawnSpec) (NewPane, error) {
	return t.splitFocusedWithSpawner(s, direction, nil, spec)
}

// SplitFocusedWithRatio splits the focused pane with a custom first-child ratio.
func (t *Tab) SplitFocusedWithRatio(s PaneSpawner, direction layout.Direction, ratio float32, spec SpawnSpec) (NewPane, error) {
	return t.splitFocusedWithSpawner(s, direction, &ratio, spec)
}

// splitFocusedWithSpawner is the single split path (cf.
// split_focused_with_runtime). On spawn failure the layout change is rolled
// back and the previous focus restored.
func (t *Tab) splitFocusedWithSpawner(s PaneSpawner, direction layout.Direction, ratio *float32, spec SpawnSpec) (NewPane, error) {
	previousFocus := t.Layout.Focused()
	var newID layout.PaneID
	if ratio != nil {
		newID = t.Layout.SplitFocusedWithRatio(direction, *ratio)
	} else {
		newID = t.Layout.SplitFocused(direction)
	}
	if spec.Cwd == "" {
		wd, err := os.Getwd()
		if err != nil {
			wd = "/"
		}
		spec.Cwd = wd
	}
	spec.PaneID = newID
	terminalID, err := s.Spawn(spec)
	if err != nil {
		t.Layout.CloseFocused()
		t.Layout.FocusPane(previousFocus)
		return NewPane{}, err
	}
	t.Panes[newID] = newPaneStateOn(terminalID, spec.HostID)
	t.Zoomed = false
	return NewPane{PaneID: newID, TerminalID: terminalID}, nil
}

// CloseFocused detaches the focused pane. The caller owns the returned
// terminal (despawn it or hand it off).
func (t *Tab) CloseFocused() (DetachedPane, bool) {
	return t.detachPane(t.Layout.Focused())
}

// ClosePane detaches a specific pane.
func (t *Tab) ClosePane(paneID layout.PaneID) (DetachedPane, bool) {
	return t.detachPane(paneID)
}

// RemovePane detaches a specific pane without any intent to terminate its
// terminal (e.g. moving it elsewhere). Identical bookkeeping to ClosePane;
// the difference is what the caller does with the terminal.
func (t *Tab) RemovePane(paneID layout.PaneID) (DetachedPane, bool) {
	return t.detachPane(paneID)
}

// detachPane removes a pane from layout + state, promoting a new root pane
// if the tab's identity pane was closed. Returns false for the last pane.
func (t *Tab) detachPane(paneID layout.PaneID) (DetachedPane, bool) {
	if t.Layout.PaneCount() <= 1 {
		return DetachedPane{}, false
	}

	nextRoot, promote := t.promotedRootIfNeeded(paneID)

	if t.Layout.Focused() == paneID {
		t.Layout.CloseFocused()
	} else {
		prevFocus := t.Layout.Focused()
		t.Layout.FocusPane(paneID)
		t.Layout.CloseFocused()
		t.Layout.FocusPane(prevFocus)
	}

	pane, ok := t.Panes[paneID]
	if !ok {
		return DetachedPane{}, false
	}
	delete(t.Panes, paneID)
	t.Zoomed = false
	if promote {
		t.RootPane = nextRoot
	}
	return DetachedPane{PaneID: paneID, TerminalID: pane.AttachedTerminalID}, true
}

// promotedRootIfNeeded picks the surviving pane that becomes the tab's
// identity source when the current root pane is closing.
func (t *Tab) promotedRootIfNeeded(closing layout.PaneID) (layout.PaneID, bool) {
	if t.RootPane != closing {
		return 0, false
	}
	for _, id := range t.Layout.PaneIDs() {
		if id != closing {
			return id, true
		}
	}
	return 0, false
}

// TerminalIDFor returns the terminal attached to the given pane.
func (t *Tab) TerminalIDFor(paneID layout.PaneID) (TerminalID, bool) {
	pane, ok := t.Panes[paneID]
	if !ok {
		return "", false
	}
	return pane.AttachedTerminalID, true
}
