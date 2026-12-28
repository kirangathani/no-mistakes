// Package deepreview holds the step-driving tests for the deep first review
// (review.deep, internal/pipeline/steps/review_deep.go). They live outside
// internal/pipeline/steps for the windows-steps budget reason handoff and
// testgate record: each case stands up a git repository and executes a whole
// review step.
//
// What they pin: the routing (one planner, one independent session-free
// reviewer per assignment under a concurrency bound, one lead), what each turn
// is given, how an incomplete assignment and every other failure stay visible
// and safe, and that every other round keeps the single-review contract.
package deepreview

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kunchenguid/no-mistakes/internal/agent"
	"github.com/kunchenguid/no-mistakes/internal/config"
	"github.com/kunchenguid/no-mistakes/internal/decisions"
	"github.com/kunchenguid/no-mistakes/internal/pipeline"
	"github.com/kunchenguid/no-mistakes/internal/pipeline/steps"
	"github.com/kunchenguid/no-mistakes/internal/pipeline/steps/internal/stepstest"
	"github.com/kunchenguid/no-mistakes/internal/types"
)

// scriptedAgent answers by purpose and is safe for the parallel reviewer turns.
type scriptedAgent struct {
	mu       sync.Mutex
	calls    []agent.RunOpts
	inFlight int
	maxSeen  int
	// barrier, when set, holds each assignment turn until this many are in
	// flight at once (or a short timeout), so a test can observe parallelism.
	barrier int
	respond func(opts agent.RunOpts, nth int) (*agent.Result, error)
}

func (a *scriptedAgent) Name() string { return "claude" }
func (a *scriptedAgent) Close() error { return nil }

func (a *scriptedAgent) Run(ctx context.Context, opts agent.RunOpts) (*agent.Result, error) {
	a.mu.Lock()
	a.calls = append(a.calls, opts)
	nth := 0
	for _, c := range a.calls {
		if c.Purpose == opts.Purpose && assignmentID(c.Prompt) == assignmentID(opts.Prompt) {
			nth++
		}
	}
	a.inFlight++
	if a.inFlight > a.maxSeen {
		a.maxSeen = a.inFlight
	}
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		a.inFlight--
		a.mu.Unlock()
	}()
	if opts.Purpose == "review-assignment" && a.barrier > 1 {
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			a.mu.Lock()
			reached := a.maxSeen >= a.barrier
			a.mu.Unlock()
			if reached {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
	if opts.OnChunk != nil {
		opts.OnChunk("CHUNK-" + opts.Purpose + "\n")
	}
	return a.respond(opts, nth)
}

func (a *scriptedAgent) byPurpose(purpose string) []agent.RunOpts {
	a.mu.Lock()
	defer a.mu.Unlock()
	var out []agent.RunOpts
	for _, c := range a.calls {
		if c.Purpose == purpose {
			out = append(out, c)
		}
	}
	return out
}

var assignmentRE = regexp.MustCompile(`Your assignment (a\d+):`)

func assignmentID(prompt string) string {
	if m := assignmentRE.FindStringSubmatch(prompt); m != nil {
		return m[1]
	}
	return ""
}

func output(v string) (*agent.Result, error) {
	return &agent.Result{Output: json.RawMessage(v)}, nil
}

const threeAssignmentPlan = `{"assignments":[
 {"behavior":"a member marks a thread visible","entry_points":["POST /mark"],"files":["a.go"],"boundaries":["api","db"],"focus":"who may mark"},
 {"behavior":"a marked thread syncs new replies","entry_points":["sync job"],"files":["b.go"],"focus":"lost replies"},
 {"behavior":"a member deletes a marked thread","entry_points":["DELETE /thread"],"files":["c.go"],"focus":"leftover files"}]}`

func review(paths []string, findings ...string) string {
	quoted, _ := json.Marshal(paths)
	return fmt.Sprintf(`{"findings":[%s],"risk_level":"medium","risk_rationale":"r","risk_scope":"source-or-external","reviewed_paths":%s}`, strings.Join(findings, ","), quoted)
}

func finding(file, description string) string {
	return fmt.Sprintf(`{"severity":"warning","action":"auto-fix","file":%q,"line":1,"description":%q,"review_scope":"source"}`, file, description)
}

// largeChange is a repository whose branch changes three files, and a context
// whose review.deep threshold it meets.
func largeChange(t *testing.T, ag agent.Agent) *pipeline.StepContext {
	t.Helper()
	dir, baseSHA, _ := stepstest.SetupGitRepo(t)
	for _, name := range []string{"a.go", "b.go", "c.go"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("package x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Remove(filepath.Join(dir, "feature.txt")); err != nil {
		t.Fatal(err)
	}
	stepstest.GitCmd(t, dir, "add", "-A")
	stepstest.GitCmd(t, dir, "commit", "-m", "large change")
	headSHA := stepstest.GitCmd(t, dir, "rev-parse", "HEAD")
	sctx := stepstest.NewTestContextWithDBRecords(t, ag, dir, baseSHA, headSHA, config.Commands{})
	sctx.Config.Review.Deep = config.ReviewDeep{Enabled: true, MinFiles: 3, MinLines: 100000, MaxReviewers: 4, MaxParallel: 2}
	sctx.FirstReviewRound = true
	return sctx
}

func lockedLog(sctx *pipeline.StepContext) func() []string {
	var mu sync.Mutex
	var lines []string
	sctx.Log = func(s string) {
		mu.Lock()
		lines = append(lines, s)
		mu.Unlock()
	}
	return func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), lines...)
	}
}

