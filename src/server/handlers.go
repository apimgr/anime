package server

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/apimgr/anime/src/common/i18n"
	"github.com/apimgr/anime/src/mode"
)

const defaultTermsContent = `## Acceptance

Using Anime Quotes API means accepting these terms; stop using the service if you do not agree.

## Acceptable use

No unlawful use, abuse of other people, or attempt to bypass rate limits or access controls. Do not test beyond the security policy at /server/security/policy.

## Liability

The service is provided as is, without warranty of any kind. To the extent the law allows, the operator is not liable for loss arising from its use.

## Changes

The terms may change; the current text on this page applies from the moment it is published.

## Governing law

The law of the place where the operator is established applies, unless the operator's own terms text names another.`

// handleRandomQuote returns a random anime quote
func (s *Server) handleRandomQuote(w http.ResponseWriter, r *http.Request) {
	quote := s.animeService.GetRandomQuote()
	respondJSON(w, http.StatusOK, quote)
}

// handleAllQuotes returns all anime quotes
func (s *Server) handleAllQuotes(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	for _, key := range []string{"q", "anime", "character"} {
		if len(query.Get(key)) > 256 {
			writeProblem(w, http.StatusBadRequest, "Query parameter is too long")
			return
		}
	}
	quotes := s.animeService.SearchQuotes(query.Get("q"), query.Get("anime"), query.Get("character"))
	respondJSON(w, http.StatusOK, quotes)
}

