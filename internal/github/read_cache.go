package github

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"
)

type readCategory uint8

const (
	uncachedRead readCategory = 0
	itemPages    readCategory = 1 << iota
	viewMetadata
	fieldDefinitions
	allCachedReads = itemPages | viewMetadata | fieldDefinitions
)

type readKey struct {
	category readCategory
	request  string
}

type cachedRead struct {
	data []byte
	at   time.Time
}
type readFlight struct {
	done        chan struct{}
	data        []byte
	err         error
	invalidated chan struct{}
}
type readCache struct {
	base    graphQLClient
	mu      sync.Mutex
	entries map[readKey]cachedRead
	flights map[readKey]*readFlight
	lastHit time.Time
}

func newReadCache(base graphQLClient) *readCache {
	return &readCache{base: base, entries: map[readKey]cachedRead{}, flights: map[readKey]*readFlight{}}
}

func (c *Client) InvalidateReads() {
	c.definitions.Clear()
	if c.reads != nil {
		c.reads.invalidate()
	}
}

func (c *Client) CachedReadAt() time.Time {
	if c.reads == nil {
		return time.Time{}
	}
	c.reads.mu.Lock()
	defer c.reads.mu.Unlock()
	return c.reads.lastHit
}

func (c *readCache) invalidate() {
	c.invalidateCategories(allCachedReads)
}

func (c *readCache) invalidateCategories(categories readCategory) {
	if categories == 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for key := range c.entries {
		if key.category&categories != 0 {
			delete(c.entries, key)
		}
	}
	for key, flight := range c.flights {
		if key.category&categories != 0 {
			delete(c.flights, key)
			close(flight.invalidated)
		}
	}
	c.lastHit = time.Time{}
}

func mutationReadCategories(operation string) readCategory {
	switch operation {
	case "mutation AddIssueComment":
		// Discussion and detail bodies bypass this cache.
		return 0
	case "mutation UpdateProjectItemFieldValue", "mutation ClearProjectItemFieldValue", "mutation UpdateProjectItemPosition",
		"mutation ArchiveProjectItem", "mutation RemoveProjectItem", "mutation CloseIssue", "mutation ReopenIssue",
		"mutation IssueMetadataChange", "mutation SetIssueField":
		// Cached page keys use owner and project number while mutations use
		// node IDs. An issue can also belong to more than one project.
		return itemPages
	case "mutation SaveViewFilter":
		// The saved filter is part of each page key.
		return viewMetadata
	default:
		return allCachedReads
	}
}

func queryReadCategory(operation string) readCategory {
	switch operation {
	case "query SelectedProjectItems":
		return itemPages
	case "query ProjectFieldDefinitions":
		return fieldDefinitions
	case "query UserProjectView", "query OrganizationProjectView", "query UserProjectViews", "query OrganizationProjectViews":
		return viewMetadata
	default:
		return uncachedRead
	}
}

func (c *readCache) DoWithContext(ctx context.Context, query string, variables map[string]interface{}, response interface{}) error {
	operation := graphqlFingerprint(query)
	if strings.HasPrefix(strings.TrimSpace(query), "mutation") {
		categories := mutationReadCategories(operation)
		c.invalidateCategories(categories)
		defer c.invalidateCategories(categories)
		return c.base.DoWithContext(ctx, query, variables, response)
	}
	category := queryReadCategory(operation)
	if category == uncachedRead {
		return c.base.DoWithContext(ctx, query, variables, response)
	}
	encoded, err := json.Marshal(variables)
	if err != nil {
		return err
	}
	key := readKey{category: category, request: query + string(encoded)}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		c.mu.Lock()
		if entry, ok := c.entries[key]; ok && time.Since(entry.at) < 30*time.Second {
			c.lastHit = entry.at
			c.mu.Unlock()
			if category == itemPages {
				recordBoardRead(ctx, func(stats *BoardReadStats) { stats.CacheHits++ })
			}
			return json.Unmarshal(entry.data, response)
		}
		if flight, ok := c.flights[key]; ok {
			c.mu.Unlock()
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-flight.invalidated:
				continue
			case <-flight.done:
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			// Completion and invalidation can both be ready when the
			// waiting reader resumes.
			select {
			case <-flight.invalidated:
				continue
			default:
			}
			if flight.err != nil {
				// A joined caller owns a different cancellation lifetime. It may
				// become the next leader after the cancelled flight is removed.
				if ctx.Err() == nil && (errors.Is(flight.err, context.Canceled) || errors.Is(flight.err, context.DeadlineExceeded)) {
					continue
				}
				return flight.err
			}
			if category == itemPages {
				recordBoardRead(ctx, func(stats *BoardReadStats) { stats.SharedReads++ })
			}
			return json.Unmarshal(flight.data, response)
		}
		flight := &readFlight{done: make(chan struct{}), invalidated: make(chan struct{})}
		c.flights[key] = flight
		c.mu.Unlock()
		err = c.base.DoWithContext(ctx, query, variables, response)
		var data []byte
		if err == nil {
			data, err = json.Marshal(response)
		}
		c.mu.Lock()
		flight.data, flight.err = data, err
		if c.flights[key] == flight {
			delete(c.flights, key)
			if err == nil {
				if len(c.entries) >= 128 {
					c.entries = map[readKey]cachedRead{}
				}
				c.entries[key] = cachedRead{data: data, at: time.Now()}
			}
		}
		close(flight.done)
		c.mu.Unlock()
		return err
	}
}
