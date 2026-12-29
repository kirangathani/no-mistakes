package db

import (
	"database/sql"
	"errors"
	"fmt"
)

// forkStepAgentsSQL records who runs a step while it is still running: one row
// per run and step, written before the step's first agent turn starts
// (pipeline/step_agents.go), so a viewer need not wait for agent_invocations,
// which is inserted only when a turn finishes. A step that launched no agent
// has no row. model and effort are NULL until a turn launches or when the
// harness keeps its own default; reviewers is NULL until a council's plan is
// accepted. Documented in docs/src/content/docs/reference/environment.md.
const forkStepAgentsSQL = `
CREATE TABLE IF NOT EXISTS step_agents (
    run_id     TEXT NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
    step_name  TEXT NOT NULL,
    mode       TEXT NOT NULL CHECK (mode IN ('single', 'council')),
    reviewers  INTEGER,
    model      TEXT,
    effort     TEXT,
    updated_at INTEGER NOT NULL,
    PRIMARY KEY (run_id, step_name)
);
`

// Step agent modes.
const (
	StepAgentSingle  = "single"
	StepAgentCouncil = "council"
)

func migrateForkStepAgents(sqlDB *sql.DB) error {
	_, err := sqlDB.Exec(forkStepAgentsSQL)
	return err
}

// StepAgent is one step's row in step_agents.
type StepAgent struct {
	RunID     string
	StepName  string
	Mode      string
	Reviewers *int
	Model     *string
	Effort    *string
	UpdatedAt int64
}


// RecordStepAgentLaunch records the model and effort a turn of the step is
// launched with. A step with no row yet becomes a single agent; an existing
// row keeps its mode and reviewers.
func (d *DB) RecordStepAgentLaunch(runID, stepName, model, effort string) error {
	_, err := d.sql.Exec(
		`INSERT INTO step_agents (run_id, step_name, mode, reviewers, model, effort, updated_at) VALUES (?, ?, 'single', 1, ?, ?, ?)
		 ON CONFLICT(run_id, step_name) DO UPDATE SET model = excluded.model, effort = excluded.effort, updated_at = excluded.updated_at`,
		runID, stepName, nullableText(model), nullableText(effort), now())
	if err != nil {
		return fmt.Errorf("record step agent launch: %w", err)
	}
	return nil
}

// SetStepAgentMode records how the step is run: single (reviewers 1) or a
// council (reviewers nil until its plan is accepted). Model and effort are
// kept.
func (d *DB) SetStepAgentMode(runID, stepName, mode string, reviewers *int) error {
	_, err := d.sql.Exec(
		`INSERT INTO step_agents (run_id, step_name, mode, reviewers, updated_at) VALUES (?, ?, ?, ?, ?)
		 ON CONFLICT(run_id, step_name) DO UPDATE SET mode = excluded.mode, reviewers = excluded.reviewers, updated_at = excluded.updated_at`,
		runID, stepName, mode, reviewers, now())
	if err != nil {
		return fmt.Errorf("record step agent mode: %w", err)
	}
	return nil
}

// GetStepAgent returns the step's row, or nil when it has none.
func (d *DB) GetStepAgent(runID, stepName string) (*StepAgent, error) {
	s := &StepAgent{}
	err := d.sql.QueryRow(
		`SELECT run_id, step_name, mode, reviewers, model, effort, updated_at FROM step_agents WHERE run_id = ? AND step_name = ?`,
		runID, stepName,
	).Scan(&s.RunID, &s.StepName, &s.Mode, &s.Reviewers, &s.Model, &s.Effort, &s.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get step agent: %w", err)
	}
	return s, nil
}
