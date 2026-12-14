package ui

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/mhuggins7278/gh-projects-tui/internal/github"
)

// Expose the production settle path and record any unexpected project reads.
type saveTestSource struct {
	fakePickerSource
	projectReads int
}

func (s *saveTestSource) PageMutationItems(context.Context, github.Owner, int, string, []github.Field) (github.ItemsPage, error) {
	s.projectReads++
	return github.ItemsPage{}, errors.New("unexpected project read")
}

func TestQuitDrainsBoardSave(t *testing.T) {
	for _, scenario := range []struct {
		name string
		err  error
	}{
		{name: "confirmed"},
		{name: "rejected", err: &github.MutationError{Err: errors.New("denied")}},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			view := writableStatusView()
			view.Layout = github.BoardLayout
			items := []github.Item{combinedItem("target", "", "b"), combinedItem("moving", "", "a")}
			var calls []string
			source := &saveTestSource{fakePickerSource: fakePickerSource{mutations: &calls, canonicalItems: &items, positionMutationErr: scenario.err}}
			m := mutationModel(source, view, items)
			m.boardFocusID = "moving"
			m.clampBoardCursor()
			updated, settle := m.Update(keyPress("L"))
			m = updated.(Model)
			if settle == nil {
				t.Fatal("expected a queued save")
			}
			updated, cmd := m.Update(keyPress("q"))
			m = updated.(Model)
			if cmd != nil || !m.quitAfterSaves || len(calls) != 0 || !strings.Contains(m.footerHints(), "Finishing saves") {
				t.Fatalf("quit did not wait before submission: %v", calls)
			}
			updated, write := m.Update(mutationSettleMsg{sessionID: m.mutationSession.id})
			m = updated.(Model)
			updated, cmd = m.Update(keyPress("L"))
			m = updated.(Model)
			if cmd != nil || len(m.mutationSession.intents) != 1 {
				t.Fatal("quit accepted another edit while draining")
			}
			updated, cmd = m.Update(write())
			m = updated.(Model)
			if source.projectReads != 0 || !reflect.DeepEqual(calls, []string{"field:b", "position:top"}) {
				t.Fatalf("writes = %v", calls)
			}
			if scenario.err != nil {
				if cmd != nil || m.quitAfterSaves || !strings.Contains(m.status, "partially saved") {
					t.Fatalf("partial save should stay open: %q", m.status)
				}
				return
			}
			requireQuit(t, cmd)
		})
	}
}

func TestQuitWaitsForOtherSaveTypes(t *testing.T) {
	t.Run("comment", func(t *testing.T) {
		m := NewModel(nil)
		m.detailItemID, m.mutationLoading = "item", true
		updated, cmd := m.Update(keyPress("q"))
		m = updated.(Model)
		if cmd != nil || !m.quitAfterSaves {
			t.Fatal("quit did not wait for the comment")
		}
		updated, cmd = m.Update(issueActionMsg{itemID: "item", commentID: "comment", err: errors.New("network error"), status: "Comment outcome uncertain"})
		m = updated.(Model)
		if cmd != nil || m.quitAfterSaves || m.status != "Comment outcome uncertain" {
			t.Fatalf("expected to stay open with the error, got %q", m.status)
		}
	})
	t.Run("project item", func(t *testing.T) {
		m := NewModel(nil)
		m.tableAction = &tableActionState{itemID: "item", phase: "saving"}
		updated, cmd := m.Update(keyPress("q"))
		m = updated.(Model)
		if cmd != nil || !m.quitAfterSaves {
			t.Fatal("quit did not wait for the project item save")
		}
		_, cmd = m.Update(tableActionMsg{itemID: "item"})
		requireQuit(t, cmd)
	})
	t.Run("filter and force quit", func(t *testing.T) {
		m := NewModel(nil)
		m.viewFilter = &viewFilterState{preview: true, saving: true}
		updated, cmd := m.Update(keyPress("q"))
		m = updated.(Model)
		if cmd != nil || !m.quitAfterSaves {
			t.Fatal("quit did not wait for the filter save")
		}
		_, cmd = m.Update(keyPress("ctrl+c"))
		requireQuit(t, cmd)
	})
	t.Run("read and unsubmitted confirmation", func(t *testing.T) {
		m := NewModel(nil)
		m.itemsLoading = true
		m.tableAction = &tableActionState{phase: "confirm"}
		_, cmd := m.Update(keyPress("q"))
		requireQuit(t, cmd)
	})
}

func requireQuit(t *testing.T, cmd tea.Cmd) {
	t.Helper()
	if cmd == nil {
		t.Fatal("expected a quit command")
	}
	if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Fatal("expected a quit message")
	}
}

func TestQuitKeepsUncertainBoardSaveOpen(t *testing.T) {
	view := writableStatusView()
	view.Layout = github.BoardLayout
	items := []github.Item{combinedItem("moving", "", "a")}
	var calls []string
	source := fakePickerSource{canonicalItems: &items, mutations: &calls, fieldMutationErr: context.DeadlineExceeded}
	m := mutationModel(source, view, items)
	m, settle := editorKey(m, "L")
	m, cmd := editorKey(m, "q")
	if cmd != nil || !m.quitAfterSaves {
		t.Fatal("quit did not wait for the queued move")
	}
	m = runMutationCommands(t, m, settle)
	if m.quitAfterSaves || m.mutationSession == nil || !m.mutationSession.blocked || !strings.Contains(m.status, "press r") {
		t.Fatalf("uncertain write should stay open for readback: %q", m.status)
	}
	m, cmd = editorKey(m, "q")
	if cmd != nil || m.quitAfterSaves || !reflect.DeepEqual(calls, []string{"field:b"}) {
		t.Fatalf("quit should leave the blocked write alone: %v", calls)
	}
}
