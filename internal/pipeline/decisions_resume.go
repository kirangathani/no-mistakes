package pipeline

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/kunchenguid/no-mistakes/internal/db"
	"github.com/kunchenguid/no-mistakes/internal/decisions"
	"github.com/kunchenguid/no-mistakes/internal/types"
)

// DecisionsEvidenceDirName is the directory, under a run's evidence folder,
// holding the read-only audit copy of the run's decisions. It is never
// published with the test evidence.
const DecisionsEvidenceDirName = "decisions"

// loadRunDecisions reads the decisions a run was started with, or nil when it
// was started without --decisions.
func loadRunDecisions(database *db.DB, runID string) (*decisions.Record, error) {
	body, supplied, err := database.GetRunDecisions(runID)
	if err != nil || !supplied {
		return nil, err
	}
	rec, err := decisions.Parse([]byte(body))
	if err != nil {
		return nil, fmt.Errorf("read run %s decisions: %w", runID, err)
	}
	return rec, nil
}

// WriteDecisionsEvidence writes the audit copy of a run's decisions from the
// same record every prompt reads. Best effort: the copy is for auditing only.
func WriteDecisionsEvidence(evidenceDir string, rec *decisions.Record) {
	if evidenceDir == "" || rec == nil {
		return
	}
	dir := filepath.Join(evidenceDir, DecisionsEvidenceDirName)
	path := filepath.Join(dir, "decisions.jsonl")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		slog.Warn("failed to write the decisions audit copy", "error", err)
		return
	}
	_ = os.Chmod(path, 0o644)
	if err := os.WriteFile(path, rec.Encode(), 0o444); err != nil {
		slog.Warn("failed to write the decisions audit copy", "error", err)
		return
	}
	_ = os.Chmod(path, 0o444)
}

// resumeDecisions fills a resume's decisions facts. The diff is taken against
// the decisions a review last checked, as of prev, so a review that failed
// part-way passes what it owed to the next run; with no such review every
// current decision is owed. A run without --decisions owes nothing.
func resumeDecisions(database *db.DB, resume *ResumeContext, prev, run *db.Run, facts *db.RunResumeFacts) error {
	cur, err := loadRunDecisions(database, run.ID)
	if err != nil {
		return err
	}
	prevRec, err := loadRunDecisions(database, prev.ID)
	if err != nil {
		return err
	}
	resume.DecisionsChanged = (cur == nil) != (prevRec == nil) || !decisions.Compare(prevRec, cur).Empty()
	var checkedRec *decisions.Record
	if checked := decisionsCheckedRun(database, prev, facts, resume.Steps[types.StepReview]); checked != "" {
		resume.decisionsCheckedRunID = checked
		if checkedRec, err = loadRunDecisions(database, checked); err != nil {
			return err
		}
	}
	if cur != nil {
		resume.DecisionsDiff = decisions.Compare(checkedRec, cur)
	}
	return nil
}

// decisionsCheckedRun returns the run whose decisions a review last checked,
// as of prev: prev itself when its review returned a verdict, otherwise the
// run prev's own resume compared against. "" means no review checked any.
func decisionsCheckedRun(database *db.DB, prev *db.Run, facts *db.RunResumeFacts, review *db.StepResult) string {
	if reviewReturnedVerdict(database, review) {
		return prev.ID
	}
	return facts.DecisionsCheckedRunID
}

// reviewReturnedVerdict reports whether a run's review completed or parked. A
// parked review is marked failed when the next run supersedes it, so the
// status alone cannot tell it from one that failed part-way; only a review
// that returned findings recorded a round.
func reviewReturnedVerdict(database *db.DB, review *db.StepResult) bool {
	if review == nil {
		return false
	}
	switch review.Status {
	case types.StepStatusCompleted, types.StepStatusAwaitingApproval, types.StepStatusFixReview:
		return true
	}
	rounds, err := database.GetRoundsByStep(review.ID)
	return err == nil && len(rounds) > 0
}
