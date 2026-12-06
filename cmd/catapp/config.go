//go:build darwin

package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/rohanthewiz/cats/internal/config"
	"github.com/rohanthewiz/cats/internal/gwtls"
)

// appConfig is the launcher's own persisted settings. It records which mode the
// window opens in and, for remote mode, where to point the webview, so a user's
// choice in the connect form survives relaunches.
//
// It is the "app" section of the same ~/.config/cats/config.json catway reads —
// one file for every option cats has — but it is still the launcher's section,
// read and written only from here and never over the wire: in remote mode the
// catway this window shows runs on another machine, and its config.json is not
// the one this Mac launches from. Two processes sharing one file is safe
// because each rewrites only what it owns, under a lock; see
// internal/config/jsonfile.go. (Before the JSON config it was app.json in
// appDataDir; loadAppConfig imports that once.)
type appConfig struct {
	// Mode is "local" (supervise the in-bundle daemons) or "remote" (thin client
	// to a catway URL). An empty value falls back to the build-time defaultMode.
	Mode   string       `json:"mode"`
	Remote remoteTarget `json:"remote"`
	// Presets are the catways this client knows how to reach, in the order the
	// user added them. Remote is whichever one it is pointing at now, and is
	// kept as its own field rather than as an index because it is the only thing
	// a launch actually needs: the app must open on the last-used catway even if
	// the preset list is empty or was hand-edited into nonsense.
	//
	// A thin client that could only remember ONE address was the awkward part of
	// mode 2. People who use it have a laptop that follows them between a home
	// server, a work VPN and a relay, and switching meant deleting app.json.
	Presets []remoteTarget `json:"presets,omitempty"`
	// Windows is the window layout to restore at launch: one entry per window,
	// with the workspace it was showing and where it sat on screen.
	//
	// It lives here, in the launcher's own settings, and not in the catway's
	// session file: a window is a lens on the session, not part of it (catway
	// persists nothing about windows at all), and a window layout is as
	// client-local as the preset list beside it. A saved window whose workspace
	// no longer exists still opens — the server falls back to the primary view —
	// because a user's window layout should survive them tidying up projects.
	Windows []savedWindow `json:"windows,omitempty"`
}

// remoteTarget is a catway a thin client can connect to: a relay host
// (https://<home-id>.relay.herdr.dev) or a direct LAN/VPN address. Only URL is
// load-bearing; Label is what the menu and the connect form show, defaulting to
// the URL's host.
type remoteTarget struct {
	URL   string `json:"url"`
	Label string `json:"label"`
	// Fingerprint pins the catway's TLS certificate: the lowercase hex SHA-256
	// of the leaf's DER, the value `catctl pair` prints as "Cert SHA-256" and
	// gwtls.Fingerprint computes. With one set, WebKit accepts that certificate
	// and no other from this host:port — chain and hostname checks are
	// replaced, not waived, which is the same rule every other cats dial site
	// applies (gwtls.ClientConfig). Empty means ordinary CA validation, and a
	// certificate that fails it gets the trust page (certpin.go) rather than a
	// dead window. See certpin.go for the whole decision.
	Fingerprint string `json:"fingerprint,omitempty"`
}

// name is what to show for this target: the label the user gave it, else the
// host, else the raw URL. Never empty for a target with a URL, because an
// unnamed row in a menu is unclickable in practice.
func (t remoteTarget) name() string {
	if l := strings.TrimSpace(t.Label); l != "" {
		return l
	}
	if u, err := url.Parse(t.URL); err == nil && u.Host != "" {
		return u.Host
	}
	return t.URL
}

// upsertPreset records a target, updating an existing entry with the same URL
// rather than adding a second one — reconnecting to a catway you already know
// is the common case, and it is how a label gets corrected. It returns the
// entry as stored, which is what a caller making it current should use.
//
// An update MERGES: a field given non-empty replaces the stored one, and an
// empty field keeps it. Clicking a saved row on the connect page sends the URL
// alone, and a replace would have wiped that row's name — and, now, its
// certificate pin, which would quietly turn a pinned catway back into a
// trust-on-first-use one. Removing a pin is therefore not an upsert; it is
// forgetting the catway (removePreset), the same shape as ssh-keygen -R.
//
// Order is insertion order and is preserved on update: the list becomes the
// menu, and a menu whose items move when you use them is a menu you cannot
// build muscle memory for.
func (c *appConfig) upsertPreset(t remoteTarget) remoteTarget {
	t.URL = strings.TrimSpace(t.URL)
	t.Label = strings.TrimSpace(t.Label)
	t.Fingerprint = gwtls.NormalizeFingerprint(t.Fingerprint)
	if t.URL == "" {
		return t
	}
	for i, p := range c.Presets {
		if p.URL == t.URL {
			if t.Label != "" {
				p.Label = t.Label
			}
			if t.Fingerprint != "" {
				p.Fingerprint = t.Fingerprint
			}
			c.Presets[i] = p
			return p
		}
	}
	c.Presets = append(c.Presets, t)
	return t
}

