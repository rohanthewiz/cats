// Package gitsync answers one question about a checkout: is its trunk branch —
// main, or master where that is still the name — level with the remote, ahead
// of it, or behind it? And a second one beside it: is the branch that is
// checked out — a feature branch, usually — on the remote at all, and does the
// remote have what is here?
//
// They are two questions rather than one because they call for different acts.
// The trunk's state says whether to pull before building on it; the checked-out
// branch's says whether the work in front of you exists anywhere but on this
// disk. A feature branch can be entirely unpushed under a trunk that is
// perfectly in sync, so neither answer stands in for the other, and they are
// reported side by side (Status, and Status.Head) rather than merged.
//
// It exists because the sidebar's workspace rows are the only place in cats
// that names a repository as a whole, and "somebody pushed while I was in
// here" is the fact that most often makes the next commit painful. A dot on
// the row is cheap; finding out the same thing by hand is a `git fetch` and a
// `git status` in a pane you were not otherwise going to open.
//
// # Why this forks git, where internal/gitbranch reads files
//
// gitbranch answers "which branch" from .git/HEAD because it sweeps every pane
// every ten seconds and the answer is two syscalls away. Nothing here can be
// that cheap: the whole question is about a sha on ANOTHER machine, so a
// network round trip is unavoidable, and once a process is being forked anyway
// the file-reading version of the rest (packed-refs, worktree commondir,
// per-branch remote config, include directives) is a reimplementation of git's
// own lookup rules for no saving. So this shells out, and the sweep that calls
// it runs on a two-minute timer rather than a ten-second one.
//
// # Why ls-remote and not fetch
//
// `git ls-remote` asks the remote what it has and writes nothing. `git fetch`
// would be the obvious way to get exact counts, but it mutates a repository the
// user is actively working in — new objects, moved remote-tracking refs, a
// reflog entry — every two minutes, forever, in the background. A status
// indicator must not change the thing it reports on.
//
// The cost of not fetching is that a repository which is BEHIND does not have
// the remote's commits locally, so they cannot be counted; Status says "behind"
// without a number. Ahead is countable, because those commits are right here.
package gitsync

import (
	"context"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"
)

// State is what the indicator draws. The zero value is Unknown, which is the
// honest answer for a directory that is not a repository, has no remote, or
// could not be reached — all three of which render the same way (no colour),
// because none of them is a fact about the user's work.
type State string

const (
	Unknown State = ""
	// Synced: the trunk's local tip and the remote's are the same commit.
	Synced State = "synced"
	// Ahead: the remote's tip is an ancestor of ours — we have commits to push
	// and they have nothing we lack.
	Ahead State = "ahead"
	// Behind: the remote has commits we do not. This deliberately swallows the
	// DIVERGED case (both sides have their own commits): the indicator's job is
	// to say what has to happen next, and in both states the next thing is a
	// pull. Diverged is the worse of the two, and a user who is told "behind"
	// and pulls finds that out immediately; one who is told "ahead" and pushes
	// finds out via a rejected push, having already decided they were fine.
	Behind State = "behind"

	// The two states below are only ever reported for the checked-out branch
	// (Status.Head), never for the trunk, whose three states above are a
	// contract older clients draw colours from.

	// Unpublished: the remote answered, and it has no branch of this name. For
	// a trunk that would be noise; for a feature branch it is the most
	// important thing there is to say, since the commits exist on one disk.
	Unpublished State = "unpublished"
	// Diverged: each side has commits the other lacks. Folded into Behind for
	// the trunk, where a pull comes next either way. On a feature branch it is
	// what a rebase or an amend after pushing looks like, and there the next
	// step is a force push: "behind, pull" would be advice to merge the old
	// commits back into the ones that replaced them.
	Diverged State = "diverged"
)

