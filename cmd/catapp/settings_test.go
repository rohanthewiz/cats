//go:build darwin

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rohanthewiz/cats/internal/config"
)

// isolateHome points both the legacy app-data dir and the config dir at temp
// dirs, so no test can touch the real ~/Library or ~/.config.
func isolateHome(t *testing.T) (home string) {
	t.Helper()
	home = t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv(config.EnvVar, "")
	return home
}

// Upgrading must not lose the saved catways: a legacy app.json is imported
// into config.json's app section on first load, and left where it was.
func TestLoadAppConfigImportsLegacyAppJSON(t *testing.T) {
	home := isolateHome(t)
	legacyDir := filepath.Join(home, "Library", "Application Support", "cats")
	os.MkdirAll(legacyDir, 0o700)
	legacy := `{"mode":"remote","remote":{"url":"https://a","label":"a"},"presets":[{"url":"https://a","label":"a"}]}`
	if err := os.WriteFile(filepath.Join(legacyDir, "app.json"), []byte(legacy), 0o600); err != nil {
		t.Fatal(err)
	}

	cfg := loadAppConfig()
	if cfg.Mode != "remote" || len(cfg.Presets) != 1 || cfg.Remote.URL != "https://a" {
		t.Fatalf("legacy settings not imported: %+v", cfg)
	}
	var onDisk appConfig
	found, err := config.ReadSection(config.DefaultPath(), "app", &onDisk)
	if err != nil || !found || onDisk.Mode != "remote" {
		t.Fatalf("import not written to config.json: found=%v err=%v %+v", found, err, onDisk)
	}
	if _, err := os.Stat(filepath.Join(legacyDir, "app.json")); err != nil {
		t.Errorf("app.json should be left in place: %v", err)
	}
}

// The settings screen edits mode and presets only; the connection and the
// window layout already in the file survive a save.
func TestApplyAppSettingsKeepsState(t *testing.T) {
	isolateHome(t)
	start := appConfig{
		Mode:    "local",
		Remote:  remoteTarget{URL: "https://cur"},
		Windows: []savedWindow{{}},
	}
	if err := saveAppConfig(start); err != nil {
		t.Fatal(err)
	}
	msg := applyAppSettings(appSettingsView{
		Mode:    "remote",
		Presets: []remoteTarget{{URL: " https://x ", Label: "x"}, {URL: "https://x", Label: "renamed"}},
	})
	if msg != "" {
		t.Fatal(msg)
	}
	got := loadAppConfig()
	if got.Mode != "remote" || got.Remote.URL != "https://cur" || len(got.Windows) != 1 {
		t.Fatalf("state lost: %+v", got)
	}
	// upsertPreset's identity rule: trimmed, one entry per URL, last label wins.
	if len(got.Presets) != 1 || got.Presets[0].Label != "renamed" {
		t.Fatalf("presets = %+v", got.Presets)
	}

	if msg := applyAppSettings(appSettingsView{Mode: "sideways"}); msg == "" {
		t.Fatal("an unknown mode was accepted")
	}
}

// A settings save keeps certificate pins it did not mention. In remote mode the
// screen is served by the remote catway, which may predate pins and send
// {url, label} only; a pin is dropped by forgetting the catway, not by that.
func TestApplyAppSettingsKeepsPins(t *testing.T) {
	isolateHome(t)
	const pin = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	const repin = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	if err := saveAppConfig(appConfig{Mode: "remote", Presets: []remoteTarget{
		{URL: "https://a", Label: "a", Fingerprint: pin},
		{URL: "https://b", Label: "b", Fingerprint: pin},
		{URL: "https://c", Label: "c", Fingerprint: pin},
	}}); err != nil {
		t.Fatal(err)
	}
	// a: renamed by a page that knows nothing of pins. b: a page that sends a
	// pin of its own. c: forgotten.
	msg := applyAppSettings(appSettingsView{Mode: "remote", Presets: []remoteTarget{
		{URL: "https://a", Label: "home"},
		{URL: "https://b", Label: "b", Fingerprint: repin},
	}})
	if msg != "" {
		t.Fatal(msg)
	}
	got := loadAppConfig().Presets
	if len(got) != 2 {
		t.Fatalf("presets = %+v, want a and b", got)
	}
	if got[0].Label != "home" || got[0].Fingerprint != pin {
		t.Fatalf("a = %+v, want renamed and still pinned", got[0])
	}
	if got[1].Fingerprint != repin {
		t.Fatalf("b = %+v, want the pin the save carried", got[1])
	}
}

// catway's own save must not erase the app section it does not model.
func TestCatwaySaveKeepsAppSection(t *testing.T) {
	isolateHome(t)
	if err := saveAppConfig(appConfig{Mode: "remote"}); err != nil {
		t.Fatal(err)
	}
	if err := config.Save(config.DefaultPath(), config.Default()); err != nil {
		t.Fatal(err)
	}
	if got := loadAppConfig(); got.Mode != "remote" {
		t.Fatalf("app section clobbered by catway's save: %+v", got)
	}
}

// The thin client's own saves (connect, forget, certificate trust) write the
// fields it owns over a fresh read and leave the window layout alone. Its
// in-memory config holds the layout from launch, and saveNow keeps the file's
// copy current as windows move, so writing the in-memory copy whole put the
// launch-time layout back (N-089).
func TestRemoteSaveKeepsTheNewerWindowLayout(t *testing.T) {
	isolateHome(t)
	launch := appConfig{
		Mode:    "remote",
		Remote:  remoteTarget{URL: "https://a"},
		Presets: []remoteTarget{{URL: "https://a"}},
		Windows: []savedWindow{{Workspace: "launch", X: 10, Y: 10, W: 800, H: 600}},
	}
	if err := saveAppConfig(launch); err != nil {
		t.Fatal(err)
	}
	r := &remoteRuntime{cfg: loadAppConfig()}

	// A window moved since launch: saveNow's write, which r.cfg never sees.
	moved := loadAppConfig()
	moved.Windows = []savedWindow{{Workspace: "moved", X: 300, Y: 200, W: 1200, H: 900}}
	if err := saveAppConfig(moved); err != nil {
		t.Fatal(err)
	}

	// A connect to a new catway, then a forget of the old one.
	r.cfg.Remote = r.cfg.upsertPreset(remoteTarget{URL: "https://b", Label: "b",
		Fingerprint: "ab" + strings.Repeat("0", 62)})
	r.save()
	r.cfg.removePreset("https://a")
	r.save()

	got := loadAppConfig()
	if len(got.Windows) != 1 || got.Windows[0].Workspace != "moved" || got.Windows[0].X != 300 {
		t.Errorf("windows = %+v, want the layout saved after launch kept", got.Windows)
	}
	if got.Remote.URL != "https://b" || got.Mode != "remote" {
		t.Errorf("connection not saved: mode=%q remote=%+v", got.Mode, got.Remote)
	}
	if len(got.Presets) != 1 || got.Presets[0].URL != "https://b" || got.Presets[0].Fingerprint == "" {
		t.Errorf("presets = %+v, want only https://b, with its pin", got.Presets)
	}
}
