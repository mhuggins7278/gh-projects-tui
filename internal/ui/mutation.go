package ui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/mhuggins7278/gh-projects-tui/internal/github"
)

const mutationRequestTimeout = 45 * time.Second

type MutationItemsSource interface {
	PageMutationItems(context.Context, github.Owner, int, string, []github.Field) (github.ItemsPage, error)
}

type boardMutationSession struct {
	generation     uint64
	id             uint64
	owner          github.Owner
	projectNumber  int
	projectID      string
	view           github.View
	canonicalItems []github.Item
	visibleItemIDs map[string]bool
	filteredFocus  filteredMoveFocus
	intents        []boardMutationIntent
	plan           *boardMutationPlan
	attempt        *mutationAttemptResult
	blocked        bool
	readID         uint64
	writeID        uint64
	readbackState  string
	readbackCount  int
	notice         string
	lastSuccess    string
	fieldEdited    bool
	canonicalOrder bool
}

type filteredMoveFocus struct {
	itemID     string
	nextID     string
	previousID string
	laneIndex  int
}

type mutationAttemptResult struct {
	err        error
	ambiguous  bool
	fieldSaved bool
}

func (m *Model) enqueueBoardMutation(intent boardMutationIntent) tea.Cmd {
	if m.isTimeline() {
		m.status = "Timelines are read-only"
		return nil
	}
	if _, ok := m.source.(ItemMutationSource); !ok {
		m.status = "Mutations are unavailable for this client"
		return nil
	}
	if _, ok := m.source.(ItemsSource); !ok {
		m.status = "Mutations require project readback, which is unavailable for this client"
		return nil
	}
	if m.selectedOwner == nil || m.selectedProject == nil || m.view == nil {
		m.status = "Mutations require a selected project and view"
		return nil
	}

	if m.mutationSession == nil {
		m.mutationRefreshID++
		m.nextMutationSession++
		view := *m.view
		filteredFocus := filteredMoveFocus{}
		if strings.TrimSpace(view.Filter) != "" {
			filteredFocus = filteredMoveFocusFor(m, intent.itemID)
		}
		m.mutationSession = &boardMutationSession{
			id:             m.nextMutationSession,
			generation:     m.generation,
			owner:          *m.selectedOwner,
			projectNumber:  m.selectedProject.Number,
			projectID:      m.view.ProjectID,
			view:           view,
			canonicalItems: cloneItems(m.items),
			visibleItemIDs: visibleBoardItemIDs(m.items),
			filteredFocus:  filteredFocus,
		}
	} else {
		session := m.mutationSession
		if !sameMutationProject(session, *m.selectedOwner, m.selectedProject.Number) ||
			session.projectID != m.view.ProjectID || session.view.Number != m.view.Number {
			m.status = "A save from another project or view is still being reconciled; finish it before mutating here"
			return nil
		}
		if session.blocked {
			m.status = "A previous save has an unknown outcome; press r to reconcile before making another change"
			return nil
		}
	}

	session := m.mutationSession
	// Expanded children can be active project items outside saved membership.
	// Retain their content for issue-field routing; the authoritative pre-read
	// still determines whether the item exists before submission.
	if intent.kind == boardMutationSetField {
		session.fieldEdited = true
	}
	if intent.kind == boardMutationSetField && projectItemIndex(session.canonicalItems, intent.itemID) < 0 {
		if item, ok := m.selectedItem(); ok && item.ID == intent.itemID && !item.OutsideProject {
			session.canonicalItems = append(session.canonicalItems, cloneItems([]github.Item{item})[0])
		}
	}
	if strings.TrimSpace(session.view.Filter) != "" {
		session.filteredFocus = filteredMoveFocusFor(m, intent.itemID)
	}
	// Only contiguous unsent edits of the same card can be collapsed.
	// Interleaved cards and already submitted steps are dependency barriers.
	if last := len(session.intents) - 1; last >= 0 && (last > 0 || session.plan == nil) && session.intents[last].kind == intent.kind && session.intents[last].itemID == intent.itemID {
		if intent.kind == boardMutationMoveLane {
			if session.optimisticBoardMove(intent) && intent.destination != "" {
				session.intents[last] = intent
				m.boardFocusID = intent.itemID
				m.projectPendingMutations()
				return nil
			}
			if plan, err := resolveBoardMutationPlan(session.view, m.items, intent, session.visibleItemIDs); err == nil {
				intent.destination = "no-value"
				if plan.fieldValue.SingleSelectOptionID != nil {
					intent.destination = "option:" + *plan.fieldValue.SingleSelectOptionID
				}
				if plan.fieldValue.IterationID != nil {
					intent.destination = "iteration:" + *plan.fieldValue.IterationID
				}
				session.intents[last] = intent
				m.boardFocusID = intent.itemID
				m.projectPendingMutations()
				return nil
			}
		}
		if intent.kind == boardMutationReorder {
			combined := session.intents[last].direction + intent.direction
			if combined == 0 {
				// Net no-op: e.g. J then K returns the card home. Drop the
				// pending move entirely so it costs no API writes.
				session.intents = append(session.intents[:last], session.intents[last+1:]...)
				m.boardFocusID = intent.itemID
				if len(session.intents) == 0 {
					// projectPendingMutations early-returns on empty queue,
					// so reset the optimistic view explicitly.
					m.showCanonicalWithoutOptimism(session)
				} else {
					m.projectPendingMutations()
				}
				m.status = ""
				return nil
			}
			intent.direction = combined
			session.intents[last] = intent
			m.boardFocusID = intent.itemID
			m.projectPendingMutations()
			return nil
		}
	}
	session.intents = append(session.intents, intent)
	m.boardFocusID = intent.itemID
	m.projectPendingMutations()
	m.status = ""
	if len(session.intents) == 1 && session.plan == nil && session.attempt == nil && session.readID == 0 {
		return m.settleMutationCmd(session.id)
	}
	return nil
}

