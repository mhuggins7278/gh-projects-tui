package ui

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/mhuggins7278/gh-projects-tui/internal/github"
)

type pagedDetailTestSource struct {
	*fieldEditorSource
	commentCalls []string
}

func (s *pagedDetailTestSource) LoadItemFields(ctx context.Context, owner github.Owner, project int, item string) (github.ItemDetail, error) {
	detail, err := s.LoadItemDetail(ctx, owner, project, item)
	if detail.Content != nil {
		content := *detail.Content
		content.Body, content.BodyAvailable = "Readable before comments", true
		detail.Content = &content
	}
	return detail, err
}

func (*pagedDetailTestSource) LoadIssueBody(context.Context, string) (github.ItemDetail, error) {
	return github.ItemDetail{}, errors.New("unexpected outside-project read")
}

func (s *pagedDetailTestSource) PageIssueComments(ctx context.Context, _ string, after string) (github.IssueCommentsPage, error) {
	if err := ctx.Err(); err != nil {
		return github.IssueCommentsPage{}, err
	}
	s.commentCalls = append(s.commentCalls, after)
	if after == "" {
		return github.IssueCommentsPage{Comments: []github.IssueComment{{ID: "first", Body: "First comment"}}, Next: "next"}, nil
	}
	return github.IssueCommentsPage{}, errors.New("discussion page unavailable")
}

func TestIssueDetailStreamsCommentsAndCancelsOnClose(t *testing.T) {
	for _, closeEarly := range []bool{false, true} {
		m, base := editorModel(github.Field{ID: "notes", Name: "Notes", DataType: "TEXT"})
		source := &pagedDetailTestSource{fieldEditorSource: base}
		m.source = source
		m.detailVisible, m.detailItemID = true, "one"
		cmd := m.loadItemDetailCmd("one", m.detailRequestID, m.currentBoardReadScope())
		n, first := m.Update(cmd())
		m = n.(Model)
		if m.detailLoading || m.detail.Content.Body != "Readable before comments" || !m.detail.CommentsLoading || len(source.commentCalls) != 0 {
			t.Fatal("detail waited for the comments request")
		}
		n, second := m.Update(first())
		m = n.(Model)
		if len(m.detail.Comments) != 1 || second == nil {
			t.Fatal("first comment page was not shown")
		}
		if closeEarly {
			m, _ = editorKey(m, "esc")
			msg := second().(issueCommentsMsg)
			if !errors.Is(msg.err, context.Canceled) || len(source.commentCalls) != 1 {
				t.Fatal("escaping detail did not cancel the next comment read")
			}
			n, _ = m.Update(msg)
			if n.(Model).detailVisible || m.ctx.Err() != nil {
				t.Fatal("obsolete discussion reopened detail or cancelled the board")
			}
			continue
		}
		n, _ = m.Update(second())
		m = n.(Model)
		if m.detail.CommentsLoading || m.detail.CommentsError == "" || len(m.detail.Comments) != 1 {
			t.Fatal("failed second page discarded the first")
		}
	}
}

func TestMarkdownBlocksReuseUnchangedDiscussion(t *testing.T) {
	var cache markdownBlockCache
	var rendered []string
	render := func(body string) []string {
		rendered = append(rendered, body)
		return []string{body}
	}
	draw := cache.withRender(80, render)
	draw("one")
	draw("two")
	draw = cache.withRender(80, render)
	draw("one")
	draw("two edited")
	draw("three")
	cache.withRender(90, render)("one")
	if !reflect.DeepEqual(rendered, []string{"one", "two", "two edited", "three", "one"}) {
		t.Fatalf("unexpected rendering calls: %v", rendered)
	}
}

func TestMembershipReadRestartsAfterAnInterveningWrite(t *testing.T) {
	m, base := editorModel(github.Field{ID: "notes", Name: "Notes", DataType: "TEXT"})
	m.view.Filter = "label:visible"
	first := m.startMutationViewRefresh()()
	if follow := m.startMutationViewRefresh(); follow != nil {
		t.Fatal("launched a second refresh before the first finished")
	}
	m.mutationLoading = true
	updated, cmd := m.Update(first)
	m = updated.(Model)
	if cmd != nil || m.mutationRefreshScope == nil || len(m.items) != 1 {
		t.Fatal("read overwrote state or lost the pending refresh during a write")
	}
	m.mutationLoading = false
	base.canonical = nil
	m = runMembershipReads(t, m, func() tea.Msg { return tea.WindowSizeMsg{Width: 100, Height: 30} })
	if base.reads != 2 || len(m.items) != 0 || m.mutationRefreshScope != nil {
		t.Fatalf("coalesced refresh not applied: reads=%d, items=%d", base.reads, len(m.items))
	}
}

