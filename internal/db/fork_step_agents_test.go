package db

import (
	"path/filepath"
	"testing"
)

// An existing database that predates step_agents gains the table on open, and
// its old runs simply have no row.
func TestOpenAddsStepAgentsToAnOldDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.sqlite")
	d, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	repo, err := d.InsertRepo("/work/repo", "https://example.com/repo.git", "main")
	if err != nil {
		t.Fatal(err)
	}
	run, err := d.InsertRun(repo.ID, "feature", "head-1", "base")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.sql.Exec(`DROP TABLE step_agents`); err != nil {
		t.Fatal(err)
	}
	d.Close()

	d, err = Open(path)
	if err != nil {
		t.Fatalf("reopen old database: %v", err)
	}
	defer d.Close()
	if row, err := d.GetStepAgent(run.ID, "review"); err != nil || row != nil {
		t.Fatalf("old run row = %+v, err = %v; want none", row, err)
	}
	if err := d.RecordStepAgentLaunch(run.ID, "review", "opus", ""); err != nil {
		t.Fatalf("write after migration: %v", err)
	}
}

func TestStepAgentsModeAndLaunchKeepEachOthersColumns(t *testing.T) {
	d := openTestDB(t)
	repo, _ := d.InsertRepo("/work/repo", "https://example.com/repo.git", "main")
	run, _ := d.InsertRun(repo.ID, "feature", "head-1", "base")

	// Council chosen before its planner: no reviewers, no model yet.
	if err := d.SetStepAgentMode(run.ID, "review", StepAgentCouncil, nil); err != nil {
		t.Fatal(err)
	}
	row, _ := d.GetStepAgent(run.ID, "review")
	if row.Mode != StepAgentCouncil || row.Reviewers != nil || row.Model != nil || row.Effort != nil {
		t.Fatalf("council before planning = %+v", row)
	}
	// The planner launches: the model lands, the mode stays.
	if err := d.RecordStepAgentLaunch(run.ID, "review", "opus", "high"); err != nil {
		t.Fatal(err)
	}
	four := 4
	if err := d.SetStepAgentMode(run.ID, "review", StepAgentCouncil, &four); err != nil {
		t.Fatal(err)
	}
	row, _ = d.GetStepAgent(run.ID, "review")
	if row.Mode != StepAgentCouncil || *row.Reviewers != 4 || *row.Model != "opus" || *row.Effort != "high" {
		t.Fatalf("council after plan = %+v", row)
	}
	// A launch with no known effort stores NULL, never "".
	if err := d.RecordStepAgentLaunch(run.ID, "review", "opus", ""); err != nil {
		t.Fatal(err)
	}
	if row, _ = d.GetStepAgent(run.ID, "review"); row.Effort != nil {
		t.Fatalf("unknown effort = %q, want NULL", *row.Effort)
	}
	// A first launch on a step makes it single with one reviewer.
	if err := d.RecordStepAgentLaunch(run.ID, "document", "", ""); err != nil {
		t.Fatal(err)
	}
	row, _ = d.GetStepAgent(run.ID, "document")
	if row.Mode != StepAgentSingle || *row.Reviewers != 1 || row.Model != nil {
		t.Fatalf("first launch = %+v", row)
	}
}
