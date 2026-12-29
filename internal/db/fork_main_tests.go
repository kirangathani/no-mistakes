package db

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/kunchenguid/no-mistakes/internal/types"
)

// Main's old tests (internal/maintests): each run's old-test record, the
// overrides the caller passed (`axi run --main-test-overrides`), and the
// reviewer's verdict on each override the record applied. Fork tables.
const forkMainTestsSQL = `
CREATE TABLE IF NOT EXISTS run_main_tests (
    run_id      TEXT PRIMARY KEY REFERENCES runs(id) ON DELETE CASCADE,
    record_json TEXT NOT NULL,
    updated_at  INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS run_main_test_overrides (
    run_id     TEXT PRIMARY KEY REFERENCES runs(id) ON DELETE CASCADE,
    body       TEXT NOT NULL,
    created_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS main_test_verdicts (
    run_id      TEXT NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
    repo_id     TEXT NOT NULL,
    branch      TEXT NOT NULL,
    file        TEXT NOT NULL,
    name        TEXT NOT NULL,
    status      TEXT NOT NULL,
    main_blob   TEXT NOT NULL,
    branch_blob TEXT NOT NULL,
    verdict     TEXT NOT NULL,
    reason      TEXT NOT NULL,
    created_at  INTEGER NOT NULL,
    PRIMARY KEY (run_id, file, name)
);
CREATE INDEX IF NOT EXISTS idx_main_test_verdicts_content ON main_test_verdicts(repo_id, branch, file, name, main_blob);
`

func migrateForkMainTests(sqlDB *sql.DB) error {
	_, err := sqlDB.Exec(forkMainTestsSQL)
	return err
}

// Verdicts a reviewer gives an override.
const (
	MainTestVerdictApproved   = "approved"
	MainTestVerdictRejected   = "rejected"
	MainTestVerdictAskCaptain = "ask-captain"
)

// ErrMainTestVerdictsPending is returned by a Review completion refused
// because an applied override has no verdict yet.
var ErrMainTestVerdictsPending = errors.New("main-test overrides are awaiting the reviewer's verdict")

// MainTestVerdict is the reviewer's verdict on one override in one run.
type MainTestVerdict struct {
	RunID      string
	File       string
	Name       string
	Status     string
	MainBlob   string
	BranchBlob string
	Verdict    string
	Reason     string
}

// GetMainTestRecord returns a run's old-test record JSON, or "" when its Test
// step stored none.
func (d *DB) GetMainTestRecord(runID string) (string, error) {
	return getMainTestRecord(d.sql, runID)
}

func getMainTestRecord(q querier, runID string) (string, error) {
	var raw string
	err := q.QueryRow(`SELECT record_json FROM run_main_tests WHERE run_id = ?`, runID).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("get main-test record: %w", err)
	}
	return raw, nil
}

// PutMainTestRecord replaces a run's old-test record.
func (d *DB) PutMainTestRecord(runID, recordJSON string) error {
	_, err := d.sql.Exec(`INSERT INTO run_main_tests (run_id, record_json, updated_at) VALUES (?, ?, ?)
 ON CONFLICT(run_id) DO UPDATE SET record_json = excluded.record_json, updated_at = excluded.updated_at`, runID, recordJSON, now())
	if err != nil {
		return fmt.Errorf("put main-test record: %w", err)
	}
	return nil
}

// RecordRunMainTestOverrides stores the overrides file a run was started
// with, once.
func (d *DB) RecordRunMainTestOverrides(runID, body string) error {
	if _, err := d.sql.Exec(`INSERT INTO run_main_test_overrides (run_id, body, created_at) VALUES (?, ?, ?)`, runID, body, now()); err != nil {
		return fmt.Errorf("record main-test overrides: %w", err)
	}
	return nil
}

// GetRunMainTestOverrides returns the overrides a run was started with;
// supplied is false when the flag was not given.
func (d *DB) GetRunMainTestOverrides(runID string) (body string, supplied bool, err error) {
	err = d.sql.QueryRow(`SELECT body FROM run_main_test_overrides WHERE run_id = ?`, runID).Scan(&body)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("get main-test overrides: %w", err)
	}
	return body, true, nil
}

