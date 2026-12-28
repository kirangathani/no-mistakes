package steps

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/kunchenguid/no-mistakes/internal/config"
	"github.com/kunchenguid/no-mistakes/internal/pipeline"
	"github.com/kunchenguid/no-mistakes/internal/types"
)

// screenshotDirEnv names the directory commands.test_browser saves its
// screenshots in, each beside a one-line <name>.txt expectation.
const screenshotDirEnv = "NO_MISTAKES_SCREENSHOT_DIR"

// TestStep runs the repository's configured test commands and nothing else.
// It is deterministic: no agent runs, judges, or fixes anything here.
//
//   - commands.test, the unit tests. Under trusted test.mode weak it is
//     delegated to the PR's CI and commands.test_related runs instead. A
//     command naming {files} runs in batches over commands.test_files with a
//     results ledger (batch_ledger.go).
//   - commands.test_browser, the browser tests, with NO_MISTAKES_SCREENSHOT_DIR
//     set to an empty directory outside the worktree and a coverage record
//     (test_browser.go). The Screenshots step judges what it saves there.
//
// Every configured command runs, so one failure never hides another. Each
// failing command is one error finding and the step parks for the coding agent.
//
// A run resuming the previous one after the coding agent's fix re-runs only
// what the fix can affect (section 3 of the plan): nothing when it changed no
// product file and Test passed there; otherwise the related unit tests plus
// the test files with no clean pass, and the browser tests the coverage record
// selects.
type TestStep struct{}

var _ pipeline.ApprovalOverrideVerifier = (*TestStep)(nil)

func (s *TestStep) Name() types.StepName { return types.StepTest }

// testRun accumulates the step's findings across its commands.
type testRun struct {
	findings  Findings
	summaries []string
	outputs   []string
	exitCode  int
}

// record adds one command's result. failed lists what failed inside it (test
// files or test ids), when known.
func (r *testRun) record(label, kind, cmd string, code int, projected string, live bool, note string, failed []string) {
	r.findings.Tested = append(r.findings.Tested, cmd)
	result, evidence := types.ScenarioResultPass, "exit code 0"
	summary := fmt.Sprintf("%s (`%s`) passed", capitalizeFirst(label), cmd)
	if code != 0 {
		result, evidence = types.ScenarioResultFail, fmt.Sprintf("exit code %d", code)
		summary = fmt.Sprintf("%s (`%s`) failed with exit code %d", capitalizeFirst(label), cmd, code)
		description := fmt.Sprintf("configured %s command failed with exit code %d: %s", kind, code, cmd)
		if len(failed) > 0 {
			description += "; failed: " + summarizePaths(failed)
		}
		r.findings.Verdict = types.TestVerdictNoGo
		r.findings.Items = append(r.findings.Items, Finding{
			Severity:    types.FindingSeverityError,
			Action:      types.ActionAutoFix,
			Category:    types.FindingCategoryTestCommand,
			Description: description,
		})
		r.outputs = append(r.outputs, projected)
		if r.exitCode == 0 {
			r.exitCode = code
		}
	}
	if note != "" {
		summary += " " + note
		evidence += "; " + note
	}
	r.findings.Scenarios = append(r.findings.Scenarios, types.TestScenario{
		Name:     fmt.Sprintf("%s: %s", label, cmd),
		Result:   result,
		Live:     live,
		Evidence: evidence,
	})
	r.summaries = append(r.summaries, summary)
}

// runOnce runs one command whole and records it. outcome is a timeout park.
func (r *testRun) runOnce(sctx *pipeline.StepContext, label, kind, cmd string, env []string) (*pipeline.StepOutcome, error) {
	sctx.Log(fmt.Sprintf("running %s: %s", label, cmd))
	output, code, err := runBoundedShellCommand(sctx, env, cmd)
	if err != nil {
		logConfiguredCommandOutput(sctx, output, types.StepTest)
		if outcome, stepErr, ok := commandTimeoutOutcome(sctx, err); ok {
			return outcome, stepErr
		}
		return nil, fmt.Errorf("run %s command: %w", label, err)
	}
	r.record(label, kind, cmd, code, logConfiguredCommandOutput(sctx, output, types.StepTest), false, "", nil)
	return nil, nil
}

