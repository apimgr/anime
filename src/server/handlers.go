package server

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/apimgr/anime/src/common/i18n"
)

type orderedHealthChecks struct {
	Database  string
	Cache     string
	Disk      string
	Scheduler string
	Tor       string
	I2P       string
	Datasets  map[string]string
	Order     []string
}

func (checks orderedHealthChecks) MarshalJSON() ([]byte, error) {
	var output bytes.Buffer
	output.WriteByte('{')
	first := true
	appendField := func(key string, value string) error {
		if !first {
			output.WriteByte(',')
		}
		first = false
		encodedKey, err := json.Marshal(key)
		if err != nil {
			return err
		}
		encodedValue, err := json.Marshal(value)
		if err != nil {
			return err
		}
		output.Write(encodedKey)
		output.WriteByte(':')
		output.Write(encodedValue)
		return nil
	}
	for _, field := range []struct{ key, value string }{
		{"database", checks.Database}, {"cache", checks.Cache}, {"disk", checks.Disk}, {"scheduler", checks.Scheduler},
	} {
		if err := appendField(field.key, field.value); err != nil {
			return nil, err
		}
	}
	if checks.Tor != "" {
		if err := appendField("tor", checks.Tor); err != nil {
			return nil, err
		}
	}
	if checks.I2P != "" {
		if err := appendField("i2p", checks.I2P); err != nil {
			return nil, err
		}
	}
	for _, key := range checks.Order {
		if err := appendField(key, checks.Datasets[key]); err != nil {
			return nil, err
		}
	}
	output.WriteByte('}')
	return output.Bytes(), nil
}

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
	coreChecks := s.cachedCoreHealth()
	databaseStatus, cacheStatus := coreChecks.database, coreChecks.cache
	status, httpStatus := healthStatusFromSnapshot(coreChecks)
	health := struct {
		Project struct {
			Name        string `json:"name"`
			Tagline     string `json:"tagline"`
			Description string `json:"description"`
		} `json:"project"`
		Status          string             `json:"status"`
		PendingRestart  *bool              `json:"pending_restart,omitempty"`
		RestartReasons  []string           `json:"restart_reason,omitempty"`
		DegradedReasons []string           `json:"degraded_reasons,omitempty"`
		Maintenance     *healthMaintenance `json:"maintenance,omitempty"`
		Version         string             `json:"version"`
		GoVersion       string             `json:"go_version"`
		Build           struct {
			Commit string `json:"commit"`
			Date   string `json:"date"`
		} `json:"build"`
		Uptime     string    `json:"uptime"`
		Mode       string    `json:"mode"`
		DBType     string    `json:"db_type"`
		DBLocality string    `json:"db_locality"`
		Timestamp  time.Time `json:"timestamp"`
		Features   struct {
			Tor struct {
				Enabled  bool   `json:"enabled"`
				Running  bool   `json:"running"`
				State    string `json:"state"`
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
			GeoIP string `json:"geoip"`
			Cache struct {
				Fallback bool `json:"fallback"`
			} `json:"cache"`
		} `json:"features"`
		Checks orderedHealthChecks `json:"checks"`
		Stats  struct {
			RequestsTotal int64 `json:"requests_total"`
			Requests24h   int64 `json:"requests_24h"`
			ActiveConns   int64 `json:"active_connections"`
		} `json:"stats"`
	}{Status: status, Version: Version, GoVersion: runtime.Version(), Uptime: coreChecks.uptime, Mode: coreChecks.mode, DBType: coreChecks.databaseType, DBLocality: coreChecks.databaseLocality, Timestamp: coreChecks.timestamp.UTC().Truncate(time.Second)}
	if coreChecks.pendingRestart {
		pendingRestart := true
		health.PendingRestart = &pendingRestart
		health.RestartReasons = append([]string(nil), coreChecks.restartReasons...)
	}
	if status == "degraded" && len(coreChecks.degradedReasons) > 0 {
		health.DegradedReasons = append([]string(nil), coreChecks.degradedReasons...)
	}
	if status == "maintenance" {
		maintenance := cloneHealthMaintenance(coreChecks.maintenanceInfo)
		maintenance.Message = i18n.Translate(s.resolvedLanguage(r), maintenance.Message)
		health.Maintenance = &maintenance
	}
	health.Project.Name, health.Project.Tagline, health.Project.Description = s.healthProjectInfo()
	health.Build.Commit = CommitID
	health.Build.Date = BuildDate
	health.Features.Tor.Enabled, health.Features.Tor.Running = coreChecks.torEnabled, coreChecks.torRunning
	health.Features.Tor.State, health.Features.Tor.Status, health.Features.Tor.Hostname = coreChecks.torState, coreChecks.torStatus, coreChecks.torHostname
	health.Features.I2P.Enabled, health.Features.I2P.Running = coreChecks.i2pEnabled, coreChecks.i2pRunning
	health.Features.I2P.Status, health.Features.I2P.State, health.Features.I2P.Hostname, health.Features.I2P.Provider = coreChecks.i2pStatus, coreChecks.i2pState, coreChecks.i2pHostname, coreChecks.i2pProvider
	health.Checks = orderedHealthChecks{
		Database: databaseStatus, Cache: cacheStatus, Disk: coreChecks.disk, Scheduler: coreChecks.scheduler,
		Tor: overlayCheck(coreChecks.torStatus), I2P: overlayCheck(coreChecks.i2pStatus),
		Datasets: coreChecks.datasets, Order: coreChecks.datasetOrder,
	}
	health.Features.GeoIP = "active"
	health.Features.Cache.Fallback = coreChecks.cacheFallback
	health.Status = status
	health.Stats.ActiveConns = s.activeConns.Load()
	health.Stats.RequestsTotal, health.Stats.Requests24h = coreChecks.requestsTotal, coreChecks.requests24h
	writeHealthJSON(w, httpStatus, health)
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
	if acceptsMediaType(r.Header.Get("Accept"), "application/json") {
		respondJSON(w, http.StatusOK, homepage)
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
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	coreChecks := s.cachedCoreHealth()
	databaseStatus, cacheStatus := coreChecks.database, coreChecks.cache
	status, httpStatus := healthStatusFromSnapshot(coreChecks)
	var sb strings.Builder
	sb.WriteString("project.name: Anime Quotes API\n")
	sb.WriteString("project.description: A public read-only anime quote collection and browser interface.\n")
	sb.WriteString("status: " + status + "\n")
	if status == "degraded" && len(coreChecks.degradedReasons) > 0 {
		sb.WriteString("degraded_reasons: " + strings.Join(coreChecks.degradedReasons, ", ") + "\n")
	}
	if status == "maintenance" {
		maintenance := cloneHealthMaintenance(coreChecks.maintenanceInfo)
		sb.WriteString("maintenance.reason: " + maintenance.Reason + "\n")
		sb.WriteString("maintenance.message: " + i18n.Translate(s.resolvedLanguage(r), maintenance.Message) + "\n")
		sb.WriteString("maintenance.since: " + maintenance.Since.UTC().Format(time.RFC3339) + "\n")
		_, _ = fmt.Fprintf(&sb, "maintenance.self_healing.enabled: %t\nmaintenance.self_healing.exhausted: %t\nmaintenance.self_healing.attempts: %d\n", maintenance.SelfHealing.Enabled, maintenance.SelfHealing.Exhausted, maintenance.SelfHealing.Attempts)
		if maintenance.SelfHealing.LastAttempt == nil {
			sb.WriteString("maintenance.self_healing.last_attempt: null\n")
		} else {
			sb.WriteString("maintenance.self_healing.last_attempt: " + maintenance.SelfHealing.LastAttempt.UTC().Format(time.RFC3339) + "\n")
		}
		if maintenance.SelfHealing.NextAttempt == nil {
			sb.WriteString("maintenance.self_healing.next_attempt: null\n")
		} else {
			sb.WriteString("maintenance.self_healing.next_attempt: " + maintenance.SelfHealing.NextAttempt.UTC().Format(time.RFC3339) + "\n")
		}
	}
	if coreChecks.pendingRestart {
		sb.WriteString("pending_restart: true\n")
		for _, reason := range coreChecks.restartReasons {
			sb.WriteString("restart_reason: " + reason + "\n")
		}
	}
	sb.WriteString("version: " + Version + "\n")
	sb.WriteString("go_version: " + runtime.Version() + "\n")
	sb.WriteString("build.commit: " + CommitID + "\n")
	sb.WriteString("build.date: " + BuildDate + "\n")
	sb.WriteString("uptime: " + coreChecks.uptime + "\n")
	sb.WriteString("mode: " + coreChecks.mode + "\n")
	sb.WriteString("timestamp: " + coreChecks.timestamp.Format(time.RFC3339) + "\n")
	torFeature := "features.tor: " + coreChecks.torStatus
	if coreChecks.torRunning && coreChecks.torHostname != "" {
		torFeature += " " + coreChecks.torHostname
	}
	torFeature += " state=" + coreChecks.torState
	sb.WriteString(torFeature + "\n")
	i2pFeature := "features.i2p: " + coreChecks.i2pStatus
	if coreChecks.i2pRunning && coreChecks.i2pHostname != "" {
		i2pFeature += " " + coreChecks.i2pHostname
	}
	i2pFeature += " provider=" + coreChecks.i2pProvider + " state=" + coreChecks.i2pState
	sb.WriteString(i2pFeature + "\n")
	sb.WriteString("features.geoip: active\n")
	sb.WriteString("checks.database: " + databaseStatus + "\nchecks.cache: " + cacheStatus + "\nchecks.disk: " + coreChecks.disk + "\nchecks.scheduler: " + coreChecks.scheduler + "\n")
	if check := overlayCheck(coreChecks.torStatus); check != "" {
		sb.WriteString("checks.tor: " + check + "\n")
	}
	if check := overlayCheck(coreChecks.i2pStatus); check != "" {
		sb.WriteString("checks.i2p: " + check + "\n")
	}
	for _, key := range coreChecks.datasetOrder {
		sb.WriteString("checks." + key + ": " + coreChecks.datasets[key] + "\n")
	}
	w.WriteHeader(httpStatus)
	sb.WriteString("stats.requests_total: " + strconv.FormatInt(coreChecks.requestsTotal, 10) + "\nstats.requests_24h: " + strconv.FormatInt(coreChecks.requests24h, 10) + "\nstats.active_connections: " + strconv.FormatInt(s.activeConns.Load(), 10) + "\n")
	_, _ = w.Write([]byte(sb.String()))
}

func (s *Server) maintenanceMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.maintenance.Load() || r.Method == http.MethodGet || r.Method == http.MethodHead || r.Method == http.MethodOptions || strings.Contains(r.URL.Path, "/healthz") {
			next.ServeHTTP(w, r)
			return
		}
		checks := s.cachedCoreHealth()
		info := checks.maintenanceInfo
		interval := 30 * time.Second
		if s.cfg != nil {
			if configured, err := time.ParseDuration(s.cfg.Server.Maintenance.SelfHealing.RetryInterval); err == nil && configured > 0 {
				interval = configured
			}
		}
		w.Header().Set("Retry-After", strconv.FormatInt(int64(interval.Seconds()), 10))
		w.Header().Set("X-Maintenance-Mode", "true")
		w.Header().Set("X-Maintenance-Reason", info.Reason)
		if wantsJSON(r) {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(http.StatusServiceUnavailable)
			_ = json.NewEncoder(w).Encode(map[string]interface{}{"ok": false, "error": "MAINTENANCE", "message": i18n.Translate(s.resolvedLanguage(r), "errors.service_unavailable"), "details": map[string]interface{}{"reason": info.Reason, "self_healing": info.SelfHealing.Enabled}})
			return
		}
		writeFallbackError(w, r, http.StatusServiceUnavailable)
	})
}

