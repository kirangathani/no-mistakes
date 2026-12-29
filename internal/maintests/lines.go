package maintests

import (
	"encoding/json"
	"fmt"

	"github.com/kunchenguid/no-mistakes/internal/db"
	"github.com/kunchenguid/no-mistakes/internal/types"
)

// Line is one line `axi main-tests` prints, and what the PR body and
// firstmate read: the record, one old test, or one approved override.
type Line struct {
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

// Lines reads a run's record and approved overrides. An override is approved
// by the reviewer's approved verdict, or by the captain when the run's Review
// completed by a human approving its gate over a rejected or ask-captain one.
func Lines(d *db.DB, run *db.Run) ([]Line, error) {
	raw, err := d.GetMainTestRecord(run.ID)
	if err != nil {
		return nil, err
	}
	if raw == "" {
		return []Line{{Type: "record", RunID: run.ID, Head: run.HeadSHA, Note: "this run's Test step stored no record of main's old tests"}}, nil
	}
	var rec Record
	if err := json.Unmarshal([]byte(raw), &rec); err != nil {
		return nil, fmt.Errorf("read run %s main-test record: %w", run.ID, err)
	}
	passed := rec.BranchTestsPassed
	out := []Line{{Type: "record", RunID: run.ID, Head: rec.Head, BaseTip: rec.BaseTip, RanIn: rec.RunID, BranchTestsPassed: &passed, Note: rec.Note}}
	for _, t := range rec.Tests {
		out = append(out, Line{Type: "old-test", RunID: run.ID, Head: rec.Head, BaseTip: rec.BaseTip, RanIn: rec.RunID,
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
		out = append(out, Line{Type: "override", RunID: run.ID, Head: rec.Head, BaseTip: rec.BaseTip, RanIn: rec.RunID,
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