// removePreset forgets a target. The current connection is deliberately NOT
// cleared with it: the window is pointed at that catway right now, and yanking
// it out from under a live session to tidy a list is not what "forget" means.
func (c *appConfig) removePreset(rawURL string) {
	rawURL = strings.TrimSpace(rawURL)
	out := c.Presets[:0]
	for _, p := range c.Presets {
		if p.URL != rawURL {
			out = append(out, p)
		}
	}
	c.Presets = out
}

// currentPreset is the index of the preset the client is pointing at, -1 when
// the current URL is not a saved one (or there is none).
func (c appConfig) currentPreset() int {
	for i, p := range c.Presets {
		if p.URL == c.Remote.URL {
			return i
		}
	}
	return -1
}

// appSection is the key the launcher's settings live under in config.json.
const appSection = "app"

// legacyAppConfigFile is the pre-JSON-config settings file inside appDataDir,
// imported once by loadAppConfig and left in place after that.
const legacyAppConfigFile = "app.json"

// appConfigPath is the config.json the launcher shares with the catway it
// supervises: CATS_CONFIG when that names a JSON file (the supervised catway
// inherits the same env, so both processes resolve the same file), otherwise
// the default location. A CATS_CONFIG pointing at an old YAML config is left
// to catway alone — YAML has no room for a foreign section, so the app's
// settings go to the default JSON path beside it.
func appConfigPath() string {
	p := config.ResolvePath()
	if p == "" || strings.HasSuffix(strings.ToLower(p), ".yaml") || strings.HasSuffix(strings.ToLower(p), ".yml") {
		return config.DefaultPath()
	}
	return p
}

// appDataDir returns the per-user directory for the launcher's own state (the
// daemon and boot logs, and the legacy app.json): ~/Library/Application Support/cats, the conventional home for a
// GUI app's support files, kept separate from the daemons' XDG config/state so
// packaging never disturbs existing sessions. (This launcher is macOS-only —
// see the darwin build constraint — so no other-platform branch is needed.)
func appDataDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("locate home dir: %w", err)
	}
	return filepath.Join(home, "Library", "Application Support", "cats"), nil
}

// loadAppConfig reads the "app" section of config.json, falling back to the
// build-time defaultMode on a first run or any read/parse problem — the
// launcher must always resolve to a usable mode, never fail to open. A
// malformed section is logged, not fatal.
//
// First run after the move to config.json: the section is absent, and a
// legacy app.json is imported into it (and left where it was, like the
// config.yaml catway migrates). Without that a user's saved catways and
// window layout would vanish on upgrade.
func loadAppConfig() appConfig {
	cfg := appConfig{Mode: defaultMode}
	path := appConfigPath()
	if path == "" {
		log.Printf("config path unavailable, using build defaults")
		return cfg
	}
	found, err := config.ReadSection(path, appSection, &cfg)
	if err != nil {
		log.Printf("%s, using build defaults: %v", path, err)
		return appConfig{Mode: defaultMode}
	}
	if !found {
		if legacy, ok := readLegacyAppConfig(); ok {
			cfg = legacy
			if err := saveAppConfig(cfg); err != nil {
				log.Printf("could not import app.json into %s: %v", path, err)
			} else {
				log.Printf("imported app.json into %s (the old file is no longer read)", path)
			}
		}
	}
	if cfg.Mode == "" {
		cfg.Mode = defaultMode
	}
	return cfg
}

// readLegacyAppConfig reads the pre-config.json app.json, if there is one.
func readLegacyAppConfig() (appConfig, bool) {
	dir, err := appDataDir()
	if err != nil {
		return appConfig{}, false
	}
	path := filepath.Join(dir, legacyAppConfigFile)
	data, err := os.ReadFile(path)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			log.Printf("read %s: %v", path, err)
		}
		return appConfig{}, false
	}
	var cfg appConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		log.Printf("%s is malformed, not importing it: %v", path, err)
		return appConfig{}, false
	}
	return cfg, true
}

// saveAppConfig writes cfg as config.json's "app" section, leaving catway's
// sections untouched. A brand-new file is created 0600 — it can hold a remote
// URL that is nobody else's business.
func saveAppConfig(cfg appConfig) error {
	path := appConfigPath()
	if path == "" {
		return errors.New("no resolvable config path")
	}
	return config.WriteSection(path, appSection, cfg)
}
