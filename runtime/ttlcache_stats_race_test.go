package runtime

import (
	"sync"
	"testing"
	"time"
)

// TestTTLCache_StatsResetConcurrentNonNegative pins the stats/reset
// serialization: both snapshots are taken under the same mutex, so a
// concurrent ResetStats can never store a baseline newer than the snapshot
// used for the diff (which used to yield negative exported counters).
func TestTTLCache_StatsResetConcurrentNonNegative(t *testing.T) {
	c := newTTLCache[string](time.Minute, 0)
	for i := 0; i < 100; i++ {
		if _, err := c.getOrBuild("k", func() (string, error) { return "v", nil }); err != nil {
			t.Fatal(err)
		}
	}

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 200; j++ {
				s := c.stats()
				if s.Hits < 0 || s.Misses < 0 || s.Evictions < 0 || s.Expirations < 0 {
					t.Errorf("negative stats observed: %+v", s)
					return
				}
				c.resetStats()
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for j := 0; j < 200; j++ {
			_, _ = c.getOrBuild("k", func() (string, error) { return "v", nil })
		}
	}()
	wg.Wait()

	if s := c.stats(); s.Hits < 0 || s.Misses < 0 || s.Evictions < 0 || s.Expirations < 0 {
		t.Fatalf("final stats negative: %+v", s)
	}
}
