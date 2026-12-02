package steps

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/kunchenguid/no-mistakes/internal/config"
	"github.com/kunchenguid/no-mistakes/internal/pipeline"
	"github.com/kunchenguid/no-mistakes/internal/scm"
	"github.com/kunchenguid/no-mistakes/internal/types"
)

// driveCI executes the CI step the way the executor does. There is no fix
// round to drive any more: every settled observation parks.
func driveCI(t *testing.T, step *CIStep, sctx *pipeline.StepContext) (*pipeline.StepOutcome, error) {
	t.Helper()
	return step.Execute(sctx)
}

// The classifier reads provider structure only. Every row here is one kind of
// settled issue and the action the executor's shared machinery must see.
func TestCIObservationFindings_ClassifiesEachIssueByProviderStructure(t *testing.T) {
	t.Parallel()
	findings := ciObservationFindings(ciIssues{
		checks: []scm.Check{
			{Name: "test", Bucket: scm.CheckBucketFail, State: "FAILURE", App: "github-actions", Link: "https://github.com/test/repo/actions/runs/1/job/2"},
			{Name: "ci/external", Bucket: scm.CheckBucketFail, State: "FAILURE", Kind: scm.CheckKindStatus},
			{Name: "Greptile Review", Bucket: scm.CheckBucketFail, State: "FAILURE", App: "greptile-apps", Link: "https://greptile.com/"},
			{Name: "flaky", Bucket: scm.CheckBucketCancel, State: "CANCELLED"},
		},
		failing:             []string{"Greptile Review", "ci/external", "test"},
		unresolvedCancelled: []string{"flaky"},
		mergeConflict:       true,
		reruns:              func(string) int { return 0 },
		botComments: []scm.ReviewComment{
			{Author: "greptile-apps[bot]", Path: "internal/a.go", Line: 12, Body: "nil pointer on the error path"},
			{Author: "octocat", Path: "internal/b.go", Line: 3, Body: "a human comment the bot did not write"},
		},
	})

	byKey := map[string]Finding{}
	for _, item := range findings.Items {
		byKey[item.Category+"/"+item.Check] = item
	}
	for _, tc := range []struct {
		key      string
		action   string
		severity string
	}{
		{key: types.FindingCategoryCICheck + "/test", action: types.ActionAutoFix, severity: types.FindingSeverityError},
		{key: types.FindingCategoryCICheck + "/ci/external", action: types.ActionAutoFix, severity: types.FindingSeverityError},
		{key: types.FindingCategoryCIMergeConflict + "/", action: types.ActionAutoFix, severity: types.FindingSeverityError},
		{key: types.FindingCategoryCIReviewBot + "/Greptile Review", action: types.ActionAskUser, severity: types.FindingSeverityWarning},
		{key: types.FindingCategoryCITransient + "/flaky", action: types.ActionAskUser, severity: types.FindingSeverityWarning},
	} {
		item, ok := byKey[tc.key]
		if !ok {
			t.Fatalf("no finding for %s in %+v", tc.key, findings.Items)
		}
		if item.Action != tc.action || item.Severity != tc.severity {
			t.Fatalf("%s = %+v, want action %s severity %s", tc.key, item, tc.action, tc.severity)
		}
	}
	if len(findings.Items) != 5 {
		t.Fatalf("findings = %+v, want exactly one per issue (the human comment is not the bot's)", findings.Items)
	}
	bot := byKey[types.FindingCategoryCIReviewBot+"/Greptile Review"]
	if bot.File != "internal/a.go" || bot.Line != 12 || !strings.Contains(bot.Description, "nil pointer on the error path") {
		t.Fatalf("review bot finding = %+v, want the comment's file, line, and body", bot)
	}
	if !strings.Contains(byKey[types.FindingCategoryCICheck+"/test"].Description, "https://github.com/test/repo/actions/runs/1/job/2") {
		t.Fatalf("check finding = %+v, want the details link", byKey[types.FindingCategoryCICheck+"/test"])
	}
	for _, want := range []string{"2 CI checks failing", "PR has merge conflicts with the base branch", "review bot check Greptile Review needs a decision (1 finding)", "CI checks were cancelled without reporting a verdict"} {
		if !strings.Contains(findings.Summary, want) {
			t.Fatalf("summary = %q, want it to mention %q", findings.Summary, want)
		}
	}

	if outcome := ciObservationOutcome(findings); !outcome.NeedsApproval {
		t.Fatalf("outcome = %+v, want a park", outcome)
	}
}

