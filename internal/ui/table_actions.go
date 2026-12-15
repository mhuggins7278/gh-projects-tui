package ui

import (
	"context"
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/mhuggins7278/gh-projects-tui/internal/github"
)

type tableItemActionSource interface {
	ArchiveProjectItem(context.Context, string, string) error
	RemoveProjectItem(context.Context, string, string) error
}

type tableActionState struct {
	scope            boardReadScope
	readID           uint64
	itemID           string
	label            string
	remove           bool
	phase            string // confirm, saving, reconciling, blocked
	beforeItems      []github.Item
	beforeFocus      string
	beforeBoardFocus string
}

type tableActionMsg struct {
	scope  boardReadScope
	itemID string
	remove bool
	err    error
}

type tableMoveState struct {
	itemID string
	lanes  []boardLane
	index  int
}

func tableMutationLanes(view *github.View, items []github.Item) []boardLane {
	lanes := lanesForView(view, items)
	if view != nil && len(view.GroupByFields) == 1 && strings.EqualFold(view.GroupByFields[0].Name, "Status") {
		if len(lanes) > 0 && lanes[0].Key != "no-value" {
			lanes = append([]boardLane{{Key: "no-value", Name: "No Status"}}, lanes...)
		}
	}
	return lanes
}

func (m *Model) selectTableBoardCursor() bool {
	item, ok := m.selectedItem()
	if !ok {
		m.status = "Select a table row first"
		return false
	}
	for _, row := range m.tableTreeRows() {
		if row.item.ID == item.ID && row.depth > 0 {
			m.status = "Nested rows follow issue hierarchy order; project moves apply to top-level rows"
			return false
		}
	}
	for laneIndex, lane := range m.boardLanes() {
		for cardIndex, card := range lane.Items {
			if card.ID == item.ID {
				m.boardLane, m.boardCard, m.boardFocusID = laneIndex, cardIndex, item.ID
				return true
			}
		}
	}
	m.status = "The selected row is no longer in this view; refresh first"
	return false
}

func (m *Model) beginTableMove() {
	if reason := m.boardMutationUnavailable(); reason != "" {
		m.status = reason
		return
	}
	if m.view == nil || len(m.view.GroupByFields) != 1 {
		m.status = "Moving between groups requires one saved table grouping field"
		return
	}
	if !m.selectTableBoardCursor() {
		return
	}
	item, _ := m.selectedItem()
	lanes := tableMutationLanes(m.view, m.filteredBoardItems())
	current := 0
	for index, lane := range lanes {
		for _, candidate := range lane.Items {
			if candidate.ID == item.ID {
				current = index
			}
		}
	}
	m.tableMove = &tableMoveState{itemID: item.ID, lanes: lanes, index: current}
	m.status = "Choose a destination group with j/k; enter moves, esc cancels"
}

func (m *Model) finishTableMove() tea.Cmd {
	move := m.tableMove
	m.tableMove = nil
	if move == nil || move.index < 0 || move.index >= len(move.lanes) {
		return nil
	}
	if reason := m.boardMutationUnavailable(); reason != "" {
		m.status = reason
		return nil
	}
	item, ok := m.selectedItem()
	if !ok || item.ID != move.itemID || !m.selectTableBoardCursor() {
		m.status = "Row selection changed; choose a destination again"
		return nil
	}
	current := 0
	for index, lane := range move.lanes {
		for _, candidate := range lane.Items {
			if candidate.ID == item.ID {
				current = index
			}
		}
	}
	if current == move.index {
		m.status = "Item is already in that group"
		return nil
	}
	// The intent resolves the destination against a fresh project read before
	// applying a field/position update; no stale table row indexes are written.
	return m.enqueueBoardMutation(boardMutationIntent{
		kind: boardMutationMoveLane, itemID: item.ID, direction: move.index - current,
		destination: move.lanes[move.index].Key, description: "Move table row to " + move.lanes[move.index].Name,
	})
}

