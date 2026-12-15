package ui

import (
	"sync"

	"github.com/mhuggins7278/gh-projects-tui/internal/github"
)

// The cached slices are read-only. Cursor, viewport and loading animation
// changes reuse them. Writers that patch items or hierarchy in place bump
// projectionRevision before consulting the projection again.
type viewProjectionCache struct {
	mu   sync.Mutex
	key  viewProjectionKey
	data viewProjection
}

type viewProjectionKey struct {
	view                *github.View
	first               *github.Item
	count               int
	filter, savedFilter string
	removingChild       string
	layout              github.ViewLayout
	sort                *github.SortField
	sortCount           int
	group, vertical     *github.Field
	revision            uint64
	loading             bool
}

type viewProjection struct {
	items         []github.Item
	lanes         []boardLane
	rows          []tableTreeRow
	entries       []tableEntry
	tableRowsByID map[string]int
}

func firstElement[T any](values []T) *T {
	if len(values) == 0 {
		return nil
	}
	return &values[0]
}

func (m Model) viewProjection() viewProjection {
	if m.projectionCache == nil {
		return m.buildViewProjection()
	}
	key := viewProjectionKey{
		view: m.view, first: firstElement(m.items), count: len(m.items),
		filter: m.filter, revision: m.projectionRevision, loading: m.itemsLoading,
		removingChild: m.pendingProjectItemRemoval(),
	}
	if m.view != nil {
		key.savedFilter, key.layout = m.view.Filter, m.view.Layout
		key.sort, key.sortCount = firstElement(m.view.SortByFields), len(m.view.SortByFields)
		key.group, key.vertical = firstElement(m.view.GroupByFields), firstElement(m.view.VerticalGroupBy)
	}
	c := m.projectionCache
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.key != key {
		c.key, c.data = key, m.buildViewProjection()
	}
	return c.data
}

func (m Model) buildViewProjection() viewProjection {
	if !m.isTable() {
		items := m.filteredBoardItems()
		lanes := lanesForView(m.view, items)
		for i := range lanes {
			lanes[i].Loading = m.itemsLoading
		}
		return viewProjection{items: items, lanes: lanes}
	}

	groups := tableGroups(m.view, sortedItemsForView(m.view, m.items))
	var roots map[string]github.Item
	if len(m.tableSubIssues) > 0 {
		roots = make(map[string]github.Item, len(m.items))
		for _, item := range m.items {
			roots[item.ID] = item
		}
		for id, item := range m.optimisticChildren {
			roots[id] = item
		}
	}
	rows := m.buildTableTreeRows(groups, roots)
	groups = tableTreeGroups(groups, rows)
	items := make([]github.Item, len(rows))
	byID := make(map[string]int, len(rows))
	for index, row := range rows {
		items[index] = row.item
		if _, exists := byID[row.item.ID]; !exists {
			byID[row.item.ID] = index
		}
	}
	return viewProjection{rows: rows, lanes: groups, items: items, entries: tableEntries(groups), tableRowsByID: byID}
}