func (m *Model) settleMutationCmd(sessionID uint64) tea.Cmd {
	// Production waits briefly so rapid wiggles collapse before any API
	// request. Fake sources used in tests dispatch immediately.
	if _, production := m.source.(MutationItemsSource); production {
		return tea.Tick(250*time.Millisecond, func(time.Time) tea.Msg {
			return mutationSettleMsg{sessionID: sessionID}
		})
	}
	return func() tea.Msg {
		return mutationSettleMsg{sessionID: sessionID}
	}
}

func (m *Model) retryMutationReadback() tea.Cmd {
	if m.mutationSession == nil || !m.mutationSession.blocked {
		return nil
	}
	return m.startMutationReadback()
}

func (m *Model) startMutationReadback() tea.Cmd {
	session := m.mutationSession
	if session == nil {
		return nil
	}
	session.blocked = false
	session.readID++
	readID := session.readID
	sessionID := session.id
	owner := session.owner
	projectNumber := session.projectNumber
	projectID := session.projectID
	source := m.source
	ctx := context.Background()
	baseline := cloneItems(session.canonicalItems)
	fields := append(append([]github.Field(nil), session.view.GroupByFields...), session.view.VerticalGroupBy...)
	for _, intent := range session.intents {
		if intent.kind == boardMutationSetField {
			fields = append(fields, intent.field)
		}
	}

	var verifyField *github.Field
	var verifyItem string
	preflight := session.attempt == nil && len(session.intents) == 1 && session.intents[0].kind == boardMutationSetField
	if preflight {
		field := session.intents[0].field
		verifyField, verifyItem = &field, session.intents[0].itemID
	}
	if session.attempt != nil && session.plan != nil && session.plan.hasField && !session.plan.hasPosition {
		field := session.plan.field
		verifyField, verifyItem = &field, session.plan.intent.itemID
	}
	m.mutationLoading = true
	return func() tea.Msg {
		loader, ok := source.(ItemsSource)
		if !ok {
			return mutationReadbackMsg{sessionID: sessionID, readID: readID, err: fmt.Errorf("project item readback is unavailable")}
		}
		var items []github.Item
		var err error
		if reader, ok := source.(interface {
			ReadMutationItemForProject(context.Context, string, string, github.Field) (github.Item, error)
		}); ok && verifyField != nil {
			ctx, cancel := context.WithTimeout(ctx, mutationRequestTimeout)
			defer cancel()
			item, readErr := reader.ReadMutationItemForProject(ctx, projectID, verifyItem, *verifyField)
			if readErr != nil {
				return mutationReadbackMsg{sessionID: sessionID, readID: readID, err: readErr}
			}
			items = cloneItems(baseline)
			for index := range items {
				if items[index].ID == item.ID {
					if verifyField.IsIssueField && (item.Content == nil || item.Content.Kind != "Issue" || item.Content.ID == "") {
						return mutationReadbackMsg{sessionID: sessionID, readID: readID, err: fmt.Errorf("issue identity is unavailable")}
					}
					items[index] = mergeMutationItems([]github.Item{items[index]}, []github.Item{item}, []github.Field{*verifyField})[0]
					if item.Content != nil && item.Content.Kind == "Issue" && items[index].Content != nil {
						content := *items[index].Content
						content.ID = item.Content.ID
						content.ViewerCanSetFields = item.Content.ViewerCanSetFields
						items[index].Content = &content
					}
					break
				}
			}
			return mutationReadbackMsg{sessionID: sessionID, readID: readID, items: items}
		}
		if reader, ok := source.(interface {
			ReadMutationItem(context.Context, string, github.Field) (github.Item, error)
		}); ok && verifyField != nil && !preflight {
			item, readErr := reader.ReadMutationItem(ctx, verifyItem, *verifyField)
			if readErr != nil {
				return mutationReadbackMsg{sessionID: sessionID, readID: readID, err: readErr}
			}
			items = cloneItems(baseline)
			for index := range items {
				if items[index].ID == item.ID {
					items[index] = mergeMutationItems([]github.Item{items[index]}, []github.Item{item}, []github.Field{*verifyField})[0]
					break
				}
			}
			return mutationReadbackMsg{sessionID: sessionID, readID: readID, items: items}
		}
		if lean, ok := source.(MutationItemsSource); ok {
			items, err = readMutationItems(ctx, lean, owner, projectNumber, fields)
			if err == nil {
				items = mergeMutationItems(baseline, items, fields)
			}
		} else {
			items, err = readCanonicalProjectItems(ctx, loader, owner, projectNumber)
		}
		return mutationReadbackMsg{sessionID: sessionID, readID: readID, items: items, err: err}
	}
}

