package assetcheck

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func servedServer(t *testing.T, seg2Status int) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/360p/playlist.m3u8"):
			w.Header().Set("Content-Type", "application/x-mpegURL")
			_, _ = w.Write([]byte("#EXTM3U\n#EXTINF:4.0,\nseg_1.ts\n#EXTINF:4.0,\nseg_2.ts\n#EXT-X-ENDLIST\n"))
		case strings.HasSuffix(r.URL.Path, "/360p/seg_1.ts"):
			_, _ = w.Write([]byte("abc"))
		case strings.HasSuffix(r.URL.Path, "/360p/seg_2.ts"):
			w.WriteHeader(seg2Status)
			if seg2Status == http.StatusOK {
				_, _ = w.Write([]byte("def"))
			}
		default:
			http.NotFound(w, r)
		}
	}))
}

func TestServedHealthy(t *testing.T) {
	srv := servedServer(t, http.StatusOK)
	defer srv.Close()

	sc := &ServedChecker{Client: srv.Client(), MaxList: 10}
	reps := sc.Check(context.Background(), srv.URL, "ch", []string{"360p"})

	if len(reps) != 1 {
		t.Fatalf("reports = %d, want 1", len(reps))
	}
	r := reps[0]
	if !r.Found || r.Segments != 2 || len(r.MissingNames) != 0 || len(r.Problems) != 0 {
		t.Fatalf("report = %+v", r)
	}
}

func TestServedMissingSegment(t *testing.T) {
	srv := servedServer(t, http.StatusNotFound)
	defer srv.Close()

	sc := &ServedChecker{Client: srv.Client(), MaxList: 10}
	reps := sc.Check(context.Background(), srv.URL, "ch", []string{"360p"})
	r := reps[0]
	if !r.Found || r.Segments != 2 {
		t.Fatalf("report = %+v", r)
	}
	if len(r.MissingNames) != 1 || r.MissingNames[0] != "seg_2.ts" {
		t.Fatalf("MissingNames = %v", r.MissingNames)
	}
	if len(r.Problems) == 0 {
		t.Fatal("expected a problem for the missing segment")
	}
}

func TestServedPlaylistAbsent(t *testing.T) {
	srv := servedServer(t, http.StatusOK)
	defer srv.Close()

	sc := &ServedChecker{Client: srv.Client(), MaxList: 10}
	reps := sc.Check(context.Background(), srv.URL, "ch", []string{"720p"})
	r := reps[0]
	if r.Found {
		t.Fatalf("report should not be found: %+v", r)
	}
	if len(r.Warnings) == 0 {
		t.Fatal("expected a 'not served' warning")
	}
	if len(r.Problems) != 0 {
		t.Fatalf("problems = %v, want none", r.Problems)
	}
}
