package pipeline

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"github.com/kunchenguid/no-mistakes/internal/db"
	"github.com/kunchenguid/no-mistakes/internal/ipc"
	"github.com/kunchenguid/no-mistakes/internal/types"
)

// carryInterruptedRunStep completes a step in this run from the run it
// resumes, when that run was interrupted at a later step on this same head
// (NM-I3): the step's inputs are identical, so its result holds and it is not
// run again. Only a step that passed on its own carries - never one a human
// approved, overrode, or decided - and Review only with its approved head.
// When the decisions or the task text changed, a step that reads the intent and decisions runs
// again: its inputs are no longer identical. The base check always runs. It reports whether the step was carried.
func (e *Executor) carryInterruptedRunStep(run *db.Run, repo *db.Repo, step Step, sr *db.StepResult) (bool, error) {
	r := e.confirmedResume()
	name := step.Name()
	if r == nil || r.InterruptedStep == "" || name == types.StepRebase || run.HeadSHA != r.PrevHead {
		return false, nil
	}
	at, interruptedAt := e.stepIndex(name), e.stepIndex(r.InterruptedStep)
	if at < 0 || interruptedAt < 0 || at >= interruptedAt {
		return false, nil
	}
	if (r.DecisionsChanged || r.OwesDecisionsCheck() || r.IntentChanged || r.OwesIntentCheck()) && readsIntent(name) {
		return false, nil
	}
	prev := r.Steps[name]
	if prev == nil || prev.OverrideReason != nil || prev.ApprovalReason != nil {
		return false, nil
	}
	if prev.Status != types.StepStatusCompleted && prev.Status != types.StepStatusSkipped {
		return false, nil
	}
	findings := ""
	if prev.FindingsJSON != nil {
		findings = *prev.FindingsJSON
	}
	if hasBlockingFindingsJSON(findings) || hasAskUserFindingsJSON(findings) {
		return false, nil
	}
	thisEvidence := e.runEvidenceDir(run.ID)
	findings = rebaseEvidencePaths(findings, r.PrevEvidenceDir, thisEvidence)
	exitCode := 0
	if prev.ExitCode != nil {
		exitCode = *prev.ExitCode
	}
	note := fmt.Sprintf("carried from run %s, interrupted at %s on this same head", r.FromRunID, r.InterruptedStep)
	e.carryStepRecords(run, name, r, thisEvidence)
	var err error
	switch {
	case prev.Status == types.StepStatusSkipped:
		reason := note
		if prev.SkipReason != nil && *prev.SkipReason != "" {
			reason = *prev.SkipReason + "; " + note
		}
		err = e.db.CompleteSkippedStep(sr.ID, exitCode, 0, "", reason)
	case name == types.StepReview:
		prevRun, gerr := e.db.GetRun(r.FromRunID)
		if gerr != nil || prevRun == nil || prevRun.ReviewApprovedHeadSHA == nil || *prevRun.ReviewApprovedHeadSHA != run.HeadSHA {
			return false, nil
		}
		// The verdicts on main-test overrides go with the review that gave
		// them, or the completion refuses on the carried record's overrides.
		if err = e.db.CopyMainTestVerdicts(r.FromRunID, run.ID); err != nil {
			return false, fmt.Errorf("carry step %s: %w", name, err)
		}
		err = e.db.CompleteReviewStep(sr.ID, run.ID, run.HeadSHA, exitCode, 0, "")
		// A review that passed cleanly stays a pass when it is carried.
		if prevFacts, ferr := e.db.GetRunResumeFacts(r.FromRunID); err == nil && ferr == nil && prevFacts != nil && prevFacts.CertifiedHead == run.HeadSHA {
			err = e.db.SetRunCertifiedHead(run.ID, run.HeadSHA)
		}
	default:
		err = e.db.CompleteStepWithStatus(sr.ID, types.StepStatusCompleted, exitCode, 0, "")
	}
	if err != nil {
		return false, fmt.Errorf("carry step %s: %w", name, err)
	}
	if findings != "" {
		if err := e.db.SetStepFindings(sr.ID, findings); err != nil {
			return false, fmt.Errorf("carry step %s findings: %w", name, err)
		}
	}
	slog.Info("step carried from an interrupted run", "run_id", run.ID, "step", name, "from_run_id", r.FromRunID)
	status := types.StepStatusCompleted
	if prev.Status == types.StepStatusSkipped {
		status = types.StepStatusSkipped
	}
	e.emitStepEventWithFindingsAndError(ipc.EventStepCompleted, run, repo, name, string(status), findings, "", nil)
	return true, nil
}

// readsIntent reports whether a step's result depends on the user intent
// (StepContext.UserIntent). Lint, Test, and repository gates only run
// configured commands, and Screenshots judges each image against its own
// expectation file.
func readsIntent(name types.StepName) bool {
	switch name {
	case types.StepIntent, types.StepReview, types.StepDocument, types.StepPR:
		return true
	}
	return false
}

// carryStepRecords copies what later steps and later resumes read from a
// carried step: the results ledgers and browser coverage map (same head, so
// the same results), and the screenshots the browser tests saved.
func (e *Executor) carryStepRecords(run *db.Run, name types.StepName, r *ResumeContext, thisEvidence string) {
	copyRow := func(get func(string) (string, error), put func(string) error) {
		if raw, err := get(r.FromRunID); err == nil && raw != "" {
			if err := put(raw); err != nil {
				slog.Warn("failed to carry a step record", "run_id", run.ID, "step", name, "error", err)
			}
		}
	}
	switch name {
	case types.StepLint, types.StepTest:
		key := "lint"
		if name == types.StepTest {
			key = "test"
		}
		copyRow(func(id string) (string, error) { return e.db.GetCommandLedger(id, string(name), key) },
			func(raw string) error { return e.db.PutCommandLedger(run.ID, string(name), key, raw) })
	}
	if name != types.StepTest {
		return
	}
	copyRow(e.db.GetBrowserCoverage, func(raw string) error { return e.db.PutBrowserCoverage(run.ID, raw) })
	// Main's old tests and the overrides applied to them: Review judges those
	// overrides from this run's own record.
	copyRow(e.db.GetMainTestRecord, func(raw string) error { return e.db.PutMainTestRecord(run.ID, raw) })
	if r.PrevEvidenceDir != "" && thisEvidence != "" {
		if err := copyTree(filepath.Join(r.PrevEvidenceDir, "screenshots"), filepath.Join(thisEvidence, "screenshots")); err != nil {
			slog.Warn("failed to carry the screenshots", "run_id", run.ID, "error", err)
		}
	}
}

func (e *Executor) stepIndex(name types.StepName) int {
	for i, s := range e.steps {
		if s.Name() == name {
			return i
		}
	}
	return -1
}

// rebaseEvidencePaths points artifact paths in a carried findings payload at
// this run's evidence directory, where carryStepRecords copied the files.
func rebaseEvidencePaths(findings, from, to string) string {
	if findings == "" || from == "" || to == "" || from == to {
		return findings
	}
	quote := func(s string) string {
		b, _ := json.Marshal(s)
		return strings.Trim(string(b), `"`)
	}
	return strings.ReplaceAll(findings, quote(from), quote(to))
}

// copyTree copies regular files under src to dst; a missing src copies none.
func copyTree(src, dst string) error {
	return filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if os.IsNotExist(err) && path == src {
				return nil
			}
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		if !d.Type().IsRegular() {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(target, data, 0o644)
	})
}
