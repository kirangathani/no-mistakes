//go:build e2e

package e2e

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kunchenguid/no-mistakes/internal/types"
)

// These journeys drive the base check (the rebase step, which integrates
// nothing) through the real binary: a real gate, a real daemon, a real base
// branch that moved, and a real remote. The unit tests in
// internal/pipeline/steps/base_check_test.go drive the step in isolation; what
// only a journey can show is the head the pipeline actually PUBLISHES, and that
// a remote which refuses to have its branch rewritten accepts it.

// harnessRepoConfigWithExtra rebuilds the harness's default-branch
// .no-mistakes.yaml with extra appended, for journeys that set a trusted-only
// field the way a maintainer does: committed on the default branch.
func harnessRepoConfigWithExtra(extra string) string {
	return "ignore_patterns:\n  - '*.generated.go'\n  - 'vendor/**'\nallow_repo_commands: true\n" + extra
}

// commitTrustedRepoConfig commits a .no-mistakes.yaml on main and pushes it to
// origin, which is where the daemon reads the trusted copy from.
func commitTrustedRepoConfig(t *testing.T, h *Harness, extra string) {
	t.Helper()
	h.CommitChange("main", ".no-mistakes.yaml", harnessRepoConfigWithExtra(extra), "set trusted repo config")
	if out, err := h.runGit(context.Background(), h.WorkDir, "push", "origin", "main"); err != nil {
		t.Fatalf("push trusted repo config: %v\n%s", err, out)
	}
}

// initFromOwnWorktree runs `no-mistakes init` off a branch of its own so the
// journey's feature branch is never the one init was standing on.
func initFromOwnWorktree(t *testing.T, h *Harness, name string) {
	t.Helper()
	h.CommitChange(name, name+".txt", "init\n", "seed "+name)
	wt := h.AddWorktree(name)
	if out, err := h.RunInDir(wt, "init"); err != nil {
		t.Fatalf("init: %v\n%s", err, out)
	}
}

// advanceMain moves the default branch under the gated branch and publishes it.
func advanceMain(t *testing.T, h *Harness, path, content, message string) string {
	t.Helper()
	sha := h.CommitChange("main", path, content, message)
	if out, err := h.runGit(context.Background(), h.WorkDir, "push", "origin", "main"); err != nil {
		t.Fatalf("advance origin/main: %v\n%s", err, out)
	}
	return sha
}

func gitIn(t *testing.T, h *Harness, dir string, args ...string) string {
	t.Helper()
	out, err := h.runGit(context.Background(), dir, args...)
	if err != nil {
		t.Fatalf("git %v in %s: %v\n%s", args, dir, err, out)
	}
	return strings.TrimSpace(string(out))
}

func isAncestorIn(t *testing.T, h *Harness, dir, ancestor, descendant string) bool {
	t.Helper()
	_, err := h.runGit(context.Background(), dir, "merge-base", "--is-ancestor", ancestor, descendant)
	return err == nil
}

// parentsOf returns a commit's parent SHAs in order.
func parentsOf(t *testing.T, h *Harness, dir, rev string) []string {
	t.Helper()
	fields := strings.Fields(gitIn(t, h, dir, "rev-list", "--parents", "-n", "1", rev))
	if len(fields) == 0 {
		t.Fatalf("no commit for %s in %s", rev, dir)
	}
	return fields[1:]
}

// TestBaseCheckPublishesTheSubmittedHeadOverAMovedBaseJourney is the clean
// path. The base moved under the branch without conflicting, so the base check
// passes and the head the pipeline publishes is exactly the head the operator
// submitted: nothing is rebased or merged in. The remote refuses any
// non-fast-forward update to the branch, so a rewrite could not have landed.
func TestBaseCheckPublishesTheSubmittedHeadOverAMovedBaseJourney(t *testing.T) {
	h := NewHarness(t, SetupOpts{Agent: "claude"})
	initFromOwnWorktree(t, h, "init-moved-base")

	const branch = "feature/moved-base"
	submitted := h.CommitChange(branch, "feature.txt", "feature work\n", "add feature work")

	// Publish the branch first, so the pipeline's own publication is an UPDATE
	// to an existing remote branch - the case an open PR is in - and forbid the
	// remote from accepting a rewrite of it.
	if out, err := h.runGit(context.Background(), h.WorkDir, "push", "origin", branch); err != nil {
		t.Fatalf("pre-publish %s: %v\n%s", branch, err, out)
	}
	gitIn(t, h, h.UpstreamDir, "config", "receive.denyNonFastForwards", "true")

	mainSHA := advanceMain(t, h, "main-advance.txt", "main advanced\n", "advance main under the branch")
	h.Checkout(branch)
	h.PushToGate(branch)

	run := h.WaitForRun(branch, 90*time.Second)
	if run.Status != types.RunCompleted {
		t.Fatalf("moved-base run did not complete: status=%s error=%v", run.Status, deref(run.Error))
	}
	published := h.UpstreamBranchSHA(branch)
	if published != submitted || run.HeadSHA != submitted {
		t.Fatalf("base check changed the head: published %s, run head %s, want submitted %s", published, run.HeadSHA, submitted)
	}
	if isAncestorIn(t, h, h.UpstreamDir, mainSHA, published) {
		t.Fatalf("the moved base %s was integrated into the published head %s", mainSHA, published)
	}
	logPath := filepath.Join(h.NMHome, "logs", run.ID, "rebase.log")
	logData, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("read base check log: %v", err)
	}
	if !strings.Contains(string(logData), "merges cleanly with origin/main") {
		t.Fatalf("base check log does not record the dry merge:\n%s", logData)
	}
}

