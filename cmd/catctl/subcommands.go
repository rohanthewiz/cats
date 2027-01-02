package main

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/rohanthewiz/cats/internal/app"
	"github.com/rohanthewiz/cats/internal/browserproto"
	"github.com/rohanthewiz/cats/internal/ctlproto"
	"github.com/rohanthewiz/cats/internal/peersync"
)

// This file is catctl's ergonomic subcommand layer: short verbs that take
// positional arguments and build the §7 command's JSON params for the caller,
// e.g. `catctl split h 2` in place of
// `catctl pane.split --params '{"direction":"h","pane":2}'`. Each verb maps to
// exactly one method and reuses the app.*Params structs so the wire shape can
// never drift from the server's. The raw `<method> [--params json]` path in
// main.go stays the full-coverage escape hatch (and the only way to reach the
// rarely-scripted options like read's rect or capture's ansi/unwrap).

// subcommand is one ergonomic verb. build turns the verb's positional args into
// the method's params (nil for a no-params command); a usageErr from build means
// the args were malformed and the synopsis should be shown.
type subcommand struct {
	verb     string
	method   string
	synopsis string    // argument shape, e.g. "split [h|v] [pane]"
	args     []argKind // what each positional slot completes (complete.go); nil = nothing to offer
	summary  string    // one-line description for help
	build    func(args []string) (json.RawMessage, error)
}

// argKind names the candidate source for one positional slot, so shell
// completion can offer live pane ids where the synopsis says <pane>. It sits
// beside synopsis deliberately: the two describe the same argument list, and an
// author who edits one has the other in view. Slots past the end of args — a
// variadic <name...> or <text...> tail, a number, a free-text pattern — offer
// nothing, which is also argNone's meaning.
type argKind int

const (
	argNone         argKind = iota // no candidates (free text, numbers)
	argPane                        // live pane ids, from pane.list
	argTab                         // live tab numbers, from tab.list
	argWorkspace                   // live workspace ids, from workspace.list
	argDirection                   // left|right|up|down
	argSplitDir                    // h|v
	argCycleDir                    // next|prev
	argTheme                       // installed theme names, from theme.list
	argDetachHost                  // detachable cathost ids, from host.list
	argRunbook                     // runbook names, from runbook.list
	argRecordAction                // the four verbs runbook.record takes
	argFlagKind                    // the named flag kinds, from internal/flags
	argWsSetting                   // the workspace setting names set-ws takes (wsSettingKeys)
	argOnOff                       // on|off
)

// usageErr reports malformed subcommand arguments; its message is the verb's
// synopsis so the CLI can point the user at the right shape.
type usageErr struct{ synopsis string }

func (e usageErr) Error() string { return "usage: catctl " + e.synopsis }

