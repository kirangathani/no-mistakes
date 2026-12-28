package cli

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/kunchenguid/no-mistakes/internal/db"
	"github.com/kunchenguid/no-mistakes/internal/maintests"
	"github.com/kunchenguid/no-mistakes/internal/types"
	toon "github.com/toon-format/toon-go"
)

func newAxiMainTestsCmd() *cobra.Command {
	var runID string
	cmd := &cobra.Command{
		Use:   "main-tests",
		Short: "Print main's old tests the run ran and its approved overrides, as JSON Lines",
		Long: "Print, as JSON Lines, the record of main's old tests the run's Test step ran against the branch, and the overrides its Review approved. " +
			"The first line (type record) names the run, the head and the base tip the record holds for, and whether the branch's own tests passed. " +
			"Each following line is one old test (type old-test: file, name, status pass|failing|missing|fails-on-main|skipped|not-run, main_blob) or one approved override (type override: the override, the reviewer's reason, approved_by reviewer or captain). " +
			"Every line repeats head and base_tip. A run whose Test stored no record prints only the record line with note set. " +
			"See docs/src/content/docs/concepts/main-tests.md.",
		Args:          cobra.NoArgs,
		SilenceErrors: true,
		SilenceUsage:  true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runAxiMainTests(cmd, runID)
		},
	}
	cmd.Flags().StringVar(&runID, "run", "", "run ID (default: current branch's active or most recent)")
	return cmd
}

type mainTestsLine struct {
	Type              string `json:"type"`
	RunID             string `json:"run_id"`
	Head              string `json:"head"`
	BaseTip           string `json:"base_tip"`
	RanIn             string `json:"ran_in,omitempty"`
	BranchTestsPassed *bool  `json:"branch_tests_passed,omitempty"`
	Note              string `json:"note,omitempty"`
	File              string `json:"file,omitempty"`
	Name              string `json:"name,omitempty"`
	Status            string `json:"status,omitempty"`
	MainBlob          string `json:"main_blob,omitempty"`
	BranchFile        string `json:"branch_file,omitempty"`
	Browser           bool   `json:"browser,omitempty"`
	Detail            string `json:"detail,omitempty"`
	Reason            string `json:"reason,omitempty"`
	Decision          string `json:"decision,omitempty"`
	Task              string `json:"task,omitempty"`
	ReviewReason      string `json:"review_reason,omitempty"`
	ApprovedBy        string `json:"approved_by,omitempty"`
}

// runAxiMainTests is a read-only query: it emits no telemetry and changes
// nothing.
func runAxiMainTests(cmd *cobra.Command, runID string) error {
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
		return emitError(cmd, 1, "no run found for this branch", startRunHelp())
	}
	lines, err := mainTestsLines(env.d, run)
	if err != nil {
		return emitError(cmd, 1, err.Error())
	}
	var b strings.Builder
	for _, l := range lines {
		raw, _ := json.Marshal(l)
		b.Write(raw)
		b.WriteByte('\n')
	}
	_, err = cmd.OutOrStdout().Write([]byte(b.String()))
	return err
}

