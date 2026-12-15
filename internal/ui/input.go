package ui

import (
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/mhuggins7278/gh-projects-tui/internal/github"
)

type editorFocus uint8

const (
	noEditor editorFocus = iota
	viewFilterInput
	issueMetadataInput
	tableFieldInput
	commentInput
	searchInput
)

func (m Model) activeEditor() editorFocus {
	switch {
	case m.viewFilter != nil && m.viewFilter.editing && !m.viewFilter.saving:
		return viewFilterInput
	case m.issueMetadataEditor != nil:
		return issueMetadataInput
	case m.tableEditor != nil:
		return tableFieldInput
	case m.commentEditing:
		return commentInput
	case m.filtering:
		return searchInput
	default:
		return noEditor
	}
}

func (m Model) updateKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	key, editor := msg.String(), m.activeEditor()
	if m.viewFilter != nil && key != "ctrl+c" {
		if m.viewFilter.saving && key != "q" {
			return m, nil
		}
		if editor == viewFilterInput {
			if msg.Text != "" {
				m.viewFilter.insert(msg.Text)
				return m, nil
			}
			return m.updateViewFilterKey(key)
		}
		if !m.detailVisible && m.tableEditor == nil && m.issueMetadataEditor == nil && !m.filtering && m.tableAction == nil && m.tableMove == nil && !m.issueActionConfirm && (key == "ctrl+s" || key == "ctrl+g") {
			return m.updateViewFilterKey(key)
		}
	}
	if m.actionPreparing && key != "ctrl+c" {
		if key == "esc" {
			if m.actionCancel != nil {
				m.actionCancel()
			}
			m.actionCancel = nil
			m.actionPreparing, m.actionRunning = false, false
			m.status = ""
		}
		return m, nil
	}
	if editor == issueMetadataInput && key != "ctrl+c" {
		if !m.issueMetadataEditor.loading && msg.Text != "" && key != "space" && key != " " {
			m.appendInputText(msg.Text)
			if m.issueMetadataEditor.kind == github.IssueAssignees {
				return m, m.scheduleAssigneeSearch()
			}
			return m, nil
		}
		return m.updateMetadataEditorKey(key)
	}
	// Text payloads belong to the focused editor before printable shortcuts.
	if (editor == searchInput || editor == commentInput || (editor == tableFieldInput && !m.tableEditor.loading)) && msg.Text != "" && key != "ctrl+c" && !(m.tableEditor != nil && (key == "space" || key == " ") && !m.tableEditor.acceptsText() && !m.tableEditor.choosing && isMultiSelectField(m.tableEditor.fields[m.tableEditor.fieldIndex])) {
		m.appendInputText(msg.Text)
		if m.commentEditing {
			return m, m.scheduleCommentMention()
		}
		return m, nil
	}
	if editor == tableFieldInput && key != "ctrl+c" {
		return m.updateTableEditorKey(key)
	}
	if m.showHelp && key != "ctrl+c" && key != "q" {
		switch key {
		case "?", "esc":
			m.showHelp = false
			m.helpOffset = 0
		case "j", "down":
			if m.helpOffset < m.helpMaxOffset() {
				m.helpOffset++
			}
		case "k", "up":
			if m.helpOffset > 0 {
				m.helpOffset--
			}
		}
		return m, nil
	}
	// Global keys.
	switch key {
	case "q", "ctrl+c":
		if key == "q" && (m.filtering || m.commentEditing) {
			return m, nil
		}
		if key == "q" && m.hasPendingSave() {
			m.quitAfterSaves = !m.saveNeedsAttention()
			if !m.quitAfterSaves && m.status == "" {
				m.status = "A save needs attention. Press r to reconcile or ctrl+c to force quit."
			}
			return m, nil
		}
		return m, m.quit()
	case "?":
		if !m.filtering && !m.commentEditing {
			m.showHelp = !m.showHelp
			return m, nil
		}
	case "F":
		if !m.filtering && !m.commentEditing && m.debug && !m.detailVisible {
			m.showAPI = !m.showAPI
			return m, nil
		}
	}
	if key == "r" && m.tableAction != nil && m.tableAction.phase == "blocked" {
		return m, m.startTableActionReadback()
	}
	if key == "r" && m.issueActionPending != nil && m.issueActionPending.blocked {
		return m, m.startIssueReadback()
	}
	if key == "r" && m.mutationSession != nil && m.mutationSession.blocked {
		return m, m.retryMutationReadback()
	}

	if m.filtering {
		return m.updateSearchKey(key)
	}
	if m.screen == screenBoard && !m.showHelp && !m.showAPI && !m.commentEditing && !m.issueActionConfirm && m.tableMove == nil && m.tableAction == nil {
		for _, action := range m.customActions {
			if action.Key == key {
				return m, m.startCustomAction(action)
			}
		}
	}
	if m.screen == screenBoard {
		if m.showingSnapshot && key == "enter" {
			m.status = "Wait for GitHub to finish checking this view"
			return m, nil
		}
		if m.issueActionConfirm {
			return m.updateIssueConfirmationKey(key)
		}
		if m.tableAction != nil && m.tableAction.phase == "confirm" {
			return m.updateTableConfirmationKey(key)
		}
		if m.isTable() && m.tableMove != nil {
			return m.updateTableMoveKey(key)
		}
		if m.detailVisible {
			return m.updateDetailKey(key)
		}
		if !m.isTimeline() && !m.showAPI {
			switch key {
			case "a":
				return m, m.beginIssueMetadataEdit(github.IssueAssignees)
			case "t", ".":
				return m, m.beginIssueMetadataEdit(github.IssueLabels)
			case "A":
				m.beginTableAction(false)
				return m, nil
			case "D", "delete":
				m.beginTableAction(true)
				return m, nil
			case "e":
				return m, m.beginSelectedFieldEdit()
			case "f":
				m.beginViewFilterEdit()
				return m, nil
			case "x":
				m.beginIssueStateChange()
				return m, nil
			}
		}
		if m.isTimeline() {
			if cmd, handled := m.handleTimelineKey(key); handled {
				return m, cmd
			}
		} else if m.isTable() {
			if cmd, handled := m.handleTableNavigationKey(key); handled {
				return m, cmd
			}
		} else {
			if cmd, handled := m.handleBoardNavigationKey(key); handled {
				return m, cmd
			}
		}
	}
	return m.updateNavigationKey(key)
}

