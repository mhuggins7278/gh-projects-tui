package ui

import (
	"strings"

	"github.com/mhuggins7278/gh-projects-tui/internal/github"
)

// Items are kept in project position order. Expanded lists supply hierarchy
// and children outside saved membership. A child also in items is projected
// from the current root record so it shares confirmed and optimistic changes.
type projectItemsState struct {
	items              []github.Item
	positions          map[string]int
	tableSubIssues     map[string]*subIssueState
	optimisticChildren map[string]github.Item
}

// Replace the ordered saved-view membership after a read or projection.
func (s *projectItemsState) replaceProjectItems(items []github.Item) {
	s.items = items
	s.positions = nil
}

func (s *projectItemsState) appendProjectItems(items []github.Item) {
	if len(items) == 0 {
		return
	}
	s.items = append(s.items, items...)
	s.positions = nil
}

func (s *projectItemsState) positionOf(id string) int {
	if s.positions == nil {
		s.positions = make(map[string]int, len(s.items))
		for i, item := range s.items {
			s.positions[item.ID] = i
		}
	}
	if pos, ok := s.positions[id]; ok {
		return pos
	}
	return -1
}

func (s *projectItemsState) removeProjectItem(id string) {
	index := s.positionOf(id)
	if index < 0 {
		return
	}
	remaining := make([]github.Item, 0, len(s.items)-1)
	remaining = append(remaining, s.items[:index]...)
	remaining = append(remaining, s.items[index+1:]...)
	s.replaceProjectItems(remaining)
}

func (m *Model) patchProjectItem(id string, patch func(*github.Item)) {
	m.projectionRevision++
	if index := m.positionOf(id); index >= 0 {
		patch(&m.items[index])
	}
	for _, children := range m.tableSubIssues {
		if index := projectItemIndex(children.items, id); index >= 0 {
			patch(&children.items[index])
		}
	}
}

// Project membership comes from the saved view. A nested item can be writable
// without appearing in that membership. Keep its pending value in the tree.
func (m *Model) setMutationProjection(session *boardMutationSession, items []github.Item, optimistic bool) {
	m.clearOptimisticChildren()
	filtered := session.fieldEdited || strings.TrimSpace(session.view.Filter) != ""
	if !filtered {
		m.replaceProjectItems(items)
		return
	}
	var editedChildren map[string]bool
	if optimistic && session.fieldEdited && m.isTable() {
		for _, intent := range session.intents {
			if intent.kind == boardMutationSetField && !session.visibleItemIDs[intent.itemID] {
				if editedChildren == nil {
					editedChildren = make(map[string]bool)
				}
				editedChildren[intent.itemID] = true
			}
		}
	}
	visible := make([]github.Item, 0, min(len(items), len(session.visibleItemIDs)))
	for _, item := range items {
		if session.visibleItemIDs[item.ID] {
			visible = append(visible, item)
		} else if editedChildren[item.ID] {
			if m.optimisticChildren == nil {
				m.projectionRevision++
				m.optimisticChildren = make(map[string]github.Item)
			}
			m.optimisticChildren[item.ID] = item
		}
	}
	m.replaceProjectItems(visible)
}

func (m *Model) clearOptimisticChildren() {
	if m.optimisticChildren != nil {
		m.optimisticChildren = nil
		m.projectionRevision++
	}
}

func (m Model) pendingProjectItemRemoval() string {
	if m.tableAction != nil && m.tableAction.phase != "confirm" && m.tableAction.scope.matches(m) {
		return m.tableAction.itemID
	}
	return ""
}
