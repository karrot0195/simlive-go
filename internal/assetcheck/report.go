package assetcheck

import (
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"
)

// ManifestReport describes the asset-root vod.m3u8.
type ManifestReport struct {
	Found bool     `json:"found"`
	Rungs []string `json:"rungs,omitempty"`
	Error string   `json:"error,omitempty"`
}

// PlaylistReport describes a parsed media playlist (playout.m3u8 or a rung
// manifest).
type PlaylistReport struct {
	Found        bool   `json:"found"`
	Segments     int    `json:"segments"`
	ExtInf       int    `json:"extinf"`
	EndList      bool   `json:"endlist"`
	ZeroDuration int    `json:"zero_duration"`
	Duplicates   int    `json:"duplicates"`
	Error        string `json:"error,omitempty"`
}

// RungReport is the consistency result for one rendition directory.
type RungReport struct {
	Dir          string   `json:"dir"`
	Manifest     string   `json:"manifest,omitempty"`
	Declared     int      `json:"declared"`
	Present      int      `json:"present"`
	Missing      int      `json:"missing"`
	ZeroSize     int      `json:"zero_size"`
	SmallSize    int      `json:"small_size"`
	FirstMissing string   `json:"first_missing,omitempty"`
	LastPresent  string   `json:"last_present,omitempty"`
	ExtraObjects int      `json:"extra_objects"`
	MissingList  []string `json:"missing_list,omitempty"`
	Problems     []string `json:"problems,omitempty"`
	Warnings     []string `json:"warnings,omitempty"`
}

// ProgrammeRef is one EPG slot that referenced a stream.
type ProgrammeRef struct {
	Date  string `json:"date"`
	Title string `json:"title,omitempty"`
	Start string `json:"start,omitempty"`
	Stop  string `json:"stop,omitempty"`
}

// StreamReport is the consistency result for one stream_id.
type StreamReport struct {
	StreamID   string          `json:"stream_id"`
	Programmes []ProgrammeRef  `json:"programmes,omitempty"`
	Master     *ManifestReport `json:"master,omitempty"`
	Playout    *PlaylistReport `json:"playout,omitempty"`
	Rungs      []RungReport    `json:"rungs,omitempty"`
	Problems   []string        `json:"problems,omitempty"`
	Warnings   []string        `json:"warnings,omitempty"`
	Verdict    string          `json:"verdict"`
}

// ServedReport is the result of probing one engine-published playlist.
type ServedReport struct {
	Rendition    string   `json:"rendition"`
	URL          string   `json:"url"`
	Found        bool     `json:"found"`
	Segments     int      `json:"segments"`
	Missing      int      `json:"missing"`
	MissingNames []string `json:"missing_names,omitempty"`
	Problems     []string `json:"problems,omitempty"`
	Warnings     []string `json:"warnings,omitempty"`
}

// Report is the full run result.
type Report struct {
	EPGURL        string         `json:"epg_url"`
	Channel       string         `json:"channel,omitempty"`
	ChannelName   string         `json:"channel_name,omitempty"`
	Date          string         `json:"date,omitempty"`
	TZ            string         `json:"tz,omitempty"`
	GeneratedAt   time.Time      `json:"generated_at"`
	Programmes    int            `json:"programmes"`
	UniqueStreams int            `json:"unique_streams"`
	Streams       []StreamReport `json:"streams"`
	Served        []ServedReport `json:"served,omitempty"`
	CacheReused   int            `json:"cache_reused,omitempty"`
	Problems      []string       `json:"problems,omitempty"`
	Warnings      []string       `json:"warnings,omitempty"`
	Verdict       string         `json:"verdict"`
}

