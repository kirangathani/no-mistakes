package pipeline

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"github.com/kunchenguid/no-mistakes/internal/db"
	"github.com/kunchenguid/no-mistakes/internal/decisions"
)

// Decision changes: a decision added, changed, or withdrawn after a run
// started (`axi change-decisions`). Each is stored as a version of its key
// (db.StoreDecisionChanges), every step from then on reads the run's decisions
// with the newest version of each key applied, and Review cannot complete
// while the newest version of a key has no verdict from the reviewer
// (db.CompleteReviewStep). User-facing contract:
// docs/src/content/docs/reference/cli.md (change-decisions) and
// reference/pipeline-steps.md (Review, Decision changes).

// DecisionChangesFile is the read-only file, in the run's decisions evidence
// directory, that lists every stored version. A single reviewer may re-read it
// at its checkpoints; the pending check at the end is the guarantee either way.
const DecisionChangesFile = "changes.jsonl"

// DecisionChangesPath is where a run's change list is written, or "".
func DecisionChangesPath(evidenceDir string) string {
	if strings.TrimSpace(evidenceDir) == "" {
		return ""
	}
	return filepath.Join(evidenceDir, DecisionsEvidenceDirName, DecisionChangesFile)
}

// ChangeDecision is the decision a stored version carries: the decision it
// sets, or for a withdrawal the decision it removed.
func ChangeDecision(c db.DecisionChange) (decisions.Decision, error) {
	rec, err := decisions.Parse([]byte(c.Body + "\n"))
	if err != nil || len(rec.Items) != 1 {
		return decisions.Decision{}, fmt.Errorf("decision change %s v%d is unreadable: %v", c.Key, c.Version, err)
	}
	return rec.Items[0], nil
}

// applyDecisionChanges applies, per key, the newest version that counts. With
// unaffectedOnly only a version the reviewer judged unaffected counts: that is
// the decisions a review has CHECKED the code against, and a needs-change
// verdict found the code not to satisfy its version, so the next run owes that
// check again.
func applyDecisionChanges(rec *decisions.Record, changes []db.DecisionChange, unaffectedOnly bool) (*decisions.Record, error) {
	latest := map[string]db.DecisionChange{}
	var order []string
	for _, c := range changes {
		if unaffectedOnly && c.Verdict != db.DecisionVerdictUnaffected {
			continue
		}
		if _, ok := latest[c.Key]; !ok {
			order = append(order, c.Key)
		}
		if c.Version > latest[c.Key].Version {
			latest[c.Key] = c
		}
	}
	if len(order) == 0 {
		return rec, nil
	}
	out := &decisions.Record{Items: []decisions.Decision{}}
	if rec != nil {
		out.Supplied = rec.Supplied
		out.Items = append(out.Items, rec.Items...)
	}
	for _, key := range order {
		c := latest[key]
		at := -1
		for i, d := range out.Items {
			if d.Key == key {
				at = i
				break
			}
		}
		if c.Kind == db.DecisionChangeWithdraw {
			if at >= 0 {
				out.Items = append(out.Items[:at], out.Items[at+1:]...)
			}
			continue
		}
		d, err := ChangeDecision(c)
		if err != nil {
			return nil, err
		}
		if at >= 0 {
			out.Items[at] = d
		} else {
			out.Items = append(out.Items, d)
		}
	}
	return out, nil
}

// loadCheckedRunDecisions is the run's decisions as a review checked the code
// against them: the starting list with only the versions judged unaffected.
func loadCheckedRunDecisions(database *db.DB, runID string) (*decisions.Record, error) {
	rec, err := loadStartingDecisions(database, runID)
	if err != nil {
		return nil, err
	}
	changes, err := database.DecisionChanges(runID)
	if err != nil {
		return nil, err
	}
	return applyDecisionChanges(rec, changes, true)
}