// subcommands is the ordered ergonomic verb table (ordering drives help output).
// Grouped queries → pane → tab → workspace → misc, mirroring §7.
var subcommands = []subcommand{
	// Liveness.
	{"ping", ctlproto.MethodPing, "ping", nil, "check the server is reachable", noParams},

	// Read-only queries.
	{"session", app.CmdSessionGet, "session", nil, "session summary", noParams},
	{"workspaces", app.CmdWorkspaceList, "workspaces", nil, "list workspaces", noParams},
	{"tabs", app.CmdTabList, "tabs [workspace]", []argKind{argWorkspace}, "list tabs (active workspace by default)", buildTabList},
	{"panes", app.CmdPaneList, "panes", nil, "list all panes", noParams},
	{"pane", app.CmdPaneGet, "pane [pane]", []argKind{argPane}, "describe one pane (focused by default)", buildOptPane},
	{"hosts", app.CmdHostList, "hosts", nil, "list the cathosts panes can run on", noParams},
	{"flags", app.CmdFlagList, "flags [kind]", []argKind{argFlagKind}, "list everything flagged, across every workspace", buildFlagList},
	{"events", ctlproto.MethodEventsSubscribe, "events [pane]", []argKind{argPane}, "stream pane events until interrupted (Ctrl-C)", buildEvents},
	{"clipboard", ctlproto.MethodClipboardRead, "clipboard", nil, "print the host system clipboard's text", noParams},

	// Pane commands.
	{"split", app.CmdPaneSplit, "split [h|v] [pane]", []argKind{argSplitDir, argPane}, "split a pane (h by default)", buildSplit},
	{"close", app.CmdPaneClose, "close [pane]", []argKind{argPane}, "close a pane (focused by default)", buildOptPane},
	{"keep", app.CmdPaneKeep, "keep [pane]", []argKind{argPane}, "cancel the auto-close countdown on an exited pane", buildOptPane},
	{"focus", app.CmdPaneFocus, "focus <pane>", []argKind{argPane}, "focus a pane", buildPane},
	{"focus-dir", app.CmdPaneFocusDirection, "focus-dir <left|right|up|down>", []argKind{argDirection}, "focus the neighbour in a direction", buildDir},
	{"cycle", app.CmdPaneCycle, "cycle [prev]", []argKind{argCycleDir}, "focus the next pane (prev for previous)", buildCycle},
	{"last", app.CmdPaneLast, "last", nil, "focus the previously focused pane", noParams},
	{"back", app.CmdNavBack, "back", nil, "go back in the pane & workspace focus history (primary window)", noParams},
	{"forward", app.CmdNavForward, "forward", nil, "go forward in the pane & workspace focus history (primary window)", noParams},
	{"swap", app.CmdPaneSwap, "swap <left|right|up|down>", []argKind{argDirection}, "swap with the neighbour in a direction", buildDir},
	{"zoom", app.CmdPaneZoom, "zoom [pane]", []argKind{argPane}, "toggle pane zoom (focused by default)", buildOptPane},
	{"fill", app.CmdPaneFill, "fill [on|off] [pane]", []argKind{argOnOff, argPane}, "give a pane the whole window, without the sidebar, tabs or header (toggles by default)", buildFill},
	{"rename-pane", app.CmdPaneRename, "rename-pane <pane> <name...>", []argKind{argPane}, "rename a pane (empty name clears)", buildRenamePane},
	{"flag", app.CmdPaneFlag, "flag <pane> <kind> [note...]", []argKind{argPane, argFlagKind}, "pin a flag (and an optional note) to a pane", buildFlagPane},
	{"unflag", app.CmdPaneFlag, "unflag <pane>", []argKind{argPane}, "clear a pane's flag", buildUnflagPane},
	{"resize", app.CmdPaneResizeBorder, "resize <border> <ratio>", nil, "set a split border's ratio", buildResize},
	{"scroll", app.CmdScroll, "scroll <pane> <delta>", []argKind{argPane}, "scroll a pane by delta lines (negative = up)", buildScroll},
	{"capture", app.CmdCapture, "capture <pane> [lines]", []argKind{argPane}, "capture a pane's text (whole buffer, or last N lines)", buildCapture},
	{"read", app.CmdRead, "read <pane> <r0> <c0> <r1> <c1>", []argKind{argPane}, "read the text between two [row,col] points", buildRead},
	{"wait", app.CmdWaitForOutput, "wait <pane> <pattern> [timeout_secs]", []argKind{argPane}, "wait until a pane's output contains a pattern", buildWait},
	{"send", app.CmdPaneSendInput, "send <pane> <text...>", []argKind{argPane}, "type text into a pane without submitting it", buildSend},
	{"run", app.CmdPaneSendInput, "run <pane> [text...]", []argKind{argPane}, "type text into a pane and submit it with Enter", buildRun},
	{"type", app.CmdPaneSendKeys, "type <pane> <text...>", []argKind{argPane}, "type text as key presses (not a paste); no Enter", buildType},
	{"keys", app.CmdPaneSendKeys, "keys <pane> <CODE[:mods]...>", []argKind{argPane}, "press named keys, e.g. ArrowDown KeyS Enter:s (mods c s a m)", buildKeys},

	// Tab commands.
	{"tab", app.CmdTabFocus, "tab <num>", []argKind{argTab}, "focus a tab", buildTabFocus},
	{"new-tab", app.CmdTabCreate, "new-tab", nil, "create a tab", noParams},
	{"close-tab", app.CmdTabClose, "close-tab [num]", []argKind{argTab}, "close a tab (active by default)", buildOptTab},
	{"rename-tab", app.CmdTabRename, "rename-tab <num> <name...>", []argKind{argTab}, "rename a tab (empty name clears)", buildRenameTab},
	{"pin-tab", app.CmdTabPin, "pin-tab [num]", []argKind{argTab}, "pin a tab so nothing can close it, and clean-ws skips it (active by default)", buildPinTab},
	{"unpin-tab", app.CmdTabPin, "unpin-tab [num]", []argKind{argTab}, "unpin a tab so it can be closed again (active by default)", buildUnpinTab},

	// Workspace commands.
	{"ws", app.CmdWorkspaceFocus, "ws <id>", []argKind{argWorkspace}, "focus a workspace", buildWorkspace},
	{"new-ws", app.CmdWorkspaceCreate, "new-ws [name...]", nil, "create a workspace (auto-named when no name is given)", buildNewWorkspace},
	{"close-ws", app.CmdWorkspaceClose, "close-ws [id]", []argKind{argWorkspace}, "close a workspace (active by default)", buildOptWorkspace},
	{"rename-ws", app.CmdWorkspaceRename, "rename-ws <id> <name...>", []argKind{argWorkspace}, "rename a workspace (empty name clears)", buildRenameWorkspace},
	{"lock-ws", app.CmdWorkspaceLock, "lock-ws [id]", []argKind{argWorkspace}, "close a workspace to plugins and agents (active by default)", buildLockWorkspace},
	{"unlock-ws", app.CmdWorkspaceLock, "unlock-ws [id]", []argKind{argWorkspace}, "reopen a locked workspace (active by default)", buildUnlockWorkspace},
	{"clean-ws", app.CmdWorkspaceClean, "clean-ws [id] [leave | park | run <text...>]", []argKind{argWorkspace}, "close a workspace's idle panes (active by default); idle agents follow its idle-agents setting unless told to leave, park, or run a command", buildCleanWorkspace},
	{"sleep-ws", app.CmdWorkspaceSleep, "sleep-ws [id] [leave | park | run <text...>]", []argKind{argWorkspace}, "close every pane and keep the workspace in the list with no terminal (active by default)", buildSleepWorkspace},
	{"wake-ws", app.CmdWorkspaceWake, "wake-ws <id>", []argKind{argWorkspace}, "bring a sleeping workspace back: a shell, plus its parked agents resumed", buildWakeWorkspace},
	{"flag-ws", app.CmdWorkspaceFlag, "flag-ws <id> <kind> [note...]", []argKind{argWorkspace, argFlagKind}, "pin a flag (and an optional note) to a workspace", buildFlagWorkspace},
	{"unflag-ws", app.CmdWorkspaceFlag, "unflag-ws [id]", []argKind{argWorkspace}, "clear a workspace's flag (active by default)", buildUnflagWorkspace},
	{"set-ws", app.CmdWorkspaceSettings, "set-ws <id> <setting> [value...]", []argKind{argWorkspace, argWsSetting}, "set a workspace setting (dev-branch, sync-remote, idle-agents, start-dir, env); no value resets it", buildSetWorkspace},

	// Host commands. They edit the roster of the RUNNING catway and its config
	// file together, so neither needs a restart. Only the two positional
	// essentials are exposed here — a token, a token file or a pinned
	// fingerprint goes through `catctl host.attach --params …`, which is also
	// the shape a script would rather write.
	{"attach-host", app.CmdHostAttach, "attach-host <id> <addr> [label...]", nil, "attach a cathost (addr: unix://path, tcp://host:port, tls://host:port)", buildAttachHost},
	{"detach-host", app.CmdHostDetach, "detach-host <id> [force]", []argKind{argDetachHost}, "detach a cathost (force also re-homes its panes)", buildDetachHost},

	{"peers", app.CmdPeerList, "peers", nil, "list the peer catways this one can sync with", noParams},
	{"sync", app.CmdPeerSync, "sync <peer> [workspaces|todos|plugins|all ...] [pull|push|both]", nil, "sync workspaces, todo backlogs and/or plugins with a peer catway; prints the report", buildSync},
	{"attach-peer", app.CmdPeerAttach, "attach-peer <id> <url|cats://peer link> [token_file] [label...]", nil, "add (or re-pair) a peer catway: a link from `catctl pair peer` there, or a url plus a token_file holding its CATS_PASSWORD", buildAttachPeer},
	{"detach-peer", app.CmdPeerDetach, "detach-peer <id>", nil, "forget a peer catway (nothing synced is undone)", buildDetachPeer},
	// The grantor's side of peer pairing. Transport methods, not §7 commands:
	// credential administration stays on the owner-only socket (ctlproto).
	{"peer-grants", ctlproto.MethodPeerGrants, "peer-grants", nil, "list the peer-sync grants this catway has issued (via `catctl pair peer`)", noParams},
	{"revoke-peer-grant", ctlproto.MethodPeerRevoke, "revoke-peer-grant <grant-id>", nil, "revoke a peer-sync grant; that peer's syncs are refused until it pairs again", buildRevokePeerGrant},
	// The same for paired devices (N-082): what a phone redeems `catctl pair`
	// for, listed and revoked one device at a time.
	{"device-grants", ctlproto.MethodDeviceGrants, "device-grants", nil, "list the device grants paired phones hold (via `catctl pair`)", noParams},
	{"revoke-device-grant", ctlproto.MethodDeviceRevoke, "revoke-device-grant <grant-id>", nil, "revoke a paired device's grant; it is refused until it pairs again", buildRevokeDeviceGrant},

	// Notifications. The ergonomic verb is the plain one-liner a script wants
	// at the end of a long build; anything with buttons goes through
	// `catctl ui.notify --params …`, which is the shape a caller declaring
	// actions would rather write anyway.
	{"notify", app.CmdUINotify, "notify <title...>", nil, "raise a notification on every client (and the phone bridge)", buildNotify},

	// Editors. The path is positional and the line is the optional second
	// argument, because "open this file at this line" is what a linter, a stack
	// trace and a grep hit all have in hand.
	{"open", app.CmdPaneOpenFile, "open <path> [line]", nil, "open a file in the session's editor", buildOpenFile},

	// Command history. Named `history` rather than `ledger` because that is the
	// word for it; the §7 method keeps the storage-flavoured name.
	{"history", app.CmdLedgerList, "history [count]", nil, "recent commands across every pane and host", buildHistory},
	{"output", app.CmdLedgerOutput, "output <pane> <block>", []argKind{argPane}, "print a recorded command's output, if it is still in the pane", buildBlock},
	{"jump", app.CmdLedgerJump, "jump <pane> <block>", []argKind{argPane}, "put a recorded command's output on screen", buildBlock},
	// The agent's side of the same question: what the pane's coding agent was
	// asked, read from its own history. Pane-scoped like `pane`, so it takes
	// the same optional handle; a longer list is `catctl pane.prompts --params
	// '{"limit":20}'`, the shape a script writes anyway.
	{"prompts", app.CmdPanePrompts, "prompts [pane]", []argKind{argPane}, "the last few prompts the pane's coding agent was sent (focused by default)", buildOptPane},
	// The pane is required here, unlike `prompts`: with the text trailing as
	// free words there is no telling an omitted pane from a search for "3".
	{"search-session", app.CmdPaneSearchSession, "search-session <pane> <text...>", []argKind{argPane}, "find text in the conversation the pane's coding agent is holding", buildSearchSession},
	// Prints the reply itself rather than JSON (main.go), so it can be piped.
	{"reply", app.CmdPaneLastReply, "reply [pane]", []argKind{argPane}, "print the last answer the pane's coding agent gave, as it wrote it (focused by default)", buildOptPane},

	// Runbooks. `runbooks` lists, `runbook <name>` runs — the same plural/
	// singular pair as themes, and for the same reason: the listing and the
	// action are different enough that one verb taking an optional argument
	// would make "did I just run something?" depend on argument count.
	//
	// Vars are trailing `key=value` words rather than repeated flags, because
	// the whole line is then one readable sentence: `catctl runbook deploy
	// branch=main`.
	{"runbooks", app.CmdRunbookList, "runbooks", nil, "list the runbooks in the config directory", noParams},
	{"runbook", app.CmdRunbookRun, "runbook <name> [key=value ...]", []argKind{argRunbook}, "run a runbook's steps in order", buildRunbook},
	// `record` writes the runbook the other two read. Its stop takes the name
	// rather than a separate `save` verb, because a recording that has been
	// stopped and not yet named would be a third state to explain and to hold.
	{"record", app.CmdRunbookRecord, "record <start|stop|cancel|status> [name] [overwrite]", []argKind{argRecordAction}, "record what you do into a runbook", buildRecord},

	// Misc.
	{"agent", app.CmdAgentFocus, "agent <pane>", []argKind{argPane}, "reveal an agent's pane", buildPane},
	{"agent-grid", app.CmdAgentGrid, "agent-grid [on|off]", []argKind{argOnOff}, "show the running agents tiled in the primary window (toggles by default)", buildAgentGrid},
	{"themes", app.CmdThemeList, "themes", nil, "list available UI themes", noParams},
	{"theme", app.CmdConfigSet, "theme <name>", []argKind{argTheme}, "switch the UI theme (clears color overrides)", buildTheme},
	{"reload", app.CmdServerReloadConfig, "reload", nil, "reload server config", noParams},
	{"stop", app.CmdServerStop, "stop", nil, "stop the server (terminals survive)", noParams},
}

