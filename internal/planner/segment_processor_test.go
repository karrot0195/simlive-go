package planner

import (
	"testing"
	"time"

	"simlive/internal/models"
	"simlive/internal/utils"
)

func TestAdBreakForProgramme(t *testing.T) {
	if ctx := adBreakForProgramme(false, 1000, 1030); ctx != nil {
		t.Fatalf("content programme must not create an ad break, got %+v", ctx)
	}
	ctx := adBreakForProgramme(true, 1000, 1030)
	if ctx == nil {
		t.Fatal("ad programme must create an ad break")
	}
	if ctx.id != 1000 {
		t.Fatalf("break id = %d, want 1000 (stable from start)", ctx.id)
	}
	if ctx.start != 1000 || ctx.duration != 30 {
		t.Fatalf("break window = %.0f/%.0f, want 1000/30", ctx.start, ctx.duration)
	}
}

func TestApplyAdMarkerFirstAndLast(t *testing.T) {
	ctx := adBreakForProgramme(true, 1000, 1030)

	first := models.SegmentItem{}
	applyAdMarker(&first, ctx, true, false)
	if !first.IsAd || first.AdBreakID != 1000 || first.AdBreakStart != 1000 || first.AdBreakDuration != 30 {
		t.Fatalf("first ad segment markers wrong: %+v", first)
	}
	if first.AdType != "out" {
		t.Fatalf("first segment AdType = %q, want out", first.AdType)
	}
	if !hasSpliceType(first.SliceInserts, "out") {
		t.Fatal("first segment must carry an out splice insert")
	}

	last := models.SegmentItem{}
	applyAdMarker(&last, ctx, false, true)
	if last.AdType != "in" {
		t.Fatalf("last segment AdType = %q, want in", last.AdType)
	}
	if !hasSpliceType(last.SliceInserts, "in") {
		t.Fatal("last segment must carry an in splice insert")
	}
}

func TestApplyAdMarkerMiddleSegment(t *testing.T) {
	ctx := adBreakForProgramme(true, 1000, 1030)
	mid := models.SegmentItem{}
	applyAdMarker(&mid, ctx, false, false)
	if !mid.IsAd || mid.AdBreakID != 1000 {
		t.Fatalf("middle ad segment markers wrong: %+v", mid)
	}
	if mid.AdType != "" {
		t.Fatalf("middle segment AdType = %q, want empty", mid.AdType)
	}
}

func TestApplyAdMarkerNoBreakIsNoop(t *testing.T) {
	seg := models.SegmentItem{}
	applyAdMarker(&seg, nil, true, true)
	if seg.IsAd || seg.AdBreakID != 0 || seg.AdType != "" {
		t.Fatalf("nil ad break must not mark the segment: %+v", seg)
	}
}

func hasSpliceType(inserts []models.SpliceInsert, typ string) bool {
	for _, s := range inserts {
		if s.Type == typ {
			return true
		}
	}
	return false
}

func TestAnchorForItem(t *testing.T) {
	now := time.Date(2026, 12, 1, 14, 40, 0, 0, time.Local)
	epgStart := float64(time.Date(2026, 12, 1, 15, 55, 32, 0, time.Local).Unix())
	end := time.Date(2026, 12, 1, 17, 17, 5, 0, time.Local)
	tail := float64(time.Date(2026, 12, 1, 15, 25, 36, 0, time.Local).Unix())

	t.Run("previous item incomplete continues from tail (no dead-air jump)", func(t *testing.T) {
		if got := anchorForItem(epgStart, end, now, tail, true); got != tail {
			t.Fatalf("got %.0f, want tail %.0f", got, tail)
		}
	})

	t.Run("previous item complete keeps grid anchoring", func(t *testing.T) {
		if got := anchorForItem(epgStart, end, now, tail, false); got != epgStart {
			t.Fatalf("got %.0f, want epg start %.0f", got, epgStart)
		}
	})

	t.Run("incomplete item with stale tail re-anchors to live edge", func(t *testing.T) {
		// Fresh plan: past items are skipped without advancing the clock, so the
		// tail is 0 while prevIncomplete is already true. Keeping 0 would start
		// the clock at the epoch and drop every segment.
		buffer := float64(utils.GetPlannerSettings().WindowBufferSeconds)
		liveEdge := float64(now.Unix()) - buffer
		inProgress := time.Date(2026, 12, 1, 13, 0, 0, 0, time.Local)
		inProgressEnd := time.Date(2026, 12, 1, 16, 0, 0, 0, time.Local)
		if got := anchorForItem(float64(inProgress.Unix()), inProgressEnd, now, 0, true); got != liveEdge {
			t.Fatalf("got %.0f, want live edge %.0f (stale tail must not be kept)", got, liveEdge)
		}
	})
}

