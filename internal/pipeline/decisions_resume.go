package pipeline

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"github.com/kunchenguid/no-mistakes/internal/db"
	"github.com/kunchenguid/no-mistakes/internal/decisions"
	"github.com/kunchenguid/no-mistakes/internal/types"
)

// DecisionsEvidenceDirName is the directory, under a run's evidence folder,
// holding the read-only audit copy of the run's decisions. It is never
// published with the test evidence.
const DecisionsEvidenceDirName = "decisions"

// loadRunDecisions reads the one decisions list every step of a run reads: the
// record it was started with (--decisions) followed by the decisions the intent
// step found in the conversation (decisions.Merge), less any the caller has
// withdrawn (withdrawnDecisions). Nil when there is neither.
//
// Decision changes sent after the run started (decision_changes.go) apply on
// top: the newest version of each key replaces the decision, or removes it.
func loadRunDecisions(database *db.DB, runID string) (*decisions.Record, error) {
	rec, err := loadStartingDecisions(database, runID)
	if err != nil {
		return nil, err
	}
	changes, err := database.DecisionChanges(runID)
	if err != nil {
		return nil, err
	}
	return applyDecisionChanges(rec, changes, false)
}

// loadStartingDecisions is the list the run started with, before any change.
func loadStartingDecisions(database *db.DB, runID string) (*decisions.Record, error) {
	rec, err := loadRecordedDecisions(database, runID)
	if err != nil {
		return nil, err
	}
	added, err := loadDecisionAdditions(database, runID)
	if err != nil || len(added) == 0 {
		return decisions.Merge(rec, nil), err
	}
	run, err := database.GetRun(runID)
	if err != nil || run == nil {
		return nil, fmt.Errorf("read run %s: %v", runID, err)
	}
	withdrawn, err := withdrawnDecisions(database, run, rec)
	if err != nil {
		return nil, err
	}
	gone := make(map[string]bool, len(withdrawn))
	for _, d := range withdrawn {
		gone[d.Key] = true
	}
	kept := added[:0:0]
	for _, d := range added {
		if !gone[d.Key] {
			kept = append(kept, d)
		}
	}
	return decisions.Merge(rec, kept), nil
}

