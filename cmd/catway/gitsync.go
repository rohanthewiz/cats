//go:build ghostty

package main

import (
	"context"
	"sync"
	"time"

	"github.com/rohanthewiz/cats/internal/app"
	"github.com/rohanthewiz/cats/internal/browserproto"
	"github.com/rohanthewiz/cats/internal/gitbranch"
	"github.com/rohanthewiz/cats/internal/gitsync"
	"github.com/rohanthewiz/cats/internal/orchestration"
	"github.com/rohanthewiz/cats/internal/workspace"
)

// Whether each workspace's repository is level with its remote, for the dot on
// its sidebar row, and whether the branch checked out there has been pushed, for
// the mark beside the name.
//
// Both come out of one answer (gitsync.Status) and one round trip. The dot is
// about the shared mainline and the mark about the work in front of you; see
// gitsync's package comment for why neither stands in for the other.
//
// The question the dot answers is "is what I am about to build on top of still
// the current state of this project?" — the one thing about a checkout that
// cannot be learned from inside it, because the answer lives on another
// machine. A session that keeps five workspaces open all day is a session where
// four of them are quietly going stale, and nothing on screen said so until the
// next pull produced a merge nobody was expecting.
//
// # Where the question is asked
//
// A directory is only meaningful on the machine that holds it, so the question
// goes to that machine — the same argument that moved branch resolution onto
// the daemons (see gitbranch.go and the protocol's v3 note). A workspace pinned
// to devbox names a path in devbox's filesystem, and answering it here would
// report on whatever local directory happens to share the name, which for a
// monorepo checked out at the same place on both boxes is a plausible and
// completely wrong answer.
//
// So a cathost advertising FeatureGitSync is asked, for EVERY host including
// the local one — one code path, one answer, one environment doing the
// resolving. The in-process resolve survives only as the fallback for the local
// machine when its cathost cannot answer, or can answer only half (an older
// build, or no connection yet; see gitSyncPlan);
// for any other host there is nothing here that could stand in, so the workspace
// is left out rather than guessed at.
//
// # Shape of one sweep
//
//	runWorkspaceGit   own goroutine, 2-minute ticker
//	  -> o.post       hop onto the loop: the session is read here and nowhere else
//	     gitSyncPlan  split the workspaces into "ask the host" and "do it here"
//	  ├─> d.send      one request_git_sync per remote target, id-correlated
//	  │     ...          each answers on its own schedule through pendingReqs
//	  └─> go          the local fallback batch, bounded fan-out, off the loop
//	  -> o.post       every answer lands back on the loop as a collect()
//	     apply        when the last one is in: store, and broadcast if it moved
//
// The hops are forced: the session may only be read on the loop goroutine, and
// neither git nor a daemon round trip may happen on it. Everything else here —
// the generation counter, the outstanding count, the change check — exists so
// that a sweep where nothing moved costs one message to nobody.
//
// # Between sweeps
//
// Two minutes is fine for noticing what a colleague did and wrong for what the
// user just did: a branch still marked unpushed after they have watched the push
// succeed looks broken. So a workspace whose own repository moves is asked about
// again on its own (pokeWorkspaceGit), and two things notice that it did:
//
//	watchWorkspaceGit   this machine's checkouts: git's ref files, every few
//	                    seconds, which sees any commit, push or checkout
//	                    whoever ran it, an agent included
//	branchSwitched      any host's: a pane's branch label changing, which the
//	                    daemon reports already
//
// A push on another machine is the gap. It shows at the next sweep.