// singleReviewPrompt captures the prompt today's single review sends for the
// same context, so the deep turns can be checked against it byte for byte.
func singleReviewPrompt(t *testing.T, sctx *pipeline.StepContext) string {
	t.Helper()
	var prompt string
	ag := &scriptedAgent{respond: func(opts agent.RunOpts, _ int) (*agent.Result, error) {
		prompt = opts.Prompt
		return output(review([]string{"a.go", "b.go", "c.go"}))
	}}
	saved, savedDeep := sctx.Agent, sctx.Config.Review.Deep
	sctx.Agent = ag
	sctx.Config.Review.Deep.Enabled = false
	defer func() { sctx.Agent, sctx.Config.Review.Deep = saved, savedDeep }()
	if _, err := (&steps.ReviewStep{}).Execute(sctx); err != nil {
		t.Fatal(err)
	}
	if len(ag.calls) != 1 || ag.calls[0].Purpose != "review" {
		t.Fatalf("the single review made %d calls", len(ag.calls))
	}
	return prompt
}

func TestDeepReview_PlansReviewsEachBehaviorInParallelAndReconciles(t *testing.T) {
	ag := &scriptedAgent{barrier: 2}
	ag.respond = func(opts agent.RunOpts, _ int) (*agent.Result, error) {
		switch opts.Purpose {
		case "review-plan":
			return output(threeAssignmentPlan)
		case "review-assignment":
			switch assignmentID(opts.Prompt) {
			case "a1":
				return output(review([]string{"a.go", "unchanged/helper.go"}, finding("a.go", "UNIQUE-A1 any member can mark another member's thread")))
			case "a2":
				return output(review([]string{"b.go"}, finding("b.go", "UNIQUE-A2 a failed sync drops the reply"), finding("a.go", "UNIQUE-A1 any member can mark another member's thread")))
			default:
				return output(review([]string{"c.go"}))
			}
		case "review-reconcile":
			return output(`{"findings":[` + finding("a.go", "merged: any member can mark another member's thread") + `],"summary":"one defect","risk_level":"medium","risk_rationale":"one","risk_scope":"source-or-external","reviewed_paths":[]}`)
		}
		return nil, fmt.Errorf("unexpected purpose %q", opts.Purpose)
	}
	sctx := largeChange(t, ag)
	single := singleReviewPrompt(t, sctx)
	logs := lockedLog(sctx)
	var chunkMu sync.Mutex
	var chunks []string
	sctx.LogChunk = func(s string) {
		chunkMu.Lock()
		chunks = append(chunks, s)
		chunkMu.Unlock()
	}

	outcome, err := (&steps.ReviewStep{}).Execute(sctx)
	if err != nil {
		t.Fatal(err)
	}

	if n := len(ag.byPurpose("review-plan")); n != 1 {
		t.Fatalf("planner turns = %d, want 1", n)
	}
	reviewers := ag.byPurpose("review-assignment")
	if len(reviewers) != 3 {
		t.Fatalf("reviewer turns = %d, want one per assignment", len(reviewers))
	}
	leads := ag.byPurpose("review-reconcile")
	if len(leads) != 1 || len(ag.byPurpose("review")) != 0 {
		t.Fatalf("lead turns = %d, single review turns = %d; want one lead and no single review", len(leads), len(ag.byPurpose("review")))
	}
	if ag.maxSeen != 2 {
		t.Fatalf("max concurrent turns = %d, want the max_parallel bound of 2 reached and never exceeded", ag.maxSeen)
	}
	for _, call := range ag.calls {
		if call.Session != nil {
			t.Fatalf("%s turn carried a session; every deep turn must be session-free", call.Purpose)
		}
	}
	for _, r := range reviewers {
		id := assignmentID(r.Prompt)
		if !strings.HasPrefix(r.Prompt, single) {
			t.Fatalf("%s prompt is not the single review prompt plus its assignment", id)
		}
		if strings.Contains(r.Prompt, "UNIQUE-") || strings.Contains(r.Prompt, "reconciliation") {
			t.Fatalf("%s saw another reviewer's report", id)
		}
	}
	if !strings.Contains(reviewers[0].Prompt, "a member marks a thread visible") && !strings.Contains(reviewers[0].Prompt, "syncs new replies") && !strings.Contains(reviewers[0].Prompt, "deletes a marked thread") {
		t.Fatal("reviewer prompt does not carry its behavior")
	}
	if got := strings.Join(chunks, ""); strings.Contains(got, "CHUNK-review-assignment") || !strings.Contains(got, "CHUNK-review-plan") || !strings.Contains(got, "CHUNK-review-reconcile") {
		t.Fatalf("streamed chunks = %q, want the planner and lead streamed and no parallel reviewer interleaved into the step log", got)
	}
	lead := leads[0].Prompt
	if !strings.HasPrefix(lead, single) {
		t.Fatal("the lead prompt is not the full single review prompt plus the reports")
	}
	for _, want := range []string{"UNIQUE-A1", "UNIQUE-A2", "status: complete", "Merge duplicates", "gaps between assignments"} {
		if !strings.Contains(lead, want) {
			t.Fatalf("lead prompt is missing %q", want)
		}
	}

	parsed, err := types.ParseFindingsJSON(outcome.Findings)
	if err != nil {
		t.Fatal(err)
	}
	if len(parsed.Items) != 1 || !strings.HasPrefix(parsed.Items[0].Description, "merged:") {
		t.Fatalf("findings = %+v, want exactly the lead's reconciled set", parsed.Items)
	}
	if !outcome.NeedsApproval {
		t.Fatal("a reconciled warning must park the gate like any review finding")
	}
	if !slices.Equal(outcome.ReviewedPaths, []string{"a.go", "b.go", "c.go"}) {
		t.Fatalf("reviewed paths = %q, want the reviewers' in-scope coverage merged", outcome.ReviewedPaths)
	}
	if !strings.HasPrefix(parsed.Summary, "Deep first review: 3 behavior reviewers") {
		t.Fatalf("summary = %q, want the deep review named", parsed.Summary)
	}
	if !slices.ContainsFunc(logs(), func(s string) bool { return strings.Contains(s, "a2: a marked thread syncs new replies") }) {
		t.Fatalf("logs = %q, want every assignment logged", logs())
	}
}

