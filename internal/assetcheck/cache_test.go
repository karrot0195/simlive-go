package assetcheck

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func testOpts() CacheOptions {
	return CacheOptions{MinSize: 1, MaxList: 10}
}

func TestStreamCacheMissOnEmpty(t *testing.T) {
	c := NewStreamCache(filepath.Join(t.TempDir(), "cache.json"), time.Hour)
	if _, ok := c.Get("abc", testOpts()); ok {
		t.Fatal("expected miss on an empty cache")
	}
	if c.Hits() != 0 {
		t.Fatalf("hits = %d, want 0", c.Hits())
	}
}

func TestStreamCacheRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cache.json")
	c := NewStreamCache(path, time.Hour)
	want := StreamReport{
		StreamID: "abc",
		Problems: []string{"declared .ts object(s) missing"},
		Verdict:  "FAIL",
		Rungs:    []RungReport{{Dir: "L_0", Declared: 10, Missing: 3}},
	}
	if err := c.Set("abc", testOpts(), want); err != nil {
		t.Fatalf("set: %v", err)
	}

	reloaded := NewStreamCache(path, time.Hour)
	if err := reloaded.Load(); err != nil {
		t.Fatalf("load: %v", err)
	}
	got, ok := reloaded.Get("abc", testOpts())
	if !ok {
		t.Fatal("expected a cache hit after reload")
	}
	if got.Verdict != want.Verdict || len(got.Problems) != len(want.Problems) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	if len(got.Rungs) != 1 || got.Rungs[0].Missing != 3 {
		t.Fatalf("rungs not preserved: %+v", got.Rungs)
	}
	if reloaded.Hits() != 1 {
		t.Fatalf("hits = %d, want 1", reloaded.Hits())
	}
}

func TestStreamCacheNormalizesStreamID(t *testing.T) {
	c := NewStreamCache(filepath.Join(t.TempDir(), "cache.json"), time.Hour)
	if err := c.Set("  espx-video-lib:v2/abc/ ", testOpts(), StreamReport{StreamID: "abc"}); err != nil {
		t.Fatalf("set: %v", err)
	}
	if _, ok := c.Get("espx-video-lib:v2/abc", testOpts()); !ok {
		t.Fatal("expected trailing slash and whitespace to normalize to the same key")
	}
	if c.Len() != 1 {
		t.Fatalf("len = %d, want 1", c.Len())
	}
}

func TestStreamCacheExpires(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cache.json")
	base := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)

	c := NewStreamCache(path, time.Hour)
	c.now = func() time.Time { return base }
	if err := c.Set("abc", testOpts(), StreamReport{StreamID: "abc"}); err != nil {
		t.Fatalf("set: %v", err)
	}

	fresh := NewStreamCache(path, time.Hour)
	fresh.now = func() time.Time { return base.Add(30 * time.Minute) }
	if err := fresh.Load(); err != nil {
		t.Fatalf("load: %v", err)
	}
	if _, ok := fresh.Get("abc", testOpts()); !ok {
		t.Fatal("expected a hit inside the TTL")
	}

	stale := NewStreamCache(path, time.Hour)
	stale.now = func() time.Time { return base.Add(2 * time.Hour) }
	if err := stale.Load(); err != nil {
		t.Fatalf("load: %v", err)
	}
	if _, ok := stale.Get("abc", testOpts()); ok {
		t.Fatal("expected a miss once the TTL elapsed")
	}
}

func TestStreamCachePrunesExpiredOnLoad(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cache.json")
	base := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)

	c := NewStreamCache(path, time.Hour)
	c.now = func() time.Time { return base }
	if err := c.Set("old", testOpts(), StreamReport{StreamID: "old"}); err != nil {
		t.Fatalf("set old: %v", err)
	}
	c.now = func() time.Time { return base.Add(3 * time.Hour) }
	if err := c.Set("new", testOpts(), StreamReport{StreamID: "new"}); err != nil {
		t.Fatalf("set new: %v", err)
	}

	reloaded := NewStreamCache(path, time.Hour)
	reloaded.now = func() time.Time { return base.Add(3 * time.Hour) }
	if err := reloaded.Load(); err != nil {
		t.Fatalf("load: %v", err)
	}
	if reloaded.Len() != 1 {
		t.Fatalf("len = %d after prune, want 1", reloaded.Len())
	}
	if _, ok := reloaded.Get("new", testOpts()); !ok {
		t.Fatal("expected the fresh entry to survive the prune")
	}
}

