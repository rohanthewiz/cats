package workspace

import (
	"fmt"
	"maps"
	"path"
	"strings"
)

// Settings are a workspace's user-chosen preferences: knobs that change how
// cats treats the project behind the workspace, as opposed to the workspace's
// own state (its name, lock, flag, sleep). The zero value is "every setting at
// its default", and that is what every workspace created before settings
// existed restores to.
//
// One struct rather than more loose fields on Workspace because the settings
// travel as a group — one dialog edits them, one command patches them, one
// snapshot key holds them — and a new setting should cost one field here, not
// a field plus a setter plus a snapshot line plus a restore line.
//
// Each field's zero value must mean "the default", so that an unset setting
// never has to be told apart from one set to the default. That is also what
// lets the snapshot omit the whole block for an untouched workspace.
type Settings struct {
	// DevBranch is the project's development (trunk) branch: the branch the
	// sidebar's sync dot compares against its remote. "" = automatic, which
	// is main, or master where that is still the name (see gitsync.Resolve).
	//
	// Set it for a project whose shared branch is called something else —
	// develop, trunk, a release line — where the automatic guess would compare
	// the wrong branch, or find none and leave the dot uncoloured.
	DevBranch string `json:"dev_branch,omitempty"`

	// SyncRemote is the remote the sync dot compares the development branch
	// with. "" = automatic: the branch's own configured remote
	// (branch.<name>.remote), else origin (see gitsync.ResolveAgainst).
	//
	// Set it for a fork, where the remote worth watching is upstream — the
	// project everyone else pushes to — while the branch itself tracks the
	// fork on origin, so the automatic choice answers "have I pushed to my
	// fork?" instead of "has the project moved on without me?".
	SyncRemote string `json:"sync_remote,omitempty"`

	// IdleAgents is what workspace.clean and workspace.sleep do with an idle
	// agent when the caller names no mode: "" = leave it running (the
	// built-in default), IdleAgentsPark = park it for wake to resume.
	//
	// "command" (type a line into each idle agent) is deliberately not a
	// choice here: it needs the line to type, and a stored default that
	// quietly typed "/exit" into every agent on a casual clean would be the
	// most surprising thing a setting could do.
	IdleAgents string `json:"idle_agents,omitempty"`

	// StartDir is where new tabs open, instead of beside the neighbouring
	// tab's live directory. "" = that inheritance, unchanged. A relative path
	// is resolved against the workspace's folder (IdentityCwd), which is the
	// form that survives being copied to a worktree of the same project; an
	// absolute one is taken as is. It is a path on the workspace's own host
	// and is only applied to panes that run there.
	StartDir string `json:"start_dir,omitempty"`

	// Env is extra environment for every pane spawned in the workspace from
	// now on — tabs, splits, the shell a wake starts. Values are literal (no
	// $VAR expansion: nothing between here and exec runs a shell), and cats's
	// own per-pane variables (CATS_*) are refused rather than overridden, so
	// a setting can never make a shell look like a plugin pane or point its
	// tooling at the wrong socket. nil = none.
	//
	// Stored in the session file and shown in the dialog, so it is a place
	// for NODE_ENV and AWS_PROFILE, not for secrets.
	Env map[string]string `json:"env,omitempty"`
}

// IdleAgentsPark is the one non-default value of Settings.IdleAgents. It is
// spelled like workspace.clean's own "park" mode because it IS that mode,
// chosen ahead of time.
const IdleAgentsPark = "park"

// IsZero reports whether every setting is at its default. It is what
// encoding/json's omitzero consults, so an untouched workspace snapshots
// byte-identically to one written before settings existed.
func (s Settings) IsZero() bool { return s.Equal(Settings{}) }

