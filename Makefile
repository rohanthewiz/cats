# cats build entry points. The ghostty-tagged targets need the vendored
# libghostty-vt built first (`make vt`, or scripts/build-libghostty-vt.sh) —
# the CGO seam behind internal/terminal only compiles with -tags ghostty and
# PKG_CONFIG_PATH pointing at the built pkgconfig.
SHELL := /bin/bash

VT_DIR   := third_party/libghostty-vt
PC_DIR   := $(abspath $(VT_DIR))/zig-out/share/pkgconfig
# cgo's `#cgo pkg-config:` needs a pkg-config binary. The Xcode Command Line
# Tools ship none, so fall back to scripts/pkg-config-lite (a minimal .pc
# reader) when there is no real one on PATH. Override with PKG_CONFIG=...
PKG_CONFIG ?= $(or $(shell command -v pkg-config 2>/dev/null),$(abspath scripts/pkg-config-lite))
GHOSTTY  := PKG_CONFIG=$(PKG_CONFIG) PKG_CONFIG_PATH=$(PC_DIR)
TAGS     := -tags ghostty

# The shipped binaries. The other cmd/ entries are development spikes.
# cats-todo lives in its own repo (github.com/rohanthewiz/cats-todo) and is
# installed through the plugin host, so it is no longer built here.
BINS     := catway cathost catctl
# --match keeps describe on the app's own release tags (v0.5.0, …). The repo
# also carries Go submodule tags such as buildbadge/v0.1.0. Those are newer and
# nearer HEAD, so a bare `--tags` picks them, and the version comes out as
# "buildbadge/v0.1.0-5-g…". That slash then puts DIST's tarball in a
# subdirectory and gives Cats.app a module's version in its Info.plist.
VERSION  := $(shell git describe --tags --match 'v[0-9]*' --always --dirty 2>/dev/null || echo dev)
GOOS     := $(shell go env GOOS)
GOARCH   := $(shell go env GOARCH)
DIST     := dist/cats_$(VERSION)_$(GOOS)_$(GOARCH)

# Build stamp: the git identity linked into the binaries. catway serves it to the
# sidebar brand, so a running instance names the commit it was built from — the
# quickest way to spot a stale install. The commit subject rides base64-encoded
# because it is free to contain spaces, quotes and '$', none of which survive a
# recipe's -ldflags string intact, while base64's alphabet is inert throughout.
# The commit time (%cI, strict ISO 8601) needs no encoding — no spaces or quotes.
# Unstamped builds (plain `go build`) still show a hash and time — buildbadge
# falls back to the toolchain's own VCS stamping. buildbadge/stamp.sh is the
# same three values for projects without this Makefile; keep the two in step.
STAMP_PKG := github.com/rohanthewiz/cats/buildbadge
GIT_HASH  := $(shell git rev-parse --short HEAD 2>/dev/null)
GIT_SUBJ  := $(shell git log -1 --pretty=%s 2>/dev/null | base64 | tr -d '\n')
GIT_WHEN  := $(shell git log -1 --pretty=%cI 2>/dev/null)
STAMP     := -ldflags "-X $(STAMP_PKG).hash=$(GIT_HASH) -X $(STAMP_PKG).subjectB64=$(GIT_SUBJ) -X $(STAMP_PKG).when=$(GIT_WHEN)"

# The Go packages the untagged targets cover. buildbadge is a module of its own
# (buildbadge/go.mod, joined to this one by go.work), and ./... stops at a
# nested module's boundary even in workspace mode, so it is named beside ./...
# or its tests would silently drop out of `make test`. The ghostty-tagged
# targets keep plain ./...: buildbadge has no tagged code to test twice.
PKGS := ./... ./buildbadge/...

.PHONY: all vt vt-fresh build build-pinned test jstest build-ghostty test-ghostty race-ghostty binaries \
        local dist macapp macapp-dest macapp-client fmt-check vet vet-ghostty check clean

all: binaries

# --- vendored VT engine ------------------------------------------------------

