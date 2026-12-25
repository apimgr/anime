package server

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	_ "net/http/pprof"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/apimgr/anime/src/anime"
	"github.com/apimgr/anime/src/blocklist"
	"github.com/apimgr/anime/src/common/i18n"
	"github.com/apimgr/anime/src/config"
	"github.com/apimgr/anime/src/database"
	geoipdb "github.com/apimgr/anime/src/geoip"
	i2pmanager "github.com/apimgr/anime/src/i2p"
	"github.com/apimgr/anime/src/mode"
	notifications "github.com/apimgr/anime/src/notify"
	"github.com/apimgr/anime/src/paths"
	servermetrics "github.com/apimgr/anime/src/server/metrics"
	sslmanager "github.com/apimgr/anime/src/ssl"
	tormanager "github.com/apimgr/anime/src/tor"
	"github.com/apimgr/anime/src/updater"
	"github.com/gorilla/mux"
	"github.com/redis/go-redis/v9"
)

// Build info (set from main)
var (
	Version      = "dev"
	CommitID     = "unknown"
	BuildDate    = "N/A"
	OfficialSite = ""
)

// Server represents the HTTP server
type Server struct {
	configMu               sync.RWMutex
	router                 *mux.Router
	animeService           *anime.Service
	cfg                    *config.Config
	port                   string
	address                string
	startTime              time.Time
	updateClient           *updater.Client
	cliUpdates             *cliUpdateCache
	debugEnabled           bool
	database               *database.Database
	cacheClient            *redis.Client
	cacheDegraded          atomic.Bool
	cacheFailureLogged     atomic.Bool
	rateLimitMemoryMu      sync.Mutex
	rateLimitMemory        map[string][]int64
	requestStats           *requestStats
	metrics                *servermetrics.Metrics
	geoIP                  *geoipdb.Manager
	blocklists             *blocklist.Manager
	trustedProxies         *trustedProxyResolver
	securityDataDir        string
	dataDir                string
	cacheDir               string
	logsDir                string
	backupDir              string
	maintenanceStatePath   string
	maintenanceRestarted   bool
	healthMu               sync.RWMutex
	health                 coreHealthChecks
	restartMu              sync.RWMutex
	restartReasons         []string
	maintenance            atomic.Bool
	shuttingDown           atomic.Bool
	maintenanceMu          sync.RWMutex
	maintenanceInfo        healthMaintenance
	degradedReasons        []string
	healthRegistryMu       sync.RWMutex
	healthRegistry         datasetHealthRegistry
	trivyDataEnabled       bool
	sslManager             *sslmanager.Manager
	torManager             *tormanager.Manager
	i2pManager             *i2pmanager.Manager
	overlayMu              sync.Mutex
	overlayServers         map[*http.Server]struct{}
	overlayCtx             context.Context
	overlayCancel          context.CancelFunc
	activeConns            atomic.Int64
	listenerMu             sync.Mutex
	accessLogMu            sync.Mutex
	accessLogWriter        io.Writer
	accessLogFormat        string
	preboundListeners      map[string]net.Listener
	activeServers          []*http.Server
	csrfKey                []byte
	installationSecret     []byte
	contactMu              sync.Mutex
	webhookFailureMu       sync.Mutex
	webhookFailureLogged   map[string]time.Time
	databaseErrorMu        sync.Mutex
	databaseErrorSince     time.Time
	contactNonces          map[string]time.Time
	smtpProbed             bool
	smtpAvailable          bool
	emailTemplates         *notifications.TemplateStore
	notificationDispatcher *notifications.Dispatcher
	notificationRegistries []*notifications.Registry
	emailTransport         *notifications.SMTPTransport
	pendingStartupEvents   []notifications.Event
	schedulerFailureMu     sync.Mutex
	schedulerFailures      map[string]scheduledFailureState
}

type scheduledFailureState struct {
	consecutive uint64
	lastEmail   time.Time
}

// ServeHTTP holds a read lock for the complete request, so config reloads wait
// for in-flight requests before swapping the routing/configuration snapshot.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.configMu.RLock()
	router := s.router
	if router != nil {
		router.ServeHTTP(w, r)
	}
	s.configMu.RUnlock()
}

func (s *Server) SetAccessLogger(writer io.Writer, format string) {
	s.accessLogMu.Lock()
	defer s.accessLogMu.Unlock()
	s.accessLogWriter = writer
	s.accessLogFormat = strings.ToLower(strings.TrimSpace(format))
}

// ReloadConfig applies live settings after current requests drain. Listener,
// TLS, database, daemonization, PID-file, and Tor changes remain pending until restart.
func (s *Server) ReloadConfig(next *config.Config) error {
	if next == nil {
		return errors.New("configuration reload is empty")
	}
	s.configMu.Lock()
	defer s.configMu.Unlock()
	previous := s.cfg
	mailChanged := previous == nil
	if previous != nil {
		mailChanged = !reflect.DeepEqual(previous.Server.Notifications.Email, next.Server.Notifications.Email) || previous.Server.Contact.Admin.Email != next.Server.Contact.Admin.Email || previous.Server.FQDN != next.Server.FQDN || previous.Server.Branding.Title != next.Server.Branding.Title || previous.Server.I18n.DefaultLanguage != next.Server.I18n.DefaultLanguage
		next.ConfigDir, next.DataDir = previous.ConfigDir, previous.DataDir
		next.Server.Port = previous.Server.Port
		next.Server.Address = previous.Server.Address
		next.Server.SSL = previous.Server.SSL
		next.Server.Database = previous.Server.Database
		next.Server.Daemonize = previous.Server.Daemonize
		next.Server.PIDFile = previous.Server.PIDFile
		torExpose := next.Tor.Expose
		next.Tor = previous.Tor
		next.Tor.Expose = torExpose
	}
	configDir := next.ConfigDir
	if configDir == "" {
		configDir = paths.ResolveDefaultDirectories("anime").Config
	}
	dataDir := next.DataDir
	if dataDir == "" {
		dataDir = paths.ResolveDefaultDirectories("anime").Data
	}
	securityDir := strings.ReplaceAll(next.Data.SecurityDir, "{data_dir}", dataDir)
	if strings.TrimSpace(next.Data.SecurityDir) == "" {
		securityDir = filepath.Join(dataDir, "security")
	}
	var nextMetrics *servermetrics.Metrics
	nextCacheClient, err := newCacheClient(next.Server.Cache, configDir)
	if err != nil {
		return fmt.Errorf("reload cache configuration: %w", err)
	}
	if next.Server.Metrics.Enabled {
		nextMetrics = servermetrics.New(Version, CommitID, BuildDate, s.startTime, next.Server.Metrics.Loki.MaxEntries, dataDir, s.animeService.GetTotalQuotes())
		nextMetrics.Configure(bool(next.Server.Metrics.IncludeSystem), bool(next.Server.Metrics.IncludeRuntime))
	}
	nextGeoIP := geoipdb.New(filepath.Join(securityDir, "geoip"))
	if err := nextGeoIP.Load(); err != nil {
		log.Printf("GeoIP databases unavailable after configuration reload; requests will fail open: %v", err)
	}
	manager, err := blocklist.NewManager(filepath.Join(securityDir, "blocklists"), next.Server.Security.Blocklists)
	if err != nil {
		return fmt.Errorf("reload blocklist configuration: %w", err)
	}
	// Commit the new configuration only after every fallible manager setup has
	// succeeded, so callers can safely retain the current snapshot on failure.
	s.cfg = next
	degradedReasons := append([]string(nil), next.DegradedReasons...)
	if !validOperatorTokenFormat(next.Server.Token) {
		degradedReasons = append(degradedReasons, "server_token_invalid")
	}
	s.SetDegradedReasons(degradedReasons)
	previousCacheClient := s.cacheClient
	s.cacheClient = nextCacheClient
	s.cacheDegraded.Store(false)
	s.cacheFailureLogged.Store(false)
	if previousCacheClient != nil {
		_ = previousCacheClient.Close()
	}
	s.trustedProxies = newTrustedProxyResolver(next.Server.TrustedProxies, next.Server.Address)
	s.securityDataDir = securityDir
	s.dataDir = dataDir
	s.trivyDataEnabled = next.Data.Trivy.Enabled
	s.metrics = nextMetrics
	s.geoIP = nextGeoIP
	s.blocklists = manager
	s.registerDatasetHealthChecks()
	defaultLanguage := next.Server.I18n.DefaultLanguage
	if defaultLanguage == "" {
		defaultLanguage = "en"
	}
	s.emailTemplates = &notifications.TemplateStore{Dir: filepath.Join(configDir, "template", "email"), Translate: func(language, key string, values map[string]string) string {
		if language == "" {
			language = defaultLanguage
		}
		return i18n.TranslateFormat(language, key, values)
	}}
	if mailChanged {
		s.emailTransport = nil
		s.smtpAvailable = false
		s.smtpProbed = false
	}
	s.router = mux.NewRouter()
	s.setupRoutes()
	if mailChanged {
		s.initializeSMTP()
	} else {
		s.configureNotificationDispatcher()
	}
	s.RefreshHealth()
	return nil
}