func readMutationItems(ctx context.Context, source MutationItemsSource, owner github.Owner, project int, fields []github.Field) ([]github.Item, error) {
	var items []github.Item
	after := ""
	seen := map[string]bool{}
	for {
		page, err := source.PageMutationItems(ctx, owner, project, after, fields)
		if err != nil {
			return nil, err
		}
		items = append(items, page.Items...)
		if !page.HasNext {
			return items, nil
		}
		if page.EndCursor == "" || seen[page.EndCursor] {
			return nil, fmt.Errorf("invalid mutation readback cursor")
		}
		seen[page.EndCursor] = true
		after = page.EndCursor
	}
}

func mergeMutationItems(baseline, updates []github.Item, fields []github.Field) []github.Item {
	byID := map[string]github.Item{}
	for _, item := range cloneItems(baseline) {
		byID[item.ID] = item
	}
	result := make([]github.Item, 0, len(updates))
	for _, update := range updates {
		item, ok := byID[update.ID]
		if !ok {
			item = github.Item{ID: update.ID}
		}
		for _, field := range fields {
			item.FieldValues = removeFieldValue(item.FieldValues, field)
		}
		item.FieldValues = append(item.FieldValues, update.FieldValues...)
		result = append(result, item)
	}
	return result
}

func readCanonicalProjectItems(ctx context.Context, source ItemsSource, owner github.Owner, projectNumber int) ([]github.Item, error) {
	items := make([]github.Item, 0)
	after := ""
	for {
		page, err := source.PageItems(ctx, owner, projectNumber, "", after)
		if err != nil {
			return nil, err
		}
		items = append(items, page.Items...)
		if !page.HasNext {
			return items, nil
		}
		if page.EndCursor == "" || page.EndCursor == after {
			return nil, fmt.Errorf("project item readback returned a repeated pagination cursor")
		}
		after = page.EndCursor
	}
}

