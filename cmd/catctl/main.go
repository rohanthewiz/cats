// Command catctl is the local control-API client for a running cats server
// (cmd/catway). It speaks internal/ctlproto over the control unix socket and
// drives the very same §7 command table as the browser front-end — the proof
// that the app.Dispatcher seam serves a non-browser caller with no per-command
// server code. It links no libghostty (untagged): it is a pure socket client.
//
// Usage:
//
//	catctl [flags] <verb> [args...]           ergonomic subcommand
//	catctl [flags] <method> [--params '<json>']  raw §7 command (escape hatch)
//	catctl help [verb]                        the verb table, or one verb's page
//	catctl commands                           list the raw §7 method names
//	catctl pair                               mint a device-pairing code (QR)
//	catctl pair peer [label...]               mint a peer-sync pairing link
//	catctl completion <bash|zsh|fish>         shell completion script
//	catctl integration <install|uninstall|status|help> ...  agent hook installers
//	catctl plugin <install|link|uninstall|list|run|help> ...  plugin host
//	catctl probe [--url ...] [--script ...]   browser-protocol WebSocket probe
//	catctl cp [-f] <src> <dst>                copy a file to or from a cathost
//
// The integration family is an offline verb: it installs/removes the
// cats shell-hook integrations for coding agents (claude, codex, kimi, ...)
// by editing their config trees directly, and never dials the control socket
// (internal/integration does the work).
//
// The plugin family is the plugin host's CLI (internal/plugin): it manages
// ~/.config/cats/plugins (install from GitHub / link a local checkout /
// uninstall / list) offline, while `plugin run` resolves an action's argv
// locally and launches it in a fresh tab via tab.create's spawn params.
//
// `catctl cp` is the one verb that is a LOOP of §7 commands rather than a single
// one: it stats the source, then reads and writes a chunk at a time until the
// source reports eof. Either operand may be `host:path`, so it copies to a
// cathost, from one, or between two. The chunking is the client's because every
// hop between here and a remote disk is a whole-message transport with a ceiling
// — see internal/filexfer.
//
// The probe verb is the other transport exception: it speaks the WS9 browser
// WebSocket protocol to a catway's /ws endpoint — not the control socket —
// to verify the browser-facing path headlessly (see probe.go for its op
// script language).
//
// Ergonomic verbs build the params for you from positional args (`catctl help`
// lists them). Examples:
//
//	catctl split h 2      → pane.split {"direction":"h","pane":2}
//	catctl focus 1        → pane.focus {"pane":1}
//	catctl panes          → pane.list
//	catctl new-tab        → tab.create
//	catctl stop           → server.stop
//
// `catctl clipboard` prints the HOST system clipboard's text — the machine the
// server runs on, read with pbpaste/wl-paste/xclip. It is a control-socket
// method rather than a §7 command precisely so that a browser client cannot ask
// (cmd/catway/clipboard.go); it prints raw text so it can be piped.
//
// `catctl pair` is how a phone gets in. It mints a single-use grant that expires
// in minutes and prints it as a QR code; the device redeems it for a durable
// device grant (cmd/catway/devicegrants.go) — which `device-grants` lists and
// `revoke-device-grant` cancels — or, if the app is too old to ask, a session.
// The shared password never appears — see internal/gwauth/pair.go.
// `catctl pair peer` is the same for another catway: it prints a cats://peer
// link that `catctl attach-peer <id> <link>` on the other machine redeems for a
// durable, revocable peer-sync grant (internal/peergrant) — which `peer-grants`
// lists and `revoke-peer-grant` cancels.
//
// Two verbs block/stream instead of returning at once: `wait <pane> <pattern>`
// resolves when the pane's output contains the pattern (or times out), and
// `events [pane]` streams pane events (exit/agent/title/cwd, plus the structural
// added/removed/focus_changed) until Ctrl-C:
//
//	catctl wait 1 "BUILD SUCCESSFUL" 120   → pane.wait_for_output (120s)
//	catctl events 1                        → events.subscribe {"pane":1}
//
// The raw form reaches any §7 command directly (and the rarely-scripted options
// like read's rect or capture's ansi/unwrap that the ergonomic verbs omit):
//
//	catctl read    --params '{"pane":1,"anchor":[0,0],"cursor":[0,5],"rect":true}'
//	catctl capture --params '{"pane":1,"scope":1,"lines":100,"ansi":true}'
//
// Shell completion is served by the hidden `__complete` verb and installed by
// evaluating `catctl completion <bash|zsh|fish>` from a shell rc. It knows the
// whole vocabulary below plus, against a running server, live pane ids, tab
// numbers, workspace ids and theme names — and it extends to plugins, both the
// installed ids/actions `plugin run` takes and any command name a plugin claims
// in its manifest (complete.go, completion.go).
//
// Global flags go before the verb (e.g. `catctl --socket … split h`). Exit
// status: 0 on success, 1 if the command failed, 2 on a usage/transport error.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"slices"
	"strings"
	"time"

	"github.com/rohanthewiz/cats/internal/app"
	"github.com/rohanthewiz/cats/internal/clipboard"
	"github.com/rohanthewiz/cats/internal/ctlproto"
)

