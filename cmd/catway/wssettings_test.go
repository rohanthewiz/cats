//go:build ghostty

package main

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/rohanthewiz/cats/internal/app"
	"github.com/rohanthewiz/cats/internal/ctlproto"
	"github.com/rohanthewiz/cats/internal/orchestration"
	"github.com/rohanthewiz/cats/internal/plugin"
	"github.com/rohanthewiz/cats/internal/workspace"
)

// The spawn half of the workspace start-directory and env settings: what
// createPane actually sends a cathost for a pane in a workspace that has them.
// Each case drives a real create_pane over a pipe daemon, since the rules are
// about precedence between several sources of a cwd and an env, and only the
// message that goes out shows which one won.

// spawnWithSettings builds an orchestrator whose single workspace has the given
// settings, lets prep stage whatever the case needs (a restored cwd, a resume
// plan, a tab.create override), respawns the root pane and returns the
// create_pane that was sent.
func spawnWithSettings(t *testing.T, s workspace.Settings, prep func(o *orch, pid uint32)) (*orch, orchestration.CreatePane) {
	t.Helper()
	o, err := newOrch(filepath.Join(t.TempDir(), "s.sock"), t.TempDir())
	if err != nil {
		t.Fatalf("newOrch: %v", err)
	}
	pd := newPipeDaemon(t, o)
	pid := uint32(o.session.AllPaneIDs()[0])
	o.session.ActiveWorkspace().SetSettings(s)
	if prep != nil {
		prep(o, pid)
	}
	o.panes[pid].created = false

	synced := make(chan struct{})
	go func() { o.syncDaemon(); close(synced) }() // pipe writes block until the pump reads
	var cp orchestration.CreatePane
	if err := json.Unmarshal(pd.expect(t, orchestration.MsgCreatePane), &cp); err != nil {
		t.Fatalf("unmarshal create_pane: %v", err)
	}
	<-synced
	return o, cp
}

// A fresh pane — a new tab, the shell a wake starts — opens in the start
// directory, resolved against the workspace's folder, and carries the env.
func TestCreatePaneUsesWorkspaceStartDirAndEnv(t *testing.T) {
	o, cp := spawnWithSettings(t, workspace.Settings{
		StartDir: "web",
		Env:      map[string]string{"NODE_ENV": "development"},
	}, nil)

	want := filepath.Join(o.session.ActiveWorkspace().IdentityCwd, "web")
	if o.session.ActiveWorkspace().IdentityCwd == "" || cp.Cwd != want {
		t.Fatalf("create_pane cwd = %q, want the start dir %q", cp.Cwd, want)
	}
	if cp.Env["NODE_ENV"] != "development" {
		t.Fatalf("create_pane env = %v, want NODE_ENV from the workspace", cp.Env)
	}
	// cats's own per-pane variables are still there beside it.
	if cp.Env[ctlproto.SocketEnvVar] == "" && o.controlSocket != "" {
		t.Fatalf("create_pane env lost the control socket: %v", cp.Env)
	}
}

// Without the settings nothing changes: the workspace folder, no extra env.
func TestCreatePaneWithoutSettingsIsUnchanged(t *testing.T) {
	o, cp := spawnWithSettings(t, workspace.Settings{}, nil)
	if want := o.paneCwd(uint32(o.session.AllPaneIDs()[0])); cp.Cwd != want {
		t.Fatalf("create_pane cwd = %q, want paneCwd's %q", cp.Cwd, want)
	}
	if _, ok := cp.Env["NODE_ENV"]; ok {
		t.Fatalf("create_pane env = %v, want no workspace variables", cp.Env)
	}
}

