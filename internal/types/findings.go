package types

import (
	"encoding/json"
	"slices"
	"strings"
)

// Finding action constants.
const (
	ActionNoOp    = "no-op"
	ActionAutoFix = "auto-fix"
	ActionAskUser = "ask-user"
)

// Finding severity constants: the vocabulary the review prompt instructs
// agents to use, ordered most to least severe.
const (
	FindingSeverityError   = "error"
	FindingSeverityWarning = "warning"
	FindingSeverityInfo    = "info"
)

// This package owns the finding severity and action vocabularies. Callers that
// accept a severity or action from outside a pipeline agent - a hand-written
// eval miss, an IPC payload - validate against these rather than keeping their
// own copy of the list.
var (
	knownFindingSeverities = []string{FindingSeverityError, FindingSeverityWarning, FindingSeverityInfo}
	knownFindingActions    = []string{ActionAutoFix, ActionAskUser, ActionNoOp}
)

// NormalizeFindingSeverity trims and lower-cases one severity so equivalent
// spellings compare equal. It does not check membership; see
// IsKnownFindingSeverity.
func NormalizeFindingSeverity(severity string) string {
	return strings.ToLower(strings.TrimSpace(severity))
}

// NormalizeFindingAction trims and lower-cases one action. It does not check
// membership; see IsKnownFindingAction.
func NormalizeFindingAction(action string) string {
	return strings.ToLower(strings.TrimSpace(action))
}

// IsKnownFindingSeverity reports whether severity, once normalized, is part of
// the review severity vocabulary.
func IsKnownFindingSeverity(severity string) bool {
	return slices.Contains(knownFindingSeverities, NormalizeFindingSeverity(severity))
}

// IsKnownFindingAction reports whether action, once normalized, is part of the
// finding action vocabulary.
func IsKnownFindingAction(action string) bool {
	return slices.Contains(knownFindingActions, NormalizeFindingAction(action))
}

// KnownFindingSeverities returns the severity vocabulary, for error messages
// that have to name what they accept.
func KnownFindingSeverities() []string { return slices.Clone(knownFindingSeverities) }

// KnownFindingActions returns the action vocabulary, for error messages that
// have to name what they accept.
func KnownFindingActions() []string { return slices.Clone(knownFindingActions) }

// Finding source constants. An empty Source is treated as agent-produced.
const (
	FindingSourceAgent = "agent"
	FindingSourceUser  = "user"
)

const (
	FindingReviewScopeSource                = "source"
	FindingReviewScopePipelineOwnedDelivery = "pipeline-owned-delivery"
	FindingReviewScopeExternalDelivery      = "external-delivery"
)

const (
	FindingsRiskScopeSourceOrExternal      = "source-or-external"
	FindingsRiskScopePipelineOwnedDelivery = "pipeline-owned-delivery"
)

// Finding category constants for the CI step's check findings. The CI step
// turns each settled issue on the pull request into one finding and the fix
// half routes by this category: a check finding names its provider check in
// Finding.Check, a merge-conflict finding asks for a rebase, a transient
// finding is a provider-attributed outcome no code change can clear, and a
// review-bot finding carries one unresolved comment from a third-party
// review bot's check.
const (
	FindingCategoryCICheck         = "ci-check"
	FindingCategoryCIMergeConflict = "ci-merge-conflict"
	FindingCategoryCITransient     = "ci-transient"
	FindingCategoryCIReviewBot     = "ci-review-bot"
)

// FindingCategoryReviewQuestion marks the synthetic finding the review step
// emits for each question its reviewer asked and nobody has answered yet. It
// is always an ask-user warning, which is what parks the step in
// waiting-on-answers; the ID is derived from the question id so the same
// question keeps the same finding across rounds. See
// docs/src/content/docs/concepts/review-conversation.md.
const FindingCategoryReviewQuestion = "review-question"

// FindingCategoryTestCommand marks the deterministic finding produced when a
// configured test command (commands.test, commands.test_related, or
// commands.test_browser) exits non-zero. The Test step's
// ApprovalOverrideVerifier keys on it so an approval over that failure is
// recorded as an override rather than a silent green completion.
const FindingCategoryTestCommand = "test-command"

// FindingCategoryOldMainTest marks one of main's old tests that passes on main
// and fails, or is missing, against the branch while the branch's own tests
// all pass (internal/maintests). It is emitted only with the
// OLD_MAIN_TESTS_ONLY outcome, and by the Review step for a rejected or
// ask-captain override.
const FindingCategoryOldMainTest = "old-main-test"

// FindingCategoryBaseMergeConflict marks one file that conflicts when the
// Merge step (the rebase step) merges the base into the branch, or one that
// still holds a conflict marker the coding agent's merge left. It is emitted
// only with the internal/basemerge.Flag outcome.
const FindingCategoryBaseMergeConflict = "base-merge-conflict"

