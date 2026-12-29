package steps

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kunchenguid/no-mistakes/internal/config"
	"github.com/kunchenguid/no-mistakes/internal/pipeline"
)

// R16: a head that diverged from its push branch's remote tip fails the base
// check and names the sync the coding agent must do; nothing is rebased onto or
// merged from any target, even one (the moved base) that would apply cleanly.
func TestRebaseStep_DivergedPushBranchFailsWithoutIntegratingAnything(t *testing.T) {
	t.Parallel()
	upstream := t.TempDir()
	gitCmd(t, upstream, "init", "--bare")

	dir := t.TempDir()
	gitCmd(t, dir, "init")
	gitCmd(t, dir, "config", "user.name", "test")
	gitCmd(t, dir, "config", "user.email", "test@test.com")
	gitCmd(t, dir, "checkout", "-b", "main")
	gitCmd(t, dir, "remote", "add", "origin", upstream)
	os.WriteFile(filepath.Join(dir, "shared.txt"), []byte("base\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "other.txt"), []byte("base\n"), 0o644)
	gitCmd(t, dir, "add", "-A")
	gitCmd(t, dir, "commit", "-m", "base commit")
	baseSHA := gitCmd(t, dir, "rev-parse", "HEAD")
	gitCmd(t, dir, "push", "origin", "main")

	// Create feature branch, push it to origin
	gitCmd(t, dir, "checkout", "-b", "feature")
	os.WriteFile(filepath.Join(dir, "shared.txt"), []byte("feature-origin\n"), 0o644)
	gitCmd(t, dir, "add", "-A")
	gitCmd(t, dir, "commit", "-m", "feature origin change")
	gitCmd(t, dir, "push", "origin", "feature")

	// Diverge local feature from origin/feature (conflicting change to shared.txt)
	gitCmd(t, dir, "reset", "--soft", "HEAD~1")
	os.WriteFile(filepath.Join(dir, "shared.txt"), []byte("feature-local\n"), 0o644)
	gitCmd(t, dir, "add", "-A")
	gitCmd(t, dir, "commit", "-m", "feature local change")
	headSHA := gitCmd(t, dir, "rev-parse", "HEAD")

	// Advance main with a non-conflicting change, push
	gitCmd(t, dir, "checkout", "main")
	os.WriteFile(filepath.Join(dir, "other.txt"), []byte("main update\n"), 0o644)
	gitCmd(t, dir, "add", "-A")
	gitCmd(t, dir, "commit", "-m", "main non-conflicting update")
	gitCmd(t, dir, "push", "origin", "main")
	gitCmd(t, dir, "checkout", "feature")

	ag := &mockAgent{name: "test"}
	sctx := newTestContextWithDBRecords(t, ag, dir, baseSHA, headSHA, config.Commands{})
	sctx.Run.Branch = "refs/heads/feature"
	sctx.Repo.UpstreamURL = upstream

	_, err := (&RebaseStep{}).Execute(sctx)
	if err == nil {
		t.Fatal("a head diverged from origin/feature passed the base check")
	}
	for _, want := range []string{"origin/feature", "no-mistakes axi sync"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error %q does not name %q", err, want)
		}
	}
	if len(ag.calls) != 0 {
		t.Fatalf("agent calls = %d, want none: no agent resolves a divergence", len(ag.calls))
	}
	if got := gitCmd(t, dir, "rev-parse", "HEAD"); got != headSHA {
		t.Fatalf("HEAD = %s, want %s untouched", got, headSHA)
	}
	// Nothing is integrated: neither the remote branch tip nor the moved base.
	if headLog := gitCmd(t, dir, "log", "--oneline"); strings.Contains(headLog, "main non-conflicting update") || strings.Contains(headLog, "feature origin change") {
		t.Fatalf("base check integrated a target into the head:\n%s", headLog)
	}
	if status := gitStatusPorcelain(t, dir); status != "" {
		t.Fatalf("expected clean worktree, got: %s", status)
	}
}

func TestRebaseStep_UsesConfiguredPRBaseBranch(t *testing.T) {
	t.Parallel()
	upstream := t.TempDir()
	gitCmd(t, upstream, "init", "--bare")

	dir := t.TempDir()
	gitCmd(t, dir, "init")
	gitCmd(t, dir, "config", "user.name", "test")
	gitCmd(t, dir, "config", "user.email", "test@test.com")
	gitCmd(t, dir, "checkout", "-b", "main")
	gitCmd(t, dir, "remote", "add", "origin", upstream)
	if err := os.WriteFile(filepath.Join(dir, "base.txt"), []byte("base\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitCmd(t, dir, "add", "-A")
	gitCmd(t, dir, "commit", "-m", "base")
	gitCmd(t, dir, "push", "origin", "main")

	// main adds the same path feature adds, with other content: dry-merging the
	// feature with main conflicts, with develop it does not.
	if err := os.WriteFile(filepath.Join(dir, "feature.txt"), []byte("main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitCmd(t, dir, "add", "-A")
	gitCmd(t, dir, "commit", "-m", "main integration")
	gitCmd(t, dir, "push", "origin", "main")

	gitCmd(t, dir, "checkout", "-b", "develop", "HEAD~1")
	if err := os.WriteFile(filepath.Join(dir, "develop.txt"), []byte("develop\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitCmd(t, dir, "add", "-A")
	gitCmd(t, dir, "commit", "-m", "develop integration")
	developSHA := gitCmd(t, dir, "rev-parse", "HEAD")
	gitCmd(t, dir, "push", "origin", "develop")

	gitCmd(t, dir, "checkout", "-b", "feature")
	if err := os.WriteFile(filepath.Join(dir, "feature.txt"), []byte("feature\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitCmd(t, dir, "add", "-A")
	gitCmd(t, dir, "commit", "-m", "feature")
	headSHA := gitCmd(t, dir, "rev-parse", "HEAD")

	sctx := newTestContextWithDBRecords(t, &mockAgent{name: "test"}, dir, developSHA, headSHA, config.Commands{})
	sctx.Run.Branch = "refs/heads/feature"
	sctx.Repo.UpstreamURL = upstream
	sctx.Config.PR.BaseBranch = "develop"

	outcome, err := (&RebaseStep{}).Execute(sctx)
	if err != nil {
		t.Fatalf("base check against configured develop failed (did it check forge default main?): %v", err)
	}
	if outcome.NeedsApproval {
		t.Fatalf("unexpected approval: %s", outcome.Findings)
	}
	if got := gitCmd(t, dir, "rev-parse", "HEAD"); got != headSHA {
		t.Fatalf("HEAD = %s, want %s untouched", got, headSHA)
	}
	if got := gitCmd(t, dir, "merge-base", "HEAD", "origin/develop"); got != developSHA {
		t.Fatalf("merge-base with configured base = %s, want develop %s", got, developSHA)
	}

	// The fixture is not vacuous: against the forge default the same head conflicts.
	sctx.Config.PR.BaseBranch = ""
	if outcome, err := (&RebaseStep{}).Execute(sctx); err != nil || outcome == nil || !strings.Contains(outcome.Stop, "merging origin/main") {
		t.Fatalf("outcome = %+v, err = %v, want the forge default main to conflict", outcome, err)
	}
}

// A fork-routed run checks the push branch's tip on the fork (fetched into the
// fork tracking ref), not the parent's origin/<branch>.
func TestRebaseStep_ForkChecksThePushBranchTipOnTheFork(t *testing.T) {
	t.Parallel()
	parent := t.TempDir()
	fork := t.TempDir()
	gitCmd(t, parent, "init", "--bare")
	gitCmd(t, fork, "init", "--bare")

	dir := t.TempDir()
	gitCmd(t, dir, "init")
	gitCmd(t, dir, "config", "user.name", "test")
	gitCmd(t, dir, "config", "user.email", "test@test.com")
	gitCmd(t, dir, "checkout", "-b", "main")
	gitCmd(t, dir, "remote", "add", "origin", parent)
	if err := os.WriteFile(filepath.Join(dir, "base.txt"), []byte("base\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitCmd(t, dir, "add", "-A")
	gitCmd(t, dir, "commit", "-m", "base")
	baseSHA := gitCmd(t, dir, "rev-parse", "HEAD")
	gitCmd(t, dir, "push", "origin", "main")
	gitCmd(t, dir, "push", fork, "main")

	gitCmd(t, dir, "checkout", "-b", "feature")
	gitCmd(t, dir, "push", "origin", "feature")
	gitCmd(t, dir, "push", fork, "feature")

	if err := os.WriteFile(filepath.Join(dir, "fork.txt"), []byte("fork\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitCmd(t, dir, "add", "-A")
	gitCmd(t, dir, "commit", "-m", "fork update")
	forkOnlySHA := gitCmd(t, dir, "rev-parse", "HEAD")
	gitCmd(t, dir, "push", fork, "feature")

	gitCmd(t, dir, "reset", "--hard", baseSHA)
	if err := os.WriteFile(filepath.Join(dir, "local.txt"), []byte("local\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitCmd(t, dir, "add", "-A")
	gitCmd(t, dir, "commit", "-m", "local update")
	headSHA := gitCmd(t, dir, "rev-parse", "HEAD")

	ag := &mockAgent{name: "test"}
	sctx := newTestContextWithDBRecords(t, ag, dir, baseSHA, headSHA, config.Commands{})
	sctx.Run.Branch = "refs/heads/feature"
	sctx.Repo.UpstreamURL = parent
	sctx.Repo.ForkURL = fork

	// origin/feature (the parent's) is an ancestor of the head; only the fork's
	// tip is not, so the refusal proves the fork's tip is what was checked.
	_, err := (&RebaseStep{}).Execute(sctx)
	trackingRef := forkBranchTrackingRef("feature")
	if err == nil || !strings.Contains(err.Error(), trackingRef) || !strings.Contains(err.Error(), "no-mistakes axi sync") {
		t.Fatalf("err = %v, want a refusal naming %s and axi sync", err, trackingRef)
	}
	if got := gitCmd(t, dir, "rev-parse", trackingRef); got != forkOnlySHA {
		t.Fatalf("%s = %s, want the fetched fork tip %s", trackingRef, got, forkOnlySHA)
	}
	if got := gitCmd(t, dir, "rev-parse", "HEAD"); got != headSHA {
		t.Fatalf("HEAD = %s, want %s untouched", got, headSHA)
	}
	if _, err := os.Stat(filepath.Join(dir, "fork.txt")); !os.IsNotExist(err) {
		t.Fatal("base check brought the fork-only commit into the head")
	}
}

func TestRebaseStep_LogFileNotVisibleToUser(t *testing.T) {
	t.Parallel()
	upstream := t.TempDir()
	gitCmd(t, upstream, "init", "--bare")

	dir := t.TempDir()
	gitCmd(t, dir, "init")
	gitCmd(t, dir, "config", "user.name", "test")
	gitCmd(t, dir, "config", "user.email", "test@test.com")
	gitCmd(t, dir, "checkout", "-b", "main")
	gitCmd(t, dir, "remote", "add", "origin", upstream)
	os.WriteFile(filepath.Join(dir, "f.txt"), []byte("content\n"), 0o644)
	gitCmd(t, dir, "add", "-A")
	gitCmd(t, dir, "commit", "-m", "init")
	sha := gitCmd(t, dir, "rev-parse", "HEAD")
	gitCmd(t, dir, "push", "origin", "main")

	// Feature branch with no upstream ref (will trigger fetch warning)
	gitCmd(t, dir, "checkout", "-b", "feature")
	os.WriteFile(filepath.Join(dir, "f2.txt"), []byte("feature\n"), 0o644)
	gitCmd(t, dir, "add", "-A")
	gitCmd(t, dir, "commit", "-m", "feature")
	headSHA := gitCmd(t, dir, "rev-parse", "HEAD")

	ag := &mockAgent{name: "test"}
	sctx := newTestContextWithDBRecords(t, ag, dir, sha, headSHA, config.Commands{})
	sctx.Run.Branch = "refs/heads/feature"
	sctx.Repo.UpstreamURL = upstream

	var userLogs []string
	var fileLogs []string
	sctx.Log = func(s string) { userLogs = append(userLogs, s) }
	sctx.LogFile = func(s string) { fileLogs = append(fileLogs, s) }

	step := &RebaseStep{}
	_, err := step.Execute(sctx)
	if err != nil {
		t.Fatal(err)
	}

	// Fetch warnings should go to file only, not user
	for _, log := range userLogs {
		if strings.Contains(log, "could not fetch") {
			t.Errorf("fetch warning leaked to user logs: %s", log)
		}
	}
	hasFileWarning := false
	for _, log := range fileLogs {
		if strings.Contains(log, "could not fetch") {
			hasFileWarning = true
		}
	}
	if !hasFileWarning {
		t.Error("expected fetch warning in file logs")
	}
}

// The base check never rewrites the head, so a moved base leaves an
// uncertified pipeline range exactly as recorded and still bindable.
func TestRebaseStep_MovedBaseLeavesTheUncertifiedRangeBindable(t *testing.T) {
	t.Parallel()
	upstream := t.TempDir()
	gitCmd(t, upstream, "init", "--bare")

	dir := t.TempDir()
	gitCmd(t, dir, "init")
	gitCmd(t, dir, "config", "user.name", "test")
	gitCmd(t, dir, "config", "user.email", "test@test.com")
	gitCmd(t, dir, "checkout", "-b", "main")
	gitCmd(t, dir, "remote", "add", "origin", upstream)
	os.WriteFile(filepath.Join(dir, "base.txt"), []byte("base\n"), 0o644)
	gitCmd(t, dir, "add", "-A")
	gitCmd(t, dir, "commit", "-m", "base commit")
	baseSHA := gitCmd(t, dir, "rev-parse", "HEAD")
	gitCmd(t, dir, "push", "origin", "main")

	gitCmd(t, dir, "checkout", "-b", "feature")
	os.WriteFile(filepath.Join(dir, "author.txt"), []byte("author\n"), 0o644)
	gitCmd(t, dir, "add", "-A")
	gitCmd(t, dir, "commit", "-m", "author")
	fromSHA := gitCmd(t, dir, "rev-parse", "HEAD")
	os.WriteFile(filepath.Join(dir, "fixer.txt"), []byte("fixer\n"), 0o644)
	gitCmd(t, dir, "add", "-A")
	gitCmd(t, dir, "commit", "-m", "fixer")
	toSHA := gitCmd(t, dir, "rev-parse", "HEAD")
	gitCmd(t, dir, "push", "origin", "feature")

	gitCmd(t, dir, "checkout", "main")
	os.WriteFile(filepath.Join(dir, "other.txt"), []byte("main update\n"), 0o644)
	gitCmd(t, dir, "add", "-A")
	gitCmd(t, dir, "commit", "-m", "main non-conflicting update")
	gitCmd(t, dir, "push", "origin", "main")
	gitCmd(t, dir, "checkout", "feature")

	ag := &mockAgent{name: "test"}
	sctx := newTestContextWithDBRecords(t, ag, dir, baseSHA, toSHA, config.Commands{})
	sctx.Run.Branch = "refs/heads/feature"
	sctx.Repo.UpstreamURL = upstream
	if err := sctx.DB.UpsertUncertifiedPipelineRange(sctx.Repo.ID, sctx.Run.Branch, fromSHA, toSHA, sctx.Run.ID); err != nil {
		t.Fatal(err)
	}

	if _, err := (&RebaseStep{}).Execute(sctx); err != nil {
		t.Fatal(err)
	}
	// The base is merged on top: the uncertified head stays the first parent,
	// never rewritten.
	if parent := gitCmd(t, dir, "rev-parse", "HEAD^1"); parent != toSHA {
		t.Fatalf("the merge's first parent = %s, want the uncertified head %s", parent, toSHA)
	}

	got, err := sctx.DB.GetUncertifiedPipelineRange(sctx.Repo.ID, sctx.Run.Branch)
	if err != nil {
		t.Fatal(err)
	}
	if got == nil || got.FromSHA != fromSHA || got.ToSHA != toSHA {
		t.Fatalf("uncertified range = %#v, want from=%s to=%s unchanged", got, fromSHA, toSHA)
	}

	bind := &pipeline.StepContext{
		Ctx:     sctx.Ctx,
		DB:      sctx.DB,
		Repo:    sctx.Repo,
		Run:     sctx.Run,
		WorkDir: dir,
	}
	pipeline.BindUncertifiedPipelineRange(bind)
	if bind.UncertifiedFromSHA != got.FromSHA || bind.UncertifiedToSHA != got.ToSHA {
		t.Fatalf("bind after the base check from=%q to=%q, want from=%q to=%q", bind.UncertifiedFromSHA, bind.UncertifiedToSHA, got.FromSHA, got.ToSHA)
	}
}

func TestRebaseStep_BaseFetchFailureFailsBeforeRewritingHead(t *testing.T) {
	t.Parallel()
	upstream := t.TempDir()
	gitCmd(t, upstream, "init", "--bare", "-b", "main")

	dir := t.TempDir()
	gitCmd(t, dir, "clone", upstream, ".")
	gitCmd(t, dir, "config", "user.name", "test")
	gitCmd(t, dir, "config", "user.email", "test@test.com")
	gitCmd(t, dir, "symbolic-ref", "HEAD", "refs/heads/main")
	if err := os.WriteFile(filepath.Join(dir, "base.txt"), []byte("base\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitCmd(t, dir, "add", "-A")
	gitCmd(t, dir, "commit", "-m", "base")
	baseSHA := gitCmd(t, dir, "rev-parse", "HEAD")
	gitCmd(t, dir, "push", "origin", "main")

	if err := os.WriteFile(filepath.Join(dir, "cached.txt"), []byte("cached\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitCmd(t, dir, "add", "-A")
	gitCmd(t, dir, "commit", "-m", "unverified cached base")
	gitCmd(t, dir, "update-ref", "refs/remotes/origin/main", "HEAD")

	gitCmd(t, dir, "checkout", "-b", "feature", baseSHA)
	if err := os.WriteFile(filepath.Join(dir, "feature.txt"), []byte("feature\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitCmd(t, dir, "add", "-A")
	gitCmd(t, dir, "commit", "-m", "feature")
	headSHA := gitCmd(t, dir, "rev-parse", "HEAD")

	sctx := newTestContextWithDBRecords(t, &mockAgent{name: "test"}, dir, baseSHA, headSHA, config.Commands{})
	sctx.Repo.UpstreamURL = filepath.Join(t.TempDir(), "does-not-exist")
	sctx.Repo.URLsVerified = true

	if _, err := (&RebaseStep{}).Execute(sctx); err == nil {
		t.Fatal("base check succeeded, want the base-branch fetch failure to fail the step")
	}
	if got := gitCmd(t, dir, "rev-parse", "HEAD"); got != headSHA {
		t.Fatalf("HEAD = %s, want %s untouched", got, headSHA)
	}
	run, err := sctx.DB.GetRun(sctx.Run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if run.HeadSHA != headSHA {
		t.Fatalf("persisted head = %s, want %s untouched", run.HeadSHA, headSHA)
	}
}

// Once a fast-forward is persisted, nothing may fetch again: the step must
// complete from the refs it already fetched even if the upstream goes away.
func TestRebaseStep_BaseUnreachableAfterFastForwardStillCompletesTheStep(t *testing.T) {
	t.Parallel()
	upstreamParent := t.TempDir()
	upstream := filepath.Join(upstreamParent, "upstream.git")
	gitCmd(t, upstreamParent, "init", "--bare", upstream)

	dir := t.TempDir()
	gitCmd(t, dir, "init")
	gitCmd(t, dir, "config", "user.name", "test")
	gitCmd(t, dir, "config", "user.email", "test@test.com")
	gitCmd(t, dir, "checkout", "-b", "main")
	gitCmd(t, dir, "remote", "add", "origin", upstream)
	if err := os.WriteFile(filepath.Join(dir, "shared.txt"), []byte("base content\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitCmd(t, dir, "add", "-A")
	gitCmd(t, dir, "commit", "-m", "base commit")
	baseSHA := gitCmd(t, dir, "rev-parse", "HEAD")
	gitCmd(t, dir, "push", "origin", "main")

	gitCmd(t, dir, "checkout", "-b", "feature")
	if err := os.WriteFile(filepath.Join(dir, "shared.txt"), []byte("feature change\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitCmd(t, dir, "add", "-A")
	gitCmd(t, dir, "commit", "-m", "feature change")
	headSHA := gitCmd(t, dir, "rev-parse", "HEAD")
	// The published branch is one commit ahead of the pushed head, so the base
	// check fast-forwards to it.
	if err := os.WriteFile(filepath.Join(dir, "docs.txt"), []byte("docs\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitCmd(t, dir, "add", "-A")
	gitCmd(t, dir, "commit", "-m", "earlier run's docs")
	tipSHA := gitCmd(t, dir, "rev-parse", "HEAD")
	gitCmd(t, dir, "push", "origin", "feature")
	gitCmd(t, dir, "reset", "--hard", headSHA)

	gitCmd(t, dir, "checkout", "main")
	if err := os.WriteFile(filepath.Join(dir, "main.txt"), []byte("main change\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitCmd(t, dir, "add", "-A")
	gitCmd(t, dir, "commit", "-m", "main update")
	gitCmd(t, dir, "push", "origin", "main")
	gitCmd(t, dir, "checkout", "feature")

	sctx := newTestContextWithDBRecords(t, &mockAgent{name: "test"}, dir, baseSHA, headSHA, config.Commands{})
	sctx.Run.Branch = "refs/heads/feature"
	sctx.Repo.UpstreamURL = upstream
	// The upstream becomes unreachable the moment the fast-forwarded head is
	// persisted: any fetch after that would now fail.
	logLine := sctx.Log
	sctx.Log = func(line string) {
		logLine(line)
		if strings.HasPrefix(line, "updated head SHA to ") {
			if err := os.Rename(upstream, upstream+".gone"); err != nil {
				t.Errorf("make upstream unreachable: %v", err)
			}
		}
	}

	if _, err := (&RebaseStep{}).Execute(sctx); err != nil {
		t.Fatalf("base check failed after HEAD was fast-forwarded and persisted: %v", err)
	}
	// Fast-forwarded to the tip, then the moved base merged on top of it.
	if got := gitCmd(t, dir, "rev-parse", "HEAD^1"); got != tipSHA {
		t.Fatalf("HEAD^1 = %s, want the fast-forwarded tip %s", got, tipSHA)
	}
	head := gitCmd(t, dir, "rev-parse", "HEAD")
	run, err := sctx.DB.GetRun(sctx.Run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if run.HeadSHA != head {
		t.Fatalf("persisted head = %s, want the merged head %s", run.HeadSHA, head)
	}
}
