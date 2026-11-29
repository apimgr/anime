package metrics

import (
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"github.com/shirou/gopsutil/v3/cpu"
	"github.com/shirou/gopsutil/v3/disk"
	"github.com/shirou/gopsutil/v3/mem"
)

type logEntry struct {
	timestamp    time.Time
	method, path string
	status       int
}

// Metrics contains bounded-cardinality application and HTTP collectors.
type Metrics struct {
	Registry            *prometheus.Registry
	Requests            *prometheus.CounterVec
	Duration            *prometheus.HistogramVec
	RequestSize         *prometheus.HistogramVec
	ResponseSize        *prometheus.HistogramVec
	Active              prometheus.Gauge
	AppInfo             *prometheus.GaugeVec
	Uptime              prometheus.Gauge
	Start               prometheus.Gauge
	DBOpen              prometheus.Gauge
	DBInUse             prometheus.Gauge
	SystemCPU           prometheus.Gauge
	SystemMemoryUsed    prometheus.Gauge
	SystemMemoryTotal   prometheus.Gauge
	SystemMemoryPercent prometheus.Gauge
	SystemDiskUsed      *prometheus.GaugeVec
	SystemDiskTotal     *prometheus.GaugeVec
	SystemDiskPercent   *prometheus.GaugeVec
	RuntimeGoroutines   prometheus.Gauge
	RuntimeHeap         prometheus.Gauge
	Quotes              prometheus.Gauge
	SchedulerTotal      *prometheus.CounterVec
	SchedulerRunning    *prometheus.GaugeVec
	SchedulerDuration   *prometheus.HistogramVec
	SchedulerLastRun    *prometheus.GaugeVec
	started             time.Time
	dataDir             string
	includeSystem       bool
	includeRuntime      bool
	mu                  sync.Mutex
	logs                []logEntry
	maxLogs             int
}

