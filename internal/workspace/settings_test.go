package workspace

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestNormalizeDevBranch(t *testing.T) {
	ok := map[string]string{
		"":                   "", // automatic
		"   ":                "",
		"develop":            "develop",
		"  develop\t":        "develop",
		"refs/heads/develop": "develop", // pasted from for-each-ref
		"release/2.0":        "release/2.0",
		"feature/x-y_z":      "feature/x-y_z",
		"main":               "main", // explicit main is allowed: it drops the master fallback
		"v1.2":               "v1.2",
		"user@host":          "user@host", // '@' alone is fine; only "@" and "@{" are not
		"ünïcode":            "ünïcode",
		"a.b/c.d":            "a.b/c.d",
		"refs/heads/refs/x":  "refs/x", // one prefix stripped, not all
		"trailing-dash-":     "trailing-dash-",
	}
	for in, want := range ok {
		got, err := NormalizeDevBranch(in)
		if err != nil || got != want {
			t.Errorf("NormalizeDevBranch(%q) = %q, %v; want %q", in, got, err, want)
		}
	}

	bad := []string{
		"-x", "--upload-pack=evil", // option-shaped
		"has space", "tab\there", "nul\x00", "del\x7f",
		"a~b", "a^b", "a:b", "a?b", "a*b", "a[b", `a\b`,
		"@", "a..b", "a@{1}", "a//b", "/a", "a/", "a.",
		".hidden", "a/.hidden", "x.lock", "a/x.lock/b",
		strings.Repeat("x", maxBranchLen+1),
	}
	for _, in := range bad {
		if got, err := NormalizeDevBranch(in); err == nil {
			t.Errorf("NormalizeDevBranch(%q) = %q, want an error", in, got)
		}
	}
}

