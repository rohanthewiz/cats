# buildbadge becomes its own module (N-063)

Session: `a2becd57-271a-4aa0-b8d0-c0eea6ec84d1`

## Ask

The user pasted next-list item N-063:

> Make `buildbadge/` its own Go module (a nested `go.mod`, tagged
> `buildbadge/vX.Y.Z`) so a project importing it downloads ~300 lines rather
> than the whole ~33 MB cats module, and stops inheriting cats' requirements
> through MVS. That is what raised gonotes' `rweb` v0.1.26 → v0.1.31. Cats
> itself would then need the tag (or a workspace) to edit both together, and
> the `go get cats@…` flow in cats-mobile must not see a `replace`.

## Decisions

- **Workspace, committed, not a replace.** A `replace` in cats' go.mod is
  ignored when cats is a dependency, so cats-mobile and cats-todo would be left
  requiring a buildbadge version that does not exist. `go install …@version`
  also refuses any module with one. `go.work` applies only to commands run
  inside this checkout, so in-tree badge edits reach the next `make` with no
  tag, and downstream never sees it. It is committed, against Go's general
  advice, because cats is built from this checkout (Makefile, Cats.app), and
  every clone should build the badge it contains.
- **The pin is still tested.** A workspace hides what a project requiring
  cats compiles. `make build-pinned` (`GOWORK=off go build ./...`) is in CI
  and in `make check`. It fails when catway uses buildbadge code newer than
  the pinned tag, and the fix is to release.
- **`go 1.18` floor.** A dependency's go line is a minimum for every
  importer, so it is set to what the code needs: `strings.Cut` and
  `debug.BuildInfo.Settings`. `go vet` with the stdversion analyzer passed at
  that level.
- **gen-trace is in the workspace** (`scripts/icon/gen-trace`, module
  `catsicon`). With a `go.work` above it, any go command run in a module the
  workspace does not list fails with "not one of the workspace modules".
- **`./...` stops at a nested module, even in workspace mode** (checked
  with `go list ./...`: 43 packages, no buildbadge). The untagged
  build/test/vet targets now use `PKGS := ./... ./buildbadge/...`. Otherwise
  `make test` would have dropped the badge's Go tests without a word.
- **Two commits around the tag.** The tag has to point at a commit that has
  `buildbadge/go.mod`. Cats' `go.sum` needs the tag to resolve first. Part 1
  (`a226098`) is the split and is tagged `buildbadge/v0.1.0`. Part 2 is the
  require, the CI step and this doc. Between the two pushes, only a
  `GOWORK=off` build of main was broken.
- CI ignores `buildbadge/v*` tag pushes, because the commit already ran CI on
  main. `release.yml` triggers on `v*` only, so these tags never start a
  release.

## Verification

- Before pushing the tag, the tag was resolved from the local repo (git
  `insteadOf` to `file://` in a scratch `GIT_CONFIG_GLOBAL`, fresh
  `GOMODCACHE`, `GOPROXY=direct`). The result was a 40 KB zip with 11 files.
  Go added the repo-root LICENSE because the subdirectory has none. A scratch
  importer's go.mod gained only this module, cats was never downloaded, and
  the README's `go list -m -f '{{.Dir}}'` stamp.sh path resolved.
- After the push: `proxy.golang.org` and `sum.golang.org` give
  `h1:q8Pcb7G5…`, the same hash as the direct fetch recorded in `go.sum`. CI,
  which has no GOPRIVATE, verifies it.
- `make build test vet` (workspace) and `make build-pinned` (`GOWORK=off`)
  pass.
- **cats-mobile** (scratch clone): `go get github.com/rohanthewiz/cats@<sha>
  && go mod tidy` changed only the pin line, added no buildbadge lines to
  go.sum, never fetched buildbadge, and `go build ./...` passed.
- **gonotes** (scratch clone): a plain `go get …/buildbadge@v0.1.0` fails
  with `ambiguous import`, because the old cats pseudo-version also contains
  the package. The README's
  `go get github.com/rohanthewiz/cats@none github.com/rohanthewiz/cats/buildbadge@latest`
  then `go mod tidy` swapped the cats line for the buildbadge line, and it
  built. `rweb` stays at v0.1.31.
- **CI on `b5591f9`** (run 46933298142): all five jobs succeeded (quick,
  docs, and ghostty on ubuntu, macos-latest and macos-15-intel). The quick
  job's `make build-pinned` fetched `buildbadge/v0.1.0` through the public
  proxy and sumdb, so the tag resolves for a machine without GOPRIVATE. The
  run for `a226098` (part 1) shows as cancelled, because `ci.yml`'s
  `cancel-in-progress` dropped it when part 2 landed on the same ref. Part 2
  contains everything part 1 does.

## Change

- `buildbadge/go.mod` (new): module, `go 1.18`, with a comment on why.
- `go.work` (new): `.`, `./buildbadge`, `./scripts/icon/gen-trace`, with
  the reasoning.
- `go.mod` / `go.sum`: `require github.com/rohanthewiz/cats/buildbadge v0.1.0`.
- `Makefile`: `PKGS`, `build-pinned`, both added to `.PHONY` and `check`.
- `.github/workflows/ci.yml`: the `make build-pinned` step, and
  `buildbadge/v*` in `tags-ignore`.
- `buildbadge/README.md`: the importer's stamp.sh path, the Sharing section
  rewritten for the module, a "Moving from the old import" note (ambiguous
  import, `@none`, rweb not lowered), the Tests section for the cats root, and
  a new Releasing section.
- `buildbadge/buildinfo.go` package doc and `buildbadge/stamp.sh` header:
  one sentence each on the module.
- `docs/reference/build-and-packaging.md`: a paragraph on the module, the
  workspace and `build-pinned`.

## Follow-on: gonotes (N-079)

The user then asked for N-079 to be done in gonotes. That is gonotes commit
`e203710`, pushed to master. gonotes keeps its own next list, whose N-079 is
a different item, so the commit says "cats N-079".

- buildbadge was the only reason gonotes required cats. Its `cats/` package
  is a cats client it wrote itself and imports nothing from the cats module.
  So `go get github.com/rohanthewiz/cats@none
  github.com/rohanthewiz/cats/buildbadge@v0.1.0 && go mod tidy` was safe. In
  go.mod, the cats line became the buildbadge line, and no Go file changed.
- `scripts/stamp.sh` asks `go mod download -json` for
  `github.com/rohanthewiz/cats/buildbadge` and runs `$dir/stamp.sh`. Its
  header says why, and what the old lookup would have done: found nothing,
  printed nothing, and left every build without the commit subject.
  `mac-install.sh` calls the script unchanged.
- Checked: the script prints all three `-X` values for gonotes' own HEAD. A
  stamped `CGO_ENABLED=1 -trimpath` build has the base64 subject in the
  binary, so the linker matched the package path. `go version -m` lists
  `cats/buildbadge v0.1.0` and no cats. `go build ./...`, `go vet` and
  `go test ./...` pass.
- `rweb` was left at v0.1.31. Nothing needs it lower, and lowering it would
  be an untested change made only to undo history.

## Not done

- Nothing from N-063 or N-079 remains.
- cats-todo, cats-mobile and cats-git were left alone. They import cats for
  `wire` (or older pieces), never buildbadge, and their next `go get cats@…`
  needs nothing new.

## Next

Closed: N-063, N-079. Declined: None. Raised: N-079. Deferred: None. Promoted: None.
Moved: None. Updated: None. Full list: `ai_docs/todo/next-list.md`.
