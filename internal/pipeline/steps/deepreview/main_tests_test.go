package deepreview

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/kunchenguid/no-mistakes/internal/agent"
	"github.com/kunchenguid/no-mistakes/internal/db"
	"github.com/kunchenguid/no-mistakes/internal/maintests"
	"github.com/kunchenguid/no-mistakes/internal/pipeline"
	"github.com/kunchenguid/no-mistakes/internal/pipeline/steps"
	"github.com/kunchenguid/no-mistakes/internal/types"
)

// Overrides of main's old tests in the review step, on the single and the
// deep path. steps/test_main_test.go owns the Test step's side.

// seedOverride stores a record whose named old tests are covered by an
// override, as the Test step leaves it.
func seedOverride(t *testing.T, sctx *pipeline.StepContext, names ...string) {
	t.Helper()
	rec := maintests.Record{Version: 1, RunID: sctx.Run.ID, Head: sctx.Run.HeadSHA, BaseTip: sctx.Run.BaseSHA, BranchTestsPassed: true}
	for _, n := range names {
		rec.Tests = append(rec.Tests, types.MainTest{File: "tests/strain.test.ts", Name: n, Status: "failing", MainBlob: strings.Repeat("a", 40), BranchFile: "tests/strain.test.ts", BranchBlob: strings.Repeat("b", 40),
			Override: &types.MainTestOverride{File: "tests/strain.test.ts", Name: n, Status: "failing", MainBlob: strings.Repeat("a", 40), Reason: "a strain now carries several constructs", Task: "several constructs"}})
	}
	raw, _ := json.Marshal(rec)
	if err := sctx.DB.PutMainTestRecord(sctx.Run.ID, string(raw)); err != nil {
		t.Fatal(err)
	}
}

func mainVerdicts(entries ...string) string {
	return `,"main_test_verdicts":[` + strings.Join(entries, ",") + `]`
}

func mainVerdict(name, verdict string) string {
	return fmt.Sprintf(`{"file":"tests/strain.test.ts","name":%q,"verdict":%q,"reason":"because"}`, name, verdict)
}

