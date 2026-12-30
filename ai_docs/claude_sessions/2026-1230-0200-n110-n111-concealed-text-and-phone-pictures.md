# Session: concealed text, and pictures on the phone

- Session id: `ff2da3e9-a96a-44cf-841d-c3596a126431`
- Date: 2026-12-30
- Branch: `main`
- Previous session: `2026-1229-1850-pictures-in-panes.md`
- Ask: `/work-next-list`, first batch: N-110 and N-111, all of Open.

## 1. What changed

| Item | Where | Commit |
|---|---|---|
| N-110: concealed text hidden, overline drawn | `internal/terminal/ghostty_row.go`, `protocol.go`, `18-render.js` | cats `7a8b8de` |
| N-111: a pane's pictures on the phone | cats-mobile `app/paneimages.go`, `internal/catsclient/paneimage.go` | cats-mobile `805506e` (pin), `7685782` |

## 2. Decisions

- **A row is read in one cgo call.** The item's worry was a second read for every
  styled cell. The loop over a row's cells is in C now and returns everything at
  once, which also replaced the second read for underlines and picture placeholders.
  The binding's `GetMulti` fills a row handle that cats owns, so nothing reaches into
  its private fields. The newest go-libghostty (2026-12-10) still lacks the fields.
- **Blink is left out.** Nothing cats draws blinks, the cursor included.
- **Overline is bit 512**, cats' own. ratatui's bits have none.
- **Concealed text has no lines either.** They would show how long it is. Its text is
  still on the wire, so it copies and is found.
- **On the phone, a strip and not in place.** grmob's `TextGrid` scrolls sideways
  within itself and the platform sizes its cells, so a picture laid over it from
  outside would not stay on the right ones. A layer inside it is new API on four
  renderers: N-112, the user's call.
- **One fetch at a time, for what the last pass drew.** An animation sends a new key
  per frame, and a queue would show only frames that had gone.

## 3. Found on the way

- **The phone's picture cache had no bound at first.** The last picture under each
  number was held for good, so a program that numbers each one anew (a file manager's
  previews) kept them all. Found by the test for dropping old ones.
- **Asking for the library twice** (`#cgo pkg-config` in a second package) makes `ld`
  warn about a duplicate on every build. `ghostty_row.go` asks for the headers only.

## 4. Checked

| Check | Result |
|---|---|
| `make fmt-check vet build-pinned test jstest vet-ghostty`, and the race run | pass, 44 packages tagged |
| The row reader against the binding's own getters, random traffic, every cell | equal |
| `BenchmarkSnapshotOneCellChanged`, before and after | 34 → 17 µs |
| Scratch cats, headless Chrome: concealed with and without a background, three lines at once, in colour | as intended |
| cats-mobile: vet (native and wasm), `go test -race ./...` | pass |
| Its browser build against a scratch desk, a photo from `kitten icat` | one fetch, the thumbnail, opened, closed |

Not checked: Cats.app, a phone. Nothing was installed or restarted. `mkdocs` is not
installed here, so the docs were not built.

## 5. Useful later

- **Real picture programs, without installing them:** an Alpine container with
  `chafa kitty-kitten yazi imagemagick`, run in a scratch pane with `docker run -it`.
  Docker's terminal drops the pixel size, so `kitten icat` needs
  `--use-window-size cols,rows,width,height`.
- **The phone's browser build needs one origin with the desk.** A 25-line Node proxy
  does it: files from `wasm/dist`, everything else and the upgrade to catway. Pair
  with `cats://pair?u=http://127.0.0.1:<port>`.
- An agent for a scratch roster is any program named `claude` that sleeps.
- `catctl send` strips control characters, so it can't send Ctrl-C.
- zsh doesn't split an unquoted variable: `go test $PKGS` gets one long argument.

## Left for the user

- N-110 takes a rebuilt catway and a restarted cathost, like N-106, N-107 and N-109.
- N-111 takes a rebuilt phone app. What to look at is in the item.
- N-112: should grmob's `TextGrid` have a picture layer?

## Next

Closed: N-110. Declined: None. Raised: N-112 (Roadmap).
Deferred: None. Promoted: None. Moved: N-111 → Validate. Updated: N-111.
Full list: `ai_docs/todo/next-list.md`.
