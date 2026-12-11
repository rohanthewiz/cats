package detect

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Which conversation a running agent process is in.
//
// Identity detection answers "this pane is running claude"; it cannot answer
// "which claude", and that second question is the one a per-pane reading of the
// agent's own history needs. Two panes running claude in one repository share a
// working directory, so anything keyed on the directory — as the model readout
// in cmd/catway/agentmodel.go was — resolves both panes to whichever transcript
// was written last: both rows name one pane's model, and both flip together when
// either pane switches models.
//
// The hook seam is the exact answer (claude's SessionStart reports its session
// id), but it only exists once the user has run `catctl integration install`,
// which most panes have not. What is always there is the agent's own registry of
// live processes, keyed by pid:
//
//	claude  ~/.claude/sessions/<pid>.json  {"pid":…,"sessionId":…,"cwd":…,…}
//	agy     no file keyed by pid; the process holds
//	        ~/.gemini/antigravity-cli/presence/<conversation id>.lock open for
//	        as long as it is in that conversation, so its open-file table is
//	        the registry (agySession, ProcessOpenFiles)
//
// A terminal holds the pid — it owns the PTY, so the foreground process group is
// one syscall away (ForegroundAgentPID) — which makes the registry a lookup with
// no cooperation from the agent required. That is why this lives in detect and
// runs on the host: the pids and the registry are both on the machine the agent
// runs on, which for a remote pane is not the machine drawing the sidebar.
//
// The answer is a session *identity*, not a model: what it is worth is naming the
// pane's own history file, wherever that history is then read from.

// AgentSession is one agent process's registry entry, reduced to what callers use:
// the conversation id, the pid that answered for it, and when that process
// started. The zero value is "no answer".
//
// PID and StartedAt ride along with the id because the id alone cannot say how
// the conversation began. Whether the process holding it is the same one that
// held the previous conversation (a /clear or a /resume inside a running agent)
// or a new one (a fresh launch) is a pid comparison, and whether a conversation's
// history predates the process is a comparison against its start — see
// AgentSessionOrigin.
type AgentSession struct {
	PID       int
	ID        string
	StartedAt time.Time // zero when the registry does not say
}

// sessionProbe reads one agent's registry entry for a live pid, the zero value
// when there is no usable answer (no registry, no entry, a half-written file).
// Never an error: an agent that has not written its entry yet is an ordinary
// state, not a fault.
type sessionProbe func(pid int) AgentSession

// sessionProbes is the set of agents whose live processes can be traced back to a
// conversation, keyed by the label IdentifyAgent yields. A table rather than a
// switch for the same reason modelResolvers is one: a second agent that keeps a
// pid-keyed registry is an entry, not another branch.
var sessionProbes = map[string]sessionProbe{
	"claude": claudeSession,
	"agy":    agySession,
}

// AgentSessionID names the conversation one of pids is in — the first that
// answers — and "" when the agent keeps no readable registry, no pid is given, or
// none of them has an entry. Cheap for every agent but the ones in the table: an
// unknown label costs one map lookup.
//
// Several pids because the caller cannot know which process in the pane's
// foreground group is the one holding the state (ForegroundAgentPIDs): a wrapper
// script carries the name, the binary it started keeps the registry entry. They
// are tried in the caller's order, which puts the likeliest first.
func AgentSessionID(agent string, pids []int) string {
	return AgentSessionOf(agent, pids).ID
}

// AgentSessionOf is AgentSessionID with the rest of the registry entry: which of
// pids answered, and when that process started. The zero value when none did.
func AgentSessionOf(agent string, pids []int) AgentSession {
	probe := sessionProbes[agent]
	if probe == nil {
		return AgentSession{}
	}
	for _, pid := range pids {
		if pid <= 0 {
			continue
		}
		if s := probe(pid); s.ID != "" {
			return s
		}
	}
	return AgentSession{}
}

const (
	// claudeSessionMaxBytes bounds the registry read. The file is a flat object of
	// a dozen scalars; anything larger is not one.
	claudeSessionMaxBytes = 64 << 10
	// maxSessionIDLen bounds what is accepted as a session id — claude's are
	// UUIDs, and the value ends up in a file path built by the reader.
	maxSessionIDLen = 128
)

