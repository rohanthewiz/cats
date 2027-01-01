package gitsync

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The tests drive real repositories rather than fakes: every interesting case
// here (packed refs, a worktree's split git directory, what ls-remote prints
// for a branch that does not exist) is a fact about git's behaviour, and a fake
// would only pin this package's assumptions about it rather than the behaviour
// itself. The "remote" is a bare repository on disk, so nothing touches the
// network — ls-remote over a path is the same code path with a local transport.
//
// Every test runs in parallel: each has its own repositories in its own temp
// directory, and nearly all of the time goes on starting git processes.

// run executes a git command and fails the test if it does not succeed.
func run(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	// A deterministic identity and no user/system config: a developer's global
	// gitconfig (a default branch of "trunk", a commit template, a signing key
	// with no agent running) would otherwise leak into the fixtures.
	cmd.Env = append(os.Environ(),
		"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null",
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com",
		"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s in %s: %v\n%s", strings.Join(args, " "), dir, err, out)
	}
	return string(out)
}

// commit writes a file and commits it, so each call moves the branch tip.
func commit(t *testing.T, dir, msg string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, "f"), []byte(msg), 0o644); err != nil {
		t.Fatal(err)
	}
	run(t, dir, "add", "f")
	run(t, dir, "commit", "-m", msg)
}

// fixture builds a bare "remote" and a clone of it whose main branch has one
// commit, and returns the clone's path. The bare path is returned too so a test
// can push into it from a second clone — which is how "somebody else pushed"
// is simulated without any network.
func fixture(t *testing.T) (clone, bare string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	root := t.TempDir()
	bare = filepath.Join(root, "remote.git")
	run(t, root, "init", "--bare", "--initial-branch=main", bare)

	seed := filepath.Join(root, "seed")
	run(t, root, "init", "--initial-branch=main", seed)
	commit(t, seed, "one")
	run(t, seed, "remote", "add", "origin", bare)
	run(t, seed, "push", "-u", "origin", "main")

	clone = filepath.Join(root, "work")
	run(t, root, "clone", bare, clone)
	return clone, bare
}

// otherClone is a second working copy of the same bare repository — the stand-in
// for a colleague, or for the same project checked out on another machine.
func otherClone(t *testing.T, bare string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "other")
	run(t, filepath.Dir(dir), "clone", bare, dir)
	return dir
}

func TestResolveSynced(t *testing.T) {
	t.Parallel()
	clone, _ := fixture(t)
	got := Resolve(context.Background(), clone)
	if got.State != Synced {
		t.Fatalf("state = %q, want %q", got.State, Synced)
	}
	if got.Branch != "main" || got.Remote != "origin" {
		t.Errorf("compared %s vs %s, want main vs origin", got.Branch, got.Remote)
	}
	if got.Ahead != 0 {
		t.Errorf("ahead = %d on a synced repo, want 0", got.Ahead)
	}
}

func TestResolveAheadCountsCommits(t *testing.T) {
	t.Parallel()
	clone, _ := fixture(t)
	commit(t, clone, "two")
	commit(t, clone, "three")
	got := Resolve(context.Background(), clone)
	if got.State != Ahead {
		t.Fatalf("state = %q, want %q", got.State, Ahead)
	}
	// The count is the whole reason ahead carries a number: "you have unpushed
	// work" is much less useful than how much of it there is.
	if got.Ahead != 2 {
		t.Errorf("ahead = %d, want 2", got.Ahead)
	}
}

func TestResolveBehind(t *testing.T) {
	t.Parallel()
	clone, bare := fixture(t)
	other := otherClone(t, bare)
	commit(t, other, "theirs")
	run(t, other, "push", "origin", "main")

	got := Resolve(context.Background(), clone)
	if got.State != Behind {
		t.Fatalf("state = %q, want %q", got.State, Behind)
	}
	// Deliberately uncounted: the poll never fetches, so their commit is not in
	// this object database to be counted. A number here would mean the poll had
	// started writing to the user's repository behind their back.
	if got.Ahead != 0 {
		t.Errorf("ahead = %d on a behind repo, want 0", got.Ahead)
	}
}