func (s *TestStep) Execute(sctx *pipeline.StepContext) (*pipeline.StepOutcome, error) {
	if err := assertPipelineHeadContinuity(sctx, s.Name()); err != nil {
		return nil, err
	}
	unitCmd := strings.TrimSpace(sctx.Config.Commands.Test)
	relatedCmd := strings.TrimSpace(sctx.Config.Commands.TestRelated)
	weak := sctx.Config.Test.Mode == config.TestModeWeak
	delegatedSuite := ""
	if weak {
		delegatedSuite = unitCmd
		unitCmd = relatedCmd
	}
	browserCmd := strings.TrimSpace(sctx.Config.Commands.TestBrowser)
	mainCmd := strings.TrimSpace(sctx.Config.Commands.TestMain)
	if unitCmd == "" && browserCmd == "" && mainCmd == "" {
		reason := "no test command configured (commands.test, commands.test_browser); the Test step runs configured commands only"
		if delegatedSuite != "" {
			reason = withDelegatedSuiteNote(delegatedSuite, "no other test command configured (commands.test_related, commands.test_browser)")
		}
		sctx.Log(reason)
		return &pipeline.StepOutcome{Skipped: true, SkipReason: reason}, nil
	}
	var product []string
	if sctx.Resume != nil {
		product = fixCommitProductFiles(sctx, sctx.Resume.ScopeFiles)
		if sctx.Resume.StepPassed(types.StepTest) && len(product) == 0 && carryMainTestRecord(sctx) {
			carryTestRecords(sctx)
			reason := fmt.Sprintf("carried from run %s: the fix commit changed no product file (documentation or whitespace only)", sctx.Resume.FromRunID)
			sctx.Log(reason)
			return &pipeline.StepOutcome{Skipped: true, SkipReason: reason}, nil
		}
	}
	if err := ensurePrepared(sctx, s.Name()); err != nil {
		return nil, fmt.Errorf("prepare test dependencies: %w", err)
	}
	if delegatedSuite != "" {
		sctx.Log(fmt.Sprintf("test.mode is weak: full test suite not run locally, delegated to CI: %s", delegatedSuite))
	}

	r := &testRun{findings: Findings{TestedHeadSHA: sctx.Run.HeadSHA, Verdict: types.TestVerdictGo}}
	if unitCmd != "" {
		if outcome, err := runUnitTests(sctx, r, unitCmd, relatedCmd, weak, product); outcome != nil || err != nil {
			return outcome, err
		}
	}
	if browserCmd != "" {
		if outcome, err := runBrowserTests(sctx, r, browserCmd, product); outcome != nil || err != nil {
			return outcome, err
		}
	}
	// Main's old tests run only once every branch test passed (test_main.go).
	if len(r.findings.Items) == 0 && sctx.DB != nil {
		rec, outcome, err := runMainTests(sctx)
		if outcome != nil || err != nil {
			return outcome, err
		}
		if err := applyMainTestOverrides(sctx, rec); err != nil {
			return nil, err
		}
		// Best effort: a run with no stored record gets no direct route and
		// `axi main-tests` reports none, so both fail toward running tests.
		if err := saveMainTestRecord(sctx, rec); err != nil {
			sctx.Log(fmt.Sprintf("warning: could not record main's old tests: %v", err))
		}
		addMainTestFindings(r, rec)
		if len(rec.Uncovered()) > 0 {
			return oldMainTestsOutcome(r, rec), nil
		}
	}
	r.findings.TestingSummary = withDelegatedSuiteNote(delegatedSuite, strings.Join(r.summaries, ". ")+".")
	r.findings.Summary = strings.TrimSpace(strings.Join(r.outputs, "\n"))

	findingsJSON, err := json.Marshal(r.findings)
	if err != nil {
		return nil, fmt.Errorf("marshal test findings: %w", err)
	}
	return &pipeline.StepOutcome{
		NeedsApproval: len(r.findings.Items) > 0,
		Findings:      string(findingsJSON),
		ExitCode:      r.exitCode,
	}, nil
}