// MainTest is one of main's old tests run against the branch: main's version
// of a test file the branch changed, moved or deleted.
type MainTest struct {
	File string `json:"file"`
	// Name is empty for a file nothing could name a test in (not-run only).
	Name   string `json:"name,omitempty"`
	Status string `json:"status"`
	// MainBlob is the git blob of main's version of File, which an override
	// must quote: a different blob voids it.
	MainBlob string `json:"main_blob,omitempty"`
	// BranchFile is the branch's version of File (moved files differ), or ""
	// when the branch deleted it.
	BranchFile string `json:"branch_file,omitempty"`
	// BranchBlob is the branch's version's blob, "" when deleted. An approval
	// carries to a later run only for the same MainBlob and BranchBlob.
	BranchBlob string `json:"branch_blob,omitempty"`
	Browser    bool   `json:"browser,omitempty"`
	// Detail says why a test was not run.
	Detail string `json:"detail,omitempty"`
	// Override is the caller's override that covers this test in this run.
	Override *MainTestOverride `json:"override,omitempty"`
}

// MainTestOverride is one line of an `axi run --main-test-overrides` file:
// the coding agent's proposal that one old test is outdated. Exactly one of
// Decision (a decision key) and Task (words quoted from --intent) is set.
type MainTestOverride struct {
	File     string `json:"file"`
	Name     string `json:"name"`
	Status   string `json:"status"`
	MainBlob string `json:"main_blob"`
	Reason   string `json:"reason"`
	Decision string `json:"decision,omitempty"`
	Task     string `json:"task,omitempty"`
}

// Test scenario results. The Test step records one scenario per configured
// command it ran and the Screenshots step one per judged screenshot, each pass
// or fail. ScenarioResultUntested is only ever read from a payload an older
// daemon wrote, when an agent drove scenarios.
const (
	ScenarioResultPass     = "pass"
	ScenarioResultFail     = "fail"
	ScenarioResultUntested = "untested"
)

// Test verdicts: go when every command (or screenshot) passed, no-go when any
// failed. TestVerdictInconclusive and TestVerdictNoSurface are only ever read
// from a payload an older daemon's Test agent wrote.
const (
	TestVerdictGo           = "go"
	TestVerdictNoGo         = "no-go"
	TestVerdictInconclusive = "inconclusive"
	TestVerdictNoSurface    = "no-surface"
)

var knownTestVerdicts = []string{TestVerdictGo, TestVerdictNoGo, TestVerdictInconclusive, TestVerdictNoSurface}

// IsKnownTestVerdict reports whether verdict is part of the verdict vocabulary.
func IsKnownTestVerdict(verdict string) bool {
	return slices.Contains(knownTestVerdicts, verdict)
}

// Finding represents a single review, test, lint, or PR comment finding.
type Finding struct {
	ID               string `json:"id,omitempty"`
	Severity         string `json:"severity"`
	File             string `json:"file,omitempty"`
	Line             int    `json:"line,omitempty"`
	Description      string `json:"description"`
	Action           string `json:"action"`
	Source           string `json:"source,omitempty"`
	UserInstructions string `json:"user_instructions,omitempty"`
	ReviewScope      string `json:"review_scope,omitempty"`
	// Category separates the combined document+lint housekeeping pass's
	// findings into their owning gates and the CI step's findings by kind
	// (see the FindingCategoryCI* constants). Empty everywhere else.
	Category string `json:"category,omitempty"`
	// Check is the provider check name a CI finding was derived from. CheckID
	// is the provider's opaque identity for that exact check, so same-named
	// checks remain distinct through selection and repair. Both are empty on
	// every non-CI finding.
	Check   string `json:"check,omitempty"`
	CheckID string `json:"check_id,omitempty"`
}

// TestScenario is one checked thing and its result: a configured test command
// the Test step ran, or a screenshot the Screenshots step judged. Live is true
// when the check drove the real running product (the browser command and the
// screenshots it saved); a unit-test command is not live.
type TestScenario struct {
	Name     string `json:"name"`
	Result   string `json:"result"`
	Live     bool   `json:"live"`
	Evidence string `json:"evidence"`
	Reason   string `json:"reason"`
}

// LiveScenarioCounts returns how many of scenarios were driven live against
// the real product, and how many there are in total.
func LiveScenarioCounts(scenarios []TestScenario) (live, total int) {
	for _, s := range scenarios {
		total++
		if s.Live {
			live++
		}
	}
	return live, total
}

// TestArtifact describes evidence produced by the test step for human review.
type TestArtifact struct {
	Kind    string `json:"kind,omitempty"`
	Label   string `json:"label"`
	Path    string `json:"path,omitempty"`
	URL     string `json:"url,omitempty"`
	Content string `json:"content,omitempty"`
}

