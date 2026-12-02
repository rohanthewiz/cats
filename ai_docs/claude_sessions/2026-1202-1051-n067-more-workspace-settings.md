# 2026-12-02 10:51 — N-067: more workspace settings (sync remote, idle agents, start dir, env)

Session: `1214c94a-eac6-485d-a357-6a1e00096192`

## Request

Next-list item N-067 listed four possible settings for the workspace
"settings…" dialog that nobody had chosen between yet. I surveyed all four and
asked which to build. The user picked three:

- **Sync remote** — the remote the sync dot compares (`upstream` in a fork).
- **Clean/sleep agent mode** — the per-workspace default for idle agents
  (leave / park).
- **Start dir + env for new tabs.**

**Default host was not chosen.** `IdentityCwd` is a path on the workspace's
current host. The sync dot, peer sync and `healStartDirs` all read it that
way. Changing `HostID` after creation is therefore "move this workspace to
another machine", not a preference.

## What was built

Each setting follows the dev-branch pattern from `2026-1021-1050`: one field
on `workspace.Settings`, one pointer on `WorkspaceSettingsParams`, one flat
field on `WorkspaceSettings` (in `workspace.list` and the layout), one dialog
row and one `set-ws` key.

```
dialog / catctl set-ws / plugin
  → workspace.settings {id, dev_branch?, sync_remote?, idle_agents?, start_dir?, env?}
  → app.settingsPatch: every named field Normalize*d first (one bad = nothing changes)
  → Session.UpdateWorkspaceSettings (Clone + Equal; Env makes the struct non-comparable)
  → Backend.WorkspaceSettingsChanged → layouts + save + resweep dot
        sync_remote ─► gitSyncTarget.remote ─► RequestGitSync.Remote ─► gitsync.ResolveAgainst
        idle_agents ─► app/clean.go defaultAgentsMode (when params.agents == "")
        start_dir   ─► tab.create skips neighbour inheritance; catway createPane → paneStartDir
        env         ─► catway createPane: ws env under cats's vars, under tab.create's env
```

### Model (`internal/workspace/settings.go`)

New fields:

- `SyncRemote`
- `IdleAgents` (`""` = leave, `IdleAgentsPark`)
- `StartDir`
- `Env map[string]string`

Because `Env` is a map, `==` no longer compiles on the struct. Three methods
replace it:

- `Equal` compares field by field. `TestSettingsEqualCoversEveryField` uses
  reflection to fail when a new field is left out of `Equal`.
- `Clone`.
- `IsZero`, now written as `Equal(Settings{})`.

`SetSettings` and the snapshot clone the map.

Validators:

- `NormalizeSyncRemote` reuses the branch ref-name rules. The rule body was
  factored out of `NormalizeDevBranch` into `refNameProblem`. ':' is
  refused, so URLs are refused too.
- `NormalizeIdleAgents`: "leave" → "", "park" → "park", and "command" is
  refused because it needs text.
- `NormalizeStartDir` checks shape only: control chars, length, a leading
  `~` refused, `path.Clean`, and "." → "". It cannot stat, because the path
  may be on a remote host and validation runs on the loop goroutine.
- `NormalizeEnv`:
  - names must match `[A-Za-z_][A-Za-z0-9_]*`;
  - `CATS_*` names are refused (`ReservedEnvName`);
  - values may not contain NUL or line breaks, so the dialog's
    one-line-per-variable format round-trips;
  - at most 64 variables, each value at most 4096 bytes;
  - an empty map becomes nil.

`Workspace.StartDir()` resolves a relative start dir against `IdentityCwd`
with `path`, not `filepath`, because the host may be remote.

`Settings.ForCheckout(srcDir)` decides what a worktree inherits. An absolute
start dir inside the source checkout is rebased to a relative one. One outside
the checkout is kept.

### Server

- **`internal/app/wssettings.go` `settingsPatch`.** All validation happens
  before the patch closure exists, so a refused field changes nothing at all.
- **`clean.go`.** An explicit mode is validated before the workspace is
  resolved. `""` then becomes `defaultAgentsMode(ws)`. This is a wire
  semantics change: `""` used to mean leave. It is backward compatible,
  because the setting defaults to leave.
- **tab.create.** When `ws.StartDir() != ""` and the tab goes to the
  workspace's own host, the neighbour-cwd inheritance is skipped. Nothing is
  staged, so catway's `createPane` places the pane.
- **`createPane` (catway).**
  - `paneStartDir` overrides `paneCwd` for fresh panes. It is host-scoped by
    `workspaceHostOwns`.
  - A restored cwd still wins.
  - A wake-resumed agent (resume plan, no restored cwd) goes back to
    `paneCwd`, the folder. claude finds a session by its directory.
  - Staged plans still win.
  - The workspace env goes under paneEnvMap and the control socket, and under
    `plan.Env`. `CATS_*` keys are skipped at merge too, which covers a
    hand-edited session file. Not every CATS var is always set: an empty
    control socket, or a plugin id only on plugin panes.