func (m *Model) updateMutationSettle(msg mutationSettleMsg) (tea.Model, tea.Cmd) {
	session := m.mutationSession
	if session == nil || session.id != msg.sessionID || session.plan != nil || session.attempt != nil {
		return *m, nil
	}
	if len(session.intents) == 0 {
		m.mutationSession = nil
		m.mutationLoading = false
		return *m, nil
	}
	// Settle window allows rapid wiggles to collapse before any API call.
	if session.optimisticBoardMove(session.intents[0]) {
		return *m, m.dispatchNextMutation()
	}
	return *m, m.startMutationReadback()
}

func (session *boardMutationSession) optimisticBoardMove(intent boardMutationIntent) bool {
	return session.view.Layout == github.BoardLayout && (intent.kind == boardMutationMoveLane || intent.kind == boardMutationReorder)
}

func (m *Model) updateBoardMutation(msg boardMutationMsg) (tea.Model, tea.Cmd) {
	session := m.mutationSession
	if session == nil || session.id != msg.sessionID || session.writeID != msg.writeID || session.plan == nil || session.attempt != nil {
		return *m, nil
	}
	result := msg.result
	if result.err != nil && m.quitAfterSaves && !sameMutationProjectByModel(session, m) {
		m.status = fmt.Sprintf("Save in %s project %d needs attention: %v", session.owner.Login, session.projectNumber, result.err)
	}
	m.recordSaveResult(result.err)
	switch session.acceptWriteResult(result) {
	case boardWriteComplete:
		return m.completePlannedSave(session, false)
	case boardWriteRefreshDetail:
		return m.completePlannedSave(session, true)
	default:
		return *m, m.startMutationReadback()
	}
}

func (m *Model) updateMutationReadback(msg mutationReadbackMsg) (tea.Model, tea.Cmd) {
	session := m.mutationSession
	if session == nil || session.id != msg.sessionID || session.readID != msg.readID {
		return *m, nil
	}
	m.mutationLoading = false
	if msg.err != nil {
		if session.attempt == nil && errors.Is(msg.err, github.ErrMutationItemUnavailable) {
			m.quitAfterSaves = false
			m.mutationSession = nil
			m.mutationLoading = false
			m.setMutationStatus(session, "Item is no longer active in this project; refreshing the view")
			if sameMutationViewByModel(session, m) && session.generation == m.generation {
				m.showCanonicalWithoutOptimism(session)
				refresh := m.startMutationViewRefresh()
				return *m, refresh
			}
			return *m, nil
		}
		session.blocked = true
		if session.attempt != nil {
			m.setMutationStatus(session, fmt.Sprintf("Outcome of %s is unknown: readback failed: %v; press r to reconcile, queued writes are blocked", session.plan.intent.description, msg.err))
		} else {
			m.setMutationStatus(session, fmt.Sprintf("Could not read current project order: %v; press r to retry before saving", msg.err))
		}
		return *m, nil
	}

	session.canonicalItems = cloneItems(msg.items)
	if session.attempt == nil {
		if len(session.intents) > 0 && session.intents[0].kind != boardMutationSetField {
			session.canonicalOrder = true
		}
		return *m, m.dispatchNextMutation()
	}

	verification := verifyMutationPlan(*session.plan, session.canonicalItems)
	attempt := *session.attempt
	intent := session.plan.intent
	if verification.complete {
		session.lastSuccess = intent.description + " saved"
		return m.completePlannedSave(session, true)
	}
	if attempt.err != nil && attempt.ambiguous && verification.known && (verification.unchanged || verification.stablePartial) {
		observation, known := mutationPlanObservation(*session.plan, session.canonicalItems)
		if known {
			if observation == session.readbackState {
				session.readbackCount++
			} else {
				session.readbackState = observation
				session.readbackCount = 1
			}
			session.blocked = true
			m.setMutationStatus(session, fmt.Sprintf("Readback has not yet confirmed the outcome of %s; press r to check again before queued writes continue", intent.description))
			return *m, m.showReconciledItems(session)
		}
	}
	session.readbackState = ""
	session.readbackCount = 0

	if attempt.err == nil || attempt.ambiguous || !verification.known {
		session.blocked = true
		m.setMutationStatus(session, fmt.Sprintf("Outcome of %s is not confirmed by GitHub readback; press r to reconcile again. Queued writes are blocked", intent.description))
		return *m, m.showReconciledItems(session)
	}

	m.quitAfterSaves = false
	if verification.appliedAny {
		if session.notice == "" {
			session.notice = fmt.Sprintf("%s partially saved: %v; the board reflects GitHub's state", intent.description, attempt.err)
		}
	} else if session.notice == "" {
		session.notice = fmt.Sprintf("%s failed: %v; the board reflects GitHub's state", intent.description, attempt.err)
	}
	return m.completePlannedSave(session, false)
}

