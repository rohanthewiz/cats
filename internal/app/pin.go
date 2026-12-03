package app

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/rohanthewiz/cats/internal/layout"
	"github.com/rohanthewiz/cats/internal/workspace"
)

// Pinned tabs (tab.pin) — the session half. The flag itself lives on the tab
// (workspace.Tab.Pinned); this file is where the session's close paths learn
// to refuse it.
//
// A pinned tab is one that cannot disappear until it is unpinned. Every way a
// tab can go away is a close of some kind, and each one is guarded at the
// session's own choke point rather than in the dispatcher, so the runtime's
// housekeeping (reaper, auto-close, worktree remove) is covered by the same
// rule as a click:
//
//	path                                   guard
//	─────────────────────────────────────  ─────────────────────────────────────
//	tab.close                              CloseTabIn: refuse a pinned tab
//	pane.close on the tab's LAST pane      ClosePaneIn: refuse (it closes the tab)
//	pane.close on one of several panes     allowed — the tab survives it
//	workspace.close / worktree remove      CloseWorkspace: refuse while any is pinned
//	workspace.sleep / retire-to-sleep      SleepWorkspace: refuse while any is pinned
//	workspace.clean                        classifyWorkspace: a pinned tab's panes
//	                                       are not examined at all — kept as is
//	reaper / clean-exit auto-close         CanRetirePane says no, so no countdown;
//	                                       RetirePane hits the ClosePaneIn guard
//	tab.move_to_workspace                  allowed — a move is not a close, and the
//	                                       flag travels with the *Tab
//
// Splitting a pinned tab and closing all but one of its panes stay allowed on
// purpose: the pin protects the tab (its place, its name, the work in it), not
// a particular arrangement of panes inside it. Freezing the layout too would
// make a pinned tab unusable for exactly the long-lived work people pin.

// SetTabPinIn sets or clears the pin on a tab of the view's workspace. num nil
// means the view's active tab — the same default tab.close takes, so a key
// binding or `catctl pin-tab` can omit it. Reports whether the flag actually
// changed, so a repeated pin skips the broadcast.
func (s *Session) SetTabPinIn(wsID string, num *int, pinned bool) (bool, error) {
	ws := s.viewWorkspace(wsID)
	idx := ws.ActiveTabIndex()
	if num != nil {
		i, ok := s.tabIndexByNumber(ws, *num)
		if !ok {
			return false, fmt.Errorf("unknown tab %d", *num)
		}
		idx = i
	}
	if idx < 0 || idx >= len(ws.Tabs) {
		return false, fmt.Errorf("no active tab")
	}
	return ws.Tabs[idx].SetPinned(pinned), nil
}

// tabPinnedErr phrases the refusal for closing a pinned tab directly. The way
// out is named, since otherwise "cannot close" reads like a bug.
func tabPinnedErr(tab *workspace.Tab) error {
	return fmt.Errorf("tab %s is pinned: unpin it before closing it", tabLabel(tab))
}

// lastPaneOfPinnedTab reports the pinned tab whose LAST pane id is — the one
// case in which closing a pane would close a pinned tab. nil when the pane is
// unknown, its tab is not pinned, or the tab has other panes to survive on.
func (s *Session) lastPaneOfPinnedTab(id layout.PaneID) *workspace.Tab {
	_, ws := s.workspaceIndexOf(id)
	if ws == nil {
		return nil
	}
	ti, ok := ws.FindTabIndexForPane(id)
	if !ok {
		return nil
	}
	tab := ws.Tabs[ti]
	if !tab.Pinned || tab.Layout.PaneCount() > 1 {
		return nil
	}
	return tab
}

// workspacePinnedErr is the refusal for an operation that would close every
// tab of ws (close, sleep) while some are pinned. nil when none is. The tabs
// are listed so the user knows which ones to unpin, not just that one exists.
func workspacePinnedErr(ws *workspace.Workspace, verb string) error {
	var names []string
	for _, tab := range ws.Tabs {
		if tab.Pinned {
			names = append(names, tabLabel(tab))
		}
	}
	if len(names) == 0 {
		return nil
	}
	noun := "tab"
	if len(names) > 1 {
		noun = "tabs"
	}
	return fmt.Errorf("cannot %s workspace %s: %s %s pinned (unpin first)",
		verb, ws.ID, noun, strings.Join(names, ", "))
}

// tabLabel renders a tab for a refusal message: its number, plus its custom
// name when it has one ("2 (build)"), because the number is what tab.unpin
// takes and the name is what the user sees in the tab bar.
func tabLabel(tab *workspace.Tab) string {
	n := strconv.Itoa(tab.Number)
	if tab.CustomName != "" {
		return n + " (" + tab.CustomName + ")"
	}
	return n
}