// handleHealth returns the health status
func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	uptime := time.Since(s.startTime)
	databaseStatus := s.checkDatabase(r)
	cacheStatus := s.checkCache(r.Context())
	status, httpStatus := "unhealthy", http.StatusServiceUnavailable
	if databaseStatus == "ok" {
		status, httpStatus = "healthy", http.StatusOK
	}
	if databaseStatus == "ok" && cacheStatus != "ok" {
		status = "degraded"
	}
	health := struct {
		Project struct {
			Name        string `json:"name"`
			Tagline     string `json:"tagline"`
			Description string `json:"description"`
		} `json:"project"`
		Status    string `json:"status"`
		Version   string `json:"version"`
		GoVersion string `json:"go_version"`
		Build     struct {
			Commit string `json:"commit"`
			Date   string `json:"date"`
		} `json:"build"`
		Uptime    string    `json:"uptime"`
		Mode      string    `json:"mode"`
		Timestamp time.Time `json:"timestamp"`
		Features  struct {
			Tor struct {
				Enabled  bool   `json:"enabled"`
				Running  bool   `json:"running"`
				Status   string `json:"status"`
				Hostname string `json:"hostname"`
			} `json:"tor"`
			I2P struct {
				Enabled  bool   `json:"enabled"`
				Running  bool   `json:"running"`
				Status   string `json:"status"`
				State    string `json:"state"`
				Hostname string `json:"hostname"`
				Provider string `json:"provider"`
			} `json:"i2p"`
			GeoIP bool `json:"geoip"`
		} `json:"features"`
		Checks struct {
			Database   string            `json:"database"`
			Cache      string            `json:"cache"`
			Disk       string            `json:"disk"`
			Tor        string            `json:"tor,omitempty"`
			I2P        string            `json:"i2p,omitempty"`
			Scheduler  string            `json:"scheduler"`
			Blocklists map[string]string `json:"blocklists,omitempty"`
			CVENVD     string            `json:"cve_nvd,omitempty"`
			TrivyDB    string            `json:"trivy_db,omitempty"`
		} `json:"checks"`
		Stats struct {
			RequestsTotal int64 `json:"requests_total"`
			Requests24h   int64 `json:"requests_24h"`
			ActiveConns   int64 `json:"active_connections"`
			QuotesTotal   int   `json:"quotes_total"`
		} `json:"stats"`
	}{Status: status, Version: Version, GoVersion: runtime.Version(), Uptime: uptime.String(), Mode: string(mode.GetCurrentAppMode()), Timestamp: time.Now().UTC()}
	health.Project.Name = "Anime Quotes API"
	health.Project.Tagline = "A public, read-only collection of anime quotes."
	health.Project.Description = "A full-stack application serving anime quotes from a curated collection through a public read-only API and browser interface."
	health.Build.Commit = CommitID
	health.Build.Date = BuildDate
	torEnabled, torRunning, torStatus, torHostname, i2pStatus := s.overlayHealth()
	health.Features.Tor.Enabled, health.Features.Tor.Running, health.Features.Tor.Status, health.Features.Tor.Hostname = torEnabled, torRunning, torStatus, torHostname
	health.Features.I2P.Enabled, health.Features.I2P.Running = i2pStatus.Enabled, i2pStatus.Running
	health.Features.I2P.Status, health.Features.I2P.State, health.Features.I2P.Hostname, health.Features.I2P.Provider = i2pStatus.HealthStatus, string(i2pStatus.State), i2pStatus.Hostname, i2pStatus.Provider
	health.Checks.Database = databaseStatus
	health.Checks.Cache = cacheStatus
	health.Checks.Disk = "ok"
	health.Checks.Tor, health.Checks.I2P = overlayCheck(torStatus), overlayCheck(i2pStatus.HealthStatus)
	health.Checks.Scheduler = "ok"
	health.Checks.Blocklists = make(map[string]string)
	for _, source := range s.blocklistStatuses() {
		health.Checks.Blocklists["blocklist_"+source.ID] = source.State
		if source.State == "error" || source.State == "degraded" {
			health.Status = "degraded"
			httpStatus = http.StatusOK
		}
	}
	health.Checks.CVENVD = datasetHealth(filepath.Join(s.securityDataDir, "cve"), "nvd.json", true)
	if s.trivyDataEnabled {
		health.Checks.TrivyDB = datasetHealth(filepath.Join(s.securityDataDir, "trivy"), "trivy.db", false)
	}
	if health.Checks.CVENVD != "ok" || (health.Checks.TrivyDB != "" && health.Checks.TrivyDB != "ok") {
		health.Status = "degraded"
	}
	if databaseStatus == "ok" && (torStatus == "unavailable" || i2pStatus.HealthStatus == "unavailable") {
		health.Status = "degraded"
		httpStatus = http.StatusOK
	}
	if cacheStatus != "ok" && databaseStatus == "ok" {
		health.Status = "degraded"
		httpStatus = http.StatusOK
	}
	health.Stats.QuotesTotal = s.animeService.GetTotalQuotes()
	health.Stats.ActiveConns = s.activeConns.Load()
	if s.requestStats != nil {
		health.Stats.RequestsTotal, health.Stats.Requests24h = s.requestStats.snapshot(time.Now())
	}
	writeHealthJSON(w, httpStatus, health)
}

func (s *Server) checkDatabase(r *http.Request) string {
	if s.database == nil || s.database.SQL == nil {
		s.notifyDatabaseError("database connection is unavailable", r)
		return "error"
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Second)
	defer cancel()
	if err := s.database.SQL.PingContext(ctx); err != nil {
		s.notifyDatabaseError(err.Error(), r)
		return "error"
	}
	s.databaseErrorMu.Lock()
	s.databaseErrorSince = time.Time{}
	s.databaseErrorMu.Unlock()
	return "ok"
}

func (s *Server) notifyDatabaseError(message string, r *http.Request) {
	s.databaseErrorMu.Lock()
	if !s.databaseErrorSince.IsZero() {
		s.databaseErrorMu.Unlock()
		return
	}
	s.databaseErrorSince = time.Now().UTC()
	since := s.databaseErrorSince
	s.databaseErrorMu.Unlock()
	if dsn := strings.TrimSpace(s.cfg.Server.Database.URL); dsn != "" {
		message = strings.ReplaceAll(message, dsn, "[redacted]")
	}
	fields := map[string]string{"error": message, "since": since.Format(time.RFC3339)}
	if r != nil {
		fields["ip"] = resolvedClientIP(r)
		fields["user_agent"] = r.UserAgent()
	}
	go func() {
		if err := s.SendOperatorEvent("database_error", "ERROR", "database connection problem", "database_error:"+since.Format(time.RFC3339), fields); err != nil {
			log.Printf("database error notification failed: %v", err)
		}
	}()
}