// Finalize computes per-stream verdicts and the root verdict. Warnings only
// fail the run under strict.
func (r *Report) Finalize(strict bool) {
	failedStreams := 0
	warnings := len(r.Warnings)
	for i := range r.Streams {
		if len(r.Streams[i].Problems) > 0 {
			r.Streams[i].Verdict = "FAIL"
			failedStreams++
		} else {
			r.Streams[i].Verdict = "PASS"
		}
		warnings += len(r.Streams[i].Warnings)
		for _, rg := range r.Streams[i].Rungs {
			warnings += len(rg.Warnings)
		}
	}

	failedServed := 0
	for i := range r.Served {
		if len(r.Served[i].Problems) > 0 {
			failedServed++
		}
		warnings += len(r.Served[i].Warnings)
	}

	if failedStreams > 0 {
		r.Problems = append(r.Problems, fmt.Sprintf("%d of %d streams inconsistent", failedStreams, len(r.Streams)))
	}
	if failedServed > 0 {
		r.Problems = append(r.Problems, fmt.Sprintf("%d of %d served renditions failed", failedServed, len(r.Served)))
	}

	if len(r.Problems) > 0 || (strict && warnings > 0) {
		r.Verdict = "FAIL"
	} else {
		r.Verdict = "PASS"
	}
}

// WriteJSON renders the report as indented JSON.
func (r *Report) WriteJSON(w io.Writer) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(r)
}

// WriteHuman renders the report for a terminal.
func (r *Report) WriteHuman(w io.Writer) {
	fmt.Fprintf(w, "EPG     : %s\n", r.EPGURL)
	fmt.Fprintf(w, "channel : %s  date=%s tz=%s\n", r.Channel, r.Date, r.TZ)
	fmt.Fprintf(w, "streams : %d unique / %d programmes\n", r.UniqueStreams, r.Programmes)
	if r.CacheReused > 0 {
		fmt.Fprintf(w, "cache   : %d stream result(s) reused, %d re-checked\n", r.CacheReused, r.UniqueStreams-r.CacheReused)
	}

	issues := r.IssueRows()
	fmt.Fprintf(w, "issues  : %d\n", len(issues))
	if len(issues) > 0 {
		fmt.Fprintln(w)
		writeIssueTable(w, issues)
	}

	for _, s := range r.Served {
		switch {
		case !s.Found:
			fmt.Fprintf(w, "\nserved %-5s: SKIP  %s\n", s.Rendition, strings.Join(s.Warnings, "; "))
		case len(s.Problems) > 0:
			fmt.Fprintf(w, "\nserved %-5s: FAIL  segments=%d missing=%d\n", s.Rendition, s.Segments, s.Missing)
			for _, n := range s.MissingNames {
				fmt.Fprintf(w, "  - missing %s\n", n)
			}
		default:
			fmt.Fprintf(w, "\nserved %-5s: ok  segments=%d all retrievable\n", s.Rendition, s.Segments)
		}
	}

	fmt.Fprintf(w, "\nVERDICT: %s\n", r.Verdict)
	for _, p := range r.Problems {
		fmt.Fprintf(w, "  - %s\n", p)
	}
	for _, warning := range r.Warnings {
		fmt.Fprintf(w, "  ~ %s\n", warning)
	}
}

// IssueRow is one problematic stream for the table/markdown report.
type IssueRow struct {
	Date         string
	Programme    string
	StreamPath   string
	Reason       string
	Rendition    string
	Declared     int
	Present      int
	Missing      int
	ZeroSize     int
	FirstMissing string
	LastPresent  string
}

// IssueRows expands stream problems into per-reason rows for reporting.
func (r *Report) IssueRows() []IssueRow {
	var rows []IssueRow
	for _, s := range r.Streams {
		date, programme := primaryProgramme(r.Date, s.Programmes)
		addedRung := false
		for _, rg := range s.Rungs {
			reasons := rungReasons(rg)
			for _, reason := range reasons {
				rows = append(rows, IssueRow{
					Date:         date,
					Programme:    programme,
					StreamPath:   s.StreamID,
					Reason:       reason,
					Rendition:    rg.Dir,
					Declared:     rg.Declared,
					Present:      rg.Present,
					Missing:      rg.Missing,
					ZeroSize:     rg.ZeroSize,
					FirstMissing: rg.FirstMissing,
					LastPresent:  rg.LastPresent,
				})
				addedRung = true
			}
		}
		if addedRung {
			continue
		}
		for _, p := range s.Problems {
			rows = append(rows, IssueRow{
				Date:       date,
				Programme:  programme,
				StreamPath: s.StreamID,
				Reason:     classifyReason(p),
			})
		}
	}
	sort.SliceStable(rows, func(i, j int) bool {
		if rows[i].Date != rows[j].Date {
			return rows[i].Date < rows[j].Date
		}
		if rows[i].Programme != rows[j].Programme {
			return rows[i].Programme < rows[j].Programme
		}
		if rows[i].StreamPath != rows[j].StreamPath {
			return rows[i].StreamPath < rows[j].StreamPath
		}
		return rows[i].Rendition < rows[j].Rendition
	})
	return rows
}