type findingWire struct {
	ID                  string `json:"id,omitempty"`
	Severity            string `json:"severity"`
	File                string `json:"file,omitempty"`
	Line                int    `json:"line,omitempty"`
	Description         string `json:"description"`
	Action              string `json:"action"`
	Source              string `json:"source,omitempty"`
	UserInstructions    string `json:"user_instructions,omitempty"`
	ReviewScope         string `json:"review_scope,omitempty"`
	Category            string `json:"category,omitempty"`
	Check               string `json:"check,omitempty"`
	CheckID             string `json:"check_id,omitempty"`
	RequiresHumanReview *bool  `json:"requires_human_review,omitempty"`
}

// WithdrawnFinding is one carried finding an answer round retracted, naming
// the finding by the id it was carried under and why the answer disproved it.
type WithdrawnFinding struct {
	ID     string `json:"id"`
	Reason string `json:"reason,omitempty"`
}

// Findings is the structured findings payload exchanged across pipeline, IPC, and TUI.
//
// Scenarios and Verdict are the Test and Screenshots steps' record of what was
// checked and the result. Both are omitempty and decode as their zero values
// from every payload written before they existed, so an older recorded run
// still parses and simply renders no scenario table.
type Findings struct {
	Items   []Finding `json:"findings"`
	Summary string    `json:"summary"`
	// ReviewedPaths is the review step's coverage record: the changed files the
	// review turn actually examined and judged. It is the positive-verification
	// signal that lets a finding the operator selected for a fix leave the
	// outstanding set (see pipeline.resolveVerifiedFindingsJSON). A review turn
	// that does not list a path has not proven anything about it, so silence is
	// never read as resolution. Empty on every non-review payload.
	ReviewedPaths []string `json:"reviewed_paths,omitempty"`
	// WithdrawnFindings is an answer round's explicit re-adjudication: the
	// carried findings the reviewer now says no longer hold, each with its
	// reason. On an answer round a carried finding leaves the outstanding set
	// ONLY by appearing here. Silence keeps it, so covering a file can no
	// longer clear an unrelated finding in it. Empty on every other payload.
	WithdrawnFindings []WithdrawnFinding `json:"withdrawn_findings,omitempty"`
	Tested            []string           `json:"tested,omitempty"`
	TestingSummary    string             `json:"testing_summary,omitempty"`
	Artifacts         []TestArtifact     `json:"artifacts,omitempty"`
	Scenarios         []TestScenario     `json:"scenarios,omitempty"`
	Verdict           string             `json:"verdict,omitempty"`
	TestedHeadSHA     string             `json:"tested_head_sha,omitempty"`
	RiskLevel         string             `json:"risk_level"`
	RiskRationale     string             `json:"risk_rationale"`
	RiskScope         string             `json:"risk_scope,omitempty"`
	// MainTests are main's old tests the Test step ran against the branch
	// (internal/maintests): on the Test step's payload only, and bounded there.
	MainTests []MainTest `json:"main_tests,omitempty"`
}

type findingsWire struct {
	Items             []Finding          `json:"findings"`
	Legacy            []Finding          `json:"items"`
	Summary           string             `json:"summary"`
	ReviewedPaths     []string           `json:"reviewed_paths"`
	WithdrawnFindings []WithdrawnFinding `json:"withdrawn_findings"`
	Tested            []string           `json:"tested"`
	TestingSummary    string             `json:"testing_summary"`
	Artifacts         []TestArtifact     `json:"artifacts"`
	Scenarios         []TestScenario     `json:"scenarios"`
	Verdict           string             `json:"verdict"`
	TestedHeadSHA     string             `json:"tested_head_sha"`
	RiskLevel         string             `json:"risk_level"`
	RiskRationale     string             `json:"risk_rationale"`
	RiskScope         string             `json:"risk_scope"`
	MainTests         []MainTest         `json:"main_tests"`
	// A new field must be added here and copied in ParseFindingsJSON below,
	// or it is silently dropped on every parse.
}

// ParseFindingsJSON decodes findings JSON, accepting current and legacy item
// keys plus legacy requires_human_review fields.
func ParseFindingsJSON(raw string) (Findings, error) {
	var wire findingsWire
	if err := json.Unmarshal([]byte(raw), &wire); err != nil {
		return Findings{}, err
	}
	items := wire.Items
	if len(items) == 0 && len(wire.Legacy) > 0 {
		items = wire.Legacy
	}
	return Findings{
		Items:             items,
		Summary:           wire.Summary,
		ReviewedPaths:     wire.ReviewedPaths,
		WithdrawnFindings: wire.WithdrawnFindings,
		Tested:            wire.Tested,
		TestingSummary:    wire.TestingSummary,
		Artifacts:         wire.Artifacts,
		Scenarios:         wire.Scenarios,
		Verdict:           wire.Verdict,
		TestedHeadSHA:     wire.TestedHeadSHA,
		RiskLevel:         wire.RiskLevel,
		RiskRationale:     wire.RiskRationale,
		RiskScope:         wire.RiskScope,
		MainTests:         wire.MainTests,
	}, nil
}

