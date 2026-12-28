package db

import (
	"database/sql"
	"errors"
	"fmt"

	"github.com/kunchenguid/no-mistakes/internal/types"
)

// Decision changes sent to a run after it started (`axi change-decisions`,
// pipeline/decision_changes.go), and the reviewer's verdict on each. Fork
// tables, so upstream merges of runs stay conflict-free.
//
// Every stored change has a version per (run, key), starting at 1. A change is
// pending while the LATEST version of its key has no verdict; an older
// version's verdict never covers a newer one, and a superseded version needs
// none. Both tables are append-only.
const forkDecisionChangesSQL = `
CREATE TABLE IF NOT EXISTS run_decision_changes (
    run_id     TEXT NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
    key        TEXT NOT NULL,
    version    INTEGER NOT NULL,
    kind       TEXT NOT NULL,
    body       TEXT NOT NULL,
    asks       INTEGER NOT NULL DEFAULT 0,
    created_at INTEGER NOT NULL,
    PRIMARY KEY (run_id, key, version)
);
CREATE TABLE IF NOT EXISTS run_decision_verdicts (
    run_id     TEXT NOT NULL,
    key        TEXT NOT NULL,
    version    INTEGER NOT NULL,
    verdict    TEXT NOT NULL,
    reason     TEXT NOT NULL,
    created_at INTEGER NOT NULL,
    PRIMARY KEY (run_id, key, version),
    FOREIGN KEY (run_id, key, version) REFERENCES run_decision_changes(run_id, key, version) ON DELETE CASCADE
);
`

func migrateForkDecisionChanges(sqlDB *sql.DB) error {
	_, err := sqlDB.Exec(forkDecisionChangesSQL)
	return err
}

// Decision change kinds: a set adds or replaces the key's decision (body is
// its --decisions JSON line), a withdraw removes it (body is the decision it
// removed).
const (
	DecisionChangeSet      = "set"
	DecisionChangeWithdraw = "withdraw"
)

// Verdicts a reviewer may give a decision change.
const (
	DecisionVerdictUnaffected  = "unaffected"
	DecisionVerdictNeedsChange = "needs-change"
)

// ErrDecisionChangesPending is returned by a completion that refused because
// a decision change has no verdict yet.
var ErrDecisionChangesPending = errors.New("decision changes are awaiting the reviewer's verdict")

// DecisionChange is one stored version.
type DecisionChange struct {
	RunID     string
	Key       string
	Version   int
	Kind      string
	Body      string
	Asks      int
	CreatedAt int64
	// Verdict and Reason are empty while the version has none.
	Verdict string
	Reason  string
}

// DecisionVerdict is the reviewer's verdict on one version.
type DecisionVerdict struct {
	Key     string
	Version int
	Verdict string
	Reason  string
}

// DecisionChangeInput is one change to store: Kind and Body as on
// DecisionChange.
type DecisionChangeInput struct {
	Key  string
	Kind string
	Body string
}

type querier interface {
	Query(query string, args ...any) (*sql.Rows, error)
	QueryRow(query string, args ...any) *sql.Row
}

// StoreDecisionChanges stores each change as the next version of its key, in
// one transaction, and returns the versions it stored with the run's status as
// that transaction read it. A change whose kind and body equal the key's
// latest stored version creates nothing, so sending identical content again is
// a no-op. Comparing against the run's starting decisions is the caller's.
func (d *DB) StoreDecisionChanges(runID string, changes []DecisionChangeInput) ([]DecisionChange, types.RunStatus, error) {
	tx, err := d.sql.Begin()
	if err != nil {
		return nil, "", fmt.Errorf("begin store decision changes: %w", err)
	}
	defer tx.Rollback()
	var status types.RunStatus
	if err := tx.QueryRow(`SELECT status FROM runs WHERE id = ?`, runID).Scan(&status); err != nil {
		return nil, "", fmt.Errorf("store decision changes: read run: %w", err)
	}
	ts := now()
	var stored []DecisionChange
	for _, c := range changes {
		var version int
		var kind, body string
		err := tx.QueryRow(`SELECT version, kind, body FROM run_decision_changes WHERE run_id = ? AND key = ? ORDER BY version DESC LIMIT 1`, runID, c.Key).Scan(&version, &kind, &body)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, "", fmt.Errorf("store decision changes: %w", err)
		}
		if err == nil && kind == c.Kind && body == c.Body {
			continue
		}
		version++
		if _, err := tx.Exec(`INSERT INTO run_decision_changes (run_id, key, version, kind, body, created_at) VALUES (?, ?, ?, ?, ?, ?)`, runID, c.Key, version, c.Kind, c.Body, ts); err != nil {
			return nil, "", fmt.Errorf("store decision change: %w", err)
		}
		stored = append(stored, DecisionChange{RunID: runID, Key: c.Key, Version: version, Kind: c.Kind, Body: c.Body, CreatedAt: ts})
	}
	if err := tx.Commit(); err != nil {
		return nil, "", fmt.Errorf("commit decision changes: %w", err)
	}
	return stored, status, nil
}

const decisionChangeColumns = `c.run_id, c.key, c.version, c.kind, c.body, c.asks, c.created_at, COALESCE(v.verdict, ''), COALESCE(v.reason, '')`

