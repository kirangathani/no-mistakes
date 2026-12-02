package steps

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/kunchenguid/no-mistakes/internal/config"
	"github.com/kunchenguid/no-mistakes/internal/pipeline"
	"github.com/kunchenguid/no-mistakes/internal/types"
)

// Finding represents a single code review or lint finding.
type Finding = types.Finding

// Findings is the structured output from a pipeline step agent call.
type Findings = types.Findings

func unmarshalRequiredFindings(raw []byte, findings *Findings, requireNonEmptySummary bool) error {
	parsed, err := types.ParseFindingsJSON(string(raw))
	if err != nil {
		return err
	}
	var payload struct {
		Summary  *string            `json:"summary"`
		Findings *[]json.RawMessage `json:"findings"`
		Items    *[]json.RawMessage `json:"items"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return err
	}
	if payload.Findings == nil && payload.Items == nil {
		return fmt.Errorf("missing findings array")
	}
	if payload.Summary == nil {
		return fmt.Errorf("missing summary")
	}
	if requireNonEmptySummary && strings.TrimSpace(*payload.Summary) == "" {
		return fmt.Errorf("missing summary")
	}
	for i, item := range parsed.Items {
		switch item.Severity {
		case "error", "warning", "info":
		default:
			return fmt.Errorf("finding %d missing severity", i)
		}
		if strings.TrimSpace(item.Description) == "" {
			return fmt.Errorf("finding %d missing description", i)
		}
		switch item.Action {
		case types.ActionNoOp, types.ActionAutoFix, types.ActionAskUser:
		default:
			return fmt.Errorf("finding %d missing action", i)
		}
	}
	*findings = parsed
	return nil
}

// findingsSchema is the JSON schema for structured findings output.
var findingsSchema = json.RawMessage(`{
	"type": "object",
	"properties": {
		"findings": {
			"type": "array",
			"items": {
				"type": "object",
				"properties": {
					"id": {"type": "string"},
					"severity": {"type": "string", "enum": ["error", "warning", "info"]},
					"file": {"type": "string"},
					"line": {"type": "integer"},
					"description": {"type": "string"},
					"action": {"type": "string", "enum": ["no-op", "auto-fix", "ask-user"]}
				},
				"required": ["severity", "description", "action"]
			}
		},
		"summary": {"type": "string"},
		"tested": {
			"type": "array",
			"items": {"type": "string"}
		},
		"testing_summary": {
			"type": "string"
		}
	},
	"required": ["findings", "summary"]
}`)

// reviewFindingsSchema is the JSON schema for structured review output with risk assessment.
// Field order matters for chain-of-thought: findings first, then risk level, then rationale.
var reviewFindingsSchema = json.RawMessage(`{
	"type": "object",
	"properties": {
		"findings": {
			"type": "array",
			"items": {
				"type": "object",
				"properties": {
					"id": {"type": "string"},
					"severity": {"type": "string", "enum": ["error", "warning", "info"]},
					"file": {"type": "string"},
					"line": {"type": "integer"},
					"description": {"type": "string"},
					"action": {"type": "string", "enum": ["no-op", "auto-fix", "ask-user"]},
					"review_scope": {"type": "string", "enum": ["source", "pipeline-owned-delivery", "external-delivery"]}
				},
				"required": ["severity", "description", "action", "review_scope"]
			}
		},
		"reviewed_paths": {
			"type": "array",
			"items": {"type": "string"},
			"description": "Exact set of changed files this pass actually read and judged; a file omitted here is treated as unverified"
		},
		"tested": {
			"type": "array",
			"items": {"type": "string"}
		},
		"testing_summary": {
			"type": "string"
		},
		"risk_level": {"type": "string", "enum": ["low", "medium", "high"]},
		"risk_rationale": {"type": "string"},
		"risk_scope": {"type": "string", "enum": ["source-or-external", "pipeline-owned-delivery"]}
	},
	"required": ["findings", "risk_level", "risk_rationale", "risk_scope"]
}`)

// WithCustomGates returns the run's step sequence: the given core pipeline
// with each repository-declared gate inserted immediately after its anchor core
// step. The core sequence is never reordered and never loses a member, so the
// gates a repository adds can only lengthen what a pass means.
func WithCustomGates(core []pipeline.Step, gates []config.Gate) []pipeline.Step {
	if len(gates) == 0 || IsDemoMode() {
		return core
	}
	anchored := make(map[types.StepName][]pipeline.Step, len(gates))
	for _, gate := range gates {
		anchored[gate.After] = append(anchored[gate.After], &CustomGateStep{Gate: gate})
	}
	sequence := make([]pipeline.Step, 0, len(core)+len(gates))
	for _, step := range core {
		sequence = append(sequence, step)
		sequence = append(sequence, anchored[step.Name()]...)
	}
	return sequence
}

// AllSteps returns the fixed core pipeline step sequence.
// When NM_DEMO=1, it returns mock steps for demo recordings.
func AllSteps() []pipeline.Step {
	if IsDemoMode() {
		return DemoSteps()
	}
	return []pipeline.Step{
		&IntentStep{},
		&RebaseStep{},
		&LintStep{},
		&TestStep{},
		&ReviewStep{},
		&ScreenshotsStep{},
		&DocumentStep{},
		&PushStep{},
		&PRStep{},
		&CIStep{},
	}
}
