package ui

import (
	"context"
	"fmt"

	tea "charm.land/bubbletea/v2"
	"github.com/mhuggins7278/gh-projects-tui/internal/github"
)

type pendingCommentSave struct {
	id, itemID, issueID string
	scope               boardReadScope
}

type commentSavedMsg struct {
	save pendingCommentSave
	err  error
}

func (m *Model) submitComment(source IssueActionSource, body string) tea.Cmd {
	m.nextCommentSave++
	save := pendingCommentSave{
		id: fmt.Sprintf("pending-comment-%d", m.nextCommentSave), itemID: m.detailItemID,
		issueID: m.detail.Content.ID, scope: m.currentBoardReadScope(),
	}
	m.commentSave = &save
	if m.detail.CommentsLoaded || m.detail.CommentsLoading {
		detail := *m.detail
		detail.Comments = append([]github.IssueComment(nil), detail.Comments...)
		detail.Comments = append(detail.Comments, github.IssueComment{ID: save.id, Author: "You (sending)", Body: body})
		m.detail = &detail
	}
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), mutationRequestTimeout)
		defer cancel()
		return commentSavedMsg{save: save, err: source.IssueComment(ctx, save.issueID, body)}
	}
}

func (m Model) updateCommentSaved(msg commentSavedMsg) (tea.Model, tea.Cmd) {
	if m.commentSave == nil || *m.commentSave != msg.save {
		return m, nil
	}
	m.commentSave = nil
	outcome := m.recordSaveResult(msg.err)
	sameProject := msg.save.scope.sameProject(m)
	if sameProject {
		delete(m.detailCache, msg.save.itemID)
	}
	sameDetail := sameProject && m.detailVisible && m.detailItemID == msg.save.itemID
	if outcome != saveConfirmed {
		if outcome == saveUncertain {
			m.status = "Comment submission outcome is uncertain. Check GitHub before retrying."
		} else {
			m.status = "Comment failed: " + msg.err.Error()
		}
		if sameDetail && m.detail != nil {
			detail := *m.detail
			detail.Comments = append([]github.IssueComment(nil), detail.Comments...)
			for i := range detail.Comments {
				if detail.Comments[i].ID == msg.save.id {
					detail.Comments[i].Author = "You (not sent)"
					if outcome == saveUncertain {
						detail.Comments[i].Author = "You (outcome unknown)"
					}
				}
			}
			m.detail = &detail
		}
		return m, nil
	}
	if !sameDetail {
		return m, nil
	}

	m.status = ""
	m.detailRequestID++
	if _, ok := m.source.(streamedIssueDetailSource); ok && m.detail != nil && m.detail.Content != nil &&
		m.detail.Content.Kind == "Issue" && m.detail.Content.ID == msg.save.issueID {
		m.resetDetailReadContext()
		detail := *m.detail
		detail.Comments = make([]github.IssueComment, 0, len(m.detail.Comments))
		for _, comment := range m.detail.Comments {
			if comment.ID != msg.save.id {
				detail.Comments = append(detail.Comments, comment)
			}
		}
		m.detail = &detail
		return m, m.beginIssueComments()
	}
	return m, m.loadItemDetailCmd(m.detailItemID, m.detailRequestID, m.currentBoardReadScope())
}
