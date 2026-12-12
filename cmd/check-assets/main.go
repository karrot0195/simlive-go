package main

import (
	"context"
	"flag"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/joho/godotenv"

	"simlive/internal/assetcheck"
	"simlive/internal/partner"
	"simlive/internal/storage"
	"simlive/internal/utils"
)

func main() {
	os.Exit(run())
}

func run() int {
	_ = godotenv.Load()

	var (
		urlFlag        = flag.String("url", "", "full upstream EPG XML URL")
		fileFlag       = flag.String("file", "", "local EPG XML file (offline replay)")
		channelFlag    = flag.String("channel", "", "channel/playout id (required without --url/--file)")
		dateFlag       = flag.String("date", "", "EPG date YYYY-MM-DD; comma-separated for multiple dates (default local today)")
		tzFlag         = flag.String("tz", "", "EPG timezone: IANA name or +HH:MM (default local offset)")
		epgURLFlag     = flag.String("epg-url", "", "partner base URL (default $EPG_API_URL / partner.yaml)")
		epgConfigFlag  = flag.String("epg-config", "", "partner config path (default $PARTNER_CONFIG / partner.yaml)")
		apiFlag        = flag.String("api", "", "API base URL for served playlist checks (default $API_ADDR)")
		renditionsFlag = flag.String("renditions", "", "comma list (default $ACTIVE_RENDITIONS)")
		noServedFlag   = flag.Bool("no-served", false, "skip the engine-published playlist check")
		rcloneFlag     = flag.String("rclone", "rclone", "rclone executable path")
		minSizeFlag    = flag.Int64("min-size", 1, "minimum .ts object size in bytes")
		concurrency    = flag.Int("concurrency", 4, "parallel stream checks")
		timeoutFlag    = flag.Duration("timeout", 30*time.Second, "HTTP operation timeout (rclone calls use fixed 10s/30s limits)")
		maxListFlag    = flag.Int("max-list", 10, "max missing names printed per rung")
		maxStreamsFlag = flag.Int("max-streams", 0, "max streams to check (0 = all)")
		allowLegacy    = flag.Bool("allow-legacy", false, "missing playout.m3u8 is a warning, not a failure")
		jsonFlag       = flag.Bool("json", false, "machine-readable output")
		reportFlag     = flag.String("report", "", "write markdown report to this path (default reports/<channel>-<id>.md)")
		noReportFlag   = flag.Bool("no-report", false, "do not write a markdown report file")
		strictFlag     = flag.Bool("strict", false, "treat warnings as failures")
		cacheFlag      = flag.String("cache", defaultCachePath(), "stream result cache file ('' disables)")
		cacheTTLFlag   = flag.Duration("cache-ttl", 6*time.Hour, "how long a cached stream result stays valid (0 = never expire)")
		refreshFlag    = flag.Bool("refresh", false, "ignore cached results and re-check every stream")
	)
	flag.Parse()

	if *urlFlag == "" && *fileFlag == "" && *channelFlag == "" {
		fmt.Fprintln(os.Stderr, "usage: check-assets --url <epg-xml-url> | --channel <id> [--date YYYY-MM-DD] | --file <epg.xml>")
		return 2
	}

	channel := *channelFlag
	if channel == "" && *urlFlag != "" {
		channel = assetcheck.ChannelFromURL(*urlFlag)
	}

	dates := parseDates(*dateFlag)
	tz, err := normalizeTZ(*tzFlag)
	if err != nil {
		fmt.Fprintf(os.Stderr, "invalid --tz: %v\n", err)
		return 2
	}

	headers, baseFromProfile := partnerSettings(*epgConfigFlag)
	client := &http.Client{Timeout: *timeoutFlag}
	ctx := context.Background()

	var sources []epgSource
	var epgURL string

	switch {
	case *fileFlag != "":
		tv, ferr := assetcheck.FetchEPGFile(*fileFlag)
		if ferr != nil {
			fmt.Fprintf(os.Stderr, "fetch EPG: %v\n", ferr)
			return 2
		}
		epgURL = *fileFlag
		sources = append(sources, epgSource{label: *fileFlag, tv: tv})
	case *urlFlag != "":
		tv, ferr := assetcheck.FetchEPG(ctx, *urlFlag, headers, client)
		if ferr != nil {
			fmt.Fprintf(os.Stderr, "fetch EPG: %v\n", ferr)
			return 2
		}
		epgURL = *urlFlag
		sources = append(sources, epgSource{label: *urlFlag, tv: tv})
	default:
		base := firstNonEmpty(*epgURLFlag, os.Getenv("EPG_API_URL"), baseFromProfile, "https://api2.espx.cloud")
		for _, d := range dates {
			u := buildEPGURL(base, channel, d, tz)
			tv, ferr := assetcheck.FetchEPG(ctx, u, headers, client)
			if ferr != nil {
				fmt.Fprintf(os.Stderr, "fetch EPG (%s): %v\n", d, ferr)
				return 2
			}
			sources = append(sources, epgSource{label: u, tv: tv})
		}
		if len(dates) == 1 {
			epgURL = sources[0].label
		} else {
			epgURL = strings.TrimRight(base, "/") + "/common/channel/epg/" + url.PathEscape(channel)
		}
	}

	loc := utils.LocalLocation()
	merged := mergeEPGDocs(loc, sources)
	if len(merged.Streams) == 0 {
		fmt.Fprintf(os.Stderr, "EPG returned no schedulable streams (%d programmes)\n", merged.Programmes)
		return 1
	}

	refs := merged.Streams
	if *maxStreamsFlag > 0 && len(refs) > *maxStreamsFlag {
		refs = refs[:*maxStreamsFlag]
	}

	// Always constructed: with an empty path it degrades to a no-persist cache
	// that never hits, so --cache '' and --refresh share one code path.
	cache := assetcheck.NewStreamCache(*cacheFlag, *cacheTTLFlag)
	if *cacheFlag != "" && !*refreshFlag {
		if err := cache.Load(); err != nil {
			fmt.Fprintf(os.Stderr, "cache: ignoring %s: %v\n", *cacheFlag, err)
		}
	}
	cacheOpts := assetcheck.CacheOptions{
		MinSize:     maxInt64(*minSizeFlag, 1),
		MaxList:     maxInt(*maxListFlag, 10),
		AllowLegacy: *allowLegacy,
	}

	svc := &storage.RcloneService{Bin: *rcloneFlag}
	checker := &assetcheck.Checker{
		Cat:  svc.Cat,
		List: svc.ListJSON,
		Dirs: svc.ListDirs,
		Opts: assetcheck.Options{MinSize: *minSizeFlag, MaxList: *maxListFlag, AllowLegacy: *allowLegacy},
	}

	workers := *concurrency
	if workers < 1 {
		workers = 1
	}
	results := make([]assetcheck.StreamReport, len(refs))
	sem := make(chan struct{}, workers)
	var wg sync.WaitGroup
	var reused atomic.Int64
	for i := range refs {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			id := refs[i].StreamID
			rep, hit := cache.Get(id, cacheOpts)
			if !hit {
				rep = checker.CheckStream(ctx, id)
				if err := cache.Set(id, cacheOpts, rep); err != nil {
					fmt.Fprintf(os.Stderr, "cache: write %s: %v\n", cache.Path(), err)
				}
			} else {
				reused.Add(1)
			}
			// Programme slots come from the current EPG, never from the cache.
			rep.Programmes = programmeRefs(refs[i].Windows)
			results[i] = rep
		}(i)
	}
	wg.Wait()

	report := assetcheck.Report{
		EPGURL:        epgURL,
		Channel:       channel,
		ChannelName:   merged.ChannelName,
		Date:          strings.Join(dates, ", "),
		TZ:            tz,
		GeneratedAt:   time.Now(),
		Programmes:    merged.Programmes,
		UniqueStreams: len(merged.Streams),
		Streams:       results,
		CacheReused:   int(reused.Load()),
		Warnings:      append([]string(nil), merged.Warnings...),
	}

	if !*noServedFlag {
		if channel == "" {
			report.Warnings = append(report.Warnings, "served playlist check skipped: no channel id")
		} else {
			served := &assetcheck.ServedChecker{Client: client, MaxList: *maxListFlag}
			report.Served = served.Check(ctx, apiBase(*apiFlag), channel, parseRenditions(*renditionsFlag))
		}
	}

	report.Finalize(*strictFlag)

	if *jsonFlag {
		if err := report.WriteJSON(os.Stdout); err != nil {
			fmt.Fprintf(os.Stderr, "write json: %v\n", err)
			return 2
		}
	} else {
		report.WriteHuman(os.Stdout)
	}

	if !*noReportFlag {
		reportPath := *reportFlag
		if reportPath == "" {
			reportPath = defaultReportPath(merged.ChannelName, channel)
		}
		if err := writeMarkdownReport(reportPath, &report); err != nil {
			fmt.Fprintf(os.Stderr, "write report: %v\n", err)
			return 2
		}
		if !*jsonFlag {
			fmt.Fprintf(os.Stdout, "\nreport  : %s\n", reportPath)
		} else {
			fmt.Fprintf(os.Stderr, "report  : %s\n", reportPath)
		}
	}

	if report.Verdict == "PASS" {
		return 0
	}
	return 1
}

