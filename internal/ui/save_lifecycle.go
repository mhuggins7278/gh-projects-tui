package ui

import (
	tea "charm.land/bubbletea/v2"
	"github.com/mhuggins7278/gh-projects-tui/internal/github"
)

type saveOutcome uint8

const (
	saveConfirmed saveOutcome = iota
	saveRejected
	saveUncertain
)

func (m *Model) recordSaveResult(err error) saveOutcome {
	if err == nil {
		return saveConfirmed
	}
	m.quitAfterSaves = false
	if github.IsAmbiguousMutationError(err) {
		return saveUncertain
	}
	return saveRejected
}

func (m Model) hasPendingSave() bool {
	return m.commentSave != nil || m.hasPendingProjectSave()
}

func (m Model) hasPendingProjectSave() bool {
	return m.mutationSession != nil || m.issueActionPending != nil || m.mutationLoading ||
		(m.tableAction != nil && m.tableAction.phase != "confirm") ||
		(m.viewFilter != nil && m.viewFilter.saving)
}

func (m Model) saveNeedsAttention() bool {
	return (m.mutationSession != nil && (m.mutationSession.blocked || m.mutationSession.notice != "")) ||
		(m.issueActionPending != nil && m.issueActionPending.blocked && !m.issueActionRefreshing) ||
		(m.tableAction != nil && m.tableAction.phase == "blocked")
}

func (m Model) quit() tea.Cmd {
	if m.cancel != nil {
		m.cancel()
	}
	return tea.Quit
}