const (
	// gitSyncInterval paces the poll. Two minutes is the user-facing number:
	// long enough that a session holding a dozen workspaces is not opening a
	// dozen network connections a minute, short enough that "someone pushed"
	// surfaces while it is still the thing you were about to build on.
	gitSyncInterval = 2 * time.Minute
	// gitSyncStartDelay holds the first sweep back until the session has
	// settled. At startup the workspaces are still being restored, their panes
	// spawned and the cathosts still being dialled — and a sweep that ran into
	// the middle of that would resolve against half a session, with every remote
	// workspace skipped for a host that was about to connect.
	gitSyncStartDelay = 10 * time.Second
	// gitSyncParallel bounds how many repositories the LOCAL fallback resolves
	// at once. More than one because an unreachable remote costs gitsync's full
	// network timeout and would otherwise hold up every workspace behind it; a
	// small number because each one forks several git processes, and the point
	// of the bound is that a session with twenty workspaces does not briefly
	// become sixty processes.
	//
	// The host-asked targets need no such bound here: each is one small message,
	// and the work happens on the machine that owns the directory — which is
	// also the machine whose resources it should be costing.
	gitSyncParallel = 4
	// gitWatchInterval paces the look at this machine's ref files. Each look is a
	// few small reads per workspace and no process, so it can be short enough
	// that the mark changes while the push is still what the user is looking at.
	gitWatchInterval = 3 * time.Second
	// gitSyncPokeDelay is how long a poke waits before it asks. It folds a burst
	// (a commit and the push after it, a checkout seen by both the watch and a
	// pane's label) into one question, asked once the last has had a chance to
	// land.
	gitSyncPokeDelay = time.Second
)

// gitSyncTarget is one workspace to resolve: its public id, the directory that
// IS the workspace as far as the sidebar is concerned, the host that owns
// that directory, the branch to compare ("" = automatic main/master; the
// workspace's development-branch setting otherwise), and the remote to compare
// it with ("" = the branch's own remote, else origin; the sync-remote setting
// otherwise).
type gitSyncTarget struct {
	ws     string
	dir    string
	host   string
	branch string
	remote string
}

// gitSyncPlan is one sweep's division of labour. Split at planning time, on the
// loop, because that is the only place the host roster may be read — and
// because "can this host answer?" must be decided once, up front, rather than
// re-asked per target as hosts connect and drop underneath the sweep.
type gitSyncPlan struct {
	// viaHost are answered by a cathost that advertises FeatureGitSync.
	viaHost []gitSyncTarget
	// local are answered in this process: the fallback for the local machine
	// when its own cathost cannot.
	local []gitSyncTarget
}

// targets is every workspace the sweep will produce an answer for, in either
// direction. What is NOT in it is what the cache prune takes out.
func (p gitSyncPlan) targets() []gitSyncTarget {
	return append(append([]gitSyncTarget(nil), p.viaHost...), p.local...)
}

func (p gitSyncPlan) empty() bool { return len(p.viaHost)+len(p.local) == 0 }

// gitSweep is one pass's bookkeeping. It exists because a sweep's answers now
// arrive from two places on two schedules — a batch from the local worker, one
// message per remote workspace — and the rollup is only worth building once they
// are all in.
type gitSweep struct {
	// gen identifies this sweep. An answer carrying a stale generation is
	// dropped rather than folded into the sweep that replaced it: the two
	// describe different sets of workspaces, and a late reply from an abandoned
	// pass would otherwise decrement the wrong counter.
	gen uint64
	// outstanding is how many answers are still to come. It is decided up front
	// and only ever decremented, so the sweep cannot end early.
	outstanding int
	// results accumulates in arrival order. Order does not matter: the rollup is
	// rebuilt in session order at send time.
	results []gitSyncResult
}

// runWorkspaceGit is the poll's pacer (own goroutine, started by main). It owns
// nothing: every access to session state happens inside the closures it posts.
func (o *orch) runWorkspaceGit() {
	time.Sleep(gitSyncStartDelay)
	t := time.NewTicker(gitSyncInterval)
	defer t.Stop()
	for {
		o.post(o.startWorkspaceGitSweep)
		<-t.C
	}
}