func torHealth() (enabled, running bool, status, hostname string) {
	return false, false, "disabled", ""
}

func writeHealthJSON(w http.ResponseWriter, status int, value interface{}) {
	body, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		writeProblem(w, http.StatusInternalServerError, "health response unavailable")
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write(append(body, '\n'))
}

// handleStats returns statistics
func (s *Server) handleStats(w http.ResponseWriter, r *http.Request) {
	uptime := time.Since(s.startTime)
	requestsTotal, requests24h := s.requestStats.snapshot(time.Now())
	stats := map[string]interface{}{
		"totalQuotes":        s.animeService.GetTotalQuotes(),
		"requests_total":     requestsTotal,
		"requests_24h":       requests24h,
		"active_connections": s.activeConns.Load(),
		"uptime":             uptime.String(),
		"goVersion":          runtime.Version(),
		"platform":           fmt.Sprintf("%s/%s", runtime.GOOS, runtime.GOARCH),
		"theme":              s.cfg.WebUI.Theme,
	}
	respondJSON(w, http.StatusOK, stats)
}

// handleHome renders the localized homepage contract.
func (s *Server) handleHome(w http.ResponseWriter, r *http.Request) {
	homepage, err := buildHomepage(s.resolvedLanguage(r), s.animeService.GetTotalQuotes(), homepageBaseURL(r, s.cfg.Server.BaseURL))
	if err != nil {
		http.Error(w, "homepage unavailable", http.StatusInternalServerError)
		return
	}
	data := map[string]interface{}{
		"Title":           homepage.Title,
		"ContentTemplate": "home-content",
		"Description":     homepage.Description,
		"Page":            "home",
		"Homepage":        homepage,
		"Version":         Version,
	}

	if err := s.renderPage(w, r, data); err != nil {
		log.Printf("Error rendering template: %v", err)
	}
}

func (s *Server) handleHomepageAPI(w http.ResponseWriter, r *http.Request) {
	homepage, err := buildHomepage(s.resolvedLanguage(r), s.animeService.GetTotalQuotes(), homepageBaseURL(r, s.cfg.Server.BaseURL))
	if err != nil {
		http.Error(w, "homepage unavailable", http.StatusInternalServerError)
		return
	}
	respondJSON(w, http.StatusOK, homepage)
}

// Text format handlers (.txt extension)

// handleRandomQuoteText returns a random quote as plain text
func (s *Server) handleRandomQuoteText(w http.ResponseWriter, r *http.Request) {
	quote := s.animeService.GetRandomQuote()
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")

	var sb strings.Builder
	if q, ok := quote.(map[string]interface{}); ok {
		sb.WriteString("Quote: " + fmt.Sprint(q["quote"]) + "\n")
		sb.WriteString("Character: " + fmt.Sprint(q["character"]) + "\n")
		sb.WriteString("Anime: " + fmt.Sprint(q["anime"]) + "\n")
	} else {
		_, _ = fmt.Fprint(&sb, quote)
	}
	_, _ = w.Write([]byte(sb.String()))
}