func TestCIObservationFindings_PreservesSameNamedCheckIdentityAndClassification(t *testing.T) {
	t.Parallel()
	findings := ciObservationFindings(ciIssues{
		checks: []scm.Check{
			{Name: "build", ProviderID: "github-check-run:41", Bucket: scm.CheckBucketFail, App: "github-actions"},
			{Name: "build", ProviderID: "github-check-run:42", Bucket: scm.CheckBucketFail, App: "greptile-apps"},
		},
		failing: []string{"build", "build"},
	})
	if len(findings.Items) != 2 {
		t.Fatalf("findings = %+v, want one finding per failed check", findings.Items)
	}
	if findings.Items[0].CheckID != "github-check-run:41" || findings.Items[0].Action != types.ActionAutoFix {
		t.Fatalf("first finding = %+v, want the Actions check identity and auto-fix", findings.Items[0])
	}
	if findings.Items[1].CheckID != "github-check-run:42" || findings.Items[1].Action != types.ActionAskUser {
		t.Fatalf("second finding = %+v, want the review-bot identity and ask-user", findings.Items[1])
	}
}

// A red review-bot check with no unresolved comment still needs a decision; a
// bot that left more comments than one gate can carry is summarized.
func TestReviewBotFindings_BoundsAndEmptyCase(t *testing.T) {
	t.Parallel()
	check := scm.Check{Name: "Greptile Review", Bucket: scm.CheckBucketFail, App: "greptile-apps", Link: "https://greptile.com/"}
	bot, _ := scm.ReviewBotForApp(check.App)

	empty := reviewBotFindings([]reviewBotCheck{{check: check, bot: bot}}, nil)
	if len(empty) != 1 || empty[0].Action != types.ActionAskUser || empty[0].Check != check.Name || !strings.Contains(empty[0].Description, "no unresolved review comments") {
		t.Fatalf("empty-case findings = %+v, want one ask-user finding for the check", empty)
	}

	var many []scm.ReviewComment
	for i := 0; i < maxReviewBotCommentFindings+7; i++ {
		many = append(many, scm.ReviewComment{Author: "greptile-apps[bot]", Path: "a.go", Line: i + 1, Body: strings.Repeat("x", maxReviewBotCommentBytes+100)})
	}
	bounded := reviewBotFindings([]reviewBotCheck{{check: check, bot: bot}}, many)
	if len(bounded) > maxReviewBotCommentFindings {
		t.Fatalf("got %d findings, want at most %d including the omission notice", len(bounded), maxReviewBotCommentFindings)
	}
	if len(bounded[0].Description) > maxReviewBotCommentBytes+64 {
		t.Fatalf("comment description was not bounded: %d bytes", len(bounded[0].Description))
	}
	totalBytes := 0
	for _, finding := range bounded {
		raw, _ := json.Marshal(finding)
		totalBytes += len(raw)
	}
	if totalBytes > maxReviewBotObservationBytes {
		t.Fatalf("descriptions use %d bytes, want at most %d", totalBytes, maxReviewBotObservationBytes)
	}
	if !strings.Contains(bounded[len(bounded)-1].Description, "review-bot findings were omitted") {
		t.Fatalf("last finding = %+v, want the omission count", bounded[len(bounded)-1])
	}
}