// argAt reports the candidate source for the n-th positional argument (0-based)
// of this verb. Past the declared slots — a <name...> tail, extra numbers —
// there is nothing to offer.
func (sc subcommand) argAt(n int) argKind {
	if n < 0 || n >= len(sc.args) {
		return argNone
	}
	return sc.args[n]
}

// lookupSubcommand finds an ergonomic verb by name.
func lookupSubcommand(verb string) (subcommand, bool) {
	for _, sc := range subcommands {
		if sc.verb == verb {
			return sc, true
		}
	}
	return subcommand{}, false
}

// resolveVerb decides whether the word after catctl's flags is run as an
// ergonomic verb (true) or falls through to the raw `<method> --params` path.
//
// A verb spelled exactly like its own method (capture, read, scroll, …) would
// otherwise shadow the raw form, leaving the fields its positional shape has no
// slot for (capture's ansi/unwrap/scope, read's rect) unreachable from catctl,
// though `catctl help capture` shows them used that way. So --params with no
// operands takes the raw path for such a verb. Operands plus --params is the
// ambiguous mix and stays a verb, which the caller refuses. So does --params on
// a verb whose method has another name: `split` is pane.split, and `catctl
// pane.split --params …` is already the raw spelling.
func resolveVerb(word string, paramsGiven bool, operands int) (subcommand, bool) {
	sc, ok := lookupSubcommand(word)
	if ok && paramsGiven && operands == 0 && sc.method == word {
		return subcommand{}, false
	}
	return sc, ok
}

// --- param builders ----------------------------------------------------------

// noParams accepts a no-argument verb.
func noParams(args []string) (json.RawMessage, error) {
	if len(args) != 0 {
		return nil, usageErr{"<verb> (takes no arguments)"}
	}
	return nil, nil
}

// buildSplit: split [h|v] [pane].
func buildSplit(args []string) (json.RawMessage, error) {
	if len(args) > 2 {
		return nil, usageErr{"split [h|v] [pane]"}
	}
	p := app.SplitParams{Direction: app.SplitH}
	if len(args) >= 1 {
		if args[0] != app.SplitH && args[0] != app.SplitV {
			return nil, usageErr{"split [h|v] [pane]"}
		}
		p.Direction = args[0]
	}
	if len(args) == 2 {
		n, err := parsePane(args[1])
		if err != nil {
			return nil, err
		}
		p.Pane = &n
	}
	return marshal(p)
}

// buildPane: <verb> <pane> — a required pane id (focus, agent).
func buildPane(args []string) (json.RawMessage, error) {
	if len(args) != 1 {
		return nil, usageErr{"<verb> <pane>"}
	}
	n, err := parsePane(args[0])
	if err != nil {
		return nil, err
	}
	return marshal(app.PaneParams{Pane: n})
}

// buildOptPane: <verb> [pane] — an optional pane id (close, zoom, pane.get).
func buildOptPane(args []string) (json.RawMessage, error) {
	if len(args) > 1 {
		return nil, usageErr{"<verb> [pane]"}
	}
	if len(args) == 0 {
		return nil, nil
	}
	n, err := parsePane(args[0])
	if err != nil {
		return nil, err
	}
	return marshal(app.OptPaneParams{Pane: &n})
}

// buildFill: fill [on|off] [pane]. The state comes first because it is the half
// worth giving alone: with no pane it means the one being typed into, which from
// a shell is usually the shell. The window's cells are left out, as they are for
// agent-grid.
func buildFill(args []string) (json.RawMessage, error) {
	use := usageErr{"fill [on|off] [pane]"}
	var p app.FillPaneParams
	if len(args) > 2 {
		return nil, use
	}
	if len(args) > 0 {
		if args[0] != "on" && args[0] != "off" {
			return nil, use
		}
		on := args[0] == "on"
		p.On = &on
	}
	if len(args) == 2 {
		n, err := parsePane(args[1])
		if err != nil {
			return nil, err
		}
		p.Pane = &n
	}
	return marshal(p)
}