// Status is one repository's answer. Branch and Remote are carried so the
// tooltip can say which pair was actually compared — "main vs origin" is not a
// safe assumption in a tree that still uses master, or that pushes a fork.
type Status struct {
	State  State
	Branch string // the trunk examined: "main", "master", or the configured dev branch
	Remote string // the remote it was compared against, usually "origin"
	// Ahead is how many commits the local trunk has that the remote's tip does
	// not, and is only ever set for State == Ahead — see the package comment on
	// why the behind direction has no number.
	Ahead int
	// Head is the same comparison for the branch checked out in the directory.
	// Zero when there is nothing separate to say: HEAD is detached, or the
	// checked-out branch IS the trunk above and has been answered for.
	//
	// It stands on its own. A repository with no local main or master (a clone
	// whose shared branch has another name) has no trunk answer and may well
	// have this one, so a caller must not read State == Unknown as "nothing
	// known about this directory".
	//
	// A value rather than a pointer so that Status stays comparable with ==,
	// which is how callers notice that nothing moved.
	Head HeadStatus
}

// HeadStatus is the checked-out branch's half of a Status.
type HeadStatus struct {
	// State is any of the five, Unknown when the remote could not be asked.
	State  State
	Branch string // the checked-out branch
	Remote string // where it is pushed: its push remote, usually "origin"
	// Ahead is how many commits the remote's copy of the branch lacks, for
	// Ahead and Diverged. For Unpublished, where there is no copy to measure
	// against, it is how many are on no remote branch this checkout knows of;
	// a branch just cut from main reads 0, which is right: nothing would be
	// lost with it.
	Ahead int
}

const (
	// localTimeout bounds the object-database commands. These are local disk
	// work; a second-scale bound is only there so a wedged filesystem (a stale
	// network mount, a repository mid-gc) cannot pin a sweep goroutine forever.
	localTimeout = 10 * time.Second
	// remoteTimeout bounds the one command that talks to the network. Generous,
	// because a cold ssh handshake to a slow forge is legitimately seconds, and
	// the sweep behind this runs every two minutes — there is no queue to hold
	// up. What it actually guards against is the pathological case: a host that
	// accepts the connection and then says nothing.
	remoteTimeout = 30 * time.Second
)

// trunkNames are the branch names treated as "the" branch of a repository, in
// preference order. Only these two: the point of the indicator is the shared
// mainline everyone pushes to, and a repository whose mainline is called
// something else is rare enough that guessing (the remote HEAD, the longest
// branch, …) would be a worse answer more often than no answer.
var trunkNames = []string{"main", "master"}

// Resolve reports dir's trunk sync state. Every failure path — not a
// repository, no main or master, no remote, network down, git absent — returns
// the zero Status, because the row has nothing trustworthy to say in any of
// them and a wrong colour is worse than no colour.
//
// The flow, and what each step costs:
//
//	for-each-ref   local   is there a main/master, and at what sha?
//	config         local   which remote does that branch push to?
//	symbolic-ref   local   what is checked out?  the trunk, detached -> no Head
//	for-each-ref   local   at what sha, and where does it push?
//	ls-remote      NETWORK what shas does the remote have for the two of them?
//	  shas equal  -> synced, and the walk stops here (the common case)
//	cat-file -e    local   do we even have their commit?  no -> behind
//	rev-list       local   how far apart, in each direction?
//
// The network step is one command for both branches whenever they share a
// remote, which they do outside a fork, so asking about the checked-out branch
// adds local forks to a sweep and no round trip.
func Resolve(ctx context.Context, dir string) Status {
	return ResolveBranch(ctx, dir, "")
}

// ResolveBranch is Resolve against a named trunk: the workspace's configured
// development branch (workspace.Settings.DevBranch), for a project whose shared
// branch is not main or master. "" is Resolve's automatic choice.
//
// A named branch is taken at its word — there is no fallback to main/master
// when it does not exist locally. The user said which branch is the trunk; a
// dot that quietly compared a different one would be answering a question they
// did not ask, so a missing branch is Unknown like any other "nothing to say".
//
// The name must already be a valid branch name (workspace.NormalizeDevBranch).
// It is only ever spliced in after "refs/heads/", so even an unchecked one
// could not be read as an option, but a malformed one would fail git's own
// parse and land on Unknown without saying why.
func ResolveBranch(ctx context.Context, dir, branch string) Status {
	return ResolveAgainst(ctx, dir, branch, "")
}