// startWorkspaceGitSweep (loop goroutine) plans one pass and sets it going.
//
// The cache prune happens here rather than after the answers land, because a
// workspace that has been CLOSED — or whose host has dropped, taking the only
// thing that could answer for it — must stop being reported immediately, not
// two minutes later when its absence finally comes back.
func (o *orch) startWorkspaceGitSweep() {
	plan := o.gitSyncPlan()
	o.pruneWorkspaceGit(plan.targets())
	if o.wsGitSweep != nil || plan.empty() {
		// A sweep still in flight is left to finish. With an unreachable remote
		// one pass can outlast the interval, and starting a second would double
		// the load on exactly the host that is already not answering.
		return
	}
	o.wsGitGen++
	sw := &gitSweep{gen: o.wsGitGen, outstanding: len(plan.viaHost)}
	if len(plan.local) > 0 {
		sw.outstanding++ // the local batch answers once, for all of its targets
	}
	o.wsGitSweep = sw
	for _, t := range plan.viaHost {
		o.requestWorkspaceGit(sw.gen, t)
	}
	if len(plan.local) > 0 {
		go o.resolveWorkspaceGit(sw.gen, plan.local)
	}
}

// pruneWorkspaceGit drops cached states for workspaces this sweep will not
// answer for, and republishes if that changed anything.
func (o *orch) pruneWorkspaceGit(targets []gitSyncTarget) {
	live := make(map[string]bool, len(targets))
	for _, t := range targets {
		live[t.ws] = true
	}
	dropped := false
	for id := range o.wsGit {
		if !live[id] {
			delete(o.wsGit, id)
			dropped = true
		}
	}
	for id := range o.wsGitAsk {
		if !live[id] {
			delete(o.wsGitAsk, id)
		}
	}
	if dropped {
		o.broadcastWorkspaceGit()
	}
}

// gitSyncPlan (loop goroutine) decides, per workspace, who answers for it.
//
// Sleeping and locked workspaces are included. Neither says anything about the
// repository — a workspace put to bed is exactly the one most likely to have
// gone stale while you were not looking, which makes it the row that most needs
// the dot.
//
// A workspace is left out entirely when nobody can answer for it: no start
// directory, or a host that is down or too old to have the capability. Left out
// means its dot goes back to uncoloured, which is the honest rendering of "we
// cannot currently find out" — the alternative is a colour that stops tracking
// reality the moment a link drops.
func (o *orch) gitSyncPlan() gitSyncPlan {
	var p gitSyncPlan
	for _, ws := range o.session.Workspaces() {
		dir := o.workspaceDir(ws)
		if dir == "" {
			continue
		}
		host := o.workspaceHostID(ws)
		if !o.workspaceHostOwns(ws, host) {
			// The workspace names a host that has left the roster, so its
			// directory belongs to a filesystem nothing here can reach — the
			// state a detach produces (see workspaceHostOwns).
			continue
		}
		t := gitSyncTarget{ws: ws.ID, dir: dir, host: host, branch: ws.Settings.DevBranch, remote: ws.Settings.SyncRemote}
		switch {
		// The local machine's own cathost is asked only if it answers for the
		// checked-out branch too. It is the daemon most likely to be behind this
		// catway, since a persistent one is left running for the shells in it,
		// and it is the one whose filesystem is also this process's: resolving
		// here gives the whole answer now. Another machine's older daemon is
		// still asked, half an answer being all there is to have.
		case host == localHostID && !o.hostByID(host).supports(orchestration.FeatureGitHead):
			p.local = append(p.local, t)
		case o.hostByID(host).supports(orchestration.FeatureGitSync):
			p.viaHost = append(p.viaHost, t)
		}
	}
	return p
}

// workspaceDir is the directory a workspace's row stands for. It is
// IdentityCwd — the same field the row's NAME is derived from — so the dot and
// the label are always talking about the same checkout. A workspace with no
// identity cwd (older snapshots, and tests) has no directory to report on;
// falling back to the daemon's own cwd would paint every such row with the
// state of whatever directory catway happened to be started in.
func (o *orch) workspaceDir(ws *workspace.Workspace) string {
	if ws == nil {
		return ""
	}
	return ws.IdentityCwd
}

// gitSyncResult pairs a workspace with what the sweep found for it. Named
// rather than anonymous because it crosses a goroutine boundary: the worker
// builds it, the loop consumes it, and an anonymous struct shared between two
// function signatures is a change waiting to go wrong in one of them.
type gitSyncResult struct {
	ws string
	st gitsync.Status
}

