package assetcheck

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"simlive/internal/storage"
)

const testStreamID = "espx-video-lib:espx-video-lib/v2/asset"

type fakeRemote struct {
	cat  map[string]string
	list map[string][]storage.RemoteFile
	dirs map[string][]string
}

func (f *fakeRemote) Cat(_ context.Context, p string) (string, error) {
	return f.cat[p], nil
}

func (f *fakeRemote) List(_ context.Context, dir string) ([]storage.RemoteFile, error) {
	files, ok := f.list[dir]
	if !ok {
		return nil, fmt.Errorf("no such directory: %s", dir)
	}
	return files, nil
}

func (f *fakeRemote) Dirs(_ context.Context, dir string) ([]string, error) {
	return f.dirs[dir], nil
}

func mediaPlaylist(names ...string) string {
	var b strings.Builder
	b.WriteString("#EXTM3U\n")
	for i, n := range names {
		fmt.Fprintf(&b, "#EXT-X-PTS-RANGE:%d-%d\n%s\n", i*360000, (i+1)*360000, n)
	}
	b.WriteString("#EXT-X-ENDLIST\n")
	return b.String()
}

func tsFiles(names ...string) []storage.RemoteFile {
	out := make([]storage.RemoteFile, 0, len(names))
	for _, n := range names {
		out = append(out, storage.RemoteFile{Name: n, Path: n, Size: 514368})
	}
	return out
}

func healthyRemote(names ...string) *fakeRemote {
	master := "#EXTM3U\n#EXT-X-STREAM-INF:BANDWIDTH=800000,RESOLUTION=640x360\nL_0/vod.m3u8\n" +
		"#EXT-X-STREAM-INF:BANDWIDTH=2500000,RESOLUTION=1280x720\nL_1/vod.m3u8\n"
	media := mediaPlaylist(names...)
	f := &fakeRemote{
		cat: map[string]string{
			testStreamID + "/vod.m3u8":     master,
			testStreamID + "/playout.m3u8": media,
			testStreamID + "/L_0/vod.m3u8": media,
			testStreamID + "/L_1/vod.m3u8": media,
		},
		list: map[string][]storage.RemoteFile{
			testStreamID + "/L_0": tsFiles(names...),
			testStreamID + "/L_1": tsFiles(names...),
		},
		dirs: map[string][]string{},
	}
	return f
}

func newChecker(f *fakeRemote) *Checker {
	return &Checker{
		Cat:  f.Cat,
		List: f.List,
		Dirs: f.Dirs,
		Opts: Options{MinSize: 1, MaxList: 10},
	}
}

func TestCheckStreamHealthy(t *testing.T) {
	f := healthyRemote("vod_000.ts", "vod_001.ts", "vod_002.ts")
	rep := newChecker(f).CheckStream(context.Background(), testStreamID)

	if rep.Verdict != "PASS" {
		t.Fatalf("verdict = %s, problems=%v", rep.Verdict, rep.Problems)
	}
	if len(rep.Rungs) != 2 {
		t.Fatalf("rungs = %d, want 2", len(rep.Rungs))
	}
	for _, r := range rep.Rungs {
		if r.Declared != 3 || r.Present != 3 || r.Missing != 0 || r.ZeroSize != 0 {
			t.Fatalf("rung %s = %+v", r.Dir, r)
		}
	}
}

