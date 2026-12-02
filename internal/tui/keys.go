package tui

import (
	tea "github.com/charmbracelet/bubbletea"
	"github.com/kunchenguid/no-mistakes/internal/pipeline"
	"github.com/kunchenguid/no-mistakes/internal/types"
)

func (m Model) handleKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := msg.String()

	if m.syncConfirm {
		switch key {
		case "esc":
			m.syncConfirm = false
			return m, nil
		case "u", "enter":
			if m.syncRefreshing {
				return m, nil
			}
			m.syncRefreshing = true
			return m, m.applySyncCmd()
		case "q", "ctrl+c":
			m.quitting = true
			return m, tea.Sequence(tea.SetWindowTitle(""), tea.Quit)
		default:
			return m, nil
		}
	}

	if m.recoverConfirm {
		switch key {
		case "esc":
			m.recoverConfirm = false
			return m, nil
		case "u", "enter":
			if m.syncRefreshing {
				return m, nil
			}
			m.syncRefreshing = true
			return m, m.applyRecoverCmd()
		case "q", "ctrl+c":
			m.quitting = true
			return m, tea.Sequence(tea.SetWindowTitle(""), tea.Quit)
		default:
			return m, nil
		}
	}

	// Reset abort confirmation on any key except 'x'.
	if key != "x" {
		m.confirmAbort = false
	}

	// Auto-dismiss help on any key except ? (toggle) and esc (handled below).
	if m.showHelp && key != "?" && key != "esc" {
		m.showHelp = false
	}

	switch key {
	case "q", "ctrl+c":
		m.quitting = true
		return m, tea.Sequence(tea.SetWindowTitle(""), tea.Quit)

	case "?":
		m.showHelp = !m.showHelp
		return m, nil

	case "esc":
		if m.showHelp {
			m.showHelp = false
			return m, nil
		}
		if m.showDiff {
			m.showDiff = false
			m.diffOffset = 0
			return m, nil
		}

	case "d":
		if step := awaitingStep(m.steps); step != nil {
			if raw, ok := m.stepDiffs[step.StepName]; ok && raw != "" {
				m.showDiff = !m.showDiff
				if m.showDiff {
					m.diffOffset = m.diffOffsetForCurrentFinding(step.StepName)
				} else {
					m.diffOffset = 0
				}
			}
		}
		return m, nil

	case "n":
		if m.showDiff {
			if step := awaitingStep(m.steps); step != nil {
				m.moveFindingCursor(step.StepName, 1)
				m.diffOffset = m.diffOffsetForCurrentFinding(step.StepName)
			}
		}
		return m, nil

	case "p":
		if m.showDiff {
			if step := awaitingStep(m.steps); step != nil {
				m.moveFindingCursor(step.StepName, -1)
				m.diffOffset = m.diffOffsetForCurrentFinding(step.StepName)
			}
		}
		return m, nil

	case "j", "down":
		if m.showDiff {
			m.diffOffset++
		} else if step := awaitingStep(m.steps); step != nil {
			m.moveFindingCursor(step.StepName, 1)
		}
		return m, nil

	case "k", "up":
		if m.showDiff && m.diffOffset > 0 {
			m.diffOffset--
		} else if !m.showDiff {
			if step := awaitingStep(m.steps); step != nil {
				m.moveFindingCursor(step.StepName, -1)
			}
		}
		return m, nil

	case "g", "home":
		if m.showDiff {
			m.diffOffset = 0
		} else if step := awaitingStep(m.steps); step != nil {
			m.findingCursor[step.StepName] = 0
		}
		return m, nil

	case "G", "end":
		if m.showDiff {
			m.diffOffset = 1<<31 - 1 // large value, renderDiff clamps
		} else if step := awaitingStep(m.steps); step != nil {
			items := m.findingItems(step.StepName)
			if len(items) > 0 {
				m.findingCursor[step.StepName] = len(items) - 1
			}
		}
		return m, nil

	case "ctrl+d":
		if m.showDiff {
			half := (m.height - 15) / 2
			if half < 1 {
				half = 1
			}
			m.diffOffset += half
		} else if step := awaitingStep(m.steps); step != nil {
			half := (m.height - 20) / 3 / 2
			if half < 1 {
				half = 1
			}
			m.moveFindingCursor(step.StepName, half)
		}
		return m, nil

	case "ctrl+u":
		if m.showDiff {
			half := (m.height - 15) / 2
			if half < 1 {
				half = 1
			}
			m.diffOffset -= half
			if m.diffOffset < 0 {
				m.diffOffset = 0
			}
		} else if step := awaitingStep(m.steps); step != nil {
			half := (m.height - 20) / 3 / 2
			if half < 1 {
				half = 1
			}
			m.moveFindingCursor(step.StepName, -half)
		}
		return m, nil

	case "u":
		if m.syncRefreshing || m.branchSync == nil {
			return m, nil
		}
		if recoverableBranchSync(m.branchSync) && m.syncRecover != nil {
			m.err = nil
			m.recoverConfirm = true
			return m, nil
		}
		if m.syncRefresh == nil || m.branchSync.NextAction == nil || m.branchSync.NextAction.Code != "sync" {
			return m, nil
		}
		m.syncRefreshing = true
		m.err = nil
		return m, m.refreshSyncCmd()

	case "y":
		m.yoloMode = !m.yoloMode
		if m.yoloMode {
			return m, m.maybeAutoApproveCmd()
		}
		return m, nil

	case "a":
		return m, m.respondCmd(types.ActionApprove)
	case "s":
		return m, m.respondCmd(types.ActionSkip)
	case "o":
		if m.run != nil && m.run.PRURL != nil && *m.run.PRURL != "" {
			return m, openBrowserCmd(*m.run.PRURL)
		}
		return m, nil
	case "r":
		if step := awaitingStep(m.steps); step != nil && pipeline.RetryAllowed(m.stepFindings[step.StepName]) {
			return m, m.respondCmd(types.ActionRetry)
		}
		if m.reviewRetryAvailable() {
			return m, m.retryReviewCmd()
		}
		if m.rerunPending || !canRerun(m.run) {
			return m, nil
		}
		m.rerunPending = true
		m.rerunRequestID++
		return m, m.rerunCmd(m.rerunRequestID)
	case "x":
		if m.done || m.run == nil {
			return m, nil
		}
		if m.confirmAbort {
			m.confirmAbort = false
			return m, m.cancelRunCmd()
		}
		m.confirmAbort = true
		return m, nil
	}
	return m, nil
}