// handleAllQuotesText returns all quotes as plain text
func (s *Server) handleAllQuotesText(w http.ResponseWriter, r *http.Request) {
	quotes := s.animeService.GetAllQuotes()
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")

	var sb strings.Builder
	sb.WriteString("Total Quotes: " + strconv.Itoa(s.animeService.GetTotalQuotes()) + "\n")
	sb.WriteString("---\n")

	if quotesSlice, ok := quotes.([]interface{}); ok {
		for i, q := range quotesSlice {
			if quote, ok := q.(map[string]interface{}); ok {
				sb.WriteString("\n[" + strconv.Itoa(i+1) + "]\n")
				sb.WriteString("Quote: " + fmt.Sprint(quote["quote"]) + "\n")
				sb.WriteString("Character: " + fmt.Sprint(quote["character"]) + "\n")
				sb.WriteString("Anime: " + fmt.Sprint(quote["anime"]) + "\n")
			}
		}
	}
	_, _ = w.Write([]byte(sb.String()))
}

// handleHealthText returns health status as plain text
func (s *Server) handleHealthText(w http.ResponseWriter, r *http.Request) {
	uptime := time.Since(s.startTime)
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	databaseStatus := s.checkDatabase(r)
	cacheStatus := s.checkCache(r.Context())
	status := "healthy"
	if databaseStatus != "ok" {
		status, databaseStatus = "unhealthy", "error"
		w.WriteHeader(http.StatusServiceUnavailable)
	} else if cacheStatus != "ok" {
		status = "degraded"
	}
	requestsTotal, requests24h := int64(0), int64(0)
	if s.requestStats != nil {
		requestsTotal, requests24h = s.requestStats.snapshot(time.Now())
	}

	var sb strings.Builder
	sb.WriteString("project.name: Anime Quotes API\n")
	sb.WriteString("project.description: A public read-only anime quote collection and browser interface.\n")
	sb.WriteString("status: " + status + "\n")
	sb.WriteString("version: " + Version + "\n")
	sb.WriteString("go_version: " + runtime.Version() + "\n")
	sb.WriteString("build.commit: " + CommitID + "\n")
	sb.WriteString("build.date: " + BuildDate + "\n")
	sb.WriteString("uptime: " + uptime.String() + "\n")
	sb.WriteString("mode: " + string(mode.GetCurrentAppMode()) + "\n")
	sb.WriteString("timestamp: " + time.Now().UTC().Format(time.RFC3339) + "\n")
	torEnabled, torRunning, torStatus, torHostname, i2pStatus := s.overlayHealth()
	sb.WriteString("features.tor.enabled: " + strconv.FormatBool(torEnabled) + "\nfeatures.tor.running: " + strconv.FormatBool(torRunning) + "\nfeatures.tor.status: " + torStatus + "\n")
	if torRunning {
		sb.WriteString("features.tor.hostname: " + torHostname + "\n")
	}
	sb.WriteString("features.i2p.enabled: " + strconv.FormatBool(i2pStatus.Enabled) + "\nfeatures.i2p.running: " + strconv.FormatBool(i2pStatus.Running) + "\nfeatures.i2p.state: " + string(i2pStatus.State) + "\nfeatures.i2p.status: " + i2pStatus.HealthStatus + "\n")
	if i2pStatus.Running {
		sb.WriteString("features.i2p.hostname: " + i2pStatus.Hostname + "\nfeatures.i2p.provider: " + i2pStatus.Provider + "\n")
	}
	sb.WriteString("features.geoip: " + strconv.FormatBool(bool(s.cfg.Server.GeoIP.Enabled)) + "\n")
	sb.WriteString("checks.database: " + databaseStatus + "\nchecks.cache: " + cacheStatus + "\nchecks.disk: ok\n")
	if check := overlayCheck(torStatus); check != "" {
		sb.WriteString("checks.tor: " + check + "\n")
	}
	if check := overlayCheck(i2pStatus.HealthStatus); check != "" {
		sb.WriteString("checks.i2p: " + check + "\n")
	}
	for _, source := range s.blocklistStatuses() {
		sb.WriteString("checks.blocklist_" + source.ID + ": " + source.State + "\n")
	}
	sb.WriteString("checks.cve_nvd: " + datasetHealth(filepath.Join(s.securityDataDir, "cve"), "nvd.json", true) + "\n")
	if s.trivyDataEnabled {
		sb.WriteString("checks.trivy_db: " + datasetHealth(filepath.Join(s.securityDataDir, "trivy"), "trivy.db", false) + "\n")
	}
	sb.WriteString("checks.scheduler: ok\n")
	sb.WriteString("stats.requests_total: " + strconv.FormatInt(requestsTotal, 10) + "\nstats.requests_24h: " + strconv.FormatInt(requests24h, 10) + "\nstats.active_connections: " + strconv.FormatInt(s.activeConns.Load(), 10) + "\nstats.quotes_total: " + strconv.Itoa(s.animeService.GetTotalQuotes()) + "\n")
	_, _ = w.Write([]byte(sb.String()))
}

