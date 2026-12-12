package partner

import (
	"encoding/xml"
	"io"
	"strings"
)

// XMLAd is one inline <ads/> marker from the upstream EPG document.
type XMLAd struct {
	Path     string `xml:"path,attr"`
	Duration string `xml:"duration,attr"`
	Start    string `xml:"start,attr"`
	Value    string `xml:",chardata"`
}

// XMLStream is one <stream/> child. StreamID is the bucket-inclusive storage
// base path (rclone remote:bucket/... form) the planner consumes verbatim.
type XMLStream struct {
	StreamID string `xml:"stream_id,attr"`
}

// XMLTitle is a localized <title> element.
type XMLTitle struct {
	Lang  string `xml:"lang,attr"`
	Value string `xml:",chardata"`
}

// XMLProgramme is one <programme> guide item.
type XMLProgramme struct {
	Start   string      `xml:"start,attr"`
	Stop    string      `xml:"stop,attr"`
	IsAds   string      `xml:"is_ads,attr"`
	Title   []XMLTitle  `xml:"title"`
	Ads     []XMLAd     `xml:"ads"`
	Streams []XMLStream `xml:"stream"`
}

// XMLChannel is the <channel> metadata block.
type XMLChannel struct {
	ID          string     `xml:"id,attr"`
	DisplayName []XMLTitle `xml:"display-name"`
}

// XMLTV is the decoded upstream EPG document.
type XMLTV struct {
	Channels   []XMLChannel   `xml:"channel"`
	Programmes []XMLProgramme `xml:"programme"`
}

// ChannelName returns the first non-empty channel display name.
func (tv *XMLTV) ChannelName() string {
	if tv == nil {
		return ""
	}
	for _, ch := range tv.Channels {
		for _, n := range ch.DisplayName {
			if v := strings.TrimSpace(n.Value); v != "" {
				return v
			}
		}
	}
	return ""
}

// DecodeEPGXML decodes the upstream XML EPG document. It is the single
// definition of the wire shape shared by the planner's partner client and the
// asset consistency checker.
func DecodeEPGXML(r io.Reader) (*XMLTV, error) {
	var tv XMLTV
	if err := xml.NewDecoder(r).Decode(&tv); err != nil {
		return nil, err
	}
	return &tv, nil
}
