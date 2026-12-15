package ui

import (
	"context"
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/mhuggins7278/gh-projects-tui/internal/github"
)

type issueActionState struct {
	id              uint64
	itemID, issueID string
	scope           boardReadScope
	closed, blocked bool
	previousState   string
	readID          uint64
	metadata        *metadataPending
}
type issueReadbackMsg struct {
	actionID, readID uint64
	state            github.IssueState
	err              error
}

type IssueStateSource interface {
	ReadIssueState(context.Context, string) (github.IssueState, error)
}

func (scope boardReadScope) sameProject(m Model) bool {
	return scope.host == m.host && m.selectedOwner != nil && m.selectedProject != nil &&
		scope.owner == *m.selectedOwner && scope.projectNumber == m.selectedProject.Number
}
func (m *Model) startIssueReadback() tea.Cmd {
	pending := m.issueActionPending
	if pending == nil || m.issueActionRefreshing {
		return nil
	}
	if pending.metadata != nil {
		return m.startMetadataReadback(pending)
	}
	pending.readID++
	actionID, readID, issueID := pending.id, pending.readID, pending.issueID
	source := m.source
	m.issueActionRefreshing = true
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), mutationRequestTimeout)
		defer cancel()
		loader, ok := source.(IssueStateSource)
		if !ok {
			return issueReadbackMsg{actionID: actionID, readID: readID, err: fmt.Errorf("issue readback unavailable")}
		}
		state, err := loader.ReadIssueState(ctx, issueID)
		return issueReadbackMsg{actionID: actionID, readID: readID, state: state, err: err}
	}
}
func (m Model) updateIssueReadback(msg issueReadbackMsg) (tea.Model, tea.Cmd) {
	pending := m.issueActionPending
	if pending == nil || msg.actionID != pending.id || msg.readID != pending.readID {
		return m, nil
	}
	m.issueActionRefreshing = false
	wanted := "OPEN"
	if pending.closed {
		wanted = "CLOSED"
	}
	confirmed := msg.err == nil && msg.state.ID == pending.issueID && strings.EqualFold(msg.state.State, wanted)
	if !confirmed {
		pending.blocked = true
		m.mutationLoading = true
		m.status = "Issue outcome unknown; press r to check again, esc returns to the board. Further writes are blocked."
		return m, nil
	}
	delete(m.detailCache, pending.itemID)
	if pending.scope.sameProject(m) {
		m.applyIssueState(pending.itemID, pending.issueID, wanted)
	}
	m.issueActionPending = nil
	m.mutationLoading = false
	m.status = ""
	return m, m.queueIssueViewReload(pending.scope)
}

func (m Model) updateIssueAction(msg issueActionMsg) (tea.Model, tea.Cmd) {
	pending := m.issueActionPending
	if pending == nil || pending.metadata != nil || msg.actionID != pending.id || msg.itemID != pending.itemID {
		return m, nil
	}
	if msg.err != nil && m.quitAfterSaves && !pending.scope.sameProject(m) {
		m.status = "Issue save needs attention: " + msg.err.Error()
	}
	outcome := m.recordSaveResult(msg.err)
	if outcome == saveUncertain {
		pending.blocked = true
		m.mutationLoading = true
		m.status = "Issue outcome unknown; checking its state before another write."
		return m, m.startIssueReadback()
	}
	m.issueActionPending = nil
	m.issueActionRefreshing = false
	m.mutationLoading = false
	if !pending.scope.sameProject(m) {
		return m, nil
	}
	delete(m.detailCache, msg.itemID)
	if outcome == saveRejected {
		m.applyIssueState(pending.itemID, pending.issueID, pending.previousState)
		m.status = "Issue action failed: " + msg.err.Error()
		return m, nil
	}

	state := "OPEN"
	if pending.closed {
		state = "CLOSED"
	}
	m.applyIssueState(pending.itemID, pending.issueID, state)
	m.status = ""
	reload := m.queueIssueViewReload(pending.scope)
	if !m.detailVisible || m.detailItemID != msg.itemID || reload != nil {
		return m, reload
	}
	m.detailRequestID++
	return m, m.loadItemDetailCmd(m.detailItemID, m.detailRequestID, m.currentBoardReadScope())
}

func (m *Model) applyIssueState(itemID, issueID, state string) {
	m.patchProjectItem(itemID, func(item *github.Item) {
		if item.Content != nil && item.Content.ID == issueID {
			content := *item.Content
			content.State = state
			item.Content = &content
		}
	})
	if m.isTable() {
		m.clampTableRow(!m.subIssuesPending())
	} else if m.screen == screenBoard {
		m.clampBoardCursor()
	}
	if m.detailItemID == itemID && m.detail != nil && m.detail.Content != nil && m.detail.Content.ID == issueID {
		content := *m.detail.Content
		content.State = state
		m.detail.Content = &content
	}
}

// Closing/reopening can change server-filter membership. Keep the detail open
// while the user reads it, then re-run the saved filter on returning to the board.
func (m *Model) queueIssueViewReload(origin boardReadScope) tea.Cmd {
	if !origin.sameProject(*m) || m.screen != screenBoard || m.view == nil {
		return nil
	}
	scope := m.currentBoardReadScope()
	if !m.itemsLoading && strings.TrimSpace(m.view.Filter) == "" {
		return nil
	}
	m.pendingIssueReload = &scope
	return m.finishIssueViewReload()
}

func (m *Model) finishIssueViewReload() tea.Cmd {
	if m.pendingIssueReload == nil || m.detailVisible {
		return nil
	}
	scope := m.pendingIssueReload
	m.pendingIssueReload = nil
	if !scope.matches(*m) {
		return nil
	}
	if m.itemsLoading {
		m.pendingMutationReload = scope
		return nil
	}
	return m.startMutationViewRefresh()
}
