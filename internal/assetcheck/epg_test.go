package assetcheck

import (
	"testing"
	"time"

	"simlive/internal/partner"
)

func TestParseEPGDedupesAndCounts(t *testing.T) {
	tv := &partner.XMLTV{Programmes: []partner.XMLProgramme{
		{
			Start: "20261211000000 +0700",
			Stop:  "20261211003000 +0700",
			Streams: []partner.XMLStream{
				{StreamID: "fake:asset-a"},
				{StreamID: "fake:asset-a"},
			},
		},
		{
			Start:   "20261211003000 +0700",
			Stop:    "20261211010000 +0700",
			Streams: []partner.XMLStream{{StreamID: "fake:asset-b"}},
		},
		{
			Start: "20261211010000 +0700",
			Stop:  "20261211013000 +0700",
		},
	}}

	doc := ParseEPG(tv, time.UTC)
	if doc.Programmes != 3 {
		t.Fatalf("programmes = %d, want 3", doc.Programmes)
	}
	if len(doc.Streams) != 2 {
		t.Fatalf("streams = %d, want 2", len(doc.Streams))
	}
	if doc.Streams[0].StreamID != "fake:asset-a" || len(doc.Streams[0].Windows) != 1 {
		t.Fatalf("stream[0] = %+v", doc.Streams[0])
	}
	if doc.Streams[1].StreamID != "fake:asset-b" || len(doc.Streams[1].Windows) != 1 {
		t.Fatalf("stream[1] = %+v", doc.Streams[1])
	}
	if doc.ZeroStream != 1 {
		t.Fatalf("ZeroStream = %d, want 1", doc.ZeroStream)
	}
	if len(doc.Warnings) == 0 {
		t.Fatal("expected warnings for zero-stream programme")
	}
}

func TestParseEPGNoRemoteWarning(t *testing.T) {
	tv := &partner.XMLTV{Programmes: []partner.XMLProgramme{{
		Start:   "20261211000000 +0700",
		Stop:    "20261211003000 +0700",
		Streams: []partner.XMLStream{{StreamID: "bucket/asset-without-remote"}},
	}}}
	doc := ParseEPG(tv, time.UTC)
	if len(doc.Streams) != 1 {
		t.Fatalf("streams = %d, want 1", len(doc.Streams))
	}
	if len(doc.Warnings) == 0 || !contains(doc.Warnings, "remote") {
		t.Fatalf("warnings = %v, want a remote-prefix warning", doc.Warnings)
	}
}

func TestChannelFromURL(t *testing.T) {
	cases := map[string]string{
		"https://api2.espx.cloud/common/channel/epg/ch-1?%24include_metadata=true": "ch-1",
		"https://api2.espx.cloud/common/channel/epg/ch-1/":                         "ch-1",
		"https://api2.espx.cloud/other/path":                                       "",
		"not a url":                                                                "",
	}
	for raw, want := range cases {
		if got := ChannelFromURL(raw); got != want {
			t.Fatalf("ChannelFromURL(%q) = %q, want %q", raw, got, want)
		}
	}
}
