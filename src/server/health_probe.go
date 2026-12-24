package server

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/apimgr/anime/src/backup"
	"github.com/apimgr/anime/src/mode"
	"github.com/shirou/gopsutil/v3/disk"
)

type coreHealthChecks struct {
	database         string
	databaseType     string
	databaseLocality string
	cache            string
	cacheFallback    bool
	disk             string
	scheduler        string
	datasets         map[string]string
	datasetOrder     []string
	criticalHealthy  bool
	maintenance      bool
	maintenanceInfo  healthMaintenance
	degradedReasons  []string
	shuttingDown     bool
	pendingRestart   bool
	restartReasons   []string
	timestamp        time.Time
	uptime           string
	requestsTotal    int64
	requests24h      int64
	mode             string
	torEnabled       bool
	torRunning       bool
	torState         string
	torStatus        string
	torHostname      string
	i2pEnabled       bool
	i2pRunning       bool
	i2pStatus        string
	i2pState         string
	i2pHostname      string
	i2pProvider      string
	updated          time.Time
}

type healthMaintenance struct {
	Reason      string            `json:"reason"`
	Message     string            `json:"message"`
	Since       time.Time         `json:"since"`
	SelfHealing healthSelfHealing `json:"self_healing"`
}

type persistedMaintenance struct {
	Reason string    `json:"reason"`
	Since  time.Time `json:"since"`
}

func (s *Server) restoreMaintenanceState() {
	if s.maintenanceStatePath == "" {
		return
	}
	data, err := os.ReadFile(s.maintenanceStatePath)
	if err != nil {
		return
	}
	var persisted persistedMaintenance
	if json.Unmarshal(data, &persisted) != nil || (persisted.Reason != "database_connection" && persisted.Reason != "disk_full") || persisted.Since.IsZero() {
		log.Printf("Ignoring invalid persisted maintenance state")
		return
	}
	s.maintenance.Store(true)
	s.maintenanceRestarted = true
	interval := 30 * time.Second
	if s.cfg != nil {
		if configured, parseErr := time.ParseDuration(s.cfg.Server.Maintenance.SelfHealing.RetryInterval); parseErr == nil && configured > 0 {
			interval = configured
		}
	}
	s.maintenanceInfo = healthMaintenance{Reason: persisted.Reason, Message: "health.maintenance." + persisted.Reason, Since: persisted.Since.UTC(), SelfHealing: healthSelfHealing{Enabled: true, NextAttempt: timePointer(time.Now().UTC().Add(interval))}}
}

func (s *Server) persistMaintenanceState(state healthMaintenance) error {
	if s.maintenanceStatePath == "" {
		return nil
	}
	data, err := json.Marshal(persistedMaintenance{Reason: state.Reason, Since: state.Since.UTC()})
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(s.maintenanceStatePath), 0700); err != nil {
		return err
	}
	temp := s.maintenanceStatePath + ".tmp"
	if err := os.WriteFile(temp, data, 0600); err != nil {
		return err
	}
	if err := os.Rename(temp, s.maintenanceStatePath); err != nil {
		_ = os.Remove(temp)
		return err
	}
	return nil
}

type healthSelfHealing struct {
	Enabled     bool       `json:"enabled"`
	Exhausted   bool       `json:"exhausted"`
	Attempts    int        `json:"attempts"`
	LastAttempt *time.Time `json:"last_attempt"`
	NextAttempt *time.Time `json:"next_attempt"`
}

type datasetHealthCheck struct {
	key      string
	critical bool
	check    func() string
}

type datasetHealthRegistry struct {
	checks []datasetHealthCheck
}

func healthStatusFromSnapshot(checks coreHealthChecks) (string, int) {
	if checks.shuttingDown {
		return "shutting_down", http.StatusServiceUnavailable
	}
	if checks.maintenance {
		return "maintenance", http.StatusServiceUnavailable
	}
	if checks.database != "ok" || checks.disk != "ok" || !checks.criticalHealthy {
		return "unhealthy", http.StatusServiceUnavailable
	}
	if checks.cache != "ok" || checks.scheduler != "ok" || checks.torStatus == "unavailable" || checks.i2pStatus == "unavailable" || len(checks.degradedReasons) > 0 {
		return "degraded", http.StatusOK
	}
	for _, status := range checks.datasets {
		if status == "error" || status == "degraded" {
			return "degraded", http.StatusOK
		}
	}
	if checks.pendingRestart {
		return "restart_required", http.StatusOK
	}
	return "healthy", http.StatusOK
}