// The caller resolves the write outcome against the confirmed baseline.
// Advancing the queue and applying the result to UI caches is the same for
// a definitive response and an authoritative readback.
func (m *Model) completePlannedSave(session *boardMutationSession, refreshDetail bool) (tea.Model, tea.Cmd) {
	intent := session.plan.intent
	if intent.kind == boardMutationSetField {
		m.syncSubIssueField(session, intent.itemID, intent.field)
	}
	delete(m.detailCache, intent.itemID)
	session.intents = session.intents[1:]
	session.plan, session.attempt = nil, nil
	next := m.dispatchNextMutation()
	if refreshDetail {
		next = tea.Batch(next, m.refreshMutationDetail(session, intent.itemID))
	}
	return *m, next
}

func (m *Model) syncSubIssueField(session *boardMutationSession, itemID string, field github.Field) {
	m.projectionRevision++
	if !sameMutationViewByModel(session, m) || session.generation != m.generation {
		return
	}
	index := projectItemIndex(session.canonicalItems, itemID)
	if index < 0 {
		return
	}
	item := session.canonicalItems[index]
	update := github.Item{ID: itemID}
	for _, value := range item.FieldValues {
		if matchesField(value, field) {
			update.FieldValues = append(update.FieldValues, value)
		}
	}
	for _, children := range m.tableSubIssues {
		for i := range children.items {
			if children.items[i].ID == itemID {
				children.items[i] = mergeMutationItems([]github.Item{children.items[i]}, []github.Item{update}, []github.Field{field})[0]
			}
		}
	}
}

func (m *Model) refreshMutationDetail(session *boardMutationSession, itemID string) tea.Cmd {
	if !m.detailVisible || m.detailItemID != itemID || !sameMutationViewByModel(session, m) || session.generation != m.generation {
		return nil
	}
	m.detailLoading = true
	m.detailErr = nil
	m.detailRequestID++
	return m.loadItemDetailCmd(itemID, m.detailRequestID, m.currentBoardReadScope())
}

