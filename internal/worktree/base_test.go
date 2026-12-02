package worktree

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Where a created branch starts (OpRequest.Base / Trunk / DevBranch). These run
// real git because the rules that matter are git's: which refs exist, and how
// a bare name resolves when a tag shares it.

// git runs one git command in dir with a fixed identity and returns its
// trimmed stdout, failing the test on error.
func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=cats", "GIT_AUTHOR_EMAIL=cats@example.invalid",
		"GIT_COMMITTER_NAME=cats", "GIT_COMMITTER_EMAIL=cats@example.invalid")
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git %v: %v", args, err)
	}
	return strings.TrimSpace(string(out))
}

// commit adds one commit on whatever dir has checked out and returns its sha.
func commit(t *testing.T, dir, msg string) string {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, "f.txt"), []byte(msg+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, dir, "commit", "-q", "-am", msg)
	return gitIn(t, dir, "rev-parse", "HEAD")
}

// featureRepo is testRepo with HEAD moved onto a feature branch one commit
// ahead of main — the shape that tells "started from the trunk" apart from
// "started from HEAD". It returns the repo and the two tips.
func featureRepo(t *testing.T) (repo, mainSHA, featureSHA string) {
	t.Helper()
	repo = testRepo(t)
	mainSHA = gitIn(t, repo, "rev-parse", "HEAD")
	gitIn(t, repo, "checkout", "-q", "-b", "feature")
	featureSHA = commit(t, repo, "feature work")
	return repo, mainSHA, featureSHA
}

// createdAt creates a worktree with req's base fields and returns the commit
// the new branch's checkout sits on, failing on any error.
func createdAt(t *testing.T, repo string, req OpRequest) (OpResult, string) {
	t.Helper()
	req.Op, req.Cwd, req.Root = OpCreate, repo, t.TempDir()
	if req.Branch == "" {
		req.Branch = "wt/new"
	}
	res := Do(req)
	if res.Error != "" {
		t.Fatalf("create %+v: %s", req, res.Error)
	}
	return res, gitIn(t, res.Path, "rev-parse", "HEAD")
}

// No base fields is HEAD — what every request meant before bases existed, and
// so what an older catway still gets from a newer cathost.
func TestCreateWithNoBaseFieldsStartsAtHEAD(t *testing.T) {
	repo, _, feature := featureRepo(t)
	res, at := createdAt(t, repo, OpRequest{})
	if at != feature || res.Base != "HEAD" {
		t.Fatalf("started at %s (base %q), want HEAD %s", at, res.Base, feature)
	}
}

// Trunk with nothing configured finds main, even while the pane sits on a
// feature branch ahead of it.
func TestCreateTrunkStartsAtMain(t *testing.T) {
	repo, mainSHA, _ := featureRepo(t)
	res, at := createdAt(t, repo, OpRequest{Trunk: true})
	if at != mainSHA || res.Base != "main" {
		t.Fatalf("started at %s (base %q), want main %s", at, res.Base, mainSHA)
	}
}

// A repository that still calls its trunk master is found too.
func TestCreateTrunkFindsMaster(t *testing.T) {
	repo, mainSHA, _ := featureRepo(t)
	gitIn(t, repo, "branch", "-m", "main", "master")
	res, at := createdAt(t, repo, OpRequest{Trunk: true})
	if at != mainSHA || res.Base != "master" {
		t.Fatalf("started at %s (base %q), want master %s", at, res.Base, mainSHA)
	}
}

// With neither main nor master, HEAD is the only start point certain to mean
// something — automatic must not fail a create the old behaviour would make.
func TestCreateTrunkWithoutMainOrMasterFallsBackToHEAD(t *testing.T) {
	repo, _, feature := featureRepo(t)
	gitIn(t, repo, "branch", "-D", "main")
	res, at := createdAt(t, repo, OpRequest{Trunk: true})
	if at != feature || res.Base != "HEAD" {
		t.Fatalf("started at %s (base %q), want HEAD %s", at, res.Base, feature)
	}
}

