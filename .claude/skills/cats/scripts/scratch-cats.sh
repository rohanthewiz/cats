#!/usr/bin/env bash
# scratch-cats.sh — a throwaway cathost + catway for checking a change live,
# fully isolated from the cats instance the current session may be running in.
#
#   scratch-cats.sh up   <dir> [port [catway-flag…]]  build into <dir>/bin, start both daemons
#   scratch-cats.sh env  <dir>                        print `export` lines for catctl (eval them)
#   scratch-cats.sh down <dir>                        stop the two daemons this script started
#
#   e.g. scratch-cats.sh up "$S" 8532 --tls --tls-san scratch.test
#
# Design notes:
#
# * Isolation is by environment, not by care. Every path cats reads or writes
#   (XDG config/state/data/cache, the plugins root, the plugin bin farm, the
#   config file) is pointed inside <dir>, and catway runs with --persist=false,
#   --auth none and --hook-socket none. Nothing reaches ~/.config/cats,
#   ~/.local/state/cats or the real control socket, so the user's live session
#   cannot see this instance and vice versa.
#
# * The TLS pair is the exception the environment cannot reach, so it is
#   handled by flag. catway caches its self-signed certificate under
#   os.UserConfigDir, which on macOS is ~/Library/Application Support/cats
#   whatever XDG_CONFIG_HOME says, and that pair is the one the user's phone
#   and Cats Client.app have pinned. A scratch catway given --tls (or
#   --lan-addr, which is always HTTPS) would read it, and one given a
#   --tls-san it lacks would re-mint it there and break every pin. `up`
#   therefore always passes --tls-dir <dir>/tls, which costs nothing when TLS
#   is off and makes any TLS mode mint and read inside <dir>. Pointing HOME
#   into <dir> would also have worked, but HOME reaches much further: pane
#   shells would lose the user's rc files, and the usage sidebar, the start
#   directory and theme loading would all change under the check.
#
# * Extra arguments after the port go to catway after the script's own flags.
#   Go's flag package keeps the last value given, so they can also override
#   one of them (e.g. --auth password to test the login page).
#
# * Socket paths are absolute when they fit, relative when they do not.
#   macOS caps a unix socket path (sun_path) at 104 bytes including the NUL,
#   and some Claude scratchpad paths alone overflow it: bind fails with
#   "invalid argument". A relative name always fits, but catway exports its
#   control socket path to every local pane VERBATIM as CATS_CONTROL_SOCKET,
#   so a relative one breaks in-pane catctl and plugins as soon as the pane's
#   cwd differs from <dir>. Absolute is therefore preferred; relative is the
#   fallback, with a warning, and `env` then also prints a `cd <dir>`.
#
# * Binaries are built into <dir>/bin, never the repo's bin/. `make local` and
#   `make macapp` copy from bin/, so a scratch build there could leak into the
#   user's installed daemons.
#
# * `down` kills ONLY the two PIDs `up` recorded. Never stop cats by process
#   name (pkill catway / killall cathost): the user's own catway and cathost
#   carry the same names, and this session's terminal is very likely one of
#   their panes.
#
#   <dir>/
#     bin/{cathost,catway,catctl}   scratch build
#     h.sock  c.sock                cathost socket, catway control socket
#     cathost.pid  catway.pid       what `down` stops
#     cathost.log  catway.log       stderr of each daemon
#     config.json                   minimal CATS_CONFIG (catway refuses a missing one)
#     xdg/{config,state,data,cache} XDG roots
#     plugins/  catsbin/  wt/       CATS_PLUGINS_DIR, CATS_BIN_DIR, worktrees
#     tls/                          catway --tls-dir (created on first TLS use)
set -euo pipefail

usage() { sed -n '5,9p' "$0" | sed 's/^# \{0,1\}//' >&2; exit 2; }

