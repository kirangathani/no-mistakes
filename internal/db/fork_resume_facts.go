package db

import (
	"database/sql"
	"errors"
	"fmt"
)

// forkResumeFactsSQL is the fork's record of what a run validated against, so
// a later run started by the coding agent's fix commit can tell whether it may
// resume this one (internal/pipeline/resume.go owns the fence). It lives in its
// own table rather than as columns on runs so upstream merges of runs/scanRun
// stay conflict-free.
const forkResumeFactsSQL = `
CREATE TABLE IF NOT EXISTS run_resume_facts (
    run_id              TEXT PRIMARY KEY REFERENCES runs(id) ON DELETE CASCADE,
    trusted_config_sha  TEXT NOT NULL DEFAULT '',
    skips_json          TEXT NOT NULL DEFAULT '[]',
    base_tip_sha        TEXT NOT NULL DEFAULT '',
    resumed_from_run_id TEXT NOT NULL DEFAULT '',
    created_at          INTEGER NOT NULL
);
`

func migrateForkResumeFacts(sqlDB *sql.DB) error {
	if _, err := sqlDB.Exec(forkResumeFactsSQL); err != nil {
		return err
	}
	// interrupted_step (NM-I3): the step a network drop or a daemon restart
	// cut short, so a later run on the same head resumes there.
	if _, err := sqlDB.Exec(`ALTER TABLE run_resume_facts ADD COLUMN interrupted_step TEXT NOT NULL DEFAULT ''`); err != nil && !isDuplicateColumnErr(err) {
		return err
	}
	// decisions_checked_run_id: the run whose decisions a review had
	// last checked when this run resumed, so a review that fails part-way
	// leaves the next run what is still owed (pipeline.decisionsCheckedRun).
	if _, err := sqlDB.Exec(`ALTER TABLE run_resume_facts ADD COLUMN decisions_checked_run_id TEXT NOT NULL DEFAULT ''`); err != nil && !isDuplicateColumnErr(err) {
		return err
	}
	// certified_head_sha: the head this run's own Review passed cleanly,
	// moved to the head after the run's Document commit once Document
	// completes, so a later run on any branch continues from it
	// (pipeline.evaluateCertifiedResume). resume_note: what this run
	// continued from and reviews, or why it did not, for axi status.
	// merged_head_sha: the merge commit the run's Merge step (the rebase
	// step) made of the base into the branch, so the worker's copy can take
	// it and gate admission knows the run holds no work of its own there.
	for _, col := range []string{"certified_head_sha", "resume_note", "merged_head_sha"} {
		if _, err := sqlDB.Exec(`ALTER TABLE run_resume_facts ADD COLUMN ` + col + ` TEXT NOT NULL DEFAULT ''`); err != nil && !isDuplicateColumnErr(err) {
			return err
		}
	}
	return nil
}

// RunResumeFacts is one run's fence inputs.
type RunResumeFacts struct {
	RunID string
	// TrustedConfig identifies the trusted config's content
	// (pipeline.trustedConfigIdentity). The column keeps its older name; rows
	// an older daemon wrote hold a commit there, which matches no identity.
	TrustedConfig    string
	SkipsJSON        string
	BaseTipSHA       string
	ResumedFromRunID string
	// InterruptedStep is the step the run was cut short in, or "".
	InterruptedStep string
	// DecisionsCheckedRunID is set with ResumedFromRunID, or "" when no
	// review had checked any decision.
	DecisionsCheckedRunID string
	// CertifiedHead is the head the run's Review passed cleanly, or the head
	// after its Document commit; "" when its Review did not pass.
	CertifiedHead string
	// ResumeNote says what the run continued from and reviews, or why not.
	ResumeNote string
	// MergedHead is the clean merge commit of the base the run's Merge step
	// made, or "" when it made none.
	MergedHead string
}