// buildDir: <verb> <direction> — focus-dir, swap.
func buildDir(args []string) (json.RawMessage, error) {
	if len(args) != 1 {
		return nil, usageErr{"<verb> <left|right|up|down>"}
	}
	if _, ok := app.NavDirection(args[0]); !ok {
		return nil, usageErr{"<verb> <left|right|up|down>"}
	}
	return marshal(app.DirParams{Dir: args[0]})
}

// buildCycle: cycle [prev].
func buildCycle(args []string) (json.RawMessage, error) {
	next := true
	switch {
	case len(args) == 0:
	case len(args) == 1 && args[0] == "prev":
		next = false
	case len(args) == 1 && args[0] == "next":
	default:
		return nil, usageErr{"cycle [prev]"}
	}
	return marshal(app.CycleParams{Next: next})
}

// buildRenamePane: rename-pane <pane> <name...>.
func buildRenamePane(args []string) (json.RawMessage, error) {
	if len(args) < 2 {
		return nil, usageErr{"rename-pane <pane> <name...>"}
	}
	n, err := parsePane(args[0])
	if err != nil {
		return nil, err
	}
	return marshal(app.RenamePaneParams{Pane: n, Name: strings.Join(args[1:], " ")})
}

// buildNotify: notify <title...>. Kind is left empty so the server applies its
// own default ("info") — spelling it here would freeze the default into every
// installed catctl.
func buildNotify(args []string) (json.RawMessage, error) {
	title := strings.TrimSpace(strings.Join(args, " "))
	if title == "" {
		return nil, usageErr{"notify <title...>"}
	}
	return marshal(app.UINotifyParams{Title: title})
}

// buildOpenFile: open <path> [line]. The path is passed through unexpanded —
// it names a file on the editor's machine, and "~" there is not "~" here.
func buildOpenFile(args []string) (json.RawMessage, error) {
	if len(args) < 1 || len(args) > 2 || strings.TrimSpace(args[0]) == "" {
		return nil, usageErr{"open <path> [line]"}
	}
	p := app.OpenFileParams{Path: args[0]}
	if len(args) == 2 {
		line, err := strconv.Atoi(args[1])
		if err != nil || line < 0 {
			return nil, fmt.Errorf("line %q is not a line number", args[1])
		}
		p.Line = line
	}
	return marshal(p)
}

// buildHistory: history [count]. Only the count is positional — filtering by
// host, cwd, a substring or "only the ones that failed" goes through
// `catctl ledger.list --params …`, which is the shape a script writes anyway.
// buildRunbook reads `runbook <name> [key=value ...]`.
//
// A word with no `=` is rejected rather than folded into the name: a runbook
// name is a single identifier, so a second bare word is always either a typo or
// a var whose `=` was eaten by the shell, and guessing which would run the
// wrong runbook.
func buildRunbook(args []string) (json.RawMessage, error) {
	if len(args) == 0 {
		return nil, usageErr{"runbook <name> [key=value ...]"}
	}
	p := app.RunbookRunParams{Name: args[0]}
	for _, a := range args[1:] {
		k, v, ok := strings.Cut(a, "=")
		if !ok || k == "" {
			return nil, fmt.Errorf("%q is not a key=value var", a)
		}
		if p.Vars == nil {
			p.Vars = map[string]string{}
		}
		p.Vars[k] = v
	}
	return marshal(p)
}

func buildHistory(args []string) (json.RawMessage, error) {
	p := app.LedgerListParams{}
	switch len(args) {
	case 0:
	case 1:
		n, err := strconv.Atoi(args[0])
		if err != nil || n <= 0 {
			return nil, fmt.Errorf("count %q is not a positive number", args[0])
		}
		p.Limit = n
	default:
		return nil, usageErr{"history [count]"}
	}
	return marshal(p)
}

// buildBlock: output|jump <pane> <block>. Both ids come from `catctl history`,
// which is the only place a block number exists — it is allocated by the pane's
// own cathost and means nothing without the pane.
func buildBlock(args []string) (json.RawMessage, error) {
	if len(args) != 2 {
		return nil, usageErr{"output <pane> <block>"}
	}
	pane, err := parsePane(args[0])
	if err != nil {
		return nil, err
	}
	blockID, err := strconv.ParseUint(args[1], 10, 64)
	if err != nil || blockID == 0 {
		return nil, fmt.Errorf("block %q is not a block id (see catctl history)", args[1])
	}
	return marshal(app.LedgerBlockParams{Pane: pane, Block: blockID})
}

// buildResize: resize <border> <ratio>.
func buildResize(args []string) (json.RawMessage, error) {
	if len(args) != 2 {
		return nil, usageErr{"resize <border> <ratio>"}
	}
	ratio, err := strconv.ParseFloat(args[1], 32)
	if err != nil {
		return nil, fmt.Errorf("ratio %q is not a number", args[1])
	}
	return marshal(app.ResizeBorderParams{Border: args[0], Ratio: float32(ratio)})
}

// buildScroll: scroll <pane> <delta>.
func buildScroll(args []string) (json.RawMessage, error) {
	if len(args) != 2 {
		return nil, usageErr{"scroll <pane> <delta>"}
	}
	pane, err := parsePane(args[0])
	if err != nil {
		return nil, err
	}
	delta, err := strconv.Atoi(args[1])
	if err != nil {
		return nil, fmt.Errorf("delta %q is not an integer", args[1])
	}
	return marshal(app.ScrollParams{Pane: pane, Delta: delta})
}

// buildCapture: capture <pane> [lines]. With lines, captures the last N rows of
// scrollback (scope "recent"); without, the whole buffer (recent, lines 0).
func buildCapture(args []string) (json.RawMessage, error) {
	if len(args) < 1 || len(args) > 2 {
		return nil, usageErr{"capture <pane> [lines]"}
	}
	pane, err := parsePane(args[0])
	if err != nil {
		return nil, err
	}
	p := app.CaptureParams{Pane: pane, Scope: 1} // 1 = recent; lines 0 = whole buffer
	if len(args) == 2 {
		lines, err := strconv.ParseUint(args[1], 10, 32)
		if err != nil {
			return nil, fmt.Errorf("lines %q is not a number", args[1])
		}
		p.Lines = uint32(lines)
	}
	return marshal(p)
}

// buildRead: read <pane> <r0> <c0> <r1> <c1>.
func buildRead(args []string) (json.RawMessage, error) {
	if len(args) != 5 {
		return nil, usageErr{"read <pane> <r0> <c0> <r1> <c1>"}
	}
	nums := make([]uint32, 5)
	for i, a := range args {
		v, err := strconv.ParseUint(a, 10, 32)
		if err != nil {
			return nil, fmt.Errorf("%q is not a number", a)
		}
		nums[i] = uint32(v)
	}
	return marshal(app.ReadParams{
		Pane:   nums[0],
		Anchor: [2]uint32{nums[1], nums[2]},
		Cursor: [2]uint32{nums[3], nums[4]},
	})
}

