package app

import (
	"strings"
	"testing"

	"github.com/rohanthewiz/cats/internal/layout"
	"github.com/rohanthewiz/cats/internal/workspace"
)

// Pinned tabs (pin.go): every path that would make a pinned tab disappear is
// refused, the paths that leave it standing are not, and workspace.clean does
// not touch it at all.

// twoTabs returns a session whose only workspace holds two tabs, plus tab 2's
// public number and root pane. Tab 2 is the active one (CreateTab switches).
func twoTabs(t *testing.T) (s *Session, num int, root layout.PaneID) {
	t.Helper()
	s = newTestSession(t)
	num, root, err := s.CreateTabInWith(s.ActiveWorkspaceID(), workspace.SpawnSpec{})
	if err != nil {
		t.Fatalf("CreateTab: %v", err)
	}
	return s, num, root
}

func mustPin(t *testing.T, s *Session, wsID string, num int, pinned bool) {
	t.Helper()
	if _, err := s.SetTabPinIn(wsID, &num, pinned); err != nil {
		t.Fatalf("SetTabPinIn(%d, %v): %v", num, pinned, err)
	}
}

// SetTabPinIn reports a change only when the flag actually flips (so a repeat
// skips the broadcast), defaults to the active tab, and refuses an unknown tab.
func TestSetTabPin(t *testing.T) {
	s, num, _ := twoTabs(t)
	if changed, err := s.SetTabPinIn("", &num, true); err != nil || !changed {
		t.Fatalf("first pin: changed=%v err=%v, want true/nil", changed, err)
	}
	if changed, _ := s.SetTabPinIn("", &num, true); changed {
		t.Fatal("re-pinning a pinned tab reported a change")
	}
	// nil = the active tab, which is tab 2 here.
	if changed, err := s.SetTabPinIn("", nil, false); err != nil || !changed {
		t.Fatalf("unpin active: changed=%v err=%v", changed, err)
	}
	if s.ActiveWorkspace().Tabs[1].Pinned {
		t.Fatal("active tab still pinned after unpin")
	}
	bogus := 99
	if _, err := s.SetTabPinIn("", &bogus, true); err == nil {
		t.Fatal("pinning an unknown tab succeeded")
	}
}

// tab.close refuses a pinned tab, names the way out, and succeeds once the
// tab is unpinned.
func TestPinnedTabRefusesClose(t *testing.T) {
	s, num, _ := twoTabs(t)
	mustPin(t, s, "", num, true)

	err := s.CloseTabIn("", &num)
	if err == nil || !strings.Contains(err.Error(), "pinned") || !strings.Contains(err.Error(), "unpin") {
		t.Fatalf("close pinned tab: err=%v, want a pinned refusal naming unpin", err)
	}
	if n := len(s.ActiveWorkspace().Tabs); n != 2 {
		t.Fatalf("tabs after refused close = %d, want 2", n)
	}
	// The active-tab default (num nil) hits the same guard.
	if err := s.CloseTabIn("", nil); err == nil {
		t.Fatal("closing the active pinned tab by default succeeded")
	}

	mustPin(t, s, "", num, false)
	if err := s.CloseTabIn("", &num); err != nil {
		t.Fatalf("close after unpin: %v", err)
	}
}

// Closing one of several panes in a pinned tab is fine — the tab survives it.
// Closing the last one would close the tab, so it is refused.
func TestPinnedTabRefusesClosingItsLastPane(t *testing.T) {
	s, num, root := twoTabs(t)
	mustPin(t, s, "", num, true)
	second, err := s.SplitPaneWithIn("", &root, layout.Vertical, workspace.SpawnSpec{})
	if err != nil {
		t.Fatalf("split: %v", err)
	}

	if _, err := s.ClosePaneIn("", &second); err != nil {
		t.Fatalf("closing one of two panes in a pinned tab: %v", err)
	}
	if _, err := s.ClosePaneIn("", &root); err == nil || !strings.Contains(err.Error(), "pinned") {
		t.Fatalf("closing a pinned tab's last pane: err=%v, want a pinned refusal", err)
	}
	if n := len(s.ActiveWorkspace().Tabs); n != 2 {
		t.Fatalf("tabs = %d, want the pinned tab still there", n)
	}
}

