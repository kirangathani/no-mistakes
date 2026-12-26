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
