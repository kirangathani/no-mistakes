package steps

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/kunchenguid/no-mistakes/internal/pipeline"
	"github.com/kunchenguid/no-mistakes/internal/types"
)

// commandTimeoutOutcome turns a configured command cut off by command_timeout
// into an incomplete park: approval is refused and retry runs it again
// (pipeline.HasCommandTimeout). When the same command already timed out in
// this step's previous round - the retry timed out too - it fails the step as
// an infrastructure problem instead (NM-G4). ok is false for any other error.
func commandTimeoutOutcome(sctx *pipeline.StepContext, err error) (outcome *pipeline.StepOutcome, stepErr error, ok bool) {
	var timeout *pipeline.CommandTimeoutError
	if !errors.As(err, &timeout) {
		return nil, nil, false
	}
	if previousRoundTimedOut(sctx, timeout.Command) {
		return nil, fmt.Errorf("infrastructure problem: %s timed out twice (command_timeout %s); this is not a code failure - fix the environment or raise command_timeout, then re-attach", timeout.Command, timeout.Timeout), true
	}
	findings := Findings{
		Summary: fmt.Sprintf("command timed out after %s", timeout.Timeout),
		Items: []Finding{{
			ID:          pipeline.CommandTimeoutFindingID,
			Severity:    types.FindingSeverityError,
			Action:      types.ActionAskUser,
			Check:       timeout.Command,
			Description: fmt.Sprintf("%s ran past command_timeout (%s), so its result is incomplete - neither a pass nor a fail. Respond with retry to run it again; a second timeout stops the run as an infrastructure problem.", timeout.Command, timeout.Timeout),
		}},
	}
	encoded, _ := json.Marshal(findings)
	return &pipeline.StepOutcome{NeedsApproval: true, Findings: string(encoded)}, nil, true
}

func previousRoundTimedOut(sctx *pipeline.StepContext, command string) bool {
	if sctx.DB == nil || sctx.StepResultID == "" {
		return false
	}
	rounds, err := sctx.DB.GetRoundsByStep(sctx.StepResultID)
	if err != nil || len(rounds) == 0 || rounds[len(rounds)-1].FindingsJSON == nil {
		return false
	}
	previous, err := types.ParseFindingsJSON(*rounds[len(rounds)-1].FindingsJSON)
	if err != nil {
		return false
	}
	for _, item := range previous.Items {
		if item.ID == pipeline.CommandTimeoutFindingID && item.Check == command {
			return true
		}
	}
	return false
}