func overlayCheck(status string) string {
	switch status {
	case "starting", "healthy":
		return "ok"
	case "unavailable":
		return "degraded"
	default:
		return ""
	}
}

// handleStatsText returns statistics as plain text
func (s *Server) handleStatsText(w http.ResponseWriter, r *http.Request) {
	uptime := time.Since(s.startTime)
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")

	var sb strings.Builder
	sb.WriteString("Total Quotes: " + strconv.Itoa(s.animeService.GetTotalQuotes()) + "\n")
	sb.WriteString("Uptime: " + uptime.String() + "\n")
	sb.WriteString("Go Version: " + runtime.Version() + "\n")
	sb.WriteString("Platform: " + runtime.GOOS + "/" + runtime.GOARCH + "\n")
	sb.WriteString("Theme: " + s.cfg.WebUI.Theme + "\n")
	_, _ = w.Write([]byte(sb.String()))
}

// respondJSON sends a JSON response
func respondJSON(w http.ResponseWriter, status int, data interface{}) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(map[string]interface{}{"ok": true, "data": data}); err != nil {
		log.Printf("Error encoding JSON response: %v", err)
	}
}

func (s *Server) loggingMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		capture := &accessResponseWriter{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(capture, r)
		if isSuccessfulHealthRequest(r, capture.status, s.cfg.Server.BaseURL) {
			return
		}
		s.writeAccessRecord(r, capture, start)
		source := ""
		if isMCPRoute(r.URL.Path) || isMCPSource(r) {
			source = " source=mcp"
		}
		log.Printf(
			"%s %s %s%s",
			r.Method,
			sanitizeRequestURI(r.RequestURI),
			time.Since(start),
			source,
		)
	})
}

type accessResponseWriter struct {
	http.ResponseWriter
	status      int
	size        int
	wroteHeader bool
}

func (w *accessResponseWriter) WriteHeader(status int) {
	if w.wroteHeader {
		return
	}
	w.status = status
	w.wroteHeader = true
	w.ResponseWriter.WriteHeader(status)
}

func (w *accessResponseWriter) Write(body []byte) (int, error) {
	if !w.wroteHeader {
		w.ResponseWriter.WriteHeader(http.StatusOK)
		w.wroteHeader = true
	}
	written, err := w.ResponseWriter.Write(body)
	w.size += written
	return written, err
}

func (w *accessResponseWriter) Flush() {
	if !w.wroteHeader {
		w.ResponseWriter.WriteHeader(http.StatusOK)
		w.wroteHeader = true
	}
	if flusher, ok := w.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

func (w *accessResponseWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	hijacker, ok := w.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, http.ErrNotSupported
	}
	w.status = http.StatusSwitchingProtocols
	w.wroteHeader = true
	return hijacker.Hijack()
}

func (w *accessResponseWriter) Push(target string, options *http.PushOptions) error {
	if pusher, ok := w.ResponseWriter.(http.Pusher); ok {
		return pusher.Push(target, options)
	}
	return http.ErrNotSupported
}