func plainTextHealthClient(userAgent string) bool {
	userAgent = strings.ToLower(userAgent)
	return strings.HasPrefix(userAgent, "curl/") || strings.HasPrefix(userAgent, "wget/") || strings.HasPrefix(userAgent, "httpie/")
}

func (s *Server) healthProjectInfo() (string, string, string) {
	name := "Anime Quotes API"
	tagline := "A public, read-only collection of anime quotes."
	description := "A full-stack application serving anime quotes from a curated collection through a public read-only API and browser interface."
	if s.cfg != nil {
		branding := s.cfg.Server.Branding
		if value := strings.TrimSpace(branding.Title); value != "" {
			name = value
		}
		if value := strings.TrimSpace(branding.Tagline); value != "" {
			tagline = value
		}
		if value := strings.TrimSpace(branding.Description); value != "" {
			description = value
		}
	}
	return name, tagline, description
}

func (s *Server) handleHealthFrontendText(w http.ResponseWriter, r *http.Request) {
	checks := s.cachedCoreHealth()
	status, httpStatus := healthStatusFromSnapshot(checks)
	language := s.resolvedLanguage(r)
	label := func(key, fallback string) string {
		translated := i18n.Translate(language, "info.health."+key)
		if translated == "info.health."+key {
			return fallback
		}
		return translated
	}
	value := func(key string) string {
		translated := i18n.Translate(language, "info.health.states."+key)
		if translated == "info.health.states."+key {
			return key
		}
		return translated
	}
	featureLabel := func(key, fallback string) string {
		translated := i18n.Translate(language, "health.feature."+key)
		if translated == "health.feature."+key {
			return fallback
		}
		return translated
	}
	var output strings.Builder
	name, tagline, _ := s.healthProjectInfo()
	output.WriteString(name + " - " + tagline + "\n\n")
	_, _ = fmt.Fprintf(&output, "%-22s %s\n", label("status", "Status")+":", value(status))
	if status == "degraded" && len(checks.degradedReasons) > 0 {
		output.WriteString(label("degraded_reasons_title", "Degraded reasons") + ":\n")
		for _, reason := range checks.degradedReasons {
			output.WriteString("  " + i18n.Translate(language, "health.degraded_reasons."+reason) + "\n")
		}
	}
	_, _ = fmt.Fprintf(&output, "%-22s %s\n", label("version", "Version")+":", Version)
	_, _ = fmt.Fprintf(&output, "%-22s %s (%s)\n", label("commit", "Build")+":", CommitID, s.humanHealthTimestamp(r, BuildDate, language))
	_, _ = fmt.Fprintf(&output, "%-22s %s\n", label("go_version", "Go")+":", runtime.Version())
	_, _ = fmt.Fprintf(&output, "%-22s %s\n", label("uptime", "Uptime")+":", humanHealthUptime(checks.uptime, language))
	_, _ = fmt.Fprintf(&output, "%-22s %s\n", label("mode", "Mode")+":", checks.mode)
	_, _ = fmt.Fprintf(&output, "%-22s %s (%s)\n", label("database", "Database")+":", checks.databaseType, checks.databaseLocality)
	_, _ = fmt.Fprintf(&output, "%-22s %s\n\n", label("timestamp", "Checked")+":", s.humanHealthTimestamp(r, checks.timestamp.Format(time.RFC3339), language))
	if checks.maintenance {
		maintenance := checks.maintenanceInfo
		output.WriteString(value("maintenance") + ": " + i18n.Translate(language, maintenance.Message) + "\n")
		output.WriteString("  " + label("reason", "Reason") + ": " + maintenance.Reason + "\n")
		output.WriteString("  " + label("since", "Since") + ": " + s.humanHealthTimestamp(r, maintenance.Since.Format(time.RFC3339), language) + "\n")
		healingEnabled := i18n.Translate(language, "info.health."+map[bool]string{true: "enabled", false: "disabled"}[maintenance.SelfHealing.Enabled])
		healingExhausted := i18n.Translate(language, "info.health.states."+map[bool]string{true: "yes", false: "no"}[maintenance.SelfHealing.Exhausted])
		output.WriteString("  " + label("self_healing", "Self-healing") + ": " + healingEnabled + " · " + label("attempts", "Attempts") + ": " + strconv.Itoa(maintenance.SelfHealing.Attempts) + " · " + label("exhausted", "Limit reached") + ": " + healingExhausted + "\n")
		if maintenance.SelfHealing.LastAttempt != nil {
			output.WriteString("  " + label("last_attempt", "Last attempt") + ": " + s.healthTimePointerDisplay(r, maintenance.SelfHealing.LastAttempt, language) + "\n")
		}
		if maintenance.SelfHealing.NextAttempt != nil {
			output.WriteString("  " + label("next_attempt", "Next attempt") + ": " + s.healthTimePointerDisplay(r, maintenance.SelfHealing.NextAttempt, language) + "\n")
		}
	}
	if checks.pendingRestart {
		output.WriteString(label("restart_required", "Restart required") + "\n")
		for _, reason := range checks.restartReasons {
			output.WriteString("  " + reason + "\n")
		}
		output.WriteString("\n")
	}
	output.WriteString(label("features", "Features") + "\n")
	tor := checks.torStatus
	if checks.torRunning && checks.torHostname != "" {
		tor += " - " + checks.torHostname
	}
	_, _ = fmt.Fprintf(&output, "  %-20s %s\n", featureLabel("tor", "Tor")+":", tor)
	i2p := checks.i2pStatus
	if checks.i2pRunning && checks.i2pHostname != "" {
		i2p += " - " + checks.i2pHostname
	}
	_, _ = fmt.Fprintf(&output, "  %-20s %s\n", featureLabel("i2p", "I2P")+":", i2p)
	geoIPLabel := i18n.Translate(language, "health.check.geoip")
	if geoIPLabel == "health.check.geoip" {
		geoIPLabel = "GeoIP:"
	}
	_, _ = fmt.Fprintf(&output, "  %-20s %s\n\n", geoIPLabel+":", label("geoip_active", "always active"))
	output.WriteString(label("checks", "Checks") + "\n")
	for _, row := range healthCoreRows(checks) {
		_, _ = fmt.Fprintf(&output, "  %-20s %s\n", i18n.Translate(language, row["LabelKey"])+":", value(row["Status"]))
	}
	for _, key := range checks.datasetOrder {
		check := checks.datasets[key]
		if check == "" {
			continue
		}
		checkLabel := i18n.Translate(language, "health.check."+key)
		if strings.HasPrefix(key, "blocklist_") {
			checkLabel = i18n.TranslateFormat(language, "health.check_kind.blocklist", map[string]string{"id": strings.TrimPrefix(key, "blocklist_")})
		} else if checkLabel == "health.check."+key {
			checkLabel = i18n.TranslateFormat(language, "health.check.unknown", map[string]string{"key": key})
		}
		_, _ = fmt.Fprintf(&output, "  %-20s %s\n", checkLabel+":", value(check))
	}
	output.WriteString("\n" + label("statistics", "Statistics") + "\n")
	_, _ = fmt.Fprintf(&output, "  %-20s %s\n", label("total_requests", "Total requests")+":", formatHealthCount(checks.requestsTotal))
	_, _ = fmt.Fprintf(&output, "  %-20s %s\n", label("requests_24h", "Requests (24 hours)")+":", formatHealthCount(checks.requests24h))
	_, _ = fmt.Fprintf(&output, "  %-20s %s\n", label("active_connections", "Active connections")+":", formatHealthCount(s.activeConns.Load()))
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(httpStatus)
	_, _ = w.Write([]byte(output.String()))
}