// A configured development branch wins over main.
func TestCreateTrunkUsesTheConfiguredDevBranch(t *testing.T) {
	repo, _, _ := featureRepo(t)
	gitIn(t, repo, "checkout", "-q", "-b", "develop", "main")
	develop := commit(t, repo, "develop work")
	gitIn(t, repo, "checkout", "-q", "feature")
	res, at := createdAt(t, repo, OpRequest{Trunk: true, DevBranch: "develop"})
	if at != develop || res.Base != "develop" {
		t.Fatalf("started at %s (base %q), want develop %s", at, res.Base, develop)
	}
}

// A configured branch the repository does not have fails, naming the fix, and
// leaves nothing on disk — no quiet fallback to a branch nobody asked for.
func TestCreateMissingDevBranchFailsCleanly(t *testing.T) {
	repo, _, _ := featureRepo(t)
	root := t.TempDir()
	res := Do(OpRequest{Op: OpCreate, Cwd: repo, Root: root, Branch: "wt/new", Trunk: true, DevBranch: "develop"})
	if !strings.Contains(res.Error, "development branch develop does not exist") {
		t.Fatalf("create = %+v, want a missing-branch refusal", res)
	}
	if entries, _ := os.ReadDir(root); len(entries) != 0 {
		t.Fatalf("a refused create left %v under the worktree root", entries)
	}
	// The list still answers; only its base is unknown.
	listed := Do(OpRequest{Op: OpList, Cwd: repo, Root: root, Trunk: true, DevBranch: "develop"})
	if listed.Error != "" || listed.Base != "" {
		t.Fatalf("list = %+v, want entries and no base", listed)
	}
}

// An explicit base wins over the trunk — "HEAD" is how a caller asks for the
// old behaviour — and is reported as given.
func TestCreateExplicitBaseWins(t *testing.T) {
	repo, _, feature := featureRepo(t)
	res, at := createdAt(t, repo, OpRequest{Base: "HEAD", Trunk: true, DevBranch: "develop"})
	if at != feature || res.Base != "HEAD" {
		t.Fatalf("started at %s (base %q), want HEAD %s", at, res.Base, feature)
	}
}

// A base is a positional argument to `git worktree add`, so one spelled like
// an option is refused before git sees it.
func TestCreateRefusesAnOptionShapedBase(t *testing.T) {
	repo := testRepo(t)
	res := Do(OpRequest{Op: OpCreate, Cwd: repo, Root: t.TempDir(), Branch: "wt/new", Base: "--detach"})
	if !strings.Contains(res.Error, "invalid base") {
		t.Fatalf("create = %+v, want the base refused", res)
	}
}

// git resolves a bare name against refs/tags before refs/heads, so a tag that
// shares the trunk's name must not become the base: the trunk is passed as
// refs/heads/<name>.
func TestCreateTrunkIgnoresATagOfTheSameName(t *testing.T) {
	repo, mainSHA, feature := featureRepo(t)
	gitIn(t, repo, "tag", "main", feature) // a "main" tag on the feature tip
	_, at := createdAt(t, repo, OpRequest{Trunk: true})
	if at != mainSHA {
		t.Fatalf("started at %s, want the main BRANCH %s (the tag is on %s)", at, mainSHA, feature)
	}
}

// list reports the base a create with the same fields would use — the
// dialog's "from" line — by the same resolution.
func TestListReportsTheDefaultBase(t *testing.T) {
	repo, _, _ := featureRepo(t)
	for _, tc := range []struct {
		req  OpRequest
		want string
	}{
		{OpRequest{}, "HEAD"},
		{OpRequest{Trunk: true}, "main"},
		{OpRequest{Trunk: true, Base: "feature"}, "feature"},
	} {
		tc.req.Op, tc.req.Cwd = OpList, repo
		if got := Do(tc.req); got.Error != "" || got.Base != tc.want {
			t.Errorf("list %+v = base %q (err %q), want %q", tc.req, got.Base, got.Error, tc.want)
		}
	}
}
