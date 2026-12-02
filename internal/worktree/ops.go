package worktree

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/rohanthewiz/cats/internal/gitsync"
)

// Operations: the whole worktree feature expressed as one function over a
// request, because the same operation now runs in two processes.
//
// git is a subprocess acting on a filesystem, so a worktree command has to run
// on the machine whose disk holds the checkout. For a pane on this catway's own
// box that can be catway itself; for a pane on another machine it must be that
// machine's cathost. Both ends therefore need the same sequence of git
// invocations — resolve the repo root, list the checkouts, derive the default
// path, add or remove — and if each end assembled its own sequence they would
// agree until the day one of them was fixed alone. So the sequence lives here,
// the seam carries the request and the result, and the only difference between
// a local and a remote worktree command is which process calls Do.
//
// Everything a path means is resolved here too, and that is the same argument:
// "~" is the home of the user the *daemon* runs as, and whether a path is a
// directory at all is a question only the kernel that owns the disk can answer.
// A path that arrives unexpanded is deliberate, not an oversight.

// Op names one operation. It travels as a string so an unknown op from a newer
// client is a legible error rather than a silently wrong action.
type Op string

const (
	// OpList resolves Cwd's checkout and lists the repository's worktrees.
	OpList Op = "list"
	// OpCreate adds a new branch + checkout (`git worktree add -b`).
	OpCreate Op = "create"
	// OpRemove deletes a checkout folder (`git worktree remove`), never a branch.
	OpRemove Op = "remove"
	// OpStat asks whether Path is a directory on this machine — what worktree.open
	// needs before rooting a workspace there, and the one question about another
	// machine's disk that cannot be guessed.
	OpStat Op = "stat"
)

// OpRequest is one worktree operation. The fields are a union across the ops
// (Cwd anchors list/create, Path addresses remove/stat) rather than four
// message types, because the seam carries one request and one result and the op
// discriminates them — the same shape a control-API method has.
//
// Root is the *configured* worktree directory, unexpanded: it is expanded by
// whoever runs the operation, so the default "~/.cats/worktrees" means the home
// of the account the checkout will belong to.
type OpRequest struct {
	Op     Op     `json:"op"`
	Cwd    string `json:"cwd,omitempty"`    // list, create: the pane's directory
	Path   string `json:"path,omitempty"`   // create (explicit), remove, stat
	Branch string `json:"branch,omitempty"` // create
	Root   string `json:"root,omitempty"`   // create, list: the worktree root
	Force  bool   `json:"force,omitempty"`  // remove

	// Where a created branch starts (create; list reports what create would
	// pick — see OpResult.Base). Three cases, in precedence order:
	//
	//	Base set    → that revision, passed to git as given: the caller named
	//	              it (a branch, a tag, a sha, "HEAD").
	//	Trunk set   → the development branch. DevBranch when named, and then
	//	              it must exist; else main, else master; else HEAD.
	//	neither     → HEAD: the anchor pane's current commit.
	//
	// "Neither means HEAD" is the meaning every request had before bases
	// existed, so an older catway talking to this cathost still gets exactly
	// what it asked for. The reverse pairing degrades the same way: an older
	// cathost ignores these fields and branches from HEAD, and its result has
	// no Base, which is how catway can tell.
	//
	// The trunk is resolved here rather than by catway because "does this
	// repository have a main?" is a question about the disk the repository is
	// on — the same reason the rest of the operation runs here.
	Base      string `json:"base,omitempty"`
	Trunk     bool   `json:"trunk,omitempty"`
	DevBranch string `json:"dev_branch,omitempty"`
}

// OpResult is the answer. Error is the failure text (git's stderr, as the
// dialogs show it) rather than a Go error, because it crosses a wire; an empty
// Error is success.
//
// Dirty is separate from Error because refusing to delete a checkout with
// uncommitted work is not a failure of the command — it is the point at which
// the front end escalates to a "delete anyway" confirm. The caller decides how
// to say that; this end only reports which refusal it was.
type OpResult struct {
	Error string `json:"error,omitempty"`
	Dirty bool   `json:"dirty,omitempty"`

	Checkout string  `json:"checkout,omitempty"` // list: the anchor's own checkout
	Root     string  `json:"root,omitempty"`     // list: Root, expanded here
	Entries  []Entry `json:"entries,omitempty"`  // list
	Path     string  `json:"path,omitempty"`     // create/remove/stat: the resolved path
	IsDir    bool    `json:"is_dir,omitempty"`   // stat
	// Base is the start point by the name a user would type ("main",
	// "develop", "HEAD", or the revision they passed). create: the one the new
	// branch was made from. list: the one a create with the same base fields
	// would use, so a dialog can say where a new worktree will start before
	// it is made; "" when that could not be resolved (a configured branch that
	// does not exist), which leaves the create to say why.
	Base string `json:"base,omitempty"`
}

// Do runs one operation on this machine's disk and never returns a Go error:
// every failure is text for a human, because the caller may be a process on
// another box that can do nothing with a typed error but print it.
//
// Callers must run it off any goroutine that must stay responsive — git can
// take as long as a checkout takes.
func Do(req OpRequest) OpResult {
	switch req.Op {
	case OpList:
		return doList(req)
	case OpCreate:
		return doCreate(req)
	case OpRemove:
		return doRemove(req)
	case OpStat:
		return doStat(req)
	}
	return OpResult{Error: "unknown worktree operation " + string(req.Op)}
}

