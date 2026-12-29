//go:build e2e

package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kunchenguid/no-mistakes/internal/types"
)

// TestMergeTakenThenReviewFixJourney is the ordinary loop on a branch whose
// base moved: the Merge step merges the base by code, the run parks at
// Review, `axi run` fast-forwards the worker's branch to the merge commit
// (merge_commit: taken), the worker commits the review fix on top of it, and
// the next `axi run` is accepted - the head that is only the merge commit
// holds no pipeline work - and resumes the parked review, which covers only
// the fix commit.
func TestMergeTakenThenReviewFixJourney(t *testing.T) {
	scenario := filepath.Join(t.TempDir(), "resume.yaml")
	if err := os.WriteFile(scenario, []byte(resumeScenario), 0o644); err != nil {
		t.Fatal(err)
	}
	h := NewHarness(t, SetupOpts{Agent: "claude", Scenario: scenario})
	if out, err := h.Run("init"); err != nil {
		t.Fatalf("nm init: %v\n%s", err, out)
	}

	const branch = "feature/merge-then-fix"
	const intent = "add the feature value"
	submitted := h.CommitChange(branch, "feature.txt", "value = 1\n", "add the feature value")
	mainSHA := advanceMain(t, h, "main-advance.txt", "main advanced\n", "advance main under the branch")
	fw := h.AddWorktree(branch)

	out, err := h.RunInDir(fw, "axi", "run", "--intent", intent)
	if err != nil || !strings.Contains(out, "wrong-value") {
		t.Fatalf("first run should park at the review finding: %v\n%s", err, out)
	}
	parked := waitForStepStatus(t, h, branch, types.StepReview, types.StepStatusAwaitingApproval, 90*time.Second)
	if parents := parentsOf(t, h, fw, parked.HeadSHA); len(parents) != 2 || parents[0] != submitted || parents[1] != mainSHA {
		t.Fatalf("parked head %s parents = %v, want the Merge step's merge of %s into %s", parked.HeadSHA, parents, mainSHA, submitted)
	}
	if !strings.Contains(out, "merge_commit") || !strings.Contains(out, "taken") {
		t.Fatalf("axi run did not report taking the merge commit:\n%s", out)
	}
	if head := gitIn(t, h, fw, "rev-parse", "HEAD"); head != parked.HeadSHA {
		t.Fatalf("worker HEAD = %s, want the merge commit %s", head, parked.HeadSHA)
	}

	// The worker commits the review fix on top of the merge commit.
	if err := os.WriteFile(filepath.Join(fw, "feature.txt"), []byte("value = 2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, h, fw, "add", "feature.txt")
	gitIn(t, h, fw, "commit", "-m", "fix: the feature value is 2")
	fixHead := gitIn(t, h, fw, "rev-parse", "HEAD")
	out, err = h.RunInDir(fw, "axi", "run", "--intent", intent)
	if err != nil {
		t.Fatalf("axi run with the fix on top of the merge commit was refused: %v\n%s", err, out)
	}
	waitForRunIDStatus(t, h, parked.ID, types.RunCancelled, 60*time.Second)
	final := h.WaitForRun(branch, 120*time.Second)
	if final.ID == parked.ID || final.Status != types.RunCompleted || final.HeadSHA != fixHead {
		t.Fatalf("run %s status=%s head=%s, want a new completed run at the fix %s (error=%q)\n%s", final.ID, final.Status, final.HeadSHA, fixHead, deref(final.Error), out)
	}
	if from := resumedFromRunID(t, h, final.ID); from != parked.ID {
		t.Fatalf("run %s resumed from %q, want %s", final.ID, from, parked.ID)
	}
	var reviews []string
	for _, inv := range h.AgentInvocations() {
		if strings.Contains(inv.Prompt, reviewTurnMarker) {
			reviews = append(reviews, inv.Prompt)
		}
	}
	if len(reviews) != 2 {
		t.Fatalf("review turns = %d, want the parked review and the fix-commit review", len(reviews))
	}
	for _, want := range []string{"Fix-commit review:", "- base commit: " + parked.HeadSHA, "- target commit: " + fixHead} {
		if !strings.Contains(reviews[1], want) {
			t.Fatalf("resumed review prompt is missing %q:\n%s", want, truncate(reviews[1], 3000))
		}
	}
	if published := h.UpstreamBranchSHA(branch); published != fixHead {
		t.Fatalf("published %s, want the fix %s", published, fixHead)
	}
}
