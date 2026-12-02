package steps

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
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
//     delegated to the PR's CI and commands.test_related runs instead.
//   - commands.test_browser, the browser tests, with NO_MISTAKES_SCREENSHOT_DIR
//     set to an empty directory outside the worktree. The Screenshots step
//     judges what it saves there.
//
// Every configured command runs, so one failure never hides another. Each
// failing command is one error finding and the step parks for the coding agent.
type TestStep struct{}

var _ pipeline.ApprovalOverrideVerifier = (*TestStep)(nil)

func (s *TestStep) Name() types.StepName { return types.StepTest }

// testCommand is one configured command the Test step runs.
type testCommand struct {
	label string // "unit tests"
	kind  string // "unit test"
	cmd   string
	env   []string
	live  bool
}

func (s *TestStep) Execute(sctx *pipeline.StepContext) (*pipeline.StepOutcome, error) {
	if err := assertPipelineHeadContinuity(sctx, s.Name()); err != nil {
		return nil, err
	}
	unitCmd := strings.TrimSpace(sctx.Config.Commands.Test)
	weak := sctx.Config.Test.Mode == config.TestModeWeak
	delegatedSuite := ""
	if weak {
		delegatedSuite = unitCmd
		unitCmd = strings.TrimSpace(sctx.Config.Commands.TestRelated)
	}
	browserCmd := strings.TrimSpace(sctx.Config.Commands.TestBrowser)
	if unitCmd == "" && browserCmd == "" {
		reason := "no test command configured (commands.test, commands.test_browser); the Test step runs configured commands only"
		if delegatedSuite != "" {
			reason = withDelegatedSuiteNote(delegatedSuite, "no other test command configured (commands.test_related, commands.test_browser)")
		}
		sctx.Log(reason)
		return &pipeline.StepOutcome{Skipped: true, SkipReason: reason}, nil
	}
	// A run resuming the previous one after the coding agent's fix, whose
	// Test passed there, re-runs tests only when the fix touched a product
	// file, and then only the related unit tests when commands.test_related
	// is configured (section 3 of the plan; browser tests re-run whole until a
	// per-test coverage map exists).
	var resumeEnv []string
	if sctx.Resume.StepPassed(types.StepTest) {
		files, err := fixCommitFiles(sctx)
		if err != nil {
			return nil, fmt.Errorf("list the fix commit's files: %w", err)
		}
		if len(fixCommitProductFiles(sctx, files)) == 0 {
			reason := fmt.Sprintf("carried from run %s: the fix commit changed no product file (documentation or whitespace only)", sctx.Resume.FromRunID)
			sctx.Log(reason)
			return &pipeline.StepOutcome{Skipped: true, SkipReason: reason}, nil
		}
		if related := strings.TrimSpace(sctx.Config.Commands.TestRelated); related != "" && !weak && unitCmd != "" {
			sctx.Log(fmt.Sprintf("resuming run %s: running only the tests related to the fix commit's files", sctx.Resume.FromRunID))
			unitCmd = related
			resumeEnv = stepEnvironmentWith(sctx,
				"NO_MISTAKES_BASE_SHA="+sctx.Resume.PrevHead,
				"NO_MISTAKES_CHANGED_FILES="+strings.Join(files, "\n"),
			)
		}
	}
	if err := ensurePrepared(sctx, s.Name()); err != nil {
		return nil, fmt.Errorf("prepare test dependencies: %w", err)
	}
	if delegatedSuite != "" {
		sctx.Log(fmt.Sprintf("test.mode is weak: full test suite not run locally, delegated to CI: %s", delegatedSuite))
	}

	var commands []testCommand
	if unitCmd != "" {
		env := stepEnvironment(sctx)
		if resumeEnv != nil {
			env = resumeEnv
		} else if weak {
			baseSHA, err := resolveBranchBaseSHA(sctx.Ctx, sctx, sctx.Run.BaseSHA, sctx.Repo.DefaultBranch)
			if err != nil {
				return nil, err
			}
			if env, err = testRelatedEnvironment(sctx, baseSHA); err != nil {
				return nil, fmt.Errorf("list changed files for commands.test_related: %w", err)
			}
		}
		commands = append(commands, testCommand{label: "unit tests", kind: "unit test", cmd: unitCmd, env: env})
	}
	screenshotDir := ""
	if browserCmd != "" {
		screenshotDir = runScreenshotDir(sctx)
		if screenshotDir == "" {
			return nil, fmt.Errorf("the run's evidence directory is not configured, so there is nowhere for commands.test_browser to save screenshots")
		}
		// Empty before every run so the Screenshots step judges exactly what
		// this run's browser tests saved. It is outside the worktree, so a
		// screenshot can never enter the branch.
		if err := os.RemoveAll(screenshotDir); err != nil {
			return nil, fmt.Errorf("clear screenshot directory: %w", err)
		}
		if err := os.MkdirAll(screenshotDir, 0o755); err != nil {
			return nil, fmt.Errorf("create screenshot directory: %w", err)
		}
		commands = append(commands, testCommand{
			label: "browser tests",
			kind:  "browser test",
			cmd:   browserCmd,
			env:   stepEnvironmentWith(sctx, screenshotDirEnv+"="+screenshotDir),
			live:  true,
		})
	}

	findings := Findings{TestedHeadSHA: sctx.Run.HeadSHA, Verdict: types.TestVerdictGo}
	var summaries, outputs []string
	exitCode := 0
	for _, c := range commands {
		sctx.Log(fmt.Sprintf("running %s: %s", c.label, c.cmd))
		output, code, err := runBoundedShellCommand(sctx, c.env, c.cmd)
		if err != nil {
			logConfiguredCommandOutput(sctx, output, types.StepTest)
			if outcome, stepErr, ok := commandTimeoutOutcome(sctx, err); ok {
				return outcome, stepErr
			}
			return nil, fmt.Errorf("run %s command: %w", c.label, err)
		}
		projected := logConfiguredCommandOutput(sctx, output, types.StepTest)
		findings.Tested = append(findings.Tested, c.cmd)
		result, evidence := types.ScenarioResultPass, "exit code 0"
		summary := fmt.Sprintf("%s (`%s`) passed", capitalizeFirst(c.label), c.cmd)
		if code != 0 {
			result, evidence = types.ScenarioResultFail, fmt.Sprintf("exit code %d", code)
			summary = fmt.Sprintf("%s (`%s`) failed with exit code %d", capitalizeFirst(c.label), c.cmd, code)
			findings.Verdict = types.TestVerdictNoGo
			findings.Items = append(findings.Items, Finding{
				Severity:    types.FindingSeverityError,
				Action:      types.ActionAutoFix,
				Category:    types.FindingCategoryTestCommand,
				Description: fmt.Sprintf("configured %s command failed with exit code %d: %s", c.kind, code, c.cmd),
			})
			outputs = append(outputs, projected)
			if exitCode == 0 {
				exitCode = code
			}
		}
		if c.live {
			saved := countScreenshots(screenshotDir)
			summary += fmt.Sprintf(" and saved %d screenshot(s)", saved)
			evidence += fmt.Sprintf("; %d screenshot(s) saved", saved)
		}
		findings.Scenarios = append(findings.Scenarios, types.TestScenario{
			Name:     fmt.Sprintf("%s: %s", c.label, c.cmd),
			Result:   result,
			Live:     c.live,
			Evidence: evidence,
		})
		summaries = append(summaries, summary)
	}
	findings.TestingSummary = withDelegatedSuiteNote(delegatedSuite, strings.Join(summaries, ". ")+".")
	findings.Summary = strings.TrimSpace(strings.Join(outputs, "\n"))

	findingsJSON, err := json.Marshal(findings)
	if err != nil {
		return nil, fmt.Errorf("marshal test findings: %w", err)
	}
	return &pipeline.StepOutcome{
		NeedsApproval: len(findings.Items) > 0,
		Findings:      string(findingsJSON),
		ExitCode:      exitCode,
	}, nil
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