// runUnitTests runs the unit-test prong.
func runUnitTests(sctx *pipeline.StepContext, r *testRun, unitCmd, relatedCmd string, weak bool, product []string) (*pipeline.StepOutcome, error) {
	switch {
	case weak:
		baseSHA, err := resolveBranchBaseSHA(sctx.Ctx, sctx, sctx.Run.BaseSHA, sctx.Repo.DefaultBranch)
		if err != nil {
			return nil, err
		}
		env, err := testRelatedEnvironment(sctx, baseSHA)
		if err != nil {
			return nil, fmt.Errorf("list changed files for commands.test_related: %w", err)
		}
		return r.runOnce(sctx, "unit tests", "unit test", unitCmd, env)
	case strings.Contains(unitCmd, lintFilesPlaceholder):
		return runBatchedUnitTests(sctx, r, unitCmd, relatedCmd, product)
	case sctx.Resume.StepPassed(types.StepTest) && relatedCmd != "":
		sctx.Log(fmt.Sprintf("resuming run %s: running only the tests related to the fix commit's files", sctx.Resume.FromRunID))
		return r.runOnce(sctx, "unit tests", "unit test", relatedCmd, fixRelatedEnvironment(sctx))
	default:
		return r.runOnce(sctx, "unit tests", "unit test", unitCmd, stepEnvironment(sctx))
	}
}

// fixRelatedEnvironment is what commands.test_related sees on a resumed run:
// the head the previous run validated and the fix's files.
func fixRelatedEnvironment(sctx *pipeline.StepContext) []string {
	return stepEnvironmentWith(sctx,
		"NO_MISTAKES_BASE_SHA="+sctx.Resume.PrevHead,
		"NO_MISTAKES_CHANGED_FILES="+strings.Join(sctx.Resume.ScopeFiles, "\n"),
	)
}

// runBatchedUnitTests runs a {files} unit-test command over commands.test_files
// in batches with a ledger. A resumed run keeps the previous run's passes for
// test files the fix did not touch only when that is safe - the fix changed
// no product file, or commands.test_related runs the tests it affects - and
// then runs the related tests too.
func runBatchedUnitTests(sctx *pipeline.StepContext, r *testRun, unitCmd, relatedCmd string, product []string) (*pipeline.StepOutcome, error) {
	universe, outcome, err := listTestFiles(sctx)
	if outcome != nil || err != nil {
		return outcome, err
	}
	touched := resumeScope(sctx)
	if len(product) > 0 && relatedCmd == "" {
		touched = universe // nothing finds the tests the fix affects, so none carry
	}
	ledger := startLedger(sctx, types.StepTest, ledgerKeyTest, universe, touched, sctx.Resume.StepPassed(types.StepTest))
	todo := ledger.unfinished(universe)
	if len(todo) < len(universe) {
		sctx.Log(fmt.Sprintf("unit tests: %d of %d test file(s) already have a pass; running the other %d", len(universe)-len(todo), len(universe), len(todo)))
	}
	if len(todo) > 0 {
		sctx.Log(fmt.Sprintf("running unit tests: %s", unitCmd))
		cmd := batchedCommand{step: types.StepTest, key: ledgerKeyTest, label: "unit tests", template: unitCmd, env: stepEnvironment(sctx)}
		if outcome, err := runBatches(sctx, cmd, ledger, todo); outcome != nil || err != nil {
			return outcome, err
		}
	}
	failed := ledger.failedFiles()
	code := 0
	if len(failed) > 0 {
		code = 1
		if len(ledger.Failures) > 0 {
			code = ledger.Failures[0].ExitCode
		}
	}
	note := ""
	if carried := len(universe) - len(todo); carried > 0 {
		note = fmt.Sprintf("(%d of %d test file(s) run; %d kept a pass)", len(todo), len(universe), carried)
	}
	r.record("unit tests", "unit test", unitCmd, code, ledger.failureSummary(types.StepTest), false, note, failed)
	if sctx.Resume != nil && relatedCmd != "" && len(product) > 0 {
		sctx.Log(fmt.Sprintf("resuming run %s: running the tests related to the fix commit's files", sctx.Resume.FromRunID))
		return r.runOnce(sctx, "related unit tests", "unit test", relatedCmd, fixRelatedEnvironment(sctx))
	}
	return nil, nil
}

