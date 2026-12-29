package daemon

import (
	"context"
	"testing"

	"github.com/kunchenguid/no-mistakes/internal/agent"
	"github.com/kunchenguid/no-mistakes/internal/agentcfg"
	"github.com/kunchenguid/no-mistakes/internal/config"
	"github.com/kunchenguid/no-mistakes/internal/runenv"
	"github.com/kunchenguid/no-mistakes/internal/types"
)

// TestNewPipelineAgent_ReportsWhatEachTurnLaunchesWith proves step_agents'
// model and effort are the launched ones: a review_agents model override
// reaches review turns only, and a raw agent_args_override pin leaves that knob
// unknown rather than reporting a value the harness never received. The
// fallback chain is covered by TestLaunchReport_NamesTheFallbackAgent.
func TestNewPipelineAgent_ReportsWhatEachTurnLaunchesWith(t *testing.T) {
	cfg := &config.Config{
		Agent:             types.AgentClaude,
		AgentConfig:       map[string]agentcfg.Profile{"claude": {Model: "sonnet", Effort: agentcfg.EffortHigh}},
		AgentArgsOverride: map[string][]string{"claude": {"--effort", "max"}},
		ReviewAgents: map[string]config.ReviewAgent{
			config.RoleReviewer: {Agent: types.AgentClaude, Model: "opus"},
		},
	}
	ag, err := newPipelineAgent(context.Background(), cfg, t.TempDir(), fakeLookPath, runenv.Overlay{})
	if err != nil {
		t.Fatalf("newPipelineAgent = %v", err)
	}
	defer ag.Close()

	// A cancelled context reports the launch and then returns at once, without
	// starting the fake binary.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	launches := func(purpose string) []agent.Launch {
		var got []agent.Launch
		_, _ = ag.Run(ctx, agent.RunOpts{
			Prompt:   "x",
			CWD:      t.TempDir(),
			Purpose:  purpose,
			OnLaunch: func(l agent.Launch) { got = append(got, l) },
		})
		return got
	}

	if got := launches("intent"); len(got) != 1 || got[0] != (agent.Launch{Agent: types.AgentClaude, Profile: agentcfg.Profile{Model: "sonnet"}}) {
		t.Fatalf("intent launches = %+v, want claude on sonnet with the raw-pinned effort unknown", got)
	}
	if got := launches("review"); len(got) != 1 || got[0] != (agent.Launch{Agent: types.AgentClaude, Profile: agentcfg.Profile{Model: "opus"}}) {
		t.Fatalf("review launches = %+v, want the reviewer's model override", got)
	}
}
