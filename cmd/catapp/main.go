//go:build darwin

// Command catapp is the native desktop launcher for cats: a thin Go
// supervisor around one or more WebKit windows (window_darwin.m). It has two
// runtime modes, chosen by the build-time defaultMode and overridable per user
// in app.json:
//
//   - local  — supervise the in-bundle daemons (cathost -persistent + catway
//     --auth none on loopback) and show their UI in the window. Fully offline;
//     this is the "self-contained" Cats.app (make macapp).
//   - remote — a thin client: start no daemons, point the window at a remote
//     catway URL (a relay host or a direct LAN/VPN address). The catway's own
//     login page collects the password and the webview persists the session
//     cookie across launches. This is Cats Client.app (make macapp-client).
//
// Either mode shows the UI in NATIVE windows (window_darwin.{m,go}): one
// NSWindow + WKWebView each, all over one catway session. A window is a view on
// one workspace — the server has treated every connection that way since
// multi-window — so "a window per project on the second monitor" is a URL
// (`?ws=<id>`) plus a window to put it in.
//
// The launcher itself is plain Go (no -tags ghostty) — it only supervises
// processes and shows windows; the terminal/VT work lives entirely in the
// bundled catway/cathost binaries. It is macOS-only (WebKit + a native menu
// via cgo), hence the darwin build constraint on every file in this package.
package main

import (
	"log"
	"net/url"
	"os"
	"os/signal"
	"runtime"
	"strings"
	"sync"
	"syscall"

	"github.com/rohanthewiz/cats/internal/gwtls"
)

// defaultMode is the build-time default mode: "local" for the self-contained
// Cats.app, "remote" for the thin client. app.json overrides it at runtime.
// Injected via -ldflags "-X main.defaultMode=local|remote"; the var default
// keeps a plain `go build`/`go run` (development) in local mode.
var defaultMode = "local"

// Window geometry. Roomy default that still fits a laptop; the user can resize.
// The native shell has its own copy of the size (kDefaultW/kDefaultH in
// window_darwin.m, which is where a window is actually built); these stay as the
// Go-side statement of the same default and as the title every window opens
// with.
const (
	windowTitle  = "Cats Mux"
	windowWidth  = 1280
	windowHeight = 820
)

// cleanup runs the registered teardown exactly once, no matter which path
// reaches it — window close (deferred), Cmd-Q (the native menu, via the
// cgo-exported catappCleanup), or a SIGINT/SIGTERM. sync.Once is the single
// guard so daemons are reaped once and only once.
//
// The mutex is not redundant with the Once: since the backend is started on a
// goroutine (see runLocal), the write of cleanupFn now races the main thread's
// read of it — a Cmd-Q while the daemons are still coming up is exactly that
// race. cleanupDone closes the other half of the same problem: a quit that
// arrives BEFORE the backend registered would have found nothing to reap and
// left the daemons behind, so a registration after the fact reaps immediately.
// (A quit in the narrower window between spawning a daemon and registering can
// still orphan it — the signal path calls os.Exit straight after — but that is
// a few milliseconds against the several seconds startup can take.)
var (
	cleanupOnce sync.Once
	cleanupMu   sync.Mutex
	cleanupFn   func()
	cleanupDone bool
)

func registerCleanup(fn func()) {
	cleanupMu.Lock()
	done := cleanupDone
	cleanupFn = fn
	cleanupMu.Unlock()
	if done && fn != nil {
		fn()
	}
}

func runCleanup() {
	cleanupOnce.Do(func() {
		cleanupMu.Lock()
		fn := cleanupFn
		cleanupDone = true
		cleanupMu.Unlock()
		if fn != nil {
			fn()
		}
	})
}

func main() {
	// Cocoa/WebKit require every UI call on the process's main thread; pin the
	// main goroutine to it before touching AppKit. The run loop then blocks here
	// until the app terminates.
	runtime.LockOSThread()
	log.SetFlags(0)
	log.SetPrefix("catapp: ")

	// The boot log starts recording here, before there is any window to show it
	// in; showSplash flushes the backlog into the startup window as soon as one
	// exists. See bootlog.go for why any of this is worth doing.
	id := boot.begin("reading app settings")
	cfg := loadAppConfig()
	boot.okDetail(id, "mode: "+cfg.Mode)

	switch cfg.Mode {
	case "remote":
		runRemote(cfg)
	default: // "local" and any unrecognised value
		runLocal(cfg)
	}
}

