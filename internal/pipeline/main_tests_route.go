package pipeline

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"

	"github.com/kunchenguid/no-mistakes/internal/db"
	"github.com/kunchenguid/no-mistakes/internal/ipc"
	"github.com/kunchenguid/no-mistakes/internal/maintests"
	"github.com/kunchenguid/no-mistakes/internal/types"
)

// The direct route (docs/src/content/docs/concepts/main-tests.md): a run whose
// previous run stopped with maintests.Flag on this same head, against the
// same base tip and the same trusted config, skips and PR base, and whose
// overrides now cover every old test that run stopped on, carries Lint and
// Test from it and goes straight to Review. No test command runs. The base
// check always runs, and the route is confirmed only once it verified the
// same base tip; Intent runs as on every run, and its own skip rule makes it
// a no-op when nothing it reads changed. Any code change means another head,
// so today's resume rules apply instead.
type mainTestsRoute struct {
	fromRunID string
	prev      map[types.StepName]*db.StepResult
	record    *maintests.Record
	confirmed bool
}

// prepareMainTestsRoute checks every condition the route has before the base
// check runs. A failed condition only leaves the run on its ordinary path.
func (e *Executor) prepareMainTestsRoute(run *db.Run, trusted, skips string) {
	e.mainRoute, e.mainRouteNote = nil, ""
	route, reason := evaluateMainTestsRoute(e.db, run, trusted, skips)
	if route == nil {
		if reason != "" {
			e.mainRouteNote = "main's old tests: no direct route to Review: " + reason
			slog.Info("no direct route", "run_id", run.ID, "reason", reason)
		}
		return
	}
	e.mainRoute = route
}

func evaluateMainTestsRoute(database *db.DB, run *db.Run, trusted, skips string) (*mainTestsRoute, string) {
	if _, supplied, err := database.GetRunMainTestOverrides(run.ID); err != nil || !supplied {
		return nil, ""
	}
	prev, err := database.GetPreviousRun(run.RepoID, run.Branch, run.ID)
	if err != nil || prev == nil {
		return nil, "no previous run on this branch"
	}
	switch {
	case prev.HeadSHA != run.HeadSHA:
		return nil, "the head changed since the previous run, so today's resume rules apply"
	case prev.Status != types.RunFailed:
		return nil, fmt.Sprintf("previous run %s did not stop on main's old tests", prev.ID)
	case prev.LastPushedSHA != nil && *prev.LastPushedSHA != "":
		return nil, fmt.Sprintf("previous run %s published", prev.ID)
	}
	facts, err := database.GetRunResumeFacts(prev.ID)
	if err != nil || facts == nil {
		return nil, fmt.Sprintf("previous run %s recorded no resume facts", prev.ID)
	}
	if facts.InterruptedStep != "" {
		return nil, fmt.Sprintf("previous run %s was interrupted", prev.ID)
	}
	if reason := sameInputs(trusted, skips, facts, prev, run); reason != "" {
		return nil, reason
	}
	raw, err := database.GetMainTestRecord(prev.ID)
	if err != nil || raw == "" {
		return nil, fmt.Sprintf("previous run %s holds no old-test record", prev.ID)
	}
	var rec maintests.Record
	if err := json.Unmarshal([]byte(raw), &rec); err != nil {
		return nil, fmt.Sprintf("previous run %s old-test record unreadable", prev.ID)
	}
	if rec.Head != run.HeadSHA || rec.BaseTip == "" || !rec.BranchTestsPassed || len(rec.Uncovered()) == 0 {
		return nil, fmt.Sprintf("previous run %s did not stop on main's old tests", prev.ID)
	}
	steps, err := database.GetStepsByRun(prev.ID)
	if err != nil {
		return nil, fmt.Sprintf("previous run %s steps unreadable", prev.ID)
	}
	byName := map[types.StepName]*db.StepResult{}
	for _, s := range steps {
		byName[s.StepName] = s
	}
	test := byName[types.StepTest]
	if test == nil || test.Status != types.StepStatusFailed || test.FindingsJSON == nil || !onlyOldMainTestFindings(*test.FindingsJSON) {
		return nil, fmt.Sprintf("previous run %s did not stop on main's old tests alone", prev.ID)
	}
	return &mainTestsRoute{fromRunID: prev.ID, prev: byName, record: &rec}, ""
}

// onlyOldMainTestFindings reports whether a Test payload stopped on old
// tests and nothing else: an override never carries a failing branch test.
func onlyOldMainTestFindings(raw string) bool {
	f, err := types.ParseFindingsJSON(raw)
	if err != nil || len(f.Items) == 0 {
		return false
	}
	for _, it := range f.Items {
		if it.Category != types.FindingCategoryOldMainTest {
			return false
		}
	}
	return true
}

