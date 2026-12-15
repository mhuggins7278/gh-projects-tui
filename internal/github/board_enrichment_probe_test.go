package github

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"sync/atomic"
	"testing"
)

// Probe only. The production reader continues retrieving the complete
// projection. Keep the enrichment batch bounded and preserve the base order.
func probeEnrichBoardItems(ctx context.Context, client *Client, items []Item, fields []Field) error {
	if len(items) == 0 || len(fields) == 0 {
		return nil
	}
	if len(items) > 100 {
		return fmt.Errorf("enrichment page exceeds 100 items")
	}
	ids := make([]string, len(items))
	for i, item := range items {
		ids[i] = item.ID
	}
	variables := map[string]interface{}{"ids": ids}
	definitions, selection, names := selectedItemFields(fields, true, variables)
	if len(names) == 0 {
		return nil
	}
	selection = "id " + strings.TrimPrefix(selection, "id "+selectedRowContent+" ")
	query := fmt.Sprintf("query BoardEnrichment($ids: [ID!]!%s) { nodes(ids: $ids) { ... on ProjectV2Item { %s } } }", definitions, selection)
	query += fieldValueFragment
	if strings.Contains(selection, "...LinkedPullRequests") {
		query += linkedPullRequestsFragment
	}
	var response struct{ Nodes []json.RawMessage }
	if err := client.graphql.DoWithContext(ctx, query, variables, &response); err != nil {
		return err
	}
	nodes := make(map[string]*rawItem, len(response.Nodes))
	for _, node := range response.Nodes {
		if string(node) == "null" {
			return fmt.Errorf("an item changed during enrichment")
		}
		item, err := decodeSelectedItem(node, names)
		if err != nil {
			return err
		}
		if item.ID == "" || nodes[item.ID] != nil {
			return fmt.Errorf("invalid enrichment item identity")
		}
		nodes[item.ID] = item
	}
	for _, id := range ids {
		if nodes[id] == nil {
			return fmt.Errorf("enrichment omitted a requested item")
		}
	}
	for i := range items {
		for _, value := range nodes[items[i].ID].FieldValues.Nodes {
			items[i].FieldValues = append(items[i].FieldValues, value.project())
		}
	}
	return nil
}

func TestBoardEnrichmentPreservesBaseOrder(t *testing.T) {
	client := newClient(reviewGraphQLFunc(func(_ context.Context, query string, variables map[string]interface{}, response interface{}) error {
		if !strings.Contains(query, "nodes(ids: $ids)") || len(variables["ids"].([]string)) != 2 {
			t.Fatal("expected one batched lookup")
		}
		return json.Unmarshal([]byte(`{"nodes":[{"id":"b","field0":null},{"id":"a","field0":{"__typename":"ProjectV2ItemFieldTextValue","text":"extra","field":{"id":"text","name":"Notes"}}}]}`), response)
	}), nil)
	items := []Item{{ID: "a"}, {ID: "b"}}
	err := probeEnrichBoardItems(t.Context(), client, items, []Field{{ID: "text", Name: "Notes", DataType: "TEXT"}})
	if err != nil || items[0].ID != "a" || items[1].ID != "b" || len(items[0].FieldValues) != 1 || items[0].FieldValues[0].Value != "extra" {
		t.Fatalf("unexpected enriched fixture: %#v, %v", items, err)
	}
}

func TestBoardEnrichment700RequestBudget(t *testing.T) {
	fields := make([]Field, 10)
	for i := range fields {
		name := fmt.Sprintf("field-%d", i)
		fields[i] = Field{ID: name, Name: name, DataType: "TEXT"}
	}
	run := func(enrich bool) ([]Item, int32, int32, int64) {
		var reads, extras atomic.Int32
		var bytes atomic.Int64
		client := boardProbeFixture(700, nil, &reads)
		base := client.graphql
		addFields := func(node map[string]interface{}, variables map[string]interface{}) {
			for i := 0; ; i++ {
				key := fmt.Sprintf("field%d", i)
				name, ok := variables[key].(string)
				if !ok {
					break
				}
				node[key] = map[string]interface{}{
					"__typename": "ProjectV2ItemFieldTextValue",
					"field":      map[string]string{"id": name, "name": name},
					"text":       fmt.Sprintf("%s/%s", node["id"], name),
				}
			}
		}
		client.graphql = reviewGraphQLFunc(func(ctx context.Context, query string, vars map[string]interface{}, result interface{}) error {
			var root map[string]interface{}
			if graphqlFingerprint(query) == "query BoardEnrichment" {
				extras.Add(1)
				ids := vars["ids"].([]string)
				nodes := make([]map[string]interface{}, 0, len(ids))
				for _, id := range ids {
					node := map[string]interface{}{"id": id}
					addFields(node, vars)
					nodes = append(nodes, node)
				}
				root = map[string]interface{}{"nodes": nodes}
			} else {
				if err := base.DoWithContext(ctx, query, vars, &root); err != nil {
					return err
				}
				connection := root["organization"].(map[string]interface{})["projectV2"].(map[string]interface{})["items"].(map[string]interface{})
				for _, value := range connection["nodes"].([]interface{}) {
					addFields(value.(map[string]interface{}), vars)
				}
			}
			data, err := json.Marshal(root)
			if err != nil {
				return err
			}
			bytes.Add(int64(len(data)))
			return json.Unmarshal(data, result)
		})
		initial := fields
		if enrich {
			initial = fields[:2]
		}
		reader := client.OpenBoardItems(t.Context(), Owner{Login: "example", Kind: OrganizationOwner}, 1, "is:open", initial)
		defer reader.Close()
		var items []Item
		for {
			batch, err := reader.Next()
			if err != nil {
				t.Fatal(err)
			}
			if enrich {
				start := 0
				if len(items) == 0 {
					start = min(24, len(batch.Items))
					if err := probeEnrichBoardItems(t.Context(), client, batch.Items[:start], fields[2:]); err != nil {
						t.Fatal(err)
					}
				}
				if err := probeEnrichBoardItems(t.Context(), client, batch.Items[start:], fields[2:]); err != nil {
					t.Fatal(err)
				}
			}
			items = append(items, batch.Items...)
			if !batch.HasNext {
				break
			}
		}
		for _, item := range items {
			sort.Slice(item.FieldValues, func(i, j int) bool { return item.FieldValues[i].FieldID < item.FieldValues[j].FieldID })
		}
		return items, reads.Load(), extras.Load(), bytes.Load()
	}
	complete, full, _, fullBytes := run(false)
	enriched, lean, lookups, enrichedBytes := run(true)
	if len(complete) != 700 || !reflect.DeepEqual(complete, enriched) || full != 8 || lean != 8 || lookups != 8 {
		t.Fatalf("complete parity or request budget failed: counts=%d/%d, reads=%d vs %d+%d", len(complete), len(enriched), full, lean, lookups)
	}
	t.Logf("full: %d reads, %d bytes. Lean plus enrichment: %d+%d reads, %d bytes. Ordered items and fields match.", full, fullBytes, lean, lookups, enrichedBytes)
}
