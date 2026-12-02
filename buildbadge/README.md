# buildbadge

A small web badge that names the git commit a Go binary was built from.

The badge shows the short hash, with `*` if the working tree was modified. Hover it and a card shows the hash, the commit subject, and the commit time in the viewer's time zone with its age:

```
e251787*            ┌──────────────────────────────────────────┐
   ▲ hover ───────▶ │ BUILD   e251787 · modified tree          │
                    │ COMMIT  Build badge popup shows WHEN     │
                    │ WHEN    2026-10-15 09:41 · 3h ago        │
                    └──────────────────────────────────────────┘
```

It answers "is this install stale?" at a glance. The package uses only the standard library, embeds its JS and CSS, and needs no route or asset pipeline.

## Setup in three steps

**1. Stamp the build.**

```sh
go build -ldflags "$(sh path/to/buildbadge/stamp.sh)" ./cmd/yourapp
```

The script's argument is the package's import path. It defaults to `github.com/rohanthewiz/cats/buildbadge`, so pass your own path if you copied the package into your project. If you skip stamping, the hash and time still come from Go's own VCS info. Only the subject is lost.

If you import the module rather than copy it, the script is in your module cache, at the version your `go.mod` pins:

```sh
go mod download github.com/rohanthewiz/cats/buildbadge
go build -ldflags "$(sh "$(go list -m -f '{{.Dir}}' github.com/rohanthewiz/cats/buildbadge)/stamp.sh")" ./cmd/yourapp
```

Running the pinned copy keeps the script's variable names in step with the package you link.

**2. Put `Head()` in your page's `<head>`.**

```go
import "github.com/rohanthewiz/cats/buildbadge"

fmt.Fprintf(w, "<head>…%s</head>", buildbadge.Head())
```

**3. Mark where the badge goes.**

```html
<span class="brand">MyApp <small data-build-badge></small></span>
```

`Head()` returns `""` when the hash is unknown, so an unstamped dev build simply shows no badge.

## Pieces, for hosts that want control

| Go                         | Gives you                                                     |
|----------------------------|---------------------------------------------------------------|
| `Get() Info`               | `{Hash, Subject, When (RFC 3339 UTC), Dirty}`                 |
| `Info.String()`            | `abc1234* · subject · 2026-…Z`, handy for a `version` command |
| `DataScript(global)`       | `<script>window.<global>={…}</script>`                        |
| `ScriptTag()` / `JS`       | the library, with or without its tag                          |
| `CSS`                      | the badge and card styles, raw                                |

In the browser, `window.BuildBadge` provides:

- `mount(target, info?, {tag, className, show, hide})`: appends a badge to `target` and returns it, or `null` when there is no hash. Pass `show(e, rows)` and `hide()` to route the card through your own hover-card system. Cats does this so the badge opens with the same delay as its sidebar rows.
- `rows(info)`, `fmtWhen(iso)` and `fmtAge(ms)`: the formatting, on its own.
- `autoMount()`: re-scans the page for `[data-build-badge]`. It is idempotent.

**Theming:** set `--bb-fg`, `--bb-bg`, `--bb-muted`, `--bb-line`, `--bb-accent` and `--bb-font` on `:root`. Dark mode follows `prefers-color-scheme`.

## Sharing

You can share the package in two ways:

- **Import it:** `go get github.com/rohanthewiz/cats/buildbadge@latest`. buildbadge is its own Go module, nested in the cats repository, with no requirements of its own. Your `go.mod` gains this one module, not cats, and the download is this directory alone.
- **Copy it:** copy this directory into your project, delete its `go.mod`, and change the path you pass to `stamp.sh`. It has no imports from the rest of cats.

**Moving from the old import.** Until 2026-12-02, this package was part of the cats module, so a project that imported it required `github.com/rohanthewiz/cats`. That covers cats v0.5.0 and earlier, and pseudo-versions of earlier commits. If such a project adds the new module while it still requires an older cats, both provide `github.com/rohanthewiz/cats/buildbadge`, and the build fails with `ambiguous import`. Drop cats in the same step:

```sh
go get github.com/rohanthewiz/cats@none github.com/rohanthewiz/cats/buildbadge@latest
go mod tidy
```

If the project needs cats for other packages too, raise cats past the split instead of dropping it: any release after v0.5.0, or any commit from 2026-12-02 on. A script that found `stamp.sh` at `<cats dir>/buildbadge/stamp.sh` now finds it at the module root, as in step 1.

Dropping cats does not lower versions it raised. For example, if cats raised `rweb` in your build, `go.mod` keeps the higher version until you lower it yourself.

## Tests

```sh
go test ./buildbadge/...              # from the cats root: go.work includes this module
node buildbadge/buildbadge.test.mjs   # self-contained, no harness needed
```

In cats, `make test` runs the Go tests and `make jstest` runs the JS test.

## Releasing

Versions are git tags named `buildbadge/vX.Y.Z`. The directory prefix is how Go finds a nested module's versions, and it keeps them apart from cats' own `vX.Y.Z` release tags.

Inside the cats checkout, `go.work` joins this module to cats, so an edit here reaches the next `make` with no tag. A project that requires cats never reads `go.work`. It compiles the version in cats' `go.mod`. `make build-pinned`, which CI runs, builds cats against that pin. When cats needs a change made here:

1. Commit the change to buildbadge, then tag that commit `buildbadge/vX.Y.Z` and push the tag.
2. In cats, run `GOWORK=off go get github.com/rohanthewiz/cats/buildbadge@vX.Y.Z` and then `GOWORK=off go mod tidy`, and commit the result.

Do not join the two with a `replace` directive. `go install …@version` refuses any module whose `go.mod` has one. Go also ignores a replace when cats is a dependency, so downstream repos that pin cats with `go get github.com/rohanthewiz/cats@…`, such as cats-mobile and cats-todo, would be left requiring a buildbadge version that does not exist.