func (m *Model) beginTableAction(remove bool) {
	if reason := m.tableActionUnavailable(); reason != "" {
		m.status = reason
		return
	}
	if _, ok := m.source.(tableItemActionSource); !ok {
		m.status = "Project item actions are unavailable for this client"
		return
	}
	item, ok := m.selectedItem()
	if !ok || item.ID == "" {
		m.status = "Select a table row first"
		return
	}
	label := item.ID
	if item.Content != nil {
		label = contentCardIdentity(item.Content) + ": " + item.Content.Title
	}
	m.tableAction = &tableActionState{scope: m.currentBoardReadScope(), itemID: item.ID, label: label, remove: remove, phase: "confirm"}
	verb := "archive"
	if remove {
		verb = "remove from this project"
		if item.Content != nil && item.Content.Kind == "DraftIssue" {
			m.status = "Remove project-only draft (deletes the draft itself)? Enter confirms; esc cancels: " + label
			return
		}
	}
	m.status = fmt.Sprintf("Press enter to %s %s · esc cancels", verb, label)
}

func (m Model) tableActionUnavailable() string {
	if m.isTimeline() {
		return "Timelines are read-only"
	}
	if m.issueActionPending != nil {
		return "Reconcile the pending issue action first"
	}
	if m.view == nil || m.view.ProjectID == "" || m.selectedOwner == nil || m.selectedProject == nil {
		return "A loaded project and view are required"
	}
	if !m.view.ViewerCanUpdate {
		return "This project is read-only"
	}
	if m.tableAction != nil {
		return "Finish or reconcile the pending table action first"
	}
	if m.itemsLoading || m.itemsErr != nil || m.hasPendingSave() {
		return "Wait for project items and pending saves to finish before acting"
	}
	if strings.TrimSpace(m.filter) != "" || m.filtering {
		return "Clear local search before changing project items"
	}
	if item, ok := m.selectedItem(); ok && item.OutsideProject {
		return "This sub-issue is not an active item in this project"
	}
	return ""
}

func (m *Model) confirmTableAction() tea.Cmd {
	state := m.tableAction
	if state == nil || state.phase != "confirm" {
		return nil
	}
	if m.itemsLoading || m.mutationSession != nil {
		m.tableAction = nil
		m.status = "Project state changed; select the row again"
		return nil
	}
	state.phase = "saving"
	m.mutationRefreshID++
	state.beforeItems = cloneItems(m.items)
	state.beforeFocus = m.tableFocusID
	state.beforeBoardFocus = m.boardFocusID
	m.removeProjectItem(state.itemID)
	m.tableFocusID = ""
	if m.isTable() {
		m.clampTableRow(true)
	} else {
		m.boardFocusID = ""
		m.clampBoardCursor()
	}
	projectID := m.view.ProjectID
	itemID := state.itemID
	remove := state.remove
	scope := state.scope
	source := m.source.(tableItemActionSource)
	m.status = ""
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), mutationRequestTimeout)
		defer cancel()
		var err error
		if remove {
			err = source.RemoveProjectItem(ctx, projectID, itemID)
		} else {
			err = source.ArchiveProjectItem(ctx, projectID, itemID)
		}
		return tableActionMsg{scope: scope, itemID: itemID, remove: remove, err: err}
	}
}

func (m Model) updateTableAction(msg tableActionMsg) (tea.Model, tea.Cmd) {
	state := m.tableAction
	if state == nil || state.phase != "saving" || msg.scope != state.scope || state.itemID != msg.itemID || state.remove != msg.remove {
		return m, nil
	}
	outcome := m.recordSaveResult(msg.err)
	if outcome == saveRejected {
		m.tableAction = nil
		if state.scope.matches(m) {
			m.replaceProjectItems(state.beforeItems)
			m.tableFocusID = state.beforeFocus
			m.boardFocusID = state.beforeBoardFocus
			if m.isTable() {
				m.clampTableRow(true)
			} else {
				m.clampBoardCursor()
			}
		}
		m.status = "Project item action failed: " + msg.err.Error()
		return m, nil
	}
	if outcome == saveUncertain {
		state.phase = "reconciling"
		m.status = "Outcome uncertain; checking active project items before any retry..."
		return m, m.startTableActionReadback()
	} else {
		m.tableAction = nil
		m.status = ""
	}
	return m, m.finishProjectItemRemoval(state)
}

