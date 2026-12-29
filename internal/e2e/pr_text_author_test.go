//go:build e2e

package e2e

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kunchenguid/no-mistakes/internal/db"
	"github.com/kunchenguid/no-mistakes/internal/paths"
	"github.com/kunchenguid/no-mistakes/internal/types"
)

// TestPRTextAuthorPerRunJourney: with the global pr_text_author left at its
// default, `axi run --pr-text-author coding-agent` makes this run ask the
// coding agent for its PR text and wait at the PR step for it. The choice is
// stored with the run: after a daemon restart while the PR step waits, a
// re-attach without the flag starts the next run with it (recovery
// inherits it), an attach asking for the other value is
// refused, and the text sent with `axi pr-text` is the one the PR is created
// with.
func TestPRTextAuthorPerRunJourney(t *testing.T) {
	// A short reconcile interval so the waiting PR step sees the text quickly.
	h := NewHarness(t, SetupOpts{Agent: "claude", GlobalConfigExtra: "gate_reconcile_interval: 1s"})
	parentURL := "https://github.com/example/no-mistakes.git"
	forkURL := "https://github.com/example-fork/no-mistakes.git"
	forkDir := filepath.Join(filepath.Dir(h.UpstreamDir), "fork.git")
	if err := os.MkdirAll(forkDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if out, err := h.runGit(t.Context(), forkDir, "init", "--bare", "--initial-branch=main"); err != nil {
		t.Fatalf("init fork: %v\n%s", err, out)
	}
	if out, err := h.runGit(t.Context(), h.WorkDir, "push", forkDir, "main"); err != nil {
		t.Fatalf("seed fork main: %v\n%s", err, out)
	}
	configureGitURLRewrite(t, h, parentURL, h.UpstreamDir)
	configureGitURLRewrite(t, h, forkURL, forkDir)
	if out, err := h.runGit(t.Context(), h.WorkDir, "remote", "set-url", "origin", parentURL); err != nil {
		t.Fatalf("set GitHub origin: %v\n%s", err, out)
	}
	ghLog := filepath.Join(filepath.Dir(h.AgentLog), "gh-pr-text.log")
	t.Setenv("FAKEAGENT_GH_MODE", "fork-pr")
	t.Setenv("FAKEAGENT_GH_LOG", ghLog)
	t.Setenv("FAKEAGENT_GH_PARENT", "example/no-mistakes")
	h.CommitChange("init-pr-text", "seed.txt", "seed\n", "seed")
	if out, err := h.Run("init", "--fork-url", forkURL); err != nil {
		t.Fatalf("nm init: %v\n%s", err, out)
	}

	const branch = "feature/pr-text-author"
	h.CommitChange(branch, "feature.txt", "feature\n", "add the feature")
	fw := h.AddWorktree(branch)

	out, err := h.RunInDir(fw, "axi", "run", "--intent", "add the feature", "--pr-text-author", "coding-agent")
	if err != nil || !strings.Contains(out, "PR_TEXT_REQUESTED") || !strings.Contains(out, "feature.txt") {
		t.Fatalf("the run did not hand the PR text request back: %v\n%s", err, out)
	}
	waiting := waitForStepStatus(t, h, branch, types.StepPR, types.StepStatusAwaitingApproval, 120*time.Second)
	if author := runPRTextAuthor(t, h, waiting.ID); author != "coding-agent" {
		t.Fatalf("stored author = %q, want coding-agent", author)
	}

	// The harness's own daemon, never a shared one: restart it with the run
	// parked at the PR step, so the gate comes back through recovery.
	if out, err := h.Run("daemon", "restart", "--force"); err != nil {
		t.Fatalf("daemon restart: %v\n%s", err, out)
	}
	out, err = h.RunInDir(fw, "axi", "run", "--intent", "add the feature")
	if err != nil || !strings.Contains(out, "PR_TEXT_REQUESTED") {
		t.Fatalf("re-attach without the flag after a restart lost the choice: %v\n%s", err, out)
	}
	// A forced restart interrupts the waiting run; the re-attach starts the
	// next run on the same head, which inherits the stored choice.
	active := h.ActiveRun(branch)
	if active == nil {
		t.Fatal("no active run after the re-attach")
	}
	if author := runPRTextAuthor(t, h, active.ID); author != "coding-agent" {
		t.Fatalf("run %s after the restart has author %q, want coding-agent kept", active.ID, author)
	}
	if out, err := h.RunInDir(fw, "axi", "run", "--intent", "add the feature", "--pr-text-author", "agent"); err == nil || !strings.Contains(out, "already has --pr-text-author coding-agent") {
		t.Fatalf("an attach asking for the other author was not refused: %v\n%s", err, out)
	}

	body := filepath.Join(t.TempDir(), "what-changed.md")
	if err := os.WriteFile(body, []byte("## What Changed\n\n- adds the feature file\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := h.RunInDir(fw, "axi", "pr-text", "--title", "feat: add the feature", "--body-file", body); err != nil || !strings.Contains(out, "accepted: true") {
		t.Fatalf("axi pr-text: %v\n%s", err, out)
	}
	// The waiting PR step goes on by itself once the text is accepted.
	completed := waitForRunIDStatus(t, h, active.ID, types.RunCompleted, 120*time.Second)
	if completed.Status != types.RunCompleted {
		t.Fatalf("run %s status %s, want completed (error=%q)", completed.ID, completed.Status, deref(completed.Error))
	}
	created := false
	for _, inv := range readGHStubInvocations(t, ghLog) {
		if len(inv.Args) >= 2 && inv.Args[0] == "pr" && inv.Args[1] == "create" {
			created = true
			if i := slices.Index(inv.Args, "--title"); i < 0 || i+1 >= len(inv.Args) || inv.Args[i+1] != "feat: add the feature" {
				t.Fatalf("PR created with args %v, want the coding agent's title", inv.Args)
			}
			if !strings.Contains(inv.Body, "adds the feature file") {
				t.Fatalf("PR body lacks the coding agent's text:\n%s", inv.Body)
			}
		}
	}
	if !created {
		t.Fatal("no PR was created")
	}
}

func runPRTextAuthor(t *testing.T, h *Harness, runID string) string {
	t.Helper()
	database, err := db.OpenReadOnly(paths.WithRoot(h.NMHome).DB())
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	author, err := database.GetRunPRTextAuthor(runID)
	if err != nil {
		t.Fatal(err)
	}
	return author
}
