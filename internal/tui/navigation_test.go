package tui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
	"github.com/kunchenguid/no-mistakes/internal/types"
	"github.com/muesli/termenv"
)

func TestModel_View_HelpOverlay_ShowsEscBackInDiffMode(t *testing.T) {
	// Help overlay in diff mode should show Esc as "back to findings".
	lipgloss.SetColorProfile(termenv.Ascii)
	run := testRun()
	run.Steps[0].Status = types.StepStatusAwaitingApproval
	m := NewModel("", nil, run)
	m.width = 80
	m.height = 40
	m.showHelp = true
	m.showDiff = true
	m.stepDiffs[types.StepReview] = "diff --git a/foo.go b/foo.go\n"
	m.stepFindings[types.StepReview] = `[{"id":"1","file":"foo.go","line":10,"description":"test","severity":"error"}]`

	output := stripANSI(m.View())

	if !strings.Contains(output, "esc") || !strings.Contains(output, "back") {
		t.Errorf("help overlay in diff mode should show 'esc' with 'back' description, got:\n%s", output)
	}
}

func TestModel_View_HelpOverlay_NoEscBackOutsideDiffMode(t *testing.T) {
	// Help overlay NOT in diff mode should NOT show the "back to findings" hint.
	lipgloss.SetColorProfile(termenv.Ascii)
	run := testRun()
	run.Steps[0].Status = types.StepStatusAwaitingApproval
	m := NewModel("", nil, run)
	m.width = 80
	m.height = 40
	m.showHelp = true
	m.showDiff = false

	output := stripANSI(m.View())

	// Should not contain "esc" + "back" combination.
	if strings.Contains(output, "back to findings") {
		t.Errorf("help overlay should NOT show 'back to findings' when not in diff mode, got:\n%s", output)
	}
}

// Severity count badges tests removed - counts are now in the box title, not body.

func TestModel_View_HelpOverlay_HidesNavigationWhenNoAwaitingStep(t *testing.T) {
	lipgloss.SetColorProfile(termenv.Ascii)
	run := testRun()
	// All steps pending - no step awaiting approval, no diff available.
	m := NewModel("", nil, run)
	m.width = 80
	m.height = 40
	m.showHelp = true

	view := m.View()
	plain := stripANSI(view)

	// Navigation keys should NOT be shown since they're no-ops without an awaiting step.
	if strings.Contains(plain, "j/k") {
		t.Errorf("help should hide j/k navigation when no step awaiting, got:\n%s", plain)
	}
	if strings.Contains(plain, "g/G") {
		t.Errorf("help should hide g/G when no step awaiting, got:\n%s", plain)
	}
	if strings.Contains(plain, "Ctrl+d/u") {
		t.Errorf("help should hide Ctrl+d/u when no step awaiting, got:\n%s", plain)
	}
	// "Navigation" section title should NOT appear.
	if strings.Contains(plain, "Navigation") {
		t.Errorf("help should hide Navigation section when no step awaiting, got:\n%s", plain)
	}
}

func TestModel_View_HelpOverlay_ShowsOnlyQAndHelpWhenNoActions(t *testing.T) {
	lipgloss.SetColorProfile(termenv.Ascii)
	run := testRun()
	// Pipeline running, no step awaiting - minimal help content.
	m := NewModel("", nil, run)
	m.width = 80
	m.height = 40
	m.showHelp = true

	view := m.View()
	plain := stripANSI(view)

	// Should still show q and ? since those always work.
	if !strings.Contains(plain, "detach") {
		t.Errorf("help should show q detach even without actions, got:\n%s", plain)
	}
	if !strings.Contains(plain, "close help") {
		t.Errorf("help should show ? close help even without actions, got:\n%s", plain)
	}
	// Should be in a Help box.
	if !strings.Contains(plain, "Help") {
		t.Errorf("help should still be in a Help titled box, got:\n%s", plain)
	}
}

func TestModel_View_HelpOverlay_ShowsNavigationWhenAwaitingStep(t *testing.T) {
	lipgloss.SetColorProfile(termenv.Ascii)
	run := testRun()
	run.Steps[0].Status = types.StepStatusAwaitingApproval
	m := NewModel("", nil, run)
	m.width = 80
	m.height = 40
	m.showHelp = true

	view := m.View()
	plain := stripANSI(view)

	// Navigation should be shown when a step is awaiting approval.
	if !strings.Contains(plain, "j/k") {
		t.Errorf("help should show j/k navigation when step is awaiting, got:\n%s", plain)
	}
	if !strings.Contains(plain, "Navigation") {
		t.Errorf("help should show Navigation section when step is awaiting, got:\n%s", plain)
	}
}
