package daemon

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kunchenguid/no-mistakes/internal/decisions"
	"github.com/kunchenguid/no-mistakes/internal/ipc"
	"github.com/kunchenguid/no-mistakes/internal/maintests"
	"github.com/kunchenguid/no-mistakes/internal/pipeline"
	"github.com/kunchenguid/no-mistakes/internal/types"
)

// A run started with a main-test overrides capture stores exactly that
// submission's overrides; a capture for another head refuses the run.
func TestRunStoresItsMainTestOverridesCapture(t *testing.T) {
	p, d := startTestDaemonWithSteps(t, func() []pipeline.Step { return []pipeline.Step{&mockPassStep{name: types.StepReview}} })
	repo, head := setupTestGitRepo(t, p, d, "overrides-repo")
	client, err := ipc.Dial(p.Socket())
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	line := `{"file":"t.test.ts","name":"n","status":"failing","main_blob":"` + strings.Repeat("a", 40) + `","reason":"r","decision":"k"}`
	src := filepath.Join(t.TempDir(), "overrides.jsonl")
	if err := os.WriteFile(src, []byte(line+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	capture := func(h string) string {
		t.Helper()
		s, err := maintests.Capture(p.MainTestOverridesDir(), src, repo.ID, "main", h)
		if err != nil {
			t.Fatal(err)
		}
		return s.ID
	}
	start := func(nonce, id string) (string, error) {
		var result ipc.StartFreshRunResult
		err := client.Call(ipc.MethodStartFreshRun, &ipc.StartFreshRunParams{RepoID: repo.ID, Branch: "main", HeadSHA: head, Intent: "goal", LaunchNonce: nonce, ValidationGeneration: "gen", MainTestOverridesID: id}, &result)
		return result.Receipt.RunID, err
	}
	if _, err := start("wrong-head", capture(strings.Repeat("0", 40))); err == nil {
		t.Fatal("a capture for another head started a run")
	}
	runID, err := start("with", capture(head))
	if err != nil {
		t.Fatal(err)
	}
	body, supplied, err := d.GetRunMainTestOverrides(runID)
	if err != nil || !supplied || strings.TrimSpace(body) != line {
		t.Fatalf("stored overrides = %q, %v, %v", body, supplied, err)
	}
	waitForRunTerminalState(t, d, runID)

	// A rerun on the same head - how the direct route starts - takes the
	// overrides and decisions it is given, and otherwise inherits them.
	decSrc := filepath.Join(t.TempDir(), "decisions.jsonl")
	if err := os.WriteFile(decSrc, []byte(`{"key":"k","text":"several","source":"gate","outcome":"change","finding":"","recorded_at":"2026-12-29T10:00:00Z"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	dec, err := decisions.Capture(p.DecisionsDir(), decSrc, repo.ID, "main", head)
	if err != nil {
		t.Fatal(err)
	}
	var rerun ipc.RerunResult
	if err := client.Call(ipc.MethodRerun, &ipc.RerunParams{RepoID: repo.ID, Branch: "main", PreviousRunID: runID, MainTestOverridesID: capture(head), DecisionsID: dec.ID}, &rerun); err != nil {
		t.Fatal(err)
	}
	waitForRunTerminalState(t, d, rerun.RunID)
	if _, ok, _ := d.GetRunMainTestOverrides(rerun.RunID); !ok {
		t.Fatal("a rerun dropped the overrides it was given")
	}
	if body, ok, _ := d.GetRunDecisions(rerun.RunID); !ok || !strings.Contains(body, `"key":"k"`) {
		t.Fatalf("a rerun dropped the decisions it was given: %q", body)
	}
	var inherit ipc.RerunResult
	if err := client.Call(ipc.MethodRerun, &ipc.RerunParams{RepoID: repo.ID, Branch: "main", PreviousRunID: rerun.RunID}, &inherit); err != nil {
		t.Fatal(err)
	}
	waitForRunTerminalState(t, d, inherit.RunID)
	if _, ok, _ := d.GetRunMainTestOverrides(inherit.RunID); !ok {
		t.Fatal("a rerun did not inherit the selected run's overrides")
	}
}
