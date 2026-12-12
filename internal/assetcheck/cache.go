package assetcheck

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// CacheOptions captures the checker settings a cached result depends on. A
// result is only reused when these match, because MinSize and AllowLegacy
// change which problems are reported and therefore the verdict.
type CacheOptions struct {
	MinSize     int64 `json:"min_size"`
	MaxList     int   `json:"max_list"`
	AllowLegacy bool  `json:"allow_legacy"`
}

// CacheEntry is one checked stream plus when and how it was checked.
type CacheEntry struct {
	CheckedAt time.Time    `json:"checked_at"`
	Options   CacheOptions `json:"options"`
	Report    StreamReport `json:"report"`
}

type cacheFile struct {
	Entries map[string]CacheEntry `json:"entries"`
}

// StreamCache remembers checked stream_ids across runs so a re-run, a second
// channel sharing the same asset, or a crashed invocation does not redo work.
type StreamCache struct {
	mu      sync.Mutex
	path    string
	ttl     time.Duration
	entries map[string]CacheEntry
	hits    int
	now     func() time.Time
}

// NewStreamCache builds a cache persisted at path. A non-positive ttl makes
// entries never expire.
func NewStreamCache(path string, ttl time.Duration) *StreamCache {
	return &StreamCache{
		path:    path,
		ttl:     ttl,
		entries: map[string]CacheEntry{},
		now:     time.Now,
	}
}

// Load reads the cache file. A missing file is an empty cache; a corrupt file
// returns an error and leaves the cache empty so the run can continue.
func (c *StreamCache) Load() error {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.entries = map[string]CacheEntry{}
	c.hits = 0

	raw, err := os.ReadFile(c.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}

	var file cacheFile
	if err := json.Unmarshal(raw, &file); err != nil {
		return err
	}

	now := c.now()
	for id, entry := range file.Entries {
		if c.ttl > 0 && now.Sub(entry.CheckedAt) > c.ttl {
			continue
		}
		c.entries[normalizeStreamID(id)] = entry
	}
	return nil
}

// Get returns a previously stored report when the stream was checked with the
// same options and the entry has not expired.
func (c *StreamCache) Get(streamID string, opts CacheOptions) (StreamReport, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	entry, ok := c.entries[normalizeStreamID(streamID)]
	if !ok {
		return StreamReport{}, false
	}
	if c.ttl > 0 && c.now().Sub(entry.CheckedAt) > c.ttl {
		return StreamReport{}, false
	}
	if entry.Options != opts {
		return StreamReport{}, false
	}
	c.hits++
	return entry.Report, true
}

// Set stores a report and persists the cache immediately, so an interrupted
// run keeps every stream it already finished.
func (c *StreamCache) Set(streamID string, opts CacheOptions, rep StreamReport) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	id := normalizeStreamID(streamID)
	rep.StreamID = id
	c.entries[id] = CacheEntry{
		CheckedAt: c.now(),
		Options:   opts,
		Report:    rep,
	}
	return c.saveLocked()
}

// Len returns the number of live entries.
func (c *StreamCache) Len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.entries)
}

// Hits returns how many lookups were served from the cache.
func (c *StreamCache) Hits() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.hits
}

// Path returns the file this cache persists to.
func (c *StreamCache) Path() string {
	return c.path
}

func (c *StreamCache) saveLocked() error {
	if c.path == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(c.path), 0o755); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(cacheFile{Entries: c.entries}, "", "  ")
	if err != nil {
		return err
	}

	// Write to a sibling temp file then rename, so a crash mid-write can never
	// truncate a cache that already holds finished streams.
	tmp, err := os.CreateTemp(filepath.Dir(c.path), filepath.Base(c.path)+".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(raw); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, c.path); err != nil {
		os.Remove(tmpName)
		return err
	}
	return nil
}

// normalizeStreamID applies the same trimming CheckStream does, so a stored
// key and a later lookup always agree.
func normalizeStreamID(id string) string {
	return strings.TrimSuffix(strings.TrimSpace(id), "/")
}
