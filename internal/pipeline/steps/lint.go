package steps

import (
	"encoding/json"
	"fmt"

	"github.com/kunchenguid/no-mistakes/internal/pipeline"
	"github.com/kunchenguid/no-mistakes/internal/types"
)

// LintStep runs the repository's configured lint command and nothing else.
// Lint is purely deterministic: no agent lints, formats, or fixes anything. A
// failure parks for the coding agent, which fixes, commits, and re-attaches.
type LintStep struct{}

func (s *LintStep) Name() types.StepName { return types.StepLint }

func (s *LintStep) Execute(sctx *pipeline.StepContext) (*pipeline.StepOutcome, error) {
	if err := assertPipelineHeadContinuity(sctx, s.Name()); err != nil {
		return nil, err
	}
	lintCmd := sctx.Config.Commands.Lint
	if lintCmd == "" {
		reason := "no lint command configured (commands.lint); lint runs configured commands only"
		sctx.Log(reason)
		return &pipeline.StepOutcome{Skipped: true, SkipReason: reason}, nil
	}

	// Run configured lint command after the run-scoped dependency preparation.
	if err := ensurePrepared(sctx, s.Name()); err != nil {
		return nil, fmt.Errorf("prepare lint dependencies: %w", err)
	}
	sctx.Log(fmt.Sprintf("running linter: %s", lintCmd))
	output, exitCode, err := runStepShellCommand(sctx, lintCmd)
	if err != nil {
		logConfiguredCommandOutput(sctx, output, types.StepLint)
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