// requestWorkspaceGit (loop goroutine) asks one cathost about one directory.
//
// It rides the same pending machinery as read, capture and the worktree
// commands, which is what makes the failure modes free: a host that drops
// mid-sweep is failed through flushPendingFor, and a daemon that simply never
// answers is failed by the registered timer. Either way the sweep gets its
// answer — an Unknown one — and cannot be left waiting forever on a reply that
// is not coming.
func (o *orch) requestWorkspaceGit(gen uint64, t gitSyncTarget) {
	o.nextGitSyncReq++
	id := o.nextGitSyncReq
	o.registerPending(gitSyncResponder{orch: o, gen: gen, ws: t.ws}, gitSyncKey(t.host, id))
	req := orchestration.NewRequestGitSync(id, t.dir, t.branch)
	req.Remote = t.remote
	o.hostByID(t.host).send(req)
}

// gitSyncResponder turns one daemon reply into one collected result.
//
// A failure — host dropped, request timed out, reply malformed — is folded into
// the Unknown status rather than surfaced. There is no user waiting on this: it
// is a background poll, and the honest rendering of "could not find out" is the
// same uncoloured dot as "not a repository". Reporting it would put a toast in
// somebody's browser every two minutes for a machine that is merely asleep.
type gitSyncResponder struct {
	orch *orch
	gen  uint64
	ws   string
}

// WantsReply is always true: the sweep is the caller, and it is always there to
// receive. (The interface's false case is for a browser cmd sent with no id.)
func (r gitSyncResponder) WantsReply() bool { return true }

func (r gitSyncResponder) OK(data any) {
	st, _ := data.(gitsync.Status) // a wrong-typed reply reads as Unknown
	r.orch.collectWorkspaceGit(r.gen, []gitSyncResult{{ws: r.ws, st: st}})
}

func (r gitSyncResponder) Fail(string) {
	r.orch.collectWorkspaceGit(r.gen, []gitSyncResult{{ws: r.ws, st: gitsync.Status{}}})
}

// resolveWorkspaceGit (worker goroutine) is the local fallback: resolve every
// target in this process and post the answers back in one batch.
//
// The fan-out is a buffered channel as a semaphore plus a WaitGroup, and each
// worker writes only its own slot of the results slice — so there is no lock,
// and the results come back in target order rather than completion order.
func (o *orch) resolveWorkspaceGit(gen uint64, targets []gitSyncTarget) {
	results := make([]gitSyncResult, len(targets))
	sem := make(chan struct{}, gitSyncParallel)
	var wg sync.WaitGroup
	for i, t := range targets {
		wg.Add(1)
		sem <- struct{}{}
		go func(i int, t gitSyncTarget) {
			defer func() { <-sem; wg.Done() }()
			results[i] = gitSyncResult{ws: t.ws, st: gitsync.ResolveAgainst(context.Background(), t.dir, t.branch, t.remote)}
		}(i, t)
	}
	wg.Wait()
	o.post(func() { o.collectWorkspaceGit(gen, results) })
}

// collectWorkspaceGit (loop goroutine) folds one arrival into the sweep in
// flight, and applies the whole thing once the last answer is in.
//
// Waiting for all of them rather than applying each as it lands is what keeps
// one sweep to one broadcast. Applying incrementally would be correct — the
// change check would still suppress the no-op rows — but at startup, when every
// workspace changes at once, it would send one full rollup per workspace to
// every window.
func (o *orch) collectWorkspaceGit(gen uint64, results []gitSyncResult) {
	sw := o.wsGitSweep
	if sw == nil || sw.gen != gen {
		// Not the sweep's: either one workspace's own question, applied at once
		// if it is still the latest asked about it, or an answer from a sweep
		// that has already been abandoned. Generations start at 1, so a workspace
		// with no question of its own never matches.
		for _, r := range results {
			if o.wsGitAsk[r.ws] == gen {
				o.applyWorkspaceGit([]gitSyncResult{r})
			}
		}
		return
	}
	sw.results = append(sw.results, results...)
	if sw.outstanding--; sw.outstanding > 0 {
		return
	}
	o.wsGitSweep = nil
	// A workspace asked about on its own AFTER this sweep began has a newer
	// answer, already in or on its way, and the sweep's is from before whatever
	// prompted the question. The other way round the sweep is the newer one, and
	// forgetting the question makes a straggling answer to it stale.
	fresh := sw.results[:0]
	for _, r := range sw.results {
		if o.wsGitAsk[r.ws] > sw.gen {
			continue
		}
		delete(o.wsGitAsk, r.ws)
		fresh = append(fresh, r)
	}
	o.applyWorkspaceGit(fresh)
}

