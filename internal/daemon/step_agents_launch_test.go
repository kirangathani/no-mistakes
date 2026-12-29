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
// reaches review turns only, and a raw agent_args_override pin is reported with
// the value it gives the harness. The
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

	if got := launches("intent"); len(got) != 1 || got[0] != (agent.Launch{Agent: types.AgentClaude, Profile: agentcfg.Profile{Model: "sonnet", Effort: agentcfg.EffortMax}}) {
		t.Fatalf("intent launches = %+v, want claude on sonnet with the raw-pinned effort max", got)
	}
	if got := launches("review"); len(got) != 1 || got[0] != (agent.Launch{Agent: types.AgentClaude, Profile: agentcfg.Profile{Model: "opus", Effort: agentcfg.EffortMax}}) {
		t.Fatalf("review launches = %+v, want the reviewer's model override", got)
	}
}

// TestNewPipelineAgent_ReportsAModelPinnedOnlyByRawArgs is this machine's
// ~/.no-mistakes/config.yaml: agent_args_override pins model and effort and
// agent_config sets nothing, so the launched values come from the raw args.
func TestNewPipelineAgent_ReportsAModelPinnedOnlyByRawArgs(t *testing.T) {
	global, err := config.LoadGlobalFromBytes([]byte("agent: claude\nagent_args_override:\n  claude: [\"--model\", \"claude-opus-5\", \"--effort\", \"high\"]\n"))
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Merge(global, &config.RepoConfig{})
	ag, err := newPipelineAgent(context.Background(), cfg, t.TempDir(), fakeLookPath, runenv.Overlay{})
	if err != nil {
		t.Fatalf("newPipelineAgent = %v", err)
	}
	defer ag.Close()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for _, purpose := range []string{"intent", "review", "document"} {
		var got []agent.Launch
		_, _ = ag.Run(ctx, agent.RunOpts{Prompt: "x", CWD: t.TempDir(), Purpose: purpose, OnLaunch: func(l agent.Launch) { got = append(got, l) }})
		want := agent.Launch{Agent: types.AgentClaude, Profile: agentcfg.Profile{Model: "claude-opus-5", Effort: agentcfg.EffortHigh}}
		if len(got) != 1 || got[0] != want {
			t.Fatalf("%s launches = %+v, want %+v", purpose, got, want)
		}
	}
}