// buildWait: wait <pane> <pattern> [timeout_secs]. The pattern is a plain
// substring; the raw path (pane.wait_for_output --params) reaches regex/lines.
// timeout_secs accepts fractions (e.g. 0.5); omitted uses the server default.
func buildWait(args []string) (json.RawMessage, error) {
	if len(args) < 2 || len(args) > 3 {
		return nil, usageErr{"wait <pane> <pattern> [timeout_secs]"}
	}
	pane, err := parsePane(args[0])
	if err != nil {
		return nil, err
	}
	p := app.WaitForOutputParams{Pane: pane, Pattern: args[1]}
	if len(args) == 3 {
		secs, err := strconv.ParseFloat(args[2], 64)
		if err != nil || secs < 0 {
			return nil, fmt.Errorf("timeout %q is not a non-negative number of seconds", args[2])
		}
		p.TimeoutMs = uint32(secs * 1000)
	}
	return marshal(p)
}

// buildSend / buildRun: the two faces of pane.send_input. Both join their text
// words with single spaces (shell-friendly; quote the text to keep exact
// whitespace as one arg). `send` only types the text — tmux-send-keys-style
// staging, so the user can review before running — while `run` follows it with
// a real Enter. They are separate verbs (not one verb with a flag) because
// main.go re-parses post-verb args through the global FlagSet, so a leading
// dash operand like -r would be eaten as an unknown flag.
func buildSend(args []string) (json.RawMessage, error) {
	if len(args) < 2 {
		return nil, usageErr{"send <pane> <text...>"}
	}
	pane, err := parsePane(args[0])
	if err != nil {
		return nil, err
	}
	return marshal(app.SendInputParams{Pane: pane, Text: strings.Join(args[1:], " ")})
}

// buildRun: run <pane> [text...]. Text is optional — a bare `run <pane>` sends
// just the Enter, submitting input already staged by an earlier `send`.
func buildRun(args []string) (json.RawMessage, error) {
	if len(args) == 0 {
		return nil, usageErr{"run <pane> [text...]"}
	}
	pane, err := parsePane(args[0])
	if err != nil {
		return nil, err
	}
	return marshal(app.SendInputParams{Pane: pane, Text: strings.Join(args[1:], " "), Submit: true})
}

// buildSearchSession: search-session <pane> <text...>. The words are joined with
// single spaces, like send's; how they were spaced does not matter, since any run
// of whitespace in the query matches any run in the conversation.
func buildSearchSession(args []string) (json.RawMessage, error) {
	if len(args) < 2 {
		return nil, usageErr{"search-session <pane> <text...>"}
	}
	pane, err := parsePane(args[0])
	if err != nil {
		return nil, err
	}
	return marshal(app.PaneSearchSessionParams{Pane: &pane, Query: strings.Join(args[1:], " ")})
}

// buildType / buildKeys: the two faces of pane.send_keys, as send/run are of
// pane.send_input. `type` presses the keys for its text (words joined with
// single spaces, like send) and nothing else — no Enter, since which Enter
// submits is the app's business and `keys <pane> Enter` says it outright.
// `keys` presses named keys in order, each written CODE[:MODS] with the mods
// as catctl probe spells them (c ctrl, s shift, a alt, m meta/⌘): `keys 3
// ArrowDown KeyS` walks into a picker and presses s, `keys 3 Enter:s` is a
// shift+Enter. One call is one write; a long text is the caller's to split.
func buildType(args []string) (json.RawMessage, error) {
	if len(args) < 2 {
		return nil, usageErr{"type <pane> <text...>"}
	}
	pane, err := parsePane(args[0])
	if err != nil {
		return nil, err
	}
	return marshal(app.SendKeysParams{Pane: pane, Keys: []app.KeyStroke{{Text: strings.Join(args[1:], " ")}}})
}

func buildKeys(args []string) (json.RawMessage, error) {
	if len(args) < 2 {
		return nil, usageErr{"keys <pane> <CODE[:mods]...>"}
	}
	pane, err := parsePane(args[0])
	if err != nil {
		return nil, err
	}
	keys := make([]app.KeyStroke, 0, len(args)-1)
	for _, a := range args[1:] {
		code, mods, _ := strings.Cut(a, ":")
		if code == "" {
			return nil, fmt.Errorf("keys: %q names no key", a)
		}
		var m uint8
		for _, c := range mods {
			switch c {
			case 'c':
				m |= browserproto.ModCtrl
			case 's':
				m |= browserproto.ModShift
			case 'a':
				m |= browserproto.ModAlt
			case 'm':
				m |= browserproto.ModMeta
			default:
				return nil, fmt.Errorf("keys: %q has an unknown modifier %q (use c s a m)", a, c)
			}
		}
		keys = append(keys, app.KeyStroke{Code: code, Mods: m})
	}
	return marshal(app.SendKeysParams{Pane: pane, Keys: keys})
}

// buildEvents: events [pane] — an optional pane filter for the event stream. The
// raw path reaches the events filter (`events.subscribe --params '{"events":[…]}'`).
func buildEvents(args []string) (json.RawMessage, error) {
	if len(args) > 1 {
		return nil, usageErr{"events [pane]"}
	}
	if len(args) == 0 {
		return nil, nil
	}
	pane, err := parsePane(args[0])
	if err != nil {
		return nil, err
	}
	return marshal(app.EventsSubscribeParams{Pane: &pane})
}

// buildTabFocus: tab <num>.
func buildTabFocus(args []string) (json.RawMessage, error) {
	if len(args) != 1 {
		return nil, usageErr{"tab <num>"}
	}
	num, err := strconv.Atoi(args[0])
	if err != nil {
		return nil, fmt.Errorf("tab number %q is not an integer", args[0])
	}
	return marshal(app.TabParams{Num: num})
}

// buildOptTab: close-tab [num].
func buildOptTab(args []string) (json.RawMessage, error) {
	if len(args) > 1 {
		return nil, usageErr{"close-tab [num]"}
	}
	if len(args) == 0 {
		return nil, nil
	}
	num, err := strconv.Atoi(args[0])
	if err != nil {
		return nil, fmt.Errorf("tab number %q is not an integer", args[0])
	}
	return marshal(app.OptTabParams{Num: &num})
}

// buildPinTab / buildUnpinTab: pin-tab [num] / unpin-tab [num]. Two verbs over
// one command, on the lock-ws/unlock-ws precedent: the difference is the flag,
// and "unpin-tab 2" is what a user goes looking for. No number pins the active
// tab (the close-tab default).
func buildPinTab(args []string) (json.RawMessage, error) {
	return buildTabPin(args, true, "pin-tab [num]")
}

func buildUnpinTab(args []string) (json.RawMessage, error) {
	return buildTabPin(args, false, "unpin-tab [num]")
}

func buildTabPin(args []string, pinned bool, synopsis string) (json.RawMessage, error) {
	if len(args) > 1 {
		return nil, usageErr{synopsis}
	}
	p := app.PinTabParams{Pinned: pinned}
	if len(args) == 1 {
		num, err := strconv.Atoi(args[0])
		if err != nil {
			return nil, fmt.Errorf("tab number %q is not an integer", args[0])
		}
		p.Num = &num
	}
	return marshal(p)
}

