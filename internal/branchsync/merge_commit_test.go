package branchsync

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kunchenguid/no-mistakes/internal/basemerge"
	"github.com/kunchenguid/no-mistakes/internal/db"
	"github.com/kunchenguid/no-mistakes/internal/types"
)

type mergeCommitFixture struct {
	service *Service
	db      *db.DB
	run     *db.Run
	local   string
	merged  string
}

// newMergeCommitFixture is an operator branch at "submitted" whose active run
// is parked after its Merge step merged a moved main into it, in a gate that
// anchors that merge commit.
func newMergeCommitFixture(t *testing.T) *mergeCommitFixture {
	t.Helper()
	root := t.TempDir()
	local := filepath.Join(root, "operator")
	mustRun(t, root, "init", "-b", "main", local)
	mustRun(t, local, "config", "core.autocrlf", "false")
	configureIdentity(t, local)
	mustWrite(t, filepath.Join(local, "file.txt"), "base\n")
	mustRun(t, local, "add", "file.txt")
	mustRun(t, local, "commit", "-m", "base")
	mustWrite(t, filepath.Join(local, "main.txt"), "main moved\n")
	mustRun(t, local, "add", "main.txt")
	mustRun(t, local, "commit", "-m", "main moved")
	mustRun(t, local, "checkout", "-b", "feature", "HEAD~1")
	mustWrite(t, filepath.Join(local, "feature.txt"), "feature\n")
	mustRun(t, local, "add", "feature.txt")
	mustRun(t, local, "commit", "-m", "feature")
	submitted := mustRun(t, local, "rev-parse", "HEAD")

	gate := filepath.Join(root, "gate.git")
	mustRun(t, root, "-c", "core.autocrlf=false", "clone", "--bare", local, gate)
	mustRun(t, gate, "config", "core.autocrlf", "false")
	work := filepath.Join(root, "run")
	mustRun(t, gate, "worktree", "add", "--detach", work, submitted)
	configureIdentity(t, work)
	mustRun(t, work, "merge", "--no-ff", "--no-edit", "main")
	merged := mustRun(t, work, "rev-parse", "HEAD")

	database, err := db.Open(filepath.Join(root, "state.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	repo, err := database.InsertRepo(local, "https://example.com/o/r.git", "main")
	if err != nil {
		t.Fatal(err)
	}
	run, err := database.InsertRun(repo.ID, "feature", submitted, "base")
	if err != nil {
		t.Fatal(err)
	}
	mustRun(t, work, "update-ref", basemerge.Ref(run.ID), merged)
	if err := database.UpdateRunStatus(run.ID, types.RunRunning); err != nil {
		t.Fatal(err)
	}
	if err := database.RecordRunResumeFacts(run.ID, "cfg", "[]"); err != nil {
		t.Fatal(err)
	}
	if err := database.UpdateRunHeadSHA(run.ID, merged); err != nil {
		t.Fatal(err)
	}
	if err := database.SetRunMergedHead(run.ID, merged); err != nil {
		t.Fatal(err)
	}
	return &mergeCommitFixture{service: &Service{DB: database, Repo: repo, WorkDir: local, GateDir: gate}, db: database, run: run, local: local, merged: merged}
}

// A clean operator branch at the submitted head is fast-forwarded to the
// merge commit; a second call finds it present.
func TestTakeMergeCommit_FastForwardsACleanBranch(t *testing.T) {
	t.Parallel()
	f := newMergeCommitFixture(t)
	res := f.service.TakeMergeCommit(context.Background(), f.run.ID)
	if res == nil || res.Status != MergeCommitTaken {
		t.Fatalf("result = %+v, want taken", res)
	}
	if got := mustRun(t, f.local, "rev-parse", "HEAD"); got != f.merged {
		t.Fatalf("HEAD = %s, want the merge commit %s", got, f.merged)
	}
	if res := f.service.TakeLatestMergeCommit(context.Background()); res == nil || res.Status != MergeCommitPresent {
		t.Fatalf("second call = %+v, want already present", res)
	}
}

// Uncommitted work is never touched: the branch stays put and the result
// says why.
func TestTakeMergeCommit_DirtyWorktreeIsLeftAlone(t *testing.T) {
	t.Parallel()
	f := newMergeCommitFixture(t)
	before := mustRun(t, f.local, "rev-parse", "HEAD")
	mustWrite(t, filepath.Join(f.local, "feature.txt"), "uncommitted\n")
	res := f.service.TakeMergeCommit(context.Background(), f.run.ID)
	if res == nil || res.Status != MergeCommitNotTaken || !strings.Contains(res.Reason, "not clean") {
		t.Fatalf("result = %+v, want not taken for a dirty worktree", res)
	}
	if got := mustRun(t, f.local, "rev-parse", "HEAD"); got != before {
		t.Fatalf("HEAD moved %s -> %s", before, got)
	}
	if got := mustRun(t, f.local, "status", "--porcelain"); !strings.Contains(got, "feature.txt") {
		t.Fatalf("the uncommitted change is gone: %q", got)
	}
}

// A branch with a commit of its own past the submitted head cannot
// fast-forward: nothing changes.
func TestTakeMergeCommit_LocalCommitsRefuseTheMove(t *testing.T) {
	t.Parallel()
	f := newMergeCommitFixture(t)
	mustWrite(t, filepath.Join(f.local, "more.txt"), "more\n")
	mustRun(t, f.local, "add", "more.txt")
	mustRun(t, f.local, "commit", "-m", "more")
	before := mustRun(t, f.local, "rev-parse", "HEAD")
	res := f.service.TakeMergeCommit(context.Background(), f.run.ID)
	if res == nil || res.Status != MergeCommitNotTaken || !strings.Contains(res.Reason, "does not contain") {
		t.Fatalf("result = %+v, want not taken", res)
	}
	if got := mustRun(t, f.local, "rev-parse", "HEAD"); got != before {
		t.Fatalf("HEAD moved %s -> %s", before, got)
	}
}

// A run whose Merge step made no merge commit reports nothing.
func TestTakeMergeCommit_NoMergeReportsNothing(t *testing.T) {
	t.Parallel()
	f := newMergeCommitFixture(t)
	if err := f.db.SetRunMergedHead(f.run.ID, ""); err != nil {
		t.Fatal(err)
	}
	if res := f.service.TakeMergeCommit(context.Background(), f.run.ID); res != nil {
		t.Fatalf("result = %+v, want nil", res)
	}
}

// A run parked after its Merge step's clean merge holds no pipeline work:
// once the worker has the merge commit, branch custody lets a fix committed on
// top start the next run. A head moved by any other commit still blocks.
func TestInspect_HeadThatIsOnlyTheMergeCommitHoldsNoPipelineWork(t *testing.T) {
	t.Parallel()
	f := newMergeCommitFixture(t)
	if res := f.service.TakeMergeCommit(context.Background(), f.run.ID); res == nil || res.Status != MergeCommitTaken {
		t.Fatalf("take = %+v", res)
	}
	state := f.service.InspectCached(context.Background())
	if state.State != StatePipelineOwned || !state.Pipeline.OnlyMergeCommit || !RunHoldsNoPipelineWork(state) {
		t.Fatalf("state = %+v, want an active run that holds no pipeline work", state)
	}
	if err := f.db.UpdateRunHeadSHA(f.run.ID, "docs-commit"); err != nil {
		t.Fatal(err)
	}
	state = f.service.InspectCached(context.Background())
	if state.Pipeline.OnlyMergeCommit || RunHoldsNoPipelineWork(state) {
		t.Fatalf("state = %+v, want a head moved by another commit to hold pipeline work", state)
	}
}