// NewServer creates a new HTTP server
func NewServer(animeService *anime.Service, cfg *config.Config, port, address string, databases ...*database.Database) (*Server, error) {
	// Initialize templates
	if err := initTemplates(); err != nil {
		return nil, fmt.Errorf("failed to initialize templates: %w", err)
	}

	csrfKey := make([]byte, 32)
	installationSecret := make([]byte, 32)
	if _, err := rand.Read(csrfKey); err != nil {
		return nil, fmt.Errorf("failed to initialize CSRF signing key: %w", err)
	}
	if _, err := rand.Read(installationSecret); err != nil {
		return nil, fmt.Errorf("failed to initialize installation secret: %w", err)
	}
	s := &Server{
		router:          mux.NewRouter(),
		animeService:    animeService,
		cfg:             cfg,
		trustedProxies:  newTrustedProxyResolver(cfg.Server.TrustedProxies, address),
		port:            port,
		address:         address,
		startTime:       time.Now(),
		updateClient:    updater.NewClient(),
		cliUpdates:      &cliUpdateCache{},
		debugEnabled:    mode.ShouldShowDebugEndpoints(),
		requestStats:    &requestStats{},
		csrfKey:         csrfKey,
		contactNonces:   make(map[string]time.Time),
		degradedReasons: append([]string(nil), cfg.DegradedReasons...),
	}
	if !validOperatorTokenFormat(cfg.Server.Token) {
		s.degradedReasons = append(s.degradedReasons, "server_token_invalid")
	}
	configDir := cfg.ConfigDir
	if configDir == "" {
		configDir = paths.ResolveDefaultDirectories("anime").Config
	}
	cacheClient, err := newCacheClient(cfg.Server.Cache, configDir)
	if err != nil {
		return nil, fmt.Errorf("initialize cache configuration: %w", err)
	}
	s.cacheClient = cacheClient
	s.rateLimitMemory = make(map[string][]int64)
	dataDir := cfg.DataDir
	if dataDir == "" {
		dataDir = paths.ResolveDefaultDirectories("anime").Data
	}
	s.dataDir = dataDir
	s.maintenanceStatePath = filepath.Join(dataDir, ".maintenance-state.json")
	s.restoreMaintenanceState()
	directories := paths.ResolveDefaultDirectories("anime")
	s.cacheDir = cfg.CommandLine.CacheDir
	if s.cacheDir == "" {
		s.cacheDir = directories.Cache
	}
	s.logsDir = cfg.CommandLine.LogsDir
	if s.logsDir == "" {
		s.logsDir = directories.Logs
	}
	s.backupDir = cfg.CommandLine.BackupDir
	if s.backupDir == "" {
		s.backupDir = directories.Backup
	}
	securityDir := strings.ReplaceAll(cfg.Data.SecurityDir, "{data_dir}", dataDir)
	if strings.TrimSpace(cfg.Data.SecurityDir) == "" {
		securityDir = filepath.Join(dataDir, "security")
	}
	s.securityDataDir = securityDir
	s.trivyDataEnabled = cfg.Data.Trivy.Enabled
	letsencryptEmail := strings.ReplaceAll(cfg.Server.SSL.LetsEncrypt.Email, "{fqdn}", cfg.Server.FQDN)
	if letsencryptEmail == "" && cfg.Server.FQDN != "" {
		letsencryptEmail = "admin@" + cfg.Server.FQDN
	}
	s.sslManager = sslmanager.NewManager(sslmanager.Config{Enabled: cfg.Server.SSL.Enabled, CertPath: filepath.Join(configDir, "ssl"), CertFile: cfg.Server.SSL.Cert, KeyFile: cfg.Server.SSL.Key, FQDN: cfg.Server.FQDN, MinVersion: cfg.Server.SSL.MinVersion, LetsEncrypt: sslmanager.LetsEncryptConfig{Enabled: cfg.Server.SSL.LetsEncrypt.Enabled, Email: letsencryptEmail, Challenge: cfg.Server.SSL.LetsEncrypt.Challenge, Staging: cfg.Server.SSL.LetsEncrypt.Staging, DNSProvider: cfg.Server.SSL.LetsEncrypt.DNSProvider, DNSCredentials: cfg.Server.SSL.LetsEncrypt.DNSCredentials}})
	defaultLanguage := cfg.Server.I18n.DefaultLanguage
	if defaultLanguage == "" {
		defaultLanguage = "en"
	}
	s.emailTemplates = &notifications.TemplateStore{
		Dir: filepath.Join(configDir, "template", "email"),
		Translate: func(language, key string, values map[string]string) string {
			if language == "" {
				language = defaultLanguage
			}
			return i18n.TranslateFormat(language, key, values)
		},
	}
	if cfg.Server.Metrics.Enabled {
		maxEntries := cfg.Server.Metrics.Loki.MaxEntries
		s.metrics = servermetrics.New(Version, CommitID, BuildDate, s.startTime, maxEntries, cfg.DataDir, animeService.GetTotalQuotes())
		s.metrics.Configure(bool(cfg.Server.Metrics.IncludeSystem), bool(cfg.Server.Metrics.IncludeRuntime))
	}
	s.geoIP = geoipdb.New(filepath.Join(securityDir, "geoip"))
	if err := s.geoIP.Load(); err != nil {
		log.Printf("GeoIP databases unavailable; requests will fail open: %v", err)
	}
	blocklistDir := filepath.Join(securityDir, "blocklists")
	if manager, err := blocklist.NewManager(blocklistDir, cfg.Server.Security.Blocklists); err != nil {
		log.Printf("blocklist database unavailable; requests will fail open: %v", err)
	} else {
		s.blocklists = manager
	}
	s.registerDatasetHealthChecks()
	if len(databases) > 0 {
		s.database = databases[0]
		if s.database != nil && s.database.SQL != nil {
			secret, err := database.AppSecret(context.Background(), s.database.SQL, "installation_secret")
			if err != nil {
				return nil, fmt.Errorf("load installation secret: %w", err)
			}
			installationSecret = secret
			csrfSecret, err := database.AppSecret(context.Background(), s.database.SQL, "csrf_token_secret")
			if err != nil {
				return nil, fmt.Errorf("load CSRF token secret: %w", err)
			}
			csrfKey = csrfSecret
		}
	}
	if err := s.initializeOwnerTokenLegacyMigration(context.Background(), time.Now()); err != nil {
		return nil, fmt.Errorf("initialize legacy owner token migration window: %w", err)
	}
	if err := s.migrateOwnerTokenLast4(context.Background()); err != nil {
		return nil, fmt.Errorf("migrate owner tokens: %w", err)
	}
	s.installationSecret = installationSecret
	s.csrfKey = csrfKey
	s.RefreshHealth()

	s.setupRoutes()
	return s, nil
}