// runLocal supervises the in-bundle daemons and shows the UI they serve on
// loopback. The backend is reaped when the LAST window closes (the app
// delegate's applicationShouldTerminateAfterLastWindowClosed), on a Cmd-Q, or
// on a termination signal — all routed through runCleanup.
//
// The order here is the reverse of the obvious one — shell first, daemons
// after — and that is the point. Starting the backend on the main thread, as
// this used to, puts the whole of startup before AppKit draws anything: a
// login-shell probe, two process spawns and a readiness wait, which is a
// second on a good day and fifteen on a bad one, with a bouncing Dock icon and
// no way to tell a slow launch from a wedged one. Nothing could report progress
// from there either, because the thread that would draw it is the thread that
// is blocked.
//
// So: create NSApp, open the startup window, enter the run loop, and let the
// supervision run on a goroutine that reports into the window as it goes.
func runLocal(cfg appConfig) {
	m := startWindowShell("", windowTitle)
	installSignalHandler()
	defer runCleanup()
	showSplash()

	go bootLocal(m, cfg)

	m.run()
}

// bootLocal is everything between the startup window appearing and a workspace
// being on screen. It runs off the main thread (see runLocal), reports each
// step into the boot log, and hops back to the main thread for the AppKit work
// at the end.
//
// A failure returns without opening anything: the startup window stays up
// showing which step failed, what it said, and every line the daemons wrote on
// the way there, which is a good deal more use than the one-line error sheet it
// replaces.
func bootLocal(m *winManager, cfg appConfig) {
	// Before any child exists: a GUI launch hands us launchd's bare PATH and no
	// LANG, and everything downstream (daemons → panes → plugin build steps)
	// inherits both. The locale goes first so the login shell hydratePATH
	// probes runs with the same environment a pane will.
	hydrateLocale()
	hydratePATH()

	// startBackend registers its own teardown as soon as it has something to
	// tear down — earlier than here, because a quit can arrive while it is
	// still spawning (see the note there).
	b, err := startBackend()
	if err != nil {
		bootFailed("Could not start cats", err)
		return
	}

	// The window set from the last run, or one window on a first run. A saved
	// window whose workspace has since been closed still opens: the server
	// resolves an unknown ?ws= to the primary view rather than erroring, so a
	// window layout survives the projects it was made for.
	onMainThread(func() {
		m.setBase("http://" + b.addr)
		startUIWatch(len(cfg.Windows))
		m.restore(cfg.Windows)
	})

	// From here an exit nobody asked for is answered with a restart rather than
	// a blank window (restart.go). The overlay's "Restart catway" reaches this
	// backend through activeBackend. cathost gets its own supervisor
	// (hostrestart.go): a restart there loses the panes' processes, so it is
	// answered differently, but it is still answered.
	activeBackend.Store(b)
	go b.superviseCatway(windowBackendUI{})
	go b.superviseCathost(windowBackendUI{})
}

// runRemote is the thin-client path: no local daemons, just windows pointed at
// a catway.
//
// It keeps a list of them (appConfig.Presets) rather than one address, and a
// Connect menu to move between them. Switching catways is a navigation of the
// windows already open, not a relaunch, so the session cookie WebKit holds for
// each host survives being away from it — and the shared website data store
// means one login serves every window.
func runRemote(cfg appConfig) {
	installSignalHandler() // no daemons to reap, but honour a clean quit uniformly

	// Whatever the app opens on becomes a preset. Someone who connected once,
	// before presets existed, should find that catway in the menu rather than
	// have to type it again to "add" it.
	if cfg.Remote.URL != "" {
		cfg.upsertPreset(cfg.Remote)
	}
	rt := &remoteRuntime{cfg: cfg}
	activeRemote = rt

	m := startWindowShell(cfg.Remote.URL, windowTitle)
	if cfg.Remote.URL != "" {
		// The thin client has no daemons to wait for, but it has the half of
		// startup that fails most often: reaching another machine. The same
		// startup window carries it — the steps are the page load and the
		// session the page brings back, and a host that is asleep or off the
		// VPN shows up as one of them not finishing.
		showSplash()
		boot.note("mode", "thin client → "+cfg.Remote.URL)
		m.setTitle(remoteTitle(cfg.Remote.URL))
		startUIWatch(len(cfg.Windows))
		m.restore(cfg.Windows)
		rt.refreshMenu()
	} else {
		// First run: no catway to restore windows onto, so the connect form is
		// the whole app until there is one.
		rt.showConnect()
	}
	m.run()
}