// Equal reports whether two settings values say the same thing. It exists
// because Env is a map, which takes == away from the struct; a nil Env and an
// empty one are equal, since both mean "no extra environment".
//
// Every field must be listed here. TestSettingsEqualCoversEveryField fails
// for a new field that is not, because a field Equal ignores is a change
// workspace.settings would treat as a no-op and never save.
func (s Settings) Equal(o Settings) bool {
	return s.DevBranch == o.DevBranch &&
		s.SyncRemote == o.SyncRemote &&
		s.IdleAgents == o.IdleAgents &&
		s.StartDir == o.StartDir &&
		maps.Equal(s.Env, o.Env)
}

// Clone returns a copy that shares no memory with s. Settings move between
// workspaces (a worktree inherits its source's) and between the model and a
// snapshot, and a map shared across two of those is an edit to one silently
// appearing in the other.
func (s Settings) Clone() Settings {
	s.Env = maps.Clone(s.Env) // nil stays nil
	return s
}

// SetSettings replaces the workspace's settings wholesale. Validation is the
// caller's (the Normalize* functions below), since the session is the layer
// that turns a command's patch into a full Settings value and refuses a bad
// one.
func (w *Workspace) SetSettings(s Settings) {
	w.Settings = s.Clone()
}

// StartDir is the directory a new tab in this workspace opens in, as the
// workspace's host would spell it: Settings.StartDir resolved against the
// workspace's folder. "" when no start directory is set, and when a relative
// one has no folder to be relative to — "" being the caller's cue to fall
// back to its own rule.
//
// path rather than filepath: the result is handed to a cathost that may be on
// another machine, and every host cats runs on spells paths with slashes.
func (w *Workspace) StartDir() string {
	dir := w.Settings.StartDir
	switch {
	case dir == "":
		return ""
	case path.IsAbs(dir):
		return dir
	case w.IdentityCwd == "":
		return ""
	}
	return path.Join(w.IdentityCwd, dir)
}

// ForCheckout is the settings a workspace opened on another checkout of the
// same repository inherits (worktree.create), given the folder of the
// workspace they come from.
//
// Everything carries over as is — same refs, same remotes, same project —
// except an absolute start directory inside the source folder, which is
// rebased onto the new checkout by turning it relative. Copied verbatim it
// would open every new tab of the worktree in the ORIGINAL checkout, which
// looks right (same file names) and is the wrong tree. An absolute path
// outside the source folder is something the user pointed at on purpose (a
// shared scratch directory) and is kept.
func (s Settings) ForCheckout(srcDir string) Settings {
	s = s.Clone()
	if srcDir == "" || !path.IsAbs(s.StartDir) {
		return s
	}
	src := path.Clean(srcDir)
	switch {
	case s.StartDir == src:
		s.StartDir = "" // the folder itself is the default
	case strings.HasPrefix(s.StartDir, src+"/"):
		s.StartDir = strings.TrimPrefix(s.StartDir, src+"/")
	}
	return s
}

// maxBranchLen bounds a configured branch name. Git itself has no hard limit,
// but a ref is a file path on most backends, and a name longer than a path
// component is a paste accident rather than a branch.
const maxBranchLen = 255

// NormalizeDevBranch trims a user-supplied branch name and checks it against
// git's ref-name rules, returning the cleaned name ("" stays "", meaning
// automatic).
//
// The rules are those of `git check-ref-format --branch`, re-stated here
// rather than forked out to: the check runs on the command path, inside the
// loop goroutine, and a subprocess there would stall every window for the
// length of a fork. They matter for more than tidiness — the name is spliced
// into "refs/heads/<name>" for for-each-ref and ls-remote, and a name that git
// would refuse as a branch could otherwise be read as a pattern or an option
// by one of those commands.
//
// A leading "refs/heads/" is accepted and stripped, since it is the form a
// user copying from `git for-each-ref` output would paste.
func NormalizeDevBranch(name string) (string, error) {
	name = strings.TrimSpace(name)
	name = strings.TrimPrefix(name, "refs/heads/")
	if name == "" {
		return "", nil
	}
	if why := refNameProblem(name); why != "" {
		return "", fmt.Errorf("invalid branch name %q: %s", name, why)
	}
	return name, nil
}