// setupRoutes configures all HTTP routes
func (s *Server) setupRoutes() {
	s.router.Use(s.requestAddressMiddleware)
	if s.sslManager != nil && s.cfg.Server.SSL.LetsEncrypt.Enabled {
		s.router.PathPrefix("/.well-known/acme-challenge/").Handler(s.sslManager.HTTPChallengeHandler()).Methods(http.MethodGet)
	}
	// Apply global middleware (in order of execution)
	// Convert explicit plain-text Accept requests after route handlers produce their normal response.
	s.router.Use(urlNormalizeMiddleware)
	s.router.Use(s.requestStatsMiddleware)
	s.router.Use(contentNegotiationMiddleware)
	s.router.Use(s.seoMiddleware)
	s.router.Use(s.recoverRequests)
	s.router.Use(s.securityHeadersMiddleware) // Security headers
	s.router.Use(s.corsMiddleware)            // CORS
	s.router.Use(requestSizeLimitMiddleware)  // Request size limits
	s.router.Use(throttleMiddleware(maxConcurrentRequests, s.renderStatusError))
	s.router.Use(s.configuredRateLimit())
	s.router.Use(s.maintenanceMiddleware)
	if s.blocklists != nil {
		s.router.Use(s.blocklistMiddleware)
	}
	if s.geoIP != nil {
		s.router.Use(s.geoIPMiddleware)
	}
	if s.metrics != nil {
		s.router.Use(s.metrics.Middleware)
	}
	s.router.Use(s.loggingMiddleware)

	// Static files (CSS, JS, images)
	s.router.PathPrefix("/assets/").HandlerFunc(s.handleConfigAsset).Methods("GET", "HEAD")
	s.router.PathPrefix("/locales/").HandlerFunc(s.handleLocaleJSON).Methods("GET")
	s.router.HandleFunc("/static/css/runtime.css", s.handleRuntimeCSS).Methods("GET", "HEAD")
	s.router.HandleFunc("/static/css/swagger-theme.css", s.handleThemeCSS).Methods("GET", "HEAD")
	s.router.HandleFunc("/static/css/graphql-theme.css", s.handleThemeCSS).Methods("GET", "HEAD")
	s.router.PathPrefix("/static/").HandlerFunc(s.handleStatic).Methods("GET", "HEAD")

	// Special files (PWA, robots, security)
	s.router.HandleFunc("/robots.txt", s.handleRobotsTxt).Methods("GET")
	s.router.HandleFunc("/.well-known/security.txt", s.handleSecurityTxt).Methods("GET", "HEAD")
	s.router.HandleFunc("/sitemap.xml", s.handleSitemap).Methods("GET", "HEAD")
	s.router.PathPrefix("/sitemap-").HandlerFunc(s.handleSitemapPart).Methods("GET", "HEAD")
	s.router.HandleFunc("/feed.xml", s.handleAtomFeed).Methods("GET", "HEAD")
	s.router.HandleFunc("/rss.xml", s.handleRSSFeed).Methods("GET", "HEAD")
	s.router.HandleFunc("/.well-known/llms.txt", s.handleLLMSTxt).Methods("GET", "HEAD")
	s.router.HandleFunc("/llms.txt", s.handleLLMSTxt).Methods("GET", "HEAD")
	s.router.HandleFunc("/.well-known/pgp-key.asc", s.handlePGPKey).Methods("GET", "HEAD")
	s.router.HandleFunc("/manifest.json", s.handleManifest).Methods("GET", "HEAD")
	s.router.HandleFunc("/sw.js", s.handleServiceWorker).Methods("GET", "HEAD")

	// Web UI routes
	s.router.HandleFunc("/", s.handleHome).Methods("GET")
	s.router.HandleFunc("/quotes", s.handleQuotesPage).Methods("GET")
	s.router.HandleFunc("/server/about", s.handleInfoPage).Methods("GET")
	s.router.HandleFunc("/server/help", s.handleInfoPage).Methods("GET")
	s.router.HandleFunc("/server/help/mcp", s.handleMCPHelpPage).Methods("GET")
	s.router.HandleFunc("/server/healthz", s.handleHealthz).Methods("GET")
	s.router.PathPrefix("/server/tor").HandlerFunc(s.handleTorControl)
	if s.cfg.Server.Healthz.Root.Enabled {
		s.router.HandleFunc("/healthz", s.handleHealthz).Methods("GET")
	}
	s.registerMetricsRoutes()
	s.router.HandleFunc("/server/preferences", s.handlePreferences).Methods("GET", "POST")
	s.router.HandleFunc("/server/preferences/tokens", s.handleTokensPage).Methods("GET", "POST")
	s.router.PathPrefix("/server/preferences/token/").HandlerFunc(s.handleTokenWebAction).Methods("POST")
	s.router.PathPrefix("/server/preferences/tokens/").HandlerFunc(s.handleTokenWebAction).Methods("POST")
	s.router.HandleFunc("/server/consent", s.handleConsent).Methods("POST")
	s.router.HandleFunc("/server/announcements/dismiss", s.handleAnnouncementDismiss).Methods(http.MethodPost)
	s.router.HandleFunc("/server/preferences/sync", s.handlePreferencesSync).Methods("GET", "POST")
	s.router.HandleFunc("/server/preferences/sync/import", s.importPreferences).Methods("GET")
	s.router.HandleFunc("/server/security", s.handleSecurityPage).Methods("GET")
	s.router.HandleFunc("/server/security/policy", s.handleSecurityPage).Methods("GET")
	s.router.HandleFunc("/server/security/thanks", s.handleSecurityPage).Methods("GET")
	s.router.HandleFunc("/server/security/report/{tracking_id}", s.handleSecurityReportPage).Methods("GET")
	s.router.HandleFunc("/server/contact", s.handleContactPage).Methods("GET", "POST")
	s.router.HandleFunc("/server/privacy", s.handleInfoPage).Methods("GET")
	s.router.HandleFunc("/server/terms", s.handleInfoPage).Methods("GET")
	s.router.HandleFunc("/server/dpo", s.handleDPOPage).Methods("GET")
	s.router.HandleFunc("/server", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/server/about", http.StatusMovedPermanently)
	}).Methods("GET")
	s.router.HandleFunc("/server/docs/swagger", s.handleSwaggerUI).Methods("GET")
	s.router.HandleFunc("/server/docs/graphql", s.handleGraphQLUI).Methods("GET")

	// API roots and aliases are read-only and use the same API rate limit as versioned routes.
	s.router.HandleFunc("/api/autodiscover", s.handleAutodiscover).Methods("GET")
	s.router.HandleFunc("/api/v1", s.handleAPIRoot).Methods("GET")

	// API v1 routes (public read-only API) with API-specific rate limiting.
	api := s.router.PathPrefix("/api/v1").Subrouter()
	api.HandleFunc("/homepage", s.handleHomepageAPI).Methods(http.MethodGet)
	api.HandleFunc("/random", s.handleRandomQuote).Methods("GET")
	api.HandleFunc("/quotes", s.handleAllQuotes).Methods("GET")
	api.HandleFunc("/cli/binaries/{file}", s.handleCLIBinary).Methods(http.MethodGet)
	api.HandleFunc("/server/healthz", s.handleHealth).Methods("GET")
	api.HandleFunc("/server/auth/check", s.handleAuthCheck).Methods("GET")
	api.HandleFunc("/server/preferences", s.handlePreferencesAPI).Methods("GET", "POST")
	api.HandleFunc("/server/preferences/tokens", s.handleTokensAPI).Methods(http.MethodGet, http.MethodPost)
	api.HandleFunc("/server/preferences/tokens/primary", s.handleTokensAPI).Methods(http.MethodPost, http.MethodDelete)
	api.HandleFunc("/server/preferences/tokens/primary/reveal", s.handleTokensAPI).Methods(http.MethodPost)
	api.HandleFunc("/server/preferences/tokens/primary/rotate", s.handleTokensAPI).Methods(http.MethodPost)
	api.HandleFunc("/server/preferences/tokens/{id}", s.handleTokensAPI).Methods(http.MethodPatch, http.MethodDelete)
	api.HandleFunc("/server/preferences/tokens/{id}/reveal", s.handleTokensAPI).Methods(http.MethodPost)
	api.HandleFunc("/server/preferences/tokens/{id}/rotate", s.handleTokensAPI).Methods(http.MethodPost)
	api.HandleFunc("/server/preferences/sync", s.handlePreferencesSyncAPI).Methods("GET")
	api.HandleFunc("/server/preferences/sync/import", s.importPreferencesAPI).Methods("GET")
	api.HandleFunc("/server/about", s.handleInfoJSON).Methods("GET")
	api.HandleFunc("/server/help", s.handleInfoJSON).Methods("GET")
	api.HandleFunc("/server/help/mcp", s.handleMCPHelpJSON).Methods("GET")
	api.HandleFunc("/server/privacy", s.handleInfoJSON).Methods("GET")
	api.HandleFunc("/server/terms", s.handleInfoJSON).Methods("GET")
	api.HandleFunc("/server/dpo", s.handleDPOJSON).Methods("GET")
	api.HandleFunc("/server/security", s.handleSecurityJSON).Methods("GET")
	api.HandleFunc("/server/security/policy", s.handleSecurityJSON).Methods("GET")
	api.HandleFunc("/server/security/thanks", s.handleSecurityJSON).Methods("GET")
	api.HandleFunc("/server/contact", s.handleContactAPI).Methods("GET", "POST")
	api.HandleFunc("/server/reports/{name}", s.handleBrowserReport).Methods(http.MethodPost)
	api.HandleFunc("/server/swagger", s.handleOpenAPI).Methods("GET")
	api.HandleFunc("/server/graphql", s.handleGraphQL).Methods("GET", "POST")
	api.HandleFunc("/server/mcp", s.handleMCP).Methods(http.MethodPost)
	api.HandleFunc("/stats", s.handleStats).Methods("GET")
	if s.debugEnabled {
		debugHandler := s.operatorAuthMiddleware(s.debugMux())
		s.router.PathPrefix("/debug/").Handler(debugHandler)
	}

	// Text format endpoints (.txt extension)
	api.HandleFunc("/random.txt", s.handleRandomQuoteText).Methods("GET")
	api.HandleFunc("/quotes.txt", s.handleAllQuotesText).Methods("GET")
	api.HandleFunc("/server/healthz.txt", s.handleHealthText).Methods("GET")
	api.HandleFunc("/stats.txt", s.handleStatsText).Methods("GET")
	s.router.HandleFunc("/api/healthz", s.handleHealth).Methods("GET")
	s.router.HandleFunc("/api/swagger", s.handleOpenAPI).Methods("GET")
	s.router.HandleFunc("/api/graphql", s.handleGraphQL).Methods("GET", "POST")
	s.router.HandleFunc("/api/mcp", s.handleMCP).Methods(http.MethodPost)
	s.router.HandleFunc("/mcp", s.handleMCP).Methods(http.MethodPost)
	s.router.NotFoundHandler = http.HandlerFunc(s.notFound)
	s.router.MethodNotAllowedHandler = http.HandlerFunc(s.methodNotAllowed)
}