func normalizedTorStatus(enabled, running bool, state string) string {
	if !enabled || state == "disabled" || state == "no_provider" {
		return "disabled"
	}
	if running || state == "running" {
		return "healthy"
	}
	if state == "starting" || state == "building" {
		return "starting"
	}
	return "unavailable"
}

func normalizedTorState(state string) string {
	switch state {
	case "healthy":
		return "running"
	case "unavailable":
		return "error"
	case "disabled", "no_provider", "starting", "building", "running", "error":
		return state
	default:
		return "error"
	}
}

func normalizedI2PStatus(enabled, running bool, state string) string {
	if !enabled || state == "disabled" || state == "no_provider" {
		return "disabled"
	}
	if running || state == "running" {
		return "healthy"
	}
	if state == "starting" || state == "building" {
		return "starting"
	}
	return "unavailable"
}

func (registry *datasetHealthRegistry) Register(key string, critical bool, check func() string) {
	registry.checks = append(registry.checks, datasetHealthCheck{key: key, critical: critical, check: check})
}

func (s *Server) registerDatasetHealthChecks() {
	registry := datasetHealthRegistry{}
	registry.Register("geoip_asn", false, func() string { return s.geoIPHealthStatus("geoip_asn") })
	registry.Register("geoip_country", false, func() string { return s.geoIPHealthStatus("geoip_country") })
	registry.Register("geoip_city_ipv4", false, func() string { return s.geoIPHealthStatus("geoip_city_ipv4") })
	registry.Register("geoip_city_ipv6", false, func() string { return s.geoIPHealthStatus("geoip_city_ipv6") })
	for _, source := range s.blocklistStatuses() {
		key := "blocklist_" + source.ID
		id := source.ID
		registry.Register(key, false, func() string { return s.blocklistHealthStatus(id) })
	}
	registry.Register("cve_nvd", false, func() string {
		return enrichmentHealthStatus(datasetHealth(filepath.Join(s.securityDataDir, "cve"), "nvd.json", true))
	})
	if s.trivyDataEnabled {
		registry.Register("trivy_db", false, func() string {
			return enrichmentHealthStatus(datasetHealth(filepath.Join(s.securityDataDir, "trivy"), "trivy.db", false))
		})
	}
	registry.Register("data_quotes", true, func() string {
		if s.animeService != nil && s.animeService.GetTotalQuotes() > 0 {
			return "ok"
		}
		return "error"
	})
	s.healthRegistryMu.Lock()
	s.healthRegistry = registry
	s.healthRegistryMu.Unlock()
}

func (s *Server) geoIPHealthStatus(key string) string {
	if s.geoIP == nil {
		return "error"
	}
	return s.geoIP.HealthStatuses()[key]
}

func (s *Server) blocklistHealthStatus(id string) string {
	for _, source := range s.blocklistStatuses() {
		if source.ID == id {
			return enrichmentHealthStatus(source.State)
		}
	}
	return "degraded"
}

func enrichmentHealthStatus(status string) string {
	switch status {
	case "ok", "healthy":
		return "ok"
	default:
		return "degraded"
	}
}

func (s *Server) registeredDatasetHealth() (map[string]string, []string, bool) {
	s.healthRegistryMu.RLock()
	checks := append([]datasetHealthCheck(nil), s.healthRegistry.checks...)
	s.healthRegistryMu.RUnlock()
	statuses := make(map[string]string, len(checks))
	order := make([]string, 0, len(checks))
	criticalHealthy := true
	for _, check := range checks {
		status := check.check()
		statuses[check.key] = status
		order = append(order, check.key)
		if check.critical && status != "ok" {
			criticalHealthy = false
		}
	}
	return statuses, order, criticalHealthy
}