// buildRenameTab: rename-tab <num> <name...>.
func buildRenameTab(args []string) (json.RawMessage, error) {
	if len(args) < 2 {
		return nil, usageErr{"rename-tab <num> <name...>"}
	}
	num, err := strconv.Atoi(args[0])
	if err != nil {
		return nil, fmt.Errorf("tab number %q is not an integer", args[0])
	}
	return marshal(app.RenameTabParams{Num: num, Name: strings.Join(args[1:], " ")})
}

// buildTabList: tabs [workspace].
func buildTabList(args []string) (json.RawMessage, error) {
	if len(args) > 1 {
		return nil, usageErr{"tabs [workspace]"}
	}
	if len(args) == 0 {
		return nil, nil
	}
	return marshal(app.TabListParams{Workspace: args[0]})
}

// buildTheme: theme <name>. Naming a theme in config.set is the switch form —
// the server replaces any per-key color overrides with the theme's clean
// palette (see app.ConfigSetParams).
func buildTheme(args []string) (json.RawMessage, error) {
	if len(args) != 1 {
		return nil, usageErr{"theme <name>"}
	}
	return marshal(app.ConfigSetParams{Theme: &app.ConfigTheme{Name: args[0]}})
}

// buildAttachHost: attach-host <id> <addr> [label...].
func buildAttachHost(args []string) (json.RawMessage, error) {
	if len(args) < 2 {
		return nil, usageErr{"attach-host <id> <addr> [label...]"}
	}
	p := app.HostAttachParams{ID: args[0], Addr: args[1]}
	if len(args) > 2 {
		p.Label = strings.Join(args[2:], " ")
	}
	return marshal(p)
}

// buildDetachHost: detach-host <id> [force].
//
// "force" is spelled out as a word rather than offered as a flag because it is
// the argument that decides whether running terminals are thrown away; a script
// that types it has said so, and a fat-fingered `-f` cannot mean it by accident.
func buildDetachHost(args []string) (json.RawMessage, error) {
	if len(args) < 1 || len(args) > 2 {
		return nil, usageErr{"detach-host <id> [force]"}
	}
	p := app.HostDetachParams{ID: args[0]}
	if len(args) == 2 {
		if args[1] != "force" {
			return nil, usageErr{"detach-host <id> [force]"}
		}
		p.Force = true
	}
	return marshal(p)
}

// buildSync: sync <peer> [workspaces|todos|plugins|all ...] [pull|push|both].
//
// Every category is a word the caller types, and none is assumed: `catctl sync
// home` with nothing else is a usage error rather than "everything", because
// a sync installs plugins and writes backlogs, and the thing that does that
// should be the thing that was asked for. `all` is the one-word spelling of
// all three. The direction word may sit anywhere after the peer; both is the
// default.
func buildSync(args []string) (json.RawMessage, error) {
	const synopsis = "sync <peer> [workspaces|todos|plugins|all ...] [pull|push|both]"
	if len(args) < 2 {
		return nil, usageErr{synopsis}
	}
	p := app.PeerSyncParams{Peer: args[0]}
	for _, w := range args[1:] {
		switch strings.ToLower(w) {
		case "workspaces", "ws":
			p.Workspaces = true
		case "todos", "todo":
			p.Todos = true
		case "plugins", "plugin":
			p.Plugins = true
		case "all":
			p.Workspaces, p.Todos, p.Plugins = true, true, true
		case "pull", "push", "both":
			if p.Direction != "" && p.Direction != strings.ToLower(w) {
				return nil, usageErr{synopsis + " (one direction)"}
			}
			p.Direction = strings.ToLower(w)
		default:
			return nil, usageErr{synopsis}
		}
	}
	if !p.Workspaces && !p.Todos && !p.Plugins {
		return nil, usageErr{synopsis + " (name at least one category)"}
	}
	return marshal(p)
}

// buildAttachPeer: attach-peer <id> <url|cats://peer link> [token_file] [label...].
//
// The third word is a token file when it looks like a path (starts with ~, /
// or .), else the first word of the label — the same "a path announces itself"
// rule the plugins dialog uses to tell a link from an install. A literal token
// goes through the raw form only: it would otherwise land in the shell
// history, which is exactly the leak token_file exists to avoid.
//
// A cats://peer link (from `catctl pair peer` on the other machine) stands in
// for the URL and carries the credential itself — a pairing token, which is
// single-use and minutes-lived, so its trip through the shell history is
// harmless. It unpacks into url, pair_token and fingerprint; a token_file
// alongside it would be a second credential and is refused.
func buildAttachPeer(args []string) (json.RawMessage, error) {
	const synopsis = "attach-peer <id> <url|cats://peer link> [token_file] [label...]"
	if len(args) < 2 {
		return nil, usageErr{synopsis}
	}
	p := app.PeerAttachParams{ID: args[0], URL: args[1]}
	rest := args[2:]
	if peersync.IsPeerLink(args[1]) {
		u, tok, fp, err := peersync.ParsePeerLink(args[1])
		if err != nil {
			return nil, err
		}
		p.URL, p.PairToken, p.Fingerprint = u, tok, fp
		if len(rest) > 0 && looksLikePath(rest[0]) {
			return nil, fmt.Errorf("attach-peer: a cats://peer link carries its own credential; drop the token_file %q", rest[0])
		}
		if len(rest) > 0 {
			p.Label = strings.Join(rest, " ")
		}
		return marshal(p)
	}
	if len(rest) > 0 && looksLikePath(rest[0]) {
		p.TokenFile = rest[0]
		rest = rest[1:]
	}
	if len(rest) > 0 {
		p.Label = strings.Join(rest, " ")
	}
	return marshal(p)
}

// looksLikePath is attach-peer's "a path announces itself" test.
func looksLikePath(s string) bool {
	return strings.HasPrefix(s, "~") || strings.HasPrefix(s, "/") || strings.HasPrefix(s, ".")
}

// buildRevokePeerGrant: revoke-peer-grant <grant-id>.
func buildRevokePeerGrant(args []string) (json.RawMessage, error) {
	if len(args) != 1 {
		return nil, usageErr{"revoke-peer-grant <grant-id>"}
	}
	return marshal(ctlproto.PeerRevokeParams{ID: args[0]})
}

// buildRevokeDeviceGrant: revoke-device-grant <grant-id>.
func buildRevokeDeviceGrant(args []string) (json.RawMessage, error) {
	if len(args) != 1 {
		return nil, usageErr{"revoke-device-grant <grant-id>"}
	}
	return marshal(ctlproto.DeviceRevokeParams{ID: args[0]})
}

// buildDetachPeer: detach-peer <id>.
func buildDetachPeer(args []string) (json.RawMessage, error) {
	if len(args) != 1 {
		return nil, usageErr{"detach-peer <id>"}
	}
	return marshal(app.PeerDetachParams{ID: args[0]})
}

