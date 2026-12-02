package ui

import (
	"reflect"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/mhuggins7278/gh-projects-tui/internal/github"
)

func TestCommentMentionCompletesSelectedUsername(t *testing.T) {
	m, source := metadataModel()
	source.options = append(source.options, github.IssueMetadataOption{ID: "c", Name: "Alpine"})
	source.canEdit = false // Mentioning someone does not require assignment rights.
	m, _ = editorKey(m, "c")
	updated, search := m.Update(tea.PasteMsg{Content: "Please review\n@al"})
	m = runMembershipReads(t, updated.(Model), search)
	if !reflect.DeepEqual(source.searches, []string{"al"}) || !strings.Contains(m.renderDetailPanel(), "@Alpha") {
		t.Fatalf("mention search did not display results: %v", source.searches)
	}
	m, _ = editorKey(m, "down")
	updated, cmd := m.Update(tea.KeyPressMsg(tea.Key{Code: tea.KeyTab}))
	m = updated.(Model)
	if cmd != nil || !m.commentEditing || m.commentMention != nil || m.commentDraft != "Please review\n@Alpine " {
		t.Fatalf("Tab should complete the mention and keep the draft open, got %q", m.commentDraft)
	}
}

func TestCommentMentionDismissalIgnoresOldResults(t *testing.T) {
	m, _ := metadataModel()
	m, _ = editorKey(m, "c")
	m, _ = editorKey(m, "@")
	m, _ = editorKey(m, "a")
	revision := m.commentMentionRevision
	m, _ = editorKey(m, "esc")
	updated, _ := m.Update(commentMentionResultsMsg{revision: revision, options: []github.IssueMetadataOption{{ID: "a", Name: "Alpha"}}})
	m = updated.(Model)
	if !m.commentEditing || m.commentMention != nil || m.commentDraft != "@a" {
		t.Fatal("dismissing suggestions changed the draft or let stale results reopen them")
	}
	m, _ = editorKey(m, "esc")
	if m.commentEditing {
		t.Fatal("escape should cancel when suggestions are closed")
	}
}