func main() { os.Exit(run()) }

func run() int {
	// Completion dispatches before flag.Parse: __complete is handed a raw copy of
	// someone else's half-typed command line, which is free to hold flags catctl
	// does not know (a family's, a plugin's) or a lone "-" — none of which the
	// global FlagSet should ever see, and any one of which would make it exit.
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "__complete":
			return runComplete(os.Args[2:])
		case "completion":
			return runCompletion(os.Args[2:])
		case "shellinit":
			// Offline like completion, and evaluated from rc files: it must
			// never trip over the global FlagSet or touch the socket.
			return runShellinit(os.Args[2:])
		}
	}

	socket := flag.String("socket", "",
		"control socket path (env "+ctlproto.SocketEnvVar+"; default "+ctlproto.DefaultSocket+")")
	paramsJSON := flag.String("params", "", "command params as a JSON object")
	timeout := flag.Duration("timeout", 10*time.Second, "round-trip timeout")
	id := flag.String("id", "1", "correlation id echoed in the response")
	rawJSON := flag.Bool("json", false, "print the full JSON response (one line) instead of just the result")
	flag.Usage = usage
	flag.Parse()

	// flag stops at the first positional (the method); re-parse the tail so flags
	// may also appear after the method, e.g. `catctl read --params '{...}'`.
	rest := flag.Args()
	if len(rest) == 0 {
		usage()
		return 2
	}
	method := rest[0]

	// The integration verb family is fully offline (it edits agent config trees,
	// never the socket) and takes positional args of its own — including flags
	// like --outdated-only — so it must dispatch before the flag re-parse below.
	if method == "integration" {
		return runIntegration(rest[1:])
	}

	// The plugin verb family (internal/plugin) manages the plugins directory —
	// offline except for `plugin run`, which launches an action via tab.create.
	// Its subcommands own positional args and flags (--ref), so like
	// integration it dispatches before the flag re-parse below; the global
	// --socket (already parsed) is forwarded for `run`.
	if method == "plugin" {
		return runPluginCmd(rest[1:], *socket)
	}

	// The probe verb dials the catway's /ws endpoint (the browser WebSocket
	// transport, not the control socket) and owns a disjoint flag set (--url,
	// --script, ...), so like integration it dispatches before the re-parse.
	if method == "probe" {
		return runProbe(rest[1:])
	}

	// cp is a LOOP of §7 commands rather than one, so it owns its runner the way
	// probe does — and it has to dispatch before the re-parse for a second
	// reason: its -f is its own flag and its operands are paths, neither of
	// which the global FlagSet should see.
	if method == "cp" {
		return runCP(rest[1:], ctlproto.ResolveSocket(*socket), *timeout)
	}

	// help takes a topic (a verb, a family, a raw method) that the global FlagSet
	// has no business parsing — `catctl help --json` should describe the flag, not
	// set it — so it dispatches before the re-parse too.
	if method == "help" {
		return runHelp(rest[1:])
	}

	_ = flag.CommandLine.Parse(rest[1:])
	pos := flag.Args() // positional args after the verb (an ergonomic verb's operands)

	switch method {
	case "commands":
		for _, n := range app.CommandNames() {
			fmt.Println(n)
		}
		return 0
	}

	// Resolve the verb: an ergonomic subcommand (which builds the params from
	// positional args) takes precedence; otherwise the raw `<method> --params`
	// path — the full-coverage escape hatch — carries the request through.
	var params json.RawMessage
	if sc, isVerb := resolveVerb(method, *paramsJSON != "", len(pos)); isVerb {
		if *paramsJSON != "" {
			fmt.Fprintf(os.Stderr, "catctl: %s takes positional arguments, not --params\n", method)
			return 2
		}
		built, err := sc.build(pos)
		if err != nil {
			fmt.Fprintf(os.Stderr, "catctl: %v\n", err)
			return 2
		}
		method = sc.method
		params = built
	} else {
		// Validate the method locally so a typo lists the vocabulary instead of a
		// round trip to the server's "not supported yet" default. ping, the
		// streaming events.subscribe, pair and clipboard.read are transport
		// methods outside the §7 table (ctlproto.TransportMethods).
		if !ctlproto.IsTransportMethod(method) && !slices.Contains(app.CommandNames(), method) {
			fmt.Fprintf(os.Stderr, "catctl: unknown command %q (try `catctl help`)\n", method)
			return 2
		}
		// pair is the one raw-path method with operands of its own (`pair
		// [device|peer] [label...]`); runPair validates them.
		if len(pos) > 0 && method != ctlproto.MethodPair {
			fmt.Fprintf(os.Stderr, "catctl: unexpected extra arguments: %v\n", pos)
			return 2
		}
		if *paramsJSON != "" {
			if !json.Valid([]byte(*paramsJSON)) {
				fmt.Fprintln(os.Stderr, "catctl: --params is not valid JSON")
				return 2
			}
			params = json.RawMessage(*paramsJSON)
		}
	}

	socketPath := ctlproto.ResolveSocket(*socket)

	// events.subscribe streams frames until interrupted — a different transport
	// than the unary Call below.
	if method == ctlproto.MethodEventsSubscribe {
		return runEvents(socketPath, *id, params)
	}

	// pair renders a scannable code rather than a JSON payload, so it owns its
	// output. --json still reaches the raw response, which is the scripting path.
	if method == ctlproto.MethodPair {
		return runPair(socketPath, *id, *timeout, *rawJSON, pos)
	}

	// wait_for_output blocks until its pattern appears; size the round-trip deadline
	// to cover the wait itself (unless an explicit --timeout is already larger).
	callTimeout := *timeout
	if method == app.CmdWaitForOutput {
		var wp app.WaitForOutputParams
		_ = json.Unmarshal(params, &wp)
		if need := app.WaitTimeout(wp.TimeoutMs) + 10*time.Second; callTimeout < need {
			callTimeout = need
		}
	}

	resp, err := ctlproto.Call(socketPath,
		ctlproto.Request{ID: *id, Method: method, Params: params}, callTimeout)
	if err != nil {
		fmt.Fprintf(os.Stderr, "catctl: %v\n", err)
		return 2
	}

	switch {
	case *rawJSON:
		b, _ := json.Marshal(resp)
		fmt.Println(string(b))
	case method == ctlproto.MethodClipboardRead && resp.OK:
		// The clipboard owns its output for the same reason pair does: the useful
		// form is the payload itself. `catctl clipboard | diff - file` only works
		// if what comes out is the text, not a JSON object wrapping it — and the
		// text is reproduced byte for byte, with no added newline, because a
		// clipboard that did not end in one did not end in one.
		printClipboard(resp)
	case method == app.CmdFlagList && resp.OK:
		// The one query rendered as a table rather than as JSON: its reason for
		// existing is a glance across every workspace, and pretty-printed JSON
		// is not one. --json is matched above, so the scripting path is the raw
		// payload exactly as with `panes`.
		printFlagList(resp, params)
	case method == app.CmdLedgerOutput && resp.OK:
		// Same rule as the clipboard: the useful form of a command's output is
		// the output. `catctl output 3 12 | grep FAIL` only works if what comes
		// out is the text.
		printBlockOutput(resp)
	case method == app.CmdPaneLastReply && resp.OK:
		// And again: an answer is wanted as text, to pipe into a file or a
		// pager. --json has the prompt and the time beside it.
		printLastReply(resp)
	case method == ctlproto.MethodPeerGrants && resp.OK:
		// A credential listing is read by eye, against machine names — a
		// table, like flag-list, with the JSON behind --json.
		printPeerGrants(resp)
	case method == ctlproto.MethodDeviceGrants && resp.OK:
		printDeviceGrants(resp)
	case method == app.CmdPeerSync && resp.OK:
		// A sync answers with a report, and the report's own rendering is the
		// thing to read — the JSON behind it is for --json.
		printPeerSync(resp)
	default:
		printResult(resp)
	}
	if !resp.OK {
		return 1
	}
	// A runbook that RAN but whose steps failed is a successful command with an
	// unsuccessful result, and the two must not look the same from a shell:
	// `catctl runbook deploy && ./ship.sh` has to stop. Every other verb here
	// reports the command's fate, because for every other verb they are the
	// same fate.
	if method == app.CmdRunbookRun && runbookFailed(resp) {
		return 1
	}
	// The same rule for a sync: the command succeeded (there is a report), but
	// a report that says the peer could not be reached, or that something
	// failed to apply, is not a success a script should build on.
	if method == app.CmdPeerSync && peerSyncFailed(resp) {
		return 1
	}
	return 0
}

