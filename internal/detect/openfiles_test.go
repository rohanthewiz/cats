//go:build darwin || linux

package detect

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// ProcessOpenFiles is read off this test's own process: a file it holds open
// must be listed, under the path the kernel resolved (t.TempDir is under the
// /var → /private/var symlink on macOS, hence EvalSymlinks).
func TestProcessOpenFilesListsAHeldFile(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "held.txt")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	if got := ProcessOpenFiles(os.Getpid()); !slices.Contains(got, path) {
		t.Fatalf("open files do not include %s: %v", path, got)
	}
	if got := ProcessOpenFiles(0); got != nil {
		t.Errorf("pid 0: %v, want nil", got)
	}
}

// End to end through AgentSessionID: a process holding an agy presence lock
// open is traced to that conversation, and stops being traced once it lets go.
// The process here is the test itself, standing in for agy.
func TestAgentSessionIDTracesAgyByHeldLock(t *testing.T) {
	const id = "2517e008-c78f-489a-aab8-74025cbac251"
	presence := filepath.Join(t.TempDir(), ".gemini", "antigravity-cli", "presence")
	if err := os.MkdirAll(presence, 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(presence, id+".lock"))
	if err != nil {
		t.Fatal(err)
	}

	if got := AgentSessionID("agy", []int{os.Getpid()}); got != id {
		f.Close()
		t.Fatalf("held lock: session = %q, want %q", got, id)
	}
	f.Close()
	if got := AgentSessionID("agy", []int{os.Getpid()}); got != "" {
		t.Fatalf("released lock: session = %q, want empty", got)
	}
}
