// Package gitclone turns "a repository someone typed" into a checkout on disk:
// the spelling rules for a repo spec (Resolve), the non-interactive clone
// itself (Clone), and the test for a checkout that is already there
// (CheckoutOf). It backs workspace.create's Repo field — a workspace opened on
// a project that may not be on this machine yet.
package gitclone

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	neturl "net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// ghSegment is one half of a GitHub "owner/repo" shorthand. Deliberately the
// character set GitHub itself allows, so a filesystem path ("./x", "~/x",
// "a b/c") can never be mistaken for one.
var ghSegment = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]*$`)

// Resolve turns a typed repo spec into the URL git clones and the directory
// name the checkout takes (git's own "humanish" name: the last path segment,
// minus ".git").
//
// The convenience is GitHub: a bare "owner/repo" becomes
// https://github.com/owner/repo.git, and "github.com/owner/repo" — what is
// left of a URL copied without its scheme — gets the scheme back. Everything
// else passes through untouched: a URL with a scheme, an scp-style
// "git@host:owner/repo", or a filesystem path, so other forges, ssh remotes
// and local repositories keep working. A user who wants their GitHub clones
// over ssh says so once in git's own config (url.<base>.insteadOf) rather than
// in every dialog.
func Resolve(spec string) (url, name string, err error) {
	s := strings.TrimSpace(spec)
	if s == "" {
		return "", "", errors.New("no repository given")
	}
	// A leading "-" would be read by git as an option. Clone also passes "--",
	// but refusing here gives the error a name instead of git's usage text.
	if strings.HasPrefix(s, "-") {
		return "", "", fmt.Errorf("not a repository: %q", spec)
	}
	switch {
	case strings.Contains(s, "://"), isSCPLike(s):
		url = s
	case isPathLike(s):
		// No shell stands between a dialog field and git, so "~" is expanded
		// here or not at all.
		if home, herr := os.UserHomeDir(); herr == nil && (s == "~" || strings.HasPrefix(s, "~/")) {
			s = filepath.Join(home, s[1:])
		}
		url = s
	default:
		parts := strings.Split(strings.TrimSuffix(s, "/"), "/")
		if len(parts) == 3 && strings.EqualFold(parts[0], "github.com") {
			parts = parts[1:]
		}
		if len(parts) != 2 || !ghSegment.MatchString(parts[0]) || !ghSegment.MatchString(parts[1]) {
			return "", "", fmt.Errorf("not a repository: %q (want owner/repo for GitHub, or a git URL)", spec)
		}
		url = "https://github.com/" + parts[0] + "/" + strings.TrimSuffix(parts[1], ".git") + ".git"
	}
	name = humanish(url)
	if name == "" {
		return "", "", fmt.Errorf("cannot tell what to call a checkout of %q", spec)
	}
	return url, name, nil
}

// isSCPLike reports git's scp-style remote, "[user@]host:path" — a colon
// before any slash.
func isSCPLike(s string) bool {
	colon := strings.IndexByte(s, ':')
	if colon <= 0 {
		return false
	}
	slash := strings.IndexByte(s, '/')
	return slash < 0 || colon < slash
}

func isPathLike(s string) bool {
	return strings.HasPrefix(s, "/") || strings.HasPrefix(s, ".") || strings.HasPrefix(s, "~")
}

// humanish is the directory name `git clone` would pick for a URL.
func humanish(url string) string {
	s := strings.TrimRight(url, "/")
	s = strings.TrimSuffix(s, ".git")
	s = strings.TrimRight(s, "/")
	if i := strings.LastIndexAny(s, "/:"); i >= 0 {
		s = s[i+1:]
	}
	if s == "." || s == ".." {
		return ""
	}
	return s
}

// Clone clones url into dest, which must not exist yet (an empty directory is
// allowed, as it is for git). It never stops to ask a question — no terminal
// prompt, no askpass, ssh in batch mode — because it runs behind a dialog
// where nobody could answer: a private repository whose credentials are not
// already cached fails with git's own message instead of hanging.
//
// A failed or cancelled clone leaves nothing behind when dest was created
// here; a directory that was there before is never removed.
func Clone(ctx context.Context, url, dest string) error {
	if _, err := exec.LookPath("git"); err != nil {
		return fmt.Errorf("git is required to clone a repository: %w", err)
	}
	existed := false
	if entries, err := os.ReadDir(dest); err == nil {
		if len(entries) > 0 {
			return fmt.Errorf("already exists: %s", dest)
		}
		existed = true
	} else if !errors.Is(err, os.ErrNotExist) {
		if _, serr := os.Stat(dest); serr == nil {
			return fmt.Errorf("already exists: %s", dest) // a file, not a directory
		}
		return fmt.Errorf("%s: %w", dest, err)
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return fmt.Errorf("cannot create directory: %w", err)
	}

	cmd := exec.CommandContext(ctx, "git", "clone", "--", url, dest)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_ASKPASS=", "SSH_ASKPASS=")
	// A user's own GIT_SSH_COMMAND is presumably what makes their remote
	// reachable at all, so it is kept rather than overridden.
	if os.Getenv("GIT_SSH_COMMAND") == "" {
		cmd.Env = append(cmd.Env, "GIT_SSH_COMMAND=ssh -o BatchMode=yes")
	}
	// A killed git can leave an ssh child holding the pipe open; cap the wait.
	cmd.WaitDelay = 2 * time.Second
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if !existed {
			_ = os.RemoveAll(dest)
		}
		if ctx.Err() != nil {
			return errors.New("clone timed out")
		}
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return cloneError(url, msg)
		}
		return err
	}
	return nil
}

// cloneError turns a failed clone's stderr into the message the dialog shows.
//
// Usually that is git's last stderr line (earlier ones are progress and
// hints). The exception is a repository git could not get into, which is
// nearly always "private, and this machine is not signed in to it" — and
// because Clone shuts every prompt off, git words that in terms of the
// prompt it was not allowed to show:
//
//	https, no credential   fatal: could not read Username for 'https://github.com': terminal prompts disabled
//	https, bad credential  remote: Invalid username or token … / fatal: Authentication failed for …
//	ssh, key refused       git@github.com: Permission denied (publickey).
//	                       fatal: Could not read from remote repository.
//	                       Please make sure you have the correct access rights
//	                       and the repository exists.      ← the "last line"
//
// Neither "could not read Username" nor "and the repository exists." tells
// the user the one thing they need: sign in, then try again. So those are
// recognised and replaced, with git's own key line kept in parentheses for
// whoever has to dig further. GitHub's "Repository not found" (what it tells
// a signed-in account that cannot see a private repository) gets the same
// treatment, since from here the two are indistinguishable.
func cloneError(url, stderr string) error {
	lines := strings.Split(stderr, "\n")
	last := strings.TrimSpace(lines[len(lines)-1])
	lower := strings.ToLower(stderr)
	has := func(subs ...string) bool {
		for _, s := range subs {
			if strings.Contains(lower, s) {
				return true
			}
		}
		return false
	}
	// gitLine is the line that names the failure, for the parenthesis.
	gitLine := func(subs ...string) string {
		for _, l := range lines {
			ll := strings.ToLower(l)
			for _, s := range subs {
				if strings.Contains(ll, s) {
					return strings.TrimSpace(l)
				}
			}
		}
		return last
	}

	host := remoteHost(url)
	where := "this repository"
	if host != "" {
		where = host
	}
	switch {
	case has("could not read username", "could not read password",
		"authentication failed", "invalid username or", "terminal prompts disabled"):
		hint := "set up a git credential helper for " + where
		if host == "github.com" {
			hint = "run `gh auth login` (then `gh auth setup-git`)"
		}
		return fmt.Errorf("not signed in to %s: %s is private or needs credentials git does not have here — %s, then try again (git: %s)",
			where, url, hint,
			gitLine("could not read username", "could not read password", "authentication failed", "invalid username or"))
	case has("permission denied (publickey", "host key verification failed",
		"could not read from remote repository"):
		return fmt.Errorf("ssh access to %s was refused: add a key that %s accepts (ssh-add it if it has a passphrase — nothing can prompt for one here), then try again (git: %s)",
			url, where, gitLine("permission denied", "host key verification failed", "could not read from remote repository"))
	case has("repository not found"):
		return fmt.Errorf("%s was not found: check the name, or if it is private, sign in to %s with an account that can see it, then try again (git: %s)",
			url, where, gitLine("repository not found"))
	}
	return errors.New(last)
}

// remoteHost is the lowercased host a remote URL points at, or "" for a local
// path or anything unparseable. Same split as repoKey.
func remoteHost(u string) string {
	switch {
	case strings.Contains(u, "://"):
		p, err := neturl.Parse(u)
		if err != nil || p.Scheme == "file" {
			return ""
		}
		return strings.ToLower(p.Hostname())
	case isSCPLike(u):
		h := u[:strings.IndexByte(u, ':')]
		if at := strings.LastIndexByte(h, '@'); at >= 0 {
			h = h[at+1:]
		}
		return strings.ToLower(h)
	}
	return ""
}

// CheckoutOf reports whether dir is already a checkout of url: a repository
// rooted at dir itself whose origin remote names the same repository url does.
//
// It is what lets workspace.create's Repo mean "a workspace on this project"
// rather than strictly "a fresh clone of it": a project that is already where
// the clone would land — cloned earlier, or created here and pushed — is
// exactly what the clone would have produced, so refusing it with "already
// exists" would only send the user off to retype the path by hand. Anything
// else at dir (a different repository, a plain folder) is left for Clone to
// refuse.
//
// It only reads: no fetch, no checkout, nothing that could disturb work in
// progress there. Any doubt — no git, no origin, an unreadable config —
// answers false, which falls through to Clone and its "already exists".
func CheckoutOf(ctx context.Context, dir, url string) bool {
	// dir's own .git — a directory, or the file a linked worktree or a
	// submodule has. Without this, a folder somewhere inside another
	// repository would answer with that repository's origin: git -C walks up.
	if _, err := os.Stat(filepath.Join(dir, ".git")); err != nil {
		return false
	}
	// The configured value, not `git remote get-url`: get-url applies the
	// user's url.<base>.insteadOf rewrites, and clone stores the URL as it was
	// typed, so the raw value is the one comparable with what we were asked
	// to clone. repoKey absorbs the https-vs-ssh difference instead.
	out, err := exec.CommandContext(ctx, "git", "-C", dir, "config", "--get", "remote.origin.url").Output()
	if err != nil {
		return false
	}
	return sameRepo(strings.TrimSpace(string(out)), url)
}

// sameRepo reports whether two remote URLs name the same repository.
func sameRepo(a, b string) bool {
	ka := repoKey(a)
	return ka != "" && ka == repoKey(b)
}

// repoKey reduces a remote URL to the repository it names, so that spellings
// git treats as the same place compare equal:
//
//	https://github.com/Owner/Repo.git   ─┐
//	ssh://git@github.com/owner/repo      ├─► "github.com/owner/repo"
//	git@github.com:owner/repo.git       ─┘
//	/abs/path, ./rel/path, file:///abs  ───► "file:" + absolute, symlink-free path
//
// The scheme and user are dropped (https and ssh reach the same repository;
// which one to use is a transport choice), the host is lowercased, and a
// trailing ".git" or "/" goes. The path keeps its case except on github.com,
// which treats owner and repository names case-insensitively. A port is kept:
// ssh on 2222 is a different server from ssh on 22.
//
// A local path is resolved against this process's working directory — the
// same anchor git clone uses, since Clone runs git without setting Dir — and
// through symlinks, because git records the path as typed (on macOS,
// /var/... and /private/var/... are one directory). ".git" is not trimmed
// there: /srv/thing and /srv/thing.git are two directories on disk. "file:"
// keeps a local key from ever equalling a host one. "" means unparseable.
func repoKey(u string) string {
	s := strings.TrimSpace(u)
	if s == "" {
		return ""
	}
	var host, path string
	switch {
	case strings.Contains(s, "://"):
		p, err := neturl.Parse(s)
		if err != nil {
			return ""
		}
		if p.Scheme == "file" {
			return localKey(p.Path)
		}
		host, path = p.Host, p.Path // Host keeps the port; User is dropped
	case isSCPLike(s):
		i := strings.IndexByte(s, ':')
		host, path = s[:i], s[i+1:]
		if at := strings.LastIndexByte(host, '@'); at >= 0 {
			host = host[at+1:]
		}
	default:
		return localKey(s)
	}
	host = strings.ToLower(host)
	path = strings.Trim(path, "/")
	path = strings.TrimRight(strings.TrimSuffix(path, ".git"), "/")
	if host == "" || path == "" {
		return ""
	}
	if host == "github.com" {
		path = strings.ToLower(path)
	}
	return host + "/" + path
}

// localKey is repoKey for a filesystem path: absolute, cleaned and, when it
// exists, with symlinks resolved.
func localKey(p string) string {
	if home, err := os.UserHomeDir(); err == nil && (p == "~" || strings.HasPrefix(p, "~/")) {
		p = filepath.Join(home, p[1:])
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return ""
	}
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		abs = real
	}
	return "file:" + abs
}