// listTestFiles runs commands.test_files: every unit test file, one
// repository-relative path per line. An empty list fails closed, because it
// would silently run no unit test at all.
func listTestFiles(sctx *pipeline.StepContext) ([]string, *pipeline.StepOutcome, error) {
	listCmd := strings.TrimSpace(sctx.Config.Commands.TestFiles)
	if listCmd == "" {
		return nil, nil, fmt.Errorf("commands.test names {files}, so commands.test_files must list the test files")
	}
	output, code, err := runStepShellCommand(sctx, listCmd)
	if err != nil {
		logConfiguredCommandOutput(sctx, output, types.StepTest)
		if outcome, stepErr, ok := commandTimeoutOutcome(sctx, err); ok {
			return nil, outcome, stepErr
		}
		return nil, nil, fmt.Errorf("run commands.test_files: %w", err)
	}
	if code != 0 {
		return nil, nil, fmt.Errorf("commands.test_files (%s) failed with exit code %d:\n%s", listCmd, code, configuredCommandFailureSummary(output, types.StepTest))
	}
	root := filepath.Clean(sctx.WorkDir)
	seen := map[string]bool{}
	var files []string
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if filepath.IsAbs(line) {
			rel, err := filepath.Rel(root, filepath.Clean(line))
			if err != nil {
				return nil, nil, fmt.Errorf("commands.test_files listed %q, which is outside the worktree", line)
			}
			line = rel
		}
		file, ok := cleanRepoPath(line)
		if !ok {
			return nil, nil, fmt.Errorf("commands.test_files listed %q, which is not a path inside the worktree", line)
		}
		if !seen[file] {
			seen[file] = true
			files = append(files, file)
		}
	}
	if len(files) == 0 {
		return nil, nil, fmt.Errorf("commands.test_files (%s) listed no test files, so no unit test would run", listCmd)
	}
	slices.Sort(files)
	return files, nil, nil
}

// runBrowserTests runs the browser-test prong (test_browser.go has the
// contract): every test on a full run; on a resumed run the tests the
// coverage record selects; on a retry after a timeout the tests that did not
// finish, keeping the screenshots the finished ones saved.
func runBrowserTests(sctx *pipeline.StepContext, r *testRun, browserCmd string, product []string) (*pipeline.StepOutcome, error) {
	screenshotDir := runScreenshotDir(sctx)
	if screenshotDir == "" {
		return nil, fmt.Errorf("the run's evidence directory is not configured, so there is nowhere for commands.test_browser to save screenshots")
	}
	head := sctx.Run.HeadSHA
	own := loadBrowserCoverage(sctx, sctx.Run.ID, head)
	var rerun []string
	if own != nil {
		rerun = own.Pending
		if sctx.Interruptions > 0 {
			// The network dropped during the attempt that recorded these
			// failures, so they may be its doing: run them again.
			rerun = append(append([]string{}, own.Pending...), own.failedInRun(sctx.Run.ID)...)
		}
	}
	retrying := len(rerun) > 0
	sel := browserSelection{all: true}
	var base, prev *browserCoverage
	var current []plannedTest
	switch {
	case retrying:
		sel = browserSelection{ids: rerun, reason: fmt.Sprintf("running the %d browser test(s) the interrupted attempt did not finish or that failed while the network dropped", len(rerun))}
		base = own
	case sctx.Resume != nil:
		prev = loadBrowserCoverage(sctx, sctx.Resume.FromRunID, sctx.Resume.PrevHead)
		if prev != nil {
			current = listBrowserSuite(sctx, browserCmd)
		}
		sel = selectBrowserTests(prev, current, product)
		if !sel.all {
			base = prev
		}
	}
	if sel.reason != "" {
		sctx.Log("browser tests: " + sel.reason)
	}
	if !sel.all && len(sel.ids) == 0 {
		carriedCoverage(prev, head).save(sctx)
		reason := fmt.Sprintf("carried from run %s: %s", sctx.Resume.FromRunID, sel.reason)
		r.findings.Tested = append(r.findings.Tested, browserCmd)
		r.findings.Scenarios = append(r.findings.Scenarios, types.TestScenario{
			Name:     "browser tests: " + browserCmd,
			Result:   types.ScenarioResultPass,
			Live:     true,
			Evidence: reason,
		})
		r.summaries = append(r.summaries, "Browser tests "+reason)
		return nil, nil
	}

	// Emptied before a fresh selection so the Screenshots step judges exactly
	// what this run's browser tests saved; kept on a retry, which runs only
	// the tests that did not finish. It is outside the worktree, so a
	// screenshot can never enter the branch.
	if !retrying {
		if err := os.RemoveAll(screenshotDir); err != nil {
			return nil, fmt.Errorf("clear screenshot directory: %w", err)
		}
	}
	if err := os.MkdirAll(screenshotDir, 0o755); err != nil {
		return nil, fmt.Errorf("create screenshot directory: %w", err)
	}
	coverageDir, err := os.MkdirTemp("", "no-mistakes-coverage-")
	if err != nil {
		return nil, fmt.Errorf("create coverage directory: %w", err)
	}
	defer os.RemoveAll(coverageDir)
	vars := []string{screenshotDirEnv + "=" + screenshotDir, coverageDirEnv + "=" + coverageDir}
	if !sel.all {
		vars = append(vars, browserTestsEnv+"="+strings.Join(sel.ids, "\n"))
	}

	sctx.Log(fmt.Sprintf("running browser tests: %s", browserCmd))
	output, code, runErr := runBoundedShellCommand(sctx, stepEnvironmentWith(sctx, vars...), browserCmd)
	out := readCoverageDir(coverageDir, sctx.Run.ID)
	coverage := mergeCoverage(base, out, head, current)
	if runErr != nil {
		logConfiguredCommandOutput(sctx, output, types.StepTest)
		var timeout *pipeline.CommandTimeoutError
		if !errors.As(runErr, &timeout) {
			return nil, fmt.Errorf("run browser tests command: %w", runErr)
		}
		if coverage == nil || len(coverage.Pending) == 0 {
			// No plan to tell finished from unfinished: the whole command
			// is incomplete.
			outcome, stepErr, _ := commandTimeoutOutcome(sctx, runErr)
			return outcome, stepErr
		}
		hung := coverage.Pending[0]
		if coverage.Hung == nil {
			coverage.Hung = map[string]int{}
		}
		coverage.Hung[hung]++
		coverage.save(sctx)
		if coverage.Hung[hung] > 1 {
			return nil, fmt.Errorf("%w: browser test %q timed out twice (command_timeout %s); this is not a code failure - fix the environment or raise command_timeout, then re-attach", errBatchInfrastructure, hung, timeout.Timeout)
		}
		return timeoutPark(browserCmd, fmt.Sprintf("browser tests timed out after %s", timeout.Timeout),
			fmt.Sprintf("browser tests ran past command_timeout (%s) during %q, so %d test(s) have no result - neither a pass nor a fail. Every finished test's result and screenshot is kept. Respond with retry to run only the unfinished tests; the same test timing out again stops the run as an infrastructure problem.", timeout.Timeout, hung, len(coverage.Pending)))
	}
	coverage.save(sctx)
	projected := logConfiguredCommandOutput(sctx, output, types.StepTest)
	failed := out.failedBrowserTests()
	if coverage != nil {
		failed = coverage.failedInRun(sctx.Run.ID)
	}
	if code == 0 && len(failed) > 0 {
		code = 1
	}
	note := fmt.Sprintf("and saved %d screenshot(s)", countScreenshots(screenshotDir))
	if !sel.all {
		note = fmt.Sprintf("(%s) %s", sel.reason, note)
	}
	r.record("browser tests", "browser test", browserCmd, code, projected, true, note, failed)
	return nil, nil
}