// Closing or sleeping a workspace closes all its tabs, so a pinned tab blocks
// both; the refusal lists the tab so the user knows what to unpin.
func TestPinnedTabBlocksWorkspaceCloseAndSleep(t *testing.T) {
	s, _, w2, _, _ := twoWorkspaces(t)
	ws := s.WorkspaceByID(w2)
	ws.Tabs[0].SetCustomName("build")
	mustPin(t, s, w2, ws.Tabs[0].Number, true)

	id := w2
	if err := s.CloseWorkspace(&id); err == nil || !strings.Contains(err.Error(), "(build)") {
		t.Fatalf("close workspace with a pinned tab: err=%v, want a refusal naming the tab", err)
	}
	if s.WorkspaceByID(w2) == nil {
		t.Fatal("workspace closed despite its pinned tab")
	}
	if err := s.SleepWorkspace(w2); err == nil {
		t.Fatal("sleeping a workspace with a pinned tab succeeded")
	}
	if ws.Asleep {
		t.Fatal("workspace asleep despite its pinned tab")
	}

	mustPin(t, s, w2, ws.Tabs[0].Number, false)
	if err := s.CloseWorkspace(&id); err != nil {
		t.Fatalf("close after unpin: %v", err)
	}
}

// The runtime's housekeeping (reaper, clean-exit auto-close) never retires the
// sole pane of a pinned tab: CanRetirePane says no, so no countdown is armed,
// and RetirePane itself refuses rather than sleeping the workspace.
func TestPinnedTabLastPaneIsNotRetired(t *testing.T) {
	s, _, w2, _, p2 := twoWorkspaces(t)
	ws := s.WorkspaceByID(w2)
	mustPin(t, s, w2, ws.Tabs[0].Number, true)

	if s.CanRetirePane(p2) {
		t.Fatal("CanRetirePane = true for a pinned tab's only pane")
	}
	if _, _, err := s.RetirePane(p2); err == nil {
		t.Fatal("RetirePane retired a pinned tab's only pane")
	}
	if ws.Asleep || s.WorkspaceByID(w2) == nil {
		t.Fatalf("workspace asleep=%v present=%v, want awake and present", ws.Asleep, s.WorkspaceByID(w2) != nil)
	}

	// With a sibling in the same pinned tab, a dead pane retires as usual.
	sib, err := s.SplitPaneWithIn(w2, &p2, layout.Vertical, workspace.SpawnSpec{})
	if err != nil {
		t.Fatalf("split: %v", err)
	}
	if !s.CanRetirePane(sib) {
		t.Fatal("CanRetirePane = false for one of two panes in a pinned tab")
	}
}

// Moving a pinned tab to another workspace is not a close: it is allowed, and
// the pin goes with it.
func TestPinnedTabMovesWithItsPin(t *testing.T) {
	s, w1, w2, _, _ := twoWorkspaces(t)
	// w2 needs a second tab so the move does not empty it.
	num, _, err := s.CreateTabInWith(w2, workspace.SpawnSpec{})
	if err != nil {
		t.Fatalf("CreateTab: %v", err)
	}
	mustPin(t, s, w2, num, true)

	newNum, err := s.MoveTabTo(w2, num, w1)
	if err != nil {
		t.Fatalf("move pinned tab: %v", err)
	}
	dst := s.WorkspaceByID(w1)
	idx, _ := s.tabIndexByNumber(dst, newNum)
	if !dst.Tabs[idx].Pinned {
		t.Fatal("pin lost in the move")
	}
}

// --- dispatcher ---------------------------------------------------------------

