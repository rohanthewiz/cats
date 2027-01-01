//go:build ghostty

package main

import (
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/rohanthewiz/cats/internal/app"
	"github.com/rohanthewiz/cats/internal/browserproto"
	"github.com/rohanthewiz/cats/internal/layout"
	"github.com/rohanthewiz/cats/internal/orchestration"
	"github.com/rohanthewiz/cats/internal/push"
)

// Agent notifications (WS6) — the port of cats's agent-notification decisions
// (app/actions.rs). A pane_agent state transition that warrants attention
// becomes a browserproto notify (toast + permission-gated native notification
// in the front-end) and a pane_notify control-API event. Suppression is the
// front-end's job: unlike cats, which knows its host terminal's focus, the
// catway serves many browsers and each knows its own focus/visibility — so
// the server always sends and each client decides (cats's rule: suppress when
// the pane is on screen and the window is focused). Loop-goroutine only.

// onPaneAgent caches the daemon's detection result for a pane and republishes
// the arbitrated agent state. Detection is one of two inputs — the hook-report
// API (hooks.go) is the other — so the shared publish path below owns the
// broadcast/notify decisions for both.
func (o *orch) onPaneAgent(ev orchestration.PaneAgent) {
	rt := o.panes[ev.PaneID]
	if rt == nil {
		return
	}
	// A resumable session ref is dropped when detection contradicts it
	// (cats's set_detected_state rules): a different agent is on screen, or
	// the ref's own agent just changed/disappeared — its conversation ended,
	// so it must not resume on restore.
	if sess := rt.agentSession; sess != nil {
		prev := ""
		if rt.agent != nil {
			prev = rt.agent.Agent
		}
		if (ev.Agent != "" && ev.Agent != sess.agent) || (ev.Agent != prev && prev == sess.agent) {
			rt.agentSession = nil
			rt.pendingSession = nil
			o.noteSessionRefChanged(rt)
		}
	}
	rt.agent = &ev
	rt.agentAt = time.Now()
	// A hook authority whose agent conflicts with a newly detected agent is
	// dropped (cats: the detector is looking at the live screen; the hook
	// claim is stale).
	if rt.hook != nil && ev.Agent != "" && ev.Agent != rt.hook.agent {
		rt.hook = nil
	}
	o.publishAgent(rt)
}

// publishAgent forwards a pane's arbitrated agent state to browsers and event
// subscribers, and emits a notification on a notification-worthy transition.
// The previous *published* pair — not the raw detection — feeds the transition
// check, so hook-driven and detection-driven changes dedupe against each other.
func (o *orch) publishAgent(rt *paneRuntime) {
	agent, state := rt.effectiveAgent()
	prevState, prevAgent := rt.pubState, rt.pubAgent
	if prevState == "" {
		prevState = "unknown"
	}
	if rt.stateAt.IsZero() || state != rt.pubState {
		rt.stateAt = time.Now()
	}
	rt.pubAgent, rt.pubState = agent, state
	if agent != diffPanelAgent {
		rt.diff.owed = false // the session the panel belonged to has ended
	}
	// A working agent was asked something, so its conversation is no longer
	// blank — cleared here rather than left to the throttled history re-read,
	// which could keep the blank dot up through the whole first turn.
	if state == "working" {
		rt.workingAt = time.Now()
		rt.blank = ""
	}
	// Re-resolve the pane's model (agentmodel.go) before the broadcast below:
	// an agent that just left clears it synchronously, and a refresh that has to
	// go to disk lands as its own later broadcast.
	o.agentTurned(rt, agent)

	kind := notifyKind(prevState, prevAgent, state, agent)
	// Attention marker (cats's pane.seen, apply_pane_state_change): leaving
	// idle always clears it; a completion sets it only when the pane is off
	// the viewport. cats also suppresses on-viewport completions only while
	// the terminal has focus, but focus is per-client here (see the header
	// note) — visibility is the server-side stand-in.
	if state != "idle" {
		rt.unseen = false
	} else if kind == "finished" {
		rt.unseen = !o.paneWatched(rt.id)
	}

	// Per view: the windows showing this pane get the chrome, the ones showing
	// another workspace do not. The unseen flag above stays union-scoped — one
	// window looking is enough to have seen a completion (decision 6).
	o.sendVisible(rt.id, o.paneAgentMsg(rt, agent, state, !rt.unseen))
	o.broadcast(o.agentsMsg())
	o.gridsDirty = true // an agent grid may gain, lose or re-count a tile
	o.refreshTabNames() // an agent appearing/leaving moves its tab's auto-name rung
	o.emitEvent(app.EventPaneAgent, rt.id, app.PaneAgentEvent{Pane: rt.id, Agent: agent, State: state})

	if kind == "" {
		return
	}
	msg := agent + " " + notifyEventText(kind)
	n := browserproto.NewNotify(kind, msg, o.notifyContext(rt.id))
	n.Pane = rt.id
	n.Pub, _ = o.session.PublicPaneID(layout.PaneID(rt.id))
	o.notifyAll(n, agent, msg)
}

