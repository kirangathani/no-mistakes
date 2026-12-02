package pipeline

import (
	"context"
	"testing"

	"github.com/kunchenguid/no-mistakes/internal/agent"
)

// A configured reviewer role serves every review turn session-free, including
// one asked through the reviewer session role, so nothing is persisted for a
// later process to resume and the primary agent is never called for a review.
func TestReviewRoleRoutingRunsReviewTurnsSessionFree(t *testing.T) {
	database, run := sessionTestDB(t)
	primary, reviewer := newFakeSessionAgent(), newFakeSessionAgent()
	primary.name, reviewer.name = "primary", "reviewer"
	routed := agent.WithReviewRoles(primary, agent.ReviewRoles{Reviewer: agent.RoundedRole{Agent: reviewer}})
	sessions := NewRunSessions(database, run.ID, routed, true)
	for i := 0; i < 2; i++ {
		// Mirrors review turns through the step timeout wrapper, across a restart.
		sctx := &StepContext{Agent: routed, Sessions: sessions}
		if _, err := sctx.RunAgentContext(context.Background(), agent.RunOpts{Purpose: "review"}); err != nil {
			t.Fatal(err)
		}
		if _, err := sctx.RunAgentSessionContext(context.Background(), SessionRoleReviewer, agent.RunOpts{Purpose: "review"}); err != nil {
			t.Fatal(err)
		}
		sessions = NewRunSessions(database, run.ID, routed, true)
	}
	if len(primary.calls) != 0 || len(reviewer.calls) != 4 {
		t.Fatalf("role dispatch: primary %d, reviewer %d; want 0 and 4", len(primary.calls), len(reviewer.calls))
	}
	for _, call := range reviewer.calls {
		if call.session != nil {
			t.Fatalf("a routed review turn resumed a session: %+v", call.session)
		}
	}
	stored, err := database.GetRunAgentSessions(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(stored) != 0 {
		t.Fatalf("persisted sessions = %+v, want none", stored)
	}
}
