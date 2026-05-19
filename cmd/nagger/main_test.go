package main

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// TestGroupMutexes_SerializesSameGroup verifies that two goroutines
// trying to lock the same group block each other. We measure
// concurrency-1 by tracking the peak in-flight count seen during
// overlapping critical sections.
func TestGroupMutexes_SerializesSameGroup(t *testing.T) {
	g := &groupMutexes{m: make(map[string]*sync.Mutex)}
	var inflight, peak int32

	work := func() {
		mu := g.lock("same-group")
		mu.Lock()
		defer mu.Unlock()
		cur := atomic.AddInt32(&inflight, 1)
		if cur > atomic.LoadInt32(&peak) {
			atomic.StoreInt32(&peak, cur)
		}
		time.Sleep(20 * time.Millisecond)
		atomic.AddInt32(&inflight, -1)
	}

	var wg sync.WaitGroup
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			work()
		}()
	}
	wg.Wait()

	if got := atomic.LoadInt32(&peak); got != 1 {
		t.Errorf("same-group peak concurrency: got %d, want 1", got)
	}
}

// TestGroupMutexes_AllowsParallelDifferentGroups verifies that two
// goroutines acquiring locks for different groups can hold them
// simultaneously — that's the whole point of per-group locking.
func TestGroupMutexes_AllowsParallelDifferentGroups(t *testing.T) {
	g := &groupMutexes{m: make(map[string]*sync.Mutex)}
	var inflight, peak int32

	work := func(groupID string) {
		mu := g.lock(groupID)
		mu.Lock()
		defer mu.Unlock()
		cur := atomic.AddInt32(&inflight, 1)
		if cur > atomic.LoadInt32(&peak) {
			atomic.StoreInt32(&peak, cur)
		}
		time.Sleep(20 * time.Millisecond)
		atomic.AddInt32(&inflight, -1)
	}

	var wg sync.WaitGroup
	for i := 0; i < 5; i++ {
		wg.Add(1)
		groupID := "group-" + string(rune('a'+i))
		go func() {
			defer wg.Done()
			work(groupID)
		}()
	}
	wg.Wait()

	if got := atomic.LoadInt32(&peak); got < 2 {
		t.Errorf("different-group peak concurrency: got %d, want >=2 (ideally 5)", got)
	}
}

// TestGroupMutexes_ReusesEntry verifies that two calls for the same
// group return the SAME mutex pointer — otherwise the serialization
// property doesn't hold across calls.
func TestGroupMutexes_ReusesEntry(t *testing.T) {
	g := &groupMutexes{m: make(map[string]*sync.Mutex)}
	a := g.lock("x")
	b := g.lock("x")
	if a != b {
		t.Errorf("same group should return same mutex pointer: %p vs %p", a, b)
	}
	c := g.lock("y")
	if a == c {
		t.Errorf("different groups should return different mutexes")
	}
}
