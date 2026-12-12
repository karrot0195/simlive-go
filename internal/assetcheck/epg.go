package assetcheck

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"simlive/internal/configs"
	"simlive/internal/partner"
)

// Window is one programme slot that referenced a stream.
type Window struct {
	Start time.Time
	Stop  time.Time
	Title string
}

// StreamRef is a unique stream_id plus every programme slot that used it.
type StreamRef struct {
	StreamID string
	Windows  []Window
}

// EPGDoc is the stream view of an upstream XML EPG.
type EPGDoc struct {
	ChannelName string
	Programmes  int
	Streams     []StreamRef
	ZeroStream  int
	Warnings    []string
}

// ParseEPG extracts unique stream_ids and their programme windows. The planner
// skips zero-stream programmes, so they are counted but not checked.
func ParseEPG(tv *partner.XMLTV, loc *time.Location) EPGDoc {
	doc := EPGDoc{Programmes: len(tv.Programmes), ChannelName: tv.ChannelName()}
	if loc == nil {
		loc = time.UTC
	}
	index := map[string]int{}
	noRemote := 0

	for _, p := range tv.Programmes {
		title := programmeTitle(p.Title)
		var window Window
		hasWindow := false
		if start, err := time.Parse(configs.PARTNER_XML_TIME_LAYOUT, p.Start); err == nil {
			if stop, err := time.Parse(configs.PARTNER_XML_TIME_LAYOUT, p.Stop); err == nil {
				window = Window{Start: start.In(loc), Stop: stop.In(loc), Title: title}
				hasWindow = true
			}
		} else if title != "" {
			window = Window{Title: title}
			hasWindow = true
		}

		if len(p.Streams) == 0 {
			doc.ZeroStream++
			continue
		}
		for _, s := range p.Streams {
			id := strings.TrimSpace(s.StreamID)
			if id == "" {
				continue
			}
			i, ok := index[id]
			if !ok {
				i = len(doc.Streams)
				index[id] = i
				doc.Streams = append(doc.Streams, StreamRef{StreamID: id})
				if !strings.Contains(id, ":") {
					noRemote++
				}
			}
			if hasWindow && !hasWindowAlready(doc.Streams[i].Windows, window) {
				doc.Streams[i].Windows = append(doc.Streams[i].Windows, window)
			}
		}
	}

	if doc.ZeroStream > 0 {
		doc.Warnings = append(doc.Warnings, fmt.Sprintf("%d programme(s) have no <stream> and will be skipped by the planner", doc.ZeroStream))
	}
	if noRemote > 0 {
		doc.Warnings = append(doc.Warnings, fmt.Sprintf("%d stream_id(s) have no rclone remote prefix and cannot resolve", noRemote))
	}
	return doc
}

func programmeTitle(titles []partner.XMLTitle) string {
	for _, t := range titles {
		v := strings.TrimSpace(t.Value)
		if v != "" {
			return v
		}
	}
	return ""
}

func hasWindowAlready(windows []Window, w Window) bool {
	for _, existing := range windows {
		if existing.Start.Equal(w.Start) && existing.Stop.Equal(w.Stop) {
			return true
		}
	}
	return false
}

// FetchEPG fetches and decodes an upstream XML EPG URL.
func FetchEPG(ctx context.Context, rawURL string, headers map[string]string, client *http.Client) (*partner.XMLTV, error) {
	if client == nil {
		client = http.DefaultClient
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	req.Header.Set("Accept", "application/xml")

	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		snippet, _ := io.ReadAll(io.LimitReader(resp.Body, 256))
		return nil, fmt.Errorf("EPG returned status %d: %s", resp.StatusCode, strings.TrimSpace(string(snippet)))
	}
	return partner.DecodeEPGXML(resp.Body)
}

// FetchEPGFile decodes an XML EPG from disk.
func FetchEPGFile(path string) (*partner.XMLTV, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return partner.DecodeEPGXML(f)
}

// ChannelFromURL extracts the channel id from a planner-style EPG URL
// (.../common/channel/epg/<channel>?...). Returns "" when not present.
func ChannelFromURL(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return ""
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	for i, part := range parts {
		if part == "epg" && i+1 < len(parts) {
			return parts[i+1]
		}
	}
	return ""
}
