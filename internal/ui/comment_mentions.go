package ui

import (
	"context"
	"strings"
	"time"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"github.com/mhuggins7278/gh-projects-tui/internal/github"
)

const commentMentionLimit = 5

type commentMention struct {
	start   int
	query   string
	options []github.IssueMetadataOption
	index   int
	loading bool
}

type commentMentionDebounceMsg uint64

type commentMentionResultsMsg struct {
	revision uint64
	options  []github.IssueMetadataOption
}

// The composer appends at the end of its draft. Recognize only a trailing
// mention, keeping emails, URLs, and manually typed team mentions intact.
func trailingCommentMention(draft string) (int, string, bool) {
	start := strings.LastIndexByte(draft, '@')
	if start < 0 {
		return 0, "", false
	}
	if start > 0 {
		before, _ := utf8.DecodeLastRuneInString(draft[:start])
		if !strings.ContainsRune(" \t\r\n([{\"'", before) {
			return 0, "", false
		}
	}
	query := draft[start+1:]
	for _, r := range query {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-') {
			return 0, "", false
		}
	}
	return start, strings.ToLower(query), true
}

func (m *Model) clearCommentMention() {
	m.commentMentionRevision++
	m.commentMention = nil
	if m.commentMentionCancel != nil {
		m.commentMentionCancel()
		m.commentMentionCancel = nil
	}
}

func (m *Model) scheduleCommentMention() tea.Cmd {
	m.clearCommentMention()
	if !m.detailVisible || !m.commentEditing || m.mutationLoading || m.detail == nil || m.detail.Content == nil || m.detail.Content.Kind != "Issue" || m.detail.Content.ID == "" {
		return nil
	}
	if _, ok := m.source.(assigneeSearchSource); !ok {
		return nil
	}
	start, query, ok := trailingCommentMention(m.commentDraft)
	if !ok {
		return nil
	}
	m.commentMention = &commentMention{start: start, query: query}
	if page, ok := readAssigneeCache(assigneeCachePath(m.host, m.detail.Content.Repository, query, "")); ok {
		m.applyCommentMentionResults(commentMentionResultsMsg{revision: m.commentMentionRevision, options: page.Options})
		return nil
	}
	m.commentMention.loading = true
	revision := m.commentMentionRevision
	return tea.Tick(250*time.Millisecond, func(time.Time) tea.Msg { return commentMentionDebounceMsg(revision) })
}

func (m *Model) startCommentMentionSearch(revision uint64) tea.Cmd {
	if !m.commentEditing || !m.detailVisible || m.commentMention == nil || m.commentMentionRevision != revision || m.detail == nil || m.detail.Content == nil {
		return nil
	}
	source, ok := m.source.(assigneeSearchSource)
	if !ok {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), mutationRequestTimeout)
	m.commentMentionCancel = cancel
	issueID, query := m.detail.Content.ID, m.commentMention.query
	path := assigneeCachePath(m.host, m.detail.Content.Repository, query, "")
	return func() tea.Msg {
		defer cancel()
		page, err := source.SearchIssueAssignees(ctx, issueID, query, "")
		if err != nil || ctx.Err() != nil {
			return commentMentionResultsMsg{revision: revision}
		}
		writeAssigneeCache(path, page)
		return commentMentionResultsMsg{revision: revision, options: page.Options}
	}
}

func (m *Model) applyCommentMentionResults(msg commentMentionResultsMsg) {
	if !m.commentEditing || !m.detailVisible || m.commentMention == nil || m.commentMentionRevision != msg.revision {
		return
	}
	m.commentMentionCancel = nil
	if len(msg.options) == 0 {
		m.commentMention = nil
		return
	}
	m.commentMention.loading = false
	m.commentMention.options = msg.options
}

func (m Model) renderCommentMentions() string {
	mention := m.commentMention
	if mention == nil {
		return ""
	}
	switch {
	case mention.loading:
		return mutedStyle.Render("Searching usernames…") + "\n\n"
	case len(mention.options) == 0:
		return ""
	}
	start := max(0, mention.index-commentMentionLimit+1)
	end := min(len(mention.options), start+commentMentionLimit)
	var options []string
	for i := start; i < end; i++ {
		name := "@" + mention.options[i].Name
		if i == mention.index {
			name = statusStyle.Render("› " + name)
		}
		options = append(options, name)
	}
	return strings.Join(options, "  ") + "\n" + mutedStyle.Render("↑/↓ choose · tab complete · esc dismiss") + "\n\n"
}