// doList resolves the anchor directory's checkout and lists the repository. The
// anchor's own checkout is reported separately from the entries because it is
// what marks the "current" row, and a linked worktree's root is not the main
// repository's.
func doList(req OpRequest) OpResult {
	checkout, err := RepoRoot(req.Cwd)
	if err != nil {
		return OpResult{Error: "not a git worktree: " + err.Error()}
	}
	entries, err := List(checkout)
	if err != nil {
		return OpResult{Error: err.Error()}
	}
	res := OpResult{Checkout: checkout, Entries: entries, Root: ExpandTilde(req.Root)}
	// A failure here is not the list's failure: the list is still right, and
	// an unresolvable base is reported by the create that would need it.
	if _, name, err := resolveBase(checkout, req); err == nil {
		res.Base = name
	}
	return res
}

// doCreate adds a branch and its checkout. The default path keys on the *main*
// repository's folder name, which the porcelain list resolves even when the
// anchor is itself a linked worktree. The branch starts at the base the request
// resolves to (resolveBase) — by default, from catway, the workspace's
// development branch.
func doCreate(req OpRequest) OpResult {
	if req.Branch == "" {
		// The caller names the branch — it is the name the workspace takes and
		// the value the command reports back, so generating it here would make
		// the answer depend on which machine ran the op.
		return OpResult{Error: "worktree create: a branch name is required"}
	}
	src, err := RepoRoot(req.Cwd)
	if err != nil {
		return OpResult{Error: "not a git worktree: " + err.Error()}
	}
	path := ExpandTilde(req.Path)
	if path == "" {
		entries, err := List(src)
		if err != nil {
			return OpResult{Error: err.Error()}
		}
		path = DefaultCheckoutPath(ExpandTilde(req.Root), filepath.Base(MainPath(entries, src)), req.Branch)
	}
	// Resolved before anything touches the disk, so a base that does not
	// exist leaves no empty parent folder behind it.
	rev, name, err := resolveBase(src, req)
	if err != nil {
		return OpResult{Error: err.Error()}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return OpResult{Error: err.Error()}
	}
	if err := Run(AddCommand(src, path, req.Branch, rev)); err != nil {
		return OpResult{Error: err.Error()}
	}
	return OpResult{Path: path, Base: name}
}

// resolveBase turns a request's base fields into the revision git is given
// (rev) and the name the result reports (name). See OpRequest for the
// precedence; this is its one implementation, shared by create and list so the
// dialog's "from" line and the branch actually made cannot disagree.
//
// The trunk is the *local* branch, never its remote-tracking counterpart
// (origin/main), for three reasons:
//
//   - no network: a create should not wait on, or fail with, a fetch;
//   - git sets the new branch's upstream to a remote-tracking start point
//     (branch.autoSetupMerge), so a feature branch made from origin/main
//     would track main — and a later plain `git push` would either be refused
//     or, under push.default=upstream, push the feature work onto main;
//   - a stale local trunk is already visible: it is exactly what the
//     workspace's sync dot says when it shows "behind".
//
// The trunk is passed as "refs/heads/<name>" rather than the bare name
// because git resolves a bare name against refs/tags before refs/heads: a
// tag that happened to share the branch's name would otherwise be the base.
func resolveBase(src string, req OpRequest) (rev, name string, err error) {
	switch {
	case req.Base != "":
		// A leading dash is how an option is spelled, and the base is a
		// positional argument to `git worktree add`. Refused rather than
		// escaped: no revision a user means starts with one.
		if strings.HasPrefix(req.Base, "-") {
			return "", "", fmt.Errorf("invalid base %q: starts with '-'", req.Base)
		}
		return req.Base, req.Base, nil
	case !req.Trunk:
		return "HEAD", "HEAD", nil
	}
	// gitsync applies its own local-disk timeout to the lookup, so a
	// background context is enough here.
	ctx := context.Background()
	if req.DevBranch != "" {
		// A configured branch is taken at its word, as the sync dot takes it:
		// the user said which branch is the trunk, so quietly starting from a
		// different one would make a branch they did not ask for. Failing
		// names the fix instead.
		if gitsync.TrunkBranch(ctx, src, req.DevBranch) == "" {
			return "", "", fmt.Errorf("development branch %s does not exist in this repository "+
				"(create it, change the workspace's development branch, or name a base such as HEAD)", req.DevBranch)
		}
		return "refs/heads/" + req.DevBranch, req.DevBranch, nil
	}
	if b := gitsync.TrunkBranch(ctx, src, ""); b != "" {
		return "refs/heads/" + b, b, nil
	}
	// No main and no master: a repository whose trunk is called something
	// else and has not been configured, or one with no commits on either.
	// HEAD is the only start point left that is certain to mean something.
	return "HEAD", "HEAD", nil
}

// doRemove deletes a checkout folder. It runs from the *main* worktree because
// git refuses to remove the checkout it is running inside of.
func doRemove(req OpRequest) OpResult {
	path := ExpandTilde(req.Path)
	if path == "" {
		return OpResult{Error: "worktree remove: a checkout path is required"}
	}
	entries, err := List(path)
	if err != nil {
		return OpResult{Error: err.Error()}
	}
	if err := Run(RemoveCommand(MainPath(entries, path), path, req.Force)); err != nil {
		msg := err.Error()
		return OpResult{Path: path, Error: msg, Dirty: IsDirtyRemoveError(msg)}
	}
	return OpResult{Path: path}
}

// doStat answers whether a path is a directory here. The resolved path comes
// back with the answer so the caller roots its workspace on what was actually
// checked rather than on the "~/…" it sent.
func doStat(req OpRequest) OpResult {
	path := ExpandTilde(req.Path)
	if st, err := os.Stat(path); err != nil || !st.IsDir() {
		return OpResult{Path: path, Error: "worktree path is not a directory: " + path}
	}
	return OpResult{Path: path, IsDir: true}
}
