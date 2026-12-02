package pipeline

import (
	"testing"

	"github.com/kunchenguid/no-mistakes/internal/db"
	"github.com/kunchenguid/no-mistakes/internal/types"
)

// An explicit, authoritative intent forbids retry-only and requires a guarded
// removal; the review's conformance obligation surfaces a change that
// contradicts it as an ask-user finding, and one ask-user finding parks the run
// with no executor change (executor.go gate). The step is modeled with a
// scripted step that returns what ReviewStep returns on a contradiction.
//
// The park is observable as the step reaching awaiting_approval with the run's
// awaiting-agent marker set; the run row itself stays "running" while a gate is
// open (there is no separate awaiting-approval run status), so the assertions
// key off the step status and the marker, not the run status.
func TestExecutor_IntentContradictionParksForApproval(t *testing.T) {
	database, p, run, repo := setupTest(t)
	workDir := t.TempDir()

	// Persisted, resolved intent: removal is REQUIRED, retry-only is REJECTED,
	// and it is authoritative (Source=="agent"), as `axi run --intent` stamps.
	intent := "REQUIRED: on packed-refs.lock, retry then guarded removal of a " +
		"provably-stale lock. REJECTED: retry-only. FORBIDDEN: a cleanup mutex."
	if err := database.UpdateRunIntent(run.ID, db.RunIntent{Summary: intent, Source: db.RunIntentSourceAgent, Score: 1}); err != nil {
		t.Fatalf("persist intent: %v", err)
	}
	run.Intent = &intent
	source := db.RunIntentSourceAgent
	run.IntentSource = &source

	call := 0
	step := &adaptiveCallStep{
		name: types.StepReview,
		fn: func(sctx *StepContext) (*StepOutcome, error) {
			call++
			// The executor must propagate provenance so a step can tell an
			// authoritative intent from an inferred hint.
			if sctx.IntentSource != db.RunIntentSourceAgent {
				t.Errorf("call %d: IntentSource = %q, want %q", call, sctx.IntentSource, db.RunIntentSourceAgent)
			}
			// The change deleted the required removal (retry-only). The
			// conformance obligation flags the contradiction as an ask-user
			// finding even though retry-only is otherwise risk-clean.
			return &StepOutcome{
				Findings: `{"findings":[{"severity":"error","action":"ask-user",` +
					`"description":"change deletes the intent-required guarded removal, leaving rejected retry-only"}],"risk_level":"high"}`,
			}, nil
		},
	}

	exec := NewExecutor(database, p, nil, nil, []Step{step}, nil)

	done, _ := startExecutor(t, exec, run, repo, workDir)

	// The run must PARK, not silently complete.
	waitForStepStatus(t, database, run.ID, types.StepReview, types.StepStatusAwaitingApproval)

	if call != 1 {
		t.Errorf("expected 1 call, got %d", call)
	}

	// The awaiting-agent marker confirms the run parked at the gate rather than
	// completing through it.
	got, _ := database.GetRun(run.ID)
	if got.AwaitingAgentSince == nil {
		t.Error("expected run to be parked awaiting the agent, but awaiting_agent_since is nil")
	}
	if got.Status == types.RunCompleted {
		t.Error("expected the intent contradiction to park, but the run completed")
	}

	// Resolve so the executor goroutine exits cleanly.
	if err := exec.Respond(types.StepReview, types.ActionApprove); err != nil {
		t.Fatalf("approve: %v", err)
	}
	waitExecutorDone(t, done)
}
