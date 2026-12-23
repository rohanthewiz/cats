//go:build darwin

package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestRestartBudgetBacksOffThenRefuses(t *testing.T) {
	r := restartBudget{window: time.Minute, max: 3, base: 100 * time.Millisecond, cap: 250 * time.Millisecond}
	t0 := time.Unix(1000, 0)

	for i, want := range []time.Duration{100 * time.Millisecond, 200 * time.Millisecond, 250 * time.Millisecond} {
		d, ok := r.next(t0.Add(time.Duration(i) * time.Second))
		if !ok || d != want {
			t.Fatalf("launch %d: next = %s, %v; want %s, true", i+1, d, ok, want)
		}
	}
	if _, ok := r.next(t0.Add(3 * time.Second)); ok {
		t.Fatal("a fourth launch within the window was allowed")
	}
	// The first launch (t0) has aged out; the two at +1s and +2s have not, so a
	// slot is free but the delay still reflects them.
	if d, ok := r.next(t0.Add(time.Minute + 500*time.Millisecond)); !ok || d != 250*time.Millisecond {
		t.Fatalf("after the first aged out: next = %s, %v; want 250ms, true", d, ok)
	}
	// Everything aged out: back to the base delay.
	if d, ok := r.next(t0.Add(10 * time.Minute)); !ok || d != 100*time.Millisecond {
		t.Fatalf("after all aged out: next = %s, %v; want 100ms, true", d, ok)
	}
	r.reset()
	if r.used() != 0 {
		t.Fatalf("used after reset = %d", r.used())
	}
}

// recordingUI stands in for the windows.
type recordingUI struct{ events chan string }

func newRecordingUI() *recordingUI { return &recordingUI{events: make(chan string, 32)} }

func (u *recordingUI) catwayDown(detail string, canRetry bool) {
	u.events <- fmt.Sprintf("down retry=%v", canRetry)
}
func (u *recordingUI) catwayRestarting() { u.events <- "restarting" }
func (u *recordingUI) catwayBack()       { u.events <- "back" }

func (u *recordingUI) cathostLost(detail string) { u.events <- "cathost lost" }
func (u *recordingUI) cathostDown(detail string) { u.events <- "cathost down" }

func (u *recordingUI) expect(t *testing.T, want string) {
	t.Helper()
	select {
	case got := <-u.events:
		if got != want {
			t.Fatalf("ui event = %q, want %q", got, want)
		}
	case <-time.After(eventually):
		t.Fatalf("no %q event within %s", want, eventually)
	}
}

// eventually bounds every wait in these tests for something that is going to
// happen. It is only how long a failing test takes to say so, and it is long
// because a busy machine can take seconds to start a shell (N-102).
const eventually = 30 * time.Second

// staysUp is what a test's daemon script runs to stay up: it says so, then
// becomes a sleep. $$ survives the exec, so the file is named by the pid the
// backend sees.
//
// The scripts used to just sleep, and "ready" was "still running 150ms after it
// was started". A script about to exit 3 passes that too when the machine is
// busy enough that it has not got there yet, so the supervisor reported a crash
// loop as "back" and the tests failed whenever another suite ran beside them.
const staysUp = `: >"$CATS_TEST_UP/$$"; exec sleep 60`

// useStaysUp gives the scripts a test starts the directory staysUp reports in.
func useStaysUp(t *testing.T) { t.Setenv("CATS_TEST_UP", t.TempDir()) }

// waitUp returns nil once p has said it is staying up (staysUp), or an error
// once it has exited. One of the two always happens, however slowly.
func waitUp(p *daemonProc) error {
	up := filepath.Join(os.Getenv("CATS_TEST_UP"), strconv.Itoa(p.pid()))
	deadline := time.After(eventually)
	for {
		select {
		case <-p.done:
			return fmt.Errorf("exited: %s", p.exitStatus())
		case <-deadline:
			return fmt.Errorf("neither up nor exited within %s", eventually)
		case <-time.After(2 * time.Millisecond):
			if _, err := os.Stat(up); err == nil {
				return nil
			}
		}
	}
}

// waitLogged waits for a line in the backend's daemon log, which is how a test
// knows the supervisor has got as far as writing it.
func waitLogged(t *testing.T, b *backend, want string) {
	t.Helper()
	for deadline := time.Now().Add(eventually); time.Now().Before(deadline); time.Sleep(2 * time.Millisecond) {
		if kept, err := os.ReadFile(b.log.path); err == nil && strings.Contains(string(kept), want) {
			return
		}
	}
	t.Fatalf("the daemon log never said %q", want)
}

