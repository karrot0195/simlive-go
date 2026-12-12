package assetcheck

import (
	"context"
	"fmt"
	"path"
	"regexp"
	"strings"

	"simlive/internal/storage"
)

// CatFunc reads a remote object (rclone cat).
type CatFunc func(ctx context.Context, remotePath string) (string, error)

// ListFunc lists files in a remote directory (rclone lsjson).
type ListFunc func(ctx context.Context, remoteDir string) ([]storage.RemoteFile, error)

// DirFunc lists immediate subdirectories (rclone lsf --dirs-only).
type DirFunc func(ctx context.Context, remoteDir string) ([]string, error)

// Options tunes the consistency checks.
type Options struct {
	MinSize     int64
	MaxList     int
	AllowLegacy bool
}

// Checker verifies one stream's manifests and objects.
type Checker struct {
	Cat  CatFunc
	List ListFunc
	Dirs DirFunc
	Opts Options
}

var rungDirPattern = regexp.MustCompile(`^(L_\d+|\d{3,4}p?)$`)

type rung struct {
	dir      string
	manifest string
}

// CheckStream verifies every rendition of one bucket-inclusive stream_id.
func (c *Checker) CheckStream(ctx context.Context, streamID string) StreamReport {
	rep := StreamReport{StreamID: strings.TrimSuffix(strings.TrimSpace(streamID), "/")}
	id := rep.StreamID
	minSize := c.Opts.MinSize
	if minSize <= 0 {
		minSize = 1
	}
	maxList := c.Opts.MaxList
	if maxList <= 0 {
		maxList = 10
	}

	masterText, masterErr := c.Cat(ctx, joinRemote(id, "vod.m3u8"))

	var rungs []rung
	if IsMaster(masterText) {
		entries := ParseMaster(masterText)
		if len(entries) > 0 {
			rep.Master = &ManifestReport{Found: true}
			for _, e := range entries {
				dir, file := splitRungURI(e.URI)
				rungs = append(rungs, rung{dir: dir, manifest: file})
				rep.Master.Rungs = append(rep.Master.Rungs, dir)
			}
		} else {
			rep.Master = &ManifestReport{Found: false, Error: "master playlist has no variant streams"}
		}
	} else if media := ParseMedia(masterText); len(media.Segments) > 0 {
		// Legacy single-rung asset: the root vod.m3u8 is itself a media playlist.
		rep.Master = &ManifestReport{Found: true, Rungs: []string{"."}}
		rungs = append(rungs, rung{dir: ".", manifest: "vod.m3u8"})
	} else {
		rep.Master = &ManifestReport{Found: false}
		if masterErr != nil {
			rep.Master.Error = masterErr.Error()
		}
	}
	if len(rungs) == 0 {
		rungs = c.discoverRungs(ctx, id)
	}
	if len(rungs) == 0 {
		rep.Problems = append(rep.Problems, "no renditions found (no master vod.m3u8 and no rung directories)")
		rep.Verdict = "FAIL"
		return rep
	}

	playoutText, _ := c.Cat(ctx, joinRemote(id, "playout.m3u8"))
	playout := ParseMedia(playoutText)
	playoutFound := len(playout.Segments) > 0
	rep.Playout = &PlaylistReport{
		Found:      playoutFound,
		Segments:   len(playout.Segments),
		ExtInf:     playout.ExtInfCount,
		EndList:    playout.EndList,
		Duplicates: len(playout.Duplicates),
	}
	for _, s := range playout.Segments {
		if s.Duration <= 0 {
			rep.Playout.ZeroDuration++
		}
	}
	if !playoutFound {
		msg := "playout.m3u8 missing or empty (planner cannot schedule this asset)"
		if c.Opts.AllowLegacy {
			rep.Warnings = append(rep.Warnings, msg)
		} else {
			rep.Problems = append(rep.Problems, msg)
		}
	} else {
		if !playout.EndList {
			rep.Warnings = append(rep.Warnings, "playout.m3u8 has no #EXT-X-ENDLIST")
		}
		if rep.Playout.ZeroDuration > 0 {
			rep.Warnings = append(rep.Warnings, fmt.Sprintf("playout.m3u8: %d segment(s) have zero duration", rep.Playout.ZeroDuration))
		}
	}

	for _, r := range rungs {
		rr := c.checkRung(ctx, id, r, playout, playoutFound, minSize, maxList)
		rep.Rungs = append(rep.Rungs, rr)
		for _, p := range rr.Problems {
			rep.Problems = append(rep.Problems, fmt.Sprintf("%s: %s", r.dir, p))
		}
	}

	if len(rep.Problems) > 0 {
		rep.Verdict = "FAIL"
	} else {
		rep.Verdict = "PASS"
	}
	return rep
}

