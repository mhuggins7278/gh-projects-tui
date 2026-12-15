package ui

import (
	"context"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/mhuggins7278/gh-projects-tui/internal/github"
)

type streamedIssueDetailSource interface {
	LoadItemFields(context.Context, github.Owner, int, string) (github.ItemDetail, error)
	LoadIssueBody(context.Context, string) (github.ItemDetail, error)
	PageIssueComments(context.Context, string, string) (github.IssueCommentsPage, error)
}

type issueCommentsMsg struct {
	scope     boardReadScope
	requestID uint64
	after     string
	page      github.IssueCommentsPage
	err       error
}

func (m *Model) cancelDetailRead() {
	if m.detailReadCancel != nil {
		m.detailReadCancel()
		m.detailReadCancel = nil
	}
	m.detailReadContext = nil
	m.detailCommentCursors = nil
}

func (m *Model) resetDetailReadContext() {
	m.cancelDetailRead()
	ctx := m.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	m.detailReadContext, m.detailReadCancel = context.WithCancel(ctx)
}

func (m *Model) beginIssueComments() tea.Cmd {
	detail := *m.detail
	detail.CommentsLoading, detail.CommentsError = true, ""
	m.detail = &detail
	m.detailCommentCursors = make(map[string]bool)
	return m.pageIssueComments("")
}

func (m Model) pageIssueComments(after string) tea.Cmd {
	source := m.source.(streamedIssueDetailSource)
	ctx, scope, requestID := m.detailReadContext, m.currentBoardReadScope(), m.detailRequestID
	issueID := m.detail.Content.ID
	return func() tea.Msg {
		page, err := source.PageIssueComments(ctx, issueID, after)
		return issueCommentsMsg{scope: scope, requestID: requestID, after: after, page: page, err: err}
	}
}

func (m Model) updateIssueComments(msg issueCommentsMsg) (tea.Model, tea.Cmd) {
	if !msg.scope.matches(m) || !m.detailVisible || msg.requestID != m.detailRequestID || m.detail == nil || !m.detail.CommentsLoading {
		return m, nil
	}
	detail := *m.detail
	m.detail = &detail
	if msg.err != nil {
		detail.CommentsLoading, detail.CommentsError = false, msg.err.Error()
		m.cancelDetailRead()
		return m, nil
	}
	comments := make([]github.IssueComment, 0, len(detail.Comments)+len(msg.page.Comments))
	seen := make(map[string]bool)
	var provisional []github.IssueComment
	for _, comment := range detail.Comments {
		if strings.HasPrefix(comment.ID, "pending-comment-") {
			provisional = append(provisional, comment)
		} else if msg.after != "" {
			comments = append(comments, comment)
			seen[comment.ID] = true
		}
	}
	for _, comment := range msg.page.Comments {
		if comment.ID != "" && !seen[comment.ID] {
			seen[comment.ID] = true
			comments = append(comments, comment)
		}
	}
	detail.Comments = append(comments, provisional...)
	if msg.page.Next != "" {
		if m.detailCommentCursors[msg.page.Next] || msg.page.Next == msg.after {
			detail.CommentsLoading, detail.CommentsError = false, "comment pagination repeated a cursor"
			m.cancelDetailRead()
			return m, nil
		}
		m.detailCommentCursors[msg.page.Next] = true
		return m, m.pageIssueComments(msg.page.Next)
	}
	detail.CommentsLoading, detail.CommentsLoaded = false, true
	m.cancelDetailRead()
	// Store confirmed discussion data only. A pending or failed local
	// submission belongs to the open detail panel.
	cached := detail
	cached.Comments = comments
	m.cacheItemDetail(cached)
	return m, nil
}

func (m *Model) cacheItemDetail(detail github.ItemDetail) {
	// Bound the session cache even on projects with long discussions.
	const maxDetails = 32
	if m.detailCache == nil {
		m.detailCache = make(map[string]github.ItemDetail)
	}
	if _, ok := m.detailCache[detail.ID]; !ok && len(m.detailCache) >= maxDetails {
		for id := range m.detailCache {
			delete(m.detailCache, id)
			break
		}
	}
	m.detailCache[detail.ID] = detail
}
