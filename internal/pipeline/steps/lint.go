package steps

import (
	"encoding/json"
	"fmt"
	"runtime"
	"strings"

	"github.com/kunchenguid/no-mistakes/internal/pipeline"
	"github.com/kunchenguid/no-mistakes/internal/types"
)

// lintFilesPlaceholder in commands.lint is replaced with the files to check.
const lintFilesPlaceholder = "{files}"

// LintStep runs the repository's configured lint commands and nothing else.
// Lint is purely deterministic: no agent lints, formats, or fixes anything.
//
// It has two prongs, run mechanically in this order:
//  1. commands.lint_program, the whole-program check (a type check, say), on
//     all code. A failure FAILS the run and the per-file prong does not run,
//     because the coding agent's fix may touch files that prong would then
//     have to check again. It always runs whole: it has no partial result.
//  2. the per-file prong: commands.lint, on the branch's changed files when it
//     names {files} (in batches, with a results ledger - batch_ledger.go),
//     and commands.format as a check. A failure parks for the coding agent.
//
// The formatter is a check, never a writer: when commands.format would change
// a file, Lint restores the worktree and parks naming the files, and the
// coding agent formats, commits, and re-attaches. No Mistakes never commits
// formatter output.
type LintStep struct{}

func (s *LintStep) Name() types.StepName { return types.StepLint }

func (s *LintStep) Execute(sctx *pipeline.StepContext) (*pipeline.StepOutcome, error) {
	if err := assertPipelineHeadContinuity(sctx, s.Name()); err != nil {
		return nil, err
	}
	programCmd := strings.TrimSpace(sctx.Config.Commands.LintProgram)
	filesCmd := strings.TrimSpace(sctx.Config.Commands.Lint)
	formatCmd := strings.TrimSpace(sctx.Config.Commands.Format)
	if programCmd == "" && filesCmd == "" && formatCmd == "" {
		reason := "no lint command configured (commands.lint_program, commands.lint, commands.format); lint runs configured commands only"
		sctx.Log(reason)
		return &pipeline.StepOutcome{Skipped: true, SkipReason: reason}, nil
	}
	if err := ensurePrepared(sctx, s.Name()); err != nil {
		return nil, fmt.Errorf("prepare lint dependencies: %w", err)
	}

	if programCmd != "" {
		sctx.Log(fmt.Sprintf("running whole-program lint: %s", programCmd))
		output, exitCode, err := runStepShellCommand(sctx, programCmd)
		if err != nil {
			logConfiguredCommandOutput(sctx, output, types.StepLint)
			if outcome, stepErr, ok := commandTimeoutOutcome(sctx, err); ok {
				return outcome, stepErr
			}
			return nil, fmt.Errorf("run whole-program lint command: %w", err)
		}
		projected := logConfiguredCommandOutput(sctx, output, types.StepLint)
		if exitCode != 0 {
			return nil, fmt.Errorf("whole-program lint (%s) failed with exit code %d, so the per-file lint did not run: fix it, commit, and re-attach\n%s", programCmd, exitCode, projected)
		}
		sctx.Log("whole-program lint passed")
	}

	var items []Finding
	var summaries []string
	exitCode := 0
	if filesCmd != "" {
		outcome, failure, err := runPerFileLint(sctx, filesCmd)
		if outcome != nil || err != nil {
			return outcome, err
		}
		if failure != nil {
			items = append(items, failure.finding)
			summaries = append(summaries, failure.summary)
			exitCode = failure.exitCode
		}
	}
	if formatCmd != "" {
		outcome, finding, err := checkFormatting(sctx, formatCmd)
		if outcome != nil || err != nil {
			return outcome, err
		}
		if finding != nil {
			items = append(items, *finding)
			if exitCode == 0 {
				exitCode = 1
			}
		}
	}
	if len(items) > 0 {
		findingsJSON, _ := json.Marshal(Findings{Items: items, Summary: strings.Join(summaries, "\n\n")})
		return &pipeline.StepOutcome{
			NeedsApproval: true,
			Findings:      string(findingsJSON),
			ExitCode:      exitCode,
		}, nil
	}

	sctx.Log("lint passed")
	return &pipeline.StepOutcome{}, nil
}

// lintFailure is the per-file prong's failure, folded into the step's findings.
type lintFailure struct {
	finding  Finding
	summary  string
	exitCode int
}