func (c *Checker) discoverRungs(ctx context.Context, id string) []rung {
	var rungs []rung
	dirs, _ := c.Dirs(ctx, id+"/")
	for _, d := range dirs {
		d = strings.TrimSuffix(strings.TrimSpace(d), "/")
		if !rungDirPattern.MatchString(d) {
			continue
		}
		file := "vod.m3u8"
		if text, _ := c.Cat(ctx, joinRemote(id, d, file)); strings.TrimSpace(text) == "" {
			file = "playlist.m3u8"
		}
		rungs = append(rungs, rung{dir: d, manifest: file})
	}
	if len(rungs) > 0 {
		return rungs
	}
	for _, d := range []string{"L_0", "L_1", "L_2"} {
		if text, _ := c.Cat(ctx, joinRemote(id, d, "vod.m3u8")); strings.TrimSpace(text) != "" {
			rungs = append(rungs, rung{dir: d, manifest: "vod.m3u8"})
		}
	}
	return rungs
}

func (c *Checker) checkRung(ctx context.Context, id string, r rung, playout MediaPlaylist, playoutFound bool, minSize int64, maxList int) RungReport {
	rr := RungReport{Dir: r.dir, Manifest: r.manifest}

	files, listErr := c.List(ctx, rungPath(id, r.dir))
	if listErr != nil {
		rr.Problems = append(rr.Problems, fmt.Sprintf("cannot list %s: %v", rungPath(id, r.dir), listErr))
		return rr
	}
	sizes := make(map[string]int64, len(files))
	for _, f := range files {
		if f.IsDir {
			continue
		}
		sizes[f.Name] = f.Size
	}

	manifestText, manifestErr := c.Cat(ctx, joinRemote(id, r.dir, r.manifest))
	if strings.TrimSpace(manifestText) == "" && r.manifest != "playlist.m3u8" {
		if alt, _ := c.Cat(ctx, joinRemote(id, r.dir, "playlist.m3u8")); strings.TrimSpace(alt) != "" {
			manifestText, rr.Manifest = alt, "playlist.m3u8"
		}
	}
	if strings.TrimSpace(manifestText) == "" && r.manifest != "vod.m3u8" {
		if alt, _ := c.Cat(ctx, joinRemote(id, r.dir, "vod.m3u8")); strings.TrimSpace(alt) != "" {
			manifestText, rr.Manifest = alt, "vod.m3u8"
		}
	}

	media := ParseMedia(manifestText)
	mediaFound := len(media.Segments) > 0
	switch {
	case !mediaFound && playoutFound:
		rr.Warnings = append(rr.Warnings, "rung manifest missing or empty; verified against playout.m3u8 only")
	case !mediaFound:
		msg := "rung manifest missing or empty"
		if manifestErr != nil {
			msg += ": " + manifestErr.Error()
		}
		rr.Problems = append(rr.Problems, msg)
	}
	if media.ExtInfCount > 0 && media.ExtInfCount != len(media.Segments) {
		rr.Problems = append(rr.Problems, fmt.Sprintf("manifest is malformed: %d EXTINF but %d .ts lines", media.ExtInfCount, len(media.Segments)))
	}
	if mediaFound && !media.EndList {
		rr.Warnings = append(rr.Warnings, "rung manifest has no #EXT-X-ENDLIST")
	}
	if len(media.Duplicates) > 0 {
		rr.Warnings = append(rr.Warnings, fmt.Sprintf("%d duplicate .ts line(s) in rung manifest", len(media.Duplicates)))
	}

	declared, declaredSet := unionNames(playout.Segments, media.Segments)
	rr.Declared = len(declared)
	if rr.Declared == 0 {
		rr.Problems = append(rr.Problems, "no declared .ts segments (empty manifest and playout.m3u8)")
		return rr
	}

	if playoutFound && mediaFound && len(playout.Segments) != len(media.Segments) {
		rr.Problems = append(rr.Problems, fmt.Sprintf("rung manifest declares %d segments but playout.m3u8 declares %d", len(media.Segments), len(playout.Segments)))
	}

	var missingList []string
	var zeroSize, smallSize int
	firstBad := ""
	for _, name := range declared {
		size, ok := sizes[name]
		switch {
		case !ok:
			missingList = append(missingList, name)
			if firstBad == "" {
				firstBad = name
			}
		case size == 0:
			zeroSize++
			if firstBad == "" {
				firstBad = name
			}
		case size < minSize:
			smallSize++
			if firstBad == "" {
				firstBad = name
			}
		default:
			rr.Present++
			rr.LastPresent = name
		}
	}
	rr.Missing = len(missingList)
	rr.ZeroSize = zeroSize
	rr.SmallSize = smallSize
	rr.FirstMissing = firstBad
	if len(missingList) > maxList {
		rr.MissingList = append(rr.MissingList, missingList[:maxList]...)
	} else {
		rr.MissingList = append(rr.MissingList, missingList...)
	}

	for _, name := range files {
		if name.IsDir || !strings.HasSuffix(name.Name, ".ts") {
			continue
		}
		if !declaredSet[name.Name] {
			rr.ExtraObjects++
		}
	}

	if len(missingList) > 0 {
		rr.Problems = append(rr.Problems, fmt.Sprintf("%d declared .ts object(s) missing (first %s)", len(missingList), missingList[0]))
	}
	if zeroSize > 0 {
		rr.Problems = append(rr.Problems, fmt.Sprintf("%d declared .ts object(s) have size 0", zeroSize))
	}
	if smallSize > 0 {
		rr.Problems = append(rr.Problems, fmt.Sprintf("%d declared .ts object(s) smaller than %d bytes", smallSize, minSize))
	}
	if rr.ExtraObjects > 0 {
		rr.Warnings = append(rr.Warnings, fmt.Sprintf("%d .ts object(s) present but not declared", rr.ExtraObjects))
	}
	return rr
}

func unionNames(a, b []Segment) ([]string, map[string]bool) {
	seen := map[string]bool{}
	var names []string
	for _, group := range [][]Segment{a, b} {
		for _, seg := range group {
			if seen[seg.Name] {
				continue
			}
			seen[seg.Name] = true
			names = append(names, seg.Name)
		}
	}
	return names, seen
}

func joinRemote(base string, elems ...string) string {
	parts := append([]string{base}, elems...)
	return path.Join(parts...)
}

func rungPath(id, dir string) string {
	if dir == "" || dir == "." {
		return id
	}
	return path.Join(id, dir)
}

func splitRungURI(uri string) (dir, file string) {
	uri = strings.TrimPrefix(strings.TrimSpace(uri), "./")
	if i := strings.LastIndex(uri, "/"); i >= 0 {
		dir, file = uri[:i], uri[i+1:]
		if dir == "" {
			dir = "."
		}
		return dir, file
	}
	return ".", uri
}