// newTestBackend builds a backend whose "catway" is a shell script, with a
// private daemon log and a millisecond backoff. The scripts have no port to
// dial, so ready is waitUp: a script stays up by running staysUp.
func newTestBackend(t *testing.T, script string, budget restartBudget) *backend {
	t.Helper()
	useStaysUp(t)
	b := &backend{
		log:        newRotatingLog(filepath.Join(t.TempDir(), "daemons.log"), 1<<20),
		quit:       make(chan struct{}),
		retry:      make(chan struct{}, 1),
		restarts:   budget,
		catwayPath: "/bin/sh",
		catwayArgs: []string{"-c", script},
	}
	b.ready = waitUp
	t.Cleanup(b.stop)
	return b
}

// supervise launches the first catway and starts the supervisor, returning the
// first process and a channel closed when the supervisor returns.
func supervise(t *testing.T, b *backend, ui backendUI) (*daemonProc, chan struct{}) {
	t.Helper()
	first, err := b.launch(&b.catway, b.catwayPath, b.catwayArgs...)
	if err != nil {
		t.Fatalf("launch: %v", err)
	}
	done := make(chan struct{})
	go func() {
		b.superviseCatway(ui)
		close(done)
	}()
	return first, done
}

func fastBudget(max int) restartBudget {
	return restartBudget{window: time.Minute, max: max, base: time.Millisecond, cap: time.Millisecond}
}

func TestSuperviseRestartsACatwayThatExits(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "started-once")
	// Exits the first time, stays up every time after.
	script := fmt.Sprintf(`if [ -e '%s' ]; then %s; fi; touch '%s'; exit 3`, marker, staysUp, marker)
	b := newTestBackend(t, script, fastBudget(5))
	ui := newRecordingUI()
	first, done := supervise(t, b, ui)

	ui.expect(t, "back")
	cur := b.currentCatway()
	if cur == first || cur.pid() == first.pid() {
		t.Fatalf("catway was not replaced (pid %d)", cur.pid())
	}
	select {
	case <-cur.done:
		t.Fatalf("the restarted catway is not running: %s", cur.exitStatus())
	default:
	}

	b.stop()
	select {
	case <-done:
	case <-time.After(eventually):
		t.Fatal("the supervisor did not return after stop")
	}
}

func TestSuperviseGivesUpThenRestartsOnRequest(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "fixed")
	// Exits until the marker exists — standing in for whatever a person fixes
	// before pressing the button.
	script := fmt.Sprintf(`if [ -e '%s' ]; then %s; fi; exit 3`, marker, staysUp)
	b := newTestBackend(t, script, fastBudget(3))
	ui := newRecordingUI()
	_, done := supervise(t, b, ui)

	// cathost is nil here, which counts as not exited: the retry is offered.
	ui.expect(t, "down retry=true")
	if err := os.WriteFile(marker, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	activeBackend.Store(b)
	t.Cleanup(func() { activeBackend.Store(nil) })
	requestBackendRestart()
	ui.expect(t, "restarting")
	ui.expect(t, "back")

	b.stop()
	select {
	case <-done:
	case <-time.After(eventually):
		t.Fatal("the supervisor did not return after stop")
	}
}

func TestStopEndsTheSupervisorDuringBackoff(t *testing.T) {
	// A backoff far longer than the test: only quit can end the sleep.
	budget := restartBudget{window: time.Minute, max: 5, base: time.Hour, cap: time.Hour}
	b := newTestBackend(t, `exit 3`, budget)
	ui := newRecordingUI()
	first, done := supervise(t, b, ui)

	<-first.done
	waitLogged(t, b, "restarting catway in 1h") // into the backoff
	b.stop()
	select {
	case <-done:
	case <-time.After(eventually):
		t.Fatal("the supervisor did not return from its backoff after stop")
	}
	if b.currentCatway() != first {
		t.Fatal("a catway was launched after stop")
	}
	if _, err := b.launch(&b.catway, "/bin/sh", "-c", "exit 0"); !errors.Is(err, errBackendStopped) {
		t.Fatalf("launch after stop: err = %v, want errBackendStopped", err)
	}
}

func TestCatwayDownDetail(t *testing.T) {
	up := catwayDownDetail("exit status 2", true)
	if !strings.Contains(up, "exit status 2") || !strings.Contains(up, "still running") {
		t.Errorf("cathost up: %q", up)
	}
	down := catwayDownDetail("exit status 2", false)
	if !strings.Contains(down, "Quit and reopen") || strings.Contains(down, "still running") {
		t.Errorf("cathost down: %q", down)
	}
}