// printPeerSync writes a peer.sync report as the lines the server rendered.
func printPeerSync(resp ctlproto.Response) {
	var data app.PeerSyncResult
	if err := json.Unmarshal(resp.Data, &data); err != nil {
		printResult(resp)
		return
	}
	for _, line := range data.Lines {
		fmt.Println(line)
	}
}

// peerSyncFailed reports whether a peer.sync result says the sync did not
// fully happen: it never ran (Error), or an item failed. Skipped items are not
// failures — "no such folder here" is the report doing its job.
func peerSyncFailed(resp ctlproto.Response) bool {
	var data app.PeerSyncResult
	if err := json.Unmarshal(resp.Data, &data); err != nil {
		return false
	}
	return data.Error != "" || data.Failed > 0
}

// runbookFailed reports whether a runbook.run result says some step failed. An
// undecodable payload is NOT treated as a failure: the run's own answer is the
// authority, and inventing one from a parse error would turn a catctl-side bug
// into a false alarm in somebody's deploy script.
func runbookFailed(resp ctlproto.Response) bool {
	var data app.RunbookRunResult
	if err := json.Unmarshal(resp.Data, &data); err != nil {
		return false
	}
	return data.Failed
}

// printResult renders a Response for a human: the pretty-printed Data payload on
// success (or "ok" when a command yields none), or the error on failure.
func printResult(resp ctlproto.Response) {
	if !resp.OK {
		fmt.Fprintf(os.Stderr, "error: %s\n", resp.Error)
		return
	}
	if len(resp.Data) == 0 {
		fmt.Println("ok")
		return
	}
	var buf bytes.Buffer
	if err := json.Indent(&buf, resp.Data, "", "  "); err != nil {
		fmt.Println(string(resp.Data))
		return
	}
	fmt.Println(buf.String())
}