// ResolveAgainst is ResolveBranch compared with a named remote: the
// workspace's configured sync remote (workspace.Settings.SyncRemote), for a
// fork whose trunk tracks origin but whose question is "has upstream moved?".
// "" is the automatic choice — the branch's configured remote, else origin.
//
// Like a named branch, a named remote is taken at its word: one the checkout
// does not have makes ls-remote fail and the state Unknown, with Status.Remote
// still naming it so the tooltip says which remote could not be asked.
//
// The name must already be a valid remote name (workspace.NormalizeSyncRemote);
// it reaches ls-remote after "--", so it could not be read as an option even
// unchecked.
//
// remote applies to the trunk alone. Status.Head is always measured against the
// branch's own push remote: in the fork this setting exists for, the trunk is
// compared with upstream while feature branches are pushed to origin, and
// holding them against upstream would report every one of them as unpublished.
func ResolveAgainst(ctx context.Context, dir, branch, remote string) Status {
	branch, local := trunk(ctx, dir, branch)
	if branch != "" && remote == "" {
		remote = remoteFor(ctx, dir, branch)
	}
	head := checkedOut(ctx, dir)
	if head.branch == branch {
		head = headRef{} // the trunk itself, and already being answered for
	}

	// Ask each remote once. The second question joins the first when both
	// branches live on one remote. When they do not, the two run side by side
	// rather than in turn, so that a pair of unreachable remotes costs one
	// remoteTimeout and not two: callers hold a deadline sized for one
	// (gitSyncTimeout, in cmd/catway).
	var trunkTips, headTips remoteTips
	shared := branch != "" && head.branch != "" && head.remote == remote
	var wg sync.WaitGroup
	if head.branch != "" && !shared {
		wg.Go(func() { headTips = askRemote(ctx, dir, head.remote, head.branch) })
	}
	switch {
	case shared:
		trunkTips = askRemote(ctx, dir, remote, branch, head.branch)
		headTips = trunkTips
	case branch != "":
		trunkTips = askRemote(ctx, dir, remote, branch)
	}
	wg.Wait()

	var st Status
	if branch != "" {
		st.Branch, st.Remote = branch, remote
		st.State, st.Ahead = trunkState(ctx, dir, local, trunkTips.sha[branch])
	}
	if head.branch != "" {
		st.Head = HeadStatus{Branch: head.branch, Remote: head.remote}
		st.Head.State, st.Head.Ahead = headState(ctx, dir, head, headTips)
	}
	return st
}

// trunkState places the trunk's local tip against the remote's (sha, "" when
// the remote gave none).
func trunkState(ctx context.Context, dir, local, sha string) (State, int) {
	if sha == "" {
		// No answer from the remote: it has no such branch, does not exist, or
		// could not be reached. None of those is a statement about the user's
		// commits, so the dot stays uncoloured rather than claiming "ahead".
		return Unknown, 0
	}
	if sha == local {
		return Synced, 0
	}
	// A sha the object database does not hold cannot be counted against, and
	// its absence is itself the answer: those commits are only on the remote.
	if !hasCommit(ctx, dir, sha) {
		return Behind, 0
	}
	ahead, behind, ok := divergence(ctx, dir, local, sha)
	switch {
	case !ok:
		return Unknown, 0 // rev-list failed; better to say nothing than to guess
	case behind > 0:
		return Behind, 0 // including diverged — see the Behind comment
	case ahead > 0:
		return Ahead, ahead
	default:
		// Different shas that are zero apart in both directions is not a shape
		// git produces, but the arithmetic above would fall through to "synced"
		// silently; naming the case keeps that honest.
		return Synced, 0
	}
}

