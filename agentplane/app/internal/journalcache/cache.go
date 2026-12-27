// Package journalcache keeps slow, independent storage measurements off the HTTP path.
package journalcache

import (
	"context"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	apppb "github.com/agentydragon/ducktape/agentplane/app/api/appservicepb"
	pb "github.com/agentydragon/ducktape/agentplane/journal/stats/journalstatspb"
)

type Cache struct {
	mu               sync.Mutex
	changed          chan struct{}
	sampler, history atomic.Pointer[pb.JournalStats]
}

func Start(ctx context.Context, sampler, history pb.JournalStatsServiceClient) *Cache {
	c := new(Cache)
	if sampler != nil {
		go c.collect(ctx, "sampler", sampler, &c.sampler)
	}
	if history != nil {
		go c.collect(ctx, "history", history, &c.history)
	}
	return c
}

func (c *Cache) collect(ctx context.Context, name string, client pb.JournalStatsServiceClient, dest *atomic.Pointer[pb.JournalStats]) {
	ticker := time.NewTicker(5 * time.Minute)
	defer ticker.Stop()
	for {
		call, cancel := context.WithTimeout(ctx, 30*time.Second)
		sample, err := client.Measure(call, &pb.MeasureRequest{})
		cancel()
		if err == nil {
			c.mu.Lock()
			dest.Store(sample.GetStats())
			if c.changed != nil {
				close(c.changed)
				c.changed = nil
			}
			c.mu.Unlock()
		} else if ctx.Err() == nil {
			slog.WarnContext(ctx, "refresh journal stats", "store", name, "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// Snapshot returns immutable last-known values; a failed refresh does not replace them.
func (c *Cache) Snapshot() *apppb.WatchJournalStatsResponse {
	return &apppb.WatchJournalStatsResponse{Sampler: c.sampler.Load(), History: c.history.Load()}
}

// Changes closes after either measurement is replaced. Subscribe before Snapshot.
func (c *Cache) Changes() <-chan struct{} {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.changed == nil {
		c.changed = make(chan struct{})
	}
	return c.changed
}
