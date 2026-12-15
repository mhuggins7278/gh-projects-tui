package ui

import (
	"context"
	"errors"
	"os"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/mhuggins7278/gh-projects-tui/internal/github"
)

type snapshotTestSource struct {
	fakePickerSource
	account string
}

func (s *snapshotTestSource) AccountIdentity(context.Context) string { return s.account }

func TestWarmSnapshotPreservesFocusAndWaitsForVerifiedItems(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	source := &snapshotTestSource{account: "viewer"}
	m := tableActionModel(source)
	m.view.ID = "saved-view"
	m.SetBoardSnapshots(true)
	m.items[0].Content.Body = "private detail body"
	m.snapshotCommand(true)()
	if m.items[0].Content.Body == "" {
		t.Fatal("snapshot storage modified the live item")
	}
	m.startItemsLoad()
	scope := m.currentBoardReadScope()
	m = runMembershipReads(t, m, m.snapshotCommand(false))
	if !m.showingSnapshot || len(m.items) != 2 || m.items[0].Content.Body != "" {
		t.Fatal("expected a warm snapshot without detail bodies")
	}
	m.tableFocusID = "two"
	n, _ := m.Update(itemsPageMsg{scope: scope, generation: m.generation, reset: true,
		page: github.ItemsPage{Items: []github.Item{readerItem("one")}, HasNext: true, EndCursor: "page2"}})
	m = n.(Model)
	if !m.showingSnapshot || len(m.items) != 2 {
		t.Fatal("a partial live response replaced the cached view")
	}
	n, _ = m.Update(itemsPageMsg{scope: scope, generation: m.generation, page: github.ItemsPage{Items: []github.Item{readerItem("two"), readerItem("three")}}})
	m = n.(Model)
	if m.showingSnapshot || len(m.items) != 3 || m.tableFocusID != "two" {
		t.Fatalf("live replacement lost rows or focus: %q", m.tableFocusID)
	}
	source.account = "another-viewer"
	m.startItemsLoad()
	if msg := m.snapshotCommand(false)().(boardSnapshotMsg); len(msg.items) != 0 {
		t.Fatal("snapshot crossed account boundaries")
	}
}

func BenchmarkWarmBoardSnapshot(b *testing.B) {
	b.Setenv("XDG_CACHE_HOME", b.TempDir())
	m := benchmarkSortedBoardModel(700, false)
	m.source = &snapshotTestSource{account: "viewer"}
	m.view.ID, m.view.ProjectID = "saved-view", "project"
	m.selectedOwner, m.selectedProject = &github.Owner{Login: "owner"}, &github.Project{Number: 1}
	m.SetBoardSnapshots(true)
	m.snapshotCommand(true)()
	m.startItemsLoad()
	cmd := m.snapshotCommand(false)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		msg := cmd()
		rendered, _ := m.Update(msg)
		if !rendered.(Model).showingSnapshot {
			b.Fatal("fixture snapshot missing")
		}
		_ = rendered.View().Content
	}
}

func TestBoardSnapshotIsEvictedWhenLiveReadFails(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	source := &snapshotTestSource{account: "viewer"}
	m := tableActionModel(source)
	m.view.ID = "saved-view"
	m.SetBoardSnapshots(true)
	m.snapshotCommand(true)()
	m.startItemsLoad()
	m = runMembershipReads(t, m, m.snapshotCommand(false))
	path := m.snapshotPath
	if !m.showingSnapshot || path == "" {
		t.Fatal("fixture must first display its cached rows")
	}
	m = runMembershipReads(t, m, func() tea.Msg {
		return itemsPageMsg{scope: m.currentBoardReadScope(), generation: m.generation,
			err: errors.New("permission denied")}
	})
	if m.showingSnapshot || len(m.items) != 0 || m.itemsErr == nil {
		t.Fatal("live read failure retained cached data on screen")
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("live read failure did not evict the displayed snapshot: %v", err)
	}
}
