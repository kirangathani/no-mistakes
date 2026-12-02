package steps

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/kunchenguid/no-mistakes/internal/pipeline"
	"github.com/kunchenguid/no-mistakes/internal/types"
)

// An agent turn can stop part-way when the network drops (R23). The Review
// and Screenshots agents therefore keep a progress journal: one line per item
// (a reviewed file, a judged screenshot) appended as each one is finished, in
// the run's evidence directory, outside the worktree, never published. An
// attempt that resumes an interrupted one (StepContext.Interruptions, or a run
// resuming an interrupted run at this step) keeps what the journal records
// and asks the agent only for the rest. Anything unreadable in a journal is
// ignored, so a damaged journal only ever means more work is redone.

// agentProgressDirName is excluded from evidence publication by name.
const agentProgressDirName = "agent-progress"

const maxJournalLineBytes = 1 << 20

// journalPath is the run's journal for one step, or "" without an evidence
// directory.
func journalPath(evidenceDir string, step types.StepName) string {
	if evidenceDir == "" {
		return ""
	}
	return filepath.Join(evidenceDir, agentProgressDirName, string(step)+".ndjson")
}

// resumingInterrupted reports whether this execution resumes interrupted
// work at step: an earlier attempt in this run, or the run being resumed.
func resumingInterrupted(sctx *pipeline.StepContext, step types.StepName) bool {
	return sctx.Interruptions > 0 || (sctx.Resume != nil && sctx.Resume.InterruptedStep == step)
}

// startJournal prepares this attempt's journal and returns its path plus the
// lines an interrupted attempt left. A fresh attempt starts empty. A run
// resuming an interrupted run copies that run's journal in first, so a second
// interruption keeps both runs' progress.
func startJournal(sctx *pipeline.StepContext, step types.StepName) (string, []json.RawMessage) {
	path := journalPath(sctx.EvidenceDir, step)
	if path == "" {
		return "", nil
	}
	if !resumingInterrupted(sctx, step) {
		_ = os.Remove(path)
		_ = os.MkdirAll(filepath.Dir(path), 0o755)
		return path, nil
	}
	lines := readJournal(path)
	if len(lines) == 0 && sctx.Resume != nil && sctx.Resume.PrevEvidenceDir != "" {
		lines = readJournal(journalPath(sctx.Resume.PrevEvidenceDir, step))
		_ = os.MkdirAll(filepath.Dir(path), 0o755)
		var b strings.Builder
		for _, l := range lines {
			b.Write(l)
			b.WriteByte('\n')
		}
		_ = os.WriteFile(path, []byte(b.String()), 0o644)
	}
	_ = os.MkdirAll(filepath.Dir(path), 0o755)
	return path, lines
}

// finishJournal removes a journal once its step finished without error, and
// its directory when nothing else is in it, so a completed run leaves no
// progress files behind.
func finishJournal(path string) {
	if path == "" {
		return
	}
	_ = os.Remove(path)
	_ = os.Remove(filepath.Dir(path))
}

// readJournal returns the journal's well-formed JSON object lines in order. A
// line cut off by the interruption, or anything else malformed, is dropped.
func readJournal(path string) []json.RawMessage {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 64*1024), maxJournalLineBytes)
	var lines []json.RawMessage
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || !json.Valid([]byte(line)) || !strings.HasPrefix(line, "{") {
			continue
		}
		lines = append(lines, json.RawMessage(line))
	}
	return lines
}