// headState places the checked-out branch against the remote's copy of it.
//
// It differs from trunkState in the two places where a feature branch is not a
// smaller trunk. A remote that answers without the branch is a finding here
// (Unpublished) instead of a shrug, which is why it needs to know whether the
// remote answered at all: "could not be reached" must never be drawn as "your
// branch is not there". And commits on both sides are kept apart from commits
// on theirs (see Diverged).
func headState(ctx context.Context, dir string, head headRef, tips remoteTips) (State, int) {
	if !tips.ok {
		return Unknown, 0
	}
	sha := tips.sha[head.branch]
	if sha == "" {
		return Unpublished, onlyHere(ctx, dir, head.sha)
	}
	if sha == head.sha {
		return Synced, 0
	}
	if !hasCommit(ctx, dir, sha) {
		// The remote has moved to a commit that is not here, so the two sides
		// cannot be counted against each other. Whether WE hold anything unsent
		// can still be told from the remote-tracking refs, and it is the
		// difference between "pull" and "you both have work".
		if n := onlyHere(ctx, dir, head.sha); n > 0 {
			return Diverged, n
		}
		return Behind, 0
	}
	ahead, behind, ok := divergence(ctx, dir, head.sha, sha)
	switch {
	case !ok:
		return Unknown, 0
	case ahead > 0 && behind > 0:
		return Diverged, ahead
	case behind > 0:
		return Behind, 0
	case ahead > 0:
		return Ahead, ahead
	default:
		return Synced, 0 // not a shape git produces; see trunkState
	}
}

// TrunkBranch names dir's development branch as it exists locally: want when
// that branch exists, or — with want "" — main, else master. "" when there is
// no such branch (or dir is not a repository).
//
// It is the same lookup the sync dot runs, exported so that whatever else
// needs "the trunk" (worktree.create bases a new branch on it) picks the same
// branch the dot compares, by one rule rather than two that agree until one
// of them is changed alone. Local refs only: no network, one fork.
func TrunkBranch(ctx context.Context, dir, want string) string {
	branch, _ := trunk(ctx, dir, want)
	return branch
}

// trunk finds the repository's mainline branch and its local tip. It asks for
// both candidate refs in one command rather than probing them in turn, so the
// usual (main-only) repository costs exactly one fork and the master-era one
// costs the same.
//
// A repository holding BOTH main and master — a rename that left the old branch
// behind, which is common — resolves to main, since that is the one still being
// pushed to.
//
// want, when set, replaces the candidate list with that one branch (see
// ResolveBranch): same single fork, same parse, only the refs asked for differ.
func trunk(ctx context.Context, dir, want string) (branch, sha string) {
	names := trunkNames
	if want != "" {
		names = []string{want}
	}
	// The FULL refname, stripped here, rather than %(refname:short): short is
	// "the shortest unambiguous name", so a tag that shares the branch's name
	// turns "develop" into "heads/develop" and the lookup below would miss it.
	args := []string{"for-each-ref", "--format=%(refname) %(objectname)"}
	for _, n := range names {
		args = append(args, "refs/heads/"+n)
	}
	out, ok := git(ctx, dir, localTimeout, args...)
	if !ok {
		return "", ""
	}
	found := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		ref, obj, cut := strings.Cut(strings.TrimSpace(line), " ")
		name := strings.TrimPrefix(ref, "refs/heads/")
		if cut && name != "" && obj != "" {
			found[name] = obj
		}
	}
	for _, n := range names {
		if s := found[n]; s != "" {
			return n, s
		}
	}
	return "", ""
}

// remoteFor is which remote the trunk branch pushes to: its configured upstream
// remote, falling back to origin.
//
// The fallback matters more than it looks. A branch that has never been pushed
// has no branch.<name>.remote at all, and a fresh clone's main usually does —
// so the two cases together cover both "cloned it" and "made it here and
// pushed it later". Where origin does not exist either, ls-remote simply fails
// and the whole thing lands on Unknown, which is correct: a repository with no
// remote has no remote to be in sync with.
func remoteFor(ctx context.Context, dir, branch string) string {
	if out, ok := git(ctx, dir, localTimeout, "config", "--get", "branch."+branch+".remote"); ok {
		if r := strings.TrimSpace(out); r != "" {
			return r
		}
	}
	return "origin"
}

