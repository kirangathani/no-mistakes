package pipeline

import (
	"context"
	"log/slog"

	"github.com/kunchenguid/no-mistakes/internal/agent"
	"github.com/kunchenguid/no-mistakes/internal/db"
	"github.com/kunchenguid/no-mistakes/internal/types"
)

// stepAgentRecorder writes the step's step_agents row (db/fork_step_agents.go)
// from RunOpts.OnLaunch, which the concrete adapter fires before it starts, so
// the row names the agent's model and effort before the turn runs. A step that
// never launches an agent - a skipped or carried step, or one with no agent
// work - therefore gets no row. Recording is best-effort: a failed write is
// logged and never fails the turn.
type stepAgentRecorder struct {
	agent.Agent
	db       *db.DB
	runID    string
	stepName types.StepName
}

func (a *stepAgentRecorder) Run(ctx context.Context, opts agent.RunOpts) (*agent.Result, error) {
	previous := opts.OnLaunch
	opts.OnLaunch = func(launch agent.Launch) {
		if previous != nil {
			previous(launch)
		}
		if a.db == nil {
			return
		}
		if err := a.db.RecordStepAgentLaunch(a.runID, string(a.stepName), launch.Profile.Model, string(launch.Profile.Effort)); err != nil {
			slog.Warn("failed to record step agent", "step", a.stepName, "error", err)
		}
	}
	return a.Agent.Run(ctx, opts)
}

func (a *stepAgentRecorder) SupportsSessionResume() bool { return agent.SupportsSessionResume(a.Agent) }

func (a *stepAgentRecorder) SupportsSessionProvider(provider string) bool {
	return agent.SupportsSessionProvider(a.Agent, provider)
}

func (a *stepAgentRecorder) ReportsAgentAttempts() bool { return agent.ReportsAgentAttempts(a.Agent) }

func (a *stepAgentRecorder) NeutralizesGateInstructions() bool {
	return agent.NeutralizesGateInstructions(a.Agent)
}

// RecordStepAgentMode records, before the step's next agent turn starts, how
// it is run: db.StepAgentSingle with one reviewer, or db.StepAgentCouncil with
// reviewers nil until the plan is accepted. Best-effort, like the launch
// record.
func RecordStepAgentMode(sctx *StepContext, step types.StepName, mode string, reviewers *int) {
	if sctx == nil || sctx.DB == nil || sctx.Run == nil {
		return
	}
	if err := sctx.DB.SetStepAgentMode(sctx.Run.ID, string(step), mode, reviewers); err != nil {
		slog.Warn("failed to record step agent mode", "step", step, "mode", mode, "error", err)
	}
}