func (m *Model) dispatchNextMutation() tea.Cmd {
	session := m.mutationSession
	if session == nil {
		m.mutationLoading = false
		return nil
	}
	for len(session.intents) > 0 {
		intent := session.intents[0]
		// Moving above a visible card can require an invisible predecessor.
		if session.optimisticBoardMove(intent) && intent.kind == boardMutationReorder && intent.direction < 0 &&
			strings.TrimSpace(session.view.Filter) != "" && !session.canonicalOrder {
			return m.startMutationReadback()
		}
		var visible map[string]bool
		if strings.TrimSpace(session.view.Filter) != "" {
			visible = session.visibleItemIDs
		}
		plan, err := resolveBoardMutationPlan(session.view, session.canonicalItems, intent, visible)
		if err != nil {
			m.quitAfterSaves = false
			if session.notice == "" {
				session.notice = fmt.Sprintf("%s was not saved: %v; try refreshing the view", intent.description, err)
			}
			session.intents = session.intents[1:]
			continue
		}
		if plan.noOp {
			session.lastSuccess = intent.description + " already satisfied"
			session.intents = session.intents[1:]
			continue
		}
		plan.beforeItems = session.canonicalItems
		session.plan = &plan
		session.attempt = nil
		session.blocked = false
		session.readbackState = ""
		session.readbackCount = 0
		session.writeID++
		m.mutationLoading = true
		m.projectPendingMutations()
		m.setMutationStatus(session, session.notice)
		return m.applyMutationPlanCmd(session.id, session.writeID, plan)
	}

	refresh := m.showReconciledItems(session)
	m.mutationSession = nil
	m.mutationLoading = false
	m.setMutationStatus(session, session.notice)
	return refresh
}

func (m *Model) applyMutationPlanCmd(sessionID, writeID uint64, plan boardMutationPlan) tea.Cmd {
	source := m.source
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), mutationRequestTimeout)
		defer cancel()
		mutator, ok := source.(ItemMutationSource)
		if !ok {
			return boardMutationMsg{sessionID: sessionID, writeID: writeID, result: mutationAttemptResult{err: fmt.Errorf("mutations are unavailable for this client")}}
		}
		result := mutationAttemptResult{}
		if plan.hasField {
			if plan.clearField {
				result.err = mutator.ClearItemFieldValue(ctx, github.ItemFieldValueClear{ProjectID: plan.projectID, ItemID: plan.intent.itemID, FieldID: plan.field.ID, IssueID: plan.issueID, IssueFieldID: plan.field.IssueFieldID})
			} else {
				result.err = mutator.UpdateItemFieldValue(ctx, github.ItemFieldValueUpdate{ProjectID: plan.projectID, ItemID: plan.intent.itemID, FieldID: plan.field.ID, Value: plan.fieldValue, IssueID: plan.issueID, IssueFieldID: plan.field.IssueFieldID})
			}
			if result.err != nil {
				result.ambiguous = github.IsAmbiguousMutationError(result.err)
				return boardMutationMsg{sessionID: sessionID, writeID: writeID, result: result}
			}
			result.fieldSaved = true
		}
		if plan.hasPosition {
			result.err = mutator.UpdateItemPosition(ctx, github.ItemPositionUpdate{ProjectID: plan.projectID, ItemID: plan.intent.itemID, AfterID: plan.positionAfter})
			if result.err != nil {
				result.ambiguous = github.IsAmbiguousMutationError(result.err)
				return boardMutationMsg{sessionID: sessionID, writeID: writeID, result: result}
			}
		}
		return boardMutationMsg{sessionID: sessionID, writeID: writeID, result: result}
	}
}

func (m *Model) projectPendingMutations() {
	session := m.mutationSession
	if session == nil || session.blocked || !sameMutationViewByModel(session, m) || m.itemsLoading || session.generation != m.generation || m.screen != screenBoard || m.view == nil || len(session.intents) == 0 {
		return
	}
	items := cloneItems(session.canonicalItems)
	for _, intent := range session.intents {
		plan, err := resolveBoardMutationPlan(session.view, items, intent, session.visibleItemIDs)
		if err == nil && !plan.noOp {
			applyBoardMutationPlan(&items, plan)
		}
	}
	m.setMutationProjection(session, items, true)
	m.boardFocusID = session.intents[len(session.intents)-1].itemID
	m.clampBoardCursor()
	if m.isTable() {
		m.tableFocusID = m.boardFocusID
		m.clampTableRow(false)
	}
}

