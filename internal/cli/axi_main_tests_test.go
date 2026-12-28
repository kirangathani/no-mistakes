package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/kunchenguid/no-mistakes/internal/db"
	"github.com/kunchenguid/no-mistakes/internal/ipc"
	"github.com/kunchenguid/no-mistakes/internal/maintests"
	"github.com/kunchenguid/no-mistakes/internal/types"
)

func stoppedTestFindings(t *testing.T, category string) string {
	t.Helper()
	raw, err := json.Marshal(types.Findings{
		Items:     []types.Finding{{Severity: "error", Action: "auto-fix", Category: category, File: "tests/x.test.ts", Description: "d"}},
		MainTests: []types.MainTest{{File: "tests/x.test.ts", Name: "one construct", Status: "missing", MainBlob: strings.Repeat("a", 40)}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func renderFailedRun(t *testing.T, findings string) string {
	t.Helper()
	run := &ipc.RunInfo{ID: "run-1", Branch: "feature/x", Status: types.RunFailed, HeadSHA: "abcdef1234567890", Error: strptr("step test failed: " + maintests.Flag + ": ..."),
		Steps: []ipc.StepResultInfo{{StepName: types.StepTest, Status: types.StepStatusFailed, FindingsJSON: &findings}}}
	var out bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetOut(&out)
	var exit *exitError
	if err := renderDriveResult(cmd, run, false); err != nil && !errors.As(err, &exit) {
		t.Fatal(err)
	}
	return out.String()
}

// The flag and the whole protocol are printed exactly when the Test step
// stopped on old main tests alone; a branch-test failure never gets them.
func TestAxiRun_OldMainTestsOnlyCarriesTheFlagAndTheProtocol(t *testing.T) {
	out := renderFailedRun(t, stoppedTestFindings(t, types.FindingCategoryOldMainTest))
	for _, want := range []string{"outcome: " + maintests.Flag, "one construct", strings.Repeat("a", 40), "--main-test-overrides", "goes straight to Review", `failing|missing`} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	other := renderFailedRun(t, stoppedTestFindings(t, types.FindingCategoryTestCommand))
	if strings.Contains(other, "outcome: "+maintests.Flag) || strings.Contains(other, "--main-test-overrides") {
		t.Fatalf("a branch-test failure got the flag:\n%s", other)
	}
}

func TestMainTestOverridesPushOption(t *testing.T) {
	c := runCaptures{overridesID: "01ARZ3NDEKTSV4RRFFQ69G5FAV"}
	if id, err := parseMainTestOverridesPushOptions(c.pushOptions()); err != nil || id != c.overridesID {
		t.Fatalf("round trip = %q, %v", id, err)
	}
	if _, err := parseMainTestOverridesPushOptions([]string{mainTestOverridesPushOptionPrefix + "nope"}); err == nil {
		t.Fatal("accepted an invalid capture ID")
	}
	if _, err := parseMainTestOverridesPushOptions(append(c.pushOptions(), c.pushOptions()...)); err == nil {
		t.Fatal("accepted a duplicate")
	}
}

// axi main-tests prints the record, every old test and only approved
// overrides, each with the head and base tip.
func TestAxiMainTests_PrintsTheRecordAsJSONLines(t *testing.T) {
	_, _, database, repo := setupAxiQueryRepo(t)
	r, err := database.InsertRun(repo.ID, "feature/x", "head1", "base")
	if err != nil {
		t.Fatal(err)
	}
	blob := strings.Repeat("a", 40)
	ov := func(n string) *types.MainTestOverride {
		return &types.MainTestOverride{File: "t.test.ts", Name: n, Status: "failing", MainBlob: blob, Reason: "outdated", Decision: "k"}
	}
	rec := maintests.Record{Version: 1, RunID: r.ID, Head: "head1", BaseTip: "tip1", BranchTestsPassed: true, Tests: []types.MainTest{
		{File: "t.test.ts", Name: "kept", Status: "pass", MainBlob: blob},
		{File: "t.test.ts", Name: "approved one", Status: "failing", MainBlob: blob, Override: ov("approved one")},
		{File: "t.test.ts", Name: "rejected one", Status: "failing", MainBlob: blob, Override: ov("rejected one")},
	}}
	raw, _ := json.Marshal(rec)
	if err := database.PutMainTestRecord(r.ID, string(raw)); err != nil {
		t.Fatal(err)
	}
	if _, err := database.RecordMainTestVerdicts(r.ID, []db.MainTestVerdict{
		{File: "t.test.ts", Name: "approved one", Status: "failing", MainBlob: blob, Verdict: "approved", Reason: "the decision changes it"},
		{File: "t.test.ts", Name: "rejected one", Status: "failing", MainBlob: blob, Verdict: "rejected", Reason: "broke it"},
	}); err != nil {
		t.Fatal(err)
	}
	lines, err := maintests.Lines(database, r)
	if err != nil {
		t.Fatal(err)
	}
	var types_ []string
	for _, l := range lines {
		if l.Head != "head1" || l.BaseTip != "tip1" {
			t.Fatalf("line without the head and base tip: %+v", l)
		}
		types_ = append(types_, l.Type+":"+l.Name)
	}
	want := "record:,old-test:kept,old-test:approved one,old-test:rejected one,override:approved one"
	if got := strings.Join(types_, ","); got != want {
		t.Fatalf("lines = %s, want %s", got, want)
	}
	if lines[4].ApprovedBy != "reviewer" || lines[4].ReviewReason != "the decision changes it" {
		t.Fatalf("override line = %+v", lines[4])
	}
}
