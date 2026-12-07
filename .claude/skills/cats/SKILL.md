---
name: cats
description: Working knowledge for the cats repo (github.com/rohanthewiz/cats), the browser-fronted terminal workspace manager for AI coding agents. Covers where code lives across catway, cathost, catctl, catapp/Cats.app, the embedded web UI and the public wire package; which build and test target a change needs (untagged vs -tags ghostty, make vt, jstest, mkdocs); the end-to-end checklist for a new §7 command; front-end rules; how to check a change live on a scratch catway with real browser input without touching the cats instance this session runs inside; and the repo's commit, docs, session-doc and Next-list conventions. Use for any feature, fix, refactor, debugging session, live check or Validate item in this repo.
---

# cats

cats is a terminal workspace manager for herding AI coding agents, presented
through the browser. Workspaces → tabs → panes, agent detection, session
persistence, plugins, peer sync, an ACP chat panel. It is all Go, plus one
vendored Zig library (libghostty-vt) for VT emulation.

## Before anything else: you are probably inside cats

This repo is developed from inside a running cats. If `CATS_PANE_ID` is set,
this shell is a pane of the user's live instance (process chain: claude → zsh →
`cathost -persistent` → `catapp`/catway). So:

- **Never stop, restart or `kill` the live catway, cathost or Cats.app.** Any of
  them ends this session. Never kill cats processes by name (`pkill catway`,
  `killall cathost`), because the live ones carry the same names. The user's
  global rule also applies: never kill all processes.
- **Never point catctl at the live socket for an experiment.** The inherited
  `CATS_CONTROL_SOCKET` drives the user's real panes. Use a scratch instance
  (below) for anything that creates, closes, types into or reconfigures panes.
- **Quitting Cats.app ends the session**, so a check that needs a relaunched app
  is the user's to run. Build and install it if the task calls for that, then
  list exactly what to click under "Left for the user" in the session doc.
- `make local` and `make macapp` replace the user's installed `~/bin` daemons
  and the installed `Cats.app` (`/Applications`, or `~/Applications` when this
  account cannot write `/Applications`). Both swap files safely under a running process,
  but they are installs. Run them only when the task is to ship or validate a
  build, and say that you did.

## Map

| Piece | Where | Role |
|---|---|---|
| catway | `cmd/catway/` | The server: single-owner event loop over `app.Session`, web UI over WebSocket, control and hook sockets, persistence, auth/TLS |
| cathost | `cmd/cathost/`, `internal/orchestration/` | Terminal daemon: PTY + libghostty-vt per pane; `-persistent` keeps shells alive across catway restarts |
| catctl | `cmd/catctl/` | CLI over the control socket (the same command table the browser uses), plus families such as `plugin` and `integration` (offline), `pair`, `completion`, `probe` |
| catapp | `cmd/catapp/` | Mac launcher: supervises its own cathost + catway, WebKit window → `Cats.app` / `Cats Client.app` |
| web UI | `cmd/catway/web/` | Go `element` markup + `css/NN-*.css` + `js/NN-*.js`, embedded into the binary. See [references/web-ui.md](references/web-ui.md) |
| wire | `wire/` | **Public**, stdlib-only §7 vocabulary: command names, params/result structs, down-messages. cats-todo, cats-mobile and cats-git import it by go.mod pin |
| session model | `internal/app/` | `Session` + `Dispatcher` (`commands.go` is the one command switch); `wire_aliases.go` re-exports wire |
| durable state | `internal/workspace/`, `internal/persist/` | Workspace/tab/pane snapshot shapes and on-disk state (`~/.local/state/cats`) |
| browser protocol | `internal/browserproto/` | WS framing; also has a `wire_aliases.go` |
| control API | `internal/ctlproto/` | Newline-framed JSON over the control socket |
| plugins | `internal/plugin/` | `cats-plugin.toml`, install/link/update, `~/.config/cats/plugins` |
| config | `internal/config/` | `~/.config/cats/config.json`; every default in `config.example.json`, every key commented in `config.example.yaml` |
| theme | `internal/theme/` | Built-in palettes and the derivation table; source of truth for colour vars |
| VT engine | `third_party/libghostty-vt/` | Vendored Zig, built by `make vt` into `zig-out/` |
| buildbadge | `buildbadge/` | Its own Go module, joined by `go.work`, pinned in go.mod |
| docs site | `docs/`, `mkdocs.yml` | Architecture, protocols, subsystems, reference. Start at `docs/architecture/index.md` |
| project memory | `ai_docs/` | Session docs (`claude_sessions/`), the living Next list (`todo/next-list.md`), plans |

Seams with their own versioning:

- **orchestration** (catway ↔ cathost, `internal/orchestration/protocol.go`).
  A persistent cathost outlives catway upgrades, so a new catway must keep
  talking to an older daemon. Additive requests go behind a **feature string**
  that the daemon advertises in its welcome. Do not bump `ProtocolVersion` for
  them, because that locks out every deployed daemon one version behind.
- **wire** (every client). Additive fields use `omitempty`. A rename or removal
  breaks cats-todo, cats-mobile and cats-git at their next `go get`.

## Build and test

The CGO terminal path compiles only with `-tags ghostty` and the vendored
pkg-config. The Makefile wires that up. Everything else builds untagged.

| Change touches | Run |
|---|---|
| any Go | `make build test vet` (untagged; covers `./...` **and** `./buildbadge/...`) |
| `cmd/catway`, `cmd/cathost`, `internal/orchestration`, `internal/terminal`, anything CGO | `make test-ghostty`, and `make race-ghostty` for concurrency |
| `cmd/catway/web/js/*` | `make jstest` (Node; it skips loudly when Node is missing) |
| `buildbadge/` | also `make build-pinned` (GOWORK=off, against the pinned tag) |
| `docs/` | `mkdocs build --strict` if mkdocs is installed. **No `!!!` admonitions**: gkdocs renders them literally, so use `> **Note — …**` |
| before calling it done | `make check`, CI's Go and JS jobs in order (CI's docs job is the mkdocs row above) |

