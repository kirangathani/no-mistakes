package pipeline

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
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
// and the PR step lists them itself. Text accepted by an earlier run on the
// branch for the same code is reused, and nothing is asked. Best effort: a
// request that cannot be recorded leaves the PR step to wait for one.
func (e *Executor) requestPRText(ctx context.Context, run *db.Run, repo *db.Repo, workDir string) {
	if e.config == nil || e.config.PRTextAuthor != config.PRTextAuthorCodingAgent {
		return
	}
	if existing, err := e.db.GetRunPRText(run.ID); err != nil || existing != nil {
		return
	}
	base := ""
	if facts, err := e.db.GetRunResumeFacts(run.ID); err == nil && facts != nil {
		base = facts.BaseTipSHA
	}
	if base == "" {
		base = run.BaseSHA
	}
	digest, files, err := describedCode(ctx, workDir, base, run.HeadSHA)
	if err != nil {
		slog.Warn("could not read the code the PR text describes", "run_id", run.ID, "error", err)
		return
	}
	filesJSON, _ := json.Marshal(files)
	branch := runBranch(run)
	if err := e.db.RequestPRText(run.ID, run.RepoID, branch, run.HeadSHA, digest, string(filesJSON)); err != nil {
		slog.Warn("could not record the PR text request", "run_id", run.ID, "error", err)
		return
	}
	if prev, err := e.db.LatestAcceptedPRText(run.RepoID, branch, digest, run.ID); err == nil && prev != nil {
		if err := e.db.AcceptPRText(run.ID, prev.Title, prev.Body, prev.RunID); err == nil {
			slog.Info("PR text reused: same code", "run_id", run.ID, "from_run_id", prev.RunID)
		}
	}
	e.emitRunEvent(ipc.EventRunUpdated, run, repo)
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