// runPerFileLint runs commands.lint. A command naming {files} runs in batches
// over the branch's changed files with a results ledger; one that does not
// runs once. outcome is a timeout park.
func runPerFileLint(sctx *pipeline.StepContext, filesCmd string) (*pipeline.StepOutcome, *lintFailure, error) {
	if !strings.Contains(filesCmd, lintFilesPlaceholder) {
		sctx.Log(fmt.Sprintf("running per-file lint: %s", filesCmd))
		output, exitCode, err := runStepShellCommand(sctx, filesCmd)
		if err != nil {
			logConfiguredCommandOutput(sctx, output, types.StepLint)
			if outcome, stepErr, ok := commandTimeoutOutcome(sctx, err); ok {
				return outcome, nil, stepErr
			}
			return nil, nil, fmt.Errorf("run lint command: %w", err)
		}
		projected := logConfiguredCommandOutput(sctx, output, types.StepLint)
		if exitCode == 0 {
			return nil, nil, nil
		}
		return nil, &lintFailure{
			finding:  Finding{Severity: "warning", Description: fmt.Sprintf("linter found issues (exit code %d)", exitCode)},
			summary:  projected,
			exitCode: exitCode,
		}, nil
	}

	universe, err := lintTargetFiles(sctx)
	if err != nil {
		return nil, nil, err
	}
	if len(universe) == 0 {
		sctx.Log("per-file lint: no changed files to check")
		return nil, nil, nil
	}
	ledger := startLedger(sctx, types.StepLint, ledgerKeyLint, universe, resumeScope(sctx), sctx.Resume.StepPassed(types.StepLint))
	todo := ledger.unfinished(universe)
	if len(todo) < len(universe) {
		sctx.Log(fmt.Sprintf("per-file lint: %d of %d changed file(s) already have a result; checking the other %d", len(universe)-len(todo), len(universe), len(todo)))
	}
	if len(todo) > 0 {
		sctx.Log(fmt.Sprintf("running per-file lint: %s", filesCmd))
		cmd := batchedCommand{step: types.StepLint, key: ledgerKeyLint, label: "per-file lint", template: filesCmd, env: stepEnvironment(sctx)}
		if outcome, err := runBatches(sctx, cmd, ledger, todo); outcome != nil || err != nil {
			return outcome, nil, err
		}
	}
	failed := ledger.failedFiles()
	if len(failed) == 0 {
		return nil, nil, nil
	}
	exitCode := 1
	if len(ledger.Failures) > 0 {
		exitCode = ledger.Failures[0].ExitCode
	}
	return nil, &lintFailure{
		finding: Finding{
			Severity:    "warning",
			Description: fmt.Sprintf("linter found issues in %d file(s): %s", len(failed), summarizePaths(failed)),
		},
		summary:  ledger.failureSummary(types.StepLint),
		exitCode: exitCode,
	}, nil
}

// lintTargetFiles is what {files} can expand to: the branch's changed files
// that still exist, against its merge base with the base branch. Which of
// them run is the ledger's call (startLedger): a resumed run re-checks only
// the fix's files and the files without a pass in the previous run.
func lintTargetFiles(sctx *pipeline.StepContext) ([]string, error) {
	baseSHA, err := resolveBranchBaseSHA(sctx.Ctx, sctx, sctx.Run.BaseSHA, sctx.Repo.DefaultBranch)
	if err != nil {
		return nil, err
	}
	out, err := stepGitRunRaw(sctx, "diff", "--name-only", "-z", "--no-renames", "--diff-filter=d", baseSHA+".."+sctx.Run.HeadSHA)
	if err != nil {
		return nil, fmt.Errorf("list changed files for lint: %w", err)
	}
	return changedPathList(out), nil
}

// resumeScope is the coding agent's fix files when this run resumes the
// previous one, else nil.
func resumeScope(sctx *pipeline.StepContext) []string {
	if sctx.Resume == nil {
		return nil
	}
	return sctx.Resume.ScopeFiles
}

// startLedger returns this run's ledger for a batched command. A retry within
// the run reuses the ledger it already has. A fresh ledger of a resumed run
// carries the previous run's passes for files the fix did not touch, or, when
// the previous run recorded no ledger but passed the step (prevPassed), every
// untouched file. Otherwise every file runs.
func startLedger(sctx *pipeline.StepContext, step types.StepName, key string, universe, touched []string, prevPassed bool) *commandLedger {
	if l := loadCommandLedger(sctx, sctx.Run.ID, step, key, sctx.Run.HeadSHA); l != nil {
		if sctx.Interruptions > 0 {
			// The network dropped during the attempt that recorded these
			// failures, so they may be its doing: run them again.
			l.forgetFailures()
		}
		return l
	}
	l := newCommandLedger(sctx.Run.HeadSHA)
	if sctx.Resume != nil {
		if prev := loadCommandLedger(sctx, sctx.Resume.FromRunID, step, key, sctx.Resume.PrevHead); prev != nil {
			if n := l.carryFrom(prev, sctx.Resume.FromRunID, universe, touched); n > 0 {
				sctx.Log(fmt.Sprintf("resuming run %s: %d file(s) keep their pass from it (the fix did not touch them)", sctx.Resume.FromRunID, n))
			}
		} else if prevPassed {
			if n := l.carryAll(sctx.Resume.FromRunID, universe, touched); n > 0 {
				sctx.Log(fmt.Sprintf("resuming run %s: %d file(s) keep its pass (the fix did not touch them)", sctx.Resume.FromRunID, n))
			}
		}
	}
	l.save(sctx, step, key)
	return l
}

// shellQuoteAll renders paths as one shell word each for the shell that runs
// configured commands (runShellCommandWithProcessEnv): sh on POSIX, cmd.exe on
// Windows, where a file name cannot contain a double quote.
func shellQuoteAll(paths []string) string {
	quoted := make([]string, len(paths))
	for i, p := range paths {
		if runtime.GOOS == "windows" {
			quoted[i] = `"` + p + `"`
		} else {
			quoted[i] = "'" + strings.ReplaceAll(p, "'", `'\''`) + "'"
		}
	}
	return strings.Join(quoted, " ")
}