// RecordRunResumeFacts stores the facts known when the run starts.
func (d *DB) RecordRunResumeFacts(runID, trustedConfig, skipsJSON string) error {
	_, err := d.sql.Exec(
		`INSERT INTO run_resume_facts (run_id, trusted_config_sha, skips_json, created_at) VALUES (?, ?, ?, ?)
		 ON CONFLICT(run_id) DO UPDATE SET trusted_config_sha = excluded.trusted_config_sha, skips_json = excluded.skips_json`,
		runID, trustedConfig, skipsJSON, now())
	if err != nil {
		return fmt.Errorf("record run resume facts: %w", err)
	}
	return nil
}

// SetRunBaseTip records the base tip the run's base check verified against.
func (d *DB) SetRunBaseTip(runID, baseTipSHA string) error {
	if _, err := d.sql.Exec(`UPDATE run_resume_facts SET base_tip_sha = ? WHERE run_id = ?`, baseTipSHA, runID); err != nil {
		return fmt.Errorf("record run base tip: %w", err)
	}
	return nil
}

// SetRunResumedFrom records that a run resumed an earlier one, and the run
// whose decisions a review had last checked by then.
func (d *DB) SetRunResumedFrom(runID, fromRunID, decisionsCheckedRunID string) error {
	if _, err := d.sql.Exec(`UPDATE run_resume_facts SET resumed_from_run_id = ?, decisions_checked_run_id = ? WHERE run_id = ?`, fromRunID, decisionsCheckedRunID, runID); err != nil {
		return fmt.Errorf("record resumed-from run: %w", err)
	}
	return nil
}

// SetRunCertifiedHead records the head the run's Review passed cleanly.
func (d *DB) SetRunCertifiedHead(runID, head string) error {
	if _, err := d.sql.Exec(`UPDATE run_resume_facts SET certified_head_sha = ? WHERE run_id = ?`, head, runID); err != nil {
		return fmt.Errorf("record certified head: %w", err)
	}
	return nil
}

// AdvanceRunCertifiedHead moves a certified run's head to the one after its
// Document commit. A run whose Review did not pass stays uncertified.
func (d *DB) AdvanceRunCertifiedHead(runID, head string) error {
	if _, err := d.sql.Exec(`UPDATE run_resume_facts SET certified_head_sha = ? WHERE run_id = ? AND certified_head_sha != ''`, head, runID); err != nil {
		return fmt.Errorf("advance certified head: %w", err)
	}
	return nil
}

// SetRunMergedHead records the merge commit the run's Merge step made.
func (d *DB) SetRunMergedHead(runID, head string) error {
	if _, err := d.sql.Exec(`UPDATE run_resume_facts SET merged_head_sha = ? WHERE run_id = ?`, head, runID); err != nil {
		return fmt.Errorf("record merged head: %w", err)
	}
	return nil
}

// HeadIsOnlyMergeCommit reports whether the run's head moved past what was
// submitted only by its Merge step's clean merge of the base: the head is
// exactly that merge commit, which holds no work of the pipeline's own. It is
// the one owner of that question for gate admission
// (daemon.refuseWhileUnpublished) and branch custody (branchsync.inspect): a
// fix committed on top of the merge commit, or a push without it, loses
// nothing, and the next run merges the base again. Unreadable facts answer
// false, so ownership fails closed.
func (d *DB) HeadIsOnlyMergeCommit(run *Run) bool {
	if run == nil || run.HeadSHA == "" {
		return false
	}
	facts, err := d.GetRunResumeFacts(run.ID)
	return err == nil && facts != nil && facts.MergedHead != "" && facts.MergedHead == run.HeadSHA
}

// SetRunResumeNote records what the run continued from, or why it did not.
func (d *DB) SetRunResumeNote(runID, note string) error {
	if _, err := d.sql.Exec(`UPDATE run_resume_facts SET resume_note = ? WHERE run_id = ?`, note, runID); err != nil {
		return fmt.Errorf("record resume note: %w", err)
	}
	return nil
}