func writeMarkdownReport(path string, report *assetcheck.Report) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	report.WriteMarkdown(f, "Asset Consistency Report")
	return nil
}

func defaultReportPath(channelName, channelID string) string {
	name := channelName
	if strings.TrimSpace(name) == "" {
		name = "channel"
	}
	id := channelID
	if strings.TrimSpace(id) == "" {
		id = "unknown"
	}
	file := sanitizeFilename(name) + "-" + sanitizeFilename(id) + ".md"
	return filepath.Join("reports", file)
}

func sanitizeFilename(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return "unknown"
	}
	var b strings.Builder
	lastDash := false
	for _, r := range s {
		isOK := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '_' || r == '-'
		if isOK {
			b.WriteRune(r)
			lastDash = false
			continue
		}
		if !lastDash {
			b.WriteByte('-')
			lastDash = true
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		return "unknown"
	}
	return out
}

func partnerSettings(configPath string) (map[string]string, string) {
	var (
		cfg *partner.PartnerConfig
		err error
	)
	if configPath != "" {
		cfg, err = partner.LoadConfigFile(configPath)
	} else {
		cfg, err = partner.LoadConfig()
	}
	if err != nil {
		return nil, ""
	}
	prof, err := cfg.ActiveProfile()
	if err != nil {
		return nil, ""
	}
	return prof.API.Headers, prof.API.BaseURL
}

