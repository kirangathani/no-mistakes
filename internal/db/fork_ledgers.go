package db

import (
	"database/sql"
	"errors"
	"fmt"
)

// forkLedgersSQL holds the fork's per-run records of partial progress, so a
// retry or a resumed run repeats only unfinished or affected work:
//   - command_ledgers: per-file results of a batched {files} command (NM-G3);
//   - browser_coverage: the per-test coverage map of a run's browser tests
//     (NM-D3);
//   - approved_screenshots: screenshots the screenshot check passed, by pixel
//     hash, so an identical image is passed again with no agent turn (NM-D2).
//
// They live in their own tables so upstream merges of the core schema stay
// conflict-free.
const forkLedgersSQL = `
CREATE TABLE IF NOT EXISTS command_ledgers (
    run_id      TEXT NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
    step_name   TEXT NOT NULL,
    command_key TEXT NOT NULL,
    ledger_json TEXT NOT NULL,
    updated_at  INTEGER NOT NULL,
    PRIMARY KEY (run_id, step_name, command_key)
);
CREATE TABLE IF NOT EXISTS browser_coverage (
    run_id     TEXT PRIMARY KEY REFERENCES runs(id) ON DELETE CASCADE,
    map_json   TEXT NOT NULL,
    updated_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS approved_screenshots (
    repo_id         TEXT NOT NULL REFERENCES repos(id) ON DELETE CASCADE,
    name            TEXT NOT NULL,
    expectation_sha TEXT NOT NULL,
    pixel_sha       TEXT NOT NULL,
    run_id          TEXT NOT NULL,
    approved_at     INTEGER NOT NULL,
    PRIMARY KEY (repo_id, name, expectation_sha, pixel_sha)
);
`

func migrateForkLedgers(sqlDB *sql.DB) error {
	_, err := sqlDB.Exec(forkLedgersSQL)
	return err
}

// GetCommandLedger returns a run's ledger for one batched command, or "" when
// none was recorded.
func (d *DB) GetCommandLedger(runID, stepName, commandKey string) (string, error) {
	var ledger string
	err := d.sql.QueryRow(
		`SELECT ledger_json FROM command_ledgers WHERE run_id = ? AND step_name = ? AND command_key = ?`,
		runID, stepName, commandKey,
	).Scan(&ledger)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("get command ledger: %w", err)
	}
	return ledger, nil
}

// PutCommandLedger replaces a run's ledger for one batched command.
func (d *DB) PutCommandLedger(runID, stepName, commandKey, ledgerJSON string) error {
	_, err := d.sql.Exec(
		`INSERT INTO command_ledgers (run_id, step_name, command_key, ledger_json, updated_at) VALUES (?, ?, ?, ?, ?)
		 ON CONFLICT(run_id, step_name, command_key) DO UPDATE SET ledger_json = excluded.ledger_json, updated_at = excluded.updated_at`,
		runID, stepName, commandKey, ledgerJSON, now())
	if err != nil {
		return fmt.Errorf("put command ledger: %w", err)
	}
	return nil
}

// GetBrowserCoverage returns a run's browser coverage map, or "" when none
// was recorded.
func (d *DB) GetBrowserCoverage(runID string) (string, error) {
	var m string
	err := d.sql.QueryRow(`SELECT map_json FROM browser_coverage WHERE run_id = ?`, runID).Scan(&m)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("get browser coverage: %w", err)
	}
	return m, nil
}

// PutBrowserCoverage replaces a run's browser coverage map.
func (d *DB) PutBrowserCoverage(runID, mapJSON string) error {
	_, err := d.sql.Exec(
		`INSERT INTO browser_coverage (run_id, map_json, updated_at) VALUES (?, ?, ?)
		 ON CONFLICT(run_id) DO UPDATE SET map_json = excluded.map_json, updated_at = excluded.updated_at`,
		runID, mapJSON, now())
	if err != nil {
		return fmt.Errorf("put browser coverage: %w", err)
	}
	return nil
}

// ScreenshotApproved reports whether the screenshot check already passed this
// exact image (pixel hash) for this name and expectation in the repository.
func (d *DB) ScreenshotApproved(repoID, name, expectationSHA, pixelSHA string) (bool, error) {
	var n int
	err := d.sql.QueryRow(
		`SELECT COUNT(*) FROM approved_screenshots WHERE repo_id = ? AND name = ? AND expectation_sha = ? AND pixel_sha = ?`,
		repoID, name, expectationSHA, pixelSHA,
	).Scan(&n)
	if err != nil {
		return false, fmt.Errorf("read approved screenshots: %w", err)
	}
	return n > 0, nil
}

// ApproveScreenshot records an image the screenshot check passed.
// ponytail: rows are never pruned; add retention if a repository's row count
// ever matters (each is a few hundred bytes).
func (d *DB) ApproveScreenshot(repoID, name, expectationSHA, pixelSHA, runID string) error {
	_, err := d.sql.Exec(
		`INSERT INTO approved_screenshots (repo_id, name, expectation_sha, pixel_sha, run_id, approved_at) VALUES (?, ?, ?, ?, ?, ?)
		 ON CONFLICT(repo_id, name, expectation_sha, pixel_sha) DO UPDATE SET run_id = excluded.run_id, approved_at = excluded.approved_at`,
		repoID, name, expectationSHA, pixelSHA, runID, now())
	if err != nil {
		return fmt.Errorf("approve screenshot: %w", err)
	}
	return nil
}