// FindingsMetadata returns findings with its items dropped, so every helper
// that re-selects items keeps the whole evidence payload - tested commands,
// artifacts, scenarios, verdict, risk - without re-enumerating those fields at
// each call site. Enumerating them is how a new evidence field gets silently
// dropped by a filter written before it existed; the artifact list was already
// being lost that way by the pipeline's own merge and filter helpers.
//
// It is exported because those helpers live in internal/pipeline rather than
// here: this package owns what the payload contains, so it owns the answer to
// "keep everything except the items".
func FindingsMetadata(findings Findings) Findings {
	findings.Items = nil
	return findings
}

// NormalizeFindings assigns deterministic IDs to findings that do not have one yet.
func NormalizeFindings(findings Findings, prefix string) Findings {
	for i := range findings.Items {
		if findings.Items[i].ID != "" {
			continue
		}
		findings.Items[i].ID = prefix + "-" + itoa(i+1)
	}
	return findings
}

// HasAskUserFindings returns true if any finding has an effective action of
// "ask-user". It uses ActionOrDefault so an empty/missing action (which now
// defaults to ask-user) parks for a human, keeping this in agreement with
// AutoFixableFindings: an unclassified finding is never auto-fixed and is
// always caught here as ask-user.
func HasAskUserFindings(findings Findings) bool {
	for _, item := range findings.Items {
		if item.ActionOrDefault() == ActionAskUser {
			return true
		}
	}
	return false
}

// HasActionableFindings reports whether any finding warrants a fix - that is,
// any finding whose effective action is not "no-op". Findings that are purely
// informational ("no-op") are not actionable and need no fix, so a step whose
// findings are all no-op (or that has no findings) returns false. This is what
// yolo / auto-resolve uses to decide whether to fix a gate's findings or just
// accept the step as-is.
func HasActionableFindings(findings Findings) bool {
	for _, item := range findings.Items {
		if item.ActionOrDefault() != ActionNoOp {
			return true
		}
	}
	return false
}

// HasReviewQuestion reports whether a gate is parked on a question its
// reviewer asked and nobody has answered.
//
// It qualifies HasActionableFindings above, which counts an open question as
// actionable because its action is ask-user. That is right for every other
// ask-user finding and wrong for this one: a question is resolved by an
// ANSWER, not by a verdict and not by a fix, so yolo / auto-resolve has to
// recognize it and stand aside rather than treating it as standing consent.
// Keyed on the category, never on the finding ID's "question-" prefix, so an
// agent-authored finding that happens to be named that way is never mistaken
// for one.
func HasReviewQuestion(findings Findings) bool {
	for _, item := range findings.Items {
		if item.Category == FindingCategoryReviewQuestion {
			return true
		}
	}
	return false
}

// MarshalFindingsJSON encodes findings using the current wire shape.
func MarshalFindingsJSON(findings Findings) (string, error) {
	raw, err := json.Marshal(findings)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

func itoa(v int) string {
	if v == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	return string(buf[i:])
}

func (f *Finding) UnmarshalJSON(data []byte) error {
	var wire findingWire
	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}
	f.ID = wire.ID
	f.Severity = wire.Severity
	f.File = wire.File
	f.Line = wire.Line
	f.Description = wire.Description
	f.Action = wire.Action
	f.Source = wire.Source
	f.UserInstructions = wire.UserInstructions
	f.ReviewScope = wire.ReviewScope
	f.Category = wire.Category
	f.Check = wire.Check
	f.CheckID = wire.CheckID
	if f.Action == "" && wire.RequiresHumanReview != nil {
		if *wire.RequiresHumanReview {
			f.Action = ActionAskUser
		} else {
			f.Action = ActionAutoFix
		}
	}
	return nil
}

// ActionOrDefault resolves a finding's effective action, defaulting an
// empty/missing action to ask-user (park), not auto-fix. This closes a
// fail-open hole: an unclassified finding on a non-schema path (a legacy
// requires_human_review omission, an IPC- or user-supplied finding) must
// route to a human rather than be silently auto-applied. It also matches the
// review prompt's own "When in doubt, default to ask-user" instruction.
// (MergeUserOverrides still stamps user-*added* findings auto-fix explicitly -
// a user who hand-adds a finding is asking for a fix.)
func (f Finding) ActionOrDefault() string {
	if f.Action == "" {
		return ActionAskUser
	}
	return f.Action
}