// tab.pin broadcasts the layout when the flag flips and stays quiet on a no-op.
func TestDispatchTabPin(t *testing.T) {
	h := newCmdHarness(t)
	num := h.s.ActiveWorkspace().Tabs[0].Number

	r := h.resp()
	h.d.Dispatch(CmdTabPin, params(t, PinTabParams{Num: &num, Pinned: true}), r)
	if !r.okCall {
		t.Fatalf("tab.pin failed: %q", r.errMsg)
	}
	if lg := *h.log; len(lg) != 2 || lg[0] != "broadcastLayout" {
		t.Fatalf("effects = %v, want [broadcastLayout ok]", lg)
	}
	if !h.s.ActiveWorkspace().Tabs[0].Pinned {
		t.Fatal("tab not pinned")
	}
	// tab.list reports it, for catctl and automation.
	tabs, _, _ := h.s.ListTabsIn("", "", nil)
	if !tabs[0].Pinned {
		t.Fatal("tab.list does not report the pin")
	}

	*h.log = nil
	r = h.resp()
	h.d.Dispatch(CmdTabPin, params(t, PinTabParams{Num: &num, Pinned: true}), r)
	if lg := *h.log; len(lg) != 1 || lg[0] != "ok" {
		t.Fatalf("repeat pin effects = %v, want just [ok]", lg)
	}
}

// pinnedCleanHarness is the clean harness with w2's only tab — shell, job and
// idle agent — pinned, and a second tab holding one idle shell.
func pinnedCleanHarness(t *testing.T) (cleanHarness, layout.PaneID) {
	t.Helper()
	h := newCleanHarness(t)
	pinnedNum := h.ws.Tabs[0].Number
	_, extra, err := h.s.CreateTabInWith(h.ws.ID, workspace.SpawnSpec{})
	if err != nil {
		t.Fatalf("CreateTab: %v", err)
	}
	mustPin(t, h.s, h.ws.ID, pinnedNum, true)
	*h.log = nil
	return h, extra
}

// Clean leaves a pinned tab untouched — its idle shell is not closed and its
// idle agent is not parked even under "park" — while idle panes elsewhere go.
// Every pane outside the pinned tab is idle here, which without the pin rule
// would empty the workspace and put it to sleep.
func TestDispatchWorkspaceCleanSkipsPinnedTab(t *testing.T) {
	h, extra := pinnedCleanHarness(t)
	r := h.resp()

	h.d.Dispatch(CmdWorkspaceClean, params(t, CleanWorkspaceParams{ID: h.ws.ID, Agents: "park"}), r)

	if !r.okCall {
		t.Fatalf("clean failed: %q", r.errMsg)
	}
	res := okData[CleanWorkspaceResult](t, r)
	if res.Closed != 1 || res.Pinned != 1 || res.Parked != 0 || res.Kept != 0 || res.Asleep {
		t.Fatalf("result = %+v, want closed 1, pinned 1, nothing parked or kept, awake", res)
	}
	if !h.has(h.shell) || !h.has(h.job) || !h.has(h.agent) {
		t.Fatalf("pinned tab touched: shell=%v job=%v agent=%v", h.has(h.shell), h.has(h.job), h.has(h.agent))
	}
	if h.has(extra) {
		t.Fatal("idle shell outside the pinned tab survived the clean")
	}
	if len(h.ws.ParkedAgents) != 0 {
		t.Fatalf("parked %v from a pinned tab", h.ws.ParkedAgents)
	}
}

// Sleep would close the pinned tab, so it is refused up front — before any
// idle agent is parked, which would otherwise be a side effect of a failure.
func TestDispatchWorkspaceSleepRefusesPinnedTab(t *testing.T) {
	h, extra := pinnedCleanHarness(t)
	r := h.resp()

	h.d.Dispatch(CmdWorkspaceSleep, params(t, CleanWorkspaceParams{ID: h.ws.ID, Agents: "park"}), r)

	if r.okCall || !strings.Contains(r.errMsg, "pinned") {
		t.Fatalf("sleep with a pinned tab: ok=%v err=%q, want a pinned refusal", r.okCall, r.errMsg)
	}
	if h.ws.Asleep || len(h.ws.ParkedAgents) != 0 || !h.has(extra) || !h.has(h.agent) {
		t.Fatalf("refused sleep had effects: asleep=%v parked=%v extra=%v agent=%v",
			h.ws.Asleep, h.ws.ParkedAgents, h.has(extra), h.has(h.agent))
	}
}
