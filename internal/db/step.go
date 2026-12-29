package db

import (
	"database/sql"
	"fmt"
	"strings"

	"github.com/kunchenguid/no-mistakes/internal/types"
)

// StepResult represents the result of a pipeline step execution.
type StepResult struct {
	ID             string
	RunID          string
	StepName       types.StepName
	StepOrder      int
	Status         types.StepStatus
	ExitCode       *int
	DurationMS     *int64
	LogPath        *string
	FindingsJSON   *string
	Error          *string
	StartedAt      *int64
	RoundStartedAt *int64
	CompletedAt    *int64
	LastActivityAt *int64
	LastActivity   *string
	AgentPID       *int
	AutoFixLimit   *int
	// OverrideReason is non-nil exactly when a human answered ActionApprove on
	// this step's gate despite an unresolved condition (currently: the CI
	// step's live checks were still failing, or the Test step's configured
	// commands.test exited non-zero). See
	// pipeline.ApprovalOverrideVerifier and Executor's two ActionApprove sites.
	OverrideReason *string
	// ApprovalReason records an explicit Test-gate approval independently of
	// the configured-command waiver used by PR enforcement. NULL means no
	// recorded approval; an empty string means approved without a reason.
	ApprovalReason *string
	// SkipReason records an automatic PR/CI skip, distinct from an explicit
	// per-run skip. Legacy rows have no recorded reason.
	SkipReason *string
}

const stepResultColumns = `id, run_id, step_name, step_order, status, exit_code, duration_ms, log_path, findings_json, error, started_at, completed_at, last_activity_at, last_activity, agent_pid, auto_fix_limit`

// readableStepResultColumns tolerates databases that predate the optional
// columns. The ci_fix_attempts column is no longer read: the CI step's fix
// rounds are counted by the executor from the round history, exactly like
// every other step's, and the column only remains because migrations are
// append-only.
func (d *DB) readableStepResultColumns() string {
	columns := stepResultColumns
	if d.hasColumn("step_results", "round_started_at") {
		columns += ", round_started_at"
	} else {
		columns += ", NULL AS round_started_at"
	}
	if d.hasColumn("step_results", "override_reason") {
		columns += ", override_reason"
	} else {
		columns += ", NULL AS override_reason"
	}
	if d.hasColumn("step_results", "skip_reason") {
		columns += ", skip_reason"
	} else {
		columns += ", NULL AS skip_reason"
	}
	if d.hasColumn("step_results", "approval_reason") {
		columns += ", approval_reason"
	} else {
		columns += ", NULL AS approval_reason"
	}
	return columns
}

// InsertStepResult creates a new step result record.
func (d *DB) InsertStepResult(runID string, stepName types.StepName) (*StepResult, error) {
	s := &StepResult{
		ID:        newID(),
		RunID:     runID,
		StepName:  stepName,
		StepOrder: stepName.Order(),
		Status:    types.StepStatusPending,
	}
	_, err := d.sql.Exec(
		`INSERT INTO step_results (id, run_id, step_name, step_order, status) VALUES (?, ?, ?, ?, ?)`,
		s.ID, s.RunID, s.StepName, s.StepOrder, s.Status,
	)
	if err != nil {
		return nil, fmt.Errorf("insert step result: %w", err)
	}
	return s, nil
}

// GetStepResult returns a step result by ID.
func (d *DB) GetStepResult(id string) (*StepResult, error) {
	s := &StepResult{}
	err := d.sql.QueryRow(
		`SELECT `+d.readableStepResultColumns()+` FROM step_results WHERE id = ?`, id,
	).Scan(&s.ID, &s.RunID, &s.StepName, &s.StepOrder, &s.Status, &s.ExitCode, &s.DurationMS, &s.LogPath, &s.FindingsJSON, &s.Error, &s.StartedAt, &s.CompletedAt, &s.LastActivityAt, &s.LastActivity, &s.AgentPID, &s.AutoFixLimit, &s.RoundStartedAt, &s.OverrideReason, &s.SkipReason, &s.ApprovalReason)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get step result: %w", err)
	}
	return s, nil
}