func TestDeepReview_IncompleteAssignmentIsRetriedThenHandedToTheLead(t *testing.T) {
	ag := &scriptedAgent{}
	ag.respond = func(opts agent.RunOpts, nth int) (*agent.Result, error) {
		switch opts.Purpose {
		case "review-plan":
			return output(threeAssignmentPlan)
		case "review-assignment":
			switch assignmentID(opts.Prompt) {
			case "a1":
				return output(review([]string{"a.go"}))
			case "a2":
				return nil, errors.New("claude exited 1")
			default:
				return output(review([]string{"c.go"}))
			}
		case "review-reconcile":
			return output(review(nil))
		case "review-coverage":
			return output(review([]string{"b.go"}))
		}
		return nil, fmt.Errorf("unexpected purpose %q", opts.Purpose)
	}
	sctx := largeChange(t, ag)
	logs := lockedLog(sctx)

	outcome, err := (&steps.ReviewStep{}).Execute(sctx)
	if err != nil {
		t.Fatal(err)
	}
	a2 := 0
	for _, r := range ag.byPurpose("review-assignment") {
		if assignmentID(r.Prompt) == "a2" {
			a2++
		}
	}
	if a2 != 2 {
		t.Fatalf("a2 attempts = %d, want one retry", a2)
	}
	lead := ag.byPurpose("review-reconcile")[0].Prompt
	for _, want := range []string{"status: INCOMPLETE - the reviewer failed 2 time(s) (agent review a2: claude exited 1)", "Review each INCOMPLETE assignment's behavior yourself", "a2 (a marked thread syncs new replies)", "  - b.go"} {
		if !strings.Contains(lead, want) {
			t.Fatalf("lead prompt is missing %q:\n%s", want, lead)
		}
	}
	// The lead did not cover b.go, so the deep pass alone cannot certify the
	// head: the existing focused coverage turn has to review it.
	coverage := ag.byPurpose("review-coverage")
	if len(coverage) != 1 || !strings.Contains(coverage[0].Prompt, "  - b.go") {
		t.Fatalf("coverage turns = %d, want one focused turn over the incomplete assignment's file", len(coverage))
	}
	if outcome.NeedsApproval {
		t.Fatal("once every file has a positive record the clean pass may complete")
	}
	parsed, err := types.ParseFindingsJSON(outcome.Findings)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(parsed.Summary, "Incomplete, reviewed by the lead instead: a2 after 2 attempt(s)") {
		t.Fatalf("summary = %q, want the incomplete assignment named", parsed.Summary)
	}
	if !slices.ContainsFunc(logs(), func(s string) bool {
		return strings.Contains(s, "a2 failed (agent review a2: claude exited 1); retrying (attempt 2 of 2)")
	}) {
		t.Fatalf("logs = %q, want the retry logged", logs())
	}
}