// buildRecord: record <start|stop|cancel|status> [name] [overwrite].
//
// `overwrite` is a word rather than a flag for the reason `force` is one on
// detach-host: it is the argument that throws something away, and a word has to
// be typed on purpose.
func buildRecord(args []string) (json.RawMessage, error) {
	const use = "record <start|stop|cancel|status> [name] [overwrite]"
	if len(args) == 0 {
		return nil, usageErr{use}
	}
	p := app.RunbookRecordParams{Action: args[0]}
	switch args[0] {
	case app.RecordStart, app.RecordCancel, app.RecordStatus:
		if len(args) != 1 {
			return nil, usageErr{use}
		}
	case app.RecordStop:
		if len(args) < 2 || len(args) > 3 {
			return nil, usageErr{use}
		}
		p.Name = args[1]
		if len(args) == 3 {
			if args[2] != "overwrite" {
				return nil, usageErr{use}
			}
			p.Overwrite = true
		}
	default:
		return nil, usageErr{use}
	}
	return marshal(p)
}

// buildAgentGrid: agent-grid [on|off]. The cell grid the command can carry is
// left out: it depends on the window's font, which only the window knows, and it
// reports it once the grid is up.
func buildAgentGrid(args []string) (json.RawMessage, error) {
	if len(args) == 0 {
		return marshal(app.AgentGridParams{})
	}
	if len(args) > 1 || (args[0] != "on" && args[0] != "off") {
		return nil, usageErr{"agent-grid [on|off]"}
	}
	on := args[0] == "on"
	return marshal(app.AgentGridParams{On: &on})
}

// buildWorkspace: ws <id>.
func buildWorkspace(args []string) (json.RawMessage, error) {
	if len(args) != 1 {
		return nil, usageErr{"ws <id>"}
	}
	return marshal(app.WorkspaceParams{ID: args[0]})
}

// buildOptWorkspace: close-ws [id].
func buildOptWorkspace(args []string) (json.RawMessage, error) {
	if len(args) > 1 {
		return nil, usageErr{"close-ws [id]"}
	}
	if len(args) == 0 {
		return nil, nil
	}
	return marshal(app.WorkspaceParams{ID: args[0]})
}

// buildNewWorkspace: new-ws [name...]. The trailing words join into one name, so
// `catctl new-ws api rewrite` needs no quoting (same convention as rename-ws).
// No arguments sends no params at all, keeping the historical wire shape — and
// with no path the server roots the workspace in the session's own directory.
// A start directory needs the raw escape hatch, since main re-parses flags after
// the verb and an ergonomic verb only ever sees positional args:
//
//	catctl workspace.create --params '{"name":"api","path":"~/src/api"}'
func buildNewWorkspace(args []string) (json.RawMessage, error) {
	if len(args) == 0 {
		return nil, nil
	}
	return marshal(app.WorkspaceCreateParams{Name: strings.Join(args, " ")})
}

// buildRenameWorkspace: rename-ws <id> <name...>.
func buildRenameWorkspace(args []string) (json.RawMessage, error) {
	if len(args) < 2 {
		return nil, usageErr{"rename-ws <id> <name...>"}
	}
	return marshal(app.RenameWorkspaceParams{ID: args[0], Name: strings.Join(args[1:], " ")})
}

// buildFlagPane / buildUnflagPane: flag <pane> <kind> [note...] / unflag <pane>.
//
// Two verbs over one command, the lock-ws/unlock-ws pattern: clearing is
// `kind: ""` on the wire, and `catctl flag 7 ""` is not what anyone would go
// looking for. The kind is validated server-side (flags.ParseKind) rather than
// here, so the CLI and the browser get the identical error text and the
// vocabulary lives in exactly one place.
//
// The note is the variadic tail for the same reason a name is in rename-pane:
// it is prose, and quoting it should be optional.
func buildFlagPane(args []string) (json.RawMessage, error) {
	if len(args) < 2 {
		return nil, usageErr{"flag <pane> <kind> [note...]"}
	}
	pane, err := parsePane(args[0])
	if err != nil {
		return nil, err
	}
	return marshal(app.FlagPaneParams{Pane: pane, Kind: args[1], Note: strings.Join(args[2:], " ")})
}

func buildUnflagPane(args []string) (json.RawMessage, error) {
	if len(args) != 1 {
		return nil, usageErr{"unflag <pane>"}
	}
	pane, err := parsePane(args[0])
	if err != nil {
		return nil, err
	}
	return marshal(app.FlagPaneParams{Pane: pane, Kind: ""})
}

// buildFlagList: flags [kind] — the cross-workspace listing the marks exist for.
//
// Plural where `flag` is singular, the themes/theme and runbooks/runbook pair:
// the listing and the action are different enough that one verb taking an
// optional argument would make "did I just change something?" depend on argument
// count.
//
// The kind is passed through unvalidated for the reason `flag` passes its own
// through — flags.ParseKind on the server owns the vocabulary, so a typo here
// gets the identical message it gets there rather than a second, drifting one.
func buildFlagList(args []string) (json.RawMessage, error) {
	if len(args) > 1 {
		return nil, usageErr{"flags [kind]"}
	}
	if len(args) == 0 {
		return nil, nil
	}
	return marshal(app.FlagListParams{Kind: args[0]})
}

// buildFlagWorkspace / buildUnflagWorkspace: flag-ws <id> <kind> [note...] /
// unflag-ws [id].
//
// The id is required on the setter and optional on the clearer, which looks
// asymmetric and is the only spelling that stays unambiguous: with both
// optional, `flag-ws followup` and `flag-ws w2` are the same shape and mean
// different things. Clearing has one argument and no such collision, so it
// keeps the `unlock-ws [id]` default of "the active workspace".
func buildFlagWorkspace(args []string) (json.RawMessage, error) {
	if len(args) < 2 {
		return nil, usageErr{"flag-ws <id> <kind> [note...]"}
	}
	return marshal(app.FlagWorkspaceParams{ID: args[0], Kind: args[1], Note: strings.Join(args[2:], " ")})
}

func buildUnflagWorkspace(args []string) (json.RawMessage, error) {
	if len(args) > 1 {
		return nil, usageErr{"unflag-ws [id]"}
	}
	p := app.FlagWorkspaceParams{Kind: ""}
	if len(args) == 1 {
		p.ID = args[0]
	}
	return marshal(p)
}

// wsSettingKeys are the settings set-ws knows, each with what it is for — the
// one list the builder's "known:" message and shell completion both read, so a
// new setting is offered by completion the moment it can be set.
var wsSettingKeys = []candidate{
	{"dev-branch", "the branch the sync dot compares (default main/master)"},
	{"sync-remote", "the remote it compares with (default the branch's own, else origin)"},
	{"idle-agents", "leave | park — what a clean or sleep does with idle agents"},
	{"start-dir", "where new tabs open (relative to the workspace folder, or absolute)"},
	{"env", "KEY=VALUE... — extra environment for new panes"},
}