// StoreDecisionChanges stores the difference between a decisions file, in the
// --decisions shape and holding the WHOLE current list, and the run's current
// decisions: a key the file adds or whose text or outcome differs is a new
// version, a key the run holds that the file lacks is withdrawn. Decisions the
// intent step found in the conversation stay unless the file names them, so a
// caller that never held them cannot withdraw them by omission. Identical
// content stores nothing. It returns the stored versions and the run's status
// as the storing transaction read it.
func StoreDecisionChanges(database *db.DB, run *db.Run, file *decisions.Record, evidenceDir string) ([]db.DecisionChange, string, error) {
	current, err := loadRunDecisions(database, run.ID)
	if err != nil {
		return nil, "", err
	}
	changes, err := database.DecisionChanges(run.ID)
	if err != nil {
		return nil, "", err
	}
	changed := map[string]bool{}
	for _, c := range changes {
		changed[c.Key] = true
	}
	added, err := loadDecisionAdditions(database, run.ID)
	if err != nil {
		return nil, "", err
	}
	var kept []decisions.Decision
	for _, d := range added {
		if !changed[d.Key] {
			kept = append(kept, d)
		}
	}
	diff := decisions.Compare(current, decisions.Merge(file, kept))
	var inputs []db.DecisionChangeInput
	for _, d := range append(append([]decisions.Decision{}, diff.Added...), diff.Changed...) {
		inputs = append(inputs, db.DecisionChangeInput{Key: d.Key, Kind: db.DecisionChangeSet, Body: decisionLine(d)})
	}
	for _, d := range diff.Withdrawn {
		inputs = append(inputs, db.DecisionChangeInput{Key: d.Key, Kind: db.DecisionChangeWithdraw, Body: decisionLine(d)})
	}
	if len(inputs) == 0 {
		status, err := runStatus(database, run.ID)
		return nil, status, err
	}
	stored, status, err := database.StoreDecisionChanges(run.ID, inputs)
	if err != nil {
		return nil, "", err
	}
	if len(stored) > 0 {
		writeDecisionChangesEvidence(database, run.ID, evidenceDir)
	}
	return stored, string(status), nil
}

func runStatus(database *db.DB, runID string) (string, error) {
	run, err := database.GetRun(runID)
	if err != nil || run == nil {
		return "", fmt.Errorf("read run %s: %v", runID, err)
	}
	return string(run.Status), nil
}

func decisionLine(d decisions.Decision) string {
	line, _ := json.Marshal(d)
	return string(line)
}

// decisionChangeLine is one line of changes.jsonl and of the prompt sections.
type decisionChangeLine struct {
	Key      string             `json:"key"`
	Version  int                `json:"version"`
	Kind     string             `json:"kind"`
	Decision decisions.Decision `json:"decision"`
}

// writeDecisionChangesEvidence rewrites the run's change list and the audit
// copy of its current decisions. Best effort: the database is the record, and
// the reviewer is sent every pending version whether or not it read the file.
func writeDecisionChangesEvidence(database *db.DB, runID, evidenceDir string) {
	path := DecisionChangesPath(evidenceDir)
	if path == "" {
		return
	}
	changes, err := database.DecisionChanges(runID)
	if err != nil {
		slog.Warn("failed to write the decision changes file", "run_id", runID, "error", err)
		return
	}
	var b strings.Builder
	for _, c := range changes {
		d, err := ChangeDecision(c)
		if err != nil {
			continue
		}
		line, _ := json.Marshal(decisionChangeLine{Key: c.Key, Version: c.Version, Kind: c.Kind, Decision: d})
		b.Write(line)
		b.WriteByte('\n')
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		slog.Warn("failed to write the decision changes file", "run_id", runID, "error", err)
		return
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(b.String()), 0o444); err != nil {
		slog.Warn("failed to write the decision changes file", "run_id", runID, "error", err)
		return
	}
	if err := os.Rename(tmp, path); err != nil {
		slog.Warn("failed to write the decision changes file", "run_id", runID, "error", err)
	}
	if rec, err := loadRunDecisions(database, runID); err == nil {
		WriteDecisionsEvidence(evidenceDir, rec)
	}
}