func mainTestsLines(d *db.DB, run *db.Run) ([]mainTestsLine, error) {
	raw, err := d.GetMainTestRecord(run.ID)
	if err != nil {
		return nil, err
	}
	if raw == "" {
		return []mainTestsLine{{Type: "record", RunID: run.ID, Head: run.HeadSHA, Note: "this run's Test step stored no record of main's old tests"}}, nil
	}
	var rec maintests.Record
	if err := json.Unmarshal([]byte(raw), &rec); err != nil {
		return nil, fmt.Errorf("read run %s main-test record: %w", run.ID, err)
	}
	passed := rec.BranchTestsPassed
	out := []mainTestsLine{{Type: "record", RunID: run.ID, Head: rec.Head, BaseTip: rec.BaseTip, RanIn: rec.RunID, BranchTestsPassed: &passed, Note: rec.Note}}
	for _, t := range rec.Tests {
		out = append(out, mainTestsLine{Type: "old-test", RunID: run.ID, Head: rec.Head, BaseTip: rec.BaseTip, RanIn: rec.RunID,
			File: t.File, Name: t.Name, Status: t.Status, MainBlob: t.MainBlob, BranchFile: t.BranchFile, Browser: t.Browser, Detail: t.Detail})
	}
	verdicts, err := d.MainTestVerdicts(run.ID)
	if err != nil {
		return nil, err
	}
	byTest := map[string]db.MainTestVerdict{}
	for _, v := range verdicts {
		byTest[v.File+"\x00"+v.Name] = v
	}
	captain, err := reviewApprovedByHuman(d, run.ID)
	if err != nil {
		return nil, err
	}
	for _, t := range rec.Overridden() {
		v, ok := byTest[t.File+"\x00"+t.Name]
		if !ok || v.MainBlob != t.MainBlob {
			continue
		}
		by := ""
		switch {
		case v.Verdict == db.MainTestVerdictApproved:
			by = "reviewer"
		case captain:
			by = "captain"
		default:
			continue
		}
		o := t.Override
		out = append(out, mainTestsLine{Type: "override", RunID: run.ID, Head: rec.Head, BaseTip: rec.BaseTip, RanIn: rec.RunID,
			File: o.File, Name: o.Name, Status: o.Status, MainBlob: o.MainBlob, Reason: o.Reason, Decision: o.Decision, Task: o.Task,
			ReviewReason: v.Reason, ApprovedBy: by})
	}
	return out, nil
}

// reviewApprovedByHuman reports whether the run's Review completed by a
// human approving its gate over the findings, which is how the captain
// settles an ask-captain or rejected override.
func reviewApprovedByHuman(d *db.DB, runID string) (bool, error) {
	steps, err := d.GetStepsByRun(runID)
	if err != nil {
		return false, err
	}
	for _, s := range steps {
		if s.StepName != types.StepReview || s.Status != types.StepStatusCompleted {
			continue
		}
		rounds, err := d.GetRoundsByStep(s.ID)
		if err != nil {
			return false, err
		}
		for _, r := range rounds {
			if r.SelectionSource != nil && *r.SelectionSource == db.RoundSelectionSourceUserDeclined {
				return true, nil
			}
		}
	}
	return false, nil
}

type oldMainTestRow struct {
	File     string `toon:"file"`
	Name     string `toon:"name"`
	Status   string `toon:"status"`
	MainBlob string `toon:"main_blob"`
}

// oldMainTestsStop returns the old tests a run stopped on when its Test step
// failed with maintests.Flag: findings that are old-main-test items and
// nothing else. Only that code path writes such a payload.
func oldMainTestsStop(rv runView) ([]oldMainTestRow, bool) {
	if rv.Status != string(types.RunFailed) {
		return nil, false
	}
	for _, s := range rv.Steps {
		if s.Name != string(types.StepTest) || s.Status != string(types.StepStatusFailed) || s.FindingsJSON == "" {
			continue
		}
		f, err := types.ParseFindingsJSON(s.FindingsJSON)
		if err != nil || len(f.Items) == 0 {
			return nil, false
		}
		for _, it := range f.Items {
			if it.Category != types.FindingCategoryOldMainTest {
				return nil, false
			}
		}
		var rows []oldMainTestRow
		for _, t := range f.MainTests {
			if maintests.Counted(t) && t.Override == nil {
				rows = append(rows, oldMainTestRow{File: t.File, Name: t.Name, Status: t.Status, MainBlob: t.MainBlob})
			}
		}
		return rows, true
	}
	return nil, false
}

// oldMainTestsFields are the fields and protocol printed with the
// maintests.Flag outcome.
func oldMainTestsFields(rows []oldMainTestRow) []toon.Field {
	return []toon.Field{
		{Key: "old_main_tests", Value: rows},
		{Key: "help", Value: maintests.Protocol()},
	}
}