// buildSetWorkspace: set-ws <id> <setting> [value...] — workspace.settings,
// one setting per call.
//
//	catctl set-ws w2 dev-branch develop       compare develop with its remote
//	catctl set-ws w2 dev-branch               back to automatic (main, or master)
//	catctl set-ws w2 sync-remote upstream     compare with upstream (a fork)
//	catctl set-ws w2 idle-agents park         clean-ws/sleep-ws park by default
//	catctl set-ws w2 start-dir web            new tabs open in <folder>/web
//	catctl set-ws w2 env NODE_ENV=dev A=1     new panes get these two variables
//	catctl set-ws w2 env                      …and none
//
// A key/value verb rather than one verb per setting (dev-branch-ws, …) so a
// new setting is a new case below, not a new command for users to discover.
// Leaving the value off resets, rather than taking a spelled-out "default",
// because any word chosen for that is also a legal branch name (or remote, or
// directory).
//
// Every setting takes one value except env, which takes the whole set as
// KEY=VALUE words and replaces what was there (workspace.settings' env is not
// merged key by key). A path with spaces is one value and needs quoting, which
// is why a second word is refused rather than joined: joining would make an
// unquoted `start-dir my dir` work and an unquoted `dev-branch a b` succeed as
// something nobody typed.
//
// The id is required: with it optional, `set-ws dev-branch develop` and
// `set-ws w2 dev-branch` would be the same shape meaning different things —
// flag-ws's argument. Values are validated server-side (workspace.Normalize*)
// so the CLI and the dialog refuse the same values with the same words; only
// the env's KEY=VALUE split is checked here, since the server receives a map
// and never sees the words.
func buildSetWorkspace(args []string) (json.RawMessage, error) {
	const synopsis = "set-ws <id> <setting> [value...]"
	if len(args) < 2 {
		return nil, usageErr{synopsis}
	}
	key, vals := args[1], args[2:]
	p := app.WorkspaceSettingsParams{ID: args[0]}
	if key == "env" {
		env := make(map[string]string, len(vals))
		for _, kv := range vals {
			k, v, ok := strings.Cut(kv, "=")
			if !ok || k == "" {
				return nil, fmt.Errorf("env wants KEY=VALUE words, got %q", kv)
			}
			if _, dup := env[k]; dup {
				return nil, fmt.Errorf("env: %s given twice", k)
			}
			env[k] = v
		}
		p.Env = &env
		return marshal(p)
	}
	if len(vals) > 1 {
		return nil, fmt.Errorf("%s takes one value (quote a path with spaces); usage: catctl %s", key, synopsis)
	}
	value := ""
	if len(vals) == 1 {
		value = vals[0]
	}
	switch key {
	case "dev-branch":
		p.DevBranch = &value
	case "sync-remote":
		p.SyncRemote = &value
	case "idle-agents":
		p.IdleAgents = &value
	case "start-dir":
		p.StartDir = &value
	default:
		known := make([]string, len(wsSettingKeys))
		for i, c := range wsSettingKeys {
			known[i] = c.value
		}
		return nil, fmt.Errorf("unknown workspace setting %q (known: %s)", key, strings.Join(known, ", "))
	}
	return marshal(p)
}

// buildLockWorkspace / buildUnlockWorkspace: lock-ws [id] / unlock-ws [id]. Two
// verbs over one command, the way send/run both reach pane.send_input — the
// difference is the flag, and "unlock-ws w2" is what a user would go looking for
// rather than a --locked=false on a lock verb. No id locks the active
// workspace (the close-ws default).
func buildLockWorkspace(args []string) (json.RawMessage, error) {
	return buildWorkspaceLock(args, true, "lock-ws [id]")
}

func buildUnlockWorkspace(args []string) (json.RawMessage, error) {
	return buildWorkspaceLock(args, false, "unlock-ws [id]")
}

func buildWorkspaceLock(args []string, locked bool, synopsis string) (json.RawMessage, error) {
	if len(args) > 1 {
		return nil, usageErr{synopsis}
	}
	p := app.LockWorkspaceParams{Locked: locked}
	if len(args) == 1 {
		p.ID = args[0]
	}
	return marshal(p)
}

// buildCleanWorkspace / buildSleepWorkspace: clean-ws [id] [leave | park |
// run <text...>] and the same shape for sleep-ws. Two verbs over one params
// type, as lock-ws/unlock-ws are — the difference is the command. The id is
// optional and comes first; what follows says what to do with idle agents.
// With no mode they follow the workspace's idle-agents setting, which leaves
// them alone unless it was set to park:
//
//	catctl clean-ws                 close idle panes in the active workspace
//	catctl clean-ws w2 park         …and park w2's idle agents for a later wake
//	catctl clean-ws w2 leave        …and leave them, whatever the setting says
//	catctl sleep-ws w2 run /exit    type /exit into w2's idle agents, then
//	                                sleep once they have gone (see the docs)
//
// The id is told from the mode by spelling: "leave", "park" and "run" are the
// modes, anything else in the first slot is the id. No workspace is called
// "park" — ids are generated (w1, wH3, …) and never a bare word.
func buildCleanWorkspace(args []string) (json.RawMessage, error) {
	return buildWorkspaceClean(args, "clean-ws [id] [leave | park | run <text...>]")
}

func buildSleepWorkspace(args []string) (json.RawMessage, error) {
	return buildWorkspaceClean(args, "sleep-ws [id] [leave | park | run <text...>]")
}

// buildWakeWorkspace: wake-ws <id>. The id is required — the active workspace
// is awake by definition, so there is no default worth naming.
func buildWakeWorkspace(args []string) (json.RawMessage, error) {
	if len(args) != 1 {
		return nil, usageErr{"wake-ws <id>"}
	}
	return marshal(app.WorkspaceParams{ID: args[0]})
}

func buildWorkspaceClean(args []string, synopsis string) (json.RawMessage, error) {
	var p app.CleanWorkspaceParams
	if len(args) > 0 && args[0] != "leave" && args[0] != "park" && args[0] != "run" {
		p.ID = args[0]
		args = args[1:]
	}
	switch {
	case len(args) == 0:
	case (args[0] == "leave" || args[0] == "park") && len(args) == 1:
		p.Agents = args[0]
	case args[0] == "run" && len(args) > 1:
		p.Agents = "command"
		p.Command = strings.Join(args[1:], " ")
	default:
		return nil, usageErr{synopsis}
	}
	if p == (app.CleanWorkspaceParams{}) {
		return nil, nil // the bare form: no params, the active workspace
	}
	return marshal(p)
}

// --- helpers -----------------------------------------------------------------

// parsePane parses a pane id (the internal uint32 used to address panes; get it
// from `catctl panes`).
func parsePane(s string) (uint32, error) {
	n, err := strconv.ParseUint(s, 10, 32)
	if err != nil {
		return 0, fmt.Errorf("pane %q is not a valid id (see `catctl panes`)", s)
	}
	return uint32(n), nil
}

// marshal encodes a params struct, wrapping the (practically impossible) error.
func marshal(v any) (json.RawMessage, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("encode params: %w", err)
	}
	return b, nil
}

// subcommandsHelp renders the ergonomic verb table as aligned help lines.
func subcommandsHelp() string {
	width := 0
	for _, sc := range subcommands {
		if len(sc.synopsis) > width {
			width = len(sc.synopsis)
		}
	}
	var b strings.Builder
	for _, sc := range subcommands {
		fmt.Fprintf(&b, "  %-*s  %s\n", width, sc.synopsis, sc.summary)
	}
	return b.String()
}