// remoteRuntime is the thin client's state while the window is open: which
// catways it knows, which one it is on, and the window to drive.
//
// It exists because three things now change together — the persisted config,
// the window, and the native Connect menu — and any two of them out of step is
// a visible bug (a checkmark on the wrong host, a menu missing what you just
// added). One place that changes all three is the only way they cannot drift.
type remoteRuntime struct {
	cfg appConfig
	// pending is the certificate the trust page on screen is showing, nil when
	// there is none. Only it can be pinned from that page (see pendingTrust).
	pending *pendingTrust
}

// connect saves a target, makes it current, and navigates to it. fp is a
// certificate pin typed into the connect form, "" for none; an empty label or
// pin keeps what the saved entry already has (see upsertPreset), which is how a
// click on a saved row — a URL and nothing else — reconnects without losing
// that row's name or its pin.
//
// A pin that is not a hex SHA-256 refuses the connect rather than dropping the
// pin: whoever typed it meant this catway to be checked, and connecting
// unchecked would be the opposite. The form validates the same way before it
// sends, so this is the backstop, not the message.
func (r *remoteRuntime) connect(rawURL, label, fp string) {
	u := strings.TrimSpace(rawURL)
	if u == "" {
		return
	}
	pin := gwtls.NormalizeFingerprint(fp)
	if pin != "" && !validFingerprint(pin) {
		log.Printf("not connecting to %s: certificate fingerprint %q is not a hex SHA-256", u, fp)
		r.showConnect()
		return
	}
	r.cfg.Remote = r.cfg.upsertPreset(remoteTarget{URL: u, Label: label, Fingerprint: pin})
	r.save()
	r.show(u)
}

// trust pins the certificate the trust page is showing, then sends the windows
// back to the current catway — which this time presents a pinned certificate.
// fp must equal the certificate the server presented (see pendingTrust); the
// "changed" page has the user paste it from the server, and the first-use page
// sends the value it displayed.
func (r *remoteRuntime) trust(fp string) {
	p := r.pending
	got := gwtls.NormalizeFingerprint(fp)
	if p == nil || got == "" || got != p.presented {
		log.Printf("not pinning %q: it is not the certificate the catway presented", fp)
		return
	}
	r.pending = nil
	if r.cfg.setPin(p.host, p.port, p.presented) == 0 {
		// The page outlived the entry (forgotten in Settings meanwhile). There
		// is nothing to pin onto, and re-adding it here would undo the forget.
		log.Printf("not pinning %s:%d: no saved catway connects there any more", p.host, p.port)
		r.showConnect()
		return
	}
	log.Printf("pinned %s:%d to certificate %s", p.host, p.port, p.presented)
	r.save()
	r.show(r.cfg.Remote.URL)
}

// forget drops a target from the list. The windows are left where they are —
// see appConfig.removePreset for why forgetting is not disconnecting.
func (r *remoteRuntime) forget(rawURL string) {
	r.cfg.removePreset(rawURL)
	r.save()
	r.showConnect()
}

// cancel goes back to the live session from the connect form, when there is one
// to go back to.
func (r *remoteRuntime) cancel() {
	if r.cfg.Remote.URL != "" {
		r.show(r.cfg.Remote.URL)
	}
}

// show points EVERY window at a catway and re-titles them. All of them, because
// a different catway is a different session: leaving one window on the old one
// would put two servers' workspaces on screen with nothing to tell them apart.
// Hopped onto the main thread, because the callers are a page message and a
// menu action.
func (r *remoteRuntime) show(rawURL string) {
	onMainThread(func() {
		r.refreshMenu()
		if windows != nil {
			windows.navigateAll(rawURL, remoteTitle(rawURL))
		}
	})
}