func TestDeepReview_FailuresFallBackToTheSingleReview(t *testing.T) {
	cases := []struct {
		name    string
		plan    func(nth int) (*agent.Result, error)
		review  func(id string) (*agent.Result, error)
		lead    func(nth int) (*agent.Result, error)
		logPart string
	}{
		{
			name:    "planner fails twice",
			plan:    func(int) (*agent.Result, error) { return nil, errors.New("planner crashed") },
			logPart: "planning failed after 2 attempt(s)",
		},
		{
			name: "planner finds one behavior",
			plan: func(int) (*agent.Result, error) {
				return output(`{"assignments":[{"behavior":"one thing","files":["a.go"]}]}`)
			},
			logPart: "the planner found a single behavior",
		},
		{
			name:    "every reviewer fails",
			plan:    func(int) (*agent.Result, error) { return output(threeAssignmentPlan) },
			review:  func(string) (*agent.Result, error) { return nil, errors.New("boom") },
			logPart: "every behavior reviewer failed",
		},
		{
			name:    "lead fails",
			plan:    func(int) (*agent.Result, error) { return output(threeAssignmentPlan) },
			review:  func(string) (*agent.Result, error) { return output(review([]string{"a.go"})) },
			lead:    func(int) (*agent.Result, error) { return nil, errors.New("lead crashed") },
			logPart: "the lead reconciliation failed",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ag := &scriptedAgent{}
			ag.respond = func(opts agent.RunOpts, nth int) (*agent.Result, error) {
				switch opts.Purpose {
				case "review-plan":
					return tc.plan(nth)
				case "review-assignment":
					return tc.review(assignmentID(opts.Prompt))
				case "review-reconcile":
					return tc.lead(nth)
				case "review":
					return output(review([]string{"a.go", "b.go", "c.go"}, finding("a.go", "SINGLE")))
				}
				return nil, fmt.Errorf("unexpected purpose %q", opts.Purpose)
			}
			sctx := largeChange(t, ag)
			single := singleReviewPrompt(t, sctx)
			logs := lockedLog(sctx)
			outcome, err := (&steps.ReviewStep{}).Execute(sctx)
			if err != nil {
				t.Fatal(err)
			}
			singles := ag.byPurpose("review")
			if len(singles) != 1 || singles[0].Prompt != single {
				t.Fatalf("single review turns = %d, want exactly today's single review", len(singles))
			}
			parsed, _ := types.ParseFindingsJSON(outcome.Findings)
			if len(parsed.Items) != 1 || parsed.Items[0].Description != "SINGLE" {
				t.Fatalf("findings = %+v, want the single review's", parsed.Items)
			}
			if !slices.ContainsFunc(logs(), func(s string) bool {
				return strings.Contains(s, tc.logPart) && strings.Contains(s, "running the single review instead")
			}) {
				t.Fatalf("logs = %q, want the fallback reason %q", logs(), tc.logPart)
			}
		})
	}
}