// Settings survive the snapshot, and an untouched workspace writes no
// "settings" key at all — so every session file from before settings existed
// restores, and re-saves, byte-identically.
func TestSnapshotSettings(t *testing.T) {
	if b, err := json.Marshal(Snapshot{ID: "w1"}); err != nil || strings.Contains(string(b), "settings") {
		t.Fatalf("default settings serialised as %s (%v), want no settings key", b, err)
	}

	snap := Snapshot{ID: "w1", Settings: Settings{DevBranch: "develop"}}
	b, err := json.Marshal(snap)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"settings":{"dev_branch":"develop"}`) {
		t.Fatalf("snapshot JSON = %s, want the dev branch under settings", b)
	}
	var back Snapshot
	if err := json.Unmarshal(b, &back); err != nil || back.Settings.DevBranch != "develop" {
		t.Fatalf("round trip: %+v (%v)", back.Settings, err)
	}
}

// The remote name runs on the branch rules (git's valid_remote_name is a ref
// check under refs/remotes/), so only the shapes that matter for a remote are
// re-checked here: what a user would type, and what must never reach
// ls-remote.
func TestNormalizeSyncRemote(t *testing.T) {
	ok := map[string]string{
		"":            "",
		"  ":          "",
		"upstream":    "upstream",
		" origin\t":   "origin",
		"team/mirror": "team/mirror",
	}
	for in, want := range ok {
		if got, err := NormalizeSyncRemote(in); err != nil || got != want {
			t.Errorf("NormalizeSyncRemote(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{
		"-x", "--upload-pack=evil", // option-shaped
		"https://github.com/o/r.git", "git@github.com:o/r.git", // URLs are not remote names
		"has space", "a..b", ".hidden",
	} {
		if got, err := NormalizeSyncRemote(in); err == nil {
			t.Errorf("NormalizeSyncRemote(%q) = %q, want an error", in, got)
		} else if !strings.Contains(err.Error(), "invalid remote name") {
			t.Errorf("NormalizeSyncRemote(%q) error = %q, want it to say remote", in, err)
		}
	}
}

func TestNormalizeIdleAgents(t *testing.T) {
	ok := map[string]string{
		"":        "",
		"leave":   "", // the default's stored form is the zero value
		" Leave ": "",
		"park":    IdleAgentsPark,
		"PARK":    IdleAgentsPark,
	}
	for in, want := range ok {
		if got, err := NormalizeIdleAgents(in); err != nil || got != want {
			t.Errorf("NormalizeIdleAgents(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"command", "run", "parked", "kill"} {
		if got, err := NormalizeIdleAgents(in); err == nil {
			t.Errorf("NormalizeIdleAgents(%q) = %q, want an error", in, got)
		}
	}
}

func TestNormalizeStartDir(t *testing.T) {
	ok := map[string]string{
		"":                "",
		"  ":              "",
		".":               "", // the workspace folder is already the fallback
		"./":              "",
		"web":             "web",
		" web/ ":          "web",
		"./cmd/../web":    "web",
		"../shared":       "../shared", // relative may climb out on purpose
		"/srv/app":        "/srv/app",
		"/srv//app/":      "/srv/app",
		"/":               "/",
		"dir with spaces": "dir with spaces",
	}
	for in, want := range ok {
		if got, err := NormalizeStartDir(in); err != nil || got != want {
			t.Errorf("NormalizeStartDir(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"~", "~/projs", "~bob/x", "a\x00b", "line\nbreak", "/" + strings.Repeat("x", maxStartDirLen)} {
		if got, err := NormalizeStartDir(in); err == nil {
			t.Errorf("NormalizeStartDir(%q) = %q, want an error", in, got)
		}
	}
}

func TestNormalizeEnv(t *testing.T) {
	if got, err := NormalizeEnv(nil); got != nil || err != nil {
		t.Fatalf("NormalizeEnv(nil) = %v, %v; want nil, nil", got, err)
	}
	// An empty map has the same one spelling as none, so Equal and the
	// snapshot never meet an empty-but-present map.
	if got, err := NormalizeEnv(map[string]string{}); got != nil || err != nil {
		t.Fatalf("NormalizeEnv({}) = %v, %v; want nil, nil", got, err)
	}

	in := map[string]string{"NODE_ENV": "development", "_x1": "", "PATH_EXTRA": "a b=c\t$HOME"}
	got, err := NormalizeEnv(in)
	if err != nil || !reflect.DeepEqual(got, in) {
		t.Fatalf("NormalizeEnv(%v) = %v, %v", in, got, err)
	}
	got["NODE_ENV"] = "changed"
	if in["NODE_ENV"] != "development" {
		t.Fatal("NormalizeEnv returned the caller's map, not a copy")
	}

	for name, env := range map[string]map[string]string{
		"empty name":       {"": "x"},
		"leading digit":    {"1X": "x"},
		"dash":             {"A-B": "x"},
		"equals in name":   {"A=B": "x"},
		"space in name":    {"A B": "x"},
		"reserved prefix":  {"CATS_PLUGIN_ID": "evil"},
		"reserved socket":  {"CATS_CONTROL_SOCKET": "/tmp/x"},
		"newline in value": {"A": "1\n2"},
		"cr in value":      {"A": "1\r2"},
		"nul in value":     {"A": "1\x002"},
		"value too long":   {"A": strings.Repeat("x", maxEnvValueLen+1)},
	} {
		if got, err := NormalizeEnv(env); err == nil {
			t.Errorf("%s: NormalizeEnv(%q) = %v, want an error", name, env, got)
		}
	}
	many := map[string]string{}
	for i := range maxEnvVars + 1 {
		many["V"+strings.Repeat("x", i)] = "1"
	}
	if _, err := NormalizeEnv(many); err == nil {
		t.Errorf("NormalizeEnv with %d variables: want an error", len(many))
	}
}

// Equal must look at every field: one it skips is a change workspace.settings
// would treat as a no-op, so the save never happens and the dialog's edit is
// silently dropped. Each field is set to a non-zero value in turn by
// reflection, so a field added to Settings without a line in Equal fails here
// rather than in front of a user.
func TestSettingsEqualCoversEveryField(t *testing.T) {
	typ := reflect.TypeOf(Settings{})
	for i := range typ.NumField() {
		var s Settings
		f := reflect.ValueOf(&s).Elem().Field(i)
		switch f.Kind() {
		case reflect.String:
			f.SetString("x")
		case reflect.Map:
			f.Set(reflect.MakeMap(f.Type()))
			f.SetMapIndex(reflect.ValueOf("K"), reflect.ValueOf("v"))
		default:
			t.Fatalf("field %s has kind %s: teach this test (and Equal) about it", typ.Field(i).Name, f.Kind())
		}
		if s.Equal(Settings{}) {
			t.Errorf("Equal ignores %s", typ.Field(i).Name)
		}
		if s.IsZero() {
			t.Errorf("IsZero ignores %s", typ.Field(i).Name)
		}
	}
	// nil and empty Env both mean "none".
	if !(Settings{Env: map[string]string{}}).Equal(Settings{}) {
		t.Error("an empty Env should equal a nil one")
	}
}

func TestSettingsClone(t *testing.T) {
	a := Settings{DevBranch: "develop", Env: map[string]string{"A": "1"}}
	b := a.Clone()
	b.Env["A"] = "2"
	if a.Env["A"] != "1" {
		t.Fatal("Clone shares its Env map with the original")
	}
	var ws Workspace
	ws.SetSettings(a)
	a.Env["A"] = "3"
	if ws.Settings.Env["A"] != "1" {
		t.Fatal("SetSettings kept a reference to the caller's Env map")
	}
}

func TestWorkspaceStartDir(t *testing.T) {
	for _, tc := range []struct{ identity, start, want string }{
		{"/repo", "", ""},                 // unset: the caller's own rule
		{"/repo", "web", "/repo/web"},     // relative to the folder
		{"/repo", "../shared", "/shared"}, // may climb out of it
		{"/repo", "/srv/app", "/srv/app"}, // absolute as is
		{"", "web", ""},                   // nothing to be relative to
		{"", "/srv/app", "/srv/app"},      // absolute needs no folder
	} {
		ws := Workspace{IdentityCwd: tc.identity, Settings: Settings{StartDir: tc.start}}
		if got := ws.StartDir(); got != tc.want {
			t.Errorf("StartDir(identity %q, start %q) = %q, want %q", tc.identity, tc.start, got, tc.want)
		}
	}
}

// A worktree inherits its source's settings, with an absolute start directory
// inside the source checkout rebased onto the new one — copied verbatim, every
// new tab of the worktree would open in the ORIGINAL tree.
func TestSettingsForCheckout(t *testing.T) {
	for _, tc := range []struct{ src, start, want string }{
		{"/repo", "/repo/web", "web"},               // inside: made relative
		{"/repo/", "/repo/a/b", "a/b"},              // a trailing slash on the source is cleaned
		{"/repo", "/repo", ""},                      // the folder itself is the default
		{"/repo", "/repository/x", "/repository/x"}, // a name prefix is not containment
		{"/repo", "/srv/shared", "/srv/shared"},     // outside: kept on purpose
		{"/repo", "web", "web"},                     // relative already carries over
		{"", "/repo/web", "/repo/web"},              // no source folder: nothing to rebase against
	} {
		in := Settings{DevBranch: "develop", StartDir: tc.start, Env: map[string]string{"A": "1"}}
		got := in.ForCheckout(tc.src)
		if got.StartDir != tc.want || got.DevBranch != "develop" || got.Env["A"] != "1" {
			t.Errorf("ForCheckout(%q) of start %q = %+v, want start %q and the rest kept", tc.src, tc.start, got, tc.want)
		}
		got.Env["A"] = "changed"
		if in.Env["A"] != "1" {
			t.Fatal("ForCheckout shares its Env map with the source")
		}
	}
}