vt:
	scripts/build-libghostty-vt.sh

# Stale-build guard, a prerequisite of every ghostty-tagged target. zig-out/ is
# gitignored, so nothing ties the built library to the vendored source it was
# built from. A pull or a local patch to that source leaves the old library in
# place, and every later -tags ghostty build links it without complaint. That
# happened once (N-075): a July build outlived October's grapheme-length fix,
# so cathost and catway built here still had the heap overrun, and the only
# sign was a panic deep in race-ghostty.
#
# The check is by mtime: any input to the zig build that is newer than the
# static library means the library may not match it. git rewrites a file only
# when its content changes, so a newer vendored file is a real reason to
# rebuild. The false positive (a checkout to another branch and back) costs one
# `make vt`, and the build script touches the library on success, so that
# rebuild always clears the guard even when zig's cache leaves the bytes alone.
# `find … -print -quit` stops at the first newer file.
#
# It fails rather than warns, because a stale library here can mean a known
# memory-safety bug in the daemons this Makefile ships. VT_STALE_OK=1 skips it,
# for building an old checkout on purpose.
VT_LIB    := $(VT_DIR)/zig-out/lib/libghostty-vt.a
VT_INPUTS := $(VT_DIR)/src $(VT_DIR)/include $(VT_DIR)/pkg $(VT_DIR)/zig-pkg \
             $(VT_DIR)/build.zig $(VT_DIR)/build.zig.zon scripts/build-libghostty-vt.sh

vt-fresh:
	@if [ -n "$(VT_STALE_OK)" ]; then exit 0; fi; \
	if [ ! -f "$(VT_LIB)" ]; then \
	  echo "libghostty-vt is not built: run 'make vt' first" >&2; exit 1; fi; \
	newer=$$(find $(VT_INPUTS) -type f -newer "$(VT_LIB)" -print -quit 2>/dev/null); \
	if [ -n "$$newer" ]; then \
	  echo "libghostty-vt is older than its source ($$newer is newer)." >&2; \
	  echo "Run 'make vt' to rebuild it, or set VT_STALE_OK=1 to build anyway." >&2; \
	  exit 1; fi

# --- untagged (no CGO — internal packages and stubs) --------------------------

build:
	go build $(PKGS)

test:
	go test $(PKGS)

# go.work makes every build here use the buildbadge in this checkout, which is
# what a developer editing it wants, but it hides what a project requiring cats
# actually compiles: the buildbadge version go.mod pins. This builds that way.
# It fails when cats uses buildbadge code newer than the pinned tag; the fix is
# to tag buildbadge/vX.Y.Z and raise the pin (buildbadge/README.md, Releasing).
build-pinned:
	GOWORK=off go build ./...

