# Session: a feature branch shows whether it has been pushed

- Session id: `f0bae07c-bf88-4695-977d-b05cc676cf8a`
- Date: 2026-12-30, saved 2027-01-01
- Branch: `main`
- Previous session: `2026-1230-0240-n113-cmd-f-tools-and-validate-checks.md`
- Ask: the sidebar watches main / master. Also say when the feature branch that is
  checked out has no counterpart on origin, or has commits origin does not. (The
  sample that came with the request is private and is not described here.)

## 1. What changed

Commit `d8d66a5` (N-116). A mark after the workspace's name, beside the dot and apart
from it:

| Mark | The checked-out branch |
|---|---|
| `local` | is not on the remote |
| `↑2` | has two commits the remote's copy lacks |
| `↓` | lacks commits the remote's copy has |
| `↑2↓` | both, as after a rebase or an amend |
| none | is in sync, is the trunk, or the remote could not be asked |

| Where | What |
|---|---|
| `internal/gitsync` | `Status.Head`, with states `unpublished` and `diverged`; one `ls-remote` for both branches when they share a remote |
| `internal/gitbranch` | `Fingerprint`: changes when a commit, push, fetch or checkout moves the branch |
| `internal/orchestration` | feature `git_head` |
| `wire` | `WorkspaceGitInfo.Head` (`GitHeadInfo`), additive |
| `cmd/catway/gitsync.go` | `watchWorkspaceGit`, `pokeWorkspaceGit`, `askWorkspaceGit` |
| `07-workspaces.js`, `09-hovercard.js` | `branchMark`, `gitHeadText`, a Branch row in the hover card |

## 2. Decisions

- **A second mark, not a new meaning for the dot.** N-024 kept the dot on the trunk on
  purpose, and both can be news at once.
- **The branch's own name on its push remote** is what is looked for. The upstream it
  tracks is no guide: a branch cut from origin/main often tracks main.
- **The sync-remote setting is for the trunk only.** In a fork the trunk is held against
  upstream and feature branches are pushed to origin.
- **Diverged is separate from behind**, for the branch only. After a rebase, "pull" is
  the wrong advice. The trunk's three states are unchanged, since older clients colour
  by them.
- **Watch git's files, not git commands.** The first version asked again when a git
  command ended, from the shell integration's marks. The live check showed that this
  never fires without the integration installed, and it could not see an agent's git
  at all. It was taken out before the commit.
- **The local cathost is passed over if it lacks `git_head`.** catway has the same
  filesystem, so upgrading catway is enough and the shells in an old cathost stay.
- **The later question wins** when a sweep and a single question overlap, so a sweep that
  set off before a push cannot put "not pushed" back.

## 3. Checked

On a scratch catway in headless Chrome, twice: with a cathost built from the commit
before, and with a new one. Each step is a command typed in the pane.

| Step | Mark | After |
|---|---|---|
| New workspace, branch never pushed | `local` | 0.6 to 5.2 s |
| `git push origin <branch>`, no `-u` | none | 3.8 to 3.9 s |
| A commit | `↑1` | 3.1 s |
| Push, then amend | `↑1↓` | 2.9 to 3.1 s |
| Reset to an older commit | `↓` | 2.8 to 3.0 s |
| Checkout of main | none | 2.9 s |
| A new branch | `local` | 3.0 to 3.1 s |

The dot stayed green throughout. At a sidebar width of 150px the name shortens and the
mark does not.

`make fmt-check vet build build-pinned test jstest vet-ghostty race-ghostty` passes (44
packages in the race run). After taking in `7f29738` from origin, the catway, web and
wire packages and jstest were run again and pass.

Not checked: Cats.app, a remote that asks for credentials, a cathost on another machine.

## 4. Useful later

- **Tests that start git processes time out when suites run side by side** on this Mac.
  Three at once gave three failures (`internal/plugin`, `internal/orchestration`), all
  timeouts, and all passed alone. Run the ghostty race suite by itself.
- `internal/gitsync`'s tests run in parallel now: 60 s down to 35 s under `-race`.
- **To check a new catway against an old cathost:** `git archive HEAD` into a scratch
  folder, build `cmd/cathost` there with this repo's `PKG_CONFIG_PATH`, then replace the
  scratch cathost by its recorded pid.

## 5. Limits

- The mark is about the workspace's own folder. A pane moved to another repository is not
  covered.
- A push on another machine shows at the two-minute sweep.
- A push to a remote with no fetch refspec leaves nothing in git's files to notice, so it
  shows at the sweep too.

## Left for the user

- Rebuild and relaunch Cats.app to get the mark. The running cathost can stay.

## Next

Closed: N-116. Declined: None. Raised: N-116, N-117, N-118.
Deferred: None. Promoted: None. Moved: None. Updated: N-024.
Full list: `ai_docs/todo/next-list.md`.