// CertifiedRun is a run whose Review passed, and the head it certified.
type CertifiedRun struct {
	RunID string
	Head  string
}

// CertifiedRuns lists the repository's certified runs other than excludeRunID,
// newest first, at most limit.
func (d *DB) CertifiedRuns(repoID, excludeRunID string, limit int) ([]CertifiedRun, error) {
	rows, err := d.sql.Query(`
SELECT f.run_id, f.certified_head_sha FROM run_resume_facts f JOIN runs r ON r.id = f.run_id
 WHERE r.repo_id = ? AND r.id != ? AND f.certified_head_sha != ''
 ORDER BY r.id DESC LIMIT ?`, repoID, excludeRunID, limit)
	if err != nil {
		return nil, fmt.Errorf("list certified runs: %w", err)
	}
	defer rows.Close()
	var out []CertifiedRun
	for rows.Next() {
		var c CertifiedRun
		if err := rows.Scan(&c.RunID, &c.Head); err != nil {
			return nil, fmt.Errorf("list certified runs: %w", err)
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// SetRunInterruptedStep records the step a network drop or a daemon restart
// cut the run short in (NM-I3).
func (d *DB) SetRunInterruptedStep(runID, step string) error {
	if _, err := d.sql.Exec(`UPDATE run_resume_facts SET interrupted_step = ? WHERE run_id = ?`, step, runID); err != nil {
		return fmt.Errorf("record interrupted step: %w", err)
	}
	return nil
}

// MarkActiveRunsInterrupted records, for every run still pending or running
// and not in preserved, the step it was running, before daemon recovery fails
// those runs: a restart is an interruption, and a later run on the same head
// resumes that step (NM-I3).
func (d *DB) MarkActiveRunsInterrupted(preserved map[string]struct{}) error {
	exclusion, args := recoveryExclusionClause(preserved)
	_, err := d.sql.Exec(`
UPDATE run_resume_facts SET interrupted_step = (
    SELECT s.step_name FROM step_results s
     WHERE s.run_id = run_resume_facts.run_id AND s.status = 'running'
     LIMIT 1)
 WHERE run_id IN (SELECT id FROM runs WHERE status IN ('pending', 'running')`+exclusion+`)
   AND EXISTS (SELECT 1 FROM step_results s WHERE s.run_id = run_resume_facts.run_id AND s.status = 'running')`, args...)
	if err != nil {
		return fmt.Errorf("mark interrupted runs: %w", err)
	}
	return nil
}

// GetRunResumeFacts returns a run's facts, or nil when none were recorded
// (a run an older daemon started).
func (d *DB) GetRunResumeFacts(runID string) (*RunResumeFacts, error) {
	var f RunResumeFacts
	err := d.sql.QueryRow(
		`SELECT run_id, trusted_config_sha, skips_json, base_tip_sha, resumed_from_run_id, interrupted_step, decisions_checked_run_id, certified_head_sha, resume_note, merged_head_sha FROM run_resume_facts WHERE run_id = ?`, runID,
	).Scan(&f.RunID, &f.TrustedConfig, &f.SkipsJSON, &f.BaseTipSHA, &f.ResumedFromRunID, &f.InterruptedStep, &f.DecisionsCheckedRunID, &f.CertifiedHead, &f.ResumeNote, &f.MergedHead)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get run resume facts: %w", err)
	}
	return &f, nil
}

// GetPreviousRun returns the most recent run on the branch created before
// run, or nil. Run IDs are ULIDs, so an ID order is a creation order even
// within one second.
func (d *DB) GetPreviousRun(repoID, branch, runID string) (*Run, error) {
	row := d.sql.QueryRow(
		`SELECT `+runColumns+` FROM runs
		  WHERE repo_id = ? AND branch = ? AND id < ?
		  ORDER BY id DESC LIMIT 1`,
		repoID, branch, runID)
	var r Run
	err := scanRun(row, &r)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get previous run: %w", err)
	}
	return &r, nil
}
