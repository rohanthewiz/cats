package detect

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"
)

// writeClaudeSession lays down one entry in claude's live-process registry, the
// shape claude itself writes: a flat object keyed on disk by the pid.
func writeClaudeSession(t *testing.T, root string, pid int, body string) {
	t.Helper()
	dir := filepath.Join(root, "sessions")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	path := filepath.Join(dir, strconv.Itoa(pid)+".json")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
}

// The registry turns a pid into the conversation that process is in — the answer
// two panes running claude in one directory cannot get any other way without an
// installed hook.
func TestAgentSessionIDReadsClaudeRegistry(t *testing.T) {
	root := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", root)
	writeClaudeSession(t, root, 4242, `{"pid":4242,"sessionId":"ef004484-48d7-4967-ae7f-7b1819f5f290",`+
		`"cwd":"/Users/x/proj","status":"busy"}`)

	if got := AgentSessionID("claude", []int{4242}); got != "ef004484-48d7-4967-ae7f-7b1819f5f290" {
		t.Fatalf("session = %q, want the registry's id", got)
	}
	// A pid with no entry, and a pid that is not one, are both "no answer".
	if got := AgentSessionID("claude", []int{4243}); got != "" {
		t.Fatalf("missing entry: session = %q, want empty", got)
	}
	if got := AgentSessionID("claude", []int{0}); got != "" {
		t.Fatalf("no pid: session = %q, want empty", got)
	}
	if got := AgentSessionID("claude", nil); got != "" {
		t.Fatalf("no pids at all: session = %q, want empty", got)
	}
	// A wrapper carrying the name in front of the process that keeps the state:
	// the pids are tried in order and the first that answers wins.
	if got := AgentSessionID("claude", []int{4241, 4242}); got != "ef004484-48d7-4967-ae7f-7b1819f5f290" {
		t.Fatalf("wrapper first: session = %q, want the child's id", got)
	}
	// An agent that keeps no such registry costs a map lookup and answers nothing.
	if got := AgentSessionID("copilot", []int{4242}); got != "" {
		t.Fatalf("copilot: session = %q, want empty", got)
	}
}

// What is read is refused unless it is usable: an entry whose own pid disagrees
// with the file's is a dead session's leftovers under a reused pid, and an id
// that is not a bare token would travel into the glob that names a transcript.
func TestAgentSessionIDRejectsUnusableEntries(t *testing.T) {
	root := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", root)

	for name, body := range map[string]string{
		"pid mismatch": `{"pid":9999,"sessionId":"sess-a"}`,
		"glob in id":   `{"pid":4242,"sessionId":"sess-*"}`,
		"path in id":   `{"pid":4242,"sessionId":"../../etc/passwd"}`,
		"empty id":     `{"pid":4242,"sessionId":""}`,
		"not json":     `{"pid":4242,`,
	} {
		writeClaudeSession(t, root, 4242, body)
		if got := AgentSessionID("claude", []int{4242}); got != "" {
			t.Fatalf("%s: session = %q, want empty", name, got)
		}
	}
}

// agy keeps no pid-keyed registry; the conversation is named by the presence
// lock the process holds open. The match is on the last two directories, so a
// home reached through a symlink (which the kernel reports resolved) still
// matches, and everything else the process holds open is ignored.
func TestAgySessionFromPresenceLock(t *testing.T) {
	const id = "f8656e8a-e8f9-49e4-8c68-78ef8a69fbe1"
	const other = "64e84da0-1631-4f56-806e-58fa62e731bc"
	lock := func(home, id string) string {
		return filepath.Join(home, ".gemini", "antigravity-cli", "presence", id+".lock")
	}
	cases := []struct {
		name string
		open []string
		want string
	}{
		{"no files", nil, ""},
		{"the lock among other files", []string{
			"/Users/x/.gemini/antigravity-cli/history.jsonl",
			"/Users/x/.gemini/antigravity-cli/brain/" + other,
			lock("/Users/x", id),
			"/Users/x/projs/app/main.go",
		}, id},
		{"a resolved symlinked home", []string{lock("/private/var/home/x", id)}, id},
		{"the same lock on two descriptors", []string{lock("/Users/x", id), lock("/Users/x", id)}, id},
		// The desktop app's tree, and a presence dir under some other parent,
		// are not the CLI's.
		{"desktop app tree", []string{"/Users/x/.gemini/antigravity/presence/" + id + ".lock"}, ""},
		{"wrong parent", []string{"/tmp/presence/" + id + ".lock"}, ""},
		{"not a lock", []string{"/Users/x/.gemini/antigravity-cli/presence/" + id + ".json"}, ""},
		// The id ends up in a path the reader builds; anything but a bare token
		// is refused.
		{"unsafe id", []string{"/Users/x/.gemini/antigravity-cli/presence/a b.lock"}, ""},
		// Two distinct conversations cannot both be the pane's: no answer rather
		// than a guess between them.
		{"two locks", []string{lock("/Users/x", id), lock("/Users/x", other)}, ""},
	}
	for _, tc := range cases {
		got := agySessionFrom(77, tc.open)
		if got.ID != tc.want {
			t.Errorf("%s: id = %q, want %q", tc.name, got.ID, tc.want)
		}
		if tc.want != "" && (got.PID != 77 || !got.StartedAt.IsZero()) {
			t.Errorf("%s: session = %+v, want pid 77 and no start time", tc.name, got)
		}
	}
}
