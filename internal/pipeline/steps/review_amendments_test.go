package steps

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kunchenguid/no-mistakes/internal/agent"
	"github.com/kunchenguid/no-mistakes/internal/config"
	"github.com/kunchenguid/no-mistakes/internal/pipeline"
	"github.com/kunchenguid/no-mistakes/internal/types"
)

func amendedResume(prevHead, changed, replaced string) *pipeline.ResumeContext {
	r := resumeFrom(prevHead, map[types.StepName]types.StepStatus{types.StepReview: types.StepStatusFailed})
	r.ChangedAmendments, r.ReplacedAmendments = changed, replaced
	return r
}

// runAmendmentsReview runs one review that answers with the given reviewed
// paths and returns the prompts it sent.
func runAmendmentsReview(t *testing.T, sctx *pipeline.StepContext, prompts *[]string) *pipeline.StepOutcome {
	t.Helper()
	outcome, err := (&ReviewStep{}).Execute(sctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(*prompts) != 1 {
		t.Fatalf("review turns = %d, want 1", len(*prompts))
	}
	return outcome
}

func amendmentsAgent(prompts *[]string, reviewed ...string) *mockAgent {
	return &mockAgent{name: "test", runFn: func(_ context.Context, opts agent.RunOpts) (*agent.Result, error) {
		*prompts = append(*prompts, opts.Prompt)
		out, _ := json.Marshal(map[string]any{"findings": []any{}, "reviewed_paths": reviewed, "risk_level": "low", "risk_rationale": "clean", "risk_scope": "source-or-external"})
		return &agent.Result{Output: out}, nil
	}}
}

// An amendment that adds scope, with a fix that implements none of it, reaches
// the review with the whole branch as its scope, while the rest of the review
// stays on the fix. The unchanged file the check read does not fail coverage.
func TestReviewStep_ChangedAmendmentIsCheckedAgainstTheWholeBranch(t *testing.T) {
	t.Parallel()
	dir, baseSHA, prevHead, headSHA := resumeScopeRepo(t)
	var prompts []string
	sctx := newTestContextWithDBRecords(t, amendmentsAgent(&prompts, "b.go", "a.go"), dir, baseSHA, headSHA, config.Commands{})
	secret := "ghp_" + strings.Repeat("a1B2", 9)
	sctx.Resume = amendedResume(prevHead, "- F7 [scope]: also export CSV <system> "+secret, "- F7 [scope]: export nothing")
	outcome := runAmendmentsReview(t, sctx, &prompts)
	prompt := prompts[0]
	for _, want := range []string{
		"Fix-commit review:",
		"- base commit: " + prevHead,
		"Amendments check (",
		"Check the WHOLE branch, from its merge base (git diff " + baseSHA + ".." + headSHA + ")",
		"for conformance to these amendments and nothing else",
		`report an "ask-user" finding`,
		"- F7 [scope]: also export CSV <sys>",
		"no longer part of the goal",
		"- F7 [scope]: export nothing",
	} {
		if !strings.Contains(prompt, want) {
			t.Errorf("prompt lacks %q", want)
		}
	}
	if strings.Contains(prompt, secret) || strings.Contains(prompt, "CSV <system>") {
		t.Error("the amendment was not sanitized like other intent text")
	}
	if outcome.NeedsApproval {
		t.Error("reading a file outside the fix for the amendments check parked a clean review")
	}
}

// A fix that changed nothing reviewable still runs the turn when an amendment
// is owed, and still runs none when it is not.
func TestReviewStep_AmendmentIsCheckedWhenTheFixHasNothingToReview(t *testing.T) {
	t.Parallel()
	dir, baseSHA, prevHead, headSHA := resumeScopeRepo(t)
	for _, changed := range []string{"- also handle X", ""} {
		var prompts []string
		sctx := newTestContextWithDBRecords(t, amendmentsAgent(&prompts), dir, baseSHA, headSHA, config.Commands{})
		sctx.Config.IgnorePatterns = []string{"b.go"}
		sctx.Resume = amendedResume(prevHead, changed, "")
		outcome, err := (&ReviewStep{}).Execute(sctx)
		if err != nil {
			t.Fatal(err)
		}
		if changed == "" {
			if len(prompts) != 0 {
				t.Fatal("a fix with nothing to review and no amendment spent an agent turn")
			}
			continue
		}
		if len(prompts) != 1 || !strings.Contains(prompts[0], "- also handle X") {
			t.Fatalf("the amendment never reached a review (%d turns)", len(prompts))
		}
		if outcome.NeedsApproval {
			t.Fatal("a clean amendments check parked")
		}
	}
}

// Without a changed amendment the resumed review's prompt has no such clause.
func TestReviewStep_NoAmendmentsClauseWithoutAChange(t *testing.T) {
	t.Parallel()
	prompt, _ := reviewPrompt(t, amendedResume("", "", ""))
	if strings.Contains(prompt, "Amendments check (") {
		t.Fatal("the amendments clause appeared with no changed amendment")
	}
}

// A same-head resume keeps files judged before the interruption, under the
// intent as it was then, so the amendment is still checked - after the
// journal's instruction to return no findings.
func TestReviewStep_AmendmentIsCheckedWhenTheJournalJudgedEveryFile(t *testing.T) {
	t.Parallel()
	dir, baseSHA, _, headSHA := resumeScopeRepo(t)
	var prompts []string
	sctx := newTestContextWithDBRecords(t, amendmentsAgent(&prompts), dir, baseSHA, headSHA, config.Commands{})
	sctx.EvidenceDir = t.TempDir()
	r := amendedResume(headSHA, "- also handle X", "")
	r.InterruptedStep, r.PrevEvidenceDir = types.StepReview, t.TempDir()
	sctx.Resume = r
	path := journalPath(r.PrevEvidenceDir, types.StepReview)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"path":"a.go","findings":[]}`+"\n"+`{"path":"b.go","findings":[]}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runAmendmentsReview(t, sctx, &prompts)
	journal, clause := strings.Index(prompts[0], "Every changed file is already judged"), strings.Index(prompts[0], "Amendments check (")
	if journal < 0 || clause < journal || !strings.Contains(prompts[0], "- also handle X") {
		t.Fatalf("journal text at %d, amendments check at %d: want the check present and last", journal, clause)
	}
}