// GetStepsByRun returns all step results for a run, in execution order.
//
// The `id` tie-break is load-bearing: a custom gate shares its anchor's
// step_order, so a run can hold duplicate sort keys, and SQLite does not define
// the order of rows with equal keys. Executor.recoveredGate matches these rows
// to the executor's step list POSITIONALLY, so an unspecified tie order would
// make every parked run in a gates-configured repository unrecoverable. Step
// ids are monotonic ULIDs, so ordering by id reproduces insertion - that is,
// execution - order deterministically.
func (d *DB) GetStepsByRun(runID string) ([]*StepResult, error) {
	rows, err := d.sql.Query(
		`SELECT `+d.readableStepResultColumns()+` FROM step_results WHERE run_id = ? ORDER BY step_order, id`, runID,
	)
	if err != nil {
		return nil, fmt.Errorf("get steps by run: %w", err)
	}
	defer rows.Close()
	var steps []*StepResult
	for rows.Next() {
		s := &StepResult{}
		if err := rows.Scan(&s.ID, &s.RunID, &s.StepName, &s.StepOrder, &s.Status, &s.ExitCode, &s.DurationMS, &s.LogPath, &s.FindingsJSON, &s.Error, &s.StartedAt, &s.CompletedAt, &s.LastActivityAt, &s.LastActivity, &s.AgentPID, &s.AutoFixLimit, &s.RoundStartedAt, &s.OverrideReason, &s.SkipReason, &s.ApprovalReason); err != nil {
			return nil, fmt.Errorf("scan step result: %w", err)
		}
		steps = append(steps, s)
	}
	return steps, rows.Err()
}

// RestartStepRound returns a parked step to running for a retry: a new round
// of the same step, so its round clock restarts and any approval or override
// reason recorded at the gate it leaves is cleared. started_at stays the clock
// of the enclosing step.
func (d *DB) RestartStepRound(id string) error {
	ts := now()
	_, err := d.sql.Exec(`UPDATE step_results SET status = ?, round_started_at = ?, last_activity_at = ?, last_activity = ?, override_reason = NULL, approval_reason = NULL WHERE id = ?`, types.StepStatusRunning, ts, ts, "retry", id)
	if err != nil {
		return fmt.Errorf("restart step round: %w", err)
	}
	return nil
}

// UpdateStepStatus updates a step's status.
func (d *DB) UpdateStepStatus(id string, status types.StepStatus) error {
	_, err := d.sql.Exec(`UPDATE step_results SET status = ?, last_activity_at = ?, last_activity = ? WHERE id = ?`, status, now(), fmt.Sprintf("status: %s", status), id)
	if err != nil {
		return fmt.Errorf("update step status: %w", err)
	}
	return nil
}

// UpdateStepStatusWithDuration updates a step's status and execution duration together.
func (d *DB) UpdateStepStatusWithDuration(id string, status types.StepStatus, durationMS int64) error {
	_, err := d.sql.Exec(`UPDATE step_results SET status = ?, duration_ms = ?, last_activity_at = ?, last_activity = ? WHERE id = ?`, status, durationMS, now(), fmt.Sprintf("status: %s", status), id)
	if err != nil {
		return fmt.Errorf("update step status with duration: %w", err)
	}
	return nil
}

func (d *DB) ParkStepForApproval(runID, stepID string, status types.StepStatus, exitCode int, durationMS int64, findingsJSON *string) error {
	tx, err := d.sql.Begin()
	if err != nil {
		return fmt.Errorf("begin approval park: %w", err)
	}
	defer tx.Rollback()

	ts := now()
	stepResult, err := tx.Exec(
		`UPDATE step_results SET status = ?, exit_code = ?, duration_ms = ?, findings_json = ?, last_activity_at = ?, last_activity = ? WHERE id = ?`,
		status, exitCode, durationMS, findingsJSON, ts, fmt.Sprintf("status: %s", status), stepID,
	)
	if err != nil {
		return fmt.Errorf("park step for approval: %w", err)
	}
	changed, err := stepResult.RowsAffected()
	if err != nil {
		return fmt.Errorf("park step for approval rows affected: %w", err)
	}
	if changed != 1 {
		return fmt.Errorf("park step for approval: updated %d rows", changed)
	}
	runResult, err := tx.Exec(
		`UPDATE runs SET awaiting_agent_since = ?, updated_at = ? WHERE id = ?`,
		ts, ts, runID,
	)
	if err != nil {
		return fmt.Errorf("mark run awaiting approval: %w", err)
	}
	changed, err = runResult.RowsAffected()
	if err != nil {
		return fmt.Errorf("mark run awaiting approval rows affected: %w", err)
	}
	if changed != 1 {
		return fmt.Errorf("mark run awaiting approval: updated %d rows", changed)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit approval park: %w", err)
	}
	return nil
}

// StartStep marks a step as running with a started_at timestamp.
func (d *DB) StartStep(id string) error {
	ts := now()
	_, err := d.sql.Exec(`UPDATE step_results SET status = ?, started_at = ?, round_started_at = ?, last_activity_at = ?, last_activity = ?, agent_pid = NULL, auto_fix_limit = NULL WHERE id = ?`, types.StepStatusRunning, ts, ts, ts, "step started", id)
	if err != nil {
		return fmt.Errorf("start step: %w", err)
	}
	return nil
}