// showConnect renders the picker in the front window. Cancelling is offered
// only when there is a session to go back to, so a first run cannot end up on a
// page with a button that does nothing.
func (r *remoteRuntime) showConnect() {
	// Reaching the picker means startup is over, however it got here: there is
	// a form to fill in, and a progress log in front of it would only be in the
	// way.
	finishBoot()
	onMainThread(func() {
		r.refreshMenu()
		if windows != nil {
			windows.showHTML(connectPage(r.cfg.Presets, r.cfg.Remote.URL, r.cfg.Remote.URL != ""),
				windowTitle)
		}
	})
}

// save persists the config, logging rather than failing: losing a preset is
// annoying, and refusing to connect over it would be worse.
//
// It writes only the three fields the thin client owns (Mode, Remote and
// Presets), laid over a fresh read of the file, the same way applyAppSettings
// lays its two fields over one. r.cfg was loaded at launch, and the window
// layout in it goes stale as soon as a window moves: winManager.saveNow keeps
// the file's Windows current but never touches r.cfg. Writing r.cfg whole
// would put the launch-time layout back over the newer one on every connect,
// forget or certificate trust, and the next launch would open the windows where
// they were before they moved.
//
//	launch ─► r.cfg.Windows = A          file.Windows = A
//	window moves ─► saveNow              file.Windows = B   (r.cfg still A)
//	connect ─► save                      file.Windows = B   (was: A again)
//
// r.cfg.Windows is not refreshed from the read: nothing in the thin client
// reads it after launch, and refreshing it here would only make it look
// current between saves when it is not.
func (r *remoteRuntime) save() {
	cfg := loadAppConfig()
	cfg.Mode = r.cfg.Mode
	cfg.Remote = r.cfg.Remote
	cfg.Presets = r.cfg.Presets
	if err := saveAppConfig(cfg); err != nil {
		log.Printf("could not save connection settings: %v", err)
	}
}

// refreshMenu rebuilds the native menu so the Connect list and its checkmark
// match the config. Must be on the UI thread; every caller is already
// dispatched there.
func (r *remoteRuntime) refreshMenu() {
	installConnectMenu(presetNames(r.cfg.Presets), r.cfg.currentPreset())
}

func presetNames(presets []remoteTarget) []string {
	out := make([]string, 0, len(presets))
	for _, p := range presets {
		out = append(out, p.name())
	}
	return out
}

// activeRemote is the runtime the Connect menu's actions reach (menu_darwin.go's
// cgo export cannot carry a receiver). Nil in local mode, where no Connect menu
// is installed at all.
var activeRemote *remoteRuntime

// selectPreset is what a Connect menu item does: index into the preset list, or
// -1 for "Connect to Another…".
func selectPreset(index int) {
	r := activeRemote
	if r == nil {
		return
	}
	if index < 0 || index >= len(r.cfg.Presets) {
		r.showConnect()
		return
	}
	p := r.cfg.Presets[index]
	r.connect(p.URL, p.Label, p.Fingerprint)
}

// zoomFont steps the terminal font size (+1/-1, 0 = reset) in the FRONT
// window's page, by calling the hook the UI exposes for exactly this path — see
// catappZoom in menu_darwin.go for why the native menu owns ⌘+/⌘-/⌘0. The guard
// on the JS side keeps this a no-op on pages without the hook (connect form,
// login).
//
// "The front window", not "the window": with several windows open, a
// process-global reference would zoom whichever one happened to be stored,
// which is the window you are not looking at as often as not.
func zoomFont(delta int) {
	if windows == nil {
		return
	}
	onMainThread(func() { windows.zoomKeyWindow(delta) })
}

// remoteTitle labels the window with the connected host so a thin client that
// can point anywhere shows where it is pointing. Falls back to the bare title
// if the URL won't parse.
func remoteTitle(rawURL string) string {
	if u, err := url.Parse(rawURL); err == nil && u.Host != "" {
		return windowTitle + " — " + u.Host
	}
	return windowTitle
}

// installSignalHandler reaps the backend and exits on SIGINT/SIGTERM (e.g. a
// logout or a `kill`), so a signalled quit leaves no orphaned daemons — the
// deferred cleanup in run* only fires on a normal window-close return.
func installSignalHandler() {
	sigc := make(chan os.Signal, 1)
	signal.Notify(sigc, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		<-sigc
		runCleanup()
		os.Exit(0)
	}()
}
