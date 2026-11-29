# New workspace from a repo: reuse an existing checkout; failure toasts held 10s

Session: `88d8a4af-db70-40c1-9f17-02c6ef202ab7`

## Ask

The user said: "The repo github.com/rohanthewiz/spell was created as a
workspace via url "rohanthewiz/spell". The repo was cloned but it was not added
into the workspace list."

Follow-up: "Show Failure toasts for 10s then do a /sess-wrap".

## Diagnosis: nothing was cloned

- `catctl workspaces` on the running app (Cats.app built 2026-11-25 14:18,
  which already has 48f78b2's clone feature) listed no spell workspace.
- `~/projs/go/spell` was the only spell folder on disk. Its file mtimes
  spread from 08:02 to 08:11, and its reflog has a single
  `commit (initial)` entry with no `clone: from …`. A `git clone` writes
  that entry and stamps every file at the same moment, so the folder was never
  cloned.
- ced's session `2026-1129-0818-n146-shared-spell-module` created the folder:
  `git init`, commit `e8b7e9b` at 08:14:24, then a push to
  github.com/rohanthewiz/spell.
- So when the user asked for a workspace on `rohanthewiz/spell`, the
  destination `~/projs/go/spell` already existed and was not empty.
  `gitclone.Clone` refused it with `already exists: ~/projs/go/spell`, as
  48f78b2 meant it to: an existing destination fails, it is never reused.
  The error toast sat just after the "cloning …" toast and was gone in 4s.
  The user was left with the folder they expected and no workspace.

## Change 1: an existing checkout of the same repo is opened as it is

Design: the request means "a workspace on this project". When the project is
already where the clone would land, the clone has nothing to add. That covers
a clone made earlier, and a repo created in that folder and pushed, which is
how a new repo usually reaches GitHub. Only a checkout whose `origin` names
the requested repo is reused. A plain folder, or a checkout of another repo,
still fails. This keeps 48f78b2's reason for refusing: never open a workspace
on a folder that only shares the repo's name.

```
dest missing / empty ─────────────────────► git clone ─► open workspace
dest = checkout whose origin is req.URL ──► (no git) ──► open workspace (reused)
dest = anything else ─────────────────────► fail "already exists: <dest>"
```

- `internal/gitclone/gitclone.go`: new `CheckoutOf(ctx, dir, url)`.
  - It requires `dir/.git` (a directory, or the file a worktree or submodule
    has). Without that, `git -C` would walk up and answer for a parent repo.
  - It reads the raw `remote.origin.url` with `git config --get`, not with
    `git remote get-url`. get-url applies `insteadOf` rewrites, while clone
    stores the URL as typed.
  - It only reads: no fetch, no checkout. Any doubt answers false, which falls
    through to Clone's "already exists".
- `repoKey` and `sameRepo` decide whether two remote URLs name the same repo.
  - The scheme and user are dropped, so https, `ssh://` and scp
    `git@host:path` agree. The host is lowercased, and a trailing `.git` or
    `/` is trimmed.
  - The path is case-folded only on github.com. A port is kept.
  - A local path becomes `file:` plus the absolute path with symlinks
    resolved. git records local paths as typed and unresolved; a scratchpad
    experiment showed origin set to `…/link/src` and `…/./src`. `.git` is not
    trimmed for local paths.
- `cmd/catway/clone.go`: `startWorkspaceClone` calls `CheckoutOf` off the loop
  goroutine, runs `Clone` only if that is false, and returns
  `WorkspaceCreateResult{ID, Reused}`. If opening the workspace fails after a
  reuse, the error starts "found a checkout at …".
- `wire/vocab.go`: `WorkspaceCreateResult` gains `Reused bool
  json:"reused,omitempty"`. The `WorkspaceCreateParams` doc is updated.
  `internal/app/commands.go`'s Backend comment and
  `docs/protocols/control-api.md` are updated too.
- `cmd/catway/web/js/27-dialogs.js`: when `res.data.reused` is set,
  `createWorkspace` shows a toast: "<repo> was already checked out there —
  opened the existing checkout (nothing was cloned or fetched)". Without it,
  the earlier "cloning …" toast would suggest the files are fresh.

## Change 2: new-workspace failure toasts stay up for 10s

- `cmd/catway/web/js/34-banner.js`: new `const FAIL_TOAST_MS = 10000`, and a
  `toast(text, {ms})` option. Failure toasts stay timed rather than sticky,
  because an error is information, not a question.
- `27-dialogs.js`: both "new workspace: …" failure toasts (the first try and
  the "create folder?" retry) pass `{ ms: FAIL_TOAST_MS }`. Other failure
  toasts in the UI are unchanged (N-074).

## Tests

- `TestSameRepo` covers the spell case, https/ssh/scp equivalence, GitHub
  case folding, and things that must differ (another owner or host,
  gitlab case, a port, local vs hosted, `.git` on disk).
- `TestCheckoutOf` uses real repos:
  - a fresh clone is a checkout of its source;
  - a repo without an origin is not;
  - a subfolder of a checkout is not;
  - a repo created locally with a hand-set origin is (the spell case), and it
    does not count for another repo;
  - a plain or missing folder is not.
- `TestWorkspaceClone` (catway, ghostty tag) pinned the old behavior: an
  existing checkout failed. It now expects:
  - a fresh clone is not `Reused`;
  - a second request opens a workspace on the same checkout with `Reused`
    set, and a local edit in the checkout survives;
  - a non-empty unrelated folder still fails with exactly
    `already exists: <dest>` and opens nothing.
- `repoworkspace.test.mjs` (node is available now, so the suite ran):
  - a reused checkout gets the extra toast, and a real clone does not;
  - both failure paths pass `{ms: 10000}`. The test lifts `FAIL_TOAST_MS`
    from `34-banner.js` via `consts`.
- `make check` (fmt, vet, build, test, jstest, vet-ghostty, race-ghostty)
  passes with exit 0.

## Not done

- The running Cats.app is the Nov 25 build, so neither change is live until
  `make macapp` and a reinstall. Re-running New Workspace with
  `rohanthewiz/spell` after that opens the spell workspace (N-073). The
  other option, `catctl workspace.create --params
  '{"path":"~/projs/go/spell"}'` on the running app, was offered but not run,
  because it may switch the user's view.

## Next

Closed: None. Declined: None. Raised: N-073, N-074.
Deferred: None. Promoted: None. Moved: None.
Updated: None. Full list: `ai_docs/todo/next-list.md`.
