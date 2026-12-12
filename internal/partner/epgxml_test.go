package partner

import (
	"strings"
	"testing"
)

func TestDecodeEPGXML(t *testing.T) {
	const body = `<?xml version="1.0" encoding="UTF-8"?>
<tv>
  <programme start="20261103000000 +0700" stop="20261103010000 +0700">
    <stream stream_id="espx-video-lib:espx-video-lib/v2/a"/>
    <stream stream_id="espx-video-lib:espx-video-lib/v2/b"/>
    <ads path="espx-video-lib:espx-video-lib/ads-v3/x" duration="30" start="20261103001000 +0700"/>
  </programme>
  <programme start="20261103010000 +0700" stop="20261103020000 +0700" is_ads="true">
    <ads>true</ads>
  </programme>
</tv>`

	tv, err := DecodeEPGXML(strings.NewReader(body))
	if err != nil {
		t.Fatalf("DecodeEPGXML: %v", err)
	}
	if len(tv.Programmes) != 2 {
		t.Fatalf("programmes = %d, want 2", len(tv.Programmes))
	}

	p := tv.Programmes[0]
	if p.Start != "20261103000000 +0700" || p.Stop != "20261103010000 +0700" {
		t.Fatalf("programme window = %q -> %q", p.Start, p.Stop)
	}
	if len(p.Streams) != 2 {
		t.Fatalf("streams = %d, want 2", len(p.Streams))
	}
	if p.Streams[0].StreamID != "espx-video-lib:espx-video-lib/v2/a" {
		t.Fatalf("stream[0] = %q", p.Streams[0].StreamID)
	}
	if len(p.Ads) != 1 {
		t.Fatalf("ads = %d, want 1", len(p.Ads))
	}
	if p.Ads[0].Path != "espx-video-lib:espx-video-lib/ads-v3/x" ||
		p.Ads[0].Duration != "30" ||
		p.Ads[0].Start != "20261103001000 +0700" {
		t.Fatalf("ads[0] = %+v", p.Ads[0])
	}

	ad := tv.Programmes[1]
	if ad.IsAds != "true" {
		t.Fatalf("is_ads = %q", ad.IsAds)
	}
	if len(ad.Ads) != 1 || strings.TrimSpace(ad.Ads[0].Value) != "true" {
		t.Fatalf("text-only ads = %+v", ad.Ads)
	}
}

func TestDecodeEPGXMLEmpty(t *testing.T) {
	tv, err := DecodeEPGXML(strings.NewReader(`<tv></tv>`))
	if err != nil {
		t.Fatalf("DecodeEPGXML: %v", err)
	}
	if len(tv.Programmes) != 0 {
		t.Fatalf("programmes = %d, want 0", len(tv.Programmes))
	}
}

func TestDecodeEPGXMLInvalid(t *testing.T) {
	if _, err := DecodeEPGXML(strings.NewReader(`<tv>`)); err == nil {
		t.Fatal("expected error for truncated document")
	}
}