// RefreshHealth updates core health results outside request handling.
func (s *Server) RefreshHealth() {
	checks := coreHealthChecks{database: "error", cache: "ok", disk: "error", scheduler: "ok"}
	if s.database != nil && s.database.SQL != nil {
		probeDatabase := func() error {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			var value int
			return s.database.SQL.QueryRowContext(ctx, "SELECT 1").Scan(&value)
		}
		if err := probeDatabase(); err == nil {
			err = probeDatabase()
			if err == nil {
				checks.database = "ok"
				s.databaseErrorMu.Lock()
				s.databaseErrorSince = time.Time{}
				s.databaseErrorMu.Unlock()
			} else {
				s.notifyDatabaseError(err.Error(), nil)
			}
		} else {
			s.notifyDatabaseError(err.Error(), nil)
		}
	} else {
		s.notifyDatabaseError("database connection is unavailable", nil)
	}
	checks.cache = s.checkCache(context.Background())
	checks.cacheFallback = checks.cache != "ok" && s.cacheClient != nil
	if s.database != nil {
		checks.databaseType = s.database.Driver
		checks.databaseLocality = s.database.Locality
	}
	checks.disk = s.probeHealthDisk()
	checks.datasets, checks.datasetOrder, checks.criticalHealthy = s.registeredDatasetHealth()
	checks.updated = time.Now().UTC()
	checks.timestamp = checks.updated
	checks.uptime = time.Since(s.startTime).String()
	checks.mode = string(mode.GetCurrentAppMode())
	torEnabled, torRunning, torState, torHostname, overlay := s.overlayHealth()
	checks.torEnabled, checks.torRunning, checks.torState = torEnabled, torRunning, normalizedTorState(torState)
	checks.torStatus = normalizedTorStatus(torEnabled, torRunning, torState)
	checks.torHostname = ""
	if s.cfg != nil && s.cfg.Server.Tor.Expose {
		checks.torHostname = torHostname
	}
	checks.i2pEnabled, checks.i2pRunning = overlay.Enabled, overlay.Running
	checks.i2pStatus, checks.i2pState = normalizedI2PStatus(overlay.Enabled, overlay.Running, string(overlay.State)), string(overlay.State)
	if checks.i2pState == "" {
		checks.i2pState = "disabled"
	}
	checks.i2pHostname, checks.i2pProvider = "", overlay.Provider
	if checks.i2pProvider == "" {
		checks.i2pProvider = "none"
	}
	if s.cfg != nil && s.cfg.Server.I2P.Expose {
		checks.i2pHostname = overlay.Hostname
	}
	if s.requestStats != nil {
		checks.requestsTotal, checks.requests24h = s.requestStats.snapshot(checks.updated)
	}
	s.updateMaintenanceState(checks.updated, checks.database, checks.disk)
	checks.maintenance = s.maintenance.Load()
	s.maintenanceMu.RLock()
	checks.maintenanceInfo = cloneHealthMaintenance(s.maintenanceInfo)
	s.maintenanceMu.RUnlock()
	s.healthMu.Lock()
	s.health = checks
	s.healthMu.Unlock()
}