// watchWorkspaceGit (own goroutine, started by main) looks for local
// repositories that have moved since the last look, and has each asked about
// again. The fingerprints live here and nowhere else: they mean nothing to the
// session, and the files are read off the loop because a checkout may be on a
// network mount.
//
// A workspace met for the first time counts as moved, so a newly created one is
// answered for in seconds instead of at the next sweep. The first look of all is
// the exception: it only takes note, since the first sweep is asking about every
// one of them at that moment.
func (o *orch) watchWorkspaceGit() {
	time.Sleep(gitSyncStartDelay)
	t := time.NewTicker(gitWatchInterval)
	defer t.Stop()
	var seen map[string]string
	for {
		found := make(chan []gitSyncTarget, 1)
		o.post(func() { found <- o.gitSyncPlan().targets() })
		next, moved := gitMoved(seen, <-found)
		seen = next
		for _, id := range moved {
			o.post(func() { o.pokeWorkspaceGit(id) })
		}
		<-t.C
	}
}

// gitMoved is one look: the local targets' fingerprints now, and the workspaces
// whose differ from seen. A nil seen is the first look, where nothing has moved.
func gitMoved(seen map[string]string, targets []gitSyncTarget) (now map[string]string, moved []string) {
	now = make(map[string]string, len(targets))
	for _, t := range targets {
		if t.host != localHostID {
			continue // a path on another machine; reading it here would be a coincidence
		}
		fp := gitbranch.Fingerprint(t.dir)
		now[t.ws] = fp
		if prev, known := seen[t.ws]; seen != nil && (!known || prev != fp) {
			moved = append(moved, t.ws)
		}
	}
	return now, moved
}

// pokeWorkspaceGit (loop goroutine) asks again, shortly, about one workspace,
// because something happened that may have changed the answer. Pokes that arrive
// while one is waiting are folded into it.
func (o *orch) pokeWorkspaceGit(id string) {
	if o.wsGitPoked[id] {
		return
	}
	o.wsGitPoked[id] = true
	time.AfterFunc(gitSyncPokeDelay, func() {
		o.post(func() {
			delete(o.wsGitPoked, id)
			o.askWorkspaceGit(id)
		})
	})
}

// askWorkspaceGit (loop goroutine) asks about one workspace outside any sweep.
//
// It shares the sweep's planning, its two ways of asking and its generation
// counter, but not its bookkeeping: there is one answer to wait for, so there is
// nothing to gather, and it must not hold up or be held up by a sweep that is
// waiting out some other workspace's unreachable remote. The cached state stays
// up meanwhile. It is old rather than wrong, and blanking it would make every
// commit flicker the row (contrast resweepWorkspaceGit).
func (o *orch) askWorkspaceGit(wsID string) {
	only := func(ts []gitSyncTarget) (one []gitSyncTarget) {
		for _, t := range ts {
			if t.ws == wsID {
				one = append(one, t)
			}
		}
		return one
	}
	plan := o.gitSyncPlan()
	plan.viaHost, plan.local = only(plan.viaHost), only(plan.local)
	if plan.empty() {
		return // closed since, or nobody can answer for it
	}
	o.wsGitGen++
	o.wsGitAsk[wsID] = o.wsGitGen
	for _, t := range plan.viaHost {
		o.requestWorkspaceGit(o.wsGitGen, t)
	}
	if len(plan.local) > 0 {
		go o.resolveWorkspaceGit(o.wsGitGen, plan.local)
	}
}

