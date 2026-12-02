//go:build e2e

package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kunchenguid/no-mistakes/internal/db"
	"github.com/kunchenguid/no-mistakes/internal/paths"
	"github.com/kunchenguid/no-mistakes/internal/types"
)

// resumeScenario parks the first review on a defect in feature.txt and
// passes the resumed run's fix-commit review.
const resumeScenario = `actions:
  - match: "Fix-commit review:"
    text: "the fix holds"
    structured:
      findings: []
      summary: "the fix commit corrects the value"
      risk_level: low
      risk_rationale: "one-line fix"
      risk_scope: source-or-external
  - match: "Review the code changes and return structured findings"
    text: "found a defect"
    structured:
      findings:
        - id: "wrong-value"
          severity: error
          file: "feature.txt"
          line: 1
          description: "value must be 2"
          action: auto-fix
      summary: "one defect"
      risk_level: medium
      risk_rationale: "wrong value"
      risk_scope: source-or-external
  - text: "no issues found"
    structured:
      findings: []
      summary: "no issues found"
      risk_level: low
      risk_rationale: "no risks detected in the diff"
      risk_scope: source-or-external
`

// TestResumeAfterFixReviewsOnlyTheFixCommit drives the coding agent's loop
// through the real CLI, gate, and daemon: a run parks at review, the agent
// commits a fix and re-attaches with the same intent, and the new run
// resumes the parked one (resume_after_fix defaults on). The resumed run's
// review covers only the fix commit, and its per-file lint and related tests
// see only the fix commit's file.
func TestResumeAfterFixReviewsOnlyTheFixCommit(t *testing.T) {
	scenario := filepath.Join(t.TempDir(), "resume.yaml")
	if err := os.WriteFile(scenario, []byte(resumeScenario), 0o644); err != nil {
		t.Fatal(err)
	}
	h := NewHarness(t, SetupOpts{Agent: "claude", Scenario: scenario})

	// Each command appends what it was asked to check, one line per run.
	lintLog := filepath.Join(h.NMHome, "resume-lint.log")
	relatedLog := filepath.Join(h.NMHome, "resume-test-related.log")
	for name, script := range map[string]string{
		"nm-resume-lint-e2e":         "#!/bin/sh\necho \"$*\" >> \"" + lintLog + "\"\n",
		"nm-resume-test-related-e2e": "#!/bin/sh\nprintf '%s\\n' \"$NO_MISTAKES_CHANGED_FILES\" | tr '\\n' ' ' >> \"" + relatedLog + "\"\necho >> \"" + relatedLog + "\"\n",
	} {
		if err := os.WriteFile(filepath.Join(h.BinDir, name), []byte(script), 0o755); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	pushMainRepoConfig(t, h, `ignore_patterns:
  - '*.generated.go'
allow_repo_commands: true
commands:
  lint: nm-resume-lint-e2e {files}
  test: "true"
  test_related: nm-resume-test-related-e2e
`)
	if out, err := h.Run("init"); err != nil {
		t.Fatalf("nm init: %v\n%s", err, out)
	}

	const branch = "feature/resume-after-fix"
	const intent = "add the feature value"
	h.CommitChange(branch, "feature.txt", "value = 1\n", "add the feature value")
	h.CommitChange(branch, "other.txt", "other\n", "add a second file")
	fw := h.AddWorktree(branch)

	if out, err := h.RunInDir(fw, "axi", "run", "--intent", intent); err != nil || !strings.Contains(out, "wrong-value") {
		t.Fatalf("first run should park at the review finding: %v\n%s", err, out)
	}
	parked := waitForStepStatus(t, h, branch, types.StepReview, types.StepStatusAwaitingApproval, 90*time.Second)

	// The coding agent fixes feature.txt and re-attaches with the same intent.
	if err := os.WriteFile(filepath.Join(fw, "feature.txt"), []byte("value = 2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, h, fw, "add", "feature.txt")
	gitIn(t, h, fw, "commit", "-m", "fix: the feature value is 2")
	fixHead := strings.TrimSpace(gitIn(t, h, fw, "rev-parse", "HEAD"))
	out, err := h.RunInDir(fw, "axi", "run", "--intent", intent)
	if err != nil {
		t.Fatalf("re-attach after the fix: %v\n%s", err, out)
	}
	waitForRunIDStatus(t, h, parked.ID, types.RunCancelled, 60*time.Second)
	final := h.WaitForRun(branch, 120*time.Second)
	if final.ID == parked.ID || final.Status != types.RunCompleted || final.HeadSHA != fixHead {
		t.Fatalf("run %s status=%s head=%s, want a new completed run at the fix %s (error=%q)\n%s", final.ID, final.Status, final.HeadSHA, fixHead, deref(final.Error), out)
	}

	// The daemon recorded the resume.
	if from := resumedFromRunID(t, h, final.ID); from != parked.ID {
		t.Fatalf("run %s resumed from %q, want %s", final.ID, from, parked.ID)
	}

	// The first review saw the whole branch; the resumed review sees only the
	// commit after the parked head, under the fix-commit rule.
	var reviews []string
	for _, inv := range h.AgentInvocations() {
		if strings.Contains(inv.Prompt, reviewTurnMarker) {
			reviews = append(reviews, inv.Prompt)
		}
	}
	if len(reviews) != 2 {
		t.Fatalf("review turns = %d, want the parked review and the fix-commit review", len(reviews))
	}
	if strings.Contains(reviews[0], "Fix-commit review:") {
		t.Fatalf("the first run's review carried the fix-commit rule:\n%s", truncate(reviews[0], 3000))
	}
	for _, want := range []string{
		"Fix-commit review:",
		"This run resumes run " + parked.ID,
		"- base commit: " + parked.HeadSHA,
		"- target commit: " + fixHead,
	} {
		if !strings.Contains(reviews[1], want) {
			t.Fatalf("resumed review prompt is missing %q:\n%s", want, reviews[1])
		}
	}
	review, ok := findStep(final.Steps, types.StepReview)
	if !ok || review.Status != types.StepStatusCompleted || review.FindingsJSON == nil {
		t.Fatalf("resumed review step = %+v, want completed with a coverage record", review)
	}
	findings, err := types.ParseFindingsJSON(*review.FindingsJSON)
	if err != nil {
		t.Fatalf("parse resumed review findings: %v", err)
	}
	if strings.Join(findings.ReviewedPaths, ",") != "feature.txt" {
		t.Fatalf("resumed review covered %v, want only the fix commit's feature.txt", findings.ReviewedPaths)
	}

	// Per-file lint and the related tests saw only the fix commit's file. The
	// parked run's Test passed and the fix changed a product file, so Test
	// re-ran scoped to commands.test_related.
	assertCommandLog(t, lintLog, []string{"feature.txt other.txt", "feature.txt"})
	assertCommandLog(t, relatedLog, []string{"feature.txt"})
	t.Logf("run %s resumed %s: review base %s, reviewed %v", final.ID, parked.ID, parked.HeadSHA, findings.ReviewedPaths)
}

// resumedFromRunID is the run a run resumed after the coding agent's fix, as
// the daemon recorded it once the base check confirmed the resume, or "".
func resumedFromRunID(t *testing.T, h *Harness, runID string) string {
	t.Helper()
	database, err := db.OpenReadOnly(paths.WithRoot(h.NMHome).DB())
	if err != nil {
		t.Fatalf("open e2e db: %v", err)
	}
	defer database.Close()
	facts, err := database.GetRunResumeFacts(runID)
	if err != nil {
		t.Fatalf("read resume facts of %s: %v", runID, err)
	}
	if facts == nil {
		return ""
	}
	return facts.ResumedFromRunID
}

func assertCommandLog(t *testing.T, path string, want []string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	var got []string
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		got = append(got, strings.TrimSpace(line))
	}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("%s = %q, want %q", filepath.Base(path), got, want)
	}
}