// New creates an isolated Prometheus registry for one server instance.
func New(version, commit, buildDate string, started time.Time, maxLogs int, dataDir string, quoteCount int) *Metrics {
	if maxLogs < 1 {
		maxLogs = 1000
	}
	registry := prometheus.NewRegistry()
	m := &Metrics{
		Registry:            registry,
		Requests:            prometheus.NewCounterVec(prometheus.CounterOpts{Name: "anime_http_requests_total", Help: "Total HTTP requests."}, []string{"method", "path", "status"}),
		Duration:            prometheus.NewHistogramVec(prometheus.HistogramOpts{Name: "anime_http_request_duration_seconds", Help: "HTTP request duration in seconds.", Buckets: []float64{0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10}}, []string{"method", "path"}),
		RequestSize:         prometheus.NewHistogramVec(prometheus.HistogramOpts{Name: "anime_http_request_size_bytes", Help: "HTTP request size in bytes."}, []string{"method", "path"}),
		ResponseSize:        prometheus.NewHistogramVec(prometheus.HistogramOpts{Name: "anime_http_response_size_bytes", Help: "HTTP response size in bytes."}, []string{"method", "path"}),
		Active:              prometheus.NewGauge(prometheus.GaugeOpts{Name: "anime_http_active_requests", Help: "HTTP requests currently being served."}),
		AppInfo:             prometheus.NewGaugeVec(prometheus.GaugeOpts{Name: "anime_app_info", Help: "Application build information."}, []string{"version", "commit", "build_date", "go_version"}),
		Uptime:              prometheus.NewGauge(prometheus.GaugeOpts{Name: "anime_app_uptime_seconds", Help: "Application uptime in seconds."}),
		Start:               prometheus.NewGauge(prometheus.GaugeOpts{Name: "anime_app_start_timestamp", Help: "Application start time as Unix timestamp."}),
		DBOpen:              prometheus.NewGauge(prometheus.GaugeOpts{Name: "anime_db_connections_open", Help: "Open database connections."}),
		DBInUse:             prometheus.NewGauge(prometheus.GaugeOpts{Name: "anime_db_connections_in_use", Help: "Database connections in use."}),
		SystemCPU:           prometheus.NewGauge(prometheus.GaugeOpts{Name: "anime_system_cpu_usage_percent", Help: "Current CPU use percentage."}),
		SystemMemoryUsed:    prometheus.NewGauge(prometheus.GaugeOpts{Name: "anime_system_memory_used_bytes", Help: "Memory used in bytes."}),
		SystemMemoryTotal:   prometheus.NewGauge(prometheus.GaugeOpts{Name: "anime_system_memory_total_bytes", Help: "Total memory in bytes."}),
		SystemMemoryPercent: prometheus.NewGauge(prometheus.GaugeOpts{Name: "anime_system_memory_usage_percent", Help: "Memory usage percentage."}),
		SystemDiskUsed:      prometheus.NewGaugeVec(prometheus.GaugeOpts{Name: "anime_system_disk_used_bytes", Help: "Disk used in bytes."}, []string{"path"}),
		SystemDiskTotal:     prometheus.NewGaugeVec(prometheus.GaugeOpts{Name: "anime_system_disk_total_bytes", Help: "Disk size in bytes."}, []string{"path"}),
		SystemDiskPercent:   prometheus.NewGaugeVec(prometheus.GaugeOpts{Name: "anime_system_disk_usage_percent", Help: "Disk use percentage."}, []string{"path"}),
		RuntimeGoroutines:   prometheus.NewGauge(prometheus.GaugeOpts{Name: "anime_go_goroutines", Help: "Number of Go goroutines."}),
		RuntimeHeap:         prometheus.NewGauge(prometheus.GaugeOpts{Name: "anime_go_heap_alloc_bytes", Help: "Bytes in allocated Go heap objects."}),
		Quotes:              prometheus.NewGauge(prometheus.GaugeOpts{Name: "anime_quotes_total", Help: "Number of embedded anime quotes."}),
		SchedulerTotal:      prometheus.NewCounterVec(prometheus.CounterOpts{Name: "anime_scheduler_tasks_total", Help: "Scheduled task executions by result."}, []string{"task", "status"}),
		SchedulerRunning:    prometheus.NewGaugeVec(prometheus.GaugeOpts{Name: "anime_scheduler_tasks_running", Help: "Scheduled tasks currently running."}, []string{"task"}),
		SchedulerDuration:   prometheus.NewHistogramVec(prometheus.HistogramOpts{Name: "anime_scheduler_task_duration_seconds", Help: "Scheduled task execution duration."}, []string{"task"}),
		SchedulerLastRun:    prometheus.NewGaugeVec(prometheus.GaugeOpts{Name: "anime_scheduler_last_run_timestamp", Help: "Last scheduled task execution timestamp."}, []string{"task"}),
		started:             started, dataDir: dataDir, maxLogs: maxLogs, includeSystem: true, includeRuntime: true,
	}
	registry.MustRegister(m.Requests, m.Duration, m.RequestSize, m.ResponseSize, m.Active, m.AppInfo, m.Uptime, m.Start, m.DBOpen, m.DBInUse, m.SystemCPU, m.SystemMemoryUsed, m.SystemMemoryTotal, m.SystemMemoryPercent, m.SystemDiskUsed, m.SystemDiskTotal, m.SystemDiskPercent, m.RuntimeGoroutines, m.RuntimeHeap, m.Quotes, m.SchedulerTotal, m.SchedulerRunning, m.SchedulerDuration, m.SchedulerLastRun)
	m.AppInfo.WithLabelValues(version, commit, buildDate, runtime.Version()).Set(1)
	m.Start.Set(float64(started.Unix()))
	m.Quotes.Set(float64(quoteCount))
	return m
}

// RecordSchedulerTask records one completed task execution.
func (m *Metrics) RecordSchedulerTask(name string, duration time.Duration, taskErr error) {
	m.SchedulerRunning.WithLabelValues(name).Dec()
	status := "success"
	if taskErr != nil {
		status = "error"
	}
	m.SchedulerDuration.WithLabelValues(name).Observe(duration.Seconds())
	m.SchedulerLastRun.WithLabelValues(name).SetToCurrentTime()
	m.SchedulerTotal.WithLabelValues(name, status).Inc()
}

