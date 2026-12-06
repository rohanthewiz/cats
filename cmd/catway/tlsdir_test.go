//go:build ghostty

package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/rohanthewiz/cats/internal/gwtls"
)

// fakeHome points every route to the default certificate directory at a temp
// dir: HOME is what os.UserConfigDir reads on macOS, XDG_CONFIG_HOME what it
// reads on Linux. Each test below calls it first, so a resolveTLS that wrongly
// falls through to the default lands in the temp dir rather than re-minting
// the developer's real catway-cert.pem, the one their phone has pinned.
// It returns the default directory resolveTLS would use.
func fakeHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	cfg, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Join(cfg, "cats")
}

// --tls-dir is where the auto-generated pair goes, and the only place: the
// default directory is not even created. A scratch catway relies on exactly
// this to keep off the live desk's certificate (scratch-cats.sh, N-087). The
// SAN matters as well as the location: a requested name the cached pair does
// not cover is what forces a mint, so it is the case that used to write over
// the default pair.
func TestResolveTLSMintsIntoTLSDir(t *testing.T) {
	def := fakeHome(t)
	dir := filepath.Join(t.TempDir(), "tls")

	certPath, keyPath, err := resolveTLS("", "", []string{"scratch.test"}, dir)
	if err != nil {
		t.Fatalf("resolveTLS: %v", err)
	}
	if got := filepath.Dir(certPath); got != dir {
		t.Errorf("cert in %s, want %s", got, dir)
	}
	if got := filepath.Dir(keyPath); got != dir {
		t.Errorf("key in %s, want %s", got, dir)
	}
	if _, err := os.Stat(certPath); err != nil {
		t.Errorf("cert not written: %v", err)
	}
	if _, err := os.Stat(def); !os.IsNotExist(err) {
		t.Errorf("default dir %s touched (stat err %v); --tls-dir should keep it untouched", def, err)
	}
}

// With no --tls-dir the pair stays where every deployed desk already has it,
// under os.UserConfigDir. This is pinned on purpose: moving it (to the
// XDG-honouring ~/.config/cats that internal/config uses, say) would mint a
// fresh pair on upgrade and break every client that pinned the old one.
func TestResolveTLSDefaultsToUserConfigDir(t *testing.T) {
	def := fakeHome(t)

	certPath, _, err := resolveTLS("", "", nil, "")
	if err != nil {
		t.Fatalf("resolveTLS: %v", err)
	}
	if got := filepath.Dir(certPath); got != def {
		t.Errorf("cert in %s, want the user config dir's %s", got, def)
	}
}

// Operator PEMs win, and --tls-dir is then unused: returned paths are the
// operator's own, and the directory is not created. Nothing is minted at all,
// which is why resolveTLS does not warn about the unused flag the way it does
// about unused SANs.
func TestResolveTLSOperatorPEMsIgnoreTLSDir(t *testing.T) {
	fakeHome(t)
	cert, key, err := gwtls.EnsureSelfSigned(t.TempDir(), nil)
	if err != nil {
		t.Fatalf("mint operator pair: %v", err)
	}
	dir := filepath.Join(t.TempDir(), "unused")

	gotCert, gotKey, err := resolveTLS(cert, key, nil, dir)
	if err != nil {
		t.Fatalf("resolveTLS: %v", err)
	}
	if gotCert != cert || gotKey != key {
		t.Errorf("got %s, %s; want the operator's %s, %s", gotCert, gotKey, cert, key)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("--tls-dir %s created (stat err %v) though operator PEMs were given", dir, err)
	}
}
