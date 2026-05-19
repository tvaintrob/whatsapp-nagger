package agent

import (
	"sync"
	"time"

	"github.com/lizozom/whatsapp-nagger/internal/db"
)

// turnCounts is the (participant, pending-task) pair attached to every
// analytics event. Computed in a single SQL roundtrip via
// TaskStore.GroupCountsForAnalytics and cached for a short TTL so a
// burst of messages from one group doesn't re-query on every turn.
type turnCounts struct {
	Participants int
	TasksPending int
}

// turnCountsCache is a tiny in-memory cache keyed by group_id. Goals:
//
//  1. Halve DB load by reusing the result during a back-and-forth burst
//     within the same group. Most chat exchanges are tighter than the
//     TTL window.
//  2. Bound cache size implicitly via the TTL — entries that go cold
//     fall out on next access (lazy eviction).
//
// Not a perfect cache, intentionally: counts can drift up to `ttl`
// behind the truth. Analytics tolerates that — funnel queries don't
// need exact-instantaneous counts, they need stable-enough buckets.
type turnCountsCache struct {
	mu      sync.Mutex
	ttl     time.Duration
	entries map[string]turnCountsEntry
	tasks   *db.TaskStore
}

type turnCountsEntry struct {
	c       turnCounts
	expires time.Time
}

func newTurnCountsCache(tasks *db.TaskStore, ttl time.Duration) *turnCountsCache {
	return &turnCountsCache{
		ttl:     ttl,
		entries: make(map[string]turnCountsEntry),
		tasks:   tasks,
	}
}

// fetch returns the counts for groupID, hitting the cache when fresh.
// Best-effort: a DB error returns zero counts and the caller continues
// (analytics is observability, not correctness).
func (c *turnCountsCache) fetch(groupID string) turnCounts {
	c.mu.Lock()
	if e, ok := c.entries[groupID]; ok && time.Now().Before(e.expires) {
		c.mu.Unlock()
		return e.c
	}
	c.mu.Unlock()

	var out turnCounts
	if c.tasks != nil {
		members, pending, err := c.tasks.GroupCountsForAnalytics(groupID)
		if err == nil {
			out.Participants = members
			out.TasksPending = pending
		}
	}

	c.mu.Lock()
	c.entries[groupID] = turnCountsEntry{c: out, expires: time.Now().Add(c.ttl)}
	c.mu.Unlock()
	return out
}
