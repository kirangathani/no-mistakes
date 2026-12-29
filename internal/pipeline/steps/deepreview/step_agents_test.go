package deepreview

import (
	"fmt"
	"testing"

	"github.com/kunchenguid/no-mistakes/internal/agent"
	"github.com/kunchenguid/no-mistakes/internal/pipeline"
	"github.com/kunchenguid/no-mistakes/internal/pipeline/steps"
	"github.com/kunchenguid/no-mistakes/internal/types"
)

// stepAgentAt renders the review step's step_agents row as "mode/reviewers",
// read from inside a turn so the test proves the row was written before that
// turn started.
func stepAgentAt(t *testing.T, sctx *pipeline.StepContext) string {
	t.Helper()
	row, err := sctx.DB.GetStepAgent(sctx.Run.ID, string(types.StepReview))
	if err != nil {
		t.Errorf("GetStepAgent: %v", err)
		return "error"
	}
	if row == nil {
		return "none"
	}
	if row.Reviewers == nil {
		return row.Mode + "/nil"
	}
	return fmt.Sprintf("%s/%d", row.Mode, *row.Reviewers)
}

// TestStepAgents_ReviewRecordsTheModeBeforeEachTurn covers single, council,
// and a council falling back to the single reviewer: each turn sees the mode
// that is really running it.
func TestStepAgents_ReviewRecordsTheModeBeforeEachTurn(t *testing.T) {
	cases := []struct {
		name string
		deep bool
		plan string
		want map[string]string // purpose -> row seen when that turn started
	}{
		{name: "single", want: map[string]string{"review": "single/1"}},
		{name: "council", deep: true, plan: threeAssignmentPlan, want: map[string]string{
			"review-plan": "council/nil", "review-assignment": "council/3", "review-reconcile": "council/3",
		}},
		{name: "council falls back to single", deep: true, plan: `{"assignments":[{"behavior":"one thing","files":["a.go"]}]}`, want: map[string]string{
			"review-plan": "council/nil", "review": "single/1",
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var sctx *pipeline.StepContext
			seen := map[string]string{}
			ag := &scriptedAgent{}
			ag.respond = func(opts agent.RunOpts, _ int) (*agent.Result, error) {
				seen[opts.Purpose] = stepAgentAt(t, sctx)
				switch opts.Purpose {
				case "review-plan":
					return output(tc.plan)
				case "review-assignment":
					return output(review([]string{"a.go"}))
				}
				return output(review([]string{"a.go", "b.go", "c.go"}))
			}
			sctx = largeChange(t, ag)
			sctx.Config.Review.Deep.Enabled = tc.deep
			sctx.Config.Review.Deep.MaxParallel = 1 // seen is not locked
			if _, err := (&steps.ReviewStep{}).Execute(sctx); err != nil {
				t.Fatal(err)
			}
			for purpose, want := range tc.want {
				if seen[purpose] != want {
					t.Errorf("%s turn saw %q, want %q (all: %v)", purpose, seen[purpose], want, seen)
				}
			}
			if len(seen) != len(tc.want) {
				t.Errorf("turns = %v, want %v", seen, tc.want)
			}
		})
	}
}