// failedInRun lists the tests whose record this run took and did not pass.
func (c *browserCoverage) failedInRun(runID string) []string {
	var ids []string
	for id, rec := range c.Tests {
		if rec.Run == runID && rec.Status != browserTestPassed {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	return ids
}

// carryTestRecords re-stamps the previous run's unit ledger and browser
// coverage map for this head when the whole Test step is carried, so a later
// resume can still select from them.
func carryTestRecords(sctx *pipeline.StepContext) {
	if prev := loadBrowserCoverage(sctx, sctx.Resume.FromRunID, sctx.Resume.PrevHead); prev != nil {
		carriedCoverage(prev, sctx.Run.HeadSHA).save(sctx)
	}
	if prev := loadCommandLedger(sctx, sctx.Resume.FromRunID, types.StepTest, ledgerKeyTest, sctx.Resume.PrevHead); prev != nil {
		universe := make([]string, 0, len(prev.Files))
		for f := range prev.Files {
			universe = append(universe, f)
		}
		l := newCommandLedger(sctx.Run.HeadSHA)
		l.carryFrom(prev, sctx.Resume.FromRunID, universe, nil)
		l.save(sctx, types.StepTest, ledgerKeyTest)
	}
}

// runScreenshotDir is where commands.test_browser saves this run's
// screenshots and the Screenshots step reads them: a fixed folder inside the
// run's evidence directory, so it is published like any other evidence and
// never enters the worktree.
func runScreenshotDir(sctx *pipeline.StepContext) string {
	dir := testEvidenceDir(sctx)
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, "screenshots")
}

func capitalizeFirst(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// VerifyApprovalOverride implements pipeline.ApprovalOverrideVerifier. It
// records an explicit override when a human answers ActionApprove on a Test
// gate that is parked because a configured test command exited non-zero, so
// that completion cannot read as a silent green pass the way a genuinely
// passing command does. The condition is the parked findings of this step
// (the command results from this execution), not a re-run. A step whose
// commands passed returns "" so PR enforcement does not claim a
// configured-command waiver. The executor records the broader Test exception
// separately as ApprovalReason.
func (s *TestStep) VerifyApprovalOverride(sctx *pipeline.StepContext) (string, error) {
	if sctx == nil {
		return "could not verify configured test command: step context is not available", nil
	}
	if err := sctx.Ctx.Err(); err != nil {
		return "", err
	}
	findings, exitCode, err := parkedTestStepState(sctx)
	if err != nil {
		return fmt.Sprintf("could not verify configured test command: %v", err), nil
	}
	if exitCode == nil {
		return "could not verify configured test command: test step exit code is not available", nil
	}
	if *exitCode == 0 {
		return "", nil
	}
	return configuredTestCommandOverrideReason(findings), nil
}

func parkedTestStepState(sctx *pipeline.StepContext) (types.Findings, *int, error) {
	if sctx.DB == nil || sctx.StepResultID == "" {
		return types.Findings{}, nil, fmt.Errorf("test step result is not available")
	}
	sr, err := sctx.DB.GetStepResult(sctx.StepResultID)
	if err != nil {
		return types.Findings{}, nil, err
	}
	if sr == nil {
		return types.Findings{}, nil, fmt.Errorf("test step result is not available")
	}
	if sr.FindingsJSON == nil || strings.TrimSpace(*sr.FindingsJSON) == "" {
		return types.Findings{}, sr.ExitCode, nil
	}
	findings, err := types.ParseFindingsJSON(*sr.FindingsJSON)
	return findings, sr.ExitCode, err
}

// configuredTestCommandOverrideReason names every failing configured command,
// so an approval over two red commands never records only one of them.
func configuredTestCommandOverrideReason(findings types.Findings) string {
	var reasons []string
	for _, item := range findings.Items {
		if item.Category != types.FindingCategoryTestCommand {
			continue
		}
		desc := strings.TrimSpace(item.Description)
		if desc == "" {
			desc = "configured test command failed"
		}
		reasons = append(reasons, desc)
	}
	return strings.Join(reasons, "; ")
}

// testRelatedEnvironment is the step environment plus what
// commands.test_related needs to pick its tests: the merge-base and the
// changed (non-deleted) files against it, newline-separated.
func testRelatedEnvironment(sctx *pipeline.StepContext, baseSHA string) ([]string, error) {
	out, err := stepGitRunRaw(sctx, "diff", "--name-only", "-z", "--no-renames", "--diff-filter=d", baseSHA+".."+sctx.Run.HeadSHA)
	if err != nil {
		return nil, err
	}
	return stepEnvironmentWith(sctx,
		"NO_MISTAKES_BASE_SHA="+baseSHA,
		"NO_MISTAKES_CHANGED_FILES="+strings.Join(changedPathList(out), "\n"),
	), nil
}

// stepEnvironmentWith is stepEnvironment plus extra variables, which always
// yields a full environment so the extras reach the command.
func stepEnvironmentWith(sctx *pipeline.StepContext, extra ...string) []string {
	env := mergeEnv(append(append([]string(nil), sctx.Env...), extra...))
	if sctx.ForgeContext != nil && !sctx.ForgeContext.Environment.Empty() {
		env = sctx.ForgeContext.Environment.Apply(env)
	}
	return env
}

// withDelegatedSuiteNote states in the Testing summary (and so the PR body)
// that test.mode weak left the full suite to CI, so nothing reads a green
// Test step as a local suite pass.
func withDelegatedSuiteNote(delegatedSuite, summary string) string {
	if delegatedSuite == "" {
		return summary
	}
	note := fmt.Sprintf("Full test suite (`%s`) not run locally: test.mode is weak, so it is delegated to CI.", delegatedSuite)
	return strings.TrimSpace(note + " " + summary)
}
