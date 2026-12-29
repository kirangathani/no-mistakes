package pipeline

import (
	"context"
	"testing"

	"github.com/kunchenguid/no-mistakes/internal/agent"
	"github.com/kunchenguid/no-mistakes/internal/agentcfg"
	"github.com/kunchenguid/no-mistakes/internal/config"
	"github.com/kunchenguid/no-mistakes/internal/db"
	"github.com/kunchenguid/no-mistakes/internal/types"
)

// TestExecutor_StepAgentsRowOnlyForAStepThatLaunchesAnAgent: the step that
// runs an agent turn has its row, with the launched model and effort, written
// before the turn ran; a step that runs no agent has none.
func TestExecutor_StepAgentsRowOnlyForAStepThatLaunchesAnAgent(t *testing.T) {
	database, p, run, repo := setupTest(t)
	workDir := t.TempDir()
	initGitRepo(t, workDir)

	var seenAtTurn *db.StepAgent
	inner := &adaptiveCallStep{
		name: types.StepReview,
		fn: func(sctx *StepContext) (*StepOutcome, error) {
			_, err := sctx.Agent.Run(sctx.Ctx, agent.RunOpts{Prompt: "review", Purpose: "review"})
			return &StepOutcome{}, err
		},
	}
	launched := agent.WithLaunchReport(&usageAgentRunHook{
		usageAgent: usageAgent{},
		before: func() {
			seenAtTurn, _ = database.GetStepAgent(run.ID, string(types.StepReview))
		},
	}, agent.Launch{Agent: types.AgentClaude, Profile: agentcfg.Profile{Model: "sonnet", Effort: agentcfg.EffortHigh}})

	exec := NewExecutor(database, p, &config.Config{Agent: types.AgentClaude}, launched, []Step{newPassStep(types.StepLint), inner}, nil)
	if err := exec.Execute(context.Background(), run, repo, workDir); err != nil {
		t.Fatalf("execute: %v", err)
	}

	if seenAtTurn == nil || seenAtTurn.Mode != db.StepAgentSingle || seenAtTurn.Reviewers == nil || *seenAtTurn.Reviewers != 1 ||
		seenAtTurn.Model == nil || *seenAtTurn.Model != "sonnet" || seenAtTurn.Effort == nil || *seenAtTurn.Effort != "high" {
		t.Fatalf("row seen when the turn started = %+v, want single/1 on sonnet, effort high", seenAtTurn)
	}
	if row, err := database.GetStepAgent(run.ID, string(types.StepLint)); err != nil || row != nil {
		t.Fatalf("lint ran no agent, row = %+v err = %v", row, err)
	}
}

// TestStepAgentRecorder_AFailedWriteNeverFailsTheTurn: the write fails (the
// database is closed) and the turn still runs and returns its result.
func TestStepAgentRecorder_AFailedWriteNeverFailsTheTurn(t *testing.T) {
	database, _, run, _ := setupTest(t)
	database.Close()
	ag := &stepAgentRecorder{
		Agent:    agent.WithLaunchReport(&usageAgent{}, agent.Launch{Agent: types.AgentClaude, Profile: agentcfg.Profile{Model: "sonnet"}}),
		db:       database,
		runID:    run.ID,
		stepName: types.StepDocument,
	}
	result, err := ag.Run(context.Background(), agent.RunOpts{Prompt: "x"})
	if err != nil || result == nil || result.Model != "test-model-1" {
		t.Fatalf("Run = %+v, %v; want the turn's own result", result, err)
	}
	RecordStepAgentMode(&StepContext{DB: database, Run: run}, types.StepReview, db.StepAgentCouncil, nil)
}

type usageAgentRunHook struct {
	usageAgent
	before func()
}

func (a *usageAgentRunHook) Run(ctx context.Context, opts agent.RunOpts) (*agent.Result, error) {
	a.before()
	return a.usageAgent.Run(ctx, opts)
}
