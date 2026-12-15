package ui

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/mhuggins7278/gh-projects-tui/internal/github"
)

type authenticatedMetadataSource struct{ *metadataTestSource }

func (*authenticatedMetadataSource) AccountIdentity(context.Context) string { return "viewer" }

func TestAssigneePickerReusesRepositoryCandidates(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	m, source := metadataModel()
	m.source = &authenticatedMetadataSource{source}
	m.items[0].Content.Repository = "owner/repo"
	m = openMetadata(t, m, "a")
	if len(source.searches) != 1 {
		t.Fatal("initial candidates not fetched")
	}
	m, _ = editorKey(m, "esc")
	// Reopen in a fresh model to exercise the persisted cache as well.
	fresh, _ := metadataModel()
	fresh.source = &authenticatedMetadataSource{source}
	fresh.items[0].Content.Repository = "owner/repo"
	fresh = openMetadata(t, fresh, "a")
	if len(source.searches) != 1 || fresh.issueMetadataEditor.searchLoading || len(fresh.issueMetadataEditor.options) == 0 {
		t.Fatalf("cached reopen searched again: %v", source.searches)
	}
	fresh, _ = editorKey(fresh, "esc")
	source.canEdit = false
	fresh = openMetadata(t, fresh, "a")
	if fresh.issueMetadataEditor != nil {
		t.Fatal("cache bypassed fresh permissions")
	}
}

func TestAssigneeCacheExpiryAndIsolation(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	path := assigneeCachePath("github.com", "viewer", "owner/repo", "", "")
	page := github.AssigneeSearchPage{CanEdit: true, Options: []github.IssueMetadataOption{{ID: "user", Name: "Alice"}}}
	writeAssigneeCache(path, page)
	if _, ok := readAssigneeCache(path); !ok {
		t.Fatal("fresh cache missed")
	}
	for _, other := range []string{assigneeCachePath("github.com", "other-viewer", "owner/repo", "", ""), assigneeCachePath("work.example", "viewer", "owner/repo", "", ""), assigneeCachePath("github.com", "viewer", "owner/other", "", ""), assigneeCachePath("github.com", "viewer", "owner/repo", "Alice", ""), assigneeCachePath("github.com", "viewer", "owner/repo", "", "next")} {
		if _, ok := readAssigneeCache(other); ok {
			t.Fatal("cache leaked across scope or query")
		}
	}
	data, _ := json.Marshal(cachedAssignees{At: time.Now().Add(-assigneeCacheTTL), Page: page})
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	if _, ok := readAssigneeCache(path); ok {
		t.Fatal("expired candidates reused")
	}
	if err := os.WriteFile(path, []byte("broken"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, ok := readAssigneeCache(path); ok {
		t.Fatal("corrupt cache accepted")
	}
}

func TestAssigneeCacheConcurrentWritesAndPruning(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	path := assigneeCachePath("github.com", "viewer", "owner/repo", "", "")
	page := github.AssigneeSearchPage{CanEdit: true, Options: []github.IssueMetadataOption{{ID: "user", Name: "Alice"}}}
	var writers sync.WaitGroup
	for range 8 {
		writers.Go(func() { writeAssigneeCache(path, page) })
	}
	writers.Wait()
	if result, ok := readAssigneeCache(path); !ok || len(result.Options) != 1 {
		t.Fatal("concurrent writes left a corrupt cache page")
	}
	dir := filepath.Dir(path)
	unrelated := filepath.Join(dir, "keep.json")
	if err := os.WriteFile(unrelated, []byte("unrelated"), 0600); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	old := now.Add(-2 * assigneeCacheTTL)
	for _, file := range []string{path, unrelated} {
		if err := os.Chtimes(file, old, old); err != nil {
			t.Fatal(err)
		}
	}
	pruneCacheFiles(dir, now, assigneeCacheTTL, 256, 16<<20)
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("expired page was not pruned: %v", err)
	}
	if _, err := os.Stat(unrelated); err != nil {
		t.Fatalf("pruning touched an unrelated file: %v", err)
	}
	data, _ := json.Marshal(cachedAssignees{At: now.Add(time.Hour), Page: page})
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	if _, ok := readAssigneeCache(path); ok {
		t.Fatal("cache accepted a future-dated page")
	}
}
