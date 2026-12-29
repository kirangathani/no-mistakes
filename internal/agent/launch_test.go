package agent

import (
	"context"
	"errors"
	"testing"

	"github.com/kunchenguid/no-mistakes/internal/agentcfg"
	"github.com/kunchenguid/no-mistakes/internal/types"
)

// TestLaunchReport_NamesTheFallbackAgent: when the first agent cannot start,
// the fallback agent is launched and reported last, with its own profile.
func TestLaunchReport_NamesTheFallbackAgent(t *testing.T) {
	first := &fallbackTestAgent{name: "codex", run: func() (*Result, error) {
		return nil, errors.New(`codex start: exec: "codex": executable file not found`)
	}}
	second := &fallbackTestAgent{name: "claude", run: func() (*Result, error) { return &Result{}, nil }}
	codex := Launch{Agent: types.AgentCodex, Profile: agentcfg.Profile{Model: "gpt-5.4"}}
	claude := Launch{Agent: types.AgentClaude, Profile: agentcfg.Profile{Model: "sonnet", Effort: agentcfg.EffortHigh}}
	ag := NewFallback([]Agent{WithLaunchReport(first, codex), WithLaunchReport(second, claude)})

	var got []Launch
	if _, err := ag.Run(context.Background(), RunOpts{OnLaunch: func(l Launch) { got = append(got, l) }}); err != nil {
		t.Fatalf("Run = %v", err)
	}
	if len(got) != 2 || got[0] != codex || got[1] != claude {
		t.Fatalf("launches = %+v, want codex then the claude fallback", got)
	}
}

func TestLaunchReport_ForwardsCapabilities(t *testing.T) {
	inner := &fallbackTestAgent{name: "claude", resumable: true}
	if !SupportsSessionResume(WithLaunchReport(inner, Launch{})) {
		t.Fatal("the launch report must not hide session resume")
	}
}
