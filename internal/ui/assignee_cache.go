package ui

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/mhuggins7278/gh-projects-tui/internal/github"
)

const assigneeCacheTTL = 15 * time.Minute

type cachedAssignees struct {
	At   time.Time
	Page github.AssigneeSearchPage
}

// Only candidates are cached. Opening the editor still checks current issue
// membership and permissions before any cached results can be used.
func assigneeCachePath(host, account, repository, query, after string) string {
	if account == "" || repository == "" {
		return ""
	}
	root, err := os.UserCacheDir()
	if err != nil {
		return ""
	}
	identity, _ := json.Marshal([]string{strings.ToLower(host), account, strings.ToLower(repository), query, after})
	hash := sha256.Sum256(identity)
	return filepath.Join(root, "gh-projects-tui", "assignees-v2", hex.EncodeToString(hash[:])+".json")
}

func readAssigneeCache(path string) (github.AssigneeSearchPage, bool) {
	if path == "" {
		return github.AssigneeSearchPage{}, false
	}
	if info, err := os.Lstat(path); err != nil || !info.Mode().IsRegular() || info.Size() > maxAssigneeCachePage {
		return github.AssigneeSearchPage{}, false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return github.AssigneeSearchPage{}, false
	}
	var entry cachedAssignees
	if json.Unmarshal(data, &entry) != nil || time.Since(entry.At) < 0 || time.Since(entry.At) >= assigneeCacheTTL || !entry.Page.CanEdit {
		return github.AssigneeSearchPage{}, false
	}
	return entry.Page, true
}

func writeAssigneeCache(path string, page github.AssigneeSearchPage) {
	if path == "" || !page.CanEdit {
		return
	}
	data, err := json.Marshal(cachedAssignees{At: time.Now(), Page: page})
	if err != nil || len(data) > maxAssigneeCachePage {
		return
	}
	dir := filepath.Dir(path)
	if os.MkdirAll(dir, 0700) != nil {
		return
	}
	file, err := os.CreateTemp(dir, ".assignees-*")
	if err != nil {
		return
	}
	defer os.Remove(file.Name())
	_, err = file.Write(data)
	closeErr := file.Close()
	if err == nil && closeErr == nil {
		if os.Rename(file.Name(), path) == nil {
			maybePruneAssigneeCache(dir)
		}
	}
}

const maxAssigneeCachePage = 512 << 10

type accountIdentitySource interface {
	AccountIdentity(context.Context) string
}

func cacheAccount(ctx context.Context, source any) string {
	if identity, ok := source.(accountIdentitySource); ok {
		return identity.AccountIdentity(ctx)
	}
	return ""
}

var assigneePruning = struct {
	sync.Mutex
	dir string
	at  time.Time
}{}

func maybePruneAssigneeCache(dir string) {
	now := time.Now()
	assigneePruning.Lock()
	if assigneePruning.dir == dir && now.Sub(assigneePruning.at) < time.Minute {
		assigneePruning.Unlock()
		return
	}
	assigneePruning.dir, assigneePruning.at = dir, now
	assigneePruning.Unlock()
	pruneCacheFiles(dir, now, assigneeCacheTTL, 256, 16<<20)
}

func pruneCacheFiles(dir string, now time.Time, ttl time.Duration, maxPages int, maxBytes int64) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	var retained []os.FileInfo
	for _, entry := range entries {
		hash, ok := strings.CutSuffix(entry.Name(), ".json")
		if !ok || len(hash) != 64 {
			continue
		}
		if _, err := hex.DecodeString(hash); err != nil {
			continue
		}
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		age := now.Sub(info.ModTime())
		if age < -ttl || age >= ttl {
			_ = os.Remove(filepath.Join(dir, entry.Name()))
		} else {
			retained = append(retained, info)
		}
	}
	sort.Slice(retained, func(i, j int) bool { return retained[i].ModTime().After(retained[j].ModTime()) })
	var bytes int64
	for i, info := range retained {
		bytes += info.Size()
		if i >= maxPages || bytes > maxBytes {
			_ = os.Remove(filepath.Join(dir, info.Name()))
		}
	}
}
