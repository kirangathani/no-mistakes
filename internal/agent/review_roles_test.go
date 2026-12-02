package agent

import (
	"context"
	"testing"
)

type roleRecorder struct {
	name               string
	calls              []RunOpts
	closed             int
	resumable, neutral bool
}

func (a *roleRecorder) Name() string { return a.name }
func (a *roleRecorder) Run(_ context.Context, opts RunOpts) (*Result, error) {
	a.calls = append(a.calls, opts)
	return &Result{SessionID: "session"}, nil
}
func (a *roleRecorder) Close() error                      { a.closed++; return nil }
func (a *roleRecorder) SupportsSessionResume() bool       { return a.resumable }
func (a *roleRecorder) NeutralizesGateInstructions() bool { return a.neutral }

func TestReviewAgentsRouteAndPreserveCapabilities(t *testing.T) {
	primary := &roleRecorder{name: "pi", neutral: true, resumable: true}
	reviewer := &roleRecorder{name: "claude", neutral: true, resumable: true}
	ag := WithReviewRoles(primary, ReviewRoles{Reviewer: RoundedRole{Agent: reviewer}})
	var attempts []string
	for _, purpose := range []string{"review", "test-evidence", "review-coverage", "document"} {
		result, err := ag.Run(context.Background(), RunOpts{Purpose: purpose, Session: &SessionRef{ID: "prior", Agent: "pi"}, OnAttempt: func(a Attempt) { attempts = append(attempts, a.Agent) }})
		if err != nil {
			t.Fatal(err)
		}
		if result.Provider == "" {
			t.Fatal("concrete provider was lost")
		}
	}
	if len(primary.calls) != 2 || len(reviewer.calls) != 2 {
		t.Fatal("incorrect role routing")
	}
	for _, call := range reviewer.calls {
		if call.Session != nil {
			t.Fatal("review inherited a session")
		}
	}
	for _, call := range primary.calls {
		if call.Session == nil || call.Session.ID != "prior" {
			t.Fatal("primary session lost")
		}
	}
	if len(attempts) != 4 || attempts[0] != "claude" || attempts[1] != "pi" || attempts[2] != "claude" || attempts[3] != "pi" {
		t.Fatalf("attempts = %v", attempts)
	}
	if !SupportsSessionResume(ag) || !SupportsSessionProvider(ag, "pi") || SupportsSessionProvider(ag, "claude") {
		t.Fatal("sessions must follow the primary agent's capability only")
	}
	if !NeutralizesGateInstructions(ag) {
		t.Fatal("neutralization not forwarded")
	}
	reviewer.neutral = false
	if NeutralizesGateInstructions(ag) {
		t.Fatal("unsafe reviewer accepted")
	}
	if err := ag.Close(); err != nil {
		t.Fatal(err)
	}
	if primary.closed != 1 || reviewer.closed != 1 {
		t.Fatal("agents must close exactly once")
	}
}

func TestReviewAgentsDefaults(t *testing.T) {
	primary := &roleRecorder{name: "pi", resumable: true}
	if WithReviewRoles(primary, ReviewRoles{}) != primary {
		t.Fatal("absent roles must preserve original agent")
	}
	ag := WithReviewRoles(primary, ReviewRoles{Reviewer: RoundedRole{Agent: &roleRecorder{name: "claude"}}})
	if !SupportsSessionResume(ag) || !SupportsSessionProvider(ag, "pi") {
		t.Fatal("primary session capability lost behind a non-resumable reviewer")
	}
	cold := &roleRecorder{name: "cold"}
	ag = WithReviewRoles(cold, ReviewRoles{Reviewer: RoundedRole{Agent: &roleRecorder{name: "warm", resumable: true}}})
	if SupportsSessionResume(ag) {
		t.Fatal("nonresumable primary inherited the reviewer's capability")
	}
}

func TestReviewRolesHandOverAtConfiguredRound(t *testing.T) {
	primary := &roleRecorder{name: "codex", neutral: true, resumable: true}
	lateReviewer := &roleRecorder{name: "late-review", neutral: true}
	ag := WithReviewRoles(primary, ReviewRoles{
		Reviewer: RoundedRole{Late: lateReviewer, LateFrom: 2},
	})
	for _, round := range []int{1, 2, 3, 4} {
		if _, err := ag.Run(context.Background(), RunOpts{Purpose: "review", Round: round}); err != nil {
			t.Fatal(err)
		}
	}
	// Reviewer: round 1 has no configured base role, so it stays on the
	// default agent; rounds 2+ move to the overlay.
	if len(lateReviewer.calls) != 3 {
		t.Fatalf("late reviewer served %d rounds, want 3", len(lateReviewer.calls))
	}
	if len(primary.calls) != 1 {
		t.Fatalf("primary served %d invocations, want 1", len(primary.calls))
	}
	// An invocation the pipeline did not number must not be routed by a
	// round the router had to guess.
	if _, err := ag.Run(context.Background(), RunOpts{Purpose: "review"}); err != nil {
		t.Fatal(err)
	}
	if len(primary.calls) != 2 || len(lateReviewer.calls) != 3 {
		t.Fatal("unnumbered invocation left the primary role")
	}
	if !NeutralizesGateInstructions(ag) {
		t.Fatal("neutralization not forwarded across overlays")
	}
	lateReviewer.neutral = false
	if NeutralizesGateInstructions(ag) {
		t.Fatal("unsafe later-round reviewer accepted")
	}
	if err := ag.Close(); err != nil {
		t.Fatal(err)
	}
	if primary.closed != 1 || lateReviewer.closed != 1 {
		t.Fatal("overlay agents must close exactly once")
	}
}

func TestReviewRolesWithoutOverlaysIgnoreRounds(t *testing.T) {
	primary := &roleRecorder{name: "codex"}
	reviewer := &roleRecorder{name: "claude"}
	ag := WithReviewRoles(primary, ReviewRoles{Reviewer: RoundedRole{Agent: reviewer}})
	for _, round := range []int{1, 2, 9} {
		if _, err := ag.Run(context.Background(), RunOpts{Purpose: "review", Round: round}); err != nil {
			t.Fatal(err)
		}
	}
	if len(reviewer.calls) != 3 || len(primary.calls) != 0 {
		t.Fatal("unconfigured overlay changed routing by round")
	}
	// An overlay agent with no round to take over from never serves.
	late := &roleRecorder{name: "late"}
	ag = WithReviewRoles(primary, ReviewRoles{Reviewer: RoundedRole{Agent: reviewer, Late: late}})
	if _, err := ag.Run(context.Background(), RunOpts{Purpose: "review", Round: 7}); err != nil {
		t.Fatal(err)
	}
	if len(late.calls) != 0 || len(reviewer.calls) != 4 {
		t.Fatal("overlay without a takeover round served a turn")
	}
}