func TestReviewBotFindings_BoundsEntireObservationAcrossRepeatedChecks(t *testing.T) {
	t.Parallel()
	bot, _ := scm.ReviewBotForApp("greptile-apps")
	checks := make([]reviewBotCheck, 100)
	for i := range checks {
		checks[i] = reviewBotCheck{check: scm.Check{Name: "Greptile Review", ProviderID: fmt.Sprintf("github-check-run:%d", i+1)}, bot: bot}
	}
	comments := make([]scm.ReviewComment, 50)
	for i := range comments {
		comments[i] = scm.ReviewComment{ID: fmt.Sprintf("comment-%d", i), Author: "greptile-apps[bot]", Body: fmt.Sprintf("finding-%d", i)}
	}

	findings := reviewBotFindings(checks, comments)
	if len(findings) > maxReviewBotCommentFindings {
		t.Fatalf("got %d findings across repeated checks, want at most %d", len(findings), maxReviewBotCommentFindings)
	}
	totalBytes := 0
	seen := map[string]bool{}
	for _, finding := range findings {
		raw, _ := json.Marshal(finding)
		totalBytes += len(raw)
		if strings.HasPrefix(finding.Description, "greptile-apps[bot]: finding-") {
			if seen[finding.Description] {
				t.Fatalf("duplicated comment finding %q", finding.Description)
			}
			seen[finding.Description] = true
		}
	}
	if totalBytes > maxReviewBotObservationBytes {
		t.Fatalf("descriptions use %d bytes, want at most %d", totalBytes, maxReviewBotObservationBytes)
	}
	if !strings.Contains(findings[len(findings)-1].Description, "review-bot findings were omitted") {
		t.Fatalf("last finding = %+v, want one aggregate omission notice", findings[len(findings)-1])
	}
}

// The first concrete case of the findings model: a red Greptile check is the
// bot's opinion, not a verdict, so it parks as ask-user findings anchored to
// each comment and runs no agent.
func TestCIStep_GreptileOnlyRedParksAsAskUser(t *testing.T) {
	t.Parallel()
	dir, baseSHA, headSHA := setupGitRepo(t)

	checksJSON := `[{"name":"build","state":"SUCCESS","bucket":"pass","app":"github-actions"},{"name":"Greptile Review","state":"FAILURE","bucket":"fail","app":"greptile-apps","link":"https://greptile.com/"}]`
	env := append(fakeCIGH(t, "OPEN", checksJSON),
		`FAKE_CLI_REVIEW_COMMENTS=[{"author":"greptile-apps[bot]","path":"internal/pipeline/steps/push.go","line":155,"body":"Missing mirror reports success"},{"author":"greptile-apps[bot]","path":"internal/pipeline/steps/pr.go","line":40,"body":"Body is replaced instead of merged"}]`)

	ag := &mockAgent{name: "test"}
	prURL := "https://github.com/test/repo/pull/42"
	sctx := newTestContext(t, ag, dir, baseSHA, headSHA, config.Commands{})
	sctx.Env = env
	sctx.Run.PRURL = &prURL
	sctx.Config.CITimeout = 30 * time.Second

	var logs []string
	sctx.Log = func(s string) { logs = append(logs, s) }
	step := &CIStep{waitForNextPoll: func(context.Context, time.Duration) error {
		t.Fatal("a settled review-bot red must park, not keep polling")
		return nil
	}}

	outcome, err := driveCI(t, step, sctx)
	if err != nil {
		t.Fatalf("CI step returned error: %v", err)
	}
	if outcome == nil || !outcome.NeedsApproval {
		t.Fatalf("outcome = %#v, want a park", outcome)
	}
	if len(ag.calls) != 0 {
		t.Fatalf("agent invocations = %d, want none: the CI step never runs an agent", len(ag.calls))
	}
	if got := gitCmd(t, dir, "rev-parse", "HEAD"); got != headSHA {
		t.Fatalf("head moved to %s", got)
	}
	if step.TransientRerunRecorded("Greptile Review") {
		t.Fatal("a review bot check must not enter the transient rerun path")
	}

	findings, err := types.ParseFindingsJSON(outcome.Findings)
	if err != nil {
		t.Fatal(err)
	}
	if len(findings.Items) != 2 {
		t.Fatalf("findings = %+v, want one per unresolved Greptile comment", findings.Items)
	}
	wantFiles := map[string]int{"internal/pipeline/steps/push.go": 155, "internal/pipeline/steps/pr.go": 40}
	for _, item := range findings.Items {
		if item.Action != types.ActionAskUser || item.Category != types.FindingCategoryCIReviewBot || item.Check != "Greptile Review" {
			t.Fatalf("finding = %+v, want an ask-user ci-review-bot finding for Greptile Review", item)
		}
		line, ok := wantFiles[item.File]
		if !ok || item.Line != line {
			t.Fatalf("finding = %+v, want it anchored to the comment's file and line", item)
		}
		if !strings.Contains(item.Description, "greptile-apps[bot]") {
			t.Fatalf("finding = %+v, want the bot named as the comment's author", item)
		}
	}
	if !strings.Contains(findings.Summary, "review bot check Greptile Review needs a decision (2 findings)") {
		t.Fatalf("summary = %q", findings.Summary)
	}
	if !strings.Contains(strings.Join(logs, "\n"), "issues detected: review bot check Greptile Review needs a decision") {
		t.Fatalf("logs = %v, want the observation logged", logs)
	}
}

