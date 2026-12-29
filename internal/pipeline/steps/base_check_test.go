package steps

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kunchenguid/no-mistakes/internal/basemerge"
	"github.com/kunchenguid/no-mistakes/internal/config"
	"github.com/kunchenguid/no-mistakes/internal/pipeline"
	"github.com/kunchenguid/no-mistakes/internal/types"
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
	_, err := runMergeStep(t, dir, upstream, baseSHA, headSHA)
	return err
}

func runMergeStep(t *testing.T, dir, upstream, baseSHA, headSHA string) (*pipeline.StepOutcome, error) {
	t.Helper()
	sctx := newTestContextWithDBRecords(t, &mockAgent{name: "test"}, dir, baseSHA, headSHA, config.Commands{})
	sctx.Run.Branch = "refs/heads/feature"
	sctx.Repo.UpstreamURL = upstream
	outcome, err := (&RebaseStep{}).Execute(sctx)
	if err == nil && outcome != nil && outcome.Stop == "" {
		facts, ferr := sctx.DB.GetRunResumeFacts(sctx.Run.ID)
		if ferr == nil && facts != nil && facts.MergedHead != "" && facts.MergedHead != gitCmd(t, dir, "rev-parse", "HEAD") {
			t.Fatalf("recorded merged head %s is not the head", facts.MergedHead)
		}
	}
	return outcome, err
}

// A head that already contains the base is left exactly as pushed: nothing
// is created.
func TestMergeStep_UpToDateCreatesNothing(t *testing.T) {
	t.Parallel()
	dir, upstream, baseSHA, _ := baseCheckRepo(t, "base\n", "base\n")
	gitCmd(t, dir, "merge", "--no-edit", "origin/main")
	headSHA := gitCmd(t, dir, "rev-parse", "HEAD")
	outcome, err := runMergeStep(t, dir, upstream, baseSHA, headSHA)
	if err != nil || outcome == nil || outcome.Stop != "" {
		t.Fatalf("outcome = %+v, err = %v", outcome, err)
	}
	if got := gitCmd(t, dir, "rev-parse", "HEAD"); got != headSHA {
		t.Fatalf("an up-to-date head moved %s -> %s", headSHA, got)
	}
}

// A base that moved without conflicting is merged in by code alone: an
// ordinary two-parent merge commit on top of the pushed head, never a rebase.
func TestMergeStep_CleanMovedBaseIsMergedByCode(t *testing.T) {
	t.Parallel()
	dir, upstream, baseSHA, headSHA := baseCheckRepo(t, "base\n", "base\n")
	outcome, err := runMergeStep(t, dir, upstream, baseSHA, headSHA)
	if err != nil || outcome == nil || outcome.Stop != "" {
		t.Fatalf("outcome = %+v, err = %v", outcome, err)
	}
	head := gitCmd(t, dir, "rev-parse", "HEAD")
	parents := strings.Fields(gitCmd(t, dir, "rev-list", "--parents", "-n1", head))
	main := gitCmd(t, dir, "rev-parse", "origin/main")
	if len(parents) != 3 || parents[1] != headSHA || parents[2] != main {
		t.Fatalf("head %s parents = %v, want [%s %s]", head, parents[1:], headSHA, main)
	}
	if got := gitCmd(t, dir, "for-each-ref", "--format=%(objectname)", "refs/no-mistakes/merge/"); got != head {
		t.Fatalf("merge anchor = %q, want %s", got, head)
	}
	if status := gitStatusPorcelain(t, dir); status != "" {
		t.Fatalf("the merge left the worktree dirty: %s", status)
	}
}

// A conflict stops the run with the fixed flag, one finding per conflicting
// file, and leaves the head and the worktree exactly as pushed.
func TestMergeStep_ConflictStopsWithTheFlag(t *testing.T) {
	t.Parallel()
	dir, upstream, baseSHA, headSHA := baseCheckRepo(t, "main side\n", "feature side\n")
	outcome, err := runMergeStep(t, dir, upstream, baseSHA, headSHA)
	if err != nil || outcome == nil || !strings.HasPrefix(outcome.Stop, basemerge.Flag+":") {
		t.Fatalf("outcome = %+v, err = %v, want a %s stop", outcome, err, basemerge.Flag)
	}
	files, baseRef, ok := basemerge.Files(outcome.Findings)
	if !ok || baseRef != "origin/main" || len(files) != 1 || files[0] != "shared.txt" {
		t.Fatalf("Files = %v %q %v", files, baseRef, ok)
	}
	if got := gitCmd(t, dir, "rev-parse", "HEAD"); got != headSHA {
		t.Fatalf("a conflicted merge moved the head %s -> %s", headSHA, got)
	}
	if status := gitStatusPorcelain(t, dir); status != "" {
		t.Fatalf("a conflicted merge left the worktree dirty: %s", status)
	}
}

// The coding agent's own merge, resolved additively, passes: the head
// contains the base and nothing new is created.
func TestMergeStep_ResolvedConflictPasses(t *testing.T) {
	t.Parallel()
	dir, upstream, baseSHA, _ := baseCheckRepo(t, "main side\n", "feature side\n")
	resolveMerge(t, dir, "feature side\nmain side\n")
	headSHA := gitCmd(t, dir, "rev-parse", "HEAD")
	outcome, err := runMergeStep(t, dir, upstream, baseSHA, headSHA)
	if err != nil || outcome == nil || outcome.Stop != "" {
		t.Fatalf("outcome = %+v, err = %v", outcome, err)
	}
	if got := gitCmd(t, dir, "rev-parse", "HEAD"); got != headSHA {
		t.Fatalf("a resolved head moved %s -> %s", headSHA, got)
	}
}