// printBlockOutput writes a ledger.output payload to stdout as raw text, with
// the "it has scrolled away" case going to stderr so it never contaminates a
// pipe — and exiting non-zero, because a caller piping this needs to know the
// empty output was an absence rather than a command that printed nothing.
func printBlockOutput(resp ctlproto.Response) {
	var data app.LedgerOutputResult
	if err := json.Unmarshal(resp.Data, &data); err != nil {
		printResult(resp)
		return
	}
	if !data.Found {
		fmt.Fprintln(os.Stderr, "catctl: that command's output has scrolled out of the pane's buffer")
		os.Exit(1)
	}
	fmt.Print(data.Text)
	if data.Text != "" && !strings.HasSuffix(data.Text, "\n") {
		fmt.Println()
	}
}

// printLastReply writes a pane.last_reply payload to stdout as raw text. With no
// reply to print, the reason goes to stderr and the exit is non-zero, for
// printBlockOutput's reason: a pipe has to be able to tell.
func printLastReply(resp ctlproto.Response) {
	var data app.PaneLastReplyResult
	if err := json.Unmarshal(resp.Data, &data); err != nil {
		printResult(resp)
		return
	}
	if data.Text == "" {
		note := data.Note
		if note == "" {
			note = "no reply to print"
		}
		fmt.Fprintln(os.Stderr, "catctl: "+note)
		os.Exit(1)
	}
	fmt.Println(strings.TrimRight(data.Text, "\n"))
}