func TestItemWasIncomplete(t *testing.T) {
	end := 1796115332.0
	if itemWasIncomplete(end, end) {
		t.Fatal("item that filled its slot must be complete")
	}
	if itemWasIncomplete(end+4, end) {
		t.Fatal("item that overran its slot must be complete")
	}
	if !itemWasIncomplete(end-30, end) {
		t.Fatal("item that ended early must be incomplete")
	}
	if !itemWasIncomplete(0, end) {
		t.Fatal("untouched tail must be incomplete")
	}
	if !itemWasIncomplete(end, 0) {
		t.Fatal("missing slot end must be incomplete")
	}
}

func TestParseSegmentSpecsAndOldFormat(t *testing.T) {
	good := "#EXTM3U\n#EXTINF:4.003989\n#EXT-X-PTS-RANGE:133508-493867\nvod_000.ts\n#EXT-X-PTS-RANGE:493868-854227\nvod_001.ts\n"
	specs := parseSegmentSpecs(good)
	if len(specs) != 2 {
		t.Fatalf("specs = %d, want 2", len(specs))
	}
	if specs[0].duration <= 0 {
		t.Fatalf("duration must come from PTS-RANGE, got %f", specs[0].duration)
	}
	if reason := oldFormatReason(specs); reason != "" {
		t.Fatalf("good specs flagged as old format: %s", reason)
	}

	master := "#EXTM3U\n#EXT-X-STREAM-INF:BANDWIDTH=815104\nL_0/vod.m3u8\n"
	if specs := parseSegmentSpecs(master); len(specs) != 0 {
		t.Fatalf("master playlist specs = %d, want 0", len(specs))
	}
	if reason := oldFormatReason(parseSegmentSpecs(master)); reason == "" {
		t.Fatal("empty specs must be flagged as old format")
	}

	noPts := "#EXTM3U\n#EXTINF:7.52,\nvod_000.ts\n#EXTINF:4.16,\nvod_001.ts\n"
	if reason := oldFormatReason(parseSegmentSpecs(noPts)); reason == "" {
		t.Fatal("specs without PTS-RANGE durations must be flagged as old format")
	}
}

func TestAnchorTimelineStart(t *testing.T) {
	now := time.Date(2026, 11, 2, 16, 44, 0, 0, time.Local)
	buffer := float64(utils.GetPlannerSettings().WindowBufferSeconds)
	liveEdge := float64(now.Unix()) - buffer

	t.Run("fresh plan mid-programme starts at live edge", func(t *testing.T) {
		start := float64(time.Date(2026, 11, 2, 13, 39, 0, 0, time.Local).Unix())
		end := time.Date(2026, 11, 2, 18, 13, 0, 0, time.Local)
		if got := anchorTimelineStart(start, end, now, 0); got != liveEdge {
			t.Fatalf("got %.0f, want live edge %.0f", got, liveEdge)
		}
	})

	t.Run("future programme keeps its own start", func(t *testing.T) {
		start := float64(time.Date(2026, 11, 2, 18, 13, 0, 0, time.Local).Unix())
		end := time.Date(2026, 11, 2, 19, 39, 0, 0, time.Local)
		if got := anchorTimelineStart(start, end, now, 0); got != start {
			t.Fatalf("got %.0f, want programme start %.0f", got, start)
		}
	})

	t.Run("already planned tail is kept", func(t *testing.T) {
		start := float64(time.Date(2026, 11, 2, 13, 39, 0, 0, time.Local).Unix())
		end := time.Date(2026, 11, 2, 18, 13, 0, 0, time.Local)
		tail := liveEdge + 600
		if got := anchorTimelineStart(start, end, now, tail); got != tail {
			t.Fatalf("got %.0f, want existing tail %.0f", got, tail)
		}
	})

	t.Run("live edge past the item end does not apply", func(t *testing.T) {
		start := float64(time.Date(2026, 11, 2, 10, 0, 0, 0, time.Local).Unix())
		end := time.Date(2026, 11, 2, 11, 0, 0, 0, time.Local)
		if got := anchorTimelineStart(start, end, now, 0); got != start {
			t.Fatalf("got %.0f, want programme start %.0f", got, start)
		}
	})
}

// The XML EPG's stream_id carries the storage bucket (rclone
// remote:bucket/... form), so the storage base is the stream id itself.
func TestStreamStorageBaseUsesBucketInclusiveStreamID(t *testing.T) {
	const id = "partner-video-lib:partner-video-lib/vod/ch-1/prog-1"
	stream := models.PartnerProgrammeStream{StreamID: id}
	if got := streamStorageBase(stream); got != id {
		t.Fatalf("streamStorageBase = %q, want %q", got, id)
	}

	withPath := models.PartnerProgrammeStream{StreamID: id, StreamPath: "sub/dir"}
	if got := streamStorageBase(withPath); got != "sub/dir/"+id {
		t.Fatalf("streamStorageBase with StreamPath = %q, want %q", got, "sub/dir/"+id)
	}
}

func TestSegmentStoragePathFromBucketInclusiveStreamID(t *testing.T) {
	const id = "partner-video-lib:partner-video-lib/vod/ch-1/prog-1"
	want := id + "/{rendition}/seg_00001.ts"
	if got := segmentStoragePath(id, "seg_00001.ts"); got != want {
		t.Fatalf("segmentStoragePath = %q, want %q", got, want)
	}
}
