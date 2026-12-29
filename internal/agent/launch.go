package agent

import (
	"context"

	"github.com/kunchenguid/no-mistakes/internal/agentcfg"
	"github.com/kunchenguid/no-mistakes/internal/types"
)

// Launch is what one concrete adapter is launched with. Profile holds only
// the knobs known to reach the harness: a knob the operator's raw
// agent_args_override pins natively is left empty (see
// agentcfg.EffectiveProfile), as is one the harness keeps as its default.
type Launch struct {
	Agent   types.AgentName
	Profile agentcfg.Profile
}

// launchReportingAgent tells RunOpts.OnLaunch what it is about to launch.
// Wrap each concrete adapter, inside the fallback and role routers, so the
// report names the adapter actually chosen.
type launchReportingAgent struct {
	Agent
	launch Launch
}

// WithLaunchReport wraps a concrete adapter so every invocation reports
// launch to RunOpts.OnLaunch before it starts.
func WithLaunchReport(a Agent, launch Launch) Agent {
	if a == nil {
		return nil
	}
	return launchReportingAgent{Agent: a, launch: launch}
}

func (a launchReportingAgent) Run(ctx context.Context, opts RunOpts) (*Result, error) {
	if opts.OnLaunch != nil {
		opts.OnLaunch(a.launch)
	}
	return a.Agent.Run(ctx, opts)
}

func (a launchReportingAgent) SupportsSessionResume() bool { return SupportsSessionResume(a.Agent) }

func (a launchReportingAgent) SupportsSessionProvider(provider string) bool {
	return SupportsSessionProvider(a.Agent, provider)
}

func (a launchReportingAgent) ReportsAgentAttempts() bool { return ReportsAgentAttempts(a.Agent) }

func (a launchReportingAgent) NeutralizesGateInstructions() bool {
	return NeutralizesGateInstructions(a.Agent)
}
