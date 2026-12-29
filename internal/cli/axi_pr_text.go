package cli

import (
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/kunchenguid/no-mistakes/internal/git"
	"github.com/kunchenguid/no-mistakes/internal/ipc"
	toon "github.com/toon-format/toon-go"
)

// newAxiPRTextCmd sends the PR title and description the run asked the
// coding agent for (pr_text_author: coding-agent). Like `axi answer` it is not
// a gate response and its run is the current branch's active run: a mutating
// command gets no second selection path.
func newAxiPRTextCmd() *cobra.Command {
	var title, bodyFile string
	cmd := &cobra.Command{
		Use:   "pr-text",
		Short: "Send the PR title and description the run asked you for",
		Long: "Sends the PR title and description for the reviewed code when the run\n" +
			"asked for them (`pr_text_request` in `axi run`/`axi status`, flag\n" +
			"PR_TEXT_REQUESTED). The daemon checks them against the PR rules and stores\n" +
			"them, or refuses naming the rule and stores nothing. The run does not wait\n" +
			"for the text until its PR step, which goes on by itself once it arrives.",
		Args:          cobra.NoArgs,
		SilenceErrors: true,
		SilenceUsage:  true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return trackAxiSurface("axi-pr-text", "/axi/pr-text", nil, func() error {
				return runAxiPRText(cmd, strings.TrimSpace(title), bodyFile)
			})
		},
	}
	cmd.Flags().StringVar(&title, "title", "", "the PR title (required)")
	cmd.Flags().StringVar(&bodyFile, "body-file", "", "a Markdown file, kept outside the repository, holding the description (required)")
	return cmd
}

func runAxiPRText(cmd *cobra.Command, title, bodyFile string) error {
	if title == "" || bodyFile == "" {
		return emitError(cmd, 2, "--title and --body-file are both required")
	}
	body, err := os.ReadFile(bodyFile)
	if err != nil {
		return emitError(cmd, 2, fmt.Sprintf("read --body-file: %v", err))
	}
	ctx := cmd.Context()
	env, err := openAxiDaemonEnv()
	if err != nil {
		return emitError(cmd, 1, err.Error(), repoInitHelp(err)...)
	}
	defer env.close()
	branch, err := git.CurrentBranch(ctx, ".")
	if err != nil {
		return emitError(cmd, 1, fmt.Sprintf("get current branch: %v", err))
	}
	var active ipc.GetActiveRunResult
	if err := env.client.Call(ipc.MethodGetActiveRun, activeRunLookupParams(env.repo.ID, branch), &active); err != nil {
		return emitError(cmd, 1, fmt.Sprintf("get active run: %v", err))
	}
	if active.Run == nil {
		return emitError(cmd, 1, "no active run to send PR text to",
			"PR text goes to the active run that asked for it; run `no-mistakes axi status` to check")
	}
	var result ipc.SubmitPRTextResult
	if err := env.client.Call(ipc.MethodSubmitPRText, &ipc.SubmitPRTextParams{RunID: active.Run.ID, Title: title, Body: string(body)}, &result); err != nil {
		return emitError(cmd, 1, err.Error(), "Fix what the refusal names and send it again")
	}
	emitDoc(cmd,
		toon.Field{Key: "accepted", Value: result.Accepted},
		toon.Field{Key: "run", Value: active.Run.ID},
		toon.Field{Key: "help", Value: []string{"Run `no-mistakes axi run` to reattach; the PR step uses this text"}},
	)
	return nil
}