func (m *Model) showReconciledItems(session *boardMutationSession) tea.Cmd {
	if !sameMutationProjectByModel(session, m) || m.screen != screenBoard {
		return nil
	}
	// A field edit can change saved-filter membership. Defer that read
	// while details are open. Unfiltered views can sort the local result.
	if m.detailVisible && session.fieldEdited && sameMutationViewByModel(session, m) && session.generation == m.generation &&
		(m.itemsLoading || strings.TrimSpace(session.view.Filter) != "") {
		m.showCanonicalWithoutOptimism(session)
		if session.lastSuccess != "" && !m.isTable() && strings.TrimSpace(session.view.Filter) != "" {
			m.pendingFilteredMove = &session.filteredFocus
		}
		scope := m.currentBoardReadScope()
		m.pendingIssueReload = &scope
		return nil
	}
	if m.itemsLoading {
		scope := m.currentBoardReadScope()
		m.pendingMutationReload = &scope
		return nil
	}
	if !sameMutationViewByModel(session, m) || session.generation != m.generation {
		return m.startItemsLoadPreservingFocus()
	}
	if session.view.Layout == github.BoardLayout && !session.fieldEdited {
		m.showCanonicalWithoutOptimism(session)
		return nil
	}
	if session.fieldEdited && session.lastSuccess != "" {
		m.showCanonicalWithoutOptimism(session)
		return m.queueIssueViewReload(m.currentBoardReadScope())
	}
	if m.view != nil && strings.TrimSpace(m.view.Filter) != "" {
		m.showCanonicalWithoutOptimism(session)
		if session.lastSuccess != "" && !m.isTable() {
			m.pendingFilteredMove = &session.filteredFocus
		}
		return m.startItemsLoadPreservingFocus()
	}
	m.showCanonicalWithoutOptimism(session)
	return nil
}

type mutationViewRefreshMsg struct {
	scope         boardReadScope
	id            uint64
	issueActionID uint64
	items         []github.Item
	err           error
}

func (m *Model) startMutationViewRefresh() tea.Cmd {
	scope := m.currentBoardReadScope()
	m.mutationRefreshScope = &scope
	// Invalidate a running read if another save needs a newer snapshot.
	m.mutationRefreshID++
	return m.dispatchMutationViewRefresh()
}

func (m *Model) dispatchMutationViewRefresh() tea.Cmd {
	if m.mutationRefreshScope == nil || m.mutationRefreshFlight != 0 ||
		!m.mutationRefreshScope.matches(*m) || m.mutationViewRefreshBusy() {
		return nil
	}
	m.mutationRefreshID++
	id, scope, issueActionID := m.mutationRefreshID, *m.mutationRefreshScope, m.nextIssueAction
	m.mutationRefreshFlight = id
	owner, project, filter := *m.selectedOwner, m.selectedProject.Number, m.view.Filter
	fields, source, readCtx := boardReadFields(*m.view), m.source, m.ctx
	return func() tea.Msg {
		if readCtx == nil {
			readCtx = context.Background()
		}
		ctx, cancel := context.WithTimeout(readCtx, mutationRequestTimeout)
		defer cancel()
		result := mutationViewRefreshMsg{scope: scope, id: id, issueActionID: issueActionID}
		if source, ok := source.(BoardItemsReadSource); ok {
			reader := source.OpenBoardItems(ctx, owner, project, filter, fields)
			defer reader.Close()
			for {
				batch, err := reader.Next()
				if err != nil {
					result.err = err
					return result
				}
				if batch.Reset {
					result.items = nil
				}
				result.items = append(result.items, batch.Items...)
				if !batch.HasNext {
					return result
				}
			}
		}
		seen := map[string]bool{}
		after := ""
		for {
			var page github.ItemsPage
			if loader, ok := source.(BoardItemsSource); ok {
				page, result.err = loader.PageBoardItems(ctx, owner, project, filter, after, fields)
			} else if loader, ok := source.(ItemsSource); ok {
				page, result.err = loader.PageItems(ctx, owner, project, filter, after)
			} else {
				result.err = fmt.Errorf("view refresh unavailable")
			}
			if result.err != nil {
				return result
			}
			result.items = append(result.items, page.Items...)
			if !page.HasNext {
				return result
			}
			if page.EndCursor == "" || seen[page.EndCursor] {
				result.err = fmt.Errorf("view refresh pagination did not advance")
				return result
			}
			seen[page.EndCursor] = true
			after = page.EndCursor
		}
	}
}