// RecordMainTestVerdicts stores verdicts; the first verdict on a run's
// override stands. It returns the ones it stored.
func (d *DB) RecordMainTestVerdicts(runID string, verdicts []MainTestVerdict) ([]MainTestVerdict, error) {
	tx, err := d.sql.Begin()
	if err != nil {
		return nil, fmt.Errorf("begin record main-test verdicts: %w", err)
	}
	defer tx.Rollback()
	var repoID, branch string
	if err := tx.QueryRow(`SELECT repo_id, branch FROM runs WHERE id = ?`, runID).Scan(&repoID, &branch); err != nil {
		return nil, fmt.Errorf("record main-test verdicts: read run: %w", err)
	}
	ts := now()
	var stored []MainTestVerdict
	for _, v := range verdicts {
		switch v.Verdict {
		case MainTestVerdictApproved, MainTestVerdictRejected, MainTestVerdictAskCaptain:
		default:
			continue
		}
		res, err := tx.Exec(`INSERT OR IGNORE INTO main_test_verdicts (run_id, repo_id, branch, file, name, status, main_blob, branch_blob, verdict, reason, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			runID, repoID, branch, v.File, v.Name, v.Status, v.MainBlob, v.BranchBlob, v.Verdict, v.Reason, ts)
		if err != nil {
			return nil, fmt.Errorf("record main-test verdict: %w", err)
		}
		if n, _ := res.RowsAffected(); n == 1 {
			v.RunID = runID
			stored = append(stored, v)
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit main-test verdicts: %w", err)
	}
	return stored, nil
}

// MainTestVerdicts returns a run's verdicts.
func (d *DB) MainTestVerdicts(runID string) ([]MainTestVerdict, error) {
	rows, err := d.sql.Query(`SELECT run_id, file, name, status, main_blob, branch_blob, verdict, reason FROM main_test_verdicts WHERE run_id = ? ORDER BY file, name`, runID)
	if err != nil {
		return nil, fmt.Errorf("get main-test verdicts: %w", err)
	}
	defer rows.Close()
	var out []MainTestVerdict
	for rows.Next() {
		var v MainTestVerdict
		if err := rows.Scan(&v.RunID, &v.File, &v.Name, &v.Status, &v.MainBlob, &v.BranchBlob, &v.Verdict, &v.Reason); err != nil {
			return nil, fmt.Errorf("get main-test verdicts: %w", err)
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// ApprovedMainTestVerdict returns an approved verdict another run on the same
// branch gave the same override on the same test content (main's and the
// branch's version of the file), or nil.
func (d *DB) ApprovedMainTestVerdict(runID string, t types.MainTest) (*MainTestVerdict, error) {
	var v MainTestVerdict
	err := d.sql.QueryRow(`SELECT v.run_id, v.file, v.name, v.status, v.main_blob, v.branch_blob, v.verdict, v.reason
 FROM main_test_verdicts v JOIN runs r ON r.id = ?
 WHERE v.repo_id = r.repo_id AND v.branch = r.branch AND v.run_id != r.id AND v.file = ? AND v.name = ? AND v.status = ? AND v.main_blob = ? AND v.branch_blob = ? AND v.verdict = ?
 ORDER BY v.created_at DESC LIMIT 1`, runID, t.File, t.Name, t.Status, t.MainBlob, t.BranchBlob, MainTestVerdictApproved).
		Scan(&v.RunID, &v.File, &v.Name, &v.Status, &v.MainBlob, &v.BranchBlob, &v.Verdict, &v.Reason)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get approved main-test verdict: %w", err)
	}
	return &v, nil
}

// mainTestRecordTests is the slice of the record the completion check reads.
type mainTestRecordTests struct {
	Tests []types.MainTest `json:"tests"`
}

// PendingMainTestOverrides returns the tests the run's record covers with an
// override and the run holds no verdict for.
func (d *DB) PendingMainTestOverrides(runID string) ([]types.MainTest, error) {
	return pendingMainTestOverrides(d.sql, runID)
}

func pendingMainTestOverrides(q querier, runID string) ([]types.MainTest, error) {
	raw, err := getMainTestRecord(q, runID)
	if err != nil || raw == "" {
		return nil, err
	}
	var rec mainTestRecordTests
	if err := json.Unmarshal([]byte(raw), &rec); err != nil {
		return nil, fmt.Errorf("read main-test record: %w", err)
	}
	rows, err := q.Query(`SELECT file, name FROM main_test_verdicts WHERE run_id = ?`, runID)
	if err != nil {
		return nil, fmt.Errorf("get main-test verdicts: %w", err)
	}
	judged := map[string]bool{}
	for rows.Next() {
		var f, n string
		if err := rows.Scan(&f, &n); err != nil {
			rows.Close()
			return nil, err
		}
		judged[f+"\x00"+n] = true
	}
	rows.Close()
	var out []types.MainTest
	for _, t := range rec.Tests {
		if t.Override != nil && (t.Status == "failing" || t.Status == "missing") && !judged[t.File+"\x00"+t.Name] {
			out = append(out, t)
		}
	}
	return out, nil
}

func refuseWhileMainTestVerdictsPending(tx *sql.Tx, runID string) error {
	pending, err := pendingMainTestOverrides(tx, runID)
	if err != nil {
		return err
	}
	if len(pending) > 0 {
		return ErrMainTestVerdictsPending
	}
	return nil
}

// CopyMainTestVerdicts gives toRunID every verdict fromRunID holds, for a
// Review carried from that run on the same head.
func (d *DB) CopyMainTestVerdicts(fromRunID, toRunID string) error {
	_, err := d.sql.Exec(`INSERT OR IGNORE INTO main_test_verdicts (run_id, repo_id, branch, file, name, status, main_blob, branch_blob, verdict, reason, created_at)
 SELECT ?, repo_id, branch, file, name, status, main_blob, branch_blob, verdict, reason, created_at FROM main_test_verdicts WHERE run_id = ?`, toRunID, fromRunID)
	if err != nil {
		return fmt.Errorf("copy main-test verdicts: %w", err)
	}
	return nil
}
