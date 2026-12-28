package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/kunchenguid/no-mistakes/internal/decisions"
	"github.com/kunchenguid/no-mistakes/internal/pipeline"
)

func newAxiDecisionsCmd() *cobra.Command {
	var runID string
	cmd := &cobra.Command{
		Use:   "decisions",
		Short: "Print the decisions the intent step found in the conversation, as --decisions JSON Lines",
		Long: "Print, as JSON Lines in the shape `axi run --decisions` accepts, the decisions the intent step found in the captured conversation that the run's decisions record lacks. " +
			"Each line has a stable key, the quote, and the role (captain or dispatcher) of the turn it came from. " +
			"Append the lines to the decisions file to keep them: a decision whose key the record already holds is never printed or added twice. " +
			"Output is readable as soon as the intent step ends; it prints nothing when there is nothing to add.",
		Args:          cobra.NoArgs,
		SilenceErrors: true,
		SilenceUsage:  true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runAxiDecisions(cmd, runID)
		},
	}
	cmd.Flags().StringVar(&runID, "run", "", "run ID (default: current branch's active or most recent)")
	return cmd
}

// runAxiDecisions is a read-only query: it emits no telemetry and changes
// nothing. It prints only additions whose key the run's own record lacks and
// the caller has not withdrawn, so appending its output to the record never
// repeats a key and never brings back one the caller removed.
func runAxiDecisions(cmd *cobra.Command, runID string) error {
	env, err := openAxiQueryEnv(runID)
	if err != nil {
		return emitError(cmd, 1, err.Error(), repoInitHelp(err)...)
	}
	defer env.close()

	branch, branchErr := currentBranchForRunResolve(cmd.Context())
	if branchErr != nil && runID == "" {
		return emitError(cmd, 1, branchErr.Error())
	}
	run, _, err := resolveRun(env, runID, branch)
	if err != nil {
		return emitError(cmd, 1, err.Error())
	}
	if run == nil {
		if runID != "" {
			return emitError(cmd, 1, fmt.Sprintf("run %q not found", runID))
		}
		return emitError(cmd, 1, "no run found for this branch to read decisions from", startRunHelp())
	}
	// The run's list is its record then the additions the caller neither
	// holds nor has withdrawn (pipeline.LoadRunDecisions): what follows the
	// record is exactly what is left to hand back.
	list, err := pipeline.LoadRunDecisions(env.d, run.ID)
	if err != nil {
		return emitError(cmd, 1, err.Error())
	}
	recorded := map[string]bool{}
	if body, supplied, err := env.d.GetRunDecisions(run.ID); err != nil {
		return emitError(cmd, 1, err.Error())
	} else if supplied {
		rec, err := decisions.Parse([]byte(body))
		if err != nil {
			return emitError(cmd, 1, fmt.Sprintf("read run %s decisions: %v", run.ID, err))
		}
		for _, d := range rec.Items {
			recorded[d.Key] = true
		}
	}
	var out decisions.Record
	if list != nil {
		for _, d := range list.Items {
			if !recorded[d.Key] {
				out.Items = append(out.Items, d)
			}
		}
	}
	_, err = cmd.OutOrStdout().Write(out.Encode())
	return err
}