// NormalizeSyncRemote trims a user-supplied remote name and checks it,
// returning the cleaned name ("" stays "", meaning automatic).
//
// Git's own test for a remote name (valid_remote_name) is that it makes a
// valid ref under refs/remotes/, so the branch rules apply unchanged —
// including the leading '-' refusal, which matters for the same reason: the
// name is handed to `git ls-remote`. A URL is refused by the same rules (':'
// is not allowed), which is intended: the setting names one of the
// checkout's remotes, and a URL typed here would make the dot poll a server
// nothing in the repository is configured to talk to.
func NormalizeSyncRemote(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", nil
	}
	if why := refNameProblem(name); why != "" {
		return "", fmt.Errorf("invalid remote name %q: %s", name, why)
	}
	return name, nil
}

// refNameProblem applies git's ref-name rules to one name and says what is
// wrong with it, "" when nothing is. Shared by the branch and the remote
// setting, which git checks by the same rules because both end up as a path
// component under refs/.
func refNameProblem(name string) string {
	if len(name) > maxBranchLen {
		return fmt.Sprintf("longer than %d bytes", maxBranchLen)
	}
	// Character rules first: a single bad byte is the most common mistake (a
	// space in a pasted name) and the clearest message.
	for _, r := range name {
		switch {
		case r < 0x20 || r == 0x7f:
			return "contains a control character"
		case r == ' ':
			return "contains a space"
		case strings.ContainsRune(`~^:?*[\`, r):
			return fmt.Sprintf("contains %q", r)
		}
	}
	// Structural rules, in the order git documents them.
	switch {
	case strings.HasPrefix(name, "-"):
		// The one with teeth: a leading dash is how an option is spelled.
		return "starts with '-'"
	case name == "@":
		return "is '@'"
	case strings.Contains(name, ".."):
		return "contains '..'"
	case strings.Contains(name, "@{"):
		return "contains '@{'"
	case strings.Contains(name, "//"):
		return "contains '//'"
	case strings.HasPrefix(name, "/"), strings.HasSuffix(name, "/"):
		return "starts or ends with '/'"
	case strings.HasSuffix(name, "."):
		return "ends with '.'"
	}
	// Per-component rules: each slash-separated part is a path component of
	// the ref file, so git forbids the forms a filesystem would treat
	// specially.
	for part := range strings.SplitSeq(name, "/") {
		if strings.HasPrefix(part, ".") {
			return "has a component starting with '.'"
		}
		if strings.HasSuffix(part, ".lock") {
			return "has a component ending in '.lock'"
		}
	}
	return ""
}

// NormalizeIdleAgents maps a user-supplied idle-agents default onto its
// stored form: "leave" and "" both become "" (the built-in default, so a
// workspace set back to "leave" is byte-identical to one never touched), and
// "park" stays "park". Case and surrounding space are forgiven; anything else,
// "command" included, is refused — see Settings.IdleAgents for why that one
// is not a default.
func NormalizeIdleAgents(mode string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "", "leave":
		return "", nil
	case IdleAgentsPark:
		return IdleAgentsPark, nil
	case "command":
		return "", fmt.Errorf("idle agents %q cannot be a default (it needs the text to type each time); want leave or park", mode)
	}
	return "", fmt.Errorf("invalid idle agents %q: want leave or park", mode)
}

// maxStartDirLen bounds a start directory at PATH_MAX, the longest path a
// spawn could chdir into anyway.
const maxStartDirLen = 4096

// NormalizeStartDir trims and cleans a user-supplied start directory ("" stays
// "", meaning "inherit the neighbouring tab's directory").
//
// Only the SHAPE is checked, not whether the directory exists. The path names
// a directory on the workspace's host, which may be another machine, and the
// check runs on the loop goroutine where nothing may wait on one; a path that
// turns out not to be there is handled where the shell is spawned — cathost
// starts it in the home directory and says so in the pane.
//
// "~" is refused rather than stored: nothing between here and the spawn
// expands it (a cathost receives a literal path), and on a remote host it
// would mean a different home anyway. "." cleans to "", since the workspace's
// own folder is what an unset start directory already falls back to.
func NormalizeStartDir(dir string) (string, error) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return "", nil
	}
	bad := func(why string) (string, error) {
		return "", fmt.Errorf("invalid start directory %q: %s", dir, why)
	}
	if len(dir) > maxStartDirLen {
		return bad(fmt.Sprintf("longer than %d bytes", maxStartDirLen))
	}
	for _, r := range dir {
		if r < 0x20 || r == 0x7f {
			return bad("contains a control character")
		}
	}
	if strings.HasPrefix(dir, "~") {
		return bad("'~' is not expanded; give an absolute path, or one relative to the workspace folder")
	}
	dir = path.Clean(dir)
	if dir == "." {
		return "", nil
	}
	return dir, nil
}

// Bounds on Settings.Env. They are not about what an OS allows (far more) but
// about what a dialog row and a layout broadcast should carry: a few dozen
// short variables is the use; past that it is a paste accident, and every
// window is sent the whole map on every layout change.
const (
	maxEnvVars     = 64
	maxEnvValueLen = 4096
)

// reservedEnvPrefix marks the variables cats sets on every pane itself
// (CATS_PANE_ID, CATS_CONTROL_SOCKET, …) and the ones a plugin launch is
// recognised by (CATS_PLUGIN_ID). See Settings.Env for why they are refused.
const reservedEnvPrefix = "CATS_"

// ReservedEnvName reports whether k is one of cats's own variables, which a
// workspace's env may not set. Exported for the spawn side, which skips such a
// name even though NormalizeEnv never lets one in: a session file is plain
// JSON, and a hand-edited one is the other way a value reaches the model.
func ReservedEnvName(k string) bool { return strings.HasPrefix(k, reservedEnvPrefix) }

// NormalizeEnv checks a user-supplied environment and returns a copy of it
// (nil for an empty one, so "no variables" has one spelling and Equal and the
// snapshot never see an empty-but-present map).
//
// Names must be portable shell identifiers — [A-Za-z_][A-Za-z0-9_]* — since a
// name a shell cannot reference is a variable nobody can use, and '=' in a
// name would split differently on the way into the environment. Values may
// hold anything but NUL and line breaks: NUL cannot cross exec, and the
// dialog edits the map one KEY=VALUE per line, which a value with a newline in
// it would not survive.
func NormalizeEnv(env map[string]string) (map[string]string, error) {
	if len(env) == 0 {
		return nil, nil
	}
	if len(env) > maxEnvVars {
		return nil, fmt.Errorf("too many env variables (%d, at most %d)", len(env), maxEnvVars)
	}
	out := make(map[string]string, len(env))
	for k, v := range env {
		if !isEnvName(k) {
			return nil, fmt.Errorf("invalid env name %q: want letters, digits and '_', not starting with a digit", k)
		}
		if ReservedEnvName(k) {
			return nil, fmt.Errorf("env %s: %s variables are set by cats itself", k, reservedEnvPrefix)
		}
		if len(v) > maxEnvValueLen {
			return nil, fmt.Errorf("env %s: value longer than %d bytes", k, maxEnvValueLen)
		}
		if strings.ContainsAny(v, "\x00\n\r") {
			return nil, fmt.Errorf("env %s: value contains a NUL or a line break", k)
		}
		out[k] = v
	}
	return out, nil
}

// isEnvName reports whether k is a portable environment variable name.
func isEnvName(k string) bool {
	if k == "" {
		return false
	}
	for i, r := range k {
		switch {
		case r == '_', r >= 'A' && r <= 'Z', r >= 'a' && r <= 'z':
		case r >= '0' && r <= '9' && i > 0:
		default:
			return false
		}
	}
	return true
}
