package db

import (
	"database/sql"
	"errors"
	"fmt"
)

// forkPRTextSQL is the fork's record of the PR text the coding agent writes
// when pr_text_author is coding-agent (internal/pipeline/steps/pr_text.go): a
// run asks for it when Document starts, the coding agent answers with
// `axi pr-text`, and the PR step uses it. code_digest identifies the reviewed
// code the text describes, so a later run on the same code reuses it.
const forkPRTextSQL = `
CREATE TABLE IF NOT EXISTS run_pr_texts (
    run_id        TEXT PRIMARY KEY REFERENCES runs(id) ON DELETE CASCADE,
    repo_id       TEXT NOT NULL,
    branch        TEXT NOT NULL,
    described_head TEXT NOT NULL,
    code_digest   TEXT NOT NULL,
    files_json    TEXT NOT NULL DEFAULT '[]',
    requested_at  INTEGER NOT NULL,
    title         TEXT NOT NULL DEFAULT '',
    body          TEXT NOT NULL DEFAULT '',
    accepted_at   INTEGER NOT NULL DEFAULT 0,
    reused_from   TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_run_pr_texts_branch ON run_pr_texts(repo_id, branch, code_digest);
`

func migrateForkPRText(sqlDB *sql.DB) error {
	if _, err := sqlDB.Exec(forkPRTextSQL); err != nil {
		return err
	}
	_, err := sqlDB.Exec(forkPRTextAuthorSQL)
	return err
}

// RunPRText is one run's request for PR text and, once accepted, the text.
type RunPRText struct {
	RunID string
	// DescribedHead is the reviewed head the text describes: the head when
	// Document started, before its own commit.
	DescribedHead string
	CodeDigest    string
	FilesJSON     string
	RequestedAt   int64
	Title         string
	Body          string
	// AcceptedAt is 0 while the request is open.
	AcceptedAt int64
	// ReusedFrom is the run whose accepted text this run reused, or "".
	ReusedFrom string
}

// Accepted reports whether the run holds accepted text.
func (t *RunPRText) Accepted() bool { return t != nil && t.AcceptedAt != 0 }

// RequestPRText records a run's request for PR text. A request already
// recorded for the run is kept as it is.
func (d *DB) RequestPRText(runID, repoID, branch, describedHead, digest, filesJSON string) error {
	_, err := d.sql.Exec(`INSERT INTO run_pr_texts (run_id, repo_id, branch, described_head, code_digest, files_json, requested_at) VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(run_id) DO NOTHING`, runID, repoID, branch, describedHead, digest, filesJSON, now())
	if err != nil {
		return fmt.Errorf("request PR text: %w", err)
	}
	return nil
}

// AcceptPRText stores the accepted text on a run's request. reusedFrom names
// the run whose text was reused, or "" for text the coding agent sent.
func (d *DB) AcceptPRText(runID, title, body, reusedFrom string) error {
	res, err := d.sql.Exec(`UPDATE run_pr_texts SET title = ?, body = ?, accepted_at = ?, reused_from = ? WHERE run_id = ?`, title, body, now(), reusedFrom, runID)
	if err != nil {
		return fmt.Errorf("accept PR text: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("accept PR text: run %s has no PR text request", runID)
	}
	return nil
}

// GetRunPRText returns a run's PR text request, or nil when it has none.
func (d *DB) GetRunPRText(runID string) (*RunPRText, error) {
	return d.scanPRText(d.sql.QueryRow(`SELECT run_id, described_head, code_digest, files_json, requested_at, title, body, accepted_at, reused_from FROM run_pr_texts WHERE run_id = ?`, runID))
}

// LatestAcceptedPRText returns the newest accepted text on the branch for
// the same code, or nil.
func (d *DB) LatestAcceptedPRText(repoID, branch, digest, excludeRunID string) (*RunPRText, error) {
	return d.scanPRText(d.sql.QueryRow(`SELECT run_id, described_head, code_digest, files_json, requested_at, title, body, accepted_at, reused_from FROM run_pr_texts
		WHERE repo_id = ? AND branch = ? AND code_digest = ? AND accepted_at != 0 AND run_id != ? ORDER BY run_id DESC LIMIT 1`, repoID, branch, digest, excludeRunID))
}

func (d *DB) scanPRText(row *sql.Row) (*RunPRText, error) {
	var t RunPRText
	err := row.Scan(&t.RunID, &t.DescribedHead, &t.CodeDigest, &t.FilesJSON, &t.RequestedAt, &t.Title, &t.Body, &t.AcceptedAt, &t.ReusedFrom)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read PR text: %w", err)
	}
	return &t, nil
}

// RefusePRText reopens a run's request after the PR step refused its text,
// so only new text releases the step.
func (d *DB) RefusePRText(runID string) error {
	if _, err := d.sql.Exec(`UPDATE run_pr_texts SET accepted_at = 0, reused_from = '' WHERE run_id = ?`, runID); err != nil {
		return fmt.Errorf("refuse PR text: %w", err)
	}
	return nil
}

// forkPRTextAuthorSQL is the per-run choice of who writes the PR text
// (`axi run --pr-text-author`), which wins over the global pr_text_author. A
// run without a row follows the global setting.
const forkPRTextAuthorSQL = `
CREATE TABLE IF NOT EXISTS run_pr_text_authors (
    run_id TEXT PRIMARY KEY REFERENCES runs(id) ON DELETE CASCADE,
    author TEXT NOT NULL
);
`

// SetRunPRTextAuthor records a run's own choice of PR text author.
func (d *DB) SetRunPRTextAuthor(runID, author string) error {
	if _, err := d.sql.Exec(`INSERT INTO run_pr_text_authors (run_id, author) VALUES (?, ?) ON CONFLICT(run_id) DO UPDATE SET author = excluded.author`, runID, author); err != nil {
		return fmt.Errorf("record PR text author: %w", err)
	}
	return nil
}

// GetRunPRTextAuthor returns a run's own choice, or "" when it follows the
// global setting.
func (d *DB) GetRunPRTextAuthor(runID string) (string, error) {
	var author string
	err := d.sql.QueryRow(`SELECT author FROM run_pr_text_authors WHERE run_id = ?`, runID).Scan(&author)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read PR text author: %w", err)
	}
	return author, nil
}
