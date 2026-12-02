# New worktrees start from the development branch (N-066)

Session: `51188f30-6959-4df4-891b-068dee2dbbc4`

The user pasted N-066 from the Next list. The item had been parked as "the
user's call" because it changes today's behaviour, and pasting it was taken
as the go-ahead.

## The change

`worktree.create` used to run `git worktree add -b <branch> <path> HEAD`, so a
worktree made while the pane sat on a feature branch silently stacked on it.
Now the start point is resolved like this:

```
base param set ───────────────► that revision, as given ("HEAD" = old behaviour)
workspace dev_branch set ─────► refs/heads/<dev_branch>, or fail if it is missing
automatic ────────────────────► refs/heads/main, else master, else HEAD
```

### Where each piece lives

- **`internal/gitsync`**: new `TrunkBranch(ctx, dir, want)`, a thin export of
  the existing `trunk` lookup. "Automatic" therefore picks the same branch the
  sidebar's sync dot compares, by one rule.
- **`internal/worktree/ops.go`**:
  - `OpRequest` gained `Base`, `Trunk` and `DevBranch`. `OpResult` gained
    `Base`, the start point by name.
  - `resolveBase` is the one implementation, and both create and list call it.
  - With no base fields the request means `HEAD`, so an older catway talking to
    a newer cathost gets what it always got. An older cathost ignores the
    fields, branches from `HEAD` and returns no `Base`.
  - The base is resolved before `MkdirAll`, so a refused create leaves no empty
    parent folder.
  - A user-supplied base starting with `-` is refused, because it is a
    positional argument to git.
- **`wire/vocab.go`**: `WorktreeCreateParams.Base`, `WorktreeCreateResult.Base`
  and `WorktreeListResult.Base`, all omitempty. These are additive, so
  cats-todo and cats-mobile, which pin `wire`, are unaffected.
- **`cmd/catway/worktrees.go`**:
  - List and create send `Trunk: true` and the anchor workspace's `DevBranch`.
    The new `anchorSettings(pid)` reads it through `session.PaneWorkspace`.
  - The new workspace inherits the source workspace's `Settings`, because it is
    the same repo with the same trunk. The settings are captured at request
    time and set before `applyModel`, so the first git sweep already sees them.
- **`cmd/catway/web/js/29-worktree.js`**:
  - The new-worktree dialog now has two labelled `.field` rows, **new branch**
    and **from**.
  - **from** is empty by default. Its placeholder is `worktree.list`'s `base`
    (e.g. `develop  (default — or HEAD, a branch, a tag)`).
  - Empty sends no `base`, so the server's resolution still decides.
  - The toast reads "created from <base>", using the base the server reports.

### Design decisions (all in code comments too)

- **The local trunk, not `origin/<trunk>`:**
  - Creating should not touch the network.
  - git's `branch.autoSetupMerge` would make a feature branch started from
    `origin/main` track `main`, and a plain `git push` would then be refused or
    land on `main`.
  - A stale local trunk is already visible on the sync dot.
- **`refs/heads/<name>`, not the bare name.** This was verified in a scratch
  repo. With a tag `main` on the feature tip, `git rev-parse main` returned the
  tag's commit. A test covers it.
- **A configured branch is taken at its word**, as `gitsync.ResolveBranch`
  takes it. One the repo lacks fails the create with a message that names the
  fixes. There is no fallback to `main`.
- **The no-main/no-master fallback is `HEAD`**, so "automatic" never fails a
  create that the old behaviour would have made.

## Tests

- **`internal/worktree/base_test.go`** (new): real-git cases covering
  - no base fields → `HEAD`
  - `Trunk` → `main`
  - `Trunk` → `master`
  - neither branch present → `HEAD`
  - a configured `develop`
  - a missing configured branch: an error, no folder, and a list with no base
  - an explicit base that beats the trunk
  - an option-shaped base refused
  - a same-named tag ignored
  - list reporting the default base
- **`cmd/catway/worktrees_test.go`**: `TestWorktreeCreateStartsAtTheDevBranch`
  checks that the list and create requests carry trunk and dev branch, that the
  result `Base` flows through, that the new workspace inherits `dev_branch`, and
  that an explicit `HEAD` passes through.
- **`internal/app/record_test.go`**: the recorded-params census caught the new
  `base` field, as designed, and classified it `ClassPlain`.
- `go test ./...`, `go test -tags ghostty ./cmd/...`, all 29 jstest files,
  `gofmt` and `go vet` are clean.

## Live check

The binaries were built into `scratchpad/n066/bin`, leaving `bin/` alone. The
scratch cathost and catway ran with isolated XDG and plugin dirs, socket paths
relative to the repo (`../h.sock`, `../c.sock`), and port 8532. The scratch
repo had `main` at 7ed9549, with the pane on `feature` at 40398b4, one commit
ahead.

### Over `catctl`

- `worktree.list` → `base: "main"`.
- Create with no base → from `main` (7ed9549).
- Create with `base: HEAD` started at 7ed9549, not at `feature`. This was
  correct: the first create had focused the new workspace, which sits on
  `main`. A worktree command with no pane anchors on the focused pane, so
  scripts should pass `pane`. Re-run as `{"pane":1,"base":"HEAD"}` → from
  `feature` (40398b4).
- `set-ws w1 dev-branch develop` while `develop` did not exist:
  - the list had no `base`;
  - the create failed with "development branch develop does not exist in this
    repository (…)";
  - no folder was made.
- With `develop` created (2bb46c1): list `base: "develop"`, the create started
  at 2bb46c1, and the new `w5` had `dev_branch: develop`.

### Headless Chrome

Driven over CDP with real ⌘K, typed text, Tab and Enter
(`scratchpad/n066/wt-cdp.mjs`).

- The dialog showed **new branch** (generated slug, selected) and **from**, with
  the placeholder `develop  (default — or HEAD, a branch, a tag)`.
- Enter created from `develop` (2bb46c1), and the toast read "worktree
  worktree/silver-cloud-5c4f created from develop".
- Tab, then typing `HEAD` and Enter, created from `feature` (40398b4), and the
  toast read "… created from HEAD".
- The screenshots look right. The two fields stack with the dialogFields
  spacing.

The Chrome, catway and cathost processes were stopped by their recorded PIDs.

## Docs

- **`docs/subsystems/worktrees.md`**: a new "Where a new branch starts" section,
  with a mermaid flowchart and the reasons above.
- **`docs/protocols/control-api.md`**: a paragraph on `worktree.create`'s `base`
  and on the `base` in both results.

## Next

Closed: N-066. Declined: None. Raised: None. Deferred: None. Promoted: None.
Moved: None. Updated: None. Full list: `ai_docs/todo/next-list.md`.