func (w *accessResponseWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

func isSuccessfulHealthRequest(r *http.Request, status int, baseURL string) bool {
	if status < http.StatusOK || status >= http.StatusMultipleChoices || r.Method != http.MethodGet {
		return false
	}
	path := r.URL.Path
	if prefix := strings.TrimRight(baseURL, "/"); prefix != "" && strings.HasPrefix(path, prefix+"/") {
		path = strings.TrimPrefix(path, prefix)
	}
	if path == "/server/healthz" || path == "/healthz" || path == "/api/healthz" {
		return true
	}
	parts := strings.Split(path, "/")
	return len(parts) == 5 && parts[1] == "api" && parts[2] != "" && parts[3] == "server" && parts[4] == "healthz"
}

func (s *Server) writeAccessRecord(r *http.Request, response *accessResponseWriter, started time.Time) {
	s.accessLogMu.Lock()
	defer s.accessLogMu.Unlock()
	if s.accessLogWriter == nil {
		return
	}
	path := sanitizeRequestURI(r.RequestURI)
	entry := struct {
		IP     string `json:"ip"`
		Time   string `json:"time"`
		Method string `json:"method"`
		Path   string `json:"path"`
		Status int    `json:"status"`
		Size   int    `json:"size"`
		UA     string `json:"ua"`
	}{clientIP(r), started.UTC().Format(time.RFC3339), r.Method, path, response.status, response.size, r.UserAgent()}
	var line string
	switch s.accessLogFormat {
	case "json":
		data, err := json.Marshal(entry)
		if err != nil {
			log.Printf("encode access log entry failed: %v", err)
			return
		}
		line = string(data)
	case "nginx":
		line = fmt.Sprintf("%s - - [%s] %s %d %d", entry.IP, started.Format("02/Jan/2006:15:04:05 -0700"), strconv.Quote(r.Method+" "+path+" "+r.Proto), entry.Status, entry.Size)
	default:
		line = fmt.Sprintf("%s - - [%s] %s %d %d %s %s", entry.IP, started.Format("02/Jan/2006:15:04:05 -0700"), strconv.Quote(r.Method+" "+path+" "+r.Proto), entry.Status, entry.Size, strconv.Quote(r.Referer()), strconv.Quote(entry.UA))
	}
	if _, err := fmt.Fprintln(s.accessLogWriter, line); err != nil {
		log.Printf("write access log failed: %v", err)
	}
}

func sanitizeRequestURI(requestURI string) string {
	parsed, err := url.ParseRequestURI(requestURI)
	if err != nil {
		return "[invalid request URI]"
	}
	query := parsed.Query()
	for key := range query {
		switch strings.ToLower(key) {
		case "token", "session", "code", "key", "password", "secret", "auth", "pwd", "api_key", "apikey", "access_token", "refresh_token":
			query.Del(key)
		}
	}
	parsed.RawQuery = query.Encode()
	return parsed.RequestURI()
}

// handleQuotesPage renders the searchable quote collection without requiring JavaScript.
func (s *Server) handleQuotesPage(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	for _, key := range []string{"q", "anime", "character"} {
		if len(query.Get(key)) > 256 {
			s.renderStatusError(w, r, http.StatusBadRequest)
			return
		}
	}
	quotes := s.animeService.SearchQuotes(query.Get("q"), query.Get("anime"), query.Get("character"))
	if wantsJSON(r) {
		respondJSON(w, http.StatusOK, quotes)
		return
	}
	quoteRows := make([]map[string]string, 0, len(quotes))
	for _, quote := range quotes {
		quoteRows = append(quoteRows, map[string]string{
			"ID":    stableQuoteID(quote.Anime, quote.Character, quote.Quote),
			"Anime": quote.Anime, "Character": quote.Character, "Quote": quote.Quote,
		})
	}
	data := map[string]interface{}{
		"Title": i18n.Translate(s.resolvedLanguage(r), "quotes_page.title"), "Description": i18n.Translate(s.resolvedLanguage(r), "quotes_page.description"),
		"ContentTemplate": "quotes-content", "Page": "quotes", "Version": Version,
		"Query": query.Get("q"), "Anime": query.Get("anime"), "Character": query.Get("character"), "Quotes": quoteRows,
	}
	if err := s.renderPage(w, r, data); err != nil {
		log.Printf("Error rendering quotes page: %v", err)
	}
}

// handleInfoPage renders the public informational pages specified in IDEA.md.
func (s *Server) handleInfoPage(w http.ResponseWriter, r *http.Request) {
	pageKeys := map[string]string{"/server/about": "about", "/server/help": "help", "/server/privacy": "privacy", "/server/terms": "terms"}
	pageKey, ok := pageKeys[r.URL.Path]
	if !ok {
		s.renderStatusError(w, r, http.StatusNotFound)
		return
	}
	language := s.resolvedLanguage(r)
	data := map[string]interface{}{
		"Title": i18n.Translate(language, "info.page_titles."+pageKey), "Page": pageKey, "ContentTemplate": "info-content",
		"Description": i18n.Translate(language, "info.about.intro"),
		"Version":     Version, "CommitID": CommitID, "BuildDate": BuildDate,
		"TotalQuotes": s.animeService.GetTotalQuotes(), "ServerURL": s.getServerURL(r),
		"TorEnabled": false, "TorHostname": "", "TorStatus": "disabled", "TorRunning": false,
		"I2PStatus": "disabled", "I2PEnabled": false, "I2PRunning": false, "I2PHostname": "", "I2PProvider": "none",
		"Pages": registeredServerPages("help", s.resolvedLanguage(r)),
	}
	torEnabled, torRunning, torStatus, torHostname, i2pStatus := s.overlayHealth()
	data["TorEnabled"], data["TorRunning"], data["TorStatus"], data["TorHostname"] = torEnabled, torRunning, torStatus, torHostname
	data["I2PStatus"], data["I2PEnabled"], data["I2PRunning"], data["I2PHostname"], data["I2PProvider"] = i2pStatus.HealthStatus, i2pStatus.Enabled, i2pStatus.Running, i2pStatus.Hostname, i2pStatus.Provider
	if strings.TrimPrefix(r.URL.Path, "/server/") == "privacy" {
		privacy := s.cfg.Server.Privacy
		defaults := map[string]string{
			"retention":   "Quote data is embedded in the application. Browser preferences remain in first-party cookies. Operational log retention is controlled by the operator's deployment configuration.",
			"essential":   "Required for browser form security and service operation.",
			"preferences": "Remember theme and language choices in this browser.",
		}
		data["DataSold"] = privacy.Data.Sold
		data["DataStoredOnServer"] = privacy.Data.StoredOnServer
		data["PrivacyRetention"] = privacy.Retention.Period
		if privacy.Retention.Period == defaults["retention"] {
			data["PrivacyRetention"] = i18n.Translate(language, "info.privacy.defaults.retention")
		}
		data["EssentialCookieDescription"] = privacy.Cookies.Essential.Description
		if privacy.Cookies.Essential.Description == defaults["essential"] {
			data["EssentialCookieDescription"] = i18n.Translate(language, "info.privacy.defaults.essential")
		}
		data["PreferenceCookieDescription"] = privacy.Cookies.Preferences.Description
		if privacy.Cookies.Preferences.Description == defaults["preferences"] {
			data["PreferenceCookieDescription"] = i18n.Translate(language, "info.privacy.defaults.preferences")
		}
		analyticsDescription := analyticsCookieDescription(privacy.Cookies.Analytics, privacy.Data.Sold)
		data["AnalyticsCookieDescription"] = analyticsDescription
		defaultAnalytics := "Analytics tracking is not configured for this service. "
		if privacy.Data.Sold {
			defaultAnalytics += "Analytics data may be shared with third parties."
		} else {
			defaultAnalytics += "Analytics data is anonymized and never sold."
		}
		if analyticsDescription == defaultAnalytics {
			key := "info.privacy.defaults.analytics_not_sold"
			if privacy.Data.Sold {
				key = "info.privacy.defaults.analytics_sold"
			}
			data["AnalyticsCookieDescription"] = i18n.Translate(language, key)
		}
		data["ThirdPartyServices"] = privacy.ThirdParty.Services
		data["DPOName"], data["DPOEmail"] = s.dpoContact()
	}
	if err := s.renderPage(w, r, data); err != nil {
		log.Printf("Error rendering informational page: %v", err)
	}
}

func (s *Server) handleInfoJSON(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		writeProblem(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if r.URL.Path == "/api/v1/server/privacy" {
		respondJSON(w, http.StatusOK, privacyAPIData(r, s))
		return
	}
	content := map[string]string{
		"/api/v1/server/about":   "A public, read-only browser and API for an embedded collection of anime quotes.",
		"/api/v1/server/help":    "Browse quotes at /quotes. GET /api/v1/random returns one quote. GET /api/v1/quotes supports q, anime, and character filters. REST and GraphQL documentation are available at /server/docs/swagger and /server/docs/graphql.",
		"/api/v1/server/privacy": "The service has no visitor accounts or profiles. Search terms are present in request URLs and may appear in request logs. Theme, language, and consent choices are stored in first-party cookies.",
		"/api/v1/server/terms":   defaultTermsContent,
	}
	_, torRunning, _, torHostname, i2pStatus := s.overlayHealth()
	if torRunning {
		content["/api/v1/server/help"] += " Tor access is available at http://" + torHostname + "."
	}
	if i2pStatus.Running {
		content["/api/v1/server/help"] += " I2P access is available at http://" + i2pStatus.Hostname + "."
	}
	value, ok := content[r.URL.Path]
	if !ok {
		s.renderStatusError(w, r, http.StatusNotFound)
		return
	}
	page := strings.TrimPrefix(r.URL.Path, "/api/v1/server/")
	format := "markdown"
	if page == "terms" {
		if custom := s.operatorHTML(r, "terms"); custom != "" {
			value = string(custom)
			format = "html"
		}
	}
	titles := map[string]string{"about": "About", "help": "Help", "privacy": "Privacy", "terms": "Terms of Service"}
	data := map[string]interface{}{"title": titles[page], "content": value, "format": format}
	if page == "about" {
		data["operator_content"] = string(s.operatorHTML(r, "about"))
	}
	if page == "help" {
		data["pages"] = helpPageAPIEntries(s.resolvedLanguage(r))
	}
	respondJSON(w, http.StatusOK, data)
}

func (s *Server) dpoContact() (string, string) {
	name := strings.TrimSpace(s.cfg.Server.Contact.DPO.Name)
	email := strings.TrimSpace(s.cfg.Server.Contact.DPO.Email)
	if email == "" {
		email = strings.TrimSpace(s.cfg.Server.Contact.General.Email)
	}
	return name, email
}

func (s *Server) handleDPOPage(w http.ResponseWriter, r *http.Request) {
	name, email := s.dpoContact()
	data := map[string]interface{}{
		"Title": "Data Protection Officer", "Description": "Privacy contact information for Anime Quotes.",
		"Page": "dpo", "ContentTemplate": "info-content", "Version": Version,
		"DPOName": name, "DPOEmail": email,
	}
	if err := s.renderPage(w, r, data); err != nil {
		log.Printf("Error rendering DPO page: %v", err)
	}
}

func (s *Server) handleDPOJSON(w http.ResponseWriter, r *http.Request) {
	name, email := s.dpoContact()
	respondJSON(w, http.StatusOK, map[string]string{
		"name": name, "email": email, "privacy_url": requestOrigin(r) + "/server/privacy",
	})
}

// writeProblem returns a compact RFC 7807 error response for invalid API input.
func writeProblem(w http.ResponseWriter, status int, detail string) {
	w.Header().Set("Content-Type", "application/problem+json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]interface{}{"type": "about:blank", "title": http.StatusText(status), "status": status, "detail": detail})
}
