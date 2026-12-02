package steps

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kunchenguid/no-mistakes/internal/agent"
	"github.com/kunchenguid/no-mistakes/internal/config"
	"github.com/kunchenguid/no-mistakes/internal/db"
	"github.com/kunchenguid/no-mistakes/internal/paths"
	"github.com/kunchenguid/no-mistakes/internal/pipeline"
	"github.com/kunchenguid/no-mistakes/internal/types"
)

// sessionMockAgent is a session-capable scripted agent for review-loop tests.
// It mints deterministic session ids ("sess-1", "sess-2", ...) for new
// sessions and echoes resumed ids, recording every invocation.
type sessionMockAgent struct {
	mu     sync.Mutex
	calls  []agent.RunOpts
	nextID int
	// respond picks the reply for one invocation (called under the lock).
	respond func(opts agent.RunOpts) *agent.Result
}

func (m *sessionMockAgent) Name() string { return "session-mock" }

func (m *sessionMockAgent) SupportsSessionResume() bool { return true }

func (m *sessionMockAgent) Close() error { return nil }

func (m *sessionMockAgent) Run(_ context.Context, opts agent.RunOpts) (*agent.Result, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls = append(m.calls, opts)

	result := m.respond(opts)
	if opts.Session != nil {
		if opts.Session.ID != "" {
			result.SessionID = opts.Session.ID
			result.Resumed = true
		} else {
			m.nextID++
			result.SessionID = fmt.Sprintf("sess-%d", m.nextID)
		}
	}
	return result, nil
}

func (m *sessionMockAgent) snapshot() []agent.RunOpts {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]agent.RunOpts(nil), m.calls...)
}

type sessionFallbackTimeoutAgent struct {
	calls int
}

func (a *sessionFallbackTimeoutAgent) Name() string { return "session-timeout" }

func (a *sessionFallbackTimeoutAgent) SupportsSessionResume() bool { return true }

func (a *sessionFallbackTimeoutAgent) Close() error { return nil }

func (a *sessionFallbackTimeoutAgent) Run(ctx context.Context, opts agent.RunOpts) (*agent.Result, error) {
	a.calls++
	if opts.Session != nil && opts.Session.ID != "" {
		opts.OnLifecycle(agent.LifecycleEvent{Agent: a.Name(), Phase: agent.LifecyclePhaseStart, PID: 7171})
		opts.OnLifecycle(agent.LifecycleEvent{Agent: a.Name(), Phase: agent.LifecyclePhaseActivity})
		return nil, fmt.Errorf("resume failed")
	}
	opts.OnLifecycle(agent.LifecycleEvent{Agent: a.Name(), Phase: agent.LifecyclePhaseStart, PID: 7272})
	<-ctx.Done()
	return nil, ctx.Err()
}

