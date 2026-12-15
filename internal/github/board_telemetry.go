package github

import (
	"context"
	"sync"
	"time"
)

type BoardReadStats struct {
	Requests, CacheHits, SharedReads, Restarts int
	ResponseBytes                              int64
	QueueWait, SlowestRequest                  time.Duration
	RestartReason                              string
}

type boardReadTelemetryKey struct{}

type BoardReadTelemetry struct {
	mu    sync.Mutex
	stats BoardReadStats
}

// WithBoardReadTelemetry instruments only operations carrying this context.
func WithBoardReadTelemetry(ctx context.Context) (context.Context, *BoardReadTelemetry) {
	telemetry := &BoardReadTelemetry{}
	return context.WithValue(ctx, boardReadTelemetryKey{}, telemetry), telemetry
}

func (t *BoardReadTelemetry) Snapshot() BoardReadStats {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.stats
}

func recordBoardRead(ctx context.Context, record func(*BoardReadStats)) {
	if telemetry, ok := ctx.Value(boardReadTelemetryKey{}).(*BoardReadTelemetry); ok {
		telemetry.mu.Lock()
		defer telemetry.mu.Unlock()
		record(&telemetry.stats)
	}
}
