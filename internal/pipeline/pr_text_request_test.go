package pipeline

import (
	"context"
	"strings"
	"testing"

	"github.com/kunchenguid/no-mistakes/internal/config"
	"github.com/kunchenguid/no-mistakes/internal/db"
	"github.com/kunchenguid/no-mistakes/internal/types"
)

// With pr_text_author: coding-agent the run asks for the PR text when it
// enters Document, describing the reviewed head, and goes on; a later run on
// the same code reuses the accepted text and asks nothing. The default asks
// nothing.
func TestRequestPRText_AtDocumentAndReusedForTheSameCode(t *testing.T) {
	t.Parallel()
	f := stoppedRunFixture(t)
	base := f.head
	writeTestFile(t, f.dir, "code.go", "package x\n")
	execGit(t, f.dir, "add", ".")
	execGit(t, f.dir, "commit", "-m", "code")
	head := strings.TrimSpace(gitOutput(t, f.dir, "rev-parse", "HEAD"))

	execute := func(author string, perRun ...string) string {
		t.Helper()
		run, err := f.db.InsertRun(f.repo.ID, "feature", head, "base")
		if err != nil {
			t.Fatal(err)
		}
		for _, a := range perRun {
			if err := f.db.SetRunPRTextAuthor(run.ID, a); err != nil {
				t.Fatal(err)
			}
		}
		doc := newPassStep(types.StepDocument)
		cfg := &config.Config{PRTextAuthor: author}
		e := NewExecutor(f.db, f.p, cfg, nil, []Step{baseTipStep{tip: base}, doc}, nil)
		if err := e.Execute(context.Background(), run, f.repo, f.dir); err != nil {
			t.Fatal(err)
		}
		if doc.callCount() != 1 {
			t.Fatalf("Document ran %d time(s), want once without waiting", doc.callCount())
		}
		return run.ID
	}

	if id := execute(config.PRTextAuthorAgent); mustPRText(t, f, id) != nil {
		t.Fatal("the default author asked for PR text")
	}
	// The run's own --pr-text-author wins over the global setting both ways.
	if id := execute(config.PRTextAuthorCodingAgent, config.PRTextAuthorAgent); mustPRText(t, f, id) != nil {
		t.Fatal("a run choosing agent asked for PR text")
	}
	first := execute(config.PRTextAuthorAgent, config.PRTextAuthorCodingAgent)
	text := mustPRText(t, f, first)
	if text == nil || text.Accepted() || text.DescribedHead != head || !strings.Contains(text.FilesJSON, "code.go") {
		t.Fatalf("request = %+v", text)
	}
	if err := f.db.AcceptPRText(first, "feat: code", "## What Changed\n\n- code", ""); err != nil {
		t.Fatal(err)
	}
	second := execute(config.PRTextAuthorCodingAgent)
	if text := mustPRText(t, f, second); !text.Accepted() || text.ReusedFrom != first || text.Title != "feat: code" {
		t.Fatalf("second run's text = %+v, want the first's reused", text)
	}
}

func mustPRText(t *testing.T, f routeFixture, runID string) *db.RunPRText {
	t.Helper()
	text, err := f.db.GetRunPRText(runID)
	if err != nil {
		t.Fatal(err)
	}
	return text
}

// Only the text releases the PR step's wait: approval is refused.
func TestApprovalRefusal_PRTextWait(t *testing.T) {
	t.Parallel()
	wait := `{"findings":[{"id":"pr-text","severity":"warning","action":"ask-user","description":"waiting"}]}`
	if r := approvalRefusal(types.StepPR, wait); !strings.Contains(r, "axi pr-text") {
		t.Fatalf("refusal = %q", r)
	}
}
