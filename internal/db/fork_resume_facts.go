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
	_, err := sqlDB.Exec(forkResumeFactsSQL)
	return err
}

// RunResumeFacts is one run's fence inputs.
type RunResumeFacts struct {
	RunID            string
	TrustedConfigSHA string
	SkipsJSON        string
	BaseTipSHA       string
	ResumedFromRunID string
}

// RecordRunResumeFacts stores the facts known when the run starts.
func (d *DB) RecordRunResumeFacts(runID, trustedConfigSHA, skipsJSON string) error {
	_, err := d.sql.Exec(
		`INSERT INTO run_resume_facts (run_id, trusted_config_sha, skips_json, created_at) VALUES (?, ?, ?, ?)
		 ON CONFLICT(run_id) DO UPDATE SET trusted_config_sha = excluded.trusted_config_sha, skips_json = excluded.skips_json`,
		runID, trustedConfigSHA, skipsJSON, now())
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

// SetRunResumedFrom records that a run resumed an earlier one.
func (d *DB) SetRunResumedFrom(runID, fromRunID string) error {
	if _, err := d.sql.Exec(`UPDATE run_resume_facts SET resumed_from_run_id = ? WHERE run_id = ?`, fromRunID, runID); err != nil {
		return fmt.Errorf("record resumed-from run: %w", err)
	}
	return nil
}

// GetRunResumeFacts returns a run's facts, or nil when none were recorded
// (a run an older daemon started).
func (d *DB) GetRunResumeFacts(runID string) (*RunResumeFacts, error) {
	var f RunResumeFacts
	err := d.sql.QueryRow(
		`SELECT run_id, trusted_config_sha, skips_json, base_tip_sha, resumed_from_run_id FROM run_resume_facts WHERE run_id = ?`, runID,
	).Scan(&f.RunID, &f.TrustedConfigSHA, &f.SkipsJSON, &f.BaseTipSHA, &f.ResumedFromRunID)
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
