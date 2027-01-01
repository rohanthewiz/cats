# Session: the phone says whether a feature branch is pushed

- Session id: `b1831d7d-b538-4cfe-8951-064d84d2eec8`
- Date: 2027-01-01
- Branch: `main` (cats and cats-mobile)
- Previous session: `2027-0101-0911-n116-feature-branch-mark.md`
- Ask: N-118. `ws_git` rows carry `head` since N-116 and cats-mobile drops it. Pin the
  new cats, then say it in the row's subtitle. Then: what should we do next?

## 1. What changed

All of it in cats-mobile. Nothing in cats but this doc and the Next list.

| Commit | What |
|---|---|
| `ac749db` | the pin, cats `7a8b8de` → `d8d66a5` |
| `8b518a7` | `gitHeadPhrase` in `app/windows.go`, its tests, the `windows` golden |

The Windows row's subtitle now ends with the checked-out branch's own state:

| The checked-out branch | The row says |
|---|---|
| not on the remote | `topic not on origin, 2 commits only here` |
| just cut, no commits | `topic not on origin` |
| commits to push | `topic 1 ahead of origin` |
| commits to pull | `topic behind origin` |
| both | `topic diverged from origin, 1 ahead` |
| in sync | `topic in sync with origin` |
| is the trunk, or no answer | nothing more |

## 2. Decisions

- **In sync is said.** The desk draws no mark for it and leaves it to the dot's tooltip. A
  phone has no tooltip, and silence would look the same as a remote that could not be
  asked.
- **The dot stays the trunk's**, as at the desk. A row that is there for its branch alone
  (no main or master, so `sync` is empty) keeps the plain dot.
- **Ahead, behind and in sync go through `gitSyncPhrase`**, so the two halves of a
  subtitle use the same words.
- **A head with no branch name says nothing.** "2 ahead of origin" beside the trunk's
  phrase would be read as more about the trunk.
- **`AgentItem.Type` (N-113) came with the pin and needs nothing here.** It tells a client
  not to offer conversation search on a tool's row, and the phone never offers that.

## 3. Checked

gofmt, `go vet` (native and wasm), `go test -race ./...` and the wasm build pass.

The browser build at 384 px, against a scratch catway with two desktop windows, over real
repositories with remotes on disk:

| Step | The row | After |
|---|---|---|
| Branch never pushed | `topic not on origin, 2 commits only here` | there at first look |
| `git push origin topic` | `topic in sync with origin` | 2.0 s |
| A commit | `topic 1 ahead of origin` | 3.3 s |
| Push, then amend | `topic diverged from origin, 1 ahead` | 1.8 s |
| Checkout of main | the trunk's phrase alone | 2.0 s |

A second repository with no main and a 43-character branch name kept a plain dot, and its
subtitle wrapped onto two lines. Beside two badges the other row's wrapped onto three.

Not checked: a phone, and `behind` outside a unit test.

## 4. What is next

- **The Validate list can be worked now, without a rebuild, but for N-117.** The running
  Cats.app is `86d353d` (built 2026-12-30), and its cathost started with it, so the items
  that say they need a new catway or a restarted cathost have them. Suggested first:
  N-070 (the only one of high value), N-106, N-107, then N-096, N-104 and N-108.
- Then one rebuild of Cats.app for N-117, and one of the phone app for N-111 and N-118.
- Code, if wanted instead: cats-mobile's N-036, its one Open item.

## 5. Useful later

- **There are two Cats.app on this machine.** The one in use is `~/Applications/Cats.app`;
  `/Applications/Cats.app` is from 2026-12-08. N-070 named the old one, and is corrected.
  `go version -m <app>/Contents/MacOS/catway | grep vcs` says which commit a build is.
- **The phone against a scratch desk, unattended:** `scripts/wasm.sh --build-only`, a
  small proxy that serves `wasm/dist` and passes the rest and the upgrade to catway, then
  type `cats://pair?u=http://127.0.0.1:<proxy port>` and tap Pair. A row in the Windows
  tab needs a desktop window, so open catway in a headless Chrome per workspace
  (`/?ws=w2`). Chrome's own window does not go down to a phone's width;
  `Emulation.setDeviceMetricsOverride` does.
- In a cats-mobile test, `h.ctx.Theme()` is grmob's default. The app's colours are
  `themeFor(nil)`.
- zsh here aliases `g`, so a shell function of that name is a parse error that stops the
  whole command. Put such helpers in a `bash` script.

## Left for the user

- Rebuild the phone app to see this (`scripts/build-android.sh --install`).
- The hand checks in section 4.

## Next

Closed: None. Declined: None. Raised: None.
Deferred: None. Promoted: None. Moved: N-118 → Validate. Updated: N-070, N-118.
Full list: `ai_docs/todo/next-list.md`.
