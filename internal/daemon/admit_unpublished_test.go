package daemon

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/kunchenguid/no-mistakes/internal/db"
	"github.com/kunchenguid/no-mistakes/internal/ipc"
	"github.com/kunchenguid/no-mistakes/internal/types"
)

// NM-H1 / R15: a gate push to a branch whose active run holds Document
// commits it has not published is refused; once they are published, or when
// the run committed nothing, the push is admitted.
func TestRefuseWhileUnpublished(t *testing.T) {
	database, err := db.Open(filepath.Join(t.TempDir(), "state.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	repo, err := database.InsertRepo(t.TempDir(), "https://example.com/o/r.git", "main")
	if err != nil {
		t.Fatal(err)
	}
	run, err := database.InsertRun(repo.ID, "feature", "submitted", "base")
	if err != nil {
		t.Fatal(err)
	}
	if err := database.UpdateRunStatus(run.ID, types.RunRunning); err != nil {
		t.Fatal(err)
	}
	push := []ipc.PushRefUpdate{{Old: "a", New: "b", Ref: "refs/heads/feature"}}

	if err := refuseWhileUnpublished(database, repo.ID, push); err != nil {
		t.Fatalf("a run that committed nothing refused the push: %v", err)
	}
	if err := database.UpdateRunHeadSHA(run.ID, "docs-commit"); err != nil {
		t.Fatal(err)
	}
	err = refuseWhileUnpublished(database, repo.ID, push)
	if err == nil || !strings.Contains(err.Error(), "has not published") || !strings.Contains(err.Error(), "axi abort") {
		t.Fatalf("err = %v, want the unpublished-commits refusal", err)
	}
	if err := refuseWhileUnpublished(database, repo.ID, []ipc.PushRefUpdate{{Ref: "refs/heads/other"}, {Ref: "refs/tags/v1"}}); err != nil {
		t.Fatalf("another branch or a tag was refused: %v", err)
	}
	if err := database.UpdateRunPublication(run.ID, db.PushBinding{HeadSHA: "docs-commit", TargetKind: "origin", TargetFingerprint: "f", Ref: "refs/heads/feature"}); err != nil {
		t.Fatal(err)
	}
	if err := refuseWhileUnpublished(database, repo.ID, push); err != nil {
		t.Fatalf("a run whose commits are published refused the push: %v", err)
	}
}

// A head the Merge step moved only by its clean merge of the base holds no
// pipeline work: the push is admitted. A Document commit after it is refused
// as before.
func TestRefuseWhileUnpublished_AdmitsOverTheMergeStepsOwnMerge(t *testing.T) {
	database, err := db.Open(filepath.Join(t.TempDir(), "state.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	repo, err := database.InsertRepo(t.TempDir(), "https://example.com/o/r.git", "main")
	if err != nil {
		t.Fatal(err)
	}
	run, err := database.InsertRun(repo.ID, "feature", "submitted", "base")
	if err != nil {
		t.Fatal(err)
	}
	if err := database.UpdateRunStatus(run.ID, types.RunRunning); err != nil {
		t.Fatal(err)
	}
	if err := database.RecordRunResumeFacts(run.ID, "cfg", "[]"); err != nil {
		t.Fatal(err)
	}
	if err := database.UpdateRunHeadSHA(run.ID, "merge-commit"); err != nil {
		t.Fatal(err)
	}
	if err := database.SetRunMergedHead(run.ID, "merge-commit"); err != nil {
		t.Fatal(err)
	}
	push := []ipc.PushRefUpdate{{Old: "a", New: "b", Ref: "refs/heads/feature"}}
	if err := refuseWhileUnpublished(database, repo.ID, push); err != nil {
		t.Fatalf("a push over the Merge step's own merge was refused: %v", err)
	}
	if err := database.UpdateRunHeadSHA(run.ID, "docs-commit"); err != nil {
		t.Fatal(err)
	}
	if err := refuseWhileUnpublished(database, repo.ID, push); err == nil {
		t.Fatal("a Document commit after the merge was admitted")
	}
}