// Diverged — commits on both sides — reports as behind, because a pull is what
// has to happen next in both cases and "ahead" would invite a push that gets
// rejected. This is the case the Behind doc comment argues for; pin it.
func TestResolveDivergedReadsAsBehind(t *testing.T) {
	t.Parallel()
	clone, bare := fixture(t)
	other := otherClone(t, bare)
	commit(t, other, "theirs")
	run(t, other, "push", "origin", "main")
	commit(t, clone, "mine")

	if got := Resolve(context.Background(), clone); got.State != Behind {
		t.Fatalf("state = %q, want %q", got.State, Behind)
	}
}

// A repository whose local main is behind but whose objects ARE present (the
// user fetched by hand, or reset back) still reads as behind: the comparison is
// against the remote's tip, not against what happens to be in the object store.
func TestResolveBehindWithObjectsPresent(t *testing.T) {
	t.Parallel()
	clone, bare := fixture(t)
	other := otherClone(t, bare)
	commit(t, other, "theirs")
	run(t, other, "push", "origin", "main")
	run(t, clone, "fetch", "origin")

	if got := Resolve(context.Background(), clone); got.State != Behind {
		t.Fatalf("state = %q, want %q", got.State, Behind)
	}
}

// master is honoured where a repository still uses it, and preferred over
// nothing — the whole point of having two trunk names.
func TestResolveMasterTrunk(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	root := t.TempDir()
	bare := filepath.Join(root, "remote.git")
	run(t, root, "init", "--bare", "--initial-branch=master", bare)
	seed := filepath.Join(root, "seed")
	run(t, root, "init", "--initial-branch=master", seed)
	commit(t, seed, "one")
	run(t, seed, "remote", "add", "origin", bare)
	run(t, seed, "push", "-u", "origin", "master")

	got := Resolve(context.Background(), seed)
	if got.State != Synced || got.Branch != "master" {
		t.Fatalf("got %q on %q, want synced on master", got.State, got.Branch)
	}
}

// Where both names exist, main wins: a repository that renamed master to main
// and left the old branch behind is still pushing to main.
func TestResolvePrefersMainOverMaster(t *testing.T) {
	t.Parallel()
	clone, _ := fixture(t)
	run(t, clone, "branch", "master", "main")
	commit(t, clone, "two") // moves main only, so the two disagree
	got := Resolve(context.Background(), clone)
	if got.Branch != "main" {
		t.Fatalf("branch = %q, want main", got.Branch)
	}
	if got.State != Ahead {
		t.Errorf("state = %q, want %q — master would have read as synced", got.State, Ahead)
	}
}

// The branch's configured remote is used, not a hardcoded origin: a workspace
// that pushes main to a fork must be measured against the fork.
func TestResolveUsesConfiguredRemote(t *testing.T) {
	t.Parallel()
	clone, bare := fixture(t)
	run(t, clone, "remote", "rename", "origin", "fork")
	run(t, clone, "config", "branch.main.remote", "fork")
	got := Resolve(context.Background(), clone)
	if got.State != Synced {
		t.Fatalf("state = %q, want %q", got.State, Synced)
	}
	if got.Remote != "fork" {
		t.Errorf("remote = %q, want fork", got.Remote)
	}
	_ = bare
}

