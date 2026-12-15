package github

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestBoardTelemetrySeparatesHTTPAndCachedReads(t *testing.T) {
	ctx, telemetry := WithBoardReadTelemetry(t.Context())
	scheduler := newRequestScheduler(roundTripFunc(func(req *http.Request) (*http.Response, error) {
		_ = req.Body.Close()
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("{}"))}, nil
	}))
	for _, operation := range []string{"SelectedProjectItems", "ItemDetail", "FreshProjectItems"} {
		body := strings.NewReader(`{"query":"query ` + operation + ` { viewer { login } }"}`)
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://fixture.invalid/graphql", body)
		if err != nil {
			t.Fatal(err)
		}
		response, err := scheduler.RoundTrip(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = response.Body.Close()
	}
	cache := newReadCache(reviewGraphQLFunc(func(_ctx context.Context, _ string, _ map[string]interface{}, result interface{}) error {
		*result.(*map[string]interface{}) = map[string]interface{}{"ok": true}
		return nil
	}))
	for range 2 {
		var result map[string]interface{}
		if err := cache.DoWithContext(ctx, "query SelectedProjectItems($x: String) { viewer { login } }", nil, &result); err != nil {
			t.Fatal(err)
		}
	}
	if stats := telemetry.Snapshot(); stats.Requests != 2 || stats.ResponseBytes != 4 || stats.CacheHits != 1 {
		t.Fatalf("unexpected per-board counters: %+v", stats)
	}
}
