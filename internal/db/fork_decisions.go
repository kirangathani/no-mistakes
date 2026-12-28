package db

import (
	"database/sql"
	"errors"
	"fmt"
)

// forkDecisionsSQL holds the decisions a run was started with
// (`axi run --decisions`, internal/decisions), as the canonical JSON Lines
// the CLI captured. A run without a row was started without the flag; a row
// with an empty body was started with an empty file. It is its own table so
// upstream merges of runs stay conflict-free.
const forkDecisionsSQL = `
CREATE TABLE IF NOT EXISTS run_decisions (
    run_id     TEXT PRIMARY KEY REFERENCES runs(id) ON DELETE CASCADE,
    body       TEXT NOT NULL,
    created_at INTEGER NOT NULL
);
`

func migrateForkDecisions(sqlDB *sql.DB) error {
	_, err := sqlDB.Exec(forkDecisionsSQL)
	return err
}

// RecordRunDecisions stores a run's decisions once, at its start.
func (d *DB) RecordRunDecisions(runID, body string) error {
	if _, err := d.sql.Exec(`INSERT INTO run_decisions (run_id, body, created_at) VALUES (?, ?, ?)`, runID, body, now()); err != nil {
		return fmt.Errorf("record run decisions: %w", err)
	}
	return nil
}

// GetRunDecisions returns a run's decisions body, and whether any were
// supplied at all.
func (d *DB) GetRunDecisions(runID string) (string, bool, error) {
	var body string
	err := d.sql.QueryRow(`SELECT body FROM run_decisions WHERE run_id = ?`, runID).Scan(&body)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("get run decisions: %w", err)
	}
	return body, true, nil
}

// forkDecisionAdditionsSQL holds, per run, the decisions the intent step found
// in the captured conversation that the run's record lacked, as JSON Lines in
// the --decisions shape. A run's body is the branch's additions up to and
// including its own: it starts as a copy of the latest earlier run's on the
// branch and only ever grows (pipeline.AppendDecisionAdditions), so every
// earlier line stays byte-identical.
const forkDecisionAdditionsSQL = `
CREATE TABLE IF NOT EXISTS run_decision_additions (
    run_id     TEXT PRIMARY KEY REFERENCES runs(id) ON DELETE CASCADE,
    repo_id    TEXT NOT NULL,
    branch     TEXT NOT NULL,
    body       TEXT NOT NULL,
    created_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_run_decision_additions_branch ON run_decision_additions(repo_id, branch, run_id);
`

func migrateForkDecisionAdditions(sqlDB *sql.DB) error {
	_, err := sqlDB.Exec(forkDecisionAdditionsSQL)
	return err
}

// SetRunDecisionAdditions stores a run's additions body.
func (d *DB) SetRunDecisionAdditions(runID, repoID, branch, body string) error {
	_, err := d.sql.Exec(`INSERT INTO run_decision_additions (run_id, repo_id, branch, body, created_at) VALUES (?, ?, ?, ?, ?)
 ON CONFLICT(run_id) DO UPDATE SET body = excluded.body`, runID, repoID, branch, body, now())
	if err != nil {
		return fmt.Errorf("record decision additions: %w", err)
	}
	return nil
}

// GetRunDecisionAdditions returns a run's additions body, or "" when it has
// none.
func (d *DB) GetRunDecisionAdditions(runID string) (string, error) {
	var body string
	err := d.sql.QueryRow(`SELECT body FROM run_decision_additions WHERE run_id = ?`, runID).Scan(&body)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("get decision additions: %w", err)
	}
	return body, nil
}

// LatestBranchDecisionAdditions returns the additions body of the newest run
// on (repoID, branch) created before runID, or "". Run IDs are ULIDs, so ID
// order is creation order.
func (d *DB) LatestBranchDecisionAdditions(repoID, branch, runID string) (string, error) {
	var body string
	err := d.sql.QueryRow(`SELECT body FROM run_decision_additions
 WHERE repo_id = ? AND branch = ? AND run_id < ?
 ORDER BY run_id DESC LIMIT 1`, repoID, branch, runID).Scan(&body)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("get branch decision additions: %w", err)
	}
	return body, nil
}

// BranchRunDecisionBodies returns the decisions records of the runs on
// (repoID, branch) created before runID, oldest first.
func (d *DB) BranchRunDecisionBodies(repoID, branch, runID string) ([]string, error) {
	rows, err := d.sql.Query(`SELECT d.body FROM run_decisions d JOIN runs r ON r.id = d.run_id
 WHERE r.repo_id = ? AND r.branch = ? AND r.id < ?
 ORDER BY r.id`, repoID, branch, runID)
	if err != nil {
		return nil, fmt.Errorf("list branch decisions: %w", err)
	}
	defer rows.Close()
	var bodies []string
	for rows.Next() {
		var body string
		if err := rows.Scan(&body); err != nil {
			return nil, fmt.Errorf("list branch decisions: %w", err)
		}
		bodies = append(bodies, body)
	}
	return bodies, rows.Err()
}