// SetStepOverrideReason records that a human answered ActionApprove on this
// step's gate despite an unresolved external condition (see
// pipeline.ApprovalOverrideVerifier). Called alongside, not instead of, the
// normal step-completion write: it never changes Status, only annotates why
// the completion happened without the condition that raised the gate having
// cleared. reason must be non-empty; the column stays NULL for every
// ordinarily-resolved step, which is what marks a run "verified green".
func (d *DB) SetStepOverrideReason(id string, reason string) error {
	if reason == "" {
		return fmt.Errorf("set step override reason: reason must not be empty")
	}
	if _, err := d.sql.Exec(`UPDATE step_results SET override_reason = ? WHERE id = ?`, reason, id); err != nil {
		return fmt.Errorf("set step override reason: %w", err)
	}
	return nil
}

// SetTestApprovalReason preserves the operator's explanation without changing
// the command failure marker or its PR-enforcement policy.
func (d *DB) SetTestApprovalReason(id, reason string) error {
	result, err := d.sql.Exec(`UPDATE step_results SET approval_reason = ? WHERE id = ? AND step_name = ? AND status IN (?, ?)`,
		reason, id, types.StepTest, types.StepStatusAwaitingApproval, types.StepStatusFixReview)
	if err != nil {
		return fmt.Errorf("record Test approval reason: %w", err)
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return fmt.Errorf("record Test approval reason: parked Test step not found")
	}
	return nil
}

// TestOverrideReason qualifies completed Test exceptions on both snapshot and
// event paths. Only an approval past a failing configured command or a no-go
// verdict (or an inconclusive one an older daemon recorded) is an exception;
// approving anything else keeps its recorded reason but completes normally.
// Older command overrides still qualify without a recorded reason.
func (s *StepResult) TestOverrideReason() string {
	if s.StepName != types.StepTest || s.Status != types.StepStatusCompleted {
		return ""
	}
	condition := s.testExceptionCondition()
	if condition == "" {
		return ""
	}
	if s.ApprovalReason == nil {
		return condition
	}
	reason := *s.ApprovalReason
	if strings.TrimSpace(reason) == "" {
		reason = "no operator reason supplied"
	}
	return strings.TrimSpace(condition + "\nTest exception approved: " + reason)
}

func (s *StepResult) testExceptionCondition() string {
	if s.OverrideReason != nil && strings.TrimSpace(*s.OverrideReason) != "" {
		return *s.OverrideReason
	}
	if s.FindingsJSON == nil {
		return ""
	}
	findings, err := types.ParseFindingsJSON(*s.FindingsJSON)
	if err != nil {
		if s.ApprovalReason != nil {
			return "approved Test evidence could not be read"
		}
		return ""
	}
	switch findings.Verdict {
	case types.TestVerdictNoGo, types.TestVerdictInconclusive:
		return "test verdict: " + findings.Verdict
	}
	return ""
}

// CompleteStep marks a step as completed with timing and result info.
func (d *DB) CompleteStep(id string, exitCode int, durationMS int64, logPath string) error {
	return d.CompleteStepWithStatus(id, types.StepStatusCompleted, exitCode, durationMS, logPath)
}

// CompleteStepWithStatus marks a step as finished with timing and result info.
func (d *DB) CompleteStepWithStatus(id string, status types.StepStatus, exitCode int, durationMS int64, logPath string) error {
	return d.completeStep(id, status, exitCode, durationMS, logPath, "")
}

// CompleteSkippedStep atomically preserves the automatic skip cause with its status.
func (d *DB) CompleteSkippedStep(id string, exitCode int, durationMS int64, logPath, reason string) error {
	return d.completeStep(id, types.StepStatusSkipped, exitCode, durationMS, logPath, reason)
}

func (d *DB) completeStep(id string, status types.StepStatus, exitCode int, durationMS int64, logPath, skipReason string) error {
	_, err := d.sql.Exec(
		`UPDATE step_results SET status = ?, exit_code = ?, duration_ms = ?, log_path = ?, completed_at = ?, last_activity_at = ?, last_activity = ?, agent_pid = NULL, skip_reason = NULLIF(?, ''), override_reason = CASE WHEN ? THEN NULL ELSE override_reason END, approval_reason = CASE WHEN ? THEN NULL ELSE approval_reason END WHERE id = ?`,
		status, exitCode, durationMS, logPath, now(), now(), fmt.Sprintf("status: %s", status), skipReason, status == types.StepStatusSkipped, status == types.StepStatusSkipped, id,
	)
	if err != nil {
		return fmt.Errorf("complete step: %w", err)
	}
	return nil
}

