package daemon

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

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
}