// reviewJournalEntries keeps, per reviewable file, the findings its latest
// valid journal line recorded. A line naming a file outside the reviewable
// set, or carrying a finding without a description or a known severity, is
// dropped whole, so that file is reviewed again rather than half-carried.
func reviewJournalEntries(lines []json.RawMessage, reviewable []string) map[string][]Finding {
	allowed := make(map[string]bool, len(reviewable))
	for _, p := range reviewable {
		allowed[p] = true
	}
	done := map[string][]Finding{}
	for _, raw := range lines {
		var line struct {
			Path     string    `json:"path"`
			Findings []Finding `json:"findings"`
		}
		if json.Unmarshal(raw, &line) != nil || !allowed[line.Path] {
			continue
		}
		ok := true
		for _, f := range line.Findings {
			switch f.Severity {
			case types.FindingSeverityError, types.FindingSeverityWarning, types.FindingSeverityInfo:
			default:
				ok = false
			}
			if strings.TrimSpace(f.Description) == "" {
				ok = false
			}
		}
		if ok {
			done[line.Path] = append([]Finding{}, line.Findings...)
		}
	}
	return done
}

// reviewJournalSection is the review prompt's journal protocol, and, when an
// interrupted attempt already judged some files, the continuation.
func reviewJournalSection(path string, done map[string][]Finding, reviewable []string) string {
	if path == "" {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, `

Progress journal (recovery if this turn is interrupted; never published):
- Each time you finish judging one changed file, append ONE line to %s: {"path":"<that file>","findings":[<every finding anchored to that file, in the findings shape above; [] when it is clean>]}. Append only, as soon as each file is judged.
- The journal does not replace your answer: still return every finding and reviewed_paths.
`, coveragePathLine(path))
	if len(done) == 0 {
		return b.String()
	}
	var judged, remaining []string
	for _, p := range reviewable {
		if _, ok := done[p]; ok {
			judged = append(judged, p)
		} else {
			remaining = append(remaining, p)
		}
	}
	b.WriteString("\nThis review resumes an attempt a dropped connection interrupted. These files were already judged and their findings are kept from the journal; do not review them again, do not report their findings again, and do not list them in reviewed_paths:\n")
	for _, p := range judged {
		fmt.Fprintf(&b, "- %s\n", coveragePathLine(p))
	}
	if len(remaining) == 0 {
		b.WriteString("Every changed file is already judged: return an empty findings array, an empty reviewed_paths, and your risk assessment of the whole change.\n")
		return b.String()
	}
	b.WriteString("Review only the remaining files, appending to the journal as you finish each one:\n")
	for _, p := range remaining {
		fmt.Fprintf(&b, "- %s\n", coveragePathLine(p))
	}
	return b.String()
}

// mergeReviewJournal folds the journal's carried files into a resumed turn's
// findings: their findings first, their paths into reviewed_paths.
func mergeReviewJournal(findings *Findings, done map[string][]Finding, reviewable []string) {
	var items []Finding
	var paths []string
	for _, p := range reviewable {
		if carried, ok := done[p]; ok {
			items = append(items, carried...)
			paths = append(paths, p)
		}
	}
	findings.Items = append(items, findings.Items...)
	findings.ReviewedPaths = mergeReviewedPaths(paths, findings.ReviewedPaths)
}

// screenshotJournalVerdicts keeps, per listed screenshot, the verdict its
// latest valid journal line recorded.
func screenshotJournalVerdicts(lines []json.RawMessage, shots []screenshot) map[string]screenshotVerdict {
	listed := make(map[string]bool, len(shots))
	for _, s := range shots {
		listed[s.Name] = true
	}
	verdicts := map[string]screenshotVerdict{}
	for _, raw := range lines {
		var v screenshotVerdict
		if json.Unmarshal(raw, &v) != nil || !listed[v.File] || v.Pass == nil || strings.TrimSpace(v.Reason) == "" {
			continue
		}
		verdicts[v.File] = v
	}
	return verdicts
}

// screenshotJournalSection is the screenshot check's journal protocol.
func screenshotJournalSection(path string) string {
	if path == "" {
		return ""
	}
	return fmt.Sprintf(`- As soon as you judge each image, append ONE line to %s: {"file":"<its file value>","pass":<true|false>,"reason":"<your reason>"}. This is recovery if your turn is interrupted; it never replaces your answer.
`, coveragePathLine(path))
}