// A completed removal is authoritative for the active snapshot. A different
// load of the project may still have read the item before the write completed.
func (m *Model) finishProjectItemRemoval(state *tableActionState) tea.Cmd {
	delete(m.detailCache, state.itemID)
	if !state.scope.sameProject(*m) || m.screen != screenBoard || m.view == nil {
		return nil
	}
	if m.itemsLoading {
		scope := m.currentBoardReadScope()
		m.pendingMutationReload = &scope
		return nil
	}
	if !state.scope.matches(*m) {
		return m.startMutationViewRefresh()
	}
	if !m.isTable() {
		return nil
	}
	// A child may still belong to its parent issue after its project item
	// was removed. Reload affected lists so GitHub can return its issue ID
	// and outside-project status.
	for _, children := range m.tableSubIssues {
		touched := children.loading
		for _, child := range children.items {
			touched = touched || child.ID == state.itemID
		}
		if touched {
			m.projectionRevision++
			*children = subIssueState{expanded: children.expanded, requestID: children.requestID + 1}
		}
	}
	m.clampTableRow(!m.subIssuesPending())
	return m.loadExpandedSubIssues()
}

type tableActionReadbackMsg struct {
	scope  boardReadScope
	readID uint64
	items  []github.Item
	err    error
}

func (m *Model) startTableActionReadback() tea.Cmd {
	state := m.tableAction
	if state == nil || (state.phase != "blocked" && state.phase != "reconciling") {
		return nil
	}
	state.phase = "reconciling"
	state.readID++
	scope, readID, source := state.scope, state.readID, m.source
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), mutationRequestTimeout)
		defer cancel()
		if loader, ok := source.(MutationItemsSource); ok {
			items, err := readMutationItems(ctx, loader, scope.owner, scope.projectNumber, nil)
			return tableActionReadbackMsg{scope: scope, readID: readID, items: items, err: err}
		}
		loader, ok := source.(ItemsSource)
		if !ok {
			return tableActionReadbackMsg{scope: scope, readID: readID, err: fmt.Errorf("project item readback unavailable")}
		}
		items, err := readCanonicalProjectItems(ctx, loader, scope.owner, scope.projectNumber)
		return tableActionReadbackMsg{scope: scope, readID: readID, items: items, err: err}
	}
}
func (m Model) updateTableActionReadback(msg tableActionReadbackMsg) (tea.Model, tea.Cmd) {
	state := m.tableAction
	if state == nil || state.phase != "reconciling" || state.scope != msg.scope || state.readID != msg.readID {
		return m, nil
	}
	present := false
	for _, item := range msg.items {
		if item.ID == state.itemID {
			present = true
			break
		}
	}
	if msg.err != nil || present {
		state.phase = "blocked"
		m.status = "Project item action outcome unknown; press r to check again. Further writes remain blocked."
		return m, nil
	}
	m.tableAction = nil
	m.status = ""
	return m, m.finishProjectItemRemoval(state)
}

func (m Model) updateTableConfirmationKey(key string) (tea.Model, tea.Cmd) {
	switch key {
	case "enter":
		return m, m.confirmTableAction()
	case "esc":
		m.tableAction = nil
		m.status = ""
	}
	return m, nil
}

func (m Model) updateTableMoveKey(key string) (tea.Model, tea.Cmd) {
	switch key {
	case "esc":
		m.tableMove = nil
		m.status = ""
	case "j", "down":
		if m.tableMove.index+1 < len(m.tableMove.lanes) {
			m.tableMove.index++
		}
	case "k", "up":
		if m.tableMove.index > 0 {
			m.tableMove.index--
		}
	case "enter":
		return m, m.finishTableMove()
	}
	return m, nil
}

func (m *Model) handleTableNavigationKey(key string) (tea.Cmd, bool) {
	switch key {
	case "l", "right":
		return m.expandTableRow(), true
	case "h", "left":
		m.collapseTableRow()
		return nil, true
	case "space", " ":
		item, ok := m.selectedItem()
		if ok {
			if state := m.tableSubIssues[item.ID]; state != nil && state.expanded {
				m.collapseTableRow()
				return nil, true
			}
		}
		return m.expandTableRow(), true
	case "m":
		m.beginTableMove()
		return nil, true
	case "J", "K":
		if !m.selectTableBoardCursor() {
			return nil, true
		}
		if key == "J" {
			return m.reorderBoardItem(1), true
		}
		return m.reorderBoardItem(-1), true
	case "j", "down":
		m.moveTableRow(1)
		return nil, true
	case "k", "up":
		m.moveTableRow(-1)
		return nil, true
	case "enter":
		return m.openItemDetailCmd(), true
	}
	// Board lane and mutation keys have no table action.
	if key == "h" || key == "l" || key == "left" || key == "right" || key == "H" || key == "L" {
		return nil, true
	}
	return nil, false
}