// claudeSession reads claude's registry entry for pid. claude writes one at
// startup and rewrites it as the session changes (a new conversation under the
// same process gets a new id there), so a re-read is what catches a /clear as
// well as a fresh start.
//
// The entry names its own pid; a mismatch means the file is not this process's —
// the only way that happens is a stale entry a dead claude never cleaned up and a
// pid the OS has since reused — and is refused rather than believed.
//
// startedAt is the process's own start, in epoch milliseconds. It is not
// rewritten when the conversation changes, which is what makes it the reference
// a fresh launch is told from a `claude --resume` launch by (claudeSessionOrigin).
func claudeSession(pid int) AgentSession {
	dir := claudeConfigDir()
	if dir == "" {
		return AgentSession{}
	}
	b, err := os.ReadFile(filepath.Join(dir, "sessions", strconv.Itoa(pid)+".json"))
	if err != nil || len(b) > claudeSessionMaxBytes {
		return AgentSession{}
	}
	var rec struct {
		PID       int    `json:"pid"`
		SessionID string `json:"sessionId"`
		StartedAt int64  `json:"startedAt"`
	}
	if err := json.Unmarshal(b, &rec); err != nil {
		return AgentSession{}
	}
	if rec.PID != pid || !isSessionID(rec.SessionID) {
		return AgentSession{}
	}
	s := AgentSession{PID: pid, ID: rec.SessionID}
	if rec.StartedAt > 0 {
		s.StartedAt = time.UnixMilli(rec.StartedAt)
	}
	return s
}

const (
	// agyStateDirName and agyPresenceDirName are the last two directories of
	// the path an agy process holds its conversation's lock under:
	// ~/.gemini/antigravity-cli/presence/<conversation id>.lock.
	agyStateDirName    = "antigravity-cli"
	agyPresenceDirName = "presence"
	agyLockExt         = ".lock"
)

// agySession names the conversation the Antigravity CLI process pid is in.
//
// agy keeps no pid-keyed registry. What it does keep is one empty lock file per
// conversation, presence/<conversation id>.lock, which the process holds open
// for as long as the conversation is its own (lsof on a live agy shows it as
// the one presence file open for writing). Two agy processes in one repository
// therefore hold two different locks, which is the distinction the cwd guess
// cannot make. The id is the same one agy's history.jsonl records each prompt
// under, so it names the pane's prompts directly (cmd/catway/agentprompts.go).
//
// Two limits follow from what agy writes:
//
//   - A conversation, and its lock, are created on the first prompt, not at
//     launch. A freshly started agy holds no lock and answers nothing here; the
//     reader then falls back to the cwd until the first prompt lands.
//   - StartedAt stays zero. agy records no start time, and the process's own
//     start would be the wrong one anyway: the conversation begins at the first
//     prompt, not when the process did. AgentSessionBegan then uses the moment
//     the host first saw the lock, which is at most one poll late.
//
// The path is matched on its last two directories rather than against a root
// derived from $HOME. The kernel reports the path with symlinks resolved, so a
// home reached through a link would never compare equal, and the names alone
// are specific enough: nothing else keeps a presence/<uuid>.lock under a
// directory called antigravity-cli. The desktop app keeps its state under
// ~/.gemini/antigravity instead, and is never a pane's agent.
func agySession(pid int) AgentSession {
	return agySessionFrom(pid, ProcessOpenFiles(pid))
}

// agySessionFrom is agySession over an already-read open-file list, split out
// so the matching can be tested without a live agy.
//
// More than one distinct lock is refused rather than guessed between. agy has
// only ever been seen holding one, but if a future version holds a second
// (a sub-agent's conversation, say), naming the wrong one would pin the pane to
// a history that is not its prompts. No answer falls back to the cwd, which is
// a guess the caller already knows how to treat as one.
func agySessionFrom(pid int, open []string) AgentSession {
	var id string
	for _, p := range open {
		dir, name := filepath.Split(p)
		dir = filepath.Clean(dir)
		if filepath.Base(dir) != agyPresenceDirName || filepath.Base(filepath.Dir(dir)) != agyStateDirName {
			continue
		}
		cand, ok := strings.CutSuffix(name, agyLockExt)
		if !ok || !isSessionID(cand) {
			continue
		}
		switch id {
		case "", cand:
			id = cand
		default:
			return AgentSession{}
		}
	}
	if id == "" {
		return AgentSession{}
	}
	return AgentSession{PID: pid, ID: id}
}

// claudeConfigDir is claude's state directory: CLAUDE_CONFIG_DIR when set (as
// claude itself honours), else ~/.claude. "" when no home can be resolved, which
// disables the probe.
//
// Read from this process's environment rather than the pane's: a shell that
// exports its own CLAUDE_CONFIG_DIR would be read against the wrong tree, but a
// pane env is not available here, and the reader that consumes the id
// (cmd/catway/agentmodel.go) makes exactly the same assumption — so the two
// agree, which is what matters.
func claudeConfigDir() string {
	if root := os.Getenv("CLAUDE_CONFIG_DIR"); root != "" {
		return root
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".claude")
}

// isSessionID gates a registry-reported id before it travels: it is whatever the
// agent wrote there, and it ends up in a glob pattern naming a transcript file on
// the machine that reads it. Only a short bare token — alphanumerics, '-' and
// '_' — can do that safely.
func isSessionID(s string) bool {
	if s == "" || len(s) > maxSessionIDLen {
		return false
	}
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
		default:
			return false
		}
	}
	return true
}
