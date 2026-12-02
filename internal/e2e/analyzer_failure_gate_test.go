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

// TestAnalyzerEvidenceFailuresFailPipelineJourney exercises the real gate
// transport, native-agent adapter, and persisted run state. A native response
// that cannot certify a pipeline phase must terminate the run instead of
// producing an approval that AXI --yes could accept.
func TestAnalyzerEvidenceFailuresFailPipelineJourney(t *testing.T) {
	scenario := filepath.Join(t.TempDir(), "analyzer-failure-gate.yaml")
	content := `actions:
  - match: "You are checking screenshots that this change's browser tests saved."
    text: "screenshots unavailable"
    structured_raw: '{"screenshots":[]}'
  - match: "report only what you could not resolve.\n\nContext:\n- branch: analyzer-document-malformed-output"
    text: "documentation unavailable"
    structured_raw: '{"summary":123}'
  - match: "branch: analyzer-review-null-findings"
    text: "review unavailable"
    structured_raw: '{"findings":null,"risk_level":"low","risk_rationale":"clean","risk_scope":"source-or-external"}'
  - match: "Review the code changes and return structured findings"
    text: "review clean"
    structured:
      findings: []
      risk_level: low
      risk_rationale: "no source risks"
      risk_scope: source-or-external
`
	if err := os.WriteFile(scenario, []byte(content), 0o644); err != nil {
		t.Fatalf("write scenario: %v", err)
	}

	h := NewHarness(t, SetupOpts{Agent: "claude", Scenario: scenario})
	// The trusted browser-test command saves one screenshot, with its
	// expectation, only on the branch that carries screenshots.txt, so only
	// that branch reaches the Screenshots step's agent turn.
	browserTest := "#!/bin/sh\n[ -f screenshots.txt ] || exit 0\nprintf 'not a real image' > \"$NO_MISTAKES_SCREENSHOT_DIR/login.png\"\nprintf 'the login form is visible\\n' > \"$NO_MISTAKES_SCREENSHOT_DIR/login.txt\"\n"
	if err := os.WriteFile(filepath.Join(h.BinDir, "nm-analyzer-browser-test-e2e"), []byte(browserTest), 0o755); err != nil {
		t.Fatalf("write e2e browser test command: %v", err)
	}
	h.CommitChange("main", ".no-mistakes.yaml", "ignore_patterns:\n  - '*.generated.go'\ncommands:\n  test_browser: nm-analyzer-browser-test-e2e\n", "ignore generated test fixture; run browser tests")
	if out, err := h.runGit(context.Background(), h.WorkDir, "push", "origin", "main"); err != nil {
		t.Fatalf("push trusted test config: %v\n%s", err, out)
	}
	if out, err := h.Run("init"); err != nil {
		t.Fatalf("init: %v\n%s", err, out)
	}

	for _, tc := range []struct {
		branch     string
		step       types.StepName
		stepError  string
		changePath string
	}{
		{
			branch:     "analyzer-document-malformed-output",
			step:       types.StepDocument,
			stepError:  "validate document analyzer findings",
			changePath: "document.txt",
		},
		{
			branch:     "analyzer-review-null-findings",
			step:       types.StepReview,
			stepError:  "review analyzer findings missing findings array",
			changePath: "review.txt",
		},
		{
			branch:     "analyzer-screenshots-unjudged",
			step:       types.StepScreenshots,
			stepError:  "validate screenshot check",
			changePath: "screenshots.txt",
		},
	} {
		t.Run(string(tc.step), func(t *testing.T) {
			h.CommitChange(tc.branch, tc.changePath, "change\n", "exercise "+string(tc.step)+" analyzer gate")
			h.PushToGate(tc.branch)
			run := h.WaitForRun(tc.branch, 60*time.Second)
			if run.Status != types.RunFailed {
				t.Fatalf("run status = %s, want failed (error=%v)", run.Status, deref(run.Error))
			}
			step, ok := findStep(run.Steps, tc.step)
			if !ok {
				t.Fatalf("missing %s step", tc.step)
			}
			if step.Status != types.StepStatusFailed {
				t.Fatalf("%s status = %s, want failed", tc.step, step.Status)
			}
			if step.Error == nil || !strings.Contains(*step.Error, tc.stepError) {
				t.Fatalf("%s error = %q, want %q", tc.step, deref(step.Error), tc.stepError)
			}
			t.Logf("persisted run: branch=%s status=%s step=%s step_status=%s error=%s", run.Branch, run.Status, tc.step, step.Status, deref(step.Error))
		})
	}
}