[ $# -ge 2 ] || usage
cmd=$1
dir=$2
shift 2
# What is left in "$@" after the port is passed to catway verbatim. "$@" is
# used directly rather than copied into an array: macOS's bash is 3.2, where
# expanding an empty array under `set -u` is an "unbound variable" error.
port=8532
if [ $# -gt 0 ]; then
  port=$1
  shift
fi

# The repo root is four levels above this script (.claude/skills/cats/scripts).
repo=$(cd "$(dirname "$0")/../../../.." && pwd)

# socks sets hsock/csock for <dir>. 100 leaves headroom under the 104-byte
# sun_path for the longest name used here ("/c.sock" is 7 bytes) plus the NUL.
socks() {
  local d=$1
  if [ $((${#d} + 8)) -lt 100 ]; then
    hsock="$d/h.sock" csock="$d/c.sock" relative=
  else
    hsock=h.sock csock=c.sock relative=1
  fi
}

# isolate exports the environment both daemons and catctl must share. A
# function rather than a file so `up` and `env` cannot disagree.
isolate() {
  local d=$1
  export XDG_CONFIG_HOME="$d/xdg/config"
  export XDG_STATE_HOME="$d/xdg/state"
  export XDG_DATA_HOME="$d/xdg/data"
  export XDG_CACHE_HOME="$d/xdg/cache"
  export CATS_PLUGINS_DIR="$d/plugins"
  export CATS_BIN_DIR="$d/catsbin"
  export CATS_CONFIG="$d/config.json"
  export CATS_NO_DEFAULT_PLUGINS=1 # no background cats-todo clone on first start
  export CATS_CONTROL_SOCKET="$csock"
  # A pane of the live cats exports its own pane id; a scratch catctl must not
  # inherit it, or verbs that default to "this pane" aim at a pane the scratch
  # server has never heard of.
  #
  # The hook socket goes with it. catway writes these three into a pane only when
  # it has a hook socket, and the default below is none, so an inherited value
  # would reach every scratch pane and name the LIVE catway's socket. Without a
  # pane id the hooks stay quiet, but that is one half of the pair, and the other
  # should not be lying there for a test that sets an id of its own.
  unset CATS_PANE_ID CATS_SOCKET_PATH CATS_ENV
}

alive() { [ -f "$1" ] && kill -0 "$(cat "$1")" 2>/dev/null; }

case "$cmd" in
up)
  mkdir -p "$dir"
  dir=$(cd "$dir" && pwd)
  if alive "$dir/catway.pid" || alive "$dir/cathost.pid"; then
    echo "scratch cats already running in $dir (run: $0 down $dir)" >&2
    exit 1
  fi
  mkdir -p "$dir"/bin "$dir"/xdg/{config,state,data,cache} "$dir"/plugins "$dir"/catsbin "$dir"/wt
  socks "$dir"
  if [ -n "$relative" ]; then
    echo "warning: $dir is too long for an absolute socket path; using relative" \
      "names, so in-pane catctl and plugins only work with the pane cwd at $dir" >&2
  fi

  # Same recipe as the Makefile's ghostty targets, minus the stamp. pkg-config
  # falls back to the repo's minimal reader when the system has none.
  pc=$(command -v pkg-config 2>/dev/null || echo "$repo/scripts/pkg-config-lite")
  echo "building cathost catway catctl -> $dir/bin" >&2
  (cd "$repo" && PKG_CONFIG="$pc" \
    PKG_CONFIG_PATH="$repo/third_party/libghostty-vt/zig-out/share/pkgconfig" \
    go build -tags ghostty -o "$dir/bin/" ./cmd/cathost ./cmd/catway ./cmd/catctl)

  # catway dies with "config file … not found" when CATS_CONFIG names nothing.
  # Worktrees land inside <dir> too, so a worktree check leaves no checkout
  # behind in ~/.cats/worktrees. Edit this file and `catctl reload` (or restart
  # with down/up) to try a config change.
  [ -f "$dir/config.json" ] || cat >"$dir/config.json" <<EOF
{ "worktrees": { "directory": "$dir/wt" } }
EOF

  isolate "$dir"
  # Run from an agent's shell, as this mostly is, the daemons would hand that
  # session's own variables to every pane (its id, its messaging socket), and a
  # claude started in one would take itself for that session's child. Here and not
  # in isolate(): the caller of `env` is that session, and keeps them.
  for v in $(env | sed -n 's/^\(CLAUDE[A-Z_]*\)=.*/\1/p'); do unset "$v"; done
  cd "$dir"
  # cathost's own control and hook relays keep their defaults: short per-PID
  # paths in /tmp. They serve panes on a remote host; a local pane is handed
  # catway's control socket directly.
  bin/cathost -socket "$hsock" -persistent -idle-timeout 0 -manifest-update=false \
    >cathost.log 2>&1 &
  echo $! >cathost.pid
  # Wait for each socket rather than sleeping a fixed time.
  for _ in $(seq 50); do [ -S h.sock ] && break; sleep 0.1; done
  [ -S h.sock ] || { echo "cathost did not come up; see $dir/cathost.log" >&2; exit 1; }

  # --tls-dir: see the TLS note at the top. Passed whether or not TLS is
  # asked for, since the config file can turn it on too (server.tls,
  # server.lan_addr) and the flag must already be there when it does.
  bin/catway --addr "127.0.0.1:$port" --auth none --persist=false \
    --hook-socket none --socket "$hsock" --control-socket "$csock" \
    --state-dir "$dir/xdg/state/cats" --tls-dir "$dir/tls" "$@" >catway.log 2>&1 &
  echo $! >catway.pid
  for _ in $(seq 100); do [ -S c.sock ] && break; sleep 0.1; done
  [ -S c.sock ] || { echo "catway did not come up; see $dir/catway.log" >&2; exit 1; }

  # The control socket opens before the TLS pair is resolved, so wait for
  # catway's own "serving at" line: it carries the real scheme, which the
  # extra flags or the config may have made https.
  url=
  for _ in $(seq 50); do
    url=$(sed -n 's/.*catway: serving at \([^ ]*\).*/\1/p' catway.log | head -n 1)
    [ -n "$url" ] && break
    sleep 0.1
  done
  echo "scratch cats up: ${url:-http://127.0.0.1:$port}  (logs: $dir/{cathost,catway}.log)"
  [ ! -d "$dir/tls" ] || echo "TLS pair: $dir/tls (scratch, not the live desk's)"
  echo "drive it with:  eval \"\$($0 env $dir)\" && catctl panes"
  ;;

env)
  dir=$(cd "$dir" && pwd)
  socks "$dir"
  isolate "$dir"
  # Printed for eval in the caller's shell: every export isolate() makes, and
  # the scratch catctl first on PATH so a stale ~/bin/catctl is not the one
  # that answers.
  for v in XDG_CONFIG_HOME XDG_STATE_HOME XDG_DATA_HOME XDG_CACHE_HOME \
    CATS_PLUGINS_DIR CATS_BIN_DIR CATS_CONFIG CATS_NO_DEFAULT_PLUGINS CATS_CONTROL_SOCKET; do
    printf 'export %s=%q\n' "$v" "${!v}"
  done
  echo "unset CATS_PANE_ID CATS_SOCKET_PATH CATS_ENV"
  printf 'export PATH=%q:"$PATH"\n' "$dir/bin"
  # A relative control socket only resolves from <dir>.
  [ -z "$relative" ] || printf 'cd %q\n' "$dir"
  ;;

down)
  dir=$(cd "$dir" && pwd)
  # catway first so it does not log a burst of reconnect attempts at a
  # vanished cathost. Only the recorded PIDs, never a name match.
  for name in catway cathost; do
    pidf="$dir/$name.pid"
    if alive "$pidf"; then
      kill "$(cat "$pidf")" && echo "stopped $name ($(cat "$pidf"))"
    fi
    rm -f "$pidf"
  done
  rm -f "$dir/h.sock" "$dir/c.sock"
  ;;

*) usage ;;
esac