func verdictOf(t *testing.T, sctx *pipeline.StepContext, name string) string {
	t.Helper()
	vs, err := sctx.DB.MainTestVerdicts(sctx.Run.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range vs {
		if v.Name == name {
			return v.Verdict
		}
	}
	return ""
}

// With no override pending, no turn's prompt or schema mentions them.
func TestMainTests_NoOverrideLeavesPromptsAndSchemasAsToday(t *testing.T) {
	for _, deep := range []bool{false, true} {
		ag := &scriptedAgent{respond: deepResponder(review([]string{"a.go", "b.go", "c.go"}))}
		sctx := largeChange(t, ag)
		sctx.Config.Review.Deep.Enabled = deep
		if _, err := (&steps.ReviewStep{}).Execute(sctx); err != nil {
			t.Fatal(err)
		}
		for _, call := range ag.calls {
			if strings.Contains(call.Prompt, "main's old tests") || strings.Contains(string(call.JSONSchema), "main_test_verdicts") {
				t.Fatalf("deep=%v: %s turn mentions main-test overrides with none pending", deep, call.Purpose)
			}
		}
	}
}

// Single path: the section and the schema ride the review turn, and its
// verdict settles the override.
func TestMainTests_SingleReviewJudgesEachOverride(t *testing.T) {
	ag := &scriptedAgent{respond: func(opts agent.RunOpts, _ int) (*agent.Result, error) {
		return output(reviewWithVerdicts(mainVerdicts(mainVerdict("holds one construct", "approved"))))
	}}
	sctx := largeChange(t, ag)
	sctx.Config.Review.Deep.Enabled = false
	seedOverride(t, sctx, "holds one construct")
	outcome, err := (&steps.ReviewStep{}).Execute(sctx)
	if err != nil {
		t.Fatal(err)
	}
	calls := ag.byPurpose("review")
	if len(calls) != 1 || !strings.Contains(calls[0].Prompt, "Overrides of main's old tests awaiting your verdict") || !strings.Contains(calls[0].Prompt, "a strain now carries several constructs") || !strings.Contains(string(calls[0].JSONSchema), "main_test_verdicts") {
		t.Fatalf("review turn lacks the section or schema")
	}
	if outcome.NeedsApproval || verdictOf(t, sctx, "holds one construct") != db.MainTestVerdictApproved {
		t.Fatalf("outcome = %+v verdict = %q", outcome, verdictOf(t, sctx, "holds one construct"))
	}
}

// Deep path: the lead owns the verdicts; no behavior reviewer sees them.
func TestMainTests_DeepLeadOwnsTheVerdicts(t *testing.T) {
	ag := &scriptedAgent{respond: deepResponder(reviewWithVerdicts(mainVerdicts(mainVerdict("holds one construct", "approved"))))}
	sctx := largeChange(t, ag)
	seedOverride(t, sctx, "holds one construct")
	if _, err := (&steps.ReviewStep{}).Execute(sctx); err != nil {
		t.Fatal(err)
	}
	for _, c := range ag.byPurpose("review-assignment") {
		if strings.Contains(c.Prompt, "main's old tests awaiting") {
			t.Fatal("a behavior reviewer was given the overrides")
		}
	}
	leads := ag.byPurpose("review-reconcile")
	if len(leads) != 1 || !strings.Contains(leads[0].Prompt, "main's old tests awaiting") {
		t.Fatalf("lead turns = %d, want one carrying the overrides", len(leads))
	}
	if verdictOf(t, sctx, "holds one construct") != db.MainTestVerdictApproved {
		t.Fatal("the lead's verdict was not recorded")
	}
}

// A verdict left out is asked for once more; still missing, Review fails.
func TestMainTests_AMissingVerdictStopsReview(t *testing.T) {
	ag := &scriptedAgent{respond: func(opts agent.RunOpts, _ int) (*agent.Result, error) {
		if opts.Purpose == "review-main-tests" {
			return output(`{"main_test_verdicts":[]}`)
		}
		return output(review([]string{"a.go", "b.go", "c.go"}))
	}}
	sctx := largeChange(t, ag)
	sctx.Config.Review.Deep.Enabled = false
	seedOverride(t, sctx, "holds one construct")
	_, err := (&steps.ReviewStep{}).Execute(sctx)
	if err == nil || !strings.Contains(err.Error(), "no verdict") {
		t.Fatalf("err = %v, want Review to fail on the missing verdict", err)
	}
	if len(ag.byPurpose("review-main-tests")) != 1 {
		t.Fatal("the missing verdict was not asked for again")
	}
	// The store refuses a Review completion while one is pending, too.
	if err := sctx.DB.CompleteReviewStep("step", sctx.Run.ID, sctx.Run.HeadSHA, 0, 0, ""); err != db.ErrMainTestVerdictsPending {
		t.Fatalf("CompleteReviewStep = %v, want ErrMainTestVerdictsPending", err)
	}
}

// Rejected becomes an auto-fix finding, ask-captain an ask-user one, and an
// approval of a test that looks like it guards security goes to the captain.
func TestMainTests_VerdictsBecomeFindingsAndSecurityGoesToTheCaptain(t *testing.T) {
	ag := &scriptedAgent{respond: func(opts agent.RunOpts, _ int) (*agent.Result, error) {
		return output(reviewWithVerdicts(mainVerdicts(
			mainVerdict("holds one construct", "rejected"),
			mainVerdict("lists constructs", "ask-captain"),
			mainVerdict("only an admin may delete a strain", "approved"))))
	}}
	sctx := largeChange(t, ag)
	sctx.Config.Review.Deep.Enabled = false
	seedOverride(t, sctx, "holds one construct", "lists constructs", "only an admin may delete a strain")
	outcome, err := (&steps.ReviewStep{}).Execute(sctx)
	if err != nil {
		t.Fatal(err)
	}
	f, err := types.ParseFindingsJSON(outcome.Findings)
	if err != nil {
		t.Fatal(err)
	}
	actions := map[string]string{}
	for _, it := range f.Items {
		if it.Category == types.FindingCategoryOldMainTest {
			for _, n := range []string{"holds one construct", "lists constructs", "only an admin may delete a strain"} {
				if strings.Contains(it.Description, n) {
					actions[n] = it.Action
				}
			}
		}
	}
	if actions["holds one construct"] != types.ActionAutoFix || actions["lists constructs"] != types.ActionAskUser || actions["only an admin may delete a strain"] != types.ActionAskUser {
		t.Fatalf("actions = %v", actions)
	}
	if verdictOf(t, sctx, "only an admin may delete a strain") != db.MainTestVerdictAskCaptain || !outcome.NeedsApproval {
		t.Fatal("the security-shaped approval did not go to the captain")
	}
}

// An override approved in an earlier run of the branch for the same test
// content is not judged again.
func TestMainTests_AnApprovalForTheSameContentIsNotJudgedAgain(t *testing.T) {
	ag := &scriptedAgent{respond: func(opts agent.RunOpts, _ int) (*agent.Result, error) {
		return output(review([]string{"a.go", "b.go", "c.go"}))
	}}
	sctx := largeChange(t, ag)
	sctx.Config.Review.Deep.Enabled = false
	earlier, err := sctx.DB.InsertRun(sctx.Repo.ID, sctx.Run.Branch, sctx.Run.HeadSHA, sctx.Run.BaseSHA)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sctx.DB.RecordMainTestVerdicts(earlier.ID, []db.MainTestVerdict{{File: "tests/strain.test.ts", Name: "holds one construct", Status: "failing", MainBlob: strings.Repeat("a", 40), BranchBlob: strings.Repeat("b", 40), Verdict: "approved", Reason: "the decision changes it"}}); err != nil {
		t.Fatal(err)
	}
	seedOverride(t, sctx, "holds one construct")
	if _, err := (&steps.ReviewStep{}).Execute(sctx); err != nil {
		t.Fatal(err)
	}
	for _, c := range ag.calls {
		if strings.Contains(c.Prompt, "main's old tests awaiting") {
			t.Fatal("an override approved for the same content was judged again")
		}
	}
	if verdictOf(t, sctx, "holds one construct") != db.MainTestVerdictApproved {
		t.Fatal("the earlier approval was not carried")
	}
}