// headRef is the branch checked out in a directory: its name, its local tip, and
// the remote it is pushed to. Zero when there is no such branch.
type headRef struct {
	branch, sha, remote string
}

// checkedOut reads what HEAD is on. Zero for a detached HEAD (symbolic-ref
// fails), a branch with no commit yet, and a directory that is not a
// repository: in none of them is there a branch that could be pushed.
//
// git is asked, where internal/gitbranch reads the HEAD file for the pane
// headers. That one runs for every pane every few seconds and cannot afford a
// process; this runs beside a network round trip, and git's own answer also
// covers a repository in the reftable format, whose HEAD file is a dummy.
//
// %(push:remotename) is git's resolution of where `git push` would send the
// branch: branch.<name>.pushRemote, then remote.pushDefault, then the branch's
// own remote. It prints nothing when none is configured, which is the ordinary
// state of a branch pushed with `git push origin <name>` and no -u, and means
// origin as it does in remoteFor. "." is the exception to rule out: it is what
// a branch tracking another LOCAL branch has for a remote, and asking it would
// compare this repository with itself and call every branch in sync.
//
// The name to look for on that remote is the branch's own. The upstream it
// tracks is no guide: a branch cut from origin/main commonly tracks main, and
// comparing against that would call an unpublished branch merely ahead.
func checkedOut(ctx context.Context, dir string) headRef {
	out, ok := git(ctx, dir, localTimeout, "symbolic-ref", "-q", "HEAD")
	ref := strings.TrimSpace(out)
	branch, isBranch := strings.CutPrefix(ref, "refs/heads/")
	if !ok || !isBranch || branch == "" {
		return headRef{}
	}
	out, ok = git(ctx, dir, localTimeout, "for-each-ref",
		"--format=%(refname) %(objectname) %(push:remotename)", ref)
	if !ok {
		return headRef{}
	}
	// for-each-ref also matches refs BELOW the name it is given, so the line is
	// checked rather than assumed to be ours.
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) < 2 || f[0] != ref {
			continue
		}
		h := headRef{branch: branch, sha: f[1], remote: "origin"}
		if len(f) > 2 && f[2] != "." {
			h.remote = f[2]
		}
		return h
	}
	return headRef{}
}

// remoteTips is one remote's answer about some of its branches. ok separates a
// remote that was asked and does not have a branch (ok, and no sha for it) from
// one that never answered.
type remoteTips struct {
	ok  bool
	sha map[string]string // branch name -> tip
}

// askRemote asks a remote for its shas for some branches — the network step.
//
// Output is git's ls-remote table, "<sha>\t<ref>", one line per branch the
// remote has; one it does not have is simply missing, and git exits 0 either
// way. Patterns match by trailing path components, so a line may name a ref
// that was not asked for ("refs/heads/x/refs/heads/main"); keying by the full
// ref name keeps such a one from standing in for the branch.
func askRemote(ctx context.Context, dir, remote string, branches ...string) remoteTips {
	args := []string{"ls-remote", "--heads", "--", remote}
	for _, b := range branches {
		args = append(args, "refs/heads/"+b)
	}
	out, ok := git(ctx, dir, remoteTimeout, args...)
	if !ok {
		return remoteTips{}
	}
	tips := remoteTips{ok: true, sha: map[string]string{}}
	for _, line := range strings.Split(out, "\n") {
		sha, ref, cut := strings.Cut(strings.TrimSpace(line), "\t")
		if name, isBranch := strings.CutPrefix(ref, "refs/heads/"); cut && isBranch {
			tips.sha[name] = sha
		}
	}
	return tips
}