// The fork case the sync-remote setting exists for: main tracks origin (the
// fork) and is level with it, while upstream — the project — has moved on.
// Automatic compares origin and says synced; naming upstream asks the question
// a fork's owner actually has, and gets "behind".
func TestResolveAgainstNamedRemote(t *testing.T) {
	t.Parallel()
	clone, upstream := fixture(t)
	// The fork: a second bare repository seeded from the clone, which the
	// clone's main then tracks as origin. upstream keeps the original.
	fork := filepath.Join(t.TempDir(), "fork.git")
	run(t, filepath.Dir(fork), "init", "--bare", "--initial-branch=main", fork)
	run(t, clone, "remote", "rename", "origin", "upstream")
	run(t, clone, "remote", "add", "origin", fork)
	run(t, clone, "push", "-u", "origin", "main")
	// Somebody lands a commit on the project.
	other := otherClone(t, upstream)
	commit(t, other, "theirs")
	run(t, other, "push", "origin", "main")

	auto := ResolveAgainst(context.Background(), clone, "", "")
	if auto.State != Synced || auto.Remote != "origin" {
		t.Fatalf("automatic = %+v, want synced against origin (the branch's own remote)", auto)
	}
	got := ResolveAgainst(context.Background(), clone, "", "upstream")
	if got.State != Behind || got.Remote != "upstream" || got.Branch != "main" {
		t.Fatalf("against upstream = %+v, want main behind upstream", got)
	}
}

// A named remote is taken at its word, like a named branch: one the checkout
// does not have is Unknown — not a quiet fallback to origin — and the status
// still names it, so the tooltip can say which remote could not be asked.
func TestResolveAgainstMissingRemote(t *testing.T) {
	t.Parallel()
	clone, _ := fixture(t)
	got := ResolveAgainst(context.Background(), clone, "", "upstream")
	if got.State != Unknown || got.Remote != "upstream" || got.Branch != "main" {
		t.Fatalf("missing remote = %+v, want unknown, naming upstream and main", got)
	}
}

// Every "nothing to say" path lands on the zero Status, which is what makes the
// sidebar draw an uncoloured dot rather than guessing.
func TestResolveUnknownPaths(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	plain := t.TempDir()

	noRepo := filepath.Join(plain, "plain")
	if err := os.Mkdir(noRepo, 0o755); err != nil {
		t.Fatal(err)
	}

	noRemote := filepath.Join(plain, "solo")
	run(t, plain, "init", "--initial-branch=main", noRemote)
	commit(t, noRemote, "one")

	noTrunk := filepath.Join(plain, "topic")
	run(t, plain, "init", "--initial-branch=topic", noTrunk)
	commit(t, noTrunk, "one")

	for _, tc := range []struct{ name, dir string }{
		{"not a repository", noRepo},
		{"missing directory", filepath.Join(plain, "gone")},
		{"repository with no remote", noRemote},
		{"no main or master branch", noTrunk},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := Resolve(context.Background(), tc.dir); got.State != Unknown {
				t.Fatalf("state = %q, want unknown", got.State)
			}
		})
	}
}

// A remote that cannot be reached must fail fast and quietly, not hang: this is
// the case hardenedEnv exists for. The address is a host that does not resolve,
// over ssh, which is the shape that would otherwise sit at a passphrase prompt.
func TestResolveUnreachableRemote(t *testing.T) {
	t.Parallel()
	clone, _ := fixture(t)
	run(t, clone, "remote", "set-url", "origin", "git@nonexistent.invalid:x/y.git")
	if got := Resolve(context.Background(), clone); got.State != Unknown {
		t.Fatalf("state = %q, want unknown", got.State)
	}
}

// A cancelled context stops the walk rather than running it to completion — the
// sweep's way out if the daemon is shutting down mid-poll.
func TestResolveHonoursContext(t *testing.T) {
	t.Parallel()
	clone, _ := fixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if got := Resolve(ctx, clone); got.State != Unknown {
		t.Fatalf("state = %q, want unknown", got.State)
	}
}