- **gitsync.** `ResolveAgainst(ctx, dir, branch, remote)`. `ResolveBranch`
  now wraps it. A named remote is taken at its word: a missing one gives
  Unknown, and `Status.Remote` names it.
- **Protocol.** `RequestGitSync.Remote` is omitempty, set on the constructed
  value so `NewRequestGitSync`'s signature is unchanged. Old cathosts ignore
  it.
- **Worktrees.** `startWorktreeCreate` inherits
  `anchorSettings(pid).ForCheckout(anchorWorkspaceDir(pid))`.

### Clients

- **catctl.**
  - `set-ws <id> <setting> [value...]` accepts `dev-branch`, `sync-remote`,
    `idle-agents`, `start-dir` and `env`.
  - `env` takes KEY=VALUE words and replaces the whole set. With no words it
    sends `{}`.
  - Single-value settings refuse a second word rather than joining it. Quote
    a path that has spaces.
  - The setting slot completes from `wsSettingKeys` (new `argWsSetting`).
  - `clean-ws` / `sleep-ws` gained `leave`.
- **Browser.**
  - `dialogFields` gains `rows` (a `<textarea>`). There a plain Enter is a
    newline and ⌘/Ctrl+Enter submits. Monospace, vertical resize only.
  - `openWorkspaceSettings` has six rows.
  - Pure helpers: `wsSettingsPatch`, which sends only the fields that changed
    vs `w` and parses env only when the text changed; `envText`;
    `parseEnvText`; `sameEnv`.
  - The draft reopens on a refusal, from the client or the server.
  - The clean menu and palette rows send `"leave"` explicitly.
  - The sleep dialog's values are `leave` / `park`, preselected from
    `w.idle_agents`.
- **Docs.**
  - `control-api.md`: Settings table and rules; the clean section's `""`
    semantics; the tab.create start_dir note.
  - `cli.md`: synopses, a `set-ws` table and examples, clean `leave`.
  - `worktrees.md`: the inheritance and rebase.

## Verification

- Tests added or extended:
  - workspace: the normalizers, Equal coverage, Clone, StartDir, ForCheckout,
    and the persist round trip with every field;
  - gitsync: the fork case, with automatic giving synced vs origin and
    upstream giving behind, plus a missing named remote;
  - the host round trip with `remote: upstream`;
  - dispatcher: all fields, no-op env, one-bad-field refuses the whole patch,
    and the record classification;
  - clean and sleep following the setting, explicit leave overriding it, and
    a bad mode reported first;
  - tab.create with a start dir: nothing staged;
  - catway `createPane` precedence (start dir/env, restored, resumed,
    staged, reserved env skipped) and the git plan carrying the remote;
  - worktree inheritance including the rebase;
  - catctl builders;
  - jstest `wssettings.test.mjs`.
- `make fmt-check vet test jstest`, `go vet -tags ghostty ./...` and
  `go test -tags ghostty ./...` are all green.
- **Live check.** A scratch cathost and catway ran in `scratchpad/n067`:
  relative sockets, isolated XDG/plugins/config, port 8533, and binaries
  built into the scratchpad. The repo was fork-shaped: main level with
  `origin`, and `upstream` one commit ahead.
  - catctl set all four. Every refusal exited 1 with the server's words: a
    URL remote, idle-agents `command`, `~/x`, `CATS_PLUGIN_ID`, `1BAD`, and an
    unquoted two-word path.
  - `new-tab` opened in `repo/web`, and the shell printed
    `ENV=[development|hello there|w17:pJ]`, with `CATS_PANE_ID` intact.
  - `sleep-ws w1` with no mode slept the workspace. `wake-ws w1` started its
    shell in `repo/web`.
  - Headless Chrome over CDP with real keys (`settings-cdp.mjs`,
    `reopen-cdp.mjs`):
    - the dot read "main vs upstream: the remote has commits you do not —
      pull";
    - the dialog opened on every value;
    - Tab skipped the hidden branch box;
    - a plain Enter in the env box added a line, and ⌘Enter saved;
    - the toast read "repo — sync remote automatic · env: 3 variables", and
      the dot became "main vs origin: in sync" within 3 s;
    - a bad env line and a server refusal (`CATS_PLUGIN_ID`) both reopened
      the dialog on the typed draft, with the edited start dir kept;
    - the sleep dialog opened on "park".
  - Scratch processes stopped by PID.

## Gotchas

- `internal/orchestration/handshake_test.go` and every `cmd/catway` file are
  `//go:build ghostty`. A new catway test file needs the tag, and a plain
  `go test -run` on those packages silently runs nothing.
- The jstest `eq` compares JSON strings, so object key order matters. Use
  `sameEnv` for maps.
- The failtoast sweep reads toast argument text. `toast("settings: " +
  patch.error)` matches `error`, so it must carry `FAIL_TOAST_MS`.
- The `cmdHarness` log also records the `workspace.list` used to read
  settings back. Assert on `*h.log` before reading back.

## Next

Closed: N-067. Declined: None. Raised: None. Deferred: None. Promoted: None.
Moved: None. Updated: N-001 (a Cats.app check of the env box's ⌘Enter).
Full list: `ai_docs/todo/next-list.md`.