// A real job failure next to a red review-bot check: one settled observation
// parks both, the job failure as an auto-fix error for the coding agent and
// each bot comment as an ask-user warning, and no agent runs.
func TestCIStep_MixedGreptileAndTestFailureParksBoth(t *testing.T) {
	t.Parallel()
	dir, baseSHA, headSHA := setupGitRepo(t)

	checksJSON := `[{"name":"test","state":"FAILURE","bucket":"fail","app":"github-actions","link":"https://github.com/test/repo/actions/runs/1/job/2"},{"name":"Greptile Review","state":"FAILURE","bucket":"fail","app":"greptile-apps","link":"https://greptile.com/"}]`
	env := append(fakeCIGH(t, "OPEN", checksJSON),
		`FAKE_CLI_REVIEW_COMMENTS=[{"author":"greptile-apps[bot]","path":"feature.txt","line":1,"body":"Missing mirror reports success"}]`)

	ag := &mockAgent{name: "test"}
	prURL := "https://github.com/test/repo/pull/42"
	sctx := newTestContext(t, ag, dir, baseSHA, headSHA, config.Commands{})
	sctx.Env = env
	sctx.Run.PRURL = &prURL
	sctx.Config.CITimeout = 30 * time.Second
	sctx.Log = func(string) {}

	step := &CIStep{waitForNextPoll: func(context.Context, time.Duration) error { return nil }}
	outcome, err := step.Execute(sctx)
	if err != nil {
		t.Fatalf("observation error: %v", err)
	}
	if outcome == nil || !outcome.NeedsApproval {
		t.Fatalf("outcome = %#v, want a park", outcome)
	}
	parsed, err := types.ParseFindingsJSON(outcome.Findings)
	if err != nil {
		t.Fatal(err)
	}
	byCheck := map[string]Finding{}
	for _, item := range parsed.Items {
		byCheck[item.Check] = item
	}
	if len(parsed.Items) != 2 || byCheck["test"].Action != types.ActionAutoFix || byCheck["Greptile Review"].Action != types.ActionAskUser {
		t.Fatalf("observation = %+v, want the test failure auto-fix and the Greptile comment ask-user", parsed.Items)
	}
	if len(ag.calls) != 0 {
		t.Fatalf("agent invocations = %d, want none", len(ag.calls))
	}
}