- `make vt` (about 2 min, first time online) builds libghostty-vt. Every
  ghostty target first runs `vt-fresh`, which **fails** when the vendored
  source is newer than the built library. The fix is `make vt`. Do not reach
  for `VT_STALE_OK=1` unless you are building an old checkout on purpose.
- A one-off tagged command outside make:
  `PKG_CONFIG=$(command -v pkg-config || echo scripts/pkg-config-lite) PKG_CONFIG_PATH=$PWD/third_party/libghostty-vt/zig-out/share/pkgconfig go test -tags ghostty ./cmd/catway/ -run TestX`
- Plain `go build ./cmd/catway` "succeeds" with a stub that only prints
  "catway requires -tags ghostty". That stub is not a working build.
- Build for checks into a scratch dir, never `bin/`. `make local` and
  `make macapp` copy from `bin/`.
- The web UI is embedded at compile time. After a CSS/JS/markup edit, rebuild
  **and restart** catway. A browser reload alone serves the old page.

## Recipes

- **New or changed §7 command** (anything a client sends: browser, catctl,
  plugin): follow [references/adding-a-command.md](references/adding-a-command.md).
  It spans wire → aliases → dispatcher → session → persistence → catctl →
  browser → docs → downstream, and census tests fail if a step is skipped.
- **Front-end change**: [references/web-ui.md](references/web-ui.md). One
  closure, ordered part files, asset lists a test checks, the jstest harness,
  theme vars, and UI conventions.
- **See it working, or run a Validate item's browser half**:
  [references/live-checks.md](references/live-checks.md).
  `scripts/scratch-cats.sh` starts an isolated cathost + catway, and
  `scripts/cdp.mjs` drives headless Chrome with real input.
- **New config key**: the struct field and its default in
  `internal/config/config.go`. Then regenerate `config.example.json` from
  `Default()` with `go test ./internal/config -run TestExampleJSON
  -update-example` (the test fails on drift; do not hand-edit it). Add a
  commented entry to `config.example.yaml` and to
  `docs/reference/configuration.md`. Theme and keybinding edits apply with
  `catctl reload`; server keys need a catway restart.
- **New theme colour**: add it to the derivation table (or the required keys)
  in `internal/theme/theme.go` and give `cats-green` a hand-authored value.
  Reference it as `var(--x, <fallback>)` with the same fallback in
  `css/01-theme.css`'s `:root`.
- **New agent for the chat panel**: one entry in `Backends()` in
  `internal/acpchat/backend.go`.

## Conventions

- **Comments explain why.** The code base is heavily commented with design
  reasoning: why this seam, which bug a guard exists for, what was tried and
  rejected. Match that density, and do not strip existing comments. Diagrams in
  comments are welcome where a flow is hard to follow.
- **Docs move with behaviour.** A user-visible change updates the matching page:
  `docs/reference/cli.md` for catctl verbs, `docs/protocols/control-api.md` for
  §7 commands, `docs/concepts.md` for new nouns, `docs/subsystems/*` for the
  subsystem. Update `README.md` only for headline features.
- **Labels:** a trailing `…` means a dialog or submenu comes before the action
  fires. A row that acts at once has none.
- **Generated-looking files are hand-edited now.** The two `wire_aliases.go`
  files say "Code generated by aliasgen", but aliasgen no longer exists. Add
  lines by hand, keeping gofmt alignment.
- **Old session docs use pre-rebrand names** (herdr-web, gateway, termhost,
  herdrctl → cats, catway, cathost, catctl). `herdr.dev` is still the live
  agent-manifest host, deliberately.
- **Commits go straight to `main`.** No branch and no PR. Push when asked.
  Subject: `Area: what changed (N-0xx)`, such as `Keys: …`, `Wire: …`, `Pane input: …`,
  `Workspace settings: …`, or a plain sentence. The body explains why, says what
  was checked live, and ends with the Co-Authored-By trailer.
- **Session docs and the Next list:** `/sess-save` writes
  `ai_docs/claude_sessions/YYYY-MMDD-HHMM-<slug>.md` and edits
  `ai_docs/todo/next-list.md` in place by its Conventions section (permanent
  N-IDs, Open / Validate / Roadmap / Closed). `/next-list` reviews the list,
  `/work-next-list` works it unattended, and `/sess-wrap` saves, commits and
  pushes. Commit the session doc and next-list together.
- **Downstream after a `wire/` change:** in `~/projs/go/cats-todo`,
  `~/projs/go/cats-mobile` and `~/projs/go/cats-git`, run
  `go get github.com/rohanthewiz/cats@<sha> && go mod tidy`, then build. Never
  redeclare a wire type locally. For cats-mobile, also check
  `internal/catsclient/session.go`'s down-message switch
  (`TestEveryDownTypeHasAnArm`).
- **Persistence:** the session snapshot is JSON (`internal/workspace`,
  `internal/persist`). The two embedded stores in this repo, the command ledger
  (`internal/ledger`) and peer grants (`internal/peergrant`), use
  `github.com/rohanthewiz/btypedb`, which is fine for simple stores like
  those. Leave them on it, and extend an existing store rather than adding a
  second one where a subsystem already has one.
  Use `github.com/rohanthewiz/bytdb` for anything new with more than a couple
  of columns, especially where it saves a good chunk of code (typed records,
  indexes and queries you would otherwise hand-roll over a KV). When in doubt
  between the two, pick bytdb.
