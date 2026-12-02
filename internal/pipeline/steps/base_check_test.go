package steps

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kunchenguid/no-mistakes/internal/config"
)

// baseCheckRepo builds an origin with main and a pushed feature branch, then
// returns the local clone checked out on feature, the base SHA, and the head.
// mainChange and featureChange are the contents each side writes to shared.txt
// after the fork point; equal contents never conflict.
func baseCheckRepo(t *testing.T, mainChange, featureChange string) (dir, upstream, baseSHA, headSHA string) {
	t.Helper()
	upstream = t.TempDir()
	gitCmd(t, upstream, "init", "--bare")
	dir = t.TempDir()
	gitCmd(t, dir, "init")
	gitCmd(t, dir, "config", "user.name", "test")
	gitCmd(t, dir, "config", "user.email", "test@test.com")
	gitCmd(t, dir, "checkout", "-b", "main")
	gitCmd(t, dir, "remote", "add", "origin", upstream)
	write := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("shared.txt", "base\n")
	gitCmd(t, dir, "add", "-A")
	gitCmd(t, dir, "commit", "-m", "base")
	baseSHA = gitCmd(t, dir, "rev-parse", "HEAD")
	gitCmd(t, dir, "push", "origin", "main")

	gitCmd(t, dir, "checkout", "-b", "feature")
	write("shared.txt", featureChange)
	write("feature.txt", "feature\n")
	gitCmd(t, dir, "add", "-A")
	gitCmd(t, dir, "commit", "-m", "feature")
	gitCmd(t, dir, "push", "origin", "feature")
	headSHA = gitCmd(t, dir, "rev-parse", "HEAD")

	gitCmd(t, dir, "checkout", "main")
	write("shared.txt", mainChange)
	write("main.txt", "main\n")
	gitCmd(t, dir, "add", "-A")
	gitCmd(t, dir, "commit", "-m", "main moved")
	gitCmd(t, dir, "push", "origin", "main")
	gitCmd(t, dir, "checkout", "feature")
	return dir, upstream, baseSHA, headSHA
}

func runBaseCheck(t *testing.T, dir, upstream, baseSHA, headSHA string) error {
	t.Helper()
	sctx := newTestContextWithDBRecords(t, &mockAgent{name: "test"}, dir, baseSHA, headSHA, config.Commands{})
	sctx.Run.Branch = "refs/heads/feature"
	sctx.Repo.UpstreamURL = upstream
	_, err := (&RebaseStep{}).Execute(sctx)
	return err
}

// R16: No Mistakes never merges or rebases the base into the change. A base
// that moved without conflicting leaves the coding agent's head exactly as
// pushed.
func TestBaseCheck_CleanMovedBaseLeavesTheHeadUntouched(t *testing.T) {
	t.Parallel()
	dir, upstream, baseSHA, headSHA := baseCheckRepo(t, "base\n", "base\n")
	if err := runBaseCheck(t, dir, upstream, baseSHA, headSHA); err != nil {
		t.Fatalf("clean base check failed: %v", err)
	}
	if got := gitCmd(t, dir, "rev-parse", "HEAD"); got != headSHA {
		t.Fatalf("base check moved the head %s -> %s", headSHA, got)
	}
	if log := gitCmd(t, dir, "log", "--oneline"); strings.Contains(log, "main moved") {
		t.Fatalf("base check brought main into the change:\n%s", log)
	}
}

// A conflict with the base fails the run, names the conflicted file, and tells
// the coding agent to merge the base itself; the worktree is left as pushed.
func TestBaseCheck_ConflictWithTheBaseFailsAndNamesTheFix(t *testing.T) {
	t.Parallel()
	dir, upstream, baseSHA, headSHA := baseCheckRepo(t, "main side\n", "feature side\n")
	err := runBaseCheck(t, dir, upstream, baseSHA, headSHA)
	if err == nil {
		t.Fatal("a conflict with the base passed the base check")
	}
	for _, want := range []string{"merge conflict with origin/main", "shared.txt", "merge origin/main into your branch"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error %q does not contain %q", err, want)
		}
	}
	if got := gitCmd(t, dir, "rev-parse", "HEAD"); got != headSHA {
		t.Fatalf("a failed base check moved the head %s -> %s", headSHA, got)
	}
	if status := gitStatusPorcelain(t, dir); status != "" {
		t.Fatalf("a failed base check left the worktree dirty: %s", status)
	}
}

// The push branch's remote tip holding commits the head lacks (an earlier
// run's Document edits the coding agent never synced) fails the run instead of
// rebasing the head onto it.
func TestBaseCheck_UnsyncedRemoteBranchCommitsFailInsteadOfRebasing(t *testing.T) {
	t.Parallel()
	dir, upstream, baseSHA, _ := baseCheckRepo(t, "base\n", "base\n")
	// The pipeline's earlier Document commit, on the remote only.
	gitCmd(t, dir, "commit", "--allow-empty", "-m", "docs edit")
	gitCmd(t, dir, "push", "origin", "feature")
	gitCmd(t, dir, "reset", "--hard", "HEAD~1")
	if err := os.WriteFile(filepath.Join(dir, "more.txt"), []byte("more\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitCmd(t, dir, "add", "-A")
	gitCmd(t, dir, "commit", "-m", "crewmate fix without sync")
	headSHA := gitCmd(t, dir, "rev-parse", "HEAD")
	gitCmd(t, dir, "fetch", "origin")

	err := runBaseCheck(t, dir, upstream, baseSHA, headSHA)
	if err == nil || !strings.Contains(err.Error(), "no-mistakes axi sync") {
		t.Fatalf("err = %v, want a refusal naming axi sync", err)
	}
	if got := gitCmd(t, dir, "rev-parse", "HEAD"); got != headSHA {
		t.Fatalf("base check rewrote the head %s -> %s", headSHA, got)
	}
}
