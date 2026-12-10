package gitclone

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestResolve(t *testing.T) {
	ok := []struct{ spec, url, name string }{
		{"rohanthewiz/cdx", "https://github.com/rohanthewiz/cdx.git", "cdx"},
		{"  rohanthewiz/cdx  ", "https://github.com/rohanthewiz/cdx.git", "cdx"},
		{"rohanthewiz/cdx.git", "https://github.com/rohanthewiz/cdx.git", "cdx"},
		{"rohanthewiz/cdx/", "https://github.com/rohanthewiz/cdx.git", "cdx"},
		{"github.com/rohanthewiz/cdx", "https://github.com/rohanthewiz/cdx.git", "cdx"},
		{"https://github.com/rohanthewiz/cdx", "https://github.com/rohanthewiz/cdx", "cdx"},
		{"https://gitlab.com/group/sub/proj.git", "https://gitlab.com/group/sub/proj.git", "proj"},
		{"git@github.com:rohanthewiz/cdx.git", "git@github.com:rohanthewiz/cdx.git", "cdx"},
		{"devbox:repo.git", "devbox:repo.git", "repo"},
		{"ssh://git@host:2222/team/thing.git/", "ssh://git@host:2222/team/thing.git/", "thing"},
		{"/srv/git/thing.git", "/srv/git/thing.git", "thing"},
		{"./local/repo", "./local/repo", "repo"},
	}
	for _, c := range ok {
		url, name, err := Resolve(c.spec)
		if err != nil || url != c.url || name != c.name {
			t.Errorf("Resolve(%q) = %q, %q, %v; want %q, %q", c.spec, url, name, err, c.url, c.name)
		}
	}
	for _, spec := range []string{"", "   ", "justaname", "a/b/c", "--upload-pack=x", "a b/c", "owner/", "/", ".."} {
		if url, name, err := Resolve(spec); err == nil {
			t.Errorf("Resolve(%q) = %q, %q; want an error", spec, url, name)
		}
	}
}

