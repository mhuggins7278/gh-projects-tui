package ui

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/mhuggins7278/gh-projects-tui/internal/github"
)

const snapshotTTL = 24 * time.Hour
const maxSnapshotBytes = 4 << 20

type boardSnapshot struct {
	At    time.Time
	Items []github.Item
}

type boardSnapshotMsg struct {
	scope boardReadScope
	items []github.Item
	path  string
}

func (m *Model) SetBoardSnapshots(enabled bool) {
	m.boardSnapshots = enabled
}

func (m Model) snapshotCommand(write bool) tea.Cmd {
	if !m.boardSnapshots || m.view == nil || m.view.ID == "" || m.isTimeline() || m.viewFilter != nil ||
		(write && (m.itemsErr != nil || m.itemsLoading || m.hasPendingSave() || m.pendingMutationReload != nil || m.mutationRefreshScope != nil)) {
		return nil
	}
	if _, ok := m.source.(accountIdentitySource); !ok {
		return nil
	}
	ctx, source, scope := m.ctx, m.source, m.currentBoardReadScope()
	// Serialize the small configuration here so the worker never observes a
	// later view edit. A view definition includes its saved filter and fields.
	configuration, err := json.Marshal(struct {
		Host, ProjectID string
		Owner           github.Owner
		Project         int
		View            github.View
	}{m.host, scope.projectID, scope.owner, scope.projectNumber, *m.view})
	if err != nil {
		return nil
	}
	var items []github.Item
	if write {
		items = cloneItems(m.items)
		for i := range items {
			if content := items[i].Content; content != nil {
				clean := *content
				clean.Body, clean.BodyAvailable = "", false
				clean.ViewerCanSetFields, clean.ViewerCanClose, clean.ViewerCanReopen = nil, nil, nil
				items[i].Content = &clean
			}
		}
	}
	return func() tea.Msg {
		account := cacheAccount(ctx, source)
		root, err := os.UserCacheDir()
		if err != nil || account == "" || ctx.Err() != nil {
			return nil
		}
		key, _ := json.Marshal([]string{account, string(configuration)})
		hash := sha256.Sum256(key)
		dir := filepath.Join(root, "gh-projects-tui", "boards-v1")
		path := filepath.Join(dir, hex.EncodeToString(hash[:])+".json")
		if write {
			storeBoardSnapshot(ctx, path, items)
			return nil
		}
		return boardSnapshotMsg{scope: scope, items: readBoardSnapshot(path, time.Now()), path: path}
	}
}

func readBoardSnapshot(path string, now time.Time) []github.Item {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxSnapshotBytes {
		return nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var snapshot boardSnapshot
	if json.Unmarshal(data, &snapshot) != nil || now.Before(snapshot.At) || now.Sub(snapshot.At) >= snapshotTTL {
		return nil
	}
	return snapshot.Items
}

func storeBoardSnapshot(ctx context.Context, path string, items []github.Item) {
	now := time.Now()
	data, err := json.Marshal(boardSnapshot{At: now, Items: items})
	if err != nil || len(data) > maxSnapshotBytes || ctx.Err() != nil {
		return
	}
	dir := filepath.Dir(path)
	if os.MkdirAll(dir, 0700) != nil {
		return
	}
	file, err := os.CreateTemp(dir, ".snapshot-*")
	if err != nil {
		return
	}
	defer os.Remove(file.Name())
	_, err = file.Write(data)
	closeErr := file.Close()
	if err == nil && closeErr == nil && ctx.Err() == nil && os.Rename(file.Name(), path) == nil {
		pruneCacheFiles(dir, time.Now(), snapshotTTL, 32, 32<<20)
	}
}

func (m Model) applyBoardSnapshot(msg boardSnapshotMsg) (tea.Model, tea.Cmd) {
	if !msg.scope.matches(m) || !m.itemsLoading || m.snapshotLiveStarted || len(m.items) > 0 || len(msg.items) == 0 {
		return m, nil
	}
	m.replaceProjectItems(msg.items)
	m.showingSnapshot, m.snapshotPath = true, msg.path
	if m.isTable() {
		m.clampTableRow(false)
	} else {
		m.clampBoardCursor()
	}
	return m, nil
}

func removeBoardSnapshot(path string) tea.Cmd {
	return func() tea.Msg {
		_ = os.Remove(path)
		return nil
	}
}
