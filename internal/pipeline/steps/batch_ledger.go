package steps

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/kunchenguid/no-mistakes/internal/config"
	"github.com/kunchenguid/no-mistakes/internal/pipeline"
	"github.com/kunchenguid/no-mistakes/internal/types"
)

// A command naming {files} (commands.lint, commands.test) runs once per batch
// of files, and each batch's result is written to the run's ledger as soon as
// it finishes (NM-G3). A command_timeout is then incomplete for the unfinished
// files only: retry repeats exactly the files with no result, and the same
// files timing out twice stop the run as an infrastructure problem (NM-G4).
// A run resuming the previous one after the coding agent's fix starts from
// that run's ledger, carrying its passes for files the fix did not touch.

// Ledger keys: one ledger per batched command and run.
const (
	ledgerKeyLint = "lint"
	ledgerKeyTest = "test"
)

const (
	ledgerPass = "pass"
	ledgerFail = "fail"
)

// commandLedger is one run's per-file record of one batched command.
type commandLedger struct {
	// Head is the head the results are for; a ledger for another head is
	// never read as this run's.
	Head  string                  `json:"head"`
	Files map[string]*ledgerEntry `json:"files"`
	// Failures are the failed batches' projected output, for the findings.
	Failures []ledgerFailure `json:"failures,omitempty"`
}

type ledgerEntry struct {
	// Result is pass or fail; empty means no result yet.
	Result string `json:"result,omitempty"`
	// Timeouts counts this run's batches that timed out holding the file.
	Timeouts int `json:"timeouts,omitempty"`
	// From is the run a carried pass was recorded in.
	From string `json:"from,omitempty"`
}

type ledgerFailure struct {
	Files    []string `json:"files"`
	ExitCode int      `json:"exit_code"`
	Output   string   `json:"output"`
}

func newCommandLedger(head string) *commandLedger {
	return &commandLedger{Head: head, Files: map[string]*ledgerEntry{}}
}

// loadCommandLedger reads a run's ledger for one command. It returns nil when
// none was recorded, it is unreadable, or it is for another head.
func loadCommandLedger(sctx *pipeline.StepContext, runID string, step types.StepName, key, head string) *commandLedger {
	if sctx.DB == nil || runID == "" {
		return nil
	}
	raw, err := sctx.DB.GetCommandLedger(runID, string(step), key)
	if err != nil || raw == "" {
		return nil
	}
	var l commandLedger
	if json.Unmarshal([]byte(raw), &l) != nil || l.Head != head || l.Files == nil {
		return nil
	}
	return &l
}

// save writes the ledger. A failed write only costs a retry repeating more
// files, so it is logged, never fatal.
func (l *commandLedger) save(sctx *pipeline.StepContext, step types.StepName, key string) {
	if sctx.DB == nil {
		return
	}
	raw, err := json.Marshal(l)
	if err == nil {
		err = sctx.DB.PutCommandLedger(sctx.Run.ID, string(step), key, string(raw))
	}
	if err != nil {
		sctx.LogFile(fmt.Sprintf("warning: could not record the %s ledger: %v", key, err))
	}
}

// entry returns the file's entry, creating it.
func (l *commandLedger) entry(file string) *ledgerEntry {
	e := l.Files[file]
	if e == nil {
		e = &ledgerEntry{}
		l.Files[file] = e
	}
	return e
}

// unfinished lists the files of universe with no result yet, sorted.
func (l *commandLedger) unfinished(universe []string) []string {
	var out []string
	for _, f := range universe {
		if e := l.Files[f]; e == nil || e.Result == "" {
			out = append(out, f)
		}
	}
	slices.Sort(out)
	return out
}

// forgetFailures clears every fail result, so those files run again.
func (l *commandLedger) forgetFailures() {
	for _, e := range l.Files {
		if e.Result == ledgerFail {
			e.Result = ""
		}
	}
	l.Failures = nil
}

// failedFiles lists every file with a fail result, sorted.
func (l *commandLedger) failedFiles() []string {
	var out []string
	for f, e := range l.Files {
		if e.Result == ledgerFail {
			out = append(out, f)
		}
	}
	slices.Sort(out)
	return out
}

// carryFrom seeds an empty ledger from the previous run's: every file of
// universe the previous run passed and the fix did not touch keeps its pass.
// Everything else stays without a result, so it runs.
func (l *commandLedger) carryFrom(prev *commandLedger, prevRunID string, universe, touched []string) int {
	touchedSet := make(map[string]bool, len(touched))
	for _, f := range touched {
		touchedSet[f] = true
	}
	carried := 0
	for _, f := range universe {
		pe := prev.Files[f]
		if touchedSet[f] || pe == nil || pe.Result != ledgerPass {
			continue
		}
		from := pe.From
		if from == "" {
			from = prevRunID
		}
		l.Files[f] = &ledgerEntry{Result: ledgerPass, From: from}
		carried++
	}
	return carried
}

// carryAll marks every file of universe not in touched as a pass carried from
// runID: the previous run passed the whole command but recorded no ledger.
func (l *commandLedger) carryAll(runID string, universe, touched []string) int {
	touchedSet := make(map[string]bool, len(touched))
	for _, f := range touched {
		touchedSet[f] = true
	}
	carried := 0
	for _, f := range universe {
		if !touchedSet[f] {
			l.Files[f] = &ledgerEntry{Result: ledgerPass, From: runID}
			carried++
		}
	}
	return carried
}