// TestBaseCheckConflictFailsTheRunJourney is the conflict path. The pipeline
// runs no conflict resolver and merges nothing: the base check fails the run
// naming the conflicting file, nothing is published, and no agent is asked.
// The coding agent then merges the moved base itself and re-submits, and the
// new run publishes exactly the agent's two-parent commit.
func TestBaseCheckConflictFailsTheRunJourney(t *testing.T) {
	h := NewHarness(t, SetupOpts{Agent: "claude"})
	initFromOwnWorktree(t, h, "init-base-conflict")

	const branch = "feature/base-conflict"
	advanceMain(t, h, "shared.txt", "base\n", "add the shared file")
	submitted := h.CommitChange(branch, "shared.txt", "base\nfeature change\n", "change the shared file on the branch")
	mainSHA := advanceMain(t, h, "shared.txt", "base\nmain change\n", "change the shared file on main")
	h.Checkout(branch)
	h.PushToGate(branch)

	failed := h.WaitForRun(branch, 90*time.Second)
	if failed.Status != types.RunFailed {
		t.Fatalf("conflicting run status = %s, want failed (error=%v)", failed.Status, deref(failed.Error))
	}
	step, ok := findStep(failed.Steps, types.StepRebase)
	if !ok || step.Status != types.StepStatusFailed {
		t.Fatalf("base check step = %+v, want failed", step)
	}
	for _, want := range []string{"merge conflict with origin/main", "shared.txt"} {
		if step.Error == nil || !strings.Contains(*step.Error, want) {
			t.Fatalf("base check error = %q, want it to contain %q", deref(step.Error), want)
		}
	}
	if _, err := h.runGit(context.Background(), h.UpstreamDir, "rev-parse", "--verify", "refs/heads/"+branch); err == nil {
		t.Fatalf("a run that failed the base check still published %s", branch)
	}
	if sawPromptContaining(h.AgentInvocations(), "branch: "+branch) {
		t.Fatal("the base check asked an agent about the conflict")
	}

	// The coding agent merges the moved base and resolves the conflict itself.
	if out, err := h.runGit(context.Background(), h.WorkDir, "merge", "--no-ff", "origin/main"); err == nil {
		t.Fatalf("merge of the moved base did not conflict:\n%s", out)
	}
	if err := os.WriteFile(filepath.Join(h.WorkDir, "shared.txt"), []byte("base\nfeature change\nmain change\n"), 0o644); err != nil {
		t.Fatalf("resolve conflict: %v", err)
	}
	gitIn(t, h, h.WorkDir, "add", "shared.txt")
	gitIn(t, h, h.WorkDir, "commit", "--no-edit")
	resolved := gitIn(t, h, h.WorkDir, "rev-parse", "HEAD")
	h.PushToGate(branch)

	// The daemon records the new run asynchronously after the push returns.
	for deadline := time.Now().Add(60 * time.Second); newestRunID(h.Runs(), branch) == failed.ID; time.Sleep(300 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the re-submitted push did not create a new run")
		}
	}
	completed := h.WaitForRun(branch, 120*time.Second)
	if completed.ID == failed.ID || completed.Status != types.RunCompleted {
		t.Fatalf("re-submitted run did not complete: id=%s status=%s error=%v", completed.ID, completed.Status, deref(completed.Error))
	}
	published := h.UpstreamBranchSHA(branch)
	if published != resolved {
		t.Fatalf("published head %s, want the agent's merge %s", published, resolved)
	}
	if parents := parentsOf(t, h, h.UpstreamDir, published); len(parents) != 2 || parents[0] != submitted || parents[1] != mainSHA {
		t.Fatalf("published head parents = %v, want [%s %s]", parents, submitted, mainSHA)
	}
}

// TestRetiredRebaseStrategyIsATombstoneJourney: rebase.strategy is retired and
// parse-only. A machine-wide merge default and a trusted value that used to
// fail the config closed ("merges") both still load, and the run integrates
// nothing under either.
func TestRetiredRebaseStrategyIsATombstoneJourney(t *testing.T) {
	h := NewHarness(t, SetupOpts{Agent: "claude", GlobalConfigExtra: "rebase:\n  strategy: merge"})
	commitTrustedRepoConfig(t, h, "rebase:\n  strategy: merges\n")
	initFromOwnWorktree(t, h, "init-retired-strategy")

	const branch = "feature/retired-strategy"
	submitted := h.CommitChange(branch, "feature.txt", "feature work\n", "add feature work")
	advanceMain(t, h, "main-advance.txt", "main advanced\n", "advance main under the branch")
	h.Checkout(branch)
	h.PushToGate(branch)

	run := h.WaitForRun(branch, 90*time.Second)
	if run.Status != types.RunCompleted {
		t.Fatalf("run under a retired rebase.strategy did not complete: status=%s error=%v", run.Status, deref(run.Error))
	}
	if published := h.UpstreamBranchSHA(branch); published != submitted {
		t.Fatalf("published head %s, want the submitted head %s unchanged", published, submitted)
	}
}