# The front-end's own tests. cmd/catway/web/js/ is one closure with no exports,
# so these lift functions out of the part files and evaluate them against stubs
# — see cmd/catway/web/jstest/testutil.mjs. Node only; skipped, loudly, where
# there is none, because nothing else in the build needs it. buildbadge's own
# test rides along: its JS ships inside every catway page.
jstest:
	@command -v node >/dev/null 2>&1 || { echo "jstest: node not found — skipping the front-end tests"; exit 0; }
	@for t in cmd/catway/web/jstest/*.test.mjs buildbadge/*.test.mjs; do node "$$t" || exit 1; done

# --- ghostty-tagged (the real terminal path) ----------------------------------

build-ghostty: vt-fresh
	$(GHOSTTY) go build $(TAGS) ./...

test-ghostty: vt-fresh
	$(GHOSTTY) go test $(TAGS) ./...

race-ghostty: vt-fresh
	$(GHOSTTY) go test $(TAGS) -race ./...

binaries: vt-fresh
	@mkdir -p bin
	$(foreach b,$(BINS),$(GHOSTTY) go build $(TAGS) -trimpath $(STAMP) -o bin/$(b) ./cmd/$(b) &&) true
	@ls -lh bin

# --- personal install --------------------------------------------------------

# Install each shipped binary into ~/bin under a short alias.
# The map is "cmd:alias" pairs — edit here to rename or add targets. Splitting
# on ':' keeps the source dir (./cmd/$(cmd)) decoupled from the installed name.
# Every cmd named here must also be in BINS: this installs by copying bin/,
# it does not compile.
# Overridable (?=) so `make local LOCAL_BIN=...` can target elsewhere. The
# default stays ~/bin for now: ~/.cats/bin is the home of *plugin-managed*
# binaries (the symlink farm internal/plugin/bin.go maintains, put on PATH by
# `catctl shellinit`), and flipping cats's own binaries there would silently
# lose to stale ~/bin copies sitting earlier in PATH until users migrate.
LOCAL_BIN ?= $(HOME)/bin
# cats-todo is deliberately absent: it lives in its own repo and is built by
# the plugin host (`catctl plugin install rohanthewiz/cats-todo` runs the
# manifest's build step), so the local install stays limited to the binaries
# the plugin flow can't provide.
LOCAL_MAP := catway:catway cathost:cathost catctl:catctl

# Copies from bin/ rather than compiling a second time, so a ~/bin install and
# an .app bundle made from the same tree hold byte-identical daemons — two
# compiles of the same source can still differ (a mid-build edit, a stale
# PKG_CONFIG_PATH), and "same bytes" is the only version claim worth making.
# Copy-then-rename because overwriting a *running* binary in place fails with
# ETXTBSY on macOS; a rename swaps the directory entry and leaves the live
# process on its old inode.
local: binaries
	@mkdir -p $(LOCAL_BIN)
	$(foreach p,$(LOCAL_MAP),cp bin/$(word 1,$(subst :, ,$(p))) \
	    $(LOCAL_BIN)/$(word 2,$(subst :, ,$(p))).new && \
	    mv -f $(LOCAL_BIN)/$(word 2,$(subst :, ,$(p))).new \
	    $(LOCAL_BIN)/$(word 2,$(subst :, ,$(p))) &&) true
	@for p in $(LOCAL_MAP); do ls -lh $(LOCAL_BIN)/$${p#*:}; done

# --- packaging ----------------------------------------------------------------

dist: binaries
	@mkdir -p $(DIST)
	cp bin/catway bin/cathost bin/catctl $(DIST)/
	cp config.example.json config.example.yaml README.md $(DIST)/
	tar -czf $(DIST).tar.gz -C dist $(notdir $(DIST))
	@echo "==> $(DIST).tar.gz"

# --- macOS app bundles --------------------------------------------------------
# Both variants are built from the one cmd/catapp launcher; the variant chooses
# what gets bundled and the baked-in default mode. Unsigned/personal: another Mac
# needs a one-time right-click -> Open. scripts/build-macapp.sh does the assembly.

APP_ID        := dev.cats.app
APP_CLIENT_ID := dev.cats.client

# Where `macapp` installs the finished bundle. /Applications is root:admin with
# group write, so an admin account needs no sudo. A non-admin account cannot
# write it at all. Managed Macs commonly take users out of `admin` and grant
# privilege per request instead. That failure used to surface only as a bare
# `cp: Permission denied` after a full build. So the default is /Applications
# when this account can write it, and ~/Applications otherwise.
# LaunchServices, Spotlight and Finder treat ~/Applications as a real app
# folder, and it needs no privilege.
#
# `sudo make macapp` is not the way around a non-admin account. It runs the
# whole build as root, which leaves root-owned files in bin/, $(LOCAL_BIN) and
# the Go build cache, and the next unprivileged build cannot overwrite them.
#
# Overridable like LOCAL_BIN: from the command line
# (`make macapp APP_DEST=/some/dir`) or the environment. The origin test is what
# `?=` does, but it keeps `:=` so the probe runs once per make rather than on
# every expansion inside the recipe.
#
# One destination only: a second registered copy of $(APP_ID) makes "which
# build launches" a LaunchServices coin toss. macapp-dest warns when another
# copy is left in the other folder.
ifeq ($(origin APP_DEST),undefined)
APP_DEST := $(if $(shell test -w /Applications && echo w),/Applications,$(HOME)/Applications)
endif

# Preflight for macapp, listed first among its prerequisites so it runs before
# the minute-plus build, not after. Only the final copy needs the destination,
# but that copy is the step that fails. `mkdir -p` covers an account that has
# never had a ~/Applications. The writability test matters only for an explicit
# APP_DEST, because the default is already one this account can write.
#
# The duplicate check compares with -ef (same inode), not with string equality,
# so a trailing slash or a symlinked path in APP_DEST is not reported as a
# second copy. A copy that does not exist yet never matches, which is right: in
# that case any existing Cats.app is the other one.
macapp-dest:
	@mkdir -p "$(APP_DEST)" 2>/dev/null; \
	if [ ! -w "$(APP_DEST)" ]; then \
	  echo "error: $(APP_DEST) is not writable by $$(id -un) (not in the admin group?)"; \
	  echo "  install per-user instead:  make macapp APP_DEST=\$$HOME/Applications"; \
	  exit 1; \
	fi
	@for other in "/Applications/Cats.app" "$(HOME)/Applications/Cats.app"; do \
	  if [ -e "$$other" ] && ! [ "$$other" -ef "$(APP_DEST)/Cats.app" ]; then \
	    echo "warning: another Cats.app is installed at $$other."; \
	    echo "  LaunchServices may open either copy; remove the one you do not use."; \
	  fi; \
	done

# macapp (Variant 1, self-contained): launcher + the three static ghostty daemons
# → dist/Cats.app. Runs fully local. Depends on `binaries` for the daemons; the
# vendored VT engine must be built first (`make vt`).
#
# Also depends on `local`: the bundle and ~/bin are two installs of the same
# three daemons, and updating one alone is how they drift — a `catctl` on $PATH
# older than the running app speaks a vocabulary the app has moved past, and the
# version each reports stops meaning anything. Both come off one `binaries`
# build, so this bundles and installs the same bytes in one pass.
#
# The install replaces the bundle wholesale rather than copying *into* the old
# one: cp -R over a live bundle merges, leaving whatever files the new build no
# longer ships behind in Contents/MacOS. It is staged next to the target (same
# filesystem) so the swap is a rename. Removing the bundle of a *running* app is
# safe — the live process holds its inodes and keeps going; it simply is not the
# version on disk until relaunched, which is what the printed version is for.
macapp: macapp-dest binaries local
	scripts/build-macapp.sh self "Cats" $(APP_ID) $(VERSION)
	@echo "==> installing to $(APP_DEST)/Cats.app"
	@rm -rf "$(APP_DEST)/Cats.app.new"
	cp -R "dist/Cats.app" "$(APP_DEST)/Cats.app.new"
	rm -rf "$(APP_DEST)/Cats.app"
	mv "$(APP_DEST)/Cats.app.new" "$(APP_DEST)/Cats.app"
	@/usr/libexec/PlistBuddy -c "Print :CFBundleShortVersionString" \
	    "$(APP_DEST)/Cats.app/Contents/Info.plist"

# macapp-client (Variant 2, thin): launcher only, baked to remote mode →
# dist/Cats Client.app. No backend binaries, so no ghostty/Zig toolchain needed.
macapp-client:
	scripts/build-macapp.sh client "Cats Client" $(APP_CLIENT_ID) $(VERSION)

# --- hygiene ------------------------------------------------------------------

fmt-check:
	@bad=$$(gofmt -l cmd internal); if [ -n "$$bad" ]; then \
	  echo "gofmt needed:"; echo "$$bad"; exit 1; fi

vet:
	go vet $(PKGS)

vet-ghostty: vt-fresh
	$(GHOSTTY) go vet $(TAGS) ./...

# Everything CI runs, in order.
check: fmt-check vet build build-pinned test jstest vet-ghostty race-ghostty

clean:
	rm -rf bin dist