func buildEPGURL(base, channel, date, tz string) string {
	base = strings.TrimRight(base, "/")
	q := url.Values{}
	q.Set("$include_metadata", "true")
	q.Set("date", date)
	q.Set("tz", tz)
	return fmt.Sprintf("%s/common/channel/epg/%s?%s", base, url.PathEscape(channel), q.Encode())
}

func normalizeTZ(tz string) (string, error) {
	if tz == "" {
		return utils.LocalTZOffset(), nil
	}
	if !strings.Contains(tz, "/") {
		return tz, nil
	}
	loc, err := time.LoadLocation(tz)
	if err != nil {
		return "", err
	}
	_, offset := time.Now().In(loc).Zone()
	sign := "+"
	if offset < 0 {
		sign = "-"
		offset = -offset
	}
	return fmt.Sprintf("%s%02d:%02d", sign, offset/3600, (offset%3600)/60), nil
}

func parseRenditions(raw string) []string {
	if raw == "" {
		raw = utils.GetEnv("ACTIVE_RENDITIONS", "360,720,1080")
	}
	out := make([]string, 0, 4)
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if !strings.HasSuffix(part, "p") {
			part += "p"
		}
		out = append(out, part)
	}
	return out
}

func apiBase(flagValue string) string {
	value := flagValue
	if value == "" {
		value = os.Getenv("API_ADDR")
	}
	if value == "" {
		value = ":8080"
	}
	switch {
	case strings.HasPrefix(value, ":"):
		return "http://localhost" + value
	case strings.Contains(value, "://"):
		return strings.TrimRight(value, "/")
	default:
		return "http://" + strings.TrimRight(value, "/")
	}
}

func parseDates(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return []string{time.Now().Format("2006-01-02")}
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	seen := map[string]bool{}
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		out = append(out, p)
	}
	if len(out) == 0 {
		return []string{time.Now().Format("2006-01-02")}
	}
	return out
}

type epgSource struct {
	label string
	tv    *partner.XMLTV
}

func mergeEPGDocs(loc *time.Location, sources []epgSource) assetcheck.EPGDoc {
	merged := assetcheck.EPGDoc{}
	index := map[string]int{}
	seenWarning := map[string]bool{}
	for _, src := range sources {
		doc := assetcheck.ParseEPG(src.tv, loc)
		merged.Programmes += doc.Programmes
		merged.ZeroStream += doc.ZeroStream
		if merged.ChannelName == "" {
			merged.ChannelName = doc.ChannelName
		}
		for _, w := range doc.Warnings {
			if seenWarning[w] {
				continue
			}
			seenWarning[w] = true
			merged.Warnings = append(merged.Warnings, w)
		}
		for _, st := range doc.Streams {
			i, ok := index[st.StreamID]
			if !ok {
				i = len(merged.Streams)
				index[st.StreamID] = i
				merged.Streams = append(merged.Streams, assetcheck.StreamRef{StreamID: st.StreamID})
			}
			merged.Streams[i].Windows = appendWindows(merged.Streams[i].Windows, st.Windows)
		}
	}
	return merged
}

func appendWindows(dst, src []assetcheck.Window) []assetcheck.Window {
	for _, w := range src {
		dup := false
		for _, existing := range dst {
			if existing.Start.Equal(w.Start) && existing.Stop.Equal(w.Stop) {
				dup = true
				break
			}
		}
		if !dup {
			dst = append(dst, w)
		}
	}
	return dst
}

func programmeRefs(windows []assetcheck.Window) []assetcheck.ProgrammeRef {
	out := make([]assetcheck.ProgrammeRef, 0, len(windows))
	for _, w := range windows {
		ref := assetcheck.ProgrammeRef{
			Title: w.Title,
		}
		if !w.Start.IsZero() {
			ref.Date = w.Start.Format("2006-01-02")
			ref.Start = w.Start.Format("15:04")
			ref.Stop = w.Stop.Format("15:04")
		}
		out = append(out, ref)
	}
	return out
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

// defaultCachePath keeps checked stream results across runs. Sibling channels
// share one file, so an asset seen twice is only checked once.
func defaultCachePath() string {
	return filepath.Join("reports", ".stream-cache.json")
}

func maxInt64(v, fallback int64) int64 {
	if v <= 0 {
		return fallback
	}
	return v
}

func maxInt(v, fallback int) int {
	if v <= 0 {
		return fallback
	}
	return v
}