// A linked worktree resolves against the repository it belongs to, not against
// nothing: its .git is a file pointing elsewhere, and refs/heads/main lives in
// the common directory rather than beside it. Worktree-per-branch is how cats's
// own worktree workspaces are laid out, so this is the normal case there.
func TestResolveInLinkedWorktree(t *testing.T) {
	t.Parallel()
	clone, _ := fixture(t)
	wt := filepath.Join(filepath.Dir(clone), "wt")
	run(t, clone, "worktree", "add", "-b", "topic", wt)

	got := Resolve(context.Background(), wt)
	if got.State != Synced {
		t.Fatalf("state = %q, want %q", got.State, Synced)
	}
	if got.Branch != "main" {
		// The trunk, not the branch the worktree has checked out: the dot is
		// about the project's mainline, and the pane header already says which
		// branch this particular directory is on.
		t.Errorf("branch = %q, want main", got.Branch)
	}
}

// Packed refs are read as well as loose ones — `git gc` moves refs/heads/main
// into packed-refs, and a repository that has been collected must not silently
// stop reporting.
func TestResolveWithPackedRefs(t *testing.T) {
	t.Parallel()
	clone, _ := fixture(t)
	run(t, clone, "pack-refs", "--all")
	if _, err := os.Stat(filepath.Join(clone, ".git", "refs", "heads", "main")); !os.IsNotExist(err) {
		t.Skip("git did not pack the ref; nothing to pin here")
	}
	if got := Resolve(context.Background(), clone); got.State != Synced {
		t.Fatalf("state = %q, want %q", got.State, Synced)
	}
}

// A configured development branch replaces the main/master guess: the dot
// measures develop, even though main is right there and level with origin.
func TestResolveBranchUsesConfiguredTrunk(t *testing.T) {
	t.Parallel()
	clone, _ := fixture(t)
	run(t, clone, "checkout", "-b", "develop")
	commit(t, clone, "dev-one")
	run(t, clone, "push", "-u", "origin", "develop")
	commit(t, clone, "dev-two") // develop is now one ahead; main is synced

	got := ResolveBranch(context.Background(), clone, "develop")
	if got.Branch != "develop" {
		t.Fatalf("branch = %q, want develop", got.Branch)
	}
	if got.State != Ahead || got.Ahead != 1 {
		t.Errorf("got %q (+%d), want ahead by 1 — main would have read as synced", got.State, got.Ahead)
	}
	// The empty name is Resolve's automatic choice, unchanged.
	if auto := ResolveBranch(context.Background(), clone, ""); auto.Branch != "main" || auto.State != Synced {
		t.Errorf("automatic: got %q on %q, want synced on main", auto.State, auto.Branch)
	}
}

// A configured branch that does not exist is Unknown, not a quiet fallback to
// main: the user named the trunk, and a dot comparing a different branch would
// be answering a question nobody asked.
func TestResolveBranchMissingIsUnknown(t *testing.T) {
	t.Parallel()
	clone, _ := fixture(t)
	got := ResolveBranch(context.Background(), clone, "develop")
	// main is checked out here and is not the configured trunk, so it is
	// answered for as Head, under its own name. The trunk's half stays empty.
	if got.Head.Branch != "main" {
		t.Errorf("head = %+v, want the checked-out main", got.Head)
	}
	got.Head = HeadStatus{}
	if got != (Status{}) {
		t.Fatalf("got %+v for a missing branch, want no trunk answer", got)
	}
}

// Slash-separated names resolve, and a tag sharing the branch's name does not
// hide it — %(refname:short) would have turned the ref into "heads/develop".
func TestResolveBranchNestedNameAndShadowingTag(t *testing.T) {
	t.Parallel()
	clone, _ := fixture(t)
	run(t, clone, "checkout", "-b", "release/2.0")
	run(t, clone, "push", "-u", "origin", "release/2.0")
	if got := ResolveBranch(context.Background(), clone, "release/2.0"); got.State != Synced || got.Branch != "release/2.0" {
		t.Errorf("nested: got %q on %q, want synced on release/2.0", got.State, got.Branch)
	}

	run(t, clone, "checkout", "-b", "develop")
	run(t, clone, "push", "-u", "origin", "develop")
	run(t, clone, "tag", "develop")
	if got := ResolveBranch(context.Background(), clone, "develop"); got.State != Synced || got.Branch != "develop" {
		t.Errorf("shadowed by a tag: got %q on %q, want synced on develop", got.State, got.Branch)
	}
}

