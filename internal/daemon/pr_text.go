package daemon

import (
	"context"
	"fmt"
	"strings"

	"github.com/kunchenguid/no-mistakes/internal/config"
	"github.com/kunchenguid/no-mistakes/internal/ipc"
	"github.com/kunchenguid/no-mistakes/internal/pipeline/steps"
)

// HandleSubmitPRText checks the coding agent's PR text against the rules the
// PR step applies and stores it on the run's request. A refusal names the
// rule and stores nothing; a PR step waiting for the text goes on by itself
// (steps.PRStep.ResumeApprovalGate).
func (m *RunManager) HandleSubmitPRText(ctx context.Context, p ipc.SubmitPRTextParams) (*ipc.SubmitPRTextResult, error) {
	m.mu.Lock()
	exec, ok := m.executors[p.RunID]
	m.mu.Unlock()
	if !ok {
		return nil, fmt.Errorf("no active executor for run %s", p.RunID)
	}
	request, err := m.db.GetRunPRText(p.RunID)
	if err != nil {
		return nil, err
	}
	if request == nil {
		return nil, fmt.Errorf("run %s has not asked for PR text: it asks when Document starts, and only with pr_text_author: coding-agent in the global config", p.RunID)
	}
	run, err := m.db.GetRun(p.RunID)
	if err != nil || run == nil {
		return nil, fmt.Errorf("read run %s: %v", p.RunID, err)
	}
	cfg, workDir := exec.PRTextContext()
	title, body := strings.TrimSpace(p.Title), strings.TrimSpace(p.Body)
	if err := steps.CheckPRText(ctx, cfg, workDir, run.Branch, title, body); err != nil {
		return nil, fmt.Errorf("PR text refused, nothing stored: %w", err)
	}
	if err := m.db.AcceptPRText(p.RunID, title, body, ""); err != nil {
		return nil, err
	}
	return &ipc.SubmitPRTextResult{Accepted: true}, nil
}

// validPRTextAuthor checks a per-run --pr-text-author; "" follows the global
// setting.
func validPRTextAuthor(author string) (string, error) {
	switch author = strings.TrimSpace(author); author {
	case "", config.PRTextAuthorAgent, config.PRTextAuthorCodingAgent:
		return author, nil
	}
	return "", fmt.Errorf("--pr-text-author must be %q or %q, got %q", config.PRTextAuthorAgent, config.PRTextAuthorCodingAgent, author)
}
