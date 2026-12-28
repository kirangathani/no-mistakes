package db

import (
	"database/sql"
	"errors"
	"fmt"
)

// forkIntentReconciliationSQL is the kirangathani fork's record of the intent
// step reconciling a run's dispatch intent with its captured conversation. It
// lives in its own table rather than as columns on runs so upstream merges of
// runs/scanRun stay conflict-free, and so runs.intent keeps the DISPATCH
// intent: a rerun inherits that, never a reconciled text, and reconciles again.
const forkIntentReconciliationSQL = `
CREATE TABLE IF NOT EXISTS intent_reconciliations (
    run_id              TEXT PRIMARY KEY REFERENCES runs(id) ON DELETE CASCADE,
    repo_id             TEXT NOT NULL,
    branch              TEXT NOT NULL,
    dispatch_digest     TEXT NOT NULL,
    conversation_id     TEXT NOT NULL,
    conversation_sha256 TEXT NOT NULL,
    turn_digests_json   TEXT NOT NULL,
    reconciled_intent   TEXT NOT NULL,
    record_json         TEXT NOT NULL,
    reused_from_run_id  TEXT,
    created_at          INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_intent_reconciliations_branch ON intent_reconciliations(repo_id, branch, created_at);
`

func migrateForkIntentReconciliation(sqlDB *sql.DB) error {
	_, err := sqlDB.Exec(forkIntentReconciliationSQL)
	return err
}

// IntentReconciliation is one run's reconciled intent. RecordJSON is the
// step's own record (changes with cited turns, ambiguities, the
// dispatch-to-reconciled diff); the db package stores it opaquely. A record an
// older daemon wrote may also hold decision_record_gaps, which nothing reads.
type IntentReconciliation struct {
	RunID              string
	RepoID             string
	Branch             string
	DispatchDigest     string
	ConversationID     string
	ConversationSHA256 string
	TurnDigestsJSON    string
	ReconciledIntent   string
	RecordJSON         string
	ReusedFromRunID    string
	CreatedAt          int64
}

// RecordIntentReconciliation stores (or, on a crash-resumed intent step,
// replaces) the run's reconciliation.
func (d *DB) RecordIntentReconciliation(r IntentReconciliation) error {
	var reused any
	if r.ReusedFromRunID != "" {
		reused = r.ReusedFromRunID
	}
	_, err := d.sql.Exec(`INSERT OR REPLACE INTO intent_reconciliations
    (run_id, repo_id, branch, dispatch_digest, conversation_id, conversation_sha256,
     turn_digests_json, reconciled_intent, record_json, reused_from_run_id, created_at)
 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.RunID, r.RepoID, r.Branch, r.DispatchDigest, r.ConversationID, r.ConversationSHA256,
		r.TurnDigestsJSON, r.ReconciledIntent, r.RecordJSON, reused, now())
	if err != nil {
		return fmt.Errorf("record intent reconciliation: %w", err)
	}
	return nil
}

const intentReconciliationColumns = `run_id, repo_id, branch, dispatch_digest, conversation_id, conversation_sha256,
    turn_digests_json, reconciled_intent, record_json, COALESCE(reused_from_run_id, ''), created_at`

func scanIntentReconciliation(row interface{ Scan(...any) error }) (*IntentReconciliation, error) {
	var r IntentReconciliation
	err := row.Scan(&r.RunID, &r.RepoID, &r.Branch, &r.DispatchDigest, &r.ConversationID, &r.ConversationSHA256,
		&r.TurnDigestsJSON, &r.ReconciledIntent, &r.RecordJSON, &r.ReusedFromRunID, &r.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read intent reconciliation: %w", err)
	}
	return &r, nil
}

// GetIntentReconciliation returns the run's reconciliation, or nil.
func (d *DB) GetIntentReconciliation(runID string) (*IntentReconciliation, error) {
	return scanIntentReconciliation(d.sql.QueryRow(
		`SELECT `+intentReconciliationColumns+` FROM intent_reconciliations WHERE run_id = ?`, runID))
}

// LatestBranchIntentReconciliation returns the newest reconciliation another
// run on (repoID, branch) recorded, or nil. The intent step's skip rule
// compares against it.
func (d *DB) LatestBranchIntentReconciliation(repoID, branch, excludeRunID string) (*IntentReconciliation, error) {
	return scanIntentReconciliation(d.sql.QueryRow(
		`SELECT `+intentReconciliationColumns+` FROM intent_reconciliations
 WHERE repo_id = ? AND branch = ? AND run_id <> ?
 ORDER BY created_at DESC, rowid DESC LIMIT 1`, repoID, branch, excludeRunID))
}