// BeginSchedulerTask returns a completion callback and marks the task running.
func (m *Metrics) BeginSchedulerTask(name string) func(time.Duration, error) {
	m.SchedulerRunning.WithLabelValues(name).Inc()
	return func(duration time.Duration, err error) { m.RecordSchedulerTask(name, duration, err) }
}

// Configure applies optional runtime and host metric collection settings.
func (m *Metrics) Configure(includeSystem, includeRuntime bool) {
	m.includeSystem = includeSystem
	m.includeRuntime = includeRuntime
}

// Middleware records low-cardinality request metrics and sanitized access events.
func (m *Metrics) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		started := time.Now()
		path := normalizedPath(r.URL.Path)
		method := strings.ToUpper(r.Method)
		m.Active.Inc()
		wrapped := &responseRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(wrapped, r)
		m.Active.Dec()
		status := strconv.Itoa(wrapped.status)
		m.Requests.WithLabelValues(method, path, status).Inc()
		m.Duration.WithLabelValues(method, path).Observe(time.Since(started).Seconds())
		if r.ContentLength > 0 {
			m.RequestSize.WithLabelValues(method, path).Observe(float64(r.ContentLength))
		}
		m.ResponseSize.WithLabelValues(method, path).Observe(float64(wrapped.bytes))
		m.Uptime.Set(time.Since(m.started).Seconds())
		if m.includeRuntime {
			var memory runtime.MemStats
			runtime.ReadMemStats(&memory)
			m.RuntimeGoroutines.Set(float64(runtime.NumGoroutine()))
			m.RuntimeHeap.Set(float64(memory.HeapAlloc))
		}
		if m.includeSystem {
			m.collectSystem(m.dataDir)
		}
		m.appendLog(logEntry{timestamp: time.Now().UTC(), method: method, path: path, status: wrapped.status})
	})
}

func (m *Metrics) collectSystem(dataDir string) {
	if values, err := cpu.Percent(0, false); err == nil && len(values) > 0 {
		m.SystemCPU.Set(values[0])
	}
	if memory, err := mem.VirtualMemory(); err == nil {
		m.SystemMemoryUsed.Set(float64(memory.Used))
		m.SystemMemoryTotal.Set(float64(memory.Total))
		m.SystemMemoryPercent.Set(memory.UsedPercent)
	}
	if dataDir != "" {
		if usage, err := disk.Usage(dataDir); err == nil {
			m.SystemDiskUsed.WithLabelValues(dataDir).Set(float64(usage.Used))
			m.SystemDiskTotal.WithLabelValues(dataDir).Set(float64(usage.Total))
			m.SystemDiskPercent.WithLabelValues(dataDir).Set(usage.UsedPercent)
		}
	}
}

// Handler returns the Prometheus text exposition handler.
func (m *Metrics) Handler() http.Handler {
	return promhttp.HandlerFor(m.Registry, promhttp.HandlerOpts{})
}

