package daemon

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kunchenguid/no-mistakes/internal/config"
	"github.com/kunchenguid/no-mistakes/internal/db"
	"github.com/kunchenguid/no-mistakes/internal/ipc"
	"github.com/kunchenguid/no-mistakes/internal/paths"
	"github.com/kunchenguid/no-mistakes/internal/pipeline"
)

// axi pr-text: a run that asked for nothing refuses; text breaking a rule is
// refused naming it and stores nothing; good text is stored as sent.
func TestHandleSubmitPRText(t *testing.T) {
	database, err := db.Open(filepath.Join(t.TempDir(), "state.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	p := paths.WithRoot(t.TempDir())
	repo, err := database.InsertRepo(t.TempDir(), "https://example.com/o/r.git", "main")
	if err != nil {
		t.Fatal(err)
	}
	run, err := database.InsertRun(repo.ID, "feature", "head", "base")
	if err != nil {
		t.Fatal(err)
	}
	m := NewRunManager(database, p, nil)
	m.mu.Lock()
	m.executors[run.ID] = pipeline.NewExecutor(database, p, &config.Config{PRTextAuthor: config.PRTextAuthorCodingAgent}, nil, nil, nil)
	m.mu.Unlock()
	submit := func(title, body string) error {
		_, err := m.HandleSubmitPRText(context.Background(), ipc.SubmitPRTextParams{RunID: run.ID, Title: title, Body: body})
		return err
	}
	const body = "## What Changed\n\n- a change"

	if err := submit("feat: a change", body); err == nil || !strings.Contains(err.Error(), "has not asked") {
		t.Fatalf("no request: err = %v", err)
	}
	if err := database.RequestPRText(run.ID, repo.ID, "feature", "head", "digest", "[]"); err != nil {
		t.Fatal(err)
	}
	if err := submit("A change", body); err == nil || !strings.Contains(err.Error(), "conventional commit") {
		t.Fatalf("bad title: err = %v", err)
	}
	if text, _ := database.GetRunPRText(run.ID); text.Accepted() {
		t.Fatal("a refused text was stored")
	}
	if err := submit("feat: a change", body); err != nil {
		t.Fatalf("good text refused: %v", err)
	}
	if text, _ := database.GetRunPRText(run.ID); !text.Accepted() || text.Title != "feat: a change" || text.Body != body {
		t.Fatalf("stored = %+v", text)
	}
}