// ---- the checked-out branch (Status.Head) -------------------------------------

// onTopic is a clone sitting on a feature branch with one commit of its own,
// not pushed: the starting point of every case below.
func onTopic(t *testing.T) (clone, bare string) {
	t.Helper()
	clone, bare = fixture(t)
	run(t, clone, "checkout", "--no-track", "-b", "feature/topic", "origin/main")
	commit(t, clone, "topic-one")
	return clone, bare
}

// The life of a feature branch, in order, as one story: each step is the state
// the next begins from, and the trunk stays in sync throughout. That is the
// point of a second answer, since the trunk's says nothing about any of this.
func TestHeadFollowsAFeatureBranch(t *testing.T) {
	t.Parallel()
	clone, bare := onTopic(t)
	check := func(when string, state State, ahead int) {
		t.Helper()
		got := Resolve(context.Background(), clone)
		want := HeadStatus{State: state, Branch: "feature/topic", Remote: "origin", Ahead: ahead}
		if got.Head != want {
			t.Errorf("%s: head = %+v, want %+v", when, got.Head, want)
		}
		if got.State != Synced || got.Branch != "main" {
			t.Errorf("%s: trunk = %q on %q, want main in sync throughout", when, got.State, got.Branch)
		}
	}

	check("never pushed", Unpublished, 1)

	// Pushed by name with no -u, so the branch has no configured remote at all.
	run(t, clone, "push", "origin", "feature/topic")
	check("just pushed", Synced, 0)

	commit(t, clone, "topic-two")
	check("committed since", Ahead, 1)

	run(t, clone, "push", "origin", "feature/topic")
	other := otherClone(t, bare)
	run(t, other, "checkout", "feature/topic")
	commit(t, other, "theirs")
	run(t, other, "push", "origin", "feature/topic")
	check("a colleague pushed to it", Behind, 0)

	// Their commit is still not here, so there is nothing to count against, but
	// ours is on no remote ref and must not be reported as a plain "pull".
	commit(t, clone, "topic-three")
	check("both sides moved", Diverged, 1)

	run(t, clone, "fetch", "origin")
	check("both sides moved, theirs fetched", Diverged, 1)
}

// An amend after a push replaces a commit the remote still has. It needs a force
// push, so it must not read as Behind, which tells the user to pull.
func TestHeadRewrittenAfterPushIsDiverged(t *testing.T) {
	t.Parallel()
	clone, _ := onTopic(t)
	run(t, clone, "push", "-u", "origin", "feature/topic")
	run(t, clone, "commit", "--amend", "-m", "reworded")
	if got := Resolve(context.Background(), clone).Head; got.State != Diverged || got.Ahead != 1 {
		t.Fatalf("head = %+v, want diverged with 1 commit to push", got)
	}
}

// A branch just cut has no counterpart on the remote and no commits of its own.
// Both are worth saying: it is unpublished, and nothing would be lost with it.
// It tracks origin/main here, which must not make it "in sync with main".
func TestHeadJustCutIsUnpublishedWithNothingToLose(t *testing.T) {
	t.Parallel()
	clone, _ := fixture(t)
	run(t, clone, "checkout", "--track", "-b", "topic", "origin/main")
	want := HeadStatus{State: Unpublished, Branch: "topic", Remote: "origin"}
	if got := Resolve(context.Background(), clone).Head; got != want {
		t.Fatalf("head = %+v, want %+v", got, want)
	}
}

// The checked-out branch is answered for in a repository with no main or master,
// where the trunk has no answer at all.
func TestHeadWithoutATrunk(t *testing.T) {
	t.Parallel()
	clone, _ := onTopic(t)
	run(t, clone, "branch", "-D", "main")
	got := Resolve(context.Background(), clone)
	if got.State != Unknown || got.Branch != "" {
		t.Errorf("trunk = %q on %q, want nothing known", got.State, got.Branch)
	}
	if got.Head.State != Unpublished || got.Head.Branch != "feature/topic" {
		t.Errorf("head = %+v, want feature/topic unpublished", got.Head)
	}
}