// printClipboard writes a clipboard.read payload to stdout as raw text. A
// truncation notice goes to stderr so it never contaminates a pipe.
//
// An undecodable payload falls back to the generic renderer rather than printing
// nothing: better a JSON blob the caller can read than silence that looks like an
// empty clipboard.
func printClipboard(resp ctlproto.Response) {
	var data ctlproto.ClipboardData
	if err := json.Unmarshal(resp.Data, &data); err != nil {
		printResult(resp)
		return
	}
	fmt.Print(data.Text)
	if data.Truncated {
		fmt.Fprintf(os.Stderr, "\ncatctl: clipboard truncated at %d bytes\n", clipboard.MaxBytes)
	}
}

// runEvents opens an events.subscribe stream and prints each event as one line of
// JSON until the server closes it or the user interrupts (Ctrl-C). Exit 0 on a
// clean end (server stop or Ctrl-C), 2 on a transport/subscription error.
func runEvents(socket, id string, params json.RawMessage) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	req := ctlproto.Request{ID: id, Method: ctlproto.MethodEventsSubscribe, Params: params}
	err := ctlproto.Subscribe(ctx, socket, req, func(ev ctlproto.Event) error {
		b, err := json.Marshal(ev)
		if err != nil {
			return err
		}
		fmt.Println(string(b))
		return nil
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "catctl: %v\n", err)
		return 2
	}
	return 0
}

func usage() {
	fmt.Fprint(os.Stderr, `catctl — local control-API client for a running cats server (cmd/catway)

Usage:
  catctl [flags] <verb> [args...]            ergonomic subcommand
  catctl [flags] <method> [--params '<json>']   raw §7 command (escape hatch)
  catctl help [verb]                         this table, or one verb's page
  catctl commands                            list the raw §7 method names
  catctl pair                                pair a phone: a scannable one-time code
  catctl completion <bash|zsh|fish>          shell completion script (see help completion)
  catctl shellinit <bash|zsh|fish>           cats shell setup: PATH + plugin shell hooks
  catctl integration install|uninstall <target>   install/remove agent hooks (offline)
  catctl integration status [--outdated-only]     integration install states (offline)
  catctl plugin install|link|uninstall|list ...   plugin host (offline; catctl plugin help)
  catctl plugin run <id> [action]                 launch a plugin action in a new tab
  catctl probe [--url ws://...] [--script '...']  browser-protocol WebSocket probe
                                               (op reference: cmd/catctl/probe.go)
  catctl cp [-f] <src> <dst>                 copy a file to/from a cathost
                                               (either side may be host:path)

Verbs:
`)
	fmt.Fprint(os.Stderr, subcommandsHelp())
	fmt.Fprint(os.Stderr, `
Global flags (place before the verb):
`)
	flag.PrintDefaults()
}
