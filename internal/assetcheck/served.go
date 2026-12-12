package assetcheck

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// ServedChecker probes the engine-published HLS playlists and their segments.
type ServedChecker struct {
	Client  *http.Client
	MaxList int
}

// Check verifies /live/<channel>/<rendition>/playlist.m3u8 and every segment it
// lists, for each rendition. A 404 playlist is a warning (channel not LIVE);
// a listed segment that does not resolve is a problem.
func (s *ServedChecker) Check(ctx context.Context, apiBase, channel string, renditions []string) []ServedReport {
	client := s.Client
	if client == nil {
		client = http.DefaultClient
	}
	maxList := s.MaxList
	if maxList <= 0 {
		maxList = 10
	}
	base := strings.TrimRight(apiBase, "/")

	reports := make([]ServedReport, 0, len(renditions))
	for _, rend := range renditions {
		playlistURL := fmt.Sprintf("%s/live/%s/%s/playlist.m3u8", base, url.PathEscape(channel), url.PathEscape(rend))
		rep := ServedReport{Rendition: rend, URL: playlistURL}

		body, status, err := s.get(ctx, client, playlistURL)
		switch {
		case err != nil:
			rep.Problems = append(rep.Problems, fmt.Sprintf("fetch playlist: %v", err))
			reports = append(reports, rep)
			continue
		case status == http.StatusNotFound:
			rep.Warnings = append(rep.Warnings, "not served (channel not LIVE?)")
			reports = append(reports, rep)
			continue
		case status < 200 || status >= 300:
			rep.Problems = append(rep.Problems, fmt.Sprintf("playlist returned status %d", status))
			reports = append(reports, rep)
			continue
		}

		media := ParseMedia(string(body))
		rep.Found = true
		rep.Segments = len(media.Segments)
		if rep.Segments == 0 {
			rep.Problems = append(rep.Problems, "served playlist has no .ts segments")
		}
		if len(media.Duplicates) > 0 {
			rep.Warnings = append(rep.Warnings, fmt.Sprintf("%d duplicate .ts line(s) in served playlist", len(media.Duplicates)))
		}

		baseURL, _ := url.Parse(playlistURL)
		for _, seg := range media.Segments {
			ref, err := url.Parse(seg.Name)
			if err != nil {
				continue
			}
			segURL := baseURL.ResolveReference(ref).String()
			ok, _, _ := s.probe(ctx, client, segURL)
			if ok {
				continue
			}
			rep.Missing++
			if len(rep.MissingNames) < maxList {
				rep.MissingNames = append(rep.MissingNames, seg.Name)
			}
		}
		if rep.Missing > 0 {
			rep.Problems = append(rep.Problems, fmt.Sprintf("%d served segment(s) not retrievable", rep.Missing))
		}
		reports = append(reports, rep)
	}
	return reports
}

// probe confirms a segment URL returns a non-empty body. Range requests keep
// the probe cheap when the server honours them.
func (s *ServedChecker) probe(ctx context.Context, client *http.Client, rawURL string) (bool, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return false, 0, err
	}
	req.Header.Set("Range", "bytes=0-0")
	resp, err := client.Do(req)
	if err != nil {
		return false, 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return false, resp.StatusCode, nil
	}
	if resp.ContentLength > 0 {
		return true, resp.StatusCode, nil
	}
	n, _ := io.Copy(io.Discard, io.LimitReader(resp.Body, 1))
	return n > 0, resp.StatusCode, nil
}

func (s *ServedChecker) get(ctx context.Context, client *http.Client, rawURL string) ([]byte, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, 0, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, resp.StatusCode, err
	}
	return body, resp.StatusCode, nil
}