// CompleteReviewStep atomically completes a successful review and replaces
// the run's exact review-approved head. Neither write survives if the other
// fails, so a failed completion cannot create approval authority and a
// completed review cannot lack it.
func (d *DB) CompleteReviewStep(id, runID, approvedHeadSHA string, exitCode int, durationMS int64, logPath string) error {
	tx, err := d.sql.Begin()
	if err != nil {
		return fmt.Errorf("begin complete review step: %w", err)
	}
	defer tx.Rollback()

	// Review cannot complete while a decision change awaits its verdict, and
	// the check shares this transaction, so a change stored at this moment is
	// either seen here or stored after Review completed (fork_decision_changes.go).
	if err := refuseWhileDecisionsPending(tx, runID); err != nil {
		return err
	}
	// Nor while an override of main's old tests has no verdict
	// (fork_main_tests.go).
	if err := refuseWhileMainTestVerdictsPending(tx, runID); err != nil {
		return err
	}
	ts := now()
	result, err := tx.Exec(
		`UPDATE step_results SET status = ?, exit_code = ?, duration_ms = ?, log_path = ?, completed_at = ?, last_activity_at = ?, last_activity = ?, agent_pid = NULL WHERE id = ?`,
		types.StepStatusCompleted, exitCode, durationMS, logPath, ts, ts, fmt.Sprintf("status: %s", types.StepStatusCompleted), id,
	)
	if err != nil {
		return fmt.Errorf("complete review step: %w", err)
	}
	if rows, err := result.RowsAffected(); err != nil || rows != 1 {
		return fmt.Errorf("complete review step: step row not found")
	}
	result, err = tx.Exec(`UPDATE runs SET review_approved_head_sha = ?, updated_at = ? WHERE id = ?`, approvedHeadSHA, ts, runID)
	if err != nil {
		return fmt.Errorf("record review-approved head: %w", err)
	}
	if rows, err := result.RowsAffected(); err != nil || rows != 1 {
		return fmt.Errorf("record review-approved head: run row not found")
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit completed review: %w", err)
	}
	return nil
}

// FailStep marks a step as failed with an error message and duration.
func (d *DB) FailStep(id string, errMsg string, durationMS int64) error {
	_, err := d.sql.Exec(
		`UPDATE step_results SET status = ?, error = ?, duration_ms = ?, completed_at = ?, last_activity_at = ?, last_activity = ?, agent_pid = NULL WHERE id = ?`,
		types.StepStatusFailed, errMsg, durationMS, now(), now(), "step failed: "+errMsg, id,
	)
	if err != nil {
		return fmt.Errorf("fail step: %w", err)
	}
	return nil
}

// TouchStepActivity records the latest meaningful activity for an active step
// without changing its status or current agent pid.
func (d *DB) TouchStepActivity(id string, text string) error {
	_, err := d.sql.Exec(`UPDATE step_results SET last_activity_at = ?, last_activity = ? WHERE id = ?`, now(), text, id)
	if err != nil {
		return fmt.Errorf("touch step activity: %w", err)
	}
	return nil
}

// SetStepAgentActivity records an agent lifecycle activity and replaces the
// active agent pid. Passing nil clears the pid after the process exits.
func (d *DB) SetStepAgentActivity(id string, text string, agentPID *int) error {
	_, err := d.sql.Exec(`UPDATE step_results SET last_activity_at = ?, last_activity = ?, agent_pid = ? WHERE id = ?`, now(), text, agentPID, id)
	if err != nil {
		return fmt.Errorf("set step agent activity: %w", err)
	}
	return nil
}

// SetStepDuration sets the execution-only duration on a step result.
func (d *DB) SetStepDuration(id string, durationMS int64) error {
	_, err := d.sql.Exec(`UPDATE step_results SET duration_ms = ? WHERE id = ?`, durationMS, id)
	if err != nil {
		return fmt.Errorf("set step duration: %w", err)
	}
	return nil
}

// SetStepFindings sets the findings JSON on a step result.
func (d *DB) SetStepFindings(id string, findingsJSON string) error {
	_, err := d.sql.Exec(`UPDATE step_results SET findings_json = ? WHERE id = ?`, findingsJSON, id)
	if err != nil {
		return fmt.Errorf("set step findings: %w", err)
	}
	return nil
}

// ClearStepFindings removes any stored findings JSON from a step result.
func (d *DB) ClearStepFindings(id string) error {
	_, err := d.sql.Exec(`UPDATE step_results SET findings_json = NULL WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("clear step findings: %w", err)
	}
	return nil
}