func (s *Server) updateMaintenanceState(now time.Time, databaseStatus, diskStatus string) {
	reason := ""
	if databaseStatus != "ok" {
		reason = "database_connection"
	} else if diskStatus != "ok" {
		reason = "disk_full"
	}
	interval := 30 * time.Second
	maxAttempts := 0
	if s.cfg != nil {
		if parsed, err := time.ParseDuration(s.cfg.Server.Maintenance.SelfHealing.RetryInterval); err == nil && parsed > 0 {
			interval = parsed
		}
		maxAttempts = s.cfg.Server.Maintenance.SelfHealing.MaxAttempts
	}
	var event string
	var eventFields map[string]string
	s.maintenanceMu.Lock()
	if reason == "" {
		if s.maintenance.Load() {
			log.Printf("Issue resolved, exiting maintenance mode")
			since := s.maintenanceInfo.Since
			s.maintenance.Store(false)
			s.maintenanceInfo = healthMaintenance{}
			event = "maintenance_recovered"
			cause := "self_healing"
			if s.maintenanceRestarted {
				cause = "operator_restart"
				s.maintenanceRestarted = false
			}
			status := "healthy"
			s.healthMu.RLock()
			degraded := len(s.degradedReasons) > 0
			s.healthMu.RUnlock()
			if s.cacheDegraded.Load() || degraded {
				status = "degraded"
			}
			eventFields = map[string]string{"cause": cause, "recovered_at": now.UTC().Format(time.RFC3339), "status": status, "duration": now.Sub(since).String()}
			if err := os.Remove(s.maintenanceStatePath); err != nil && !os.IsNotExist(err) {
				log.Printf("Unable to remove persisted maintenance state: %v", err)
			}
		}
	} else if !s.maintenance.Load() || s.maintenanceInfo.Reason != reason {
		s.maintenance.Store(true)
		s.maintenanceInfo = healthMaintenance{Reason: reason, Message: "health.maintenance." + reason, Since: now.UTC(), SelfHealing: healthSelfHealing{Enabled: true, NextAttempt: timePointer(now.Add(interval).UTC())}}
		s.maintenanceRestarted = false
		if err := s.persistMaintenanceState(s.maintenanceInfo); err != nil {
			log.Printf("Unable to persist maintenance state: %v", err)
		}
		log.Printf("Entering maintenance mode for %s", reason)
		event = "maintenance_entered"
		eventFields = map[string]string{"reason": reason, "since": now.UTC().Format(time.RFC3339)}
	} else {
		state := &s.maintenanceInfo.SelfHealing
		if state.Exhausted || state.NextAttempt == nil || now.Before(*state.NextAttempt) {
			s.maintenanceMu.Unlock()
			return
		}
		state.Attempts++
		state.LastAttempt = timePointer(now.UTC())
		if maxAttempts > 0 && state.Attempts >= maxAttempts {
			state.Enabled = false
			state.Exhausted = true
			state.NextAttempt = nil
			log.Printf("Self-healing limit reached for %s after %d attempts", reason, state.Attempts)
			event = "self_healing_exhausted"
			eventFields = map[string]string{"reason": reason, "attempts": strconv.Itoa(state.Attempts), "since": s.maintenanceInfo.Since.Format(time.RFC3339)}
			if s.cfg == nil || strings.TrimSpace(s.cfg.Server.Contact.Admin.Email) == "" {
				eventFields["email_status"] = "not_sent_no_admin_address"
				log.Printf("ERROR: self-healing exhausted for %s; no contact.admin.email is configured, so no operator email was sent", reason)
			}
		} else {
			state.Enabled = true
			state.NextAttempt = timePointer(now.Add(interval).UTC())
		}
	}
	s.maintenanceMu.Unlock()
	if reason != "" && diskStatus != "ok" {
		if err := s.cleanupDiskPressure(); err != nil {
			log.Printf("Disk-pressure cleanup failed: %v", err)
		}
	}
	if event != "" {
		if err := s.sendOperatorEventWithoutWebhooks(event, "WARN", "server maintenance state changed", event+":"+now.UTC().Format(time.RFC3339Nano), eventFields); err != nil {
			log.Printf("Maintenance notification failed: %v", err)
		}
	}
}

