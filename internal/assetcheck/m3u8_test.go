package assetcheck

import (
	"testing"
)

func TestIsMaster(t *testing.T) {
	if !IsMaster("#EXTM3U\n#EXT-X-STREAM-INF:BANDWIDTH=1,RESOLUTION=640x360\nL_0/vod.m3u8\n") {
		t.Fatal("expected master playlist")
	}
	if IsMaster("#EXTM3U\n#EXTINF:4.0,\nvod_000.ts\n") {
		t.Fatal("media playlist must not be classified as master")
	}
}

func TestParseMasterBothLayouts(t *testing.T) {
	cases := []struct {
		name string
		body string
		want []string
	}{
		{
			name: "v2 rungs",
			body: "#EXTM3U\n#EXT-X-STREAM-INF:BANDWIDTH=800000,RESOLUTION=640x360\nL_0/vod.m3u8\n" +
				"#EXT-X-STREAM-INF:BANDWIDTH=2500000,RESOLUTION=1280x720\nL_1/vod.m3u8\n",
			want: []string{"L_0/vod.m3u8", "L_1/vod.m3u8"},
		},
		{
			name: "demo layout",
			body: "#EXTM3U\n#EXT-X-STREAM-INF:BANDWIDTH=800000,RESOLUTION=640x360\n360/playlist.m3u8\n" +
				"#EXT-X-STREAM-INF:BANDWIDTH=2500000,RESOLUTION=1280x720\n720/playlist.m3u8\n",
			want: []string{"360/playlist.m3u8", "720/playlist.m3u8"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			entries := ParseMaster(tc.body)
			if len(entries) != len(tc.want) {
				t.Fatalf("entries = %d, want %d", len(entries), len(tc.want))
			}
			for i, w := range tc.want {
				if entries[i].URI != w {
					t.Fatalf("entries[%d] = %q, want %q", i, entries[i].URI, w)
				}
			}
		})
	}
}

func TestParseMedia(t *testing.T) {
	body := "#EXTM3U\n#EXT-X-TARGETDURATION:4\n#EXT-X-MEDIA-SEQUENCE:0\n" +
		"#EXT-X-PTS-RANGE:0-360000\nvod_000.ts\n" +
		"#EXT-X-PTS-RANGE:360001-720000\nvod_001.ts\n" +
		"#EXTINF:3.5,\nvod_002.ts\n" +
		"#EXT-X-ENDLIST\n"
	p := ParseMedia(body)
	if len(p.Segments) != 3 {
		t.Fatalf("segments = %d, want 3", len(p.Segments))
	}
	if !p.EndList {
		t.Fatal("EndList should be true")
	}
	if p.Segments[0].Name != "vod_000.ts" || !p.Segments[0].HasPTS {
		t.Fatalf("seg[0] = %+v", p.Segments[0])
	}
	if got, want := p.Segments[0].Duration, 4.0; got != want {
		t.Fatalf("seg[0].Duration = %v, want %v", got, want)
	}
	if p.Segments[2].HasPTS {
		t.Fatalf("seg[2] should fall back to EXTINF: %+v", p.Segments[2])
	}
	if got, want := p.Segments[2].Duration, 3.5; got != want {
		t.Fatalf("seg[2].Duration = %v, want %v", got, want)
	}
	if p.ExtInfCount != 1 {
		t.Fatalf("ExtInfCount = %d, want 1", p.ExtInfCount)
	}
}

func TestParseMediaDuplicateAndZeroDuration(t *testing.T) {
	body := "#EXTM3U\n#EXTINF:0,\nvod_000.ts\nvod_000.ts\n#EXT-X-ENDLIST\n"
	p := ParseMedia(body)
	if len(p.Segments) != 2 {
		t.Fatalf("segments = %d, want 2", len(p.Segments))
	}
	if len(p.Duplicates) != 1 || p.Duplicates[0] != "vod_000.ts" {
		t.Fatalf("duplicates = %v", p.Duplicates)
	}
	if p.Segments[0].Duration != 0 {
		t.Fatalf("duration = %v, want 0", p.Segments[0].Duration)
	}
}