// A transient check no rerun will replace parks as one ask-user finding and
// runs no agent.
func TestCIStep_UnresolvedTransientCheckParksAsAskUser(t *testing.T) {
	t.Parallel()
	dir, baseSHA, headSHA := setupGitRepo(t)
	checksJSON := `[{"name":"flaky","state":"CANCELLED","bucket":"cancel","app":"github-actions"}]`
	ag := &mockAgent{name: "test"}
	prURL := "https://github.com/test/repo/pull/42"
	sctx := newTestContext(t, ag, dir, baseSHA, headSHA, config.Commands{})
	sctx.Env = fakeCIGH(t, "OPEN", checksJSON)
	sctx.Run.PRURL = &prURL
	sctx.Config.CITimeout = 30 * time.Second
	sctx.Log = func(string) {}
	step := &CIStep{waitForNextPoll: func(context.Context, time.Duration) error { return nil }}

	outcome, err := driveCI(t, step, sctx)
	if err != nil {
		t.Fatal(err)
	}
	if outcome == nil || !outcome.NeedsApproval || len(ag.calls) != 0 {
		t.Fatalf("outcome = %#v calls = %d, want an ask-user park with no agent run", outcome, len(ag.calls))
	}
	parsed, err := types.ParseFindingsJSON(outcome.Findings)
	if err != nil {
		t.Fatal(err)
	}
	if len(parsed.Items) != 1 || parsed.Items[0].Category != types.FindingCategoryCITransient || parsed.Items[0].Check != "flaky" || parsed.Items[0].Action != types.ActionAskUser {
		t.Fatalf("findings = %+v, want one ask-user ci-transient finding for flaky", parsed.Items)
	}
}

// A settled observation with failing checks parks with one blocking finding
// per failing check and runs no agent.
func TestCIStep_FailingChecksParkWithOneFindingPerCheck(t *testing.T) {
	t.Parallel()
	dir, baseSHA, headSHA := setupGitRepo(t)

	checksJSON := `[
		{"name":"build","state":"SUCCESS","bucket":"pass"},
		{"name":"test","state":"FAILURE","bucket":"fail"},
		{"name":"lint","state":"ACTION_REQUIRED","bucket":"fail"},
		{"name":"deploy","state":"NEUTRAL"}
	]`
	env := fakeCIGH(t, "OPEN", checksJSON)

	ag := &mockAgent{name: "test"}

	prURL := "https://github.com/test/repo/pull/42"
	sctx := newTestContext(t, ag, dir, baseSHA, headSHA, config.Commands{})
	sctx.Env = env
	sctx.Run.PRURL = &prURL
	sctx.Config.CITimeout = 3 * time.Second

	var logs []string
	sctx.Log = func(s string) { logs = append(logs, s) }

	pollCount := 0
	step := &CIStep{
		waitForNextPoll: func(ctx context.Context, interval time.Duration) error {
			pollCount++
			return nil
		},
	}
	outcome, err := driveCI(t, step, sctx)
	if err != nil {
		t.Fatalf("expected approval outcome, got error: %v", err)
	}
	if !outcome.NeedsApproval {
		t.Fatal("expected a blocking observation when CI checks fail")
	}

	var findings Findings
	if err := json.Unmarshal([]byte(outcome.Findings), &findings); err != nil {
		t.Fatalf("unmarshal findings: %v", err)
	}
	if findings.Summary != "2 CI checks failing" {
		t.Fatalf("findings summary = %q, want %q", findings.Summary, "2 CI checks failing")
	}
	if len(findings.Items) != 2 {
		t.Fatalf("expected 2 failing-check findings, got %d: %+v", len(findings.Items), findings.Items)
	}
	for i, want := range []string{"lint", "test"} {
		item := findings.Items[i]
		if !strings.HasPrefix(item.Description, "CI check failing: "+want) {
			t.Fatalf("finding %d = %q, want it to name %q", i, item.Description, want)
		}
		if item.Check != want || item.Category != types.FindingCategoryCICheck || item.Action != types.ActionAutoFix || item.Severity != types.FindingSeverityError {
			t.Fatalf("finding %d = %+v, want an auto-fix ci-check error for %q", i, item, want)
		}
	}

	if len(ag.calls) > 0 {
		t.Errorf("expected no agent calls, got %d", len(ag.calls))
	}
	if pollCount != 0 {
		t.Errorf("expected the settled observation to return before polling again, got %d polls", pollCount)
	}
	if len(logs) == 0 || !strings.Contains(strings.Join(logs, "\n"), "issues detected: 2 CI checks failing") {
		t.Errorf("expected the observation to be logged, got: %v", logs)
	}
}
