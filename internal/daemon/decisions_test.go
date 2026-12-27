package daemon

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kunchenguid/no-mistakes/internal/decisions"
	"github.com/kunchenguid/no-mistakes/internal/ipc"
	"github.com/kunchenguid/no-mistakes/internal/pipeline"
	"github.com/kunchenguid/no-mistakes/internal/types"
)

// A run started with a decisions capture stores it as its own record, apart
// from the intent; a run started without one stores none; a capture for
// another submission refuses the run; a rerun inherits the record.
func TestRunStoresItsDecisionsCapture(t *testing.T) {
	p, d := startTestDaemonWithSteps(t, func() []pipeline.Step { return []pipeline.Step{&mockPassStep{name: types.StepReview}} })
	repo, head := setupTestGitRepo(t, p, d, "decisions-repo")
	client, err := ipc.Dial(p.Socket())
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	const line = `{"key":"csv","text":"Also export CSV","source":"gate","outcome":"change","finding":"","recorded_at":"2026-12-26T10:00:00Z"}`
	src := filepath.Join(t.TempDir(), "decisions.jsonl")
	if err := os.WriteFile(src, []byte(line+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	capture := func(head string) string {
		t.Helper()
		s, err := decisions.Capture(p.DecisionsDir(), src, repo.ID, "main", head)
		if err != nil {
			t.Fatal(err)
		}
		return s.ID
	}
	start := func(nonce, decisionsID string) (string, error) {
		var result ipc.StartFreshRunResult
		err := client.Call(ipc.MethodStartFreshRun, &ipc.StartFreshRunParams{RepoID: repo.ID, Branch: "main", HeadSHA: head, Intent: "goal", LaunchNonce: nonce, ValidationGeneration: "gen", DecisionsID: decisionsID}, &result)
		return result.Receipt.RunID, err
	}
	supplied := func(runID string) (string, bool) {
		t.Helper()
		body, ok, err := d.GetRunDecisions(runID)
		if err != nil {
			t.Fatal(err)
		}
		var status ipc.GetRunResult
		if err := client.Call(ipc.MethodGetRun, &ipc.GetRunParams{RunID: runID}, &status); err != nil {
			t.Fatal(err)
		}
		if status.Run.DecisionsSupplied != ok {
			t.Fatalf("RunInfo.DecisionsSupplied = %v, stored %v", status.Run.DecisionsSupplied, ok)
		}
		return body, ok
	}

	if _, err := start("wrong-head", capture(strings.Repeat("0", 40))); err == nil {
		t.Fatal("a capture for another head started a run")
	}
	withID, err := start("with", capture(head))
	if err != nil {
		t.Fatal(err)
	}
	waitForRunTerminalState(t, d, withID)
	if body, ok := supplied(withID); !ok || !strings.Contains(body, `"key":"csv"`) {
		t.Fatalf("decisions = %q, %v", body, ok)
	}
	if run, _ := d.GetRun(withID); run.Intent == nil || *run.Intent != "goal" {
		t.Fatal("the intent must stay the task text alone")
	}

	var rerun ipc.RerunResult
	if err := client.Call(ipc.MethodRerun, &ipc.RerunParams{RepoID: repo.ID, Branch: "main", PreviousRunID: withID}, &rerun); err != nil {
		t.Fatal(err)
	}
	waitForRunTerminalState(t, d, rerun.RunID)
	if _, ok := supplied(rerun.RunID); !ok {
		t.Fatal("a rerun dropped the selected run's decisions")
	}

	without, err := start("without", "")
	if err != nil {
		t.Fatal(err)
	}
	waitForRunTerminalState(t, d, without)
	if _, ok := supplied(without); ok {
		t.Fatal("a run started without --decisions recorded some")
	}
}