// confirmMainTestsRoute keeps the route only when this run's base check
// verified the record's base tip and this run's overrides, read against the
// decisions as Intent left them, cover every old test the record stopped on.
func (e *Executor) confirmMainTestsRoute(ctx context.Context, run *db.Run) {
	r := e.mainRoute
	if r == nil {
		return
	}
	drop := func(reason string) {
		e.mainRoute = nil
		e.mainRouteNote = "main's old tests: no direct route to Review: " + reason
		slog.Info("no direct route", "run_id", run.ID, "reason", reason)
	}
	facts, err := e.db.GetRunResumeFacts(run.ID)
	if err != nil || facts == nil || facts.BaseTipSHA != r.record.BaseTip {
		drop("the base moved since run " + r.fromRunID + " ran main's old tests")
		return
	}
	if run.HeadSHA != r.record.Head {
		drop("the Merge step moved the head since run " + r.fromRunID + " ran main's old tests")
		return
	}
	body, _, err := e.db.GetRunMainTestOverrides(run.ID)
	if err != nil {
		drop(err.Error())
		return
	}
	ovs, err := maintests.ParseOverrides([]byte(body))
	if err != nil {
		drop(err.Error())
		return
	}
	keys := map[string]bool{}
	if list, err := loadRunDecisions(e.db, run.ID); err == nil && list != nil {
		for _, d := range list.Items {
			keys[d.Key] = true
		}
	}
	intent := ""
	if run.Intent != nil {
		intent = *run.Intent
	}
	refused, void := maintests.Apply(r.record, ovs, keys, intent)
	switch {
	case len(refused) > 0:
		drop("an override is refused: " + refused[0].String())
	case len(r.record.Uncovered()) > 0:
		why := fmt.Sprintf("%d old test(s) run %s stopped on have no override", len(r.record.Uncovered()), r.fromRunID)
		if len(void) > 0 {
			why += fmt.Sprintf(" (%d override(s) void: main's file changed)", len(void))
		}
		drop(why)
	default:
		r.confirmed = true
		e.mainRouteNote = fmt.Sprintf("main's old tests: direct route to Review: head and base tip unchanged since run %s, whose branch tests all passed, and every old test it stopped on has an override; Lint and Test are carried and no test runs again", r.fromRunID)
		slog.Info("direct route to review", "run_id", run.ID, "from_run_id", r.fromRunID)
	}
	_ = ctx
}

// carryMainTestsRouteStep completes Lint or Test from the run the route
// continues. Lint carries only a result it reached on its own; when it
// cannot, Lint runs. Test always carries on a confirmed route, with the old
// tests the overrides cover listed for Review to judge.
func (e *Executor) carryMainTestsRouteStep(run *db.Run, repo *db.Repo, step Step, sr *db.StepResult) (bool, error) {
	r := e.mainRoute
	name := step.Name()
	if r == nil || !r.confirmed || (name != types.StepLint && name != types.StepTest) {
		return false, nil
	}
	prev := r.prev[name]
	if prev == nil {
		return false, nil
	}
	findings := ""
	if prev.FindingsJSON != nil {
		findings = *prev.FindingsJSON
	}
	note := fmt.Sprintf("carried from run %s on the direct route: same head and base tip", r.fromRunID)
	var err error
	if name == types.StepLint {
		if prev.Status != types.StepStatusCompleted && prev.Status != types.StepStatusSkipped {
			return false, nil
		}
		approved, aerr := stepWasApproved(e.db, prev)
		if aerr != nil || approved || hasBlockingFindingsJSON(findings) || hasAskUserFindingsJSON(findings) {
			return false, nil
		}
	} else {
		findings, err = directRouteTestFindings(findings, r.record)
		if err != nil {
			return false, err
		}
	}
	thisEvidence := e.runEvidenceDir(run.ID)
	e.carryStepRecords(run, name, &ResumeContext{FromRunID: r.fromRunID, PrevEvidenceDir: e.runEvidenceDir(r.fromRunID)}, thisEvidence)
	if name == types.StepTest {
		// After carryStepRecords, which copied the stopped run's record: this
		// run's carries its own overrides.
		raw, _ := json.Marshal(r.record)
		if err := e.db.PutMainTestRecord(run.ID, string(raw)); err != nil {
			return false, fmt.Errorf("carry main's old tests: %w", err)
		}
	}
	status := types.StepStatusCompleted
	if prev.Status == types.StepStatusSkipped {
		status = types.StepStatusSkipped
		reason := note
		if prev.SkipReason != nil && *prev.SkipReason != "" {
			reason = *prev.SkipReason + "; " + note
		}
		err = e.db.CompleteSkippedStep(sr.ID, 0, 0, "", reason)
	} else {
		err = e.db.CompleteStepWithStatus(sr.ID, types.StepStatusCompleted, 0, 0, "")
	}
	if err != nil {
		return false, fmt.Errorf("carry step %s: %w", name, err)
	}
	if findings != "" {
		if err := e.db.SetStepFindings(sr.ID, findings); err != nil {
			return false, fmt.Errorf("carry step %s findings: %w", name, err)
		}
	}
	slog.Info("step carried on the direct route", "run_id", run.ID, "step", name, "from_run_id", r.fromRunID)
	e.emitStepEventWithFindingsAndError(ipc.EventStepCompleted, run, repo, name, string(status), findings, "", nil)
	return true, nil
}

// directRouteTestFindings turns the stopped Test payload into this run's
// passing one: the old-test stop items are gone, the verdict is go, and the
// summary says which old tests are overridden pending Review.
func directRouteTestFindings(raw string, rec *maintests.Record) (string, error) {
	f, err := types.ParseFindingsJSON(raw)
	if err != nil {
		return "", fmt.Errorf("read the carried Test findings: %w", err)
	}
	f.Items = nil
	f.Verdict = types.TestVerdictGo
	f.MainTests = maintests.Notable(rec)
	var names []string
	for _, t := range rec.Overridden() {
		names = append(names, fmt.Sprintf("%s :: %s", t.File, t.Name))
	}
	f.TestingSummary = strings.TrimSpace(f.TestingSummary + fmt.Sprintf(" Direct route from run %s: no test ran again; %d of main's old tests are overridden pending the review's verdict: %s.", rec.RunID, len(names), strings.Join(names, "; ")))
	out, err := json.Marshal(f)
	if err != nil {
		return "", err
	}
	return string(out), nil
}