func (m Model) updateNavigationKey(key string) (tea.Model, tea.Cmd) {
	switch key {
	case "/":
		m.filtering = true
		if m.screen == screenBoard {
			m.filter = ""
			m.resetSearchCursor()
		}
		return m, nil
	case "esc":
		return m, m.goBack()
	case "backspace":
		return m, m.goBack()
	case "up", "k":
		m.moveCursor(-1)
		return m, nil
	case "down", "j":
		m.moveCursor(1)
		return m, nil
	case "enter":
		return m, m.selectCurrent()
	case "p":
		if m.screen == screenProjectPicker || (m.selectedOwner == nil && m.screen != screenBoard && m.screen != screenViewPicker) {
			return m, nil
		}
		m.abandonReads()
		m.screen = screenProjectPicker
		m.cursor = 0
		m.filter = ""
		m.view = nil
		m.clearDetail()
		return m, nil
	case "v":
		if m.selectedProject != nil && m.selectedOwner != nil {
			cmd := (&m).startViewsLoad()
			return m, cmd
		}
		return m, nil
	case "r":
		return m, m.refresh()
	case "o":
		return m, m.openBrowserCmd()
	}
	return m, nil
}

var singleLineInput = strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ")

// appendInputText consumes text and paste payloads before printable shortcuts.
func (m *Model) appendInputText(text string) {
	switch m.activeEditor() {
	case viewFilterInput:
		m.viewFilter.insert(text)
	case issueMetadataInput:
		if !m.issueMetadataEditor.loading {
			m.issueMetadataEditor.filter += singleLineInput.Replace(text)
			m.issueMetadataEditor.index = 0
		}
	case tableFieldInput:
		if m.tableEditor.acceptsText() {
			m.tableEditor.draft += singleLineInput.Replace(text)
		} else if !m.tableEditor.loading {
			m.tableEditor.filter += singleLineInput.Replace(text)
			m.tableEditor.selectFirstMatch()
		}
	case commentInput:
		if !m.mutationLoading {
			m.commentDraft += text
		}
	case searchInput:
		m.filter += singleLineInput.Replace(text)
		m.resetSearchCursor()
	}
}

func deleteLastRune(text string) string {
	runes := []rune(text)
	if len(runes) == 0 {
		return text
	}
	return string(runes[:len(runes)-1])
}

// resetSearchCursor keeps picker and board focus valid after an edit.
func (m *Model) resetSearchCursor() {
	m.refreshFocusID = ""
	m.cursor = 0
	if m.screen == screenBoard {
		if m.isRowLayout() {
			m.clampTableRow(true)
		} else {
			m.clampBoardCursor()
		}
	}
}

func (m *Model) updateSearchKey(key string) (tea.Model, tea.Cmd) {
	switch key {
	case "enter":
		m.filtering = false
	case "esc":
		m.filtering = false
		m.filter = ""
	case "backspace":
		if m.filter == "" {
			return *m, nil
		}
		m.filter = deleteLastRune(m.filter)
	case "ctrl+u":
		m.filter = ""
	default:
		if m.screen != screenBoard {
			switch key {
			case "up", "k":
				m.moveCursor(-1)
			case "down", "j":
				m.moveCursor(1)
			}
		}
		return *m, nil
	}
	m.resetSearchCursor()
	return *m, nil
}
