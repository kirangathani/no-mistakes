package agent

import (
	"context"
	"errors"
	"time"
)

// RoundedRole is one review-loop role: the agent that serves it, plus an
// optional later-round agent the operator opted into. Late serves rounds at or
// above LateFrom; every earlier round, and any invocation whose round is
// unknown (RunOpts.Round <= 0), stays on Agent. A zero RoundedRole keeps the
// default agent, so an unconfigured role behaves exactly as before.
type RoundedRole struct {
	Agent    Agent
	Late     Agent
	LateFrom int
}

// ReviewRoles carries the review-loop role with its optional later-round
// overlay. There is no fixer role: No Mistakes runs no fixer agent.
type ReviewRoles struct{ Reviewer RoundedRole }

// agents lists every non-nil agent this role owns, primary first.
func (r RoundedRole) agents() []Agent {
	var out []Agent
	if r.Agent != nil {
		out = append(out, r.Agent)
	}
	if r.Late != nil {
		out = append(out, r.Late)
	}
	return out
}

// pick selects the agent serving round, falling back to the default agent when
// the role configures none. The overlay applies only to a known round, so an
// invocation the pipeline did not number keeps the primary selection rather
// than guessing.
func (r RoundedRole) pick(round int, fallback Agent) Agent {
	if r.Late != nil && r.LateFrom > 0 && round >= r.LateFrom {
		return r.Late
	}
	if r.Agent != nil {
		return r.Agent
	}
	return fallback
}

// WithReviewRoles routes only review invocations. An empty role keeps the
// default agent (including its fallback chain). Ownership of all supplied
// agents transfers to the wrapper; every supplied agent must be an independent
// instance.
func WithReviewRoles(primary Agent, roles ReviewRoles) Agent {
	if len(roles.Reviewer.agents()) == 0 {
		return primary
	}
	return &reviewAgents{primary: primary, reviewer: roles.Reviewer}
}

type reviewAgents struct {
	primary  Agent
	reviewer RoundedRole
}

func (a *reviewAgents) Name() string { return a.primary.Name() }

// Session capability is the primary agent's. Review turns routed to a role
// agent run session-free (Run clears opts.Session), so only an invocation the
// primary serves can resume; this is what it reported before the fixer role was
// retired, when no fixer was configured.
func (a *reviewAgents) SupportsSessionResume() bool {
	return SupportsSessionResume(a.primary)
}

func (a *reviewAgents) SupportsSessionProvider(provider string) bool {
	return SupportsSessionProvider(a.primary, provider)
}

func (a *reviewAgents) ReportsAgentAttempts() bool { return true }

func (a *reviewAgents) all() []Agent {
	return append([]Agent{a.primary}, a.reviewer.agents()...)
}

func (a *reviewAgents) NeutralizesGateInstructions() bool {
	for _, current := range a.all() {
		if !NeutralizesGateInstructions(current) {
			return false
		}
	}
	return true
}

func (a *reviewAgents) Run(ctx context.Context, opts RunOpts) (*Result, error) {
	selected := a.primary
	switch opts.Purpose {
	case "review", "review-coverage", "review-plan", "review-assignment", "review-reconcile", "review-decisions":
		// "review-coverage" is the review step's focused coverage completion
		// turn, and the other three are the deep first review's planner,
		// behavior reviewers and lead: all are review turns of one pass with no
		// code change in between, so they route through the same reviewer chain.
		// "review-decisions" is the verdict turn on a decision change, which
		// resumes that pass's reviewer (pipeline/decision_changes.go).
		selected = a.reviewer.pick(opts.Round, a.primary)
		opts.Session = nil
	}
	started := time.Now()
	result, err := selected.Run(ctx, opts)
	if !ReportsAgentAttempts(selected) {
		emitAgentAttempt(opts, selected.Name(), result, err, started, time.Now())
	}
	if result != nil && result.Provider == "" {
		result.Provider = selected.Name()
	}
	return result, err
}

func (a *reviewAgents) Close() error {
	var errs []error
	for _, current := range a.all() {
		errs = append(errs, current.Close())
	}
	return errors.Join(errs...)
}