// getServerURL returns the server URL for display
func (s *Server) getServerURL(r *http.Request) string {
	hostname, err := os.Hostname()
	if err == nil && hostname != "" && hostname != "localhost" {
		return fmt.Sprintf("%s:%s", hostname, s.port)
	}

	host := r.Host
	if host != "" && !strings.Contains(host, "localhost") && !strings.Contains(host, "127.0.0.1") {
		return host
	}

	return fmt.Sprintf("<your-host>:%s", s.port)
}

// Start starts the HTTP server
func (s *Server) Start() error {
	s.initializeSMTP()
	s.listenerMu.Lock()
	pendingEvents := append([]notifications.Event(nil), s.pendingStartupEvents...)
	s.pendingStartupEvents = nil
	s.listenerMu.Unlock()
	for _, event := range pendingEvents {
		if err := s.SendOperatorEvent(event.Name, event.Severity, event.Message, event.ExecutionID, event.Fields); err != nil {
			log.Printf("startup event dispatch failed event=%s: %v", event.Name, err)
		}
	}
	if err := s.SendOperatorEvent("startup", "INFO", "application started", "startup:"+time.Now().UTC().Format(time.RFC3339), map[string]string{"version": Version, "mode": string(mode.GetCurrentAppMode())}); err != nil {
		log.Printf("startup notification failed: %v", err)
	}
	cleanupStop := make(chan struct{})
	go s.securityCleanupLoop(cleanupStop)
	defer close(cleanupStop)
	ports := strings.Split(s.port, ",")
	displayAddr := net.JoinHostPort(s.address, s.port)
	if s.address == "::" {
		displayAddr = ":" + s.port
	}
	listeners := make([]net.Listener, 0, len(ports))
	servers := make([]*http.Server, 0, len(ports))
	for _, rawPort := range ports {
		port := strings.TrimSpace(rawPort)
		if port == "" {
			continue
		}
		addr := net.JoinHostPort(s.address, port)
		if s.address == "::" {
			addr = ":" + port
		}
		listener := s.takePreboundListener(port)
		if listener == nil {
			opened, err := net.Listen("tcp", addr)
			if err != nil {
				for _, opened := range listeners {
					_ = opened.Close()
				}
				return fmt.Errorf("listen on %s: %w", addr, err)
			}
			listener = opened
		}
		isTLS := serverPortUsesTLS(ports, port, s.cfg.Server.SSL.Enabled)
		entry := &http.Server{Addr: addr, Handler: s, ReadTimeout: 10 * time.Second, WriteTimeout: 10 * time.Second, IdleTimeout: 120 * time.Second, MaxHeaderBytes: maxHeaderSize, ConnState: s.trackConnection}
		if isTLS {
			if s.sslManager == nil {
				_ = listener.Close()
				return errors.New("TLS is enabled but the certificate manager is unavailable")
			}
			domains := strings.Split(s.cfg.Server.FQDN, ",")
			for i := range domains {
				domains[i] = strings.TrimSpace(domains[i])
			}
			tlsConfig, configErr := s.sslManager.GetTLSConfig(domains)
			if configErr != nil {
				_ = listener.Close()
				return configErr
			}
			listener = tls.NewListener(listener, tlsConfig)
		}
		listeners = append(listeners, listener)
		servers = append(servers, entry)
	}
	for _, rawPort := range ports {
		port := strings.TrimSpace(rawPort)
		listener := s.takePreboundListener("internal:" + port)
		if listener == nil {
			continue
		}
		internalHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasPrefix(r.URL.Path, "/server/tor/") {
				s.handleTorControl(w, r)
				return
			}
			if r.URL.Path == "/server/healthz" && r.Method == http.MethodGet {
				s.handleHealthz(w, r)
				return
			}
			http.NotFound(w, r)
		})
		addr := net.JoinHostPort("127.0.0.1", port)
		listeners = append(listeners, listener)
		servers = append(servers, &http.Server{Addr: addr, Handler: internalHandler, ReadTimeout: 10 * time.Second, WriteTimeout: 10 * time.Second, IdleTimeout: 120 * time.Second, MaxHeaderBytes: maxHeaderSize, ConnState: s.trackConnection})
	}
	if len(listeners) == 0 {
		return errors.New("server.port contains no listener ports")
	}

	startupLanguage := s.cfg.Server.I18n.DefaultLanguage
	startupText := func(key string) string { return i18n.Translate(startupLanguage, key) }
	startupFormat := func(key string, values map[string]string) string {
		return i18n.TranslateFormat(startupLanguage, key, values)
	}
	log.Printf("%s", startupFormat("startup.server_starting", map[string]string{"address": displayAddr}))
	log.Printf("%s", startupFormat("startup.quotes_loaded", map[string]string{"count": strconv.Itoa(s.animeService.GetTotalQuotes())}))
	log.Printf("")
	log.Printf("%s", startupText("startup.security_configuration"))
	log.Printf("%s", startupFormat("startup.global_rate_limit", map[string]string{"requests": strconv.Itoa(globalRPS), "burst": strconv.Itoa(globalBurst)}))
	log.Printf("%s", startupFormat("startup.api_rate_limit", map[string]string{"requests": strconv.Itoa(apiRPS), "burst": strconv.Itoa(apiBurst)}))
	log.Printf("%s", startupFormat("startup.max_request_size", map[string]string{"size": strconv.Itoa(maxBodySize >> 20)}))
	log.Printf("%s", startupFormat("startup.max_header_size", map[string]string{"size": strconv.Itoa(maxHeaderSize >> 20)}))
	log.Printf("%s", startupFormat("startup.max_concurrent", map[string]string{"count": strconv.Itoa(maxConcurrentRequests)}))
	log.Printf("%s", startupFormat("startup.request_timeout", map[string]string{"timeout": maxRequestTimeout.String()}))
	log.Printf("")
	log.Printf("%s", startupText("startup.web_ui"))
	log.Printf("  GET /                    - %s", startupText("startup.homepage_random"))
	log.Printf("  GET /server/healthz      - %s", startupText("startup.health_check"))
	log.Printf("")
	log.Printf("%s", startupText("startup.api_endpoints"))
	log.Printf("  GET /api/v1/random       - %s", startupText("startup.get_random_quote"))
	log.Printf("  GET /api/v1/quotes       - %s", startupText("startup.list_quotes"))
	log.Printf("  GET /api/v1/server/healthz - %s", startupText("startup.health_check"))
	log.Printf("  GET /api/v1/stats        - %s", startupText("startup.statistics"))
	log.Printf("")
	log.Printf("%s", startupText("startup.text_format"))
	log.Printf("  GET /api/v1/random.txt   - %s", startupText("startup.random_quote_text"))
	log.Printf("  GET /api/v1/quotes.txt   - %s", startupText("startup.all_quotes_text"))
	log.Printf("  GET /api/v1/server/healthz.txt - %s", startupText("startup.health_text"))
	log.Printf("  GET /api/v1/stats.txt    - %s", startupText("startup.statistics"))
	log.Printf("")
	log.Printf("%s", startupText("startup.special_files"))
	log.Printf("  GET /robots.txt          - %s", startupText("startup.robots_file"))
	log.Printf("  GET /security.txt        - %s", startupText("startup.security_contact"))
	log.Printf("  GET /manifest.json       - %s", startupText("startup.pwa_manifest"))
	log.Printf("  GET /sw.js               - %s", startupText("startup.service_worker"))
	log.Printf("")
	protocol := "http"
	if s.cfg.Server.SSL.Enabled {
		protocol = "https"
	}
	log.Printf("%s", startupFormat("startup.access_web_ui", map[string]string{"url": protocol + "://" + displayAddr}))

	s.listenerMu.Lock()
	s.activeServers = append([]*http.Server(nil), servers...)
	s.listenerMu.Unlock()
	errChan := make(chan error, len(servers))
	for i, entry := range servers {
		go func(server *http.Server, listener net.Listener) { errChan <- server.Serve(listener) }(entry, listeners[i])
	}
	if s.cfg.Server.SSL.Enabled && s.cfg.Server.SSL.LetsEncrypt.Enabled {
		go func() {
			if _, _, err := s.sslManager.RenewIfDue(); err != nil {
				log.Printf("initial SSL certificate issuance failed: %v", err)
			}
		}()
	}
	err := <-errChan
	for _, entry := range servers {
		_ = entry.Close()
	}
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