// A resolution that left conflict markers stops again with the flag, naming
// the file and the line.
func TestMergeStep_MarkersLeftStopAgain(t *testing.T) {
	t.Parallel()
	dir, upstream, baseSHA, _ := baseCheckRepo(t, "main side\n", "feature side\n")
	resolveMerge(t, dir, "<<<<<<< HEAD\nfeature side\n=======\nmain side\n>>>>>>> origin/main\n")
	headSHA := gitCmd(t, dir, "rev-parse", "HEAD")
	outcome, err := runMergeStep(t, dir, upstream, baseSHA, headSHA)
	if err != nil || outcome == nil || !strings.HasPrefix(outcome.Stop, basemerge.Flag+":") || !strings.Contains(outcome.Stop, "conflict markers") {
		t.Fatalf("outcome = %+v, err = %v, want a marker stop", outcome, err)
	}
	f, perr := types.ParseFindingsJSON(outcome.Findings)
	if perr != nil || len(f.Items) != 1 || f.Items[0].File != "shared.txt" || f.Items[0].Line != 1 {
		t.Fatalf("findings = %+v, %v", f.Items, perr)
	}
}

// A conflict marker both parents already carry (a fixture, say) is not the
// merge's leftover.
func TestMergeStep_MarkerBothParentsCarryIsNotLeftover(t *testing.T) {
	t.Parallel()
	fixture := "=======\n"
	dir, upstream, baseSHA, _ := baseCheckRepo(t, fixture+"main side\n", fixture+"feature side\n")
	resolveMerge(t, dir, fixture+"feature side\nmain side\n")
	headSHA := gitCmd(t, dir, "rev-parse", "HEAD")
	outcome, err := runMergeStep(t, dir, upstream, baseSHA, headSHA)
	if err != nil || outcome == nil || outcome.Stop != "" {
		t.Fatalf("outcome = %+v, err = %v", outcome, err)
	}
}

// A head that does not contain the base (the agent committed without
// merging it) is merged again, and the same conflict stops the step again.
func TestMergeStep_BaseMissingConflictsAgain(t *testing.T) {
	t.Parallel()
	dir, upstream, baseSHA, _ := baseCheckRepo(t, "main side\n", "feature side\n")
	if err := os.WriteFile(filepath.Join(dir, "other.txt"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitCmd(t, dir, "add", "-A")
	gitCmd(t, dir, "commit", "-m", "not a merge")
	headSHA := gitCmd(t, dir, "rev-parse", "HEAD")
	outcome, err := runMergeStep(t, dir, upstream, baseSHA, headSHA)
	if err != nil || outcome == nil || !strings.HasPrefix(outcome.Stop, basemerge.Flag+":") {
		t.Fatalf("outcome = %+v, err = %v, want a %s stop", outcome, err, basemerge.Flag)
	}
}

// A base that moves after the Merge step is not merged again by Push: Push's
// dry merge passes a clean move and refuses a conflicting one.
func TestMergeStep_BaseMovingMidRunIsOnlyDryMergedAtPush(t *testing.T) {
	t.Parallel()
	dir, upstream, baseSHA, headSHA := baseCheckRepo(t, "base\n", "base\n")
	if _, err := runMergeStep(t, dir, upstream, baseSHA, headSHA); err != nil {
		t.Fatal(err)
	}
	merged := gitCmd(t, dir, "rev-parse", "HEAD")
	moveMain := func(content string) {
		t.Helper()
		other := t.TempDir()
		gitCmd(t, other, "clone", "-b", "main", upstream, ".")
		gitCmd(t, other, "config", "user.name", "test")
		gitCmd(t, other, "config", "user.email", "test@test.com")
		if err := os.WriteFile(filepath.Join(other, "feature.txt"), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		gitCmd(t, other, "add", "-A")
		gitCmd(t, other, "commit", "-m", "main moved again")
		gitCmd(t, other, "push", "origin", "main")
		gitCmd(t, dir, "fetch", "origin")
	}
	moveMain("feature\n")
	sctx := newTestContextWithDBRecords(t, &mockAgent{name: "test"}, dir, baseSHA, merged, config.Commands{})
	if err := checkMergesWithBase(sctx.Ctx, sctx, "origin/main"); err != nil {
		t.Fatalf("a clean moved base failed Push's dry merge: %v", err)
	}
	if got := gitCmd(t, dir, "rev-parse", "HEAD"); got != merged {
		t.Fatalf("Push's dry merge moved the head %s -> %s", merged, got)
	}
	moveMain("main again\n")
	if err := checkMergesWithBase(sctx.Ctx, sctx, "origin/main"); err == nil || !strings.Contains(err.Error(), "feature.txt") {
		t.Fatalf("err = %v, want a conflict naming feature.txt", err)
	}
}

// resolveMerge merges origin/main into the checked-out feature branch,
// resolving shared.txt to content, and commits the merge.
func resolveMerge(t *testing.T, dir, content string) {
	t.Helper()
	cmd := exec.Command("git", "merge", "--no-edit", "origin/main")
	cmd.Dir = dir
	_ = cmd.Run() // conflicts exit non-zero; the resolution below concludes it
	if err := os.WriteFile(filepath.Join(dir, "shared.txt"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	gitCmd(t, dir, "add", "-A")
	gitCmd(t, dir, "commit", "--no-edit")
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
