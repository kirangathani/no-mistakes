package pipeline

import (
	"context"
	"testing"
	"time"

	"github.com/kunchenguid/no-mistakes/internal/types"
)

// Only a Review that completed with nothing left to decide certifies its head
// for a later run to continue from; Document's own commit after it moves the
// certified head past that commit, so a later run never reviews it.
func TestExecutor_OnlyACleanReviewPassCertifiesTheHead(t *testing.T) {
	t.Parallel()
	const reviewed = "abc123"
	clean := &StepOutcome{ReviewApprovedHeadSHA: reviewed, Findings: `{"findings":[]}`}
	for _, tc := range []struct {
		name     string
		outcome  *StepOutcome
		respond  types.ApprovalAction
		document func(sctx *StepContext) (*StepOutcome, error)
		want     string
	}{
		{name: "clean pass", outcome: clean, want: reviewed},
		{name: "approved over findings", outcome: &StepOutcome{NeedsApproval: true, ReviewApprovedHeadSHA: reviewed, Findings: `{"findings":[{"id":"r1","severity":"error","description":"bug","action":"auto-fix"}]}`}, respond: types.ActionApprove},
		{name: "approved short of coverage", outcome: &StepOutcome{NeedsApproval: true, ReviewApprovedHeadSHA: reviewed, Findings: `{"findings":[]}`}, respond: types.ActionApprove},
		{name: "skipped at the gate", outcome: &StepOutcome{NeedsApproval: true, ReviewApprovedHeadSHA: reviewed, Findings: `{"findings":[]}`}, respond: types.ActionSkip},
		{name: "skipped by the step", outcome: &StepOutcome{Skipped: true, SkipReason: "nothing", ReviewApprovedHeadSHA: reviewed}},
		{name: "document commit after a clean pass", outcome: clean, document: func(sctx *StepContext) (*StepOutcome, error) {
			sctx.Run.HeadSHA = "doc789"
			return &StepOutcome{}, sctx.DB.UpdateRunHeadSHA(sctx.Run.ID, "doc789")
		}, want: "doc789"},
		{name: "document commit after an approval", outcome: &StepOutcome{NeedsApproval: true, ReviewApprovedHeadSHA: reviewed, Findings: `{"findings":[]}`}, respond: types.ActionApprove, document: func(sctx *StepContext) (*StepOutcome, error) {
			sctx.Run.HeadSHA = "doc789"
			return &StepOutcome{}, sctx.DB.UpdateRunHeadSHA(sctx.Run.ID, "doc789")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			database, p, run, repo := setupTest(t)
			steps := []Step{&mockStep{name: types.StepReview, outcome: tc.outcome}}
			if tc.document != nil {
				steps = append(steps, &adaptiveCallStep{name: types.StepDocument, fn: tc.document})
			}
			exec := NewExecutor(database, p, nil, nil, steps, nil)
			done, cancel := startExecutor(t, exec, run, repo, t.TempDir())
			defer cancel()
			if tc.respond != "" {
				waitForStepStatus(t, database, run.ID, types.StepReview, types.StepStatusAwaitingApproval)
				if err := exec.Respond(types.StepReview, tc.respond); err != nil {
					t.Fatal(err)
				}
			}
			select {
			case <-done:
			case <-time.After(10 * time.Second):
				t.Fatal("executor timed out")
			}
			facts, err := database.GetRunResumeFacts(run.ID)
			if err != nil || facts == nil {
				t.Fatalf("facts = %v, %v", facts, err)
			}
			if facts.CertifiedHead != tc.want {
				t.Fatalf("certified head = %q, want %q", facts.CertifiedHead, tc.want)
			}
		})
	}
}

// The run log (Review's step log) and the recorded note say what the run
// continued from, or why it could not.
func TestExecutor_TheResumeNoteReachesReviewAndTheRunRecord(t *testing.T) {
	t.Parallel()
	database, p, run, repo := setupTest(t)
	var seen string
	review := &adaptiveCallStep{name: types.StepReview, fn: func(sctx *StepContext) (*StepOutcome, error) {
		seen = sctx.ResumeNote
		return &StepOutcome{}, nil
	}}
	exec := NewExecutor(database, p, nil, nil, []Step{review}, nil)
	if err := exec.Execute(context.Background(), run, repo, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	facts, err := database.GetRunResumeFacts(run.ID)
	if err != nil || facts == nil {
		t.Fatalf("facts = %v, %v", facts, err)
	}
	if want := "full review: resume_after_fix is off"; seen != want || facts.ResumeNote != want {
		t.Fatalf("review saw %q, record %q; want %q", seen, facts.ResumeNote, want)
	}
}
