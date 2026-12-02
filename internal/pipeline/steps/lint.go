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
//     have to check again.
//  2. commands.lint, the per-file check, on the branch's changed files when it
//     names {files}. A failure parks for the coding agent.
type LintStep struct{}

func (s *LintStep) Name() types.StepName { return types.StepLint }

func (s *LintStep) Execute(sctx *pipeline.StepContext) (*pipeline.StepOutcome, error) {
	if err := assertPipelineHeadContinuity(sctx, s.Name()); err != nil {
		return nil, err
	}
	programCmd := strings.TrimSpace(sctx.Config.Commands.LintProgram)
	filesCmd := strings.TrimSpace(sctx.Config.Commands.Lint)
	if programCmd == "" && filesCmd == "" {
		reason := "no lint command configured (commands.lint_program, commands.lint); lint runs configured commands only"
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
	if filesCmd == "" {
		return &pipeline.StepOutcome{}, nil
	}

	cmd := filesCmd
	if strings.Contains(cmd, lintFilesPlaceholder) {
		files, err := lintTargetFiles(sctx)
		if err != nil {
			return nil, err
		}
		if len(files) == 0 {
			sctx.Log("per-file lint: no changed files to check")
			return &pipeline.StepOutcome{}, nil
		}
		cmd = strings.ReplaceAll(cmd, lintFilesPlaceholder, shellQuoteAll(files))
	}
	sctx.Log(fmt.Sprintf("running per-file lint: %s", filesCmd))
	output, exitCode, err := runStepShellCommand(sctx, cmd)
	if err != nil {
		logConfiguredCommandOutput(sctx, output, types.StepLint)
		if outcome, stepErr, ok := commandTimeoutOutcome(sctx, err); ok {
			return outcome, stepErr
		}
		return nil, fmt.Errorf("run lint command: %w", err)
	}
	projectedOutput := logConfiguredCommandOutput(sctx, output, types.StepLint)
	if exitCode != 0 {
		findings := Findings{
			Items: []Finding{{
				Severity:    "warning",
				Description: fmt.Sprintf("linter found issues (exit code %d)", exitCode),
			}},
			Summary: projectedOutput,
		}
		findingsJSON, _ := json.Marshal(findings)
		return &pipeline.StepOutcome{
			NeedsApproval: true,
			Findings:      string(findingsJSON),
			ExitCode:      exitCode,
		}, nil
	}

	sctx.Log("lint passed")
	return &pipeline.StepOutcome{}, nil
}

// lintTargetFiles is what {files} expands to: the branch's changed files that
// still exist, against its merge base with the base branch. A run resuming the
// previous one after the coding agent's fix (pipeline.ResumeContext) whose
// lint passed there checks only the fix commit's files; when the previous lint
// failed, it checks every changed file again, because which files failed is
// not recorded.
func lintTargetFiles(sctx *pipeline.StepContext) ([]string, error) {
	baseSHA, err := resolveBranchBaseSHA(sctx.Ctx, sctx, sctx.Run.BaseSHA, sctx.Repo.DefaultBranch)
	if err != nil {
		return nil, err
	}
	if sctx.Resume.StepPassed(types.StepLint) {
		sctx.Log(fmt.Sprintf("resuming run %s: per-file lint checks only the fix commit's files", sctx.Resume.FromRunID))
		baseSHA = sctx.Resume.PrevHead
	}
	out, err := stepGitRunRaw(sctx, "diff", "--name-only", "-z", "--no-renames", "--diff-filter=d", baseSHA+".."+sctx.Run.HeadSHA)
	if err != nil {
		return nil, fmt.Errorf("list changed files for lint: %w", err)
	}
	return changedPathList(out), nil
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
