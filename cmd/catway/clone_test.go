//go:build ghostty

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/rohanthewiz/cats/internal/app"
)

// workspace.create with a repo: the workspace appears only after the clone has
// landed, rooted in the checkout and carrying the requested name — and a clone
// that fails leaves the session exactly as it was.
func TestWorkspaceClone(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_SYSTEM", os.DevNull)
	root := t.TempDir()
	src := filepath.Join(root, "src")
	for _, args := range [][]string{
		{"init", "-q", src},
		{"-C", src, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "--allow-empty", "-m", "init"},
	} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}

	o, err := newOrch("", root)
	if err != nil {
		t.Fatalf("newOrch: %v", err)
	}
	go o.run()
	run := func(c app.WorkspaceClone) *syncedResponder {
		t.Helper()
		r := &syncedResponder{done: make(chan struct{})}
		syncPost(o, func() { o.StartWorkspaceClone(r, c) })
		select {
		case <-r.done:
		case <-time.After(30 * time.Second):
			t.Fatal("clone never resolved")
		}
		return r
	}
	count := func() (n int) {
		syncPost(o, func() { n = len(o.session.Workspaces()) })
		return n
	}
	before := count()

	dest := filepath.Join(root, "work", "thing")
	r := run(app.WorkspaceClone{URL: src, Dest: dest, Name: "the thing"})
	if !r.ok {
		t.Fatalf("clone failed: %s", r.errMsg)
	}
	id := r.data.(app.WorkspaceCreateResult).ID
	var name, cwd string
	syncPost(o, func() {
		for _, ws := range o.session.Workspaces() {
			if ws.ID == id {
				name, cwd = ws.CustomName, ws.IdentityCwd
			}
		}
	})
	if cwd != dest || name != "the thing" {
		t.Fatalf("workspace %s: cwd=%q name=%q, want %q / %q", id, cwd, name, dest, "the thing")
	}
	if _, err := os.Stat(filepath.Join(dest, ".git")); err != nil {
		t.Fatalf("no checkout at %s: %v", dest, err)
	}

	if r.data.(app.WorkspaceCreateResult).Reused {
		t.Fatal("a fresh clone reported Reused")
	}

	// Asking again for the checkout that now exists opens it as it is: the
	// project is already where the clone would land, so a second workspace
	// opens on it, says Reused, and nothing in the checkout is touched.
	marker := filepath.Join(dest, "local-edit")
	if err := os.WriteFile(marker, []byte("keep me\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r = run(app.WorkspaceClone{URL: src, Dest: dest})
	if !r.ok {
		t.Fatalf("existing checkout of the same repo: fail=%v err=%q", r.fail, r.errMsg)
	}
	res := r.data.(app.WorkspaceCreateResult)
	if !res.Reused {
		t.Fatal("existing checkout opened without Reused")
	}
	syncPost(o, func() {
		cwd = ""
		for _, ws := range o.session.Workspaces() {
			if ws.ID == res.ID {
				cwd = ws.IdentityCwd
			}
		}
	})
	if cwd != dest {
		t.Fatalf("reused workspace %s: cwd=%q, want %q", res.ID, cwd, dest)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("reusing the checkout disturbed it: %v", err)
	}
	if got := count(); got != before+2 {
		t.Fatalf("workspaces = %d, want %d", got, before+2)
	}

	// A destination that exists but is not a checkout of this repository still
	// fails, and opens nothing.
	other := filepath.Join(root, "work", "other")
	if err := os.MkdirAll(other, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(other, "README"), []byte("not a clone\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r = run(app.WorkspaceClone{URL: src, Dest: other})
	if !r.fail || r.errMsg != "already exists: "+other {
		t.Fatalf("clone onto an unrelated folder: fail=%v err=%q", r.fail, r.errMsg)
	}
	if got := count(); got != before+2 {
		t.Fatalf("workspaces = %d, want %d: a failed clone must not open one", got, before+2)
	}
}