// commandBatchSize is commands.batch_size, or the default when unset.
func commandBatchSize(sctx *pipeline.StepContext) int {
	if sctx.Config != nil && sctx.Config.Commands.BatchSize > 0 {
		return sctx.Config.Commands.BatchSize
	}
	return config.DefaultCommandBatchSize
}

// batchedCommand is one {files} command to run over files.
type batchedCommand struct {
	step     types.StepName
	key      string // ledger key
	label    string // "per-file lint"
	template string // names {files}
	env      []string
}

// errBatchInfrastructure marks the same files timing out a second time.
var errBatchInfrastructure = errors.New("infrastructure problem")

// runBatches runs c over files in batches, recording each batch's result in
// ledger and saving it as each batch finishes. It stops at the first batch
// that times out: that batch's files keep no result and the returned outcome
// parks for retry, or, when any of them had already timed out in this run,
// the returned error stops the run (NM-G4). Any other command error is
// returned as is.
func runBatches(sctx *pipeline.StepContext, c batchedCommand, ledger *commandLedger, files []string) (*pipeline.StepOutcome, error) {
	size := commandBatchSize(sctx)
	batches := (len(files) + size - 1) / size
	for i := 0; i < len(files); i += size {
		batch := files[i:min(i+size, len(files))]
		cmd := strings.ReplaceAll(c.template, lintFilesPlaceholder, shellQuoteAll(batch))
		if batches > 1 {
			sctx.Log(fmt.Sprintf("running %s, batch %d of %d (%d file(s))", c.label, i/size+1, batches, len(batch)))
		}
		output, exitCode, err := runBoundedShellCommand(sctx, c.env, cmd)
		if err != nil {
			logConfiguredCommandOutput(sctx, output, c.step)
			var timeout *pipeline.CommandTimeoutError
			if !errors.As(err, &timeout) {
				return nil, fmt.Errorf("run %s command: %w", c.label, err)
			}
			repeated := false
			for _, f := range batch {
				e := ledger.entry(f)
				e.Timeouts++
				repeated = repeated || e.Timeouts > 1
			}
			ledger.save(sctx, c.step, c.key)
			if repeated {
				return nil, fmt.Errorf("%w: the same %s files timed out twice (command_timeout %s): %s; this is not a code failure - fix the environment or raise command_timeout, then re-attach", errBatchInfrastructure, c.label, timeout.Timeout, summarizePaths(batch))
			}
			return batchTimeoutOutcome(c, timeout, batch, len(ledger.unfinished(files)))
		}
		projected := logConfiguredCommandOutput(sctx, output, c.step)
		result := ledgerPass
		if exitCode != 0 {
			result = ledgerFail
			ledger.Failures = append(ledger.Failures, ledgerFailure{Files: batch, ExitCode: exitCode, Output: projected})
		}
		for _, f := range batch {
			ledger.entry(f).Result = result
		}
		ledger.save(sctx, c.step, c.key)
	}
	return nil, nil
}

// batchTimeoutOutcome is the incomplete park for a timed-out batch: approval
// is refused and retry repeats only the files with no result.
func batchTimeoutOutcome(c batchedCommand, timeout *pipeline.CommandTimeoutError, batch []string, unfinished int) (*pipeline.StepOutcome, error) {
	return timeoutPark(c.template, fmt.Sprintf("%s timed out after %s", c.label, timeout.Timeout),
		fmt.Sprintf("%s ran past command_timeout (%s) on %s, so %d file(s) have no result - neither a pass nor a fail. Every finished batch's result is kept. Respond with retry to run only the files with no result; the same files timing out again stops the run as an infrastructure problem.", c.label, timeout.Timeout, summarizePaths(batch), unfinished))
}

// timeoutPark is an incomplete result's park: one command-timeout finding,
// approval refused (pipeline.HasCommandTimeout), retry allowed.
func timeoutPark(check, summary, description string) (*pipeline.StepOutcome, error) {
	findings := Findings{
		Summary: summary,
		Items: []Finding{{
			ID:          pipeline.CommandTimeoutFindingID,
			Severity:    types.FindingSeverityError,
			Action:      types.ActionAskUser,
			Check:       check,
			Description: description,
		}},
	}
	encoded, _ := json.Marshal(findings)
	return &pipeline.StepOutcome{NeedsApproval: true, Findings: string(encoded)}, nil
}

// failureSummary joins the failed batches' output, bounded like one command's.
func (l *commandLedger) failureSummary(step types.StepName) string {
	parts := make([]string, 0, len(l.Failures))
	for _, f := range l.Failures {
		parts = append(parts, fmt.Sprintf("files %s (exit code %d):\n%s", summarizePaths(f.Files), f.ExitCode, f.Output))
	}
	return configuredCommandFailureSummary(strings.Join(parts, "\n\n"), step)
}

// summarizePaths names up to five paths and counts the rest.
func summarizePaths(paths []string) string {
	const shown = 5
	if len(paths) <= shown {
		return strings.Join(paths, ", ")
	}
	return fmt.Sprintf("%s and %d more", strings.Join(paths[:shown], ", "), len(paths)-shown)
}