func scanDecisionChanges(rows *sql.Rows) ([]DecisionChange, error) {
	defer rows.Close()
	var out []DecisionChange
	for rows.Next() {
		var c DecisionChange
		if err := rows.Scan(&c.RunID, &c.Key, &c.Version, &c.Kind, &c.Body, &c.Asks, &c.CreatedAt, &c.Verdict, &c.Reason); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// DecisionChanges returns every stored version for a run, in the order stored.
func (d *DB) DecisionChanges(runID string) ([]DecisionChange, error) {
	rows, err := d.sql.Query(`SELECT `+decisionChangeColumns+` FROM run_decision_changes c
 LEFT JOIN run_decision_verdicts v ON v.run_id = c.run_id AND v.key = c.key AND v.version = c.version
 WHERE c.run_id = ? ORDER BY c.rowid`, runID)
	if err != nil {
		return nil, fmt.Errorf("get decision changes: %w", err)
	}
	out, err := scanDecisionChanges(rows)
	if err != nil {
		return nil, fmt.Errorf("get decision changes: %w", err)
	}
	return out, nil
}

func pendingDecisionChanges(q querier, runID string) ([]DecisionChange, error) {
	rows, err := q.Query(`SELECT `+decisionChangeColumns+` FROM run_decision_changes c
 LEFT JOIN run_decision_verdicts v ON v.run_id = c.run_id AND v.key = c.key AND v.version = c.version
 WHERE c.run_id = ? AND v.verdict IS NULL
   AND c.version = (SELECT MAX(version) FROM run_decision_changes l WHERE l.run_id = c.run_id AND l.key = c.key)
 ORDER BY c.rowid`, runID)
	if err != nil {
		return nil, fmt.Errorf("get pending decision changes: %w", err)
	}
	out, err := scanDecisionChanges(rows)
	if err != nil {
		return nil, fmt.Errorf("get pending decision changes: %w", err)
	}
	return out, nil
}

// PendingDecisionChanges returns the latest version of every key that has no
// verdict for that exact version.
func (d *DB) PendingDecisionChanges(runID string) ([]DecisionChange, error) {
	return pendingDecisionChanges(d.sql, runID)
}

// RecordDecisionVerdicts stores verdicts for versions the run holds. A verdict
// for a version that was never stored, or one that already has a verdict, is
// ignored: the first verdict on a version stands. It returns the verdicts it
// stored.
func (d *DB) RecordDecisionVerdicts(runID string, verdicts []DecisionVerdict) ([]DecisionVerdict, error) {
	tx, err := d.sql.Begin()
	if err != nil {
		return nil, fmt.Errorf("begin record decision verdicts: %w", err)
	}
	defer tx.Rollback()
	ts := now()
	var stored []DecisionVerdict
	for _, v := range verdicts {
		if v.Verdict != DecisionVerdictUnaffected && v.Verdict != DecisionVerdictNeedsChange {
			continue
		}
		result, err := tx.Exec(`INSERT OR IGNORE INTO run_decision_verdicts (run_id, key, version, verdict, reason, created_at)
 SELECT ?, ?, ?, ?, ?, ? WHERE EXISTS (SELECT 1 FROM run_decision_changes WHERE run_id = ? AND key = ? AND version = ?)`,
			runID, v.Key, v.Version, v.Verdict, v.Reason, ts, runID, v.Key, v.Version)
		if err != nil {
			return nil, fmt.Errorf("record decision verdict: %w", err)
		}
		if n, _ := result.RowsAffected(); n == 1 {
			stored = append(stored, v)
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit decision verdicts: %w", err)
	}
	return stored, nil
}

// CountDecisionChangeAsks adds one to the times each version was sent to the
// reviewer, so the bound on asking survives a daemon restart.
func (d *DB) CountDecisionChangeAsks(runID string, changes []DecisionChange) error {
	for _, c := range changes {
		if _, err := d.sql.Exec(`UPDATE run_decision_changes SET asks = asks + 1 WHERE run_id = ? AND key = ? AND version = ?`, runID, c.Key, c.Version); err != nil {
			return fmt.Errorf("count decision change asks: %w", err)
		}
	}
	return nil
}

func refuseWhileDecisionsPending(tx *sql.Tx, runID string) error {
	pending, err := pendingDecisionChanges(tx, runID)
	if err != nil {
		return err
	}
	if len(pending) > 0 {
		return ErrDecisionChangesPending
	}
	return nil
}

// CompleteRunUnlessDecisionsPending marks a run completed, recording the
// verified head when one is given, in the same transaction that finds no
// decision change pending; otherwise it changes nothing and returns
// ErrDecisionChangesPending. A change stored at that moment is therefore
// either seen here or stored after the run is completed, where the reopen
// path takes it.
func (d *DB) CompleteRunUnlessDecisionsPending(runID, verifiedHead string) error {
	tx, err := d.sql.Begin()
	if err != nil {
		return fmt.Errorf("begin complete run: %w", err)
	}
	defer tx.Rollback()
	if err := refuseWhileDecisionsPending(tx, runID); err != nil {
		return err
	}
	ts := now()
	if verifiedHead != "" {
		_, err = tx.Exec(`UPDATE runs SET status = ?, head_sha = ?, push_active = 0, terminal_head_verified_at = ?, updated_at = ? WHERE id = ?`, types.RunCompleted, verifiedHead, ts, ts, runID)
	} else {
		_, err = tx.Exec(`UPDATE runs SET status = ?, push_active = 0, terminal_head_verified_at = NULL, updated_at = ? WHERE id = ?`, types.RunCompleted, ts, runID)
	}
	if err != nil {
		return fmt.Errorf("update run status: %w", err)
	}
	return tx.Commit()
}

// ReopenCompletedRun returns a completed run to running, only while it is
// still completed, so two reopens cannot both win.
func (d *DB) ReopenCompletedRun(runID string) (bool, error) {
	result, err := d.sql.Exec(`UPDATE runs SET status = ?, updated_at = ? WHERE id = ? AND status = ?`, types.RunRunning, now(), runID, types.RunCompleted)
	if err != nil {
		return false, fmt.Errorf("reopen run: %w", err)
	}
	n, err := result.RowsAffected()
	return n == 1, err
}
