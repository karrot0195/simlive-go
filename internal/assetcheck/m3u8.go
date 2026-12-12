package assetcheck

import (
	"strconv"
	"strings"
)

const ptsTicks = 90000.0

// MasterEntry is one variant advertised by a master playlist.
type MasterEntry struct {
	URI        string
	Bandwidth  string
	Resolution string
}

// IsMaster reports whether text is an HLS master playlist (variant stream
// declarations) rather than a media playlist.
func IsMaster(text string) bool {
	return strings.Contains(text, "#EXT-X-STREAM-INF")
}

// ParseMaster extracts the variant URIs from a master playlist.
func ParseMaster(text string) []MasterEntry {
	var entries []MasterEntry
	var pending *MasterEntry
	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimSpace(strings.TrimSuffix(raw, "\r"))
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "#EXT-X-STREAM-INF:") {
			e := MasterEntry{}
			for _, attr := range strings.Split(strings.TrimPrefix(line, "#EXT-X-STREAM-INF:"), ",") {
				kv := strings.SplitN(attr, "=", 2)
				if len(kv) != 2 {
					continue
				}
				switch strings.TrimSpace(kv[0]) {
				case "BANDWIDTH":
					e.Bandwidth = kv[1]
				case "RESOLUTION":
					e.Resolution = kv[1]
				}
			}
			pending = &e
			continue
		}
		if strings.HasPrefix(line, "#") {
			continue
		}
		if pending != nil {
			pending.URI = line
			entries = append(entries, *pending)
			pending = nil
		}
	}
	return entries
}

// Segment is one .ts entry parsed from a media playlist.
type Segment struct {
	Name     string
	Duration float64
	PTSStart int64
	PTSEnd   int64
	HasPTS   bool
}

// MediaPlaylist is a parsed media playlist.
type MediaPlaylist struct {
	Segments    []Segment
	ExtInfCount int
	EndList     bool
	Duplicates  []string
}

// ParseMedia extracts .ts segments, durations, and ENDLIST from a media
// playlist. Duration comes from #EXT-X-PTS-RANGE when present (the unit the
// planner schedules on), otherwise from #EXTINF.
func ParseMedia(text string) MediaPlaylist {
	var p MediaPlaylist
	var pendingDuration float64
	var pendingHasDuration bool
	var ptsStart, ptsEnd int64
	var hasPTS bool
	seen := map[string]bool{}

	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimSpace(strings.TrimSuffix(raw, "\r"))
		switch {
		case line == "":
			continue
		case strings.HasPrefix(line, "#EXTINF:"):
			p.ExtInfCount++
			value := strings.TrimPrefix(line, "#EXTINF:")
			if i := strings.Index(value, ","); i >= 0 {
				value = value[:i]
			}
			if f, err := strconv.ParseFloat(strings.TrimSpace(value), 64); err == nil {
				pendingDuration = f
				pendingHasDuration = true
			}
		case strings.HasPrefix(line, "#EXT-X-PTS-RANGE:"):
			parts := strings.Split(strings.TrimPrefix(line, "#EXT-X-PTS-RANGE:"), "-")
			if len(parts) == 2 {
				a, errA := strconv.ParseInt(strings.TrimSpace(parts[0]), 10, 64)
				b, errB := strconv.ParseInt(strings.TrimSpace(parts[1]), 10, 64)
				if errA == nil && errB == nil {
					ptsStart, ptsEnd, hasPTS = a, b, true
				}
			}
		case line == "#EXT-X-ENDLIST":
			p.EndList = true
		case strings.HasPrefix(line, "#"):
			continue
		case strings.HasSuffix(line, ".ts"):
			seg := Segment{Name: line, PTSStart: ptsStart, PTSEnd: ptsEnd, HasPTS: hasPTS}
			if hasPTS {
				seg.Duration = float64(ptsEnd-ptsStart) / ptsTicks
			} else if pendingHasDuration {
				seg.Duration = pendingDuration
			}
			if seen[line] {
				p.Duplicates = append(p.Duplicates, line)
			}
			seen[line] = true
			p.Segments = append(p.Segments, seg)
			pendingDuration, pendingHasDuration = 0, false
			ptsStart, ptsEnd, hasPTS = 0, 0, false
		}
	}
	return p
}
