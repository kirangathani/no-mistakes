package tui

import (
	"github.com/kunchenguid/no-mistakes/internal/types"
)

// stepHasActionableFindings reports whether the step's findings include at
// least one actionable finding, i.e. anything other than a purely
// informational "no-op". Yolo approves only a gate that has none.
func (m Model) stepHasActionableFindings(step types.StepName) bool {
	return types.HasActionableFindings(types.Findings{Items: m.findingItems(step)})
}

// findingItems returns the findings rendered for the step. The cursor is
// tracked against this list.
func (m *Model) findingItems(step types.StepName) []finding {
	f, err := parseFindings(m.stepFindings[step])
	if err != nil || f == nil {
		return nil
	}
	return f.Items
}

// resetFindingCursor puts the cursor back on the first finding, as a newly
// parked gate starts.
func (m *Model) resetFindingCursor(step types.StepName) {
	if m.findingCursor == nil {
		m.findingCursor = make(map[types.StepName]int)
	}
	m.findingCursor[step] = 0
}

// diffOffsetForCurrentFinding returns the diff scroll offset that corresponds
// to the current finding's file:line. Returns 0 if no match.
func (m Model) diffOffsetForCurrentFinding(step types.StepName) int {
	items := m.findingItems(step)
	if len(items) == 0 {
		return 0
	}
	cursor := m.findingCursor[step]
	if cursor < 0 || cursor >= len(items) {
		return 0
	}
	item := items[cursor]
	if item.File == "" {
		return 0
	}
	raw := m.stepDiffs[step]
	if raw == "" {
		return 0
	}
	lines := parseDiffLines(raw)
	return findDiffOffset(lines, item.File, item.Line)
}

func (m *Model) moveFindingCursor(step types.StepName, delta int) {
	items := m.findingItems(step)
	if len(items) == 0 {
		return
	}
	cur := m.findingCursor[step] + delta
	if cur < 0 {
		cur = 0
	}
	if cur >= len(items) {
		cur = len(items) - 1
	}
	m.findingCursor[step] = cur
}