// Nothing separate to say: on the trunk (already answered for), and detached (no
// branch to push).
func TestHeadIsSilentOnTheTrunkAndDetached(t *testing.T) {
	t.Parallel()
	clone, _ := fixture(t)
	commit(t, clone, "two")
	if got := Resolve(context.Background(), clone); got.Head != (HeadStatus{}) || got.State != Ahead {
		t.Errorf("on main: %+v, want the trunk ahead and no head", got)
	}
	run(t, clone, "checkout", "--detach")
	if got := Resolve(context.Background(), clone).Head; got != (HeadStatus{}) {
		t.Errorf("detached: head = %+v, want none", got)
	}
}

// A remote that cannot be asked is Unknown, never Unpublished: "I could not find
// out" drawn as "your branch is not there" would cry wolf on every train ride.
func TestHeadUnreachableIsNotUnpublished(t *testing.T) {
	t.Parallel()
	clone, _ := onTopic(t)
	run(t, clone, "remote", "set-url", "origin", filepath.Join(t.TempDir(), "gone.git"))
	if got := Resolve(context.Background(), clone).Head; got.State != Unknown {
		t.Fatalf("head = %+v, want unknown", got)
	}
}

// A fork: the trunk is measured against upstream, as its workspace is configured
// to, while the feature branch is measured where it is pushed. Two remotes, so
// this is also the case that asks twice.
func TestHeadUsesItsOwnRemoteInAFork(t *testing.T) {
	t.Parallel()
	clone, _ := onTopic(t)
	fork := filepath.Join(t.TempDir(), "fork.git")
	run(t, filepath.Dir(fork), "init", "--bare", "--initial-branch=main", fork)
	run(t, clone, "remote", "rename", "origin", "upstream")
	run(t, clone, "remote", "add", "origin", fork)
	run(t, clone, "push", "origin", "feature/topic")

	got := ResolveAgainst(context.Background(), clone, "", "upstream")
	if got.State != Synced || got.Remote != "upstream" {
		t.Errorf("trunk = %q vs %q, want in sync with upstream", got.State, got.Remote)
	}
	if want := (HeadStatus{State: Synced, Branch: "feature/topic", Remote: "origin"}); got.Head != want {
		t.Errorf("head = %+v, want %+v", got.Head, want)
	}

	// A configured push remote outranks the default.
	run(t, clone, "config", "branch.feature/topic.pushRemote", "upstream")
	if h := Resolve(context.Background(), clone).Head; h.State != Unpublished || h.Remote != "upstream" {
		t.Errorf("head = %+v, want unpublished on its pushRemote, upstream", h)
	}
}

// A branch that tracks another local branch has "." for a remote. Asking "."
// would compare the repository with itself and call unpushed work in sync.
func TestHeadTrackingALocalBranchAsksOrigin(t *testing.T) {
	t.Parallel()
	clone, _ := fixture(t)
	run(t, clone, "checkout", "--track", "-b", "topic", "main")
	commit(t, clone, "topic-one")
	want := HeadStatus{State: Unpublished, Branch: "topic", Remote: "origin", Ahead: 1}
	if got := Resolve(context.Background(), clone).Head; got != want {
		t.Fatalf("head = %+v, want %+v", got, want)
	}
}

// In a linked worktree it is the worktree's own branch, not the main checkout's.
func TestHeadInLinkedWorktree(t *testing.T) {
	t.Parallel()
	clone, _ := fixture(t)
	wt := filepath.Join(filepath.Dir(clone), "wt")
	run(t, clone, "worktree", "add", "-b", "topic", wt)
	if got := Resolve(context.Background(), wt).Head; got.Branch != "topic" || got.State != Unpublished {
		t.Fatalf("head = %+v, want topic unpublished", got)
	}
}