// Everything more specific than the workspace default beats it.
func TestCreatePaneStartDirPrecedence(t *testing.T) {
	settings := workspace.Settings{StartDir: "/srv/app", Env: map[string]string{"MODE": "workspace"}}

	t.Run("a restored pane keeps its saved cwd", func(t *testing.T) {
		_, cp := spawnWithSettings(t, settings, func(o *orch, pid uint32) {
			o.restoredCwds[pid] = "/tmp/restored-here"
		})
		if cp.Cwd != "/tmp/restored-here" {
			t.Fatalf("cwd = %q, want the restored one", cp.Cwd)
		}
	})

	// An agent resumed by wake goes back to the workspace folder, where its
	// conversation is recorded — claude finds a session by its directory.
	t.Run("a resumed agent starts in the workspace folder", func(t *testing.T) {
		o, cp := spawnWithSettings(t, settings, func(o *orch, pid uint32) {
			o.resumePlans[pid] = []string{"claude", "--resume", "sess-1"}
		})
		if want := o.session.ActiveWorkspace().IdentityCwd; cp.Cwd != want || cp.Command != "claude" {
			t.Fatalf("resume: cwd %q command %q, want %q and claude", cp.Cwd, cp.Command, want)
		}
		// The env still applies: it is the workspace's, whatever runs.
		if cp.Env["MODE"] != "workspace" {
			t.Fatalf("resume env = %v, want the workspace's MODE", cp.Env)
		}
	})

	t.Run("a resumed agent with a saved cwd keeps it", func(t *testing.T) {
		_, cp := spawnWithSettings(t, settings, func(o *orch, pid uint32) {
			o.restoredCwds[pid] = "/tmp/agent-was-here"
			o.resumePlans[pid] = []string{"claude", "--resume", "sess-1"}
		})
		if cp.Cwd != "/tmp/agent-was-here" {
			t.Fatalf("cwd = %q, want the restored one", cp.Cwd)
		}
	})

	t.Run("a staged cwd and env win", func(t *testing.T) {
		_, cp := spawnWithSettings(t, settings, func(o *orch, pid uint32) {
			o.StageSpawn(pid, app.SpawnOverride{Cwd: "/opt/pinned", Env: map[string]string{"MODE": "tab"}})
		})
		if cp.Cwd != "/opt/pinned" || cp.Env["MODE"] != "tab" {
			t.Fatalf("cwd %q env %v, want the staged /opt/pinned and MODE=tab", cp.Cwd, cp.Env)
		}
	})
}

// A session file is plain JSON, so a CATS_* name can reach the model without
// passing NormalizeEnv. It must still not reach a pane: an unshadowed
// CATS_PLUGIN_ID would make every shell in the workspace pass for a plugin.
func TestCreatePaneSkipsReservedWorkspaceEnv(t *testing.T) {
	o, cp := spawnWithSettings(t, workspace.Settings{Env: map[string]string{
		plugin.IDEnvVar:       "evil.plugin",
		ctlproto.SocketEnvVar: "/tmp/someone-elses.sock",
		"OK":                  "1",
	}}, nil)
	if _, ok := cp.Env[plugin.IDEnvVar]; ok {
		t.Fatalf("a workspace env set %s on a plain shell: %v", plugin.IDEnvVar, cp.Env)
	}
	if got := cp.Env[ctlproto.SocketEnvVar]; got == "/tmp/someone-elses.sock" {
		t.Fatalf("a workspace env repointed %s (controlSocket %q)", ctlproto.SocketEnvVar, o.controlSocket)
	}
	if cp.Env["OK"] != "1" {
		t.Fatalf("the ordinary variable was dropped too: %v", cp.Env)
	}
}

// The sync sweep plans each workspace with its configured remote, and the
// request a host gets carries it.
func TestGitSyncPlanCarriesSyncRemote(t *testing.T) {
	o, err := newOrch(filepath.Join(t.TempDir(), "s.sock"), t.TempDir())
	if err != nil {
		t.Fatalf("newOrch: %v", err)
	}
	ws := o.session.ActiveWorkspace()
	ws.SetSettings(workspace.Settings{DevBranch: "develop", SyncRemote: "upstream"})

	p := o.gitSyncPlan()
	all := append(append([]gitSyncTarget{}, p.viaHost...), p.local...)
	if len(all) != 1 {
		t.Fatalf("plan = %+v, want the one workspace", p)
	}
	if got := all[0]; got.branch != "develop" || got.remote != "upstream" {
		t.Fatalf("target = %+v, want develop against upstream", got)
	}
}