func TestCheckStreamTruncated(t *testing.T) {
	f := healthyRemote("vod_000.ts", "vod_001.ts", "vod_002.ts", "vod_003.ts", "vod_004.ts")
	// L_0 only holds the first three objects.
	f.list[testStreamID+"/L_0"] = tsFiles("vod_000.ts", "vod_001.ts", "vod_002.ts")

	rep := newChecker(f).CheckStream(context.Background(), testStreamID)
	if rep.Verdict != "FAIL" {
		t.Fatalf("verdict = %s, want FAIL", rep.Verdict)
	}
	var l0 *RungReport
	for i := range rep.Rungs {
		if rep.Rungs[i].Dir == "L_0" {
			l0 = &rep.Rungs[i]
		}
	}
	if l0 == nil {
		t.Fatal("missing L_0 report")
	}
	if l0.Declared != 5 || l0.Present != 3 || l0.Missing != 2 {
		t.Fatalf("L_0 = %+v", l0)
	}
	if l0.FirstMissing != "vod_003.ts" {
		t.Fatalf("FirstMissing = %q", l0.FirstMissing)
	}
	if l0.LastPresent != "vod_002.ts" {
		t.Fatalf("LastPresent = %q", l0.LastPresent)
	}
}

func TestCheckStreamZeroSize(t *testing.T) {
	f := healthyRemote("vod_000.ts", "vod_001.ts")
	f.list[testStreamID+"/L_1"] = []storage.RemoteFile{
		{Name: "vod_000.ts", Size: 514368},
		{Name: "vod_001.ts", Size: 0},
	}

	rep := newChecker(f).CheckStream(context.Background(), testStreamID)
	if rep.Verdict != "FAIL" {
		t.Fatalf("verdict = %s, want FAIL", rep.Verdict)
	}
	for _, r := range rep.Rungs {
		if r.Dir == "L_1" && r.ZeroSize != 1 {
			t.Fatalf("L_1 ZeroSize = %d, want 1", r.ZeroSize)
		}
	}
}

func TestCheckStreamPlayoutCountMismatch(t *testing.T) {
	f := healthyRemote("vod_000.ts", "vod_001.ts", "vod_002.ts")
	// playout declares 5, rung manifests declare 3.
	f.cat[testStreamID+"/playout.m3u8"] = mediaPlaylist(
		"vod_000.ts", "vod_001.ts", "vod_002.ts", "vod_003.ts", "vod_004.ts",
	)

	rep := newChecker(f).CheckStream(context.Background(), testStreamID)
	if rep.Verdict != "FAIL" {
		t.Fatalf("verdict = %s, want FAIL", rep.Verdict)
	}
	if !contains(rep.Problems, "declares") {
		t.Fatalf("expected a manifest-count problem, got %v", rep.Problems)
	}
}

func TestCheckStreamDiscoveryFallback(t *testing.T) {
	f := healthyRemote("vod_000.ts")
	delete(f.cat, testStreamID+"/vod.m3u8")
	f.dirs[testStreamID+"/"] = []string{"L_0/", "L_1/"}

	rep := newChecker(f).CheckStream(context.Background(), testStreamID)
	if rep.Master == nil || rep.Master.Found {
		t.Fatalf("master should be reported missing: %+v", rep.Master)
	}
	if len(rep.Rungs) != 2 {
		t.Fatalf("rungs = %d, want 2 (discovered)", len(rep.Rungs))
	}
	if rep.Verdict != "PASS" {
		t.Fatalf("verdict = %s, problems=%v", rep.Verdict, rep.Problems)
	}
}

func TestCheckStreamMissingPlayout(t *testing.T) {
	f := healthyRemote("vod_000.ts")
	delete(f.cat, testStreamID+"/playout.m3u8")

	rep := newChecker(f).CheckStream(context.Background(), testStreamID)
	if rep.Verdict != "FAIL" {
		t.Fatalf("verdict = %s, want FAIL", rep.Verdict)
	}

	c := newChecker(f)
	c.Opts.AllowLegacy = true
	legacy := c.CheckStream(context.Background(), testStreamID)
	if legacy.Verdict != "PASS" {
		t.Fatalf("allow-legacy verdict = %s, problems=%v", legacy.Verdict, legacy.Problems)
	}
	if !contains(legacy.Warnings, "playout.m3u8") {
		t.Fatalf("expected legacy warning, got %v", legacy.Warnings)
	}
}

func contains(list []string, sub string) bool {
	for _, s := range list {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}