func TestPendingCommentCanCloseDetailAndStaleReplyIsIgnored(t *testing.T) {
	source := &commentActionPickerSource{}
	m := tableActionModel(source)
	m.detailVisible, m.detailItemID = true, "one"
	content := m.items[0].Content
	m.detail = &github.ItemDetail{ID: "one", Content: content, CommentsLoaded: true}
	m, _ = editorKey(m, "c")
	m, _ = editorKey(m, "n")
	m, send := editorKey(m, "enter")
	if send == nil || m.commentSave == nil {
		t.Fatal("comment was not submitted")
	}
	original := *m.commentSave
	m, _ = editorKey(m, "esc")
	if m.detailVisible || !m.hasPendingSave() {
		t.Fatal("closing the detail panel lost the pending comment")
	}
	m.selectedProject = &github.Project{Number: 2}
	m.detailCache["one"] = github.ItemDetail{ID: "other-project-detail"}
	finished, refresh := m.Update(send())
	m = finished.(Model)
	if refresh != nil || m.hasPendingSave() || !reflect.DeepEqual(source.comments, []github.IssueComment{{ID: "new-comment", Author: "viewer", CreatedAt: "2025-01-01T12:00:00Z", Body: "n"}}) {
		t.Fatalf("background comment did not settle once: %#v", source.comments)
	}
	later := pendingCommentSave{id: "newer", itemID: "one"}
	m.commentSave = &later
	finished, refresh = m.Update(commentSavedMsg{save: original, err: errors.New("late reply")})
	m = finished.(Model)
	if refresh != nil || m.commentSave == nil || *m.commentSave != later || m.detailCache["one"].ID != "other-project-detail" {
		t.Fatal("an old comment reply altered a different project's cache or pending save")
	}
}

func TestAppendingCommentRendersOnlyNewMarkdown(t *testing.T) {
	var cache markdownBlockCache
	calls := 0
	render := func(body string) []string {
		calls++
		return []string{body}
	}
	detail := github.ItemDetail{Content: &github.Content{Kind: "Issue"}, CommentsLoaded: true}
	for i := range 100 {
		detail.Comments = append(detail.Comments, github.IssueComment{ID: fmt.Sprint(i), Body: fmt.Sprintf("Comment %d", i)})
	}
	_ = detailLinesWithMarkdown(detail, 80, false, cache.withRender(76, render))
	detail.Comments = append(detail.Comments, github.IssueComment{ID: "new", Body: "New comment"})
	_ = detailLinesWithMarkdown(detail, 80, false, cache.withRender(76, render))
	if calls != 101 {
		t.Fatalf("rendered %d blocks for 101 distinct comments", calls)
	}
	m := NewModel(nil)
	for i := range 64 {
		m.cacheItemDetail(github.ItemDetail{ID: fmt.Sprint(i)})
	}
	if len(m.detailCache) != 32 || m.detailCache["63"].ID != "63" {
		t.Fatal("issue detail cache did not retain the latest entry within its limit")
	}
}

func TestCommentPagesKeepOptimisticCommentAtEndAndOutOfCache(t *testing.T) {
	m, base := editorModel(github.Field{ID: "notes", Name: "Notes", DataType: "TEXT"})
	m.source = &pagedDetailTestSource{fieldEditorSource: base}
	m.detailVisible, m.detailItemID = true, "one"
	m.detail = &github.ItemDetail{ID: "one", Content: m.items[0].Content,
		Comments: []github.IssueComment{{ID: "pending-comment-1", Body: "Sending"}}}
	m.resetDetailReadContext()
	first := m.beginIssueComments()
	updated, _ := m.Update(first())
	m = updated.(Model)
	if len(m.detail.Comments) != 2 || m.detail.Comments[0].ID != "first" || m.detail.Comments[1].ID != "pending-comment-1" {
		t.Fatalf("first page moved the sending comment into the middle: %#v", m.detail.Comments)
	}
	updated, _ = m.Update(issueCommentsMsg{scope: m.currentBoardReadScope(), requestID: m.detailRequestID, after: "next",
		page: github.IssueCommentsPage{Comments: []github.IssueComment{{ID: "second"}}}})
	m = updated.(Model)
	if len(m.detail.Comments) != 3 || m.detail.Comments[1].ID != "second" || m.detail.Comments[2].ID != "pending-comment-1" {
		t.Fatalf("second page moved the sending comment into the middle: %#v", m.detail.Comments)
	}
	if cached := m.detailCache["one"]; len(cached.Comments) != 2 {
		t.Fatalf("cached a provisional submission: %#v", cached.Comments)
	}
}