// applyWorkspaceGit (loop goroutine) stores a sweep's answers and broadcasts the
// rollup if anything actually changed.
//
// The change check is what makes the two-minute poll free in the steady state:
// a session where nobody has pushed resolves to the same set of states forever,
// and re-sending an identical list to every window every two minutes would
// re-render the whole workspace list for nothing.
func (o *orch) applyWorkspaceGit(results []gitSyncResult) {
	changed := false
	for _, r := range results {
		prev, had := o.wsGit[r.ws]
		if r.st.State == gitsync.Unknown && r.st.Head.State == gitsync.Unknown {
			// A workspace that has STOPPED having an answer (its remote went
			// away, its host dropped, the network is down) drops back to the
			// plain dot rather than keeping the last colour: a stale "in sync"
			// is the one reading that would actively mislead.
			if had {
				delete(o.wsGit, r.ws)
				changed = true
			}
			continue
		}
		// Either half may be missing without the other: a repository with no
		// local main has only a checked-out branch to report on, and one sitting
		// on main has only the trunk. A half with no state is left out whole, so
		// that a branch and remote are named only where they were compared.
		next := browserproto.WorkspaceGitInfo{Workspace: r.ws}
		if r.st.State != gitsync.Unknown {
			next.Sync = string(r.st.State)
			next.Branch, next.Remote, next.Ahead = r.st.Branch, r.st.Remote, r.st.Ahead
		}
		if h := r.st.Head; h.State != gitsync.Unknown {
			next.Head = browserproto.GitHeadInfo{
				Sync: string(h.State), Branch: h.Branch, Remote: h.Remote, Ahead: h.Ahead,
			}
		}
		if !had || prev != next {
			o.wsGit[r.ws] = next
			changed = true
		}
	}
	if changed {
		o.broadcastWorkspaceGit()
	}
}

// workspaceGitMsg is the rollup as the browser sees it, in session order so the
// list matches the sidebar it annotates (map iteration cannot supply that, and
// an order that reshuffled between sweeps would defeat any future diffing on
// the client).
func (o *orch) workspaceGitMsg() browserproto.WorkspaceGit {
	items := make([]browserproto.WorkspaceGitInfo, 0, len(o.wsGit))
	for _, ws := range o.session.Workspaces() {
		if it, ok := o.wsGit[ws.ID]; ok {
			items = append(items, it)
		}
	}
	// An entry the session no longer lists (a workspace closed between the
	// sweep landing and this send) is dropped by the walk itself.
	return browserproto.NewWorkspaceGit(items)
}

func (o *orch) broadcastWorkspaceGit() { o.broadcast(o.workspaceGitMsg()) }

// resweepWorkspaceGit (loop goroutine) throws away what is known about one
// workspace's sync state and starts a fresh sweep at once — for a change that
// makes the cached answer wrong rather than merely old, which today is a new
// development branch or sync remote (see WorkspaceSettingsChanged).
//
// The cached entry goes first, so the dot drops to uncoloured immediately
// instead of showing "main: synced" for a workspace now configured to track
// develop. Then any sweep in flight is ABANDONED, not waited on: it is asking
// the old question, and startWorkspaceGitSweep would otherwise see it and
// decline to start, leaving the stale question's answer to land and the right
// one up to two minutes away. Abandoning is safe because every answer carries
// its sweep's generation — the in-flight replies still arrive and resolve
// their pending entries, and collectWorkspaceGit drops them as stale.
//
// The cost is one extra sweep, triggered by a hand edit in a dialog, so the
// "do not double the load on a host that is not answering" rule that
// startWorkspaceGitSweep guards does not need protecting here.
func (o *orch) resweepWorkspaceGit(wsID string) {
	if _, had := o.wsGit[wsID]; had {
		delete(o.wsGit, wsID)
		o.broadcastWorkspaceGit()
	}
	delete(o.wsGitAsk, wsID) // a question of its own in flight is the old one too
	o.wsGitSweep = nil
	o.startWorkspaceGitSweep()
}

// gitSyncResponder satisfies app.Responder; pin it at compile time rather than
// discovering a signature drift through a registerPending call site.
var _ app.Responder = gitSyncResponder{}