func TestDeepReview_CancellationFailsTheStepWithoutFallingBack(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ag := &scriptedAgent{}
	ag.respond = func(opts agent.RunOpts, _ int) (*agent.Result, error) {
		switch opts.Purpose {
		case "review-plan":
			return output(threeAssignmentPlan)
		case "review-assignment":
			cancel()
			return nil, context.Canceled
		}
		return output(review([]string{"a.go", "b.go", "c.go"}))
	}
	sctx := largeChange(t, ag)
	sctx.Ctx = ctx
	if _, err := (&steps.ReviewStep{}).Execute(sctx); err == nil {
		t.Fatal("a cancelled step must fail, not complete")
	}
	if n := len(ag.byPurpose("review")) + len(ag.byPurpose("review-reconcile")); n != 0 {
		t.Fatalf("%d turns ran after cancellation", n)
	}
}

// Every round other than a large change's live first round keeps today's
// single review exactly.
func TestDeepReview_OnlyALargeChangesFirstRound(t *testing.T) {
	cases := []struct {
		name  string
		setup func(sctx *pipeline.StepContext)
	}{
		{"not the first round", func(sctx *pipeline.StepContext) { sctx.FirstReviewRound = false }},
		{"disabled", func(sctx *pipeline.StepContext) { sctx.Config.Review.Deep.Enabled = false }},
		{"below the threshold", func(sctx *pipeline.StepContext) { sctx.Config.Review.Deep.MinFiles = 4 }},
		{"review conversation on", func(sctx *pipeline.StepContext) { sctx.Config.Review.Conversation = true }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ag := &scriptedAgent{respond: func(agent.RunOpts, int) (*agent.Result, error) {
				return output(review([]string{"a.go", "b.go", "c.go"}))
			}}
			sctx := largeChange(t, ag)
			tc.setup(sctx)
			if _, err := (&steps.ReviewStep{}).Execute(sctx); err != nil {
				t.Fatal(err)
			}
			for _, c := range ag.calls {
				if c.Purpose != "review" {
					t.Fatalf("purpose %q ran; want only the single review", c.Purpose)
				}
			}
		})
	}
	t.Run("line threshold alone", func(t *testing.T) {
		ag := &scriptedAgent{respond: func(opts agent.RunOpts, _ int) (*agent.Result, error) {
			if opts.Purpose == "review-plan" {
				return nil, errors.New("planned")
			}
			return output(review([]string{"a.go", "b.go", "c.go"}))
		}}
		sctx := largeChange(t, ag)
		sctx.Config.Review.Deep.MinFiles = 100
		sctx.Config.Review.Deep.MinLines = 1
		if _, err := (&steps.ReviewStep{}).Execute(sctx); err != nil {
			t.Fatal(err)
		}
		if len(ag.byPurpose("review-plan")) == 0 {
			t.Fatal("a change over the line threshold must take the deep path")
		}
	})
}

// Every deep-review turn is a reviewer prompt: the planner, each behavior
// reviewer, and the lead all carry the decisions and the rule that they
// override the task text.
func TestDeepReview_EveryTurnCarriesTheDecisions(t *testing.T) {
	ag := &scriptedAgent{}
	ag.respond = func(opts agent.RunOpts, _ int) (*agent.Result, error) {
		switch opts.Purpose {
		case "review-plan":
			return output(threeAssignmentPlan)
		case "review-assignment", "review-reconcile":
			return output(review([]string{"a.go", "b.go", "c.go"}))
		}
		return nil, fmt.Errorf("unexpected purpose %q", opts.Purpose)
	}
	sctx := largeChange(t, ag)
	rec, err := decisions.Parse([]byte(`{"key":"csv","text":"Also export CSV","source":"captain-in-window","outcome":"change","finding":"","recorded_at":"2026-12-26T10:00:00Z"}`))
	if err != nil {
		t.Fatal(err)
	}
	sctx.Decisions = rec
	if _, err := (&steps.ReviewStep{}).Execute(sctx); err != nil {
		t.Fatal(err)
	}
	turns := 0
	for _, purpose := range []string{"review-plan", "review-assignment", "review-reconcile"} {
		for _, call := range ag.byPurpose(purpose) {
			turns++
			for _, want := range []string{"These decisions override the task text in the User intent wherever they conflict.", "- [csv] (outcome: change, from captain-in-window, recorded 2026-12-26T10:00:00Z) Also export CSV"} {
				if !strings.Contains(call.Prompt, want) {
					t.Errorf("%s turn lacks %q", purpose, want)
				}
			}
		}
	}
	if turns != 5 {
		t.Fatalf("deep review turns = %d, want planner, three reviewers and the lead", turns)
	}
}
