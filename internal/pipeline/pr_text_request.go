package pipeline

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"

	"github.com/kunchenguid/no-mistakes/internal/config"
	"github.com/kunchenguid/no-mistakes/internal/db"
	"github.com/kunchenguid/no-mistakes/internal/git"
	"github.com/kunchenguid/no-mistakes/internal/ipc"
)

// requestPRText asks the coding agent for the PR text when the run enters
// Document (pr_text_author: coding-agent): Review has passed, so the code is
// no longer going back, and the run goes on with Document without waiting.
// The request describes the reviewed head - Document's own edits come later
// and the PR step lists them itself. Best effort: a request that cannot be
// recorded here is recorded by the PR step (RecordPRTextRequest).
func (e *Executor) requestPRText(ctx context.Context, run *db.Run, repo *db.Repo, workDir string) {
	if e.config == nil || e.config.PRTextAuthor != config.PRTextAuthorCodingAgent {
		return
	}
	if _, err := RecordPRTextRequest(ctx, e.db, run, workDir, run.HeadSHA); err != nil {
		slog.Warn("could not record the PR text request", "run_id", run.ID, "error", err)
		return
	}
	e.emitRunEvent(ipc.EventRunUpdated, run, repo)
}

// RecordPRTextRequest records the run's request for PR text describing
// describedHead, unless one is already recorded, and returns the request.
// Text accepted by an earlier run on the branch for the same code is reused,
// so nothing is asked. It is the one writer of a request: the executor calls
// it as the run enters Document, and the PR step calls it when it arrives to
// find none (the first write failed, or recovery started past Document), so
// the step never waits for text `axi pr-text` would refuse.
func RecordPRTextRequest(ctx context.Context, database *db.DB, run *db.Run, workDir, describedHead string) (*db.RunPRText, error) {
	if existing, err := database.GetRunPRText(run.ID); err != nil || existing != nil {
		return existing, err
	}
	base := ""
	if facts, err := database.GetRunResumeFacts(run.ID); err == nil && facts != nil {
		base = facts.BaseTipSHA
	}
	if base == "" {
		base = run.BaseSHA
	}
	digest, files, err := describedCode(ctx, workDir, base, describedHead)
	if err != nil {
		return nil, fmt.Errorf("read the code the PR text describes: %w", err)
	}
	filesJSON, _ := json.Marshal(files)
	branch := runBranch(run)
	if err := database.RequestPRText(run.ID, run.RepoID, branch, describedHead, digest, string(filesJSON)); err != nil {
		return nil, err
	}
	if prev, err := database.LatestAcceptedPRText(run.RepoID, branch, digest, run.ID); err == nil && prev != nil {
		if err := database.AcceptPRText(run.ID, prev.Title, prev.Body, prev.RunID); err == nil {
			slog.Info("PR text reused: same code", "run_id", run.ID, "from_run_id", prev.RunID)
		}
	}
	return database.GetRunPRText(run.ID)
}

// describedCode identifies the branch's code at head against base (the
// three-dot diff, so what the base alone changed is not in it) and lists the
// files it changes.
func describedCode(ctx context.Context, workDir, base, head string) (string, []string, error) {
	diff, err := git.Run(ctx, workDir, "diff", "--no-color", "--no-ext-diff", "--full-index", base+"..."+head)
	if err != nil {
		return "", nil, err
	}
	sum := sha256.Sum256([]byte(diff))
	names, err := git.Run(ctx, workDir, "diff", "--name-only", base+"..."+head)
	if err != nil {
		return "", nil, err
	}
	var files []string
	for _, name := range strings.Split(names, "\n") {
		if name != "" {
			files = append(files, name)
		}
	}
	return hex.EncodeToString(sum[:]), files, nil
}

// applyRunPRTextAuthor makes the run's own `axi run --pr-text-author`, when
// it recorded one, win over the global pr_text_author for every step and for
// `axi pr-text` (Executor.PRTextContext). It reads the run's record, so a
// recovered run keeps its choice across a daemon restart.
func (e *Executor) applyRunPRTextAuthor(run *db.Run) {
	if e.db == nil || run == nil {
		return
	}
	author, err := e.db.GetRunPRTextAuthor(run.ID)
	if err != nil || author == "" {
		return
	}
	cfg := config.Config{}
	if e.config != nil {
		cfg = *e.config
	}
	cfg.PRTextAuthor = author
	e.config = &cfg
}