func (s *Server) cleanupDiskPressure() error {
	if s.dataDir == "" {
		return nil
	}
	usage, err := disk.Usage(filepath.Clean(s.dataDir))
	if err != nil {
		return err
	}
	threshold := uint64(90)
	if s.cfg != nil && s.cfg.Server.Maintenance.Cleanup.DiskThreshold > 0 {
		threshold = uint64(s.cfg.Server.Maintenance.Cleanup.DiskThreshold)
	}
	if usage.UsedPercent < float64(threshold) {
		return nil
	}
	if s.backupDir != "" && s.cfg != nil {
		if err := backup.ApplyRetention(s.backupDir, s.cfg.Server.Backup.Retention, s.cfg.Server.Backup.EncryptionPassword); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	if s.logsDir != "" && s.cfg != nil {
		if err := removeExpiredRegularFiles(s.logsDir, time.Duration(s.cfg.Server.Maintenance.Cleanup.LogRetentionDays)*24*time.Hour, time.Now()); err != nil {
			return err
		}
	}
	if s.cacheDir != "" {
		if err := removeExpiredTempFiles(filepath.Join(s.cacheDir, "tmp"), 24*time.Hour, time.Now()); err != nil {
			return err
		}
	}
	return nil
}

func removeExpiredRegularFiles(root string, age time.Duration, now time.Time) error {
	return filepath.WalkDir(root, func(path string, entry os.DirEntry, walkErr error) error {
		if os.IsNotExist(walkErr) && path == root {
			return filepath.SkipDir
		}
		if walkErr != nil {
			return walkErr
		}
		if entry.Type()&os.ModeSymlink != 0 {
			if entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if entry.IsDir() {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if info.Mode().IsRegular() && now.Sub(info.ModTime()) > age {
			if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
				return err
			}
		}
		return nil
	})
}

func removeExpiredTempFiles(root string, age time.Duration, now time.Time) error {
	const prefix = "anime-"
	return filepath.WalkDir(root, func(path string, entry os.DirEntry, walkErr error) error {
		if os.IsNotExist(walkErr) && path == root {
			return filepath.SkipDir
		}
		if walkErr != nil {
			return walkErr
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return nil
		}
		if entry.IsDir() {
			return nil
		}
		if !strings.HasPrefix(entry.Name(), prefix) {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if info.Mode().IsRegular() && now.Sub(info.ModTime()) > age {
			if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
				return err
			}
		}
		return nil
	})
}

func timePointer(value time.Time) *time.Time {
	return &value
}

func (s *Server) cachedCoreHealth() coreHealthChecks {
	s.healthMu.RLock()
	checks := s.health
	s.healthMu.RUnlock()
	if checks.updated.IsZero() {
		checks = coreHealthChecks{database: "error", cache: "error", disk: "error", scheduler: "error"}
	}
	s.healthMu.RLock()
	checks.degradedReasons = append([]string(nil), s.degradedReasons...)
	s.healthMu.RUnlock()
	checks.datasets = cloneHealthStatuses(checks.datasets)
	checks.datasetOrder = append([]string(nil), checks.datasetOrder...)
	checks.restartReasons = s.restartRequiredReasons()
	checks.pendingRestart = len(checks.restartReasons) > 0
	checks.maintenance = s.maintenance.Load()
	s.maintenanceMu.RLock()
	checks.maintenanceInfo = cloneHealthMaintenance(s.maintenanceInfo)
	s.maintenanceMu.RUnlock()
	checks.shuttingDown = s.shuttingDown.Load()
	if s.cfg == nil || !s.cfg.Server.Tor.Expose {
		checks.torHostname = ""
	}
	if s.cfg == nil || !s.cfg.Server.I2P.Expose {
		checks.i2pHostname = ""
	}
	if time.Since(checks.updated) > time.Minute {
		checks.scheduler = "error"
	}
	return checks
}

func (s *Server) restartRequiredReasons() []string {
	s.restartMu.RLock()
	defer s.restartMu.RUnlock()
	return append([]string(nil), s.restartReasons...)
}

func (s *Server) SetRestartRequired(reasons []string) {
	s.restartMu.Lock()
	s.restartReasons = append([]string(nil), reasons...)
	s.restartMu.Unlock()
}

func (s *Server) SetShuttingDown() {
	s.shuttingDown.Store(true)
}

func (s *Server) SetMaintenance(enabled bool) {
	s.maintenance.Store(enabled)
	s.maintenanceMu.Lock()
	if enabled {
		if s.maintenanceInfo.Since.IsZero() {
			s.maintenanceInfo = healthMaintenance{Reason: "database_connection", Message: "health.maintenance.database_connection", Since: time.Now().UTC(), SelfHealing: healthSelfHealing{Enabled: true}}
		}
	} else {
		s.maintenanceInfo = healthMaintenance{}
	}
	s.maintenanceMu.Unlock()
}

// SetDegradedReasons records fixed public-safe reasons without operational details.
func (s *Server) SetDegradedReasons(reasons []string) {
	s.healthMu.Lock()
	s.degradedReasons = uniqueHealthReasons(reasons)
	s.healthMu.Unlock()
}

// SetMaintenanceDetails records the public-safe maintenance and retry state.
func (s *Server) SetMaintenanceDetails(reason string, since time.Time, state healthSelfHealing) {
	s.maintenanceMu.Lock()
	s.maintenanceInfo = healthMaintenance{Reason: reason, Message: "health.maintenance." + reason, Since: since.UTC(), SelfHealing: state}
	s.maintenance.Store(true)
	s.maintenanceMu.Unlock()
}

func cloneHealthMaintenance(value healthMaintenance) healthMaintenance {
	if value.SelfHealing.LastAttempt != nil {
		last := *value.SelfHealing.LastAttempt
		value.SelfHealing.LastAttempt = &last
	}
	if value.SelfHealing.NextAttempt != nil {
		next := *value.SelfHealing.NextAttempt
		value.SelfHealing.NextAttempt = &next
	}
	return value
}

func uniqueHealthReasons(reasons []string) []string {
	allowed := map[string]bool{"server_token_invalid": true, "secrets_unreadable": true, "config_conflict": true, "config_migration_failed": true}
	seen := make(map[string]bool, len(reasons))
	result := make([]string, 0, len(reasons))
	for _, reason := range reasons {
		if allowed[reason] && !seen[reason] {
			seen[reason] = true
			result = append(result, reason)
		}
	}
	return result
}

func validOperatorTokenFormat(token string) bool {
	if len(token) != 36 || !strings.HasPrefix(token, "adm_") {
		return false
	}
	for _, character := range token[4:] {
		if (character < 'a' || character > 'z') && (character < 'A' || character > 'Z') && (character < '0' || character > '9') {
			return false
		}
	}
	return true
}

func cloneHealthStatuses(statuses map[string]string) map[string]string {
	copy := make(map[string]string, len(statuses))
	for key, status := range statuses {
		copy[key] = status
	}
	return copy
}

// MarkHealthDatasetsDegraded records a failed update while keeping live data in use.
func (s *Server) MarkHealthDatasetsDegraded(keys ...string) {
	s.healthMu.Lock()
	defer s.healthMu.Unlock()
	if s.health.datasets == nil {
		s.health.datasets = make(map[string]string)
	}
	for _, key := range keys {
		if s.health.datasets[key] != "error" {
			s.health.datasets[key] = "degraded"
		}
	}
}

// MarkHealthDatasetsError records an authoritative source failure.
func (s *Server) MarkHealthDatasetsError(keys ...string) {
	s.healthMu.Lock()
	defer s.healthMu.Unlock()
	if s.health.datasets == nil {
		s.health.datasets = make(map[string]string)
	}
	for _, key := range keys {
		s.health.datasets[key] = "error"
	}
}

func (s *Server) probeHealthDisk() string {
	if s.dataDir == "" {
		return "error"
	}
	if err := os.MkdirAll(s.dataDir, 0700); err != nil {
		return "error"
	}
	probe, err := os.CreateTemp(s.dataDir, ".health-probe-")
	if err != nil {
		return "error"
	}
	path := probe.Name()
	if err := probe.Close(); err != nil {
		_ = os.Remove(path)
		return "error"
	}
	if err := os.Remove(path); err != nil {
		return "error"
	}
	usage, err := disk.Usage(filepath.Clean(s.dataDir))
	if err != nil {
		return "error"
	}
	threshold := uint64(90)
	if s.cfg != nil && s.cfg.Server.Maintenance.Cleanup.DiskThreshold > 0 {
		threshold = uint64(s.cfg.Server.Maintenance.Cleanup.DiskThreshold)
	}
	if usage.UsedPercent >= float64(threshold) {
		if err := s.cleanupDiskPressure(); err != nil {
			log.Printf("Disk-pressure cleanup failed: %v", err)
		}
		usage, err = disk.Usage(filepath.Clean(s.dataDir))
		if err != nil {
			return "error"
		}
	}
	if usage.Free < 64*1024*1024 {
		return "error"
	}
	return "ok"
}