// Auth applies per-service bearer-token authorization with constant-time matching.
func Auth(token string, allowUnauthenticated bool, next http.Handler, onUnauthorized ...func(*http.Request)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if allowUnauthenticated {
			next.ServeHTTP(w, r)
			return
		}
		if token == "" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		provided := r.Header.Get("Authorization")
		want := "Bearer " + token
		if len(provided) != len(want) || subtle.ConstantTimeCompare([]byte(provided), []byte(want)) != 1 {
			if len(onUnauthorized) > 0 && onUnauthorized[0] != nil {
				onUnauthorized[0](r)
			}
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// GrafanaHandler serves an importable dashboard with a Prometheus datasource variable.
func GrafanaHandler() http.Handler {
	dashboard := map[string]any{
		"annotations": map[string]any{"list": []any{}}, "editable": true, "schemaVersion": 39, "version": 1,
		"title": "Anime Metrics", "uid": "anime-metrics", "timezone": "browser", "refresh": "30s",
		"templating": map[string]any{"list": []any{map[string]any{"name": "DS_PROMETHEUS", "type": "datasource", "query": "prometheus", "current": map[string]any{}}}},
		"panels": []any{
			panel(1, "Request rate", "timeseries", "sum(rate(anime_http_requests_total[5m]))"),
			panel(2, "Error rate", "timeseries", `sum(rate(anime_http_requests_total{status=~"5.."}[5m])) / clamp_min(sum(rate(anime_http_requests_total[5m])), 1)`),
			panel(3, "Latency p95", "timeseries", `histogram_quantile(0.95, sum by (le) (rate(anime_http_request_duration_seconds_bucket[5m])))`),
			panel(4, "Active requests", "stat", "anime_http_active_requests"),
			panel(5, "Database connections", "timeseries", "anime_db_connections_open"),
			panel(6, "Go goroutines", "timeseries", "anime_go_goroutines"),
			panel(7, "Memory usage", "gauge", "anime_system_memory_usage_percent"),
			panel(8, "CPU usage", "timeseries", "anime_system_cpu_usage_percent"),
			panel(9, "Scheduler failures", "timeseries", `sum by (task) (rate(anime_scheduler_tasks_total{status="error"}[1h]))`),
			panel(10, "Scheduler task duration", "timeseries", `histogram_quantile(0.95, sum by (le, task) (rate(anime_scheduler_task_duration_seconds_bucket[5m])))`),
			panel(11, "Quotes", "stat", "anime_quotes_total"),
			panel(12, "Heap allocation", "timeseries", "anime_go_heap_alloc_bytes"),
			panel(13, "Uptime", "stat", "anime_app_uptime_seconds"),
		},
	}
	return jsonHandler(dashboard)
}

func panel(id int, title, visualization, expression string) map[string]any {
	return map[string]any{"id": id, "title": title, "type": visualization, "datasource": map[string]any{"type": "prometheus", "uid": "${DS_PROMETHEUS}"}, "targets": []any{map[string]any{"expr": expression, "refId": "A"}}, "gridPos": map[string]int{"h": 8, "w": 12, "x": (id - 1) % 2 * 12, "y": (id - 1) / 2 * 8}}
}

// LokiHandler serves bounded recent structured access events in Loki stream format.
func (m *Metrics) LokiHandler(maxAge time.Duration) http.Handler {
	if maxAge <= 0 {
		maxAge = time.Hour
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cutoff := time.Now().Add(-maxAge)
		m.mu.Lock()
		entries := make([]logEntry, 0, len(m.logs))
		for _, entry := range m.logs {
			if entry.timestamp.After(cutoff) {
				entries = append(entries, entry)
			}
		}
		m.mu.Unlock()
		values := make([][2]string, 0, len(entries))
		for _, entry := range entries {
			line := fmt.Sprintf(`{"method":%q,"path":%q,"status":%d}`, entry.method, entry.path, entry.status)
			values = append(values, [2]string{strconv.FormatInt(entry.timestamp.UnixNano(), 10), line})
		}
		writeJSON(w, map[string]any{"streams": []any{map[string]any{"stream": map[string]string{"service": "anime", "source": "http"}, "values": values}}})
	})
}

func (m *Metrics) appendLog(entry logEntry) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.logs = append(m.logs, entry)
	if len(m.logs) > m.maxLogs {
		m.logs = append([]logEntry(nil), m.logs[len(m.logs)-m.maxLogs:]...)
	}
}

var numericPathSegment = regexp.MustCompile(`^[0-9]{1,20}$`)
var uuidPathSegment = regexp.MustCompile(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

func normalizedPath(path string) string {
	parts := strings.Split(path, "/")
	for index, part := range parts {
		if numericPathSegment.MatchString(part) || uuidPathSegment.MatchString(part) {
			parts[index] = ":id"
		}
	}
	return strings.Join(parts, "/")
}

type responseRecorder struct {
	http.ResponseWriter
	status, bytes int
}

func (r *responseRecorder) WriteHeader(status int) {
	if r.status == http.StatusOK {
		r.status = status
	}
	r.ResponseWriter.WriteHeader(status)
}
func (r *responseRecorder) Write(body []byte) (int, error) {
	n, err := r.ResponseWriter.Write(body)
	r.bytes += n
	return n, err
}

func jsonHandler(value any) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, value) })
}
func writeJSON(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(value); err != nil {
		http.Error(w, "failed to encode response", http.StatusInternalServerError)
	}
}