func TestStreamCacheOptionsMismatchIsMiss(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cache.json")
	c := NewStreamCache(path, time.Hour)
	base := CacheOptions{MinSize: 1, MaxList: 10, AllowLegacy: false}
	if err := c.Set("abc", base, StreamReport{StreamID: "abc"}); err != nil {
		t.Fatalf("set: %v", err)
	}

	cases := map[string]CacheOptions{
		"min_size":     {MinSize: 4096, MaxList: 10},
		"max_list":     {MinSize: 1, MaxList: 99},
		"allow_legacy": {MinSize: 1, MaxList: 10, AllowLegacy: true},
	}
	for name, opts := range cases {
		if _, ok := c.Get("abc", opts); ok {
			t.Errorf("%s: expected a miss when %s differs from the cached options", name, name)
		}
	}
	if _, ok := c.Get("abc", base); !ok {
		t.Fatal("expected a hit when options match exactly")
	}
}

func TestStreamCacheMissingFileIsNotAnError(t *testing.T) {
	c := NewStreamCache(filepath.Join(t.TempDir(), "absent.json"), time.Hour)
	if err := c.Load(); err != nil {
		t.Fatalf("load of a missing file: %v", err)
	}
	if c.Len() != 0 {
		t.Fatalf("len = %d, want 0", c.Len())
	}
}

func TestStreamCacheCorruptFileRecovers(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cache.json")
	if err := os.WriteFile(path, []byte("{definitely not json"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}

	c := NewStreamCache(path, time.Hour)
	if err := c.Load(); err == nil {
		t.Fatal("expected an error for a corrupt cache file")
	}
	if c.Len() != 0 {
		t.Fatalf("len = %d after a corrupt load, want 0", c.Len())
	}

	// The run must keep working: a miss, then a successful store.
	if _, ok := c.Get("abc", testOpts()); ok {
		t.Fatal("expected a miss after a corrupt load")
	}
	if err := c.Set("abc", testOpts(), StreamReport{StreamID: "abc"}); err != nil {
		t.Fatalf("set after corrupt load: %v", err)
	}
	if c.Len() != 1 {
		t.Fatalf("len = %d, want 1", c.Len())
	}
}

func TestStreamCacheSurvivesConcurrentAccess(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cache.json")
	c := NewStreamCache(path, time.Hour)

	var wg sync.WaitGroup
	for i := 0; i < 40; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			id := "stream-" + string(rune('a'+i%26)) + string(rune('0'+i/26))
			if err := c.Set(id, testOpts(), StreamReport{StreamID: id}); err != nil {
				t.Errorf("set %s: %v", id, err)
				return
			}
			c.Get(id, testOpts())
		}(i)
	}
	wg.Wait()

	if c.Len() != 40 {
		t.Fatalf("len = %d, want 40", c.Len())
	}
	if c.Hits() != 40 {
		t.Fatalf("hits = %d, want 40", c.Hits())
	}
}

func TestStreamCacheWritesReadableJSON(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cache.json")
	c := NewStreamCache(path, time.Hour)
	if err := c.Set("abc", testOpts(), StreamReport{StreamID: "abc", Verdict: "PASS"}); err != nil {
		t.Fatalf("set: %v", err)
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if !strings.Contains(string(raw), `"stream_id"`) {
		t.Fatalf("cache file is not the expected JSON: %s", raw)
	}
	if strings.Contains(string(raw), "checked_at\":\"0001-01-01") {
		t.Fatal("checked_at was not populated")
	}
}