func loadRecordedDecisions(database *db.DB, runID string) (*decisions.Record, error) {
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

// withdrawnDecisions are the decisions an earlier run's record on the branch
// held and this run's record (rec) no longer does: the caller withdrew them,
// so an addition with such a key, handed back and then withdrawn, stays out
// instead of returning from the branch's carried additions, and the intent
// step does not add it again. A run without a record withdrew nothing. Each
// is returned as the latest record stated it.
func withdrawnDecisions(database *db.DB, run *db.Run, rec *decisions.Record) ([]decisions.Decision, error) {
	if rec == nil {
		return nil, nil
	}
	bodies, err := database.BranchRunDecisionBodies(run.RepoID, run.Branch, run.ID)
	if err != nil {
		return nil, err
	}
	have := make(map[string]bool, len(rec.Items))
	for _, d := range rec.Items {
		have[d.Key] = true
	}
	latest := map[string]decisions.Decision{}
	var order []string
	for _, body := range bodies {
		earlier, err := decisions.Parse([]byte(body))
		if err != nil {
			return nil, fmt.Errorf("read an earlier run's decisions on the branch: %w", err)
		}
		for _, d := range earlier.Items {
			if _, seen := latest[d.Key]; !seen {
				order = append(order, d.Key)
			}
			latest[d.Key] = d
		}
	}
	var out []decisions.Decision
	for _, k := range order {
		if !have[k] {
			out = append(out, latest[k])
		}
	}
	return out, nil
}

// WithdrawnDecisions is withdrawnDecisions for the intent step.
func WithdrawnDecisions(database *db.DB, run *db.Run) ([]decisions.Decision, error) {
	rec, err := loadRecordedDecisions(database, run.ID)
	if err != nil {
		return nil, err
	}
	return withdrawnDecisions(database, run, rec)
}

// LoadRunDecisions is loadRunDecisions for the CLI and the steps package.
func LoadRunDecisions(database *db.DB, runID string) (*decisions.Record, error) {
	return loadRunDecisions(database, runID)
}

func loadDecisionAdditions(database *db.DB, runID string) ([]decisions.Decision, error) {
	body, err := database.GetRunDecisionAdditions(runID)
	if err != nil || body == "" {
		return nil, err
	}
	rec, err := decisions.Parse([]byte(body))
	if err != nil {
		return nil, fmt.Errorf("read run %s decision additions: %w", runID, err)
	}
	return rec.Items, nil
}

// RunDecisionAdditions returns the decisions the intent step added for a run,
// the branch's earlier additions included, in the --decisions shape.
func RunDecisionAdditions(database *db.DB, runID string) ([]decisions.Decision, error) {
	return loadDecisionAdditions(database, runID)
}

func runBranch(run *db.Run) string { return strings.TrimPrefix(run.Branch, "refs/heads/") }

// carryDecisionAdditions starts a run's additions as the branch's latest, so a
// decision an earlier run found still applies when this run's intent step
// skips, fails, or has no conversation, and when it resumes that run.
func carryDecisionAdditions(database *db.DB, run *db.Run) error {
	if own, err := database.GetRunDecisionAdditions(run.ID); err != nil || own != "" {
		return err
	}
	body, err := database.LatestBranchDecisionAdditions(run.RepoID, runBranch(run), run.ID)
	if err != nil || body == "" {
		return err
	}
	return database.SetRunDecisionAdditions(run.ID, run.RepoID, runBranch(run), body)
}

// AppendDecisionAdditions appends decisions to a run's additions and never
// touches what is there: the stored body stays a byte-identical prefix, and a
// key already present is left out. It returns the decisions it appended.
func AppendDecisionAdditions(database *db.DB, run *db.Run, items []decisions.Decision) ([]decisions.Decision, error) {
	body, err := database.GetRunDecisionAdditions(run.ID)
	if err != nil {
		return nil, err
	}
	have := map[string]bool{}
	if body != "" {
		rec, err := decisions.Parse([]byte(body))
		if err != nil {
			return nil, fmt.Errorf("read run %s decision additions: %w", run.ID, err)
		}
		for _, d := range rec.Items {
			have[d.Key] = true
		}
	}
	var added []decisions.Decision
	for _, d := range items {
		if !have[d.Key] {
			have[d.Key] = true
			added = append(added, d)
		}
	}
	if len(added) == 0 {
		return nil, nil
	}
	next := body + string((&decisions.Record{Items: added}).Encode())
	if _, err := decisions.Parse([]byte(next)); err != nil {
		return nil, fmt.Errorf("decision additions would not read back: %w", err)
	}
	if err := database.SetRunDecisionAdditions(run.ID, run.RepoID, runBranch(run), next); err != nil {
		return nil, err
	}
	return added, nil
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
// current decision is owed. Both sides are the one list (loadRunDecisions), so a
// decision the intent step added counts like a recorded one. A run without a
// list owes nothing.
func resumeDecisions(database *db.DB, resume *ResumeContext, prev, run *db.Run, facts *db.RunResumeFacts) error {
	cur, err := loadRunDecisions(database, run.ID)
	if err != nil {
		return err
	}
	prevRec, err := loadRunDecisions(database, prev.ID)
	if err != nil {
		return err
	}
	resume.DecisionsDiff, resume.decisionsCheckedRunID = decisions.Diff{}, ""
	resume.DecisionsChanged = (cur == nil) != (prevRec == nil) || !decisions.Compare(prevRec, cur).Empty()
	var checkedRec *decisions.Record
	if checked := decisionsCheckedRun(database, prev, facts, resume.Steps[types.StepReview]); checked != "" {
		resume.decisionsCheckedRunID = checked
		// Only the changes a review judged unaffected were checked; a pending
		// or needs-change version is still owed.
		if checkedRec, err = loadCheckedRunDecisions(database, checked); err != nil {
			return err
		}
	}
	if cur != nil {
		resume.DecisionsDiff = decisions.Compare(checkedRec, cur)
	}
	return resumeIntent(database, resume, prev, run)
}

// resumeIntent fills a resume's task-text facts, the way resumeDecisions fills
// its decisions: the task text is owed a whole-branch check when it is the
// author's own (--intent) and differs from the one the run whose review last
// checked the branch had (prev, when no review checked any). An inferred
// intent is a hint and owes nothing.
func resumeIntent(database *db.DB, resume *ResumeContext, prev, run *db.Run) error {
	resume.IntentChanged = stringValue(prev.Intent) != stringValue(run.Intent)
	resume.IntentOwed = false
	if strings.TrimSpace(stringValue(run.Intent)) == "" || !db.IsAuthoritativeRunIntentSource(stringValue(run.IntentSource)) {
		return nil
	}
	checked := prev
	if id := resume.decisionsCheckedRunID; id != "" && id != prev.ID {
		r, err := database.GetRun(id)
		if err != nil {
			return err
		}
		if r != nil {
			checked = r
		}
	}
	resume.IntentOwed = stringValue(checked.Intent) != stringValue(run.Intent)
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

// CarryDecisionAdditions is carryDecisionAdditions for tests that drive steps
// without the executor.
func CarryDecisionAdditions(database *db.DB, run *db.Run) error {
	return carryDecisionAdditions(database, run)
}