func rungReasons(r RungReport) []string {
	prefix := r.Dir
	if prefix == "" {
		prefix = "rung"
	}
	var reasons []string
	if r.Missing > 0 {
		reasons = append(reasons, fmt.Sprintf("%s: missing %d/%d .ts (first %s, last present %s)", prefix, r.Missing, r.Declared, r.FirstMissing, emptyDash(r.LastPresent)))
	}
	if r.ZeroSize > 0 {
		reasons = append(reasons, fmt.Sprintf("%s: zero-size %d .ts object(s)", prefix, r.ZeroSize))
	}
	if r.SmallSize > 0 {
		reasons = append(reasons, fmt.Sprintf("%s: small .ts objects=%d", prefix, r.SmallSize))
	}
	for _, p := range r.Problems {
		lp := strings.ToLower(p)
		if strings.Contains(lp, "missing") && r.Missing > 0 {
			continue
		}
		if strings.Contains(lp, "size 0") && r.ZeroSize > 0 {
			continue
		}
		if strings.Contains(lp, "smaller than") && r.SmallSize > 0 {
			continue
		}
		reasons = append(reasons, fmt.Sprintf("%s: %s", prefix, classifyReason(p)))
	}
	return reasons
}

func emptyDash(v string) string {
	if v == "" {
		return "-"
	}
	return v
}

func classifyReason(problem string) string {
	lp := strings.ToLower(problem)
	switch {
	case strings.Contains(lp, "playout.m3u8") && (strings.Contains(lp, "missing") || strings.Contains(lp, "empty")):
		return "playlist missing: playout.m3u8 missing/empty"
	case strings.Contains(lp, "manifest is malformed"):
		return "manifest malformed: " + problem
	case strings.Contains(lp, "declares") && strings.Contains(lp, "but"):
		return "mismatch: " + problem
	case strings.Contains(lp, "no renditions found"):
		return "manifest missing: no master/renditions"
	case strings.Contains(lp, "cannot list"):
		return "storage list failed: " + problem
	case strings.Contains(lp, "no declared .ts segments"):
		return "playlist empty: no declared .ts segments"
	default:
		return problem
	}
}

func primaryProgramme(defaultDate string, refs []ProgrammeRef) (string, string) {
	if len(refs) == 0 {
		return defaultDate, "(unknown programme)"
	}
	ref := refs[0]
	date := ref.Date
	if date == "" {
		date = defaultDate
	}
	title := ref.Title
	if title == "" {
		title = "(untitled)"
	}
	if len(refs) > 1 {
		title = fmt.Sprintf("%s (+%d more)", title, len(refs)-1)
	}
	return date, title
}

func writeIssueTable(w io.Writer, rows []IssueRow) {
	headers := []string{"date", "programme", "stream_path", "reason"}
	widths := make([]int, len(headers))
	for i, h := range headers {
		widths[i] = len(h)
	}
	for _, row := range rows {
		vals := []string{row.Date, row.Programme, row.StreamPath, row.Reason}
		for i, v := range vals {
			if len(v) > widths[i] {
				widths[i] = len(v)
			}
		}
	}
	fmt.Fprintf(w, "| %-*s | %-*s | %-*s | %-*s |\n", widths[0], headers[0], widths[1], headers[1], widths[2], headers[2], widths[3], headers[3])
	fmt.Fprintf(w, "|-%s-|-%s-|-%s-|-%s-|\n", strings.Repeat("-", widths[0]), strings.Repeat("-", widths[1]), strings.Repeat("-", widths[2]), strings.Repeat("-", widths[3]))
	for _, row := range rows {
		fmt.Fprintf(w, "| %-*s | %-*s | %-*s | %-*s |\n", widths[0], row.Date, widths[1], row.Programme, widths[2], row.StreamPath, widths[3], row.Reason)
	}
}