func TestClone(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	// Keep the user's and the machine's git config out of the test.
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_SYSTEM", os.DevNull)
	root := t.TempDir()
	src := filepath.Join(root, "src")
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", src, "-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	if err := os.Mkdir(src, 0o755); err != nil {
		t.Fatal(err)
	}
	git("init", "-q")
	if err := os.WriteFile(filepath.Join(src, "README"), []byte("hi\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git("add", "README")
	git("commit", "-q", "-m", "init")

	// Parents are created; the checkout lands at dest.
	dest := filepath.Join(root, "new", "parent", "src")
	if err := Clone(context.Background(), src, dest); err != nil {
		t.Fatalf("Clone: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dest, "README")); err != nil {
		t.Fatalf("checkout missing its file: %v", err)
	}

	// A destination that is already something is refused, and left alone.
	err := Clone(context.Background(), src, dest)
	if err == nil || !strings.HasPrefix(err.Error(), "already exists: ") {
		t.Fatalf("clone over an existing checkout: err = %v", err)
	}
	if _, err := os.Stat(filepath.Join(dest, "README")); err != nil {
		t.Fatalf("existing checkout was disturbed: %v", err)
	}

	// A failed clone leaves no directory behind.
	bad := filepath.Join(root, "bad")
	if err := Clone(context.Background(), filepath.Join(root, "no-such-repo"), bad); err == nil {
		t.Fatal("clone of a missing repo succeeded")
	}
	if _, err := os.Stat(bad); !os.IsNotExist(err) {
		t.Fatalf("failed clone left %s behind (stat err = %v)", bad, err)
	}
}

func TestSameRepo(t *testing.T) {
	same := [][2]string{
		// The case that prompted reuse: owner/repo resolves to the https URL,
		// and the folder's origin is the same https URL.
		{"https://github.com/rohanthewiz/spell.git", "https://github.com/rohanthewiz/spell.git"},
		// Transport and spelling differences git treats as one repository.
		{"https://github.com/rohanthewiz/spell.git", "git@github.com:rohanthewiz/spell.git"},
		{"https://github.com/rohanthewiz/spell.git", "ssh://git@github.com/rohanthewiz/spell"},
		{"https://github.com/rohanthewiz/spell", "https://github.com/rohanthewiz/spell.git/"},
		{"https://GitHub.com/RohanTheWiz/Spell.git", "https://github.com/rohanthewiz/spell.git"},
		{"https://user@gitlab.com/group/sub/proj.git", "git@gitlab.com:group/sub/proj"},
	}
	for _, c := range same {
		if !sameRepo(c[0], c[1]) {
			t.Errorf("sameRepo(%q, %q) = false, want true", c[0], c[1])
		}
	}
	differ := [][2]string{
		{"https://github.com/rohanthewiz/spell.git", "https://github.com/rohanthewiz/spellx.git"},
		{"https://github.com/rohanthewiz/spell.git", "https://github.com/someoneelse/spell.git"},
		{"https://github.com/rohanthewiz/spell.git", "https://gitlab.com/rohanthewiz/spell.git"},
		// Case only folds on GitHub.
		{"https://gitlab.com/Group/Proj.git", "https://gitlab.com/group/proj.git"},
		// A port is a different server.
		{"ssh://git@host:2222/team/thing.git", "git@host:team/thing.git"},
		// A local path never equals a hosted one, and .git is a real
		// difference on disk.
		{"/srv/git/thing", "https://srv/git/thing"},
		{"/srv/git/thing", "/srv/git/thing.git"},
		{"", ""},
	}
	for _, c := range differ {
		if sameRepo(c[0], c[1]) {
			t.Errorf("sameRepo(%q, %q) = true, want false", c[0], c[1])
		}
	}
}

func TestCheckoutOf(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_SYSTEM", os.DevNull)
	root := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	src := filepath.Join(root, "src")
	run("init", "-q", src)
	run("-C", src, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "--allow-empty", "-m", "init")
	ctx := context.Background()

	dest := filepath.Join(root, "dest")
	if err := Clone(ctx, src, dest); err != nil {
		t.Fatalf("Clone: %v", err)
	}
	if !CheckoutOf(ctx, dest, src) {
		t.Error("a fresh clone is not a checkout of its source")
	}
	// The source repository has no origin of its own: it is not a checkout of
	// anything, itself included.
	if CheckoutOf(ctx, src, src) {
		t.Error("a repository without an origin counted as a checkout")
	}
	// A folder inside the checkout answers for itself, not for the repository
	// git -C would find above it.
	sub := filepath.Join(dest, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if CheckoutOf(ctx, sub, src) {
		t.Error("a subfolder of a checkout counted as a checkout")
	}

	// Created here and pushed — no clone ever ran — is the case that matters
	// most: origin set by hand to the repository being asked for.
	made := filepath.Join(root, "made")
	run("init", "-q", made)
	run("-C", made, "remote", "add", "origin", "https://github.com/rohanthewiz/spell.git")
	if !CheckoutOf(ctx, made, "https://github.com/rohanthewiz/spell.git") {
		t.Error("a pushed local repository is not a checkout of its origin")
	}
	if CheckoutOf(ctx, made, "https://github.com/rohanthewiz/other.git") {
		t.Error("a checkout of one repository counted for another")
	}

	plain := filepath.Join(root, "plain")
	if err := os.Mkdir(plain, 0o755); err != nil {
		t.Fatal(err)
	}
	if CheckoutOf(ctx, plain, src) || CheckoutOf(ctx, filepath.Join(root, "missing"), src) {
		t.Error("a plain or missing folder counted as a checkout")
	}
}

// TestCloneErrorAuth pins the rewording of "git could not get in": the real
// stderr git prints for each case, and the gist the dialog must carry.
func TestCloneErrorAuth(t *testing.T) {
	cases := []struct {
		name, url, stderr string
		want              []string
	}{
		{"https no credential", "https://github.com/o/r.git",
			"Cloning into '/x/r'...\nfatal: could not read Username for 'https://github.com': terminal prompts disabled",
			[]string{"not signed in to github.com", "gh auth login", "(git: fatal: could not read Username"}},
		{"https bad token, other forge", "https://gitlab.example.com/o/r.git",
			"Cloning into 'r'...\nremote: HTTP Basic: Access denied\nfatal: Authentication failed for 'https://gitlab.example.com/o/r.git/'",
			[]string{"not signed in to gitlab.example.com", "credential helper for gitlab.example.com", "Authentication failed"}},
		{"ssh key refused", "git@github.com:o/r.git",
			"Cloning into 'r'...\ngit@github.com: Permission denied (publickey).\nfatal: Could not read from remote repository.\n\nPlease make sure you have the correct access rights\nand the repository exists.",
			[]string{"ssh access to git@github.com:o/r.git was refused", "ssh-add", "Permission denied (publickey)"}},
		{"not found", "https://github.com/o/r.git",
			"Cloning into 'r'...\nremote: Repository not found.\nfatal: repository 'https://github.com/o/r.git/' not found",
			[]string{"was not found", "sign in to github.com", "Repository not found"}},
	}
	for _, c := range cases {
		got := cloneError(c.url, c.stderr).Error()
		for _, w := range c.want {
			if !strings.Contains(got, w) {
				t.Errorf("%s: %q lacks %q", c.name, got, w)
			}
		}
	}
	// Anything else is still git's last line, untouched.
	if got := cloneError("/x", "Cloning...\nfatal: '/x' does not appear to be a git repository").Error(); got != "fatal: '/x' does not appear to be a git repository" {
		t.Errorf("other failure reworded: %q", got)
	}
}