// reviewSessionHarness wires a real executor around real steps with a
// session-capable mock agent and real git worktree.
// tweaks adjust the run's effective config before the executor is built, for
// the tests of a setting the harness must not turn on by default.
func reviewSessionHarness(t *testing.T, mock *sessionMockAgent, steps []pipeline.Step, tweaks ...func(*config.Config)) (*pipeline.Executor, *db.DB, *db.Run, *db.Repo, string) {
	t.Helper()
	workDir, baseSHA, headSHA := setupGitRepo(t)
	ensureHermeticOrigin(t, workDir)

	database, err := db.Open(filepath.Join(t.TempDir(), "state.sqlite"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { database.Close() })

	repo, err := database.InsertRepo(workDir, "https://github.com/test/repo", "main")
	if err != nil {
		t.Fatalf("insert repo: %v", err)
	}
	run, err := database.InsertRun(repo.ID, "refs/heads/feature", headSHA, baseSHA)
	if err != nil {
		t.Fatalf("insert run: %v", err)
	}

	cfg := &config.Config{
		Agent:        types.AgentClaude,
		SessionReuse: true,
	}
	for _, tweak := range tweaks {
		tweak(cfg)
	}
	exec := pipeline.NewExecutor(database, paths.WithRoot(t.TempDir()), cfg, mock, steps, nil)
	return exec, database, run, repo, workDir
}

func reviewCalls(calls []agent.RunOpts) []agent.RunOpts {
	var out []agent.RunOpts
	for _, c := range calls {
		if c.Purpose == "review" {
			out = append(out, c)
		}
	}
	return out
}

// TestReviewSession_FreshFallbackTimeoutExcludesResumeActivity drives the
// finalize turn, the one review turn that resumes a stored reviewer session:
// when the resume fails, the cold fallback's timeout diagnostic must describe
// the fallback subprocess alone, never the dead resume's activity.
func TestReviewSession_FreshFallbackTimeoutExcludesResumeActivity(t *testing.T) {
	dir, baseSHA, headSHA := setupGitRepo(t)
	ag := &sessionFallbackTimeoutAgent{}
	sctx := withReviewConversation(newTestContextWithDBRecords(t, ag, dir, baseSHA, headSHA, config.Commands{}))
	sctx.Config.ReviewAgentTimeout = 500 * time.Millisecond
	sctx.Config.SessionReuse = true
	sctx.FinalizingAnswers = true
	if err := sctx.DB.UpsertRunAgentSession(sctx.Run.ID, string(pipeline.SessionRoleReviewer), ag.Name(), "stale-session"); err != nil {
		t.Fatalf("store reviewer session: %v", err)
	}
	sctx.Sessions = pipeline.NewRunSessions(sctx.DB, sctx.Run.ID, ag, true)

	_, err := (&ReviewStep{}).Execute(sctx)
	if err == nil {
		t.Fatal("expected the fresh reviewer session to time out")
	}
	if ag.calls != 2 {
		t.Fatalf("agent calls = %d, want failed resume and fresh fallback", ag.calls)
	}
	if !strings.Contains(err.Error(), "produced no output at all") {
		t.Fatalf("error = %q, want fresh fallback silence", err)
	}
	if strings.Contains(err.Error(), "last produced output") {
		t.Fatalf("error = %q, dead resume activity must not describe the fresh fallback", err)
	}
	if !strings.Contains(err.Error(), "pid=7272") {
		t.Fatalf("error = %q, want silence attributed to the fresh reviewer subprocess", err)
	}
}

// TestReviewLoop_OtherStepsStaySessionIsolated proves the reviewer session is
// never lent to other pipeline steps: agent-driven document work runs with no
// session at all, and lint runs no agent.
func TestReviewLoop_OtherStepsStaySessionIsolated(t *testing.T) {
	mock := &sessionMockAgent{}
	mock.respond = func(opts agent.RunOpts) *agent.Result {
		switch opts.Purpose {
		case "review":
			return &agent.Result{Output: []byte(`{"findings":[],"summary":"clean","risk_level":"low","risk_rationale":"clean","risk_scope":"source-or-external","reviewed_paths":["feature.txt"]}`)}
		default:
			return &agent.Result{Output: []byte(`{"findings":[],"summary":"nothing to do"}`)}
		}
	}

	steps := []pipeline.Step{&ReviewStep{}, &DocumentStep{}, &LintStep{}}
	exec, _, run, repo, workDir := reviewSessionHarness(t, mock, steps)
	if err := exec.Execute(context.Background(), run, repo, workDir); err != nil {
		t.Fatalf("execute: %v", err)
	}

	for _, call := range mock.snapshot() {
		if call.Purpose == "review" {
			continue
		}
		if call.Session != nil {
			t.Fatalf("non-review invocation (purpose %q) must stay session-isolated, got session %+v", call.Purpose, call.Session)
		}
	}
}

func waitForReviewStatus(t *testing.T, database *db.DB, runID string, want types.StepStatus) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		steps, err := database.GetStepsByRun(runID)
		if err == nil {
			for _, s := range steps {
				if s.StepName == types.StepReview && s.Status == want {
					return
				}
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("review step never reached status %q", want)
}
