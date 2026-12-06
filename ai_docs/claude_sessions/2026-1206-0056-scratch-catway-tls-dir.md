# Session: scratch catways get their own TLS pair (N-087)

- Session id: `3e88a442-3a38-4e16-b5d5-de8c94ae6e31`
- Date: 2026-12-06
- Branch: `main` (cats)
- Context: started from a `/clear`, with N-087 pasted from
  `ai_docs/todo/next-list.md`. The item was raised by the previous doc,
  `2026-1206-0038-cats-client-cert-pinning`.
- Commit: `020fd5b` Scratch catway: keep catway's TLS pair inside the scratch
  dir (N-087)

## The problem

`scratch-cats.sh` isolates a scratch cats by environment: XDG roots,
`CATS_PLUGINS_DIR`, `CATS_BIN_DIR` and `CATS_CONFIG` all point inside `<dir>`.
catway's self-signed TLS pair is the one path that environment does not reach.
`resolveTLS` caches it under `os.UserConfigDir()`, which on macOS is
`~/Library/Application Support/cats` whatever `XDG_CONFIG_HOME` says. That
directory holds the live desk's `catway-cert.pem`, the certificate the phone and
Cats Client.app have pinned. So a scratch catway with TLS on served the desk's
certificate. Given a `--tls-san` the cached pair did not cover, it would have
minted a new pair over it, and every pin would have broken. The LAN listener
(`--lan-addr`, always HTTPS) goes through the same `resolveTLS`, so it had the
same exposure.

## The choice

The item offered two fixes: a TLS mode for `up` that mints into `<dir>`, or an
`isolate` that points `HOME` inside `<dir>`. I took the first, as a catway flag:

- **`catway --tls-dir DIR`**, threaded through `resolveTLS` to both the main and
  the LAN listener (`startLAN` gained a `tlsDir` parameter). It is flag only,
  with no config key, the same as `cathost -tls-dir`: it says where a process
  keeps an identity, not how the server behaves. It is unused with
  `--tls-cert`/`--tls-key` and says nothing about it, since nothing is minted in
  that case. It does not imply `--tls`.
- **Why not `HOME`:** catway reads `HOME` in many places (start dir, theme load,
  usage sidebar, agent session detection, shell integration), and cathost passes
  it to every pane shell. Redirecting it would have changed what a live check
  sees: the user's rc files, prompts and usage numbers would all disappear.
- **Why the default stays `os.UserConfigDir`:** moving it to follow
  `XDG_CONFIG_HOME`, as `internal/config` does, would look tidier, but any desk
  whose catway inherits that variable would then mint a fresh pair on upgrade
  and break every pin. The comment on `resolveTLS` records this, and
  `TestResolveTLSDefaultsToUserConfigDir` pins it.

## What shipped (`020fd5b`)

- `cmd/catway/main.go`, `lan.go`: the `--tls-dir` flag, passed to `resolveTLS`
  in both places.
- `cmd/catway/tlsdir_test.go`, three tests:
  - minting goes into `--tls-dir`, and the default dir is not even created;
  - the default is `os.UserConfigDir()/cats`;
  - operator PEMs leave `--tls-dir` untouched.

  Each first points `HOME` and `XDG_CONFIG_HOME` at a temp dir, so a bug cannot
  reach the developer's real pair.
- `scratch-cats.sh`:
  - `up` always passes `--tls-dir <dir>/tls`, whether or not TLS was asked for,
    because the config file can also turn TLS on;
  - `up <dir> [port [catway-flag…]]` passes the extra flags after its own, so
    they can also override one (`--auth password`). It uses `"$@"` directly,
    not an array: macOS bash is 3.2, where an empty array under `set -u` is an
    error;
  - it waits for catway's own "serving at" line and prints that URL, so a TLS
    run says `https://`, and it prints the `tls/` dir when one was made.
- `cdp.mjs`: `openPage(url, { args })` appends extra Chrome flags, so headless
  Chrome can load a self-signed scratch page with
  `--ignore-certificate-errors`. Before this, it could not load one at all.
- `references/live-checks.md`:
  - a "TLS on a scratch catway" section: the command, how to see which
    certificate is being served, and why the flag is needed;
  - catway and cathost started by hand need `--tls-dir`/`-tls-dir` too, or a
    scratch `openssl` pair passed with `--tls-cert`/`--tls-key`. The `openssl`
    recipe was run and gives `subjectAltName=IP:127.0.0.1`;
  - a gotcha: paths outside `XDG_*` are not isolated on macOS.
- Docs: `--tls-dir` in `docs/reference/cli.md`. `docs/subsystems/auth-and-tls.md`
  says why the pair does not follow `XDG_CONFIG_HOME` on macOS, and why a second
  catway on the same machine needs its own `--tls-dir`.

## What the live run showed

On a scratch instance (`<scratchpad>/sc`, port 8532):

| Step | Result |
|---|---|
| live `catway-cert.pem` before | Sep 2 15:38:10, sha256 `a19a0825…390e00` |
| `up "$S" 8532 --tls --tls-san scratch.test` | printed `https://127.0.0.1:8532` and `TLS pair: <dir>/tls`; log: "using self-signed TLS certificate in <dir>/tls covering [scratch.test]" |
| served certificate (`openssl s_client`) | `B7:FF:11:A2…:A1:D5`, the same as `<dir>/tls/catway-cert.pem`; live is `D3:98:2A:A6…:50:55` |
| scratch cert SANs | `scratch.test` plus the hostname, loopback and interface IPs |
| `curl -k` | 200 |
| headless Chrome with `args: ["--ignore-certificate-errors"]` | loaded, `https:`, title "Cats Mux · sc" |
| plain `up` (no flags) | `http://`, no `tls/` dir, `catctl panes` answers |
| live `catway-cert.pem` after every run | still Sep 2, same sha256 |

`make check` passes: fmt, vet, build, build-pinned, test, jstest, vet-ghostty
and race-ghostty. mkdocs is not installed here, so the docs build was not run.
The docs edits are prose and a table row, with no admonitions.

## Left for the user

- Nothing. The live desk was never restarted, and its certificate was never
  written.

## Next

Closed: N-087. Declined: None. Raised: None.
Deferred: None. Promoted: None. Moved: None. Updated: None.
Full list: `ai_docs/todo/next-list.md`.
