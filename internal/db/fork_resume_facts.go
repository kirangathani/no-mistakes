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
	// amendments_checked_run_id: the run whose intent amendments a review had
	// last checked when this run resumed, so a review that fails part-way
	// leaves the next run what is still owed (pipeline.amendmentsCheckedRun).
	if _, err := sqlDB.Exec(`ALTER TABLE run_resume_facts ADD COLUMN amendments_checked_run_id TEXT NOT NULL DEFAULT ''`); err != nil && !isDuplicateColumnErr(err) {
		return err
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
	// AmendmentsCheckedRunID is set with ResumedFromRunID, or "" when no
	// review had checked any amendment.
	AmendmentsCheckedRunID string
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
// whose intent amendments a review had last checked by then.
func (d *DB) SetRunResumedFrom(runID, fromRunID, amendmentsCheckedRunID string) error {
	if _, err := d.sql.Exec(`UPDATE run_resume_facts SET resumed_from_run_id = ?, amendments_checked_run_id = ? WHERE run_id = ?`, fromRunID, amendmentsCheckedRunID, runID); err != nil {
		return fmt.Errorf("record resumed-from run: %w", err)
	}
	return nil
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
		`SELECT run_id, trusted_config_sha, skips_json, base_tip_sha, resumed_from_run_id, interrupted_step, amendments_checked_run_id FROM run_resume_facts WHERE run_id = ?`, runID,
	).Scan(&f.RunID, &f.TrustedConfig, &f.SkipsJSON, &f.BaseTipSHA, &f.ResumedFromRunID, &f.InterruptedStep, &f.AmendmentsCheckedRunID)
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
