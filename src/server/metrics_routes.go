package server

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/apimgr/anime/src/logging"
	"github.com/apimgr/anime/src/scheduler"
	"github.com/apimgr/anime/src/server/metrics"
)

// UpdateGeoIP refreshes the local databases for the built-in maintenance task.
func (s *Server) UpdateGeoIP() error {
	if s.geoIP == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	return s.geoIP.Update(ctx)
}

// BeginScheduledTask records scheduler execution metrics when metrics are enabled.
func (s *Server) BeginScheduledTask(name string, dedicatedFailureEvent ...string) func(time.Duration, error) {
	var recordMetric func(time.Duration, error)
	if s.metrics != nil {
		recordMetric = s.metrics.BeginSchedulerTask(name)
	} else {
		recordMetric = func(time.Duration, error) {}
	}
	started := time.Now().UTC()
	executionID := fmt.Sprintf("%s-%d", name, started.UnixNano())
	return func(duration time.Duration, taskErr error) {
		if errors.Is(taskErr, scheduler.ErrSkipped) {
			recordMetric(duration, nil)
			_ = logging.RecordAudit(logging.AuditRecord{Event: "scheduler.task_skipped", Category: "server", Severity: "info", Actor: logging.AuditActor{Type: "system"}, Target: map[string]any{"type": "task", "id": name}, Details: map[string]any{"duration_ms": duration.Milliseconds(), "reason": taskErr.Error()}, Result: "success", Source: "scheduler"})
			return
		}
		recordMetric(duration, taskErr)
		audit := logging.AuditRecord{Event: "scheduler.task_completed", Category: "server", Severity: "info", Actor: logging.AuditActor{Type: "system"}, Target: map[string]any{"type": "task", "id": name}, Details: map[string]any{"duration_ms": duration.Milliseconds()}, Result: "success", Source: "scheduler"}
		if taskErr != nil {
			audit.Event = "scheduler.task_failed"
			audit.Severity = "error"
			audit.Result = "failure"
			audit.Reason = taskErr.Error()
		}
		_ = logging.RecordAudit(audit)
		if taskErr != nil {
			event := "scheduler_error"
			nextRun := ""
			if s.database != nil && s.database.SQL != nil {
				var unix int64
				if err := s.database.SQL.QueryRow(`SELECT next_run FROM scheduler_tasks WHERE id = ?`, name).Scan(&unix); err == nil && unix > 0 {
					nextRun = time.Unix(unix, 0).UTC().Format(time.RFC3339)
				}
			}
			fields := map[string]string{"task_name": name, "error": taskErr.Error(), "next_run": nextRun, "filename": "", "size": ""}
			if len(dedicatedFailureEvent) > 0 && dedicatedFailureEvent[0] != "" {
				event = dedicatedFailureEvent[0]
			}
			if event == "backup_failed" {
				fields["filename"] = "scheduled backup"
			}
			if event == "ssl_renewal_failed" {
				fields["fqdn"] = s.cfg.Server.FQDN
				fields["expires_in"] = "unknown"
				fields["expiry_date"] = "unknown"
				fields["next_retry"] = "next scheduled run"
			}
			if err := s.SendOperatorEvent(event, "ERROR", "scheduled task failed", executionID, fields); err != nil {
				log.Printf("scheduled task notification failed task=%q: %v", name, err)
			}
		}
	}
}

func (s *Server) registerMetricsRoutes() {
	if s.metrics == nil {
		return
	}
	settings := s.cfg.Server.Metrics
	maxAge, err := time.ParseDuration(settings.Loki.MaxAge)
	if err != nil || maxAge <= 0 {
		maxAge = time.Hour
	}
	prometheusHandler := metrics.Auth(settings.Auth.Tokens.Prometheus, bool(settings.Auth.AllowUnauthenticated), http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.database != nil && s.database.SQL != nil {
			stats := s.database.SQL.Stats()
			s.metrics.DBOpen.Set(float64(stats.OpenConnections))
			s.metrics.DBInUse.Set(float64(stats.InUse))
		}
		s.metrics.Handler().ServeHTTP(w, r)
	}), s.auditMetricsAuthFailure)
	grafanaHandler := metrics.Auth(settings.Auth.Tokens.Grafana, bool(settings.Auth.AllowUnauthenticated), metrics.GrafanaHandler(), s.auditMetricsAuthFailure)
	lokiHandler := metrics.Auth(settings.Auth.Tokens.Loki, bool(settings.Auth.AllowUnauthenticated), s.metrics.LokiHandler(maxAge), s.auditMetricsAuthFailure)
	mount := func(prefix string) {
		s.router.Handle(prefix, prometheusHandler).Methods(http.MethodGet)
		s.router.Handle(prefix+"/prometheus", prometheusHandler).Methods(http.MethodGet)
		s.router.Handle(prefix+"/grafana", grafanaHandler).Methods(http.MethodGet)
		s.router.Handle(prefix+"/loki", lokiHandler).Methods(http.MethodGet)
	}
	mount("/server/metrics")
	mount("/api/v1/server/metrics")
	mount("/api/metrics")
	if settings.Root.Enabled {
		mount("/metrics")
	}
}

func (s *Server) auditMetricsAuthFailure(r *http.Request) {
	source := "web"
	if strings.HasPrefix(r.URL.Path, "/api/") {
		source = "api"
	}
	_ = logging.RecordAudit(logging.AuditRecord{Event: "metrics.authentication_failed", Category: "authentication", Severity: "warn", Actor: logging.AuditActor{Type: "anonymous", IP: resolvedClientIP(r)}, Target: map[string]any{"type": "metrics_endpoint", "id": r.URL.Path}, Details: map[string]any{"reason": "invalid_or_missing_metrics_token"}, Result: "failure", Source: source, UserAgent: r.UserAgent()})
}

func (s *Server) geoIPMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.geoIP == nil || !s.cfg.Server.GeoIP.Enabled || (len(s.cfg.Server.GeoIP.DenyCountries) == 0 && len(s.cfg.Server.GeoIP.AllowCountries) == 0) {
			next.ServeHTTP(w, r)
			return
		}
		ip := net.ParseIP(resolvedClientIP(r))
		if ip == nil || isIPAllowlisted(ip, s.cfg.Server.Security.Allowlist) {
			next.ServeHTTP(w, r)
			return
		}
		if s.geoIP.Denied(ip, s.cfg.Server.GeoIP.DenyCountries, s.cfg.Server.GeoIP.AllowCountries) {
			country := s.geoIP.Country(ip)
			log.Printf("geoip.country_blocked remote_ip=%s country=%s", ip.String(), country)
			http.Error(w, "request denied", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func isIPAllowlisted(ip net.IP, entries []string) bool {
	for _, entry := range entries {
		entry = strings.TrimSpace(entry)
		if allowed := net.ParseIP(entry); allowed != nil && allowed.Equal(ip) {
			return true
		}
		if _, network, err := net.ParseCIDR(entry); err == nil && network.Contains(ip) {
			return true
		}
	}
	return false
}
