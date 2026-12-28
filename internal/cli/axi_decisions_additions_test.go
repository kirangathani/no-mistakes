package cli

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/kunchenguid/no-mistakes/internal/decisions"
	"github.com/kunchenguid/no-mistakes/internal/pipeline"
)

const recordedLine = `{"key":"a","text":"A","source":"gate","outcome":"change","finding":"","recorded_at":"2026-12-26T10:00:00Z"}` + "\n"

func axiDecisionsOutput(t *testing.T, runID string) string {
	t.Helper()
	var out bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())
	cmd.SetOut(&out)
	if err := runAxiDecisions(cmd, runID); err != nil {
		t.Fatalf("axi decisions: %v\n%s", err, out.String())
	}
	return out.String()
}

// The intent step's additions print as --decisions JSON Lines with a stable
// key, the quote and the role. Handed back through --decisions, they appear
// once in the next run's list, and the command has nothing left to print.
func TestAxiDecisionsRoundTripsThroughDecisionsWithoutDuplicates(t *testing.T) {
	repoDir, _, database, repo := setupAxiQueryRepo(t)
	chdir(t, repoDir)
	run, err := database.InsertRun(repo.ID, "feature/x", "head", "base")
	if err != nil {
		t.Fatal(err)
	}
	if err := database.RecordRunDecisions(run.ID, recordedLine); err != nil {
		t.Fatal(err)
	}
	added := decisions.Decision{Key: "conv-0123456789abcdef", Text: "Mark from the CLI too", Source: decisions.SourceIntentConversation,
		Outcome: "change", RecordedAt: "2026-12-28T10:00:00Z", Quote: "need the CLI command", Role: "captain"}
	if _, err := pipeline.AppendDecisionAdditions(database, run, []decisions.Decision{added}); err != nil {
		t.Fatal(err)
	}

	printed := axiDecisionsOutput(t, run.ID)
	want := `{"key":"conv-0123456789abcdef","text":"Mark from the CLI too","source":"intent-conversation","outcome":"change","finding":"","recorded_at":"2026-12-28T10:00:00Z","quote":"need the CLI command","role":"captain"}` + "\n"
	if printed != want {
		t.Fatalf("axi decisions printed\n%s\nwant\n%s", printed, want)
	}

	// The caller appends the lines to its record and starts the next run.
	handedBack := recordedLine + printed
	if _, err := decisions.Parse([]byte(handedBack)); err != nil {
		t.Fatalf("the appended file does not read as --decisions: %v", err)
	}
	next, err := database.InsertRun(repo.ID, "feature/x", "head2", "base")
	if err != nil {
		t.Fatal(err)
	}
	if err := database.RecordRunDecisions(next.ID, handedBack); err != nil {
		t.Fatal(err)
	}
	if err := pipeline.CarryDecisionAdditions(database, next); err != nil {
		t.Fatal(err)
	}
	list, err := pipeline.LoadRunDecisions(database, next.ID)
	if err != nil {
		t.Fatal(err)
	}
	var keys []string
	for _, d := range list.Items {
		keys = append(keys, d.Key)
	}
	if strings.Join(keys, ",") != "a,conv-0123456789abcdef" {
		t.Fatalf("the next run's list is %v; the handed-back decision must appear once", keys)
	}
	if again := axiDecisionsOutput(t, next.ID); again != "" {
		t.Fatalf("axi decisions printed a decision the record already holds:\n%s", again)
	}
	// The caller then withdraws it: the next run neither lists nor prints it.
	withdrawn, err := database.InsertRun(repo.ID, "feature/x", "head3", "base")
	if err != nil {
		t.Fatal(err)
	}
	if err := database.RecordRunDecisions(withdrawn.ID, recordedLine); err != nil {
		t.Fatal(err)
	}
	if err := pipeline.CarryDecisionAdditions(database, withdrawn); err != nil {
		t.Fatal(err)
	}
	if list, _ := pipeline.LoadRunDecisions(database, withdrawn.ID); len(list.Items) != 1 {
		t.Fatalf("a withdrawn addition came back: %+v", list.Items)
	}
	if again := axiDecisionsOutput(t, withdrawn.ID); again != "" {
		t.Fatalf("axi decisions printed a decision the caller withdrew:\n%s", again)
	}
}