// pushSink is the outbound notification bridge as the orchestrator sees it: a
// *push.Bridge in production, a recorder in tests. An interface rather than the
// concrete type so cmd/catway's tests can assert on deliveries without standing
// up an HTTP server.
type pushSink interface{ Send(push.Event) }

// notifyAll is the single fan-out for a notification: every connected browser,
// the control-API event stream, and — when configured — the push bridge that
// reaches a phone whose screen is off.
//
// It exists as a named choke point rather than three calls at the one current
// emit site because the bridge is only ever as complete as its narrowest path:
// a second notification source added later must be unable to reach browsers
// without also reaching the phone.
//
// Ordering is deliberate. The browser broadcast goes first and
// unconditionally, so a misconfigured or wedged webhook can never delay or
// suppress the toast on a screen somebody is actually looking at. Send itself
// is non-blocking (internal/push hands the request to a goroutine), so the
// orchestrator loop pays a map lookup and nothing else.
func (o *orch) notifyAll(n browserproto.Notify, agent, msg string) {
	o.broadcast(n)
	o.emitEvent(app.EventPaneNotify, n.Pane,
		app.PaneNotifyEvent{Pane: n.Pane, Agent: agent, Kind: n.Kind, Message: msg,
			ID: n.ID, Actions: n.Actions})
	o.sendPush(n, agent)
}

// pushEvent renders a notification's push payload from the pane's live runtime
// context. A lock-screen notification is one or two lines the user has to be
// able to act on without unlocking, and "claude needs attention" alone does not
// say which of five claudes — so the workspace/tab context (already on the
// notify as Body) and the pane's cwd ride along.
func (o *orch) pushEvent(n browserproto.Notify, agent string) push.Event {
	ev := push.Event{
		Kind:  n.Kind,
		Title: n.Message,
		Body:  n.Body,
		Pane:  n.Pane,
		Pub:   n.Pub,
		Agent: agent,
	}
	if rt := o.panes[n.Pane]; rt != nil {
		ev.Cwd = shortenHome(rt.cwd)
	}
	return ev
}

// shortenHome renders a path the way a terminal prompt would. A notification
// body is a couple of lines wide, and "/Users/someone/projs/go/cats" spends a
// third of that saying something the reader already knows.
func shortenHome(path string) string {
	if path == "" {
		return ""
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return path
	}
	if path == home {
		return "~"
	}
	if rest, ok := strings.CutPrefix(path, home+string(os.PathSeparator)); ok {
		return "~" + string(os.PathSeparator) + rest
	}
	return path
}

// notifyKind classifies an agent state transition (cats's
// notification_toast_for_state_change_with_agent_labels):
//   - any change into blocked ⇒ "attention" — the agent is waiting on the user;
//   - a completion into idle ⇒ "finished" — from working/blocked, or from
//     unknown when it is the same agent (detection briefly lost it mid-run).
//
// A pane with no detected agent never notifies, and an unchanged state is
// never a transition (resync replays are deduped by this).
func notifyKind(prevState, prevAgent, state, agent string) string {
	if agent == "" || state == prevState {
		return ""
	}
	switch {
	case state == "blocked":
		return "attention"
	case state == "idle" && (prevState == "working" || prevState == "blocked"):
		return "finished"
	case state == "idle" && prevState == "unknown" && prevAgent != "" && prevAgent == agent:
		return "finished"
	}
	return ""
}

// notifyEventText is the human phrase for a notification kind.
func notifyEventText(kind string) string {
	if kind == "attention" {
		return "needs attention"
	}
	return "finished"
}

// notifyContext locates a pane and renders cats's notification context:
// "workspace · N", plus "· tab" when the workspace has more than one tab.
func (o *orch) notifyContext(pid uint32) string {
	for i, ws := range o.session.Workspaces() {
		tabIdx, ok := ws.FindTabIndexForPane(layout.PaneID(pid))
		if !ok {
			continue
		}
		ctx := ws.DisplayName() + " · " + strconv.Itoa(i+1)
		if len(ws.Tabs) > 1 {
			// The derived auto-name, so the toast names the tab the way the
			// tab bar does — "claude · cats", not a bare number.
			ctx += " · " + o.session.TabDisplayName(ws.Tabs[tabIdx], o.PaneMeta)
		}
		return ctx
	}
	return ""
}
