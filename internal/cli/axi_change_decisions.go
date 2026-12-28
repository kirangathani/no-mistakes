package cli

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/kunchenguid/no-mistakes/internal/decisions"
	"github.com/kunchenguid/no-mistakes/internal/git"
	"github.com/kunchenguid/no-mistakes/internal/ipc"
	toon "github.com/toon-format/toon-go"
)

// Exit codes of `axi change-decisions`, documented in reference/cli.md.
const (
	changeDecisionsExitFailed   = 1 // the daemon or repository could not be reached, or the store failed
	changeDecisionsExitBadInput = 2 // no --decisions, or a file that is unreadable or not the --decisions shape
	changeDecisionsExitRefused  = 3 // nothing stored; refusal names why
)

// newAxiChangeDecisionsCmd gives the current branch's run a decision change.
//
// It takes decisions only, in the --decisions shape: no free text for the
// reviewer and never a verdict, so a worker cannot use it to tell the reviewer
// to pass its own code. Like `axi answer` it takes no --run: it is a mutating
// command, so the run is always the current branch's (its active run, else its
// most recent one).
func newAxiChangeDecisionsCmd() *cobra.Command {
	var path string
	cmd := &cobra.Command{
		Use:   "change-decisions",
		Short: "Give the current branch's run its updated decisions list, for its reviewer to judge",
		Long: "Hands the current branch's run its whole current decisions list, as JSON Lines in the\n" +
			"shape `axi run --decisions` takes. Each decision the run does not already hold as\n" +
			"written (added, or a changed text or outcome) is stored as the next version of its\n" +
			"key; a decision the run holds that the file lacks is stored as withdrawn. Sending the\n" +
			"same list again stores nothing.\n\n" +
			"An active run's reviewer gives every stored version a verdict before Review completes,\n" +
			"or before the run's next push, PR or CI outcome. A completed run is reopened straight at\n" +
			"Review with the same reviewer while its code is unchanged apart from the Document\n" +
			"step's commit and its PR is open; otherwise the command refuses and stores nothing.",
		Args:          cobra.NoArgs,
		SilenceErrors: true,
		SilenceUsage:  true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return trackAxiSurface("axi-change-decisions", "/axi/change-decisions", nil, func() error {
				return runAxiChangeDecisions(cmd, strings.TrimSpace(path))
			})
		},
	}
	cmd.Flags().StringVar(&path, "decisions", "", "the whole current decisions list, JSON Lines in the --decisions shape (required)")
	return cmd
}

func runAxiChangeDecisions(cmd *cobra.Command, path string) error {
	if path == "" {
		return emitError(cmd, changeDecisionsExitBadInput, "--decisions requires a file path")
	}
	body, err := readChangeDecisionsFile(path)
	if err != nil {
		return emitError(cmd, changeDecisionsExitBadInput, fmt.Sprintf("--decisions: %v", err))
	}
	rec, err := decisions.Parse(body)
	if err != nil {
		return emitError(cmd, changeDecisionsExitBadInput, fmt.Sprintf("--decisions: %v", err), "Nothing was sent; fix the decisions file")
	}

	ctx := cmd.Context()
	env, err := openAxiDaemonEnv()
	if err != nil {
		return emitError(cmd, changeDecisionsExitFailed, err.Error(), repoInitHelp(err)...)
	}
	defer env.close()
	branch, err := git.CurrentBranch(ctx, ".")
	if err != nil {
		return emitError(cmd, changeDecisionsExitFailed, fmt.Sprintf("get current branch: %v", err))
	}
	head, err := git.HeadSHA(ctx, ".")
	if err != nil {
		return emitError(cmd, changeDecisionsExitFailed, fmt.Sprintf("get HEAD: %v", err))
	}

	var result ipc.ChangeDecisionsResult
	if err := env.client.Call(ipc.MethodChangeDecisions, &ipc.ChangeDecisionsParams{
		RepoID:        env.repo.ID,
		Branch:        branch,
		CallerHeadSHA: strings.TrimSpace(head),
		Decisions:     string(rec.Encode()),
	}, &result); err != nil {
		return emitError(cmd, changeDecisionsExitFailed, fmt.Sprintf("change decisions: %v", err))
	}

	fields := []toon.Field{{Key: "outcome", Value: result.Outcome}}
	if result.RunID != "" {
		fields = append(fields, toon.Field{Key: "run", Value: result.RunID}, toon.Field{Key: "run_status", Value: result.RunStatus})
	}
	stored := make([]map[string]any, 0, len(result.Stored))
	for _, v := range result.Stored {
		stored = append(stored, map[string]any{"key": v.Key, "version": v.Version, "kind": v.Kind})
	}
	fields = append(fields, toon.Field{Key: "stored", Value: stored})
	if result.Refusal != "" {
		fields = append(fields, toon.Field{Key: "refusal", Value: result.Refusal})
	}
	if result.Note != "" {
		fields = append(fields, toon.Field{Key: "detail", Value: result.Note})
	}
	emitDoc(cmd, fields...)
	if result.Outcome == ipc.ChangeDecisionsRefused {
		return &exitError{code: changeDecisionsExitRefused}
	}
	return nil
}

func readChangeDecisionsFile(path string) ([]byte, error) {
	if !filepath.IsAbs(path) {
		abs, err := filepath.Abs(path)
		if err != nil {
			return nil, err
		}
		path = abs
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, decisions.MaxFileBytes+1))
}
