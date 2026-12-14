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
	if pending := m.issueActionPending; pending != nil {
		if msg.actionID != pending.id || msg.itemID != pending.itemID {
			return m, nil
		}
		if msg.err != nil {
			if m.quitAfterSaves && !pending.scope.sameProject(m) {
				m.status = "Issue save needs attention: " + msg.err.Error()
			}
			m.quitAfterSaves = false
		}
		if github.IsAmbiguousMutationError(msg.err) {
			pending.blocked = true
			m.mutationLoading = true
			m.status = "Issue outcome unknown; checking its state before another write."
			return m, m.startIssueReadback()
		}
		if msg.err != nil && pending.scope.sameProject(m) {
			m.applyIssueState(pending.itemID, pending.issueID, pending.previousState)
		}
		m.issueActionPending = nil
		m.issueActionRefreshing = false
		m.mutationLoading = false
		delete(m.detailCache, msg.itemID)
		if !pending.scope.sameProject(m) {
			return m, nil
		}
		if !m.detailVisible || m.detailItemID != msg.itemID {
			if msg.err != nil {
				m.status = "Issue action failed: " + msg.err.Error()
				return m, nil
			}
			m.status = ""
			if msg.err == nil && msg.closed != nil {
				return m, m.queueIssueViewReload(pending.scope)
			}
			return m, nil
		}
	} else if msg.actionID != 0 || msg.generation != m.generation || msg.itemID != m.detailItemID {
		return m, nil
	}
	m.mutationLoading = false
	if msg.err != nil {
		m.quitAfterSaves = false
		if msg.commentID != "" && m.detail != nil && m.detailItemID == msg.itemID {
			detail := *m.detail
			detail.Comments = append([]github.IssueComment(nil), m.detail.Comments...)
			m.detail = &detail
			for index := range m.detail.Comments {
				if m.detail.Comments[index].ID == msg.commentID {
					if github.IsAmbiguousMutationError(msg.err) {
						m.detail.Comments[index].Author = "You (outcome unknown)"
					} else {
						m.detail.Comments[index].Author = "You (not sent)"
					}
				}
			}
		}
		if github.IsAmbiguousMutationError(msg.err) {
			if msg.closed == nil {
				m.status = msg.status
				return m, nil
			}
			m.status = "Issue outcome unknown; refresh details before making another change."
			return m, nil
		}
		m.status = "Issue action failed: " + msg.err.Error()
		return m, nil
	}
	m.status = ""
	if msg.closed != nil {
		state := "OPEN"
		if *msg.closed {
			state = "CLOSED"
		}
		if m.detail != nil && m.detail.Content != nil {
			m.detail.Content.State = state
		}
		for i := range m.items {
			if m.items[i].ID == msg.itemID && m.items[i].Content != nil {
				m.items[i].Content.State = state
			}
		}
		if reload := m.queueIssueViewReload(m.currentBoardReadScope()); reload != nil {
			return m, reload
		}
	}
	m.detailRequestID++
	return m, m.loadItemDetailCmd(m.detailItemID, m.detailRequestID, m.currentBoardReadScope())
}

func (m *Model) applyIssueState(itemID, issueID, state string) {
	update := func(items []github.Item) {
		for i := range items {
			if items[i].ID == itemID && items[i].Content != nil && items[i].Content.ID == issueID {
				content := *items[i].Content
				content.State = state
				items[i].Content = &content
			}
		}
	}
	update(m.items)
	for _, children := range m.tableSubIssues {
		update(children.items)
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
	if !origin.sameProject(*m) || m.screen != screenBoard || m.view == nil || (strings.TrimSpace(m.view.Filter) == "" && !m.isTable()) {
		return nil
	}
	scope := m.currentBoardReadScope()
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
	if invalidator, ok := m.source.(interface{ InvalidateReads() }); ok {
		invalidator.InvalidateReads()
	}
	if m.itemsLoading {
		m.pendingMutationReload = scope
		return nil
	}
	return m.startMutationViewRefresh()
}