func formatHealthCount(count int64) string {
	value := strconv.FormatInt(count, 10)
	for index := len(value) - 3; index > 0; index -= 3 {
		value = value[:index] + "," + value[index:]
	}
	return value
}

func (s *Server) humanHealthTimestamp(r *http.Request, value, language string) string {
	parsed, err := time.Parse(time.RFC3339, value)
	if err != nil {
		return value
	}
	return i18n.FormatTimeInZone(parsed, language, s.healthTimeZone(r))
}

func (s *Server) healthTimeZone(r *http.Request) *time.Location {
	if r != nil && s.isOverlayRequest(r, "tor") {
		return time.UTC
	}
	zone := strings.TrimSpace(os.Getenv("TZ"))
	if zone == "" {
		zone = "America/New_York"
	}
	location, err := time.LoadLocation(zone)
	if err != nil {
		return time.UTC
	}
	return location
}

func (s *Server) healthTimePointerDisplay(r *http.Request, value *time.Time, language string) string {
	if value == nil {
		return ""
	}
	return i18n.FormatTimeInZone(*value, language, s.healthTimeZone(r))
}

func humanHealthUptime(value, language string) string {
	duration, err := time.ParseDuration(value)
	if err != nil || duration < 0 {
		return value
	}
	units := []struct {
		length time.Duration
		name   string
	}{{24 * time.Hour, "day"}, {time.Hour, "hour"}, {time.Minute, "minute"}, {time.Second, "second"}}
	var parts []string
	for _, unit := range units {
		count := duration / unit.length
		duration %= unit.length
		if count > 0 {
			key := "info.health.duration." + unit.name + "s"
			if count == 1 {
				key = "info.health.duration." + unit.name
			}
			unitLabel := i18n.Translate(language, key)
			if unitLabel == key {
				unitLabel = unit.name + "s"
				if count == 1 {
					unitLabel = unit.name
				}
			}
			parts = append(parts, fmt.Sprintf("%d %s", count, unitLabel))
		}
	}
	if len(parts) == 0 {
		zeroUnit := i18n.Translate(language, "info.health.duration.seconds")
		if zeroUnit == "info.health.duration.seconds" {
			zeroUnit = "seconds"
		}
		return "0 " + zeroUnit
	}
	return strings.Join(parts, " ")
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
	torLifecycle := normalizedTorState(torStatus)
	torStatus = normalizedTorStatus(torEnabled, torRunning, torStatus)
	if s.cfg == nil || !s.cfg.Server.Tor.Expose {
		torHostname = ""
	}
	if s.cfg == nil || !s.cfg.Server.I2P.Expose {
		i2pStatus.Hostname = ""
	}
	data["TorEnabled"], data["TorRunning"], data["TorStatus"], data["TorHostname"] = torEnabled, torRunning, torStatus, torHostname
	data["TorState"] = torLifecycle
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
	if s.cfg == nil || !s.cfg.Server.Tor.Expose {
		torHostname = ""
	}
	if s.cfg == nil || !s.cfg.Server.I2P.Expose {
		i2pStatus.Hostname = ""
	}
	if torRunning && torHostname != "" {
		content["/api/v1/server/help"] += " Tor access is available at http://" + torHostname + "."
	}
	if i2pStatus.Running && i2pStatus.Hostname != "" {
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

// writeProblem writes the canonical API error envelope.
func writeProblem(w http.ResponseWriter, status int, detail string) {
	code := errorCodeForStatus(status)
	message := http.StatusText(status)
	if message == "" {
		message = "Request failed"
	}
	if detail != "" {
		message = detail
	}
	writeAPIError(w, status, code, message, nil)
}

func errorCodeForStatus(status int) string {
	switch status {
	case http.StatusBadRequest:
		return "BAD_REQUEST"
	case http.StatusUnauthorized:
		return "UNAUTHORIZED"
	case http.StatusForbidden:
		return "FORBIDDEN"
	case http.StatusNotFound:
		return "NOT_FOUND"
	case http.StatusMethodNotAllowed:
		return "METHOD_NOT_ALLOWED"
	case http.StatusConflict:
		return "CONFLICT"
	case http.StatusRequestTimeout:
		return "REQUEST_TIMEOUT"
	case http.StatusRequestEntityTooLarge:
		return "PAYLOAD_TOO_LARGE"
	case http.StatusUnsupportedMediaType:
		return "UNSUPPORTED_MEDIA_TYPE"
	case http.StatusUnprocessableEntity:
		return "VALIDATION_FAILED"
	case http.StatusTooManyRequests:
		return "RATE_LIMITED"
	case http.StatusBadGateway:
		return "BAD_GATEWAY"
	case http.StatusServiceUnavailable:
		return "MAINTENANCE"
	case http.StatusGatewayTimeout:
		return "GATEWAY_TIMEOUT"
	default:
		return "SERVER_ERROR"
	}
}

func writeAPIError(w http.ResponseWriter, status int, code, message string, details map[string]interface{}) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	body := map[string]interface{}{"ok": false, "error": code, "message": message}
	if len(details) > 0 {
		body["details"] = details
	}
	_ = json.NewEncoder(w).Encode(body)
}