// onlyHere counts the commits reachable from sha that no remote-tracking branch
// reaches: the ones that, as far as this checkout knows, are nowhere else.
//
// Every remote's refs are excluded and not just the push remote's, since a
// commit fetched from upstream is not unsaved work for being absent from a
// fork. The refs are as old as the last fetch, so the count can only be too
// high, by commits that reached the remote some other way. 0 when it cannot be
// told, which every caller renders as "no number".
func onlyHere(ctx context.Context, dir, sha string) int {
	out, ok := git(ctx, dir, localTimeout, "rev-list", "--count", sha, "--not", "--remotes")
	if !ok {
		return 0
	}
	n, err := strconv.Atoi(strings.TrimSpace(out))
	if err != nil {
		return 0
	}
	return n
}

// hasCommit reports whether the object database holds sha as a commit. The
// ^{commit} peel is what makes a sha that names some other object type (which a
// remote branch tip never is, but the check is free) answer false rather than
// true-but-unusable-in-rev-list.
func hasCommit(ctx context.Context, dir, sha string) bool {
	_, ok := git(ctx, dir, localTimeout, "cat-file", "-e", sha+"^{commit}")
	return ok
}

// divergence counts commits on each side of the fork point in one pass:
// `rev-list --left-right --count A...B` prints "<left>\t<right>", left being
// commits reachable from A (ours) but not B, right the reverse. The three-dot
// form is what makes it symmetric — two-dot would answer only one direction and
// could not tell "ahead" from "diverged".
func divergence(ctx context.Context, dir, local, remote string) (ahead, behind int, ok bool) {
	out, ok := git(ctx, dir, localTimeout, "rev-list", "--left-right", "--count", local+"..."+remote)
	if !ok {
		return 0, 0, false
	}
	l, r, cut := strings.Cut(strings.TrimSpace(out), "\t")
	if !cut {
		return 0, 0, false
	}
	a, err1 := strconv.Atoi(strings.TrimSpace(l))
	b, err2 := strconv.Atoi(strings.TrimSpace(r))
	if err1 != nil || err2 != nil {
		return 0, 0, false
	}
	return a, b, true
}

// git runs one git command in dir under its own timeout, returning stdout and
// whether it succeeded. Stderr is discarded: every failure here is already
// folded into "the row has nothing to say", and a repository the user cannot
// read would otherwise write a line into the daemon log every two minutes.
//
// -C rather than cmd.Dir so git's own "not a repository" handling applies to a
// path that has since been deleted, instead of exec failing to chdir.
func git(ctx context.Context, dir string, timeout time.Duration, args ...string) (string, bool) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
	cmd.Env = hardenedEnv()
	out, err := cmd.Output()
	if err != nil {
		return "", false
	}
	return string(out), true
}

// hardenedEnv is the caller's environment with every interactive path shut off.
//
// This is the difference between a background poll and a hung one. A private
// repository over https whose credential helper has expired, or over ssh with a
// passphrase-locked key, will by default sit waiting for a human at a terminal
// that does not exist — and the process would be reaped only by the timeout
// above, every two minutes, forever. Each variable closes one of those doors:
//
//	GIT_TERMINAL_PROMPT=0   no username/password prompt on the tty
//	GIT_ASKPASS / SSH_ASKPASS + *_REQUIRE=never
//	                        no GUI passphrase dialog either (an askpass set to
//	                        a program that prints nothing fails immediately)
//	GIT_SSH_COMMAND         BatchMode refuses any ssh prompt; ConnectTimeout
//	                        keeps a dead host from eating the whole budget
//
// The user's config is otherwise left entirely alone: credential helpers that
// answer without asking (the macOS keychain, a cached token) still work, which
// is what makes a private repository resolvable at all.
func hardenedEnv() []string {
	return append(environ(),
		"GIT_TERMINAL_PROMPT=0",
		"GIT_ASKPASS=",
		"SSH_ASKPASS=",
		"SSH_ASKPASS_REQUIRE=never",
		"GIT_SSH_COMMAND=ssh -o BatchMode=yes -o ConnectTimeout=10",
	)
}

// environ is os.Environ behind a variable so a test can pin the inherited
// environment (and so a test repository is never resolved against whatever
// GIT_* the developer happens to be running under).
var environ = os.Environ