// WriteMarkdown renders the report as a markdown file suitable for reports/.
// Rows caused only by missing/empty playout.m3u8 are hidden by default because
// they are usually an upstream packaging gap, not a broken media object; the
// hidden count is reported so nothing is silently lost.
func (r *Report) WriteMarkdown(w io.Writer, title string) {
	if title == "" {
		title = "Asset Consistency Report"
	}

	allIssues := r.IssueRows()
	hiddenPlayout := 0
	issues := make([]IssueRow, 0, len(allIssues))
	for _, row := range allIssues {
		if isPlayoutMissingReason(row.Reason) {
			hiddenPlayout++
			continue
		}
		issues = append(issues, row)
	}

	problems := make([]string, 0, len(r.Problems))
	for _, p := range r.Problems {
		lp := strings.ToLower(p)
		// Drop aggregate counters; the summary below is the source of truth.
		if strings.Contains(lp, "streams inconsistent") || strings.Contains(lp, "served renditions failed") {
			continue
		}
		if isPlayoutMissingReason(classifyReason(p)) || (strings.Contains(lp, "playout.m3u8") && (strings.Contains(lp, "missing") || strings.Contains(lp, "empty"))) {
			continue
		}
		problems = append(problems, p)
	}

	verdict := "PASS"
	if len(issues) > 0 || len(problems) > 0 {
		verdict = "FAIL"
	}

	fmt.Fprintf(w, "# %s\n\n", title)

	fmt.Fprintln(w, "## Summary")
	fmt.Fprintln(w)
	fmt.Fprintf(w, "| Field | Value |\n")
	fmt.Fprintf(w, "|---|---|\n")
	fmt.Fprintf(w, "| Generated | `%s` |\n", r.GeneratedAt.Format(time.RFC3339))
	if r.ChannelName != "" {
		fmt.Fprintf(w, "| Channel | `%s` (`%s`) |\n", r.ChannelName, r.Channel)
	} else {
		fmt.Fprintf(w, "| Channel | `%s` |\n", r.Channel)
	}
	fmt.Fprintf(w, "| Date | `%s` (tz `%s`) |\n", r.Date, r.TZ)
	fmt.Fprintf(w, "| EPG | `%s` |\n", r.EPGURL)
	fmt.Fprintf(w, "| Programmes | `%d` |\n", r.Programmes)
	fmt.Fprintf(w, "| Unique streams | `%d` |\n", r.UniqueStreams)
	if r.CacheReused > 0 {
		fmt.Fprintf(w, "| Reused from cache | `%d` |\n", r.CacheReused)
	}
	fmt.Fprintf(w, "| Issue rows | `%d` |\n", len(issues))
	if hiddenPlayout > 0 {
		fmt.Fprintf(w, "| Hidden (playout.m3u8 missing/empty) | `%d` |\n", hiddenPlayout)
	}
	fmt.Fprintf(w, "| Verdict | **%s** |\n", verdict)
	fmt.Fprintln(w)

	fmt.Fprintln(w, "## Issues")
	fmt.Fprintln(w)
	if len(issues) == 0 {
		fmt.Fprintln(w, "No asset issues found.")
	} else {
		writeIssueTable(w, issues)
	}
	fmt.Fprintln(w)

	if len(r.Warnings) > 0 {
		fmt.Fprintln(w, "## Warnings")
		fmt.Fprintln(w)
		for _, warning := range r.Warnings {
			fmt.Fprintf(w, "- %s\n", warning)
		}
		fmt.Fprintln(w)
	}
	if len(problems) > 0 {
		fmt.Fprintln(w, "## Problems")
		fmt.Fprintln(w)
		for _, p := range problems {
			fmt.Fprintf(w, "- %s\n", p)
		}
		fmt.Fprintln(w)
	}
}

func isPlayoutMissingReason(reason string) bool {
	r := strings.ToLower(reason)
	return strings.Contains(r, "playout.m3u8") && (strings.Contains(r, "missing") || strings.Contains(r, "empty"))
}

func lastPresentPart(name string) string {
	if name == "" {
		return ""
	}
	return " last=" + name
}

func firstMissingPart(name string) string {
	if name == "" {
		return ""
	}
	return " first_missing=" + name
}

func extraPart(n int) string {
	if n == 0 {
		return ""
	}
	return fmt.Sprintf(" extra=%d", n)
}
