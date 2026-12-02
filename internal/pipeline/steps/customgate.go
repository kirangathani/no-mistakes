package steps

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/kunchenguid/no-mistakes/internal/config"
	"github.com/kunchenguid/no-mistakes/internal/pipeline"
	"github.com/kunchenguid/no-mistakes/internal/types"
)

// CustomGateStep runs one repository-declared extra check immediately after
// its anchor core step. It can only add a verdict to a run: the executor places
// it after the anchor and no core step consults it. A failed check parks for an
// operator decision, so the gate cannot weaken what the core steps decided.
type CustomGateStep struct {
	Gate config.Gate
}

func (s *CustomGateStep) Name() types.StepName { return s.Gate.StepName() }

func (s *CustomGateStep) Execute(sctx *pipeline.StepContext) (*pipeline.StepOutcome, error) {
	if err := assertPipelineHeadContinuity(sctx, s.Name()); err != nil {
		return nil, err
	}
	return s.executeCommand(sctx)
}

func (s *CustomGateStep) executeCommand(sctx *pipeline.StepContext) (*pipeline.StepOutcome, error) {
	command := strings.TrimSpace(s.Gate.Command)
	sctx.Log(fmt.Sprintf("running gate %q: %s", s.Gate.Name, command))
	output, exitCode, err := runStepShellCommand(sctx, command)
	if err != nil {
		logConfiguredCommandOutput(sctx, output, s.Name())
		if outcome, stepErr, ok := commandTimeoutOutcome(sctx, err); ok {
			return outcome, stepErr
		}
		return nil, fmt.Errorf("run gate %q command: %w", s.Gate.Name, err)
	}
	if exitCode == 0 {
		return &pipeline.StepOutcome{}, nil
	}

	projectedOutput := logConfiguredCommandOutput(sctx, output, s.Name())
	findings := Findings{
		Items: []Finding{{
			Severity:    "error",
			Description: fmt.Sprintf("gate %q failed with exit code %d", s.Gate.Name, exitCode),
			Action:      types.ActionAskUser,
		}},
		Summary: projectedOutput,
		Tested:  []string{command},
	}
	findingsJSON, _ := json.Marshal(findings)
	return &pipeline.StepOutcome{
		NeedsApproval: true,
		Findings:      string(findingsJSON),
		ExitCode:      exitCode,
	}, nil
}