func (m Model) mutationViewRefreshBusy() bool {
	return m.itemsLoading || m.hasPendingProjectSave() || m.tableAction != nil || m.actionRunning
}

func (m Model) updateMutationViewRefresh(msg mutationViewRefreshMsg) (tea.Model, tea.Cmd) {
	if msg.id != m.mutationRefreshFlight {
		return m, nil
	}
	m.mutationRefreshFlight = 0
	if !msg.scope.matches(m) {
		m.mutationRefreshScope = nil
		return m, nil
	}
	if msg.id != m.mutationRefreshID || msg.issueActionID != m.nextIssueAction || m.mutationViewRefreshBusy() {
		return m, nil
	}
	m.mutationRefreshScope = nil
	if msg.err != nil {
		m.status = "Saved; view refresh failed: " + msg.err.Error()
		return m, nil
	}
	m.replaceProjectItems(msg.items)
	if m.isTable() {
		m.clampTableRow(!m.subIssuesPending())
	} else {
		m.clampBoardCursor()
	}
	m.reconcileFilteredMoveFocus()
	return m, nil
}

func filteredMoveFocusFor(m *Model, itemID string) filteredMoveFocus {
	focus := filteredMoveFocus{itemID: itemID, laneIndex: m.boardLane}
	lanes := m.boardLanes()
	if m.boardLane < 0 || m.boardLane >= len(lanes) {
		return focus
	}
	items := lanes[m.boardLane].Items
	for index, item := range items {
		if item.ID != itemID {
			continue
		}
		if index+1 < len(items) {
			focus.nextID = items[index+1].ID
		}
		if index > 0 {
			focus.previousID = items[index-1].ID
		}
		return focus
	}
	return focus
}

func (m *Model) showCanonicalWithoutOptimism(session *boardMutationSession) {
	if !sameMutationViewByModel(session, m) || m.screen != screenBoard || m.itemsLoading || session.generation != m.generation {
		return
	}
	m.setMutationProjection(session, cloneItems(session.canonicalItems), false)
	m.itemsHasNext = false
	m.itemsCursor = ""
	m.itemsErr = nil
	m.clampBoardCursor()
	if m.isTable() {
		m.clampTableRow(true)
	}
}

func (m *Model) setMutationStatus(session *boardMutationSession, status string) {
	if sameMutationProjectByModel(session, m) {
		m.status = status
	}
}

func sameMutationProject(session *boardMutationSession, owner github.Owner, projectNumber int) bool {
	return strings.EqualFold(session.owner.Login, owner.Login) && session.owner.Kind == owner.Kind && session.projectNumber == projectNumber
}

func sameMutationProjectByModel(session *boardMutationSession, m *Model) bool {
	return m.selectedOwner != nil && m.selectedProject != nil && sameMutationProject(session, *m.selectedOwner, m.selectedProject.Number)
}

func cloneItems(items []github.Item) []github.Item {
	cloned := append([]github.Item(nil), items...)
	for index := range cloned {
		cloned[index].FieldValues = append([]github.FieldValue(nil), items[index].FieldValues...)
		for f := range cloned[index].FieldValues {
			cloned[index].FieldValues[f].Options = append([]github.FieldOption(nil), items[index].FieldValues[f].Options...)
		}
	}
	return cloned
}

type boardMutationMsg struct {
	sessionID uint64
	writeID   uint64
	result    mutationAttemptResult
}

type mutationSettleMsg struct {
	sessionID uint64
}

type mutationReadbackMsg struct {
	sessionID uint64
	readID    uint64
	items     []github.Item
	err       error
}

func sameMutationViewByModel(session *boardMutationSession, m *Model) bool {
	return sameMutationProjectByModel(session, m) && m.view != nil && session.projectID == m.view.ProjectID && session.view.Number == m.view.Number
}
