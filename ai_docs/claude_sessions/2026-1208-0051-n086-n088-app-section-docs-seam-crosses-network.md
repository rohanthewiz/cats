# Session: the Mac app's settings are config.json's app section, and the seam crosses a network (N-086, N-088)

- Session id: `97383948-edc8-4755-84d6-91e39eb9ad78`
- Date: 2026-12-08
- Branch: `main` (cats)
- Context: the second half of one `/work-next-list` run. The first half is
  `2026-1208-0048-n080-n089-n084-ctrlv-pinned-paste-client-save-pair-hint`,
  which also has the triage table. These were the last two doable Open items.
- Commit: `2006894` Docs: the Mac app's settings are config.json's app
  section; the seam crosses a network (N-086, N-088)

## N-086: `app.json` → the `app` section

Checked against the code first. `appConfigPath` resolves `CATS_CONFIG` when it
names a JSON file and otherwise the default `~/.config/cats/config.json` (a
YAML `CATS_CONFIG` is left to catway). `saveAppConfig` is
`config.WriteSection(path, "app", cfg)`. `writeFileAtomic` creates a new file
`0600` and keeps an existing file's mode. `loadAppConfig` imports a legacy
`~/Library/Application Support/cats/app.json` once, when the section is
missing. The settings screen's **app** tab edits `mode` and `presets`.

Rewritten to match:

| File | Change |
|---|---|
| `docs/getting-started.md` | path table row: the `app` section of the config file |
| `docs/reference/configuration.md` | path table row, with the one-time import |
| `docs/reference/cli.md` | `catapp`'s second source is the `app` section; the example is wrapped in `"app": {…}`; Settings › app and the import are named |
| `docs/architecture/choosing-a-topology.md` | the "Follows the client" diagram node; a note that `config.json` sits on both sides of the diagram as two different files; the Mode 1 bullet |
| `docs/architecture/standalone-mac.md` | Restore paragraph and the "superset" line |
| `docs/architecture/mac-client-linux-server.md` | topology diagram node, the connect-flow `saveAppConfig` step, later-launch text, window restore, presets, and the settings section, now headed "The `app` section" with the shared file, lock, `0600` and the legacy import |

Every `app.json` mention left in `docs/` is about the import. No page linked to
the old `#appjson` anchor.

## N-088: "Mixing modes"

Its last paragraph said catway dials a unix socket, so cathost must share its
host. That was replaced with a third combination, **Panes on another machine**.
It points at `hosts` (configuration.md#hosts), covering an ssh-forwarded socket
or `tls://` with a token and a pinned certificate, and at `catctl
attach-host`/`detach-host` on a running catway. The intro now says three
combinations. The modes table's "Orchestration seam" row still says unix
socket, which is right for each mode's default.

`make build test vet` passes. mkdocs is not installed here, so the site build
was not run. The edits are prose, table rows and two mermaid labels, with no
admonitions.

## Left for the user

- **Cut a cats-todo release** carrying `a5be74c` (N-080), so the installed
  plugin (v0.49.0) gets the pinned ctrl+v. Carried from the previous doc.
- Every Validate item still needs hands-on work: the Cats.app and Cats
  Client.app passes (N-001, N-013, N-014, N-054, N-068 to N-073, N-085), a
  Linux peer (N-012), real claude sessions (N-056), the live gonotes restart
  (N-062), and a machine with Gemini CLI (N-077).

## Next

Closed: N-086, N-088. Declined: None. Raised: None.
Deferred: None. Promoted: None. Moved: None. Updated: None.
Full list: `ai_docs/todo/next-list.md`.