func serverPortUsesTLS(ports []string, port string, sslEnabled bool) bool {
	if !sslEnabled {
		return false
	}
	if len(ports) == 1 {
		return true
	}
	return strings.TrimSpace(port) == strings.TrimSpace(ports[len(ports)-1])
}

// QueueStartupEvent defers an operator notification until SMTP health is initialized.
func (s *Server) QueueStartupEvent(name, severity, message, executionID string, fields map[string]string) {
	s.listenerMu.Lock()
	defer s.listenerMu.Unlock()
	s.pendingStartupEvents = append(s.pendingStartupEvents, notifications.Event{Name: name, Severity: severity, Message: message, ExecutionID: executionID, Fields: fields, OccurredAt: time.Now().UTC()})
}

// SetPreboundListeners installs sockets bound during privileged startup.
func (s *Server) SetPreboundListeners(listeners map[string]net.Listener) {
	s.listenerMu.Lock()
	defer s.listenerMu.Unlock()
	s.preboundListeners = listeners
}

func (s *Server) takePreboundListener(port string) net.Listener {
	s.listenerMu.Lock()
	defer s.listenerMu.Unlock()
	listener := s.preboundListeners[port]
	delete(s.preboundListeners, port)
	return listener
}

// Shutdown gracefully closes application HTTP listeners.
func (s *Server) Shutdown(ctx context.Context) error {
	s.listenerMu.Lock()
	servers := append([]*http.Server(nil), s.activeServers...)
	listeners := s.preboundListeners
	s.preboundListeners = nil
	s.listenerMu.Unlock()
	var firstErr error
	for _, entry := range servers {
		if err := entry.Shutdown(ctx); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	for _, listener := range listeners {
		if err := listener.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if s.cacheClient != nil {
		if err := s.cacheClient.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	for _, registry := range s.notificationRegistries {
		registry.Close()
	}
	return firstErr
}

func (s *Server) trackConnection(_ net.Conn, state http.ConnState) {
	switch state {
	case http.StateNew:
		s.activeConns.Add(1)
	case http.StateClosed, http.StateHijacked:
		s.activeConns.Add(-1)
	}
}

// handleRobotsTxt generates robots.txt from config
func (s *Server) handleRobotsTxt(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")

	var sb strings.Builder
	sb.WriteString("User-agent: *\n")

	for _, path := range s.cfg.WebRobots.Allow {
		sb.WriteString("Allow: " + path + "\n")
	}
	for _, path := range s.cfg.WebRobots.Deny {
		sb.WriteString("Disallow: " + path + "\n")
	}
	sb.WriteString("Sitemap: " + BuildURL(r, "/sitemap.xml") + "\n")

	_, _ = w.Write([]byte(sb.String()))
}

// handleSecurityTxt generates security.txt
func (s *Server) handleSecurityTxt(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	origin := strings.TrimSuffix(BuildURL(r, "/"), "/")
	var content strings.Builder
	fmt.Fprintf(&content, "Contact: %s\n", s.securityReportURL())
	if s.cfg.Server.Pages.Contact.Enabled {
		fmt.Fprintf(&content, "Contact: %s/server/contact?security_id=%s\n", origin, s.securityID(time.Now()))
	}
	securityEmail := s.securityContactEmail(r)
	if securityEmail != "" {
		fmt.Fprintf(&content, "Contact: mailto:%s\n", securityEmail)
	}
	if s.securityKeyFingerprint() != "" {
		fmt.Fprintf(&content, "Encryption: %s/.well-known/pgp-key.asc\n", origin)
	}
	fmt.Fprintf(&content, "Policy: %s/server/security\nExpires: %s\nPreferred-Languages: en, es, fr, de, it, ar\nCanonical: %s/.well-known/security.txt\n", origin, time.Now().UTC().AddDate(1, 0, 0).Format(time.RFC3339), origin)

	body := []byte(content.String())
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	if r.Method == http.MethodGet {
		_, _ = w.Write(body)
	}
}

func (s *Server) securityID(now time.Time) string {
	window := now.Unix() / 172800
	mac := hmac.New(sha256.New, s.installationSecret)
	_, _ = fmt.Fprintf(mac, "%d", window)
	return fmt.Sprintf("%x", mac.Sum(nil))[:16]
}

func (s *Server) validSecurityID(value string, now time.Time) bool {
	if len(value) != 16 {
		return false
	}
	for offset := int64(0); offset <= 1; offset++ {
		candidate := s.securityID(time.Unix(((now.Unix()/172800)-offset)*172800, 0))
		if hmac.Equal([]byte(value), []byte(candidate)) {
			return true
		}
	}
	return false
}

// handleManifest returns the PWA manifest
func (s *Server) handleManifest(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/manifest+json")
	if s.setVersionedDocumentHeaders(w, r) {
		return
	}

	name := strings.TrimSpace(s.cfg.Server.Branding.Title)
	if name == "" {
		name = "Anime Quotes API"
	}
	description := i18n.Translate(s.resolvedLanguage(r), "home.hero_description")
	type manifestIcon struct {
		Src     string `json:"src"`
		Sizes   string `json:"sizes"`
		Type    string `json:"type"`
		Purpose string `json:"purpose,omitempty"`
	}
	icons := make([]manifestIcon, 0, 14)
	for _, size := range []int{72, 96, 128, 144, 152, 180, 192, 384, 512} {
		icons = append(icons, manifestIcon{
			Src:   "/static/icons/icon-" + strconv.Itoa(size) + ".png?v=" + assetStamp(),
			Sizes: strconv.Itoa(size) + "x" + strconv.Itoa(size), Type: "image/png", Purpose: "any",
		})
	}
	for _, size := range []int{192, 512} {
		icons = append(icons, manifestIcon{
			Src:   "/static/icons/icon-maskable-" + strconv.Itoa(size) + ".png?v=" + assetStamp(),
			Sizes: strconv.Itoa(size) + "x" + strconv.Itoa(size), Type: "image/png", Purpose: "maskable",
		})
	}
	manifest := struct {
		Name            string         `json:"name"`
		ShortName       string         `json:"short_name"`
		Description     string         `json:"description"`
		StartURL        string         `json:"start_url"`
		Scope           string         `json:"scope"`
		Display         string         `json:"display"`
		Orientation     string         `json:"orientation"`
		BackgroundColor string         `json:"background_color"`
		ThemeColor      string         `json:"theme_color"`
		Categories      []string       `json:"categories"`
		Icons           []manifestIcon `json:"icons"`
		Shortcuts       []struct {
			Name  string         `json:"name"`
			URL   string         `json:"url"`
			Icons []manifestIcon `json:"icons"`
		} `json:"shortcuts"`
	}{
		Name: name, ShortName: name, Description: description, StartURL: "/?source=pwa", Scope: "/",
		Display: "standalone", Orientation: "any", BackgroundColor: "#ffffff", ThemeColor: "#000000",
		Categories: []string{"utilities"},
		Icons:      icons,
		Shortcuts: []struct {
			Name  string         `json:"name"`
			URL   string         `json:"url"`
			Icons []manifestIcon `json:"icons"`
		}{{Name: "Preferences", URL: "/server/preferences?source=shortcut", Icons: []manifestIcon{{Src: "/static/icons/icon-96.png?v=" + assetStamp(), Sizes: "96x96", Type: "image/png"}}}},
	}
	body, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		http.Error(w, "manifest unavailable", http.StatusInternalServerError)
		return
	}

	if r.Method != http.MethodHead {
		_, _ = w.Write(body)
	}
}

// handleServiceWorker returns the build-stamped progressive enhancement worker.
func (s *Server) handleServiceWorker(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
	if s.setVersionedDocumentHeaders(w, r) {
		return
	}

	sw := strings.NewReplacer("__STAMP__", assetStamp(), "__RUNTIME_STAMP__", s.runtimeCSSStamp(), "__APP__", "anime").Replace(`const CACHE_VERSION = '__STAMP__';
const CACHE_PREFIX = '__APP__-cache-';
const CACHE_NAME = CACHE_PREFIX + CACHE_VERSION;
const PROFILE_CACHE = CACHE_PREFIX + 'profiles-' + CACHE_VERSION;
const STRINGS_CACHE = '__APP__-offline-strings';
const NAV_TIMEOUT_MS = 8000;
const PRECACHE_ASSETS = [
  '/static/css/common.css?v=__STAMP__',
  '/static/css/components.css?v=__STAMP__',
  '/static/css/public.css?v=__STAMP__',
  '/static/js/main.js?v=__STAMP__',
  '/static/icons/icon-192.png?v=__STAMP__',
  '/static/icons/icon-512.png?v=__STAMP__'
];
const DEFAULT_STRINGS = {
  lang: 'en', dir: 'ltr', title: 'Offline', heading: 'You are offline',
  message: 'This page could not be loaded and no cached copy is available. Check your connection and try again.'
};

self.addEventListener('install', event => {
  event.waitUntil(caches.open(CACHE_NAME).then(cache => cache.addAll(PRECACHE_ASSETS)));
});

self.addEventListener('activate', event => {
  event.waitUntil(caches.keys()
    .then(names => Promise.all(names
      .filter(name => name.startsWith(CACHE_PREFIX) && name !== CACHE_NAME && name !== PROFILE_CACHE)
      .map(name => caches.delete(name))))
    .then(() => self.clients.claim()));
});

self.addEventListener('message', event => {
  if (event.data?.type === 'SKIP_WAITING') self.skipWaiting();
  if (event.data?.type === 'SET_OFFLINE_PROFILE' && event.source?.id) {
    event.waitUntil(saveProfile(event.source.id, event.data));
  }
});

function profileRequest(clientId) {
  return new Request(self.location.origin + '/__offline_profile__/' + encodeURIComponent(clientId));
}

async function saveProfile(clientId, profile) {
  if (!clientId || !profile?.cacheKey || !profile?.lang || !profile?.dir) return;
  const cache = await caches.open(PROFILE_CACHE);
  await cache.put(profileRequest(clientId), new Response(JSON.stringify(profile), {
    headers: { 'Content-Type': 'application/json' }
  }));
}

async function readProfile(clientId) {
  if (!clientId) return null;
  try {
    const response = await (await caches.open(PROFILE_CACHE)).match(profileRequest(clientId));
    return response ? await response.json() : null;
  } catch (_) {
    return null;
  }
}

function pageCacheRequest(request, cacheKey) {
  const url = new URL(request.url);
  url.searchParams.set('__offline_key', cacheKey);
  return new Request(url.href, {
    method: 'GET',
    headers: request.headers,
    credentials: 'same-origin'
  });
}

function withTimeout(promise, milliseconds) {
  return new Promise((resolve, reject) => {
    const timer = setTimeout(() => reject(new Error('request timeout')), milliseconds);
    promise.then(
      value => { clearTimeout(timer); resolve(value); },
      error => { clearTimeout(timer); reject(error); }
    );
  });
}

self.addEventListener('fetch', event => {
  const request = event.request;
  const url = new URL(request.url);
  if (request.method !== 'GET' || url.origin !== self.location.origin) return;
  if (url.pathname.startsWith('/api/') || url.pathname === '/mcp') return;

  if (request.mode === 'navigate') {
    event.respondWith(withTimeout(fetch(request), NAV_TIMEOUT_MS)
      .then(async response => {
        const cache = await caches.open(CACHE_NAME);
        if (response.ok && !response.redirected && response.headers.get('X-Offline-Cache') === 'public') {
          const profile = {
            cacheKey: response.headers.get('X-Offline-Cache-Key'),
            lang: response.headers.get('X-Offline-Language'),
            dir: response.headers.get('X-Offline-Direction')
          };
          if (profile.cacheKey && profile.lang && profile.dir) {
            const targetClient = event.resultingClientId || event.clientId;
            await cache.put(pageCacheRequest(request, profile.cacheKey), response.clone());
            await saveProfile(targetClient, profile);
          }
        } else {
          const url = new URL(request.url);
          for (const key of await cache.keys()) {
            const cachedURL = new URL(key.url);
            const cachedKey = cachedURL.searchParams.get('__offline_key');
            cachedURL.searchParams.delete('__offline_key');
            if (cachedURL.origin === url.origin && cachedURL.pathname === url.pathname && cachedURL.search === url.search && cachedKey) {
              await cache.delete(key);
            }
          }
        }
        return response;
      })
      .catch(async () => {
        const profile = await readProfile(event.clientId);
        if (profile) {
          const cached = await (await caches.open(CACHE_NAME)).match(pageCacheRequest(request, profile.cacheKey));
          if (cached) return cached;
        }
        return offlineFallbackResponse(profile);
      })
      .catch(() => offlineFallbackResponse(null)));
    return;
  }

  if (url.pathname.startsWith('/static/')) {
    event.respondWith(caches.match(request)
      .then(cached => cached || fetch(request).then(async response => {
        if (response.ok && !response.redirected) {
          await (await caches.open(CACHE_NAME)).put(request, response.clone());
        }
        return response;
      }))
      .catch(() => new Response('', { status: 504, statusText: 'Gateway Timeout' })));
    return;
  }

  event.respondWith(fetch(request)
    .catch(async () => (await caches.match(request)) || new Response('', { status: 504, statusText: 'Gateway Timeout' }))
    .catch(() => new Response('', { status: 504, statusText: 'Gateway Timeout' })));
});

function escapeHTML(value) {
  return String(value).replace(/[&<>\"]/g, character => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '\"': '&quot;' })[character]);
}

async function offlineFallbackResponse(profile) {
  let strings = DEFAULT_STRINGS;
  try {
    const cache = await caches.open(STRINGS_CACHE);
    const stored = profile ? await cache.match('/offline-strings.json?lang=' + encodeURIComponent(profile.lang) + '&dir=' + encodeURIComponent(profile.dir)) : null;
    if (stored) strings = Object.assign({}, DEFAULT_STRINGS, await stored.json());
  } catch (_) {
    strings = DEFAULT_STRINGS;
  }
  const body = '<!doctype html><html lang="' + escapeHTML(strings.lang) + '" dir="' + escapeHTML(strings.dir) + '">' +
    '<head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">' +
    '<link rel="stylesheet" href="/static/css/common.css?v=__STAMP__">' +
    '<link rel="stylesheet" href="/static/css/runtime.css?v=__RUNTIME_STAMP__">' +
    '<link rel="stylesheet" href="/static/css/components.css?v=__STAMP__">' +
    '<link rel="stylesheet" href="/static/css/public.css?v=__STAMP__"><title>' + escapeHTML(strings.title) + '</title></head>' +
    '<body><main class="container container-sm"><section class="section-card"><h1>' + escapeHTML(strings.heading) + '</h1>' +
    '<p>' + escapeHTML(strings.message) + '</p></section></main></body></html>';
  return new Response(body, { status: 503, statusText: 'Service Unavailable', headers: { 'Content-Type': 'text/html; charset=utf-8' } });
}`)
	if r.Method != http.MethodHead {
		_, _ = w.Write([]byte(sw))
	}
}

func (s *Server) setVersionedDocumentHeaders(w http.ResponseWriter, r *http.Request) bool {
	stamp := assetStamp()
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("ETag", `"`+stamp+`"`)
	if r.Header.Get("If-None-Match") == `"`+stamp+`"` {
		w.WriteHeader(http.StatusNotModified)
		return true
	}
	return false
}

// handleHealthz returns a simple health check response
func (s *Server) handleHealthz(w http.ResponseWriter, r *http.Request) {
	if wantsJSON(r) {
		s.handleHealth(w, r)
		return
	}
	if prefersPlainText(r.Header.Get("Accept")) || plainTextHealthClient(r.UserAgent()) {
		s.handleHealthFrontendText(w, r)
		return
	}
	coreChecks := s.cachedCoreHealth()
	databaseStatus, cacheStatus := coreChecks.database, coreChecks.cache
	status, httpStatus := healthStatusFromSnapshot(coreChecks)
	projectName, projectTagline, projectDescription := s.healthProjectInfo()
	data := map[string]interface{}{
		"Title": "Service health", "Description": "Current health status for the Anime Quotes service.",
		"ProjectName": projectName, "ProjectTagline": projectTagline, "ProjectDescription": projectDescription,
		"ContentTemplate": "health-content", "Page": "healthz", "Version": Version,
		"TotalQuotes": s.animeService.GetTotalQuotes(), "StartedAt": s.startTime.UTC().Format(time.RFC3339), "HealthStatus": status,
		"PendingRestart": coreChecks.pendingRestart, "RestartReasons": append([]string(nil), coreChecks.restartReasons...), "Maintenance": coreChecks.maintenance,
		"MaintenanceInfo":               coreChecks.maintenanceInfo,
		"MaintenanceSinceDisplay":       s.humanHealthTimestamp(r, coreChecks.maintenanceInfo.Since.Format(time.RFC3339), s.resolvedLanguage(r)),
		"MaintenanceLastAttemptDisplay": s.healthTimePointerDisplay(r, coreChecks.maintenanceInfo.SelfHealing.LastAttempt, s.resolvedLanguage(r)),
		"MaintenanceNextAttemptDisplay": s.healthTimePointerDisplay(r, coreChecks.maintenanceInfo.SelfHealing.NextAttempt, s.resolvedLanguage(r)),
		"GoVersion":                     runtime.Version(), "CommitID": CommitID, "BuildDate": BuildDate, "BuildDateDisplay": s.humanHealthTimestamp(r, BuildDate, s.resolvedLanguage(r)), "Uptime": coreChecks.uptime, "UptimeDisplay": humanHealthUptime(coreChecks.uptime, s.resolvedLanguage(r)),
		"Mode": coreChecks.mode, "DBType": coreChecks.databaseType, "DBLocality": coreChecks.databaseLocality,
		"Timestamp": coreChecks.timestamp.Format(time.RFC3339), "DatabaseStatus": databaseStatus,
		"TimestampDisplay": s.humanHealthTimestamp(r, coreChecks.timestamp.Format(time.RFC3339), s.resolvedLanguage(r)),
		"HealthTorEnabled": coreChecks.torEnabled, "HealthTorRunning": coreChecks.torRunning, "TorState": coreChecks.torState, "TorStatus": coreChecks.torStatus, "TorHostname": coreChecks.torHostname,
		"I2PStatus": coreChecks.i2pStatus, "I2PState": coreChecks.i2pState, "HealthI2PEnabled": coreChecks.i2pEnabled, "HealthI2PRunning": coreChecks.i2pRunning, "I2PHostname": coreChecks.i2pHostname, "I2PProvider": coreChecks.i2pProvider, "CacheStatus": cacheStatus, "DiskStatus": coreChecks.disk, "SchedulerStatus": coreChecks.scheduler,
		"RequestsTotal": coreChecks.requestsTotal, "RequestsTotalDisplay": formatHealthCount(coreChecks.requestsTotal),
		"Requests24h": coreChecks.requests24h, "Requests24hDisplay": formatHealthCount(coreChecks.requests24h),
		"ActiveConnections": s.activeConns.Load(), "ActiveConnectionsDisplay": formatHealthCount(s.activeConns.Load()), "CacheFallback": coreChecks.cacheFallback,
		"CoreChecks": healthCoreRows(coreChecks),
	}
	datasetChecks := make([]map[string]string, 0, len(coreChecks.datasets))
	healthLanguage := s.resolvedLanguage(r)
	for _, key := range coreChecks.datasetOrder {
		check := coreChecks.datasets[key]
		if check == "" {
			continue
		}
		row := map[string]string{"Key": key, "Status": check, "LabelKey": "health.check." + key}
		if strings.HasPrefix(key, "blocklist_") {
			row["LabelKey"] = "health.check_kind.blocklist"
			row["ID"] = strings.TrimPrefix(key, "blocklist_")
			row["Placeholder"] = "id"
		} else if i18n.Translate(healthLanguage, row["LabelKey"]) == row["LabelKey"] {
			row["LabelKey"] = "health.check.unknown"
			row["ID"] = key
			row["Placeholder"] = "key"
		}
		datasetChecks = append(datasetChecks, row)
	}
	data["DatasetChecks"] = datasetChecks
	degradedReasons := make([]map[string]string, 0, len(coreChecks.degradedReasons))
	if status == "degraded" {
		for _, reason := range coreChecks.degradedReasons {
			degradedReasons = append(degradedReasons, map[string]string{"Key": reason, "LabelKey": "health.degraded_reasons." + reason})
		}
	}
	data["DegradedReasons"] = degradedReasons
	data["HealthStatus"] = status
	if err := s.renderPageWithStatus(w, r, data, httpStatus); err != nil {
		log.Printf("Error rendering health page: %v", err)
	}
}

func (s *Server) handleAPIRoot(w http.ResponseWriter, r *http.Request) {
	respondJSON(w, http.StatusOK, map[string]interface{}{"name": "anime", "version": Version, "routes": apiRouteIndex()})
}

func healthCoreRows(checks coreHealthChecks) []map[string]string {
	rows := []map[string]string{
		{"Key": "database", "LabelKey": "health.check.database", "Status": checks.database},
		{"Key": "cache", "LabelKey": "health.check.cache", "Status": checks.cache},
		{"Key": "disk", "LabelKey": "health.check.disk", "Status": checks.disk},
		{"Key": "scheduler", "LabelKey": "health.check.scheduler", "Status": checks.scheduler},
	}
	if status := overlayCheck(checks.torStatus); status != "" {
		rows = append(rows, map[string]string{"Key": "tor", "LabelKey": "health.check.tor", "Status": status})
	}
	if status := overlayCheck(checks.i2pStatus); status != "" {
		rows = append(rows, map[string]string{"Key": "i2p", "LabelKey": "health.check.i2p", "Status": status})
	}
	return rows
}
