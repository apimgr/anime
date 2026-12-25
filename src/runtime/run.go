package runtime

import (
	"context"
	"crypto/tls"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"reflect"
	goruntime "runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/apimgr/anime/src/anime"
	"github.com/apimgr/anime/src/backup"
	"github.com/apimgr/anime/src/common/i18n"
	"github.com/apimgr/anime/src/config"
	"github.com/apimgr/anime/src/database"
	"github.com/apimgr/anime/src/instance"
	"github.com/apimgr/anime/src/logging"
	"github.com/apimgr/anime/src/logrotate"
	"github.com/apimgr/anime/src/mode"
	"github.com/apimgr/anime/src/paths"
	"github.com/apimgr/anime/src/scheduler"
	"github.com/apimgr/anime/src/securitydata"
	"github.com/apimgr/anime/src/server"
	"github.com/apimgr/anime/src/updater"
)

type runOptions struct {
	directories       paths.Directories
	configPath        string
	databaseDir       string
	serverPort        string
	serverAddress     string
	pidFile           string
	preboundListeners map[string]net.Listener
	startedElevated   bool
}

var processRunOptions runOptions
var runtimeReadyNotifier func(net.Addr)
var schedulerLogMu sync.Mutex

var errRuntimeRestart = errors.New("staged update requires privileged restart")

func Run(ctx context.Context, cfg *config.Config) error {
	return run(ctx, cfg)
}

func IsRestartRequired(err error) bool {
	return errors.Is(err, errRuntimeRestart)
}

// run starts the production server runtime and returns after graceful shutdown.
func run(ctx context.Context, cfg *config.Config) (returnErr error) {
	if cfg == nil {
		return errors.New("runtime configuration is required")
	}
	startedAt := time.Now()
	options := processRunOptions
	directories := options.directories
	if directories.Config == "" {
		directories = paths.ResolveDefaultDirectories(projectName)
	}
	if cfg.ConfigDir != "" {
		directories.Config = cfg.ConfigDir
	}
	if cfg.DataDir != "" {
		directories.Data = cfg.DataDir
	}
	if directories.DB == "" || directories.Data != options.directories.Data {
		directories.DB = filepath.Join(directories.Data, "db")
	}
	if options.databaseDir == "" {
		options.databaseDir = directories.DB
	}
	if options.configPath == "" {
		options.configPath = filepath.Join(directories.Config, "server.yml")
	}
	if options.serverPort == "" {
		options.serverPort = cfg.Server.Port
	}
	if options.serverAddress == "" {
		options.serverAddress = cfg.Server.Address
	}
	if options.serverAddress == "" {
		options.serverAddress = "::"
	}
	options.serverAddress = strings.Trim(options.serverAddress, "[]")
	if options.serverPort == "" {
		return errors.New("runtime server port is required")
	}
	configDir, dataDir, cacheDir := directories.Config, directories.Data, directories.Cache
	logsDir, backupDir, databaseDir := directories.Logs, directories.Backup, options.databaseDir
	configPath := options.configPath
	startedElevated := options.startedElevated
	serverPort, serverAddress := options.serverPort, options.serverAddress
	preboundListeners, err := ensureRuntimeListeners(options.preboundListeners, serverPort, serverAddress)
	if err != nil {
		return fmt.Errorf("prepare server listeners: %w", err)
	}
	var db *database.Database
	var srv *server.Server
	var appScheduler *scheduler.Scheduler
	var schedulerLog *os.File
	var accessLogFile *os.File
	var accessLogMu sync.Mutex
	var logManager *logging.Manager
	var configWatcher *config.Watcher
	serverReady := false
	logger := log.Default()
	previousLogWriter, previousLogFlags := logger.Writer(), logger.Flags()
	defer func() {
		logger.SetOutput(previousLogWriter)
		logger.SetFlags(previousLogFlags)
		if logManager != nil {
			_ = logManager.Close()
		}
	}()
	cleanupComplete := false
	defer func() {
		if cleanupComplete {
			return
		}
		if returnErr != nil && logManager != nil {
			event := "server.start_failed"
			if serverReady {
				event = "server.failed"
			}
			_ = logging.RecordAudit(logging.AuditRecord{Event: event, Category: "server", Severity: "error", Actor: logging.AuditActor{Type: "system"}, Details: map[string]any{"reason": returnErr.Error()}, Result: "failure"})
		}
		if configWatcher != nil {
			_ = configWatcher.Close()
		}
		if appScheduler != nil {
			appScheduler.Stop()
		}
		if srv != nil {
			shutdownCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			_ = srv.Shutdown(shutdownCtx)
			cancel()
			_ = srv.CloseOverlayListeners()
		}
		if schedulerLog != nil {
			_ = schedulerLog.Close()
		}
		if accessLogFile != nil {
			_ = closeAccessLog(&accessLogFile, &accessLogMu)
		}
		if options.pidFile != "" {
			if err := instance.RemovePIDFile(options.pidFile, os.Getpid()); err != nil {
				log.Printf("remove PID file failed: %v", err)
			}
		}
		if db != nil && db.SQL != nil {
			_ = db.SQL.Close()
		}
		if srv == nil {
			for _, listener := range preboundListeners {
				_ = listener.Close()
			}
		}
	}()
	var liveConfig atomic.Pointer[config.Config]
	liveConfig.Store(cfg)
	logManager, err = logging.Open(logsDir, configuredLogs(cfg), previousLogWriter)
	if err != nil {
		return fmt.Errorf("initialize configured logs: %w", err)
	}
	logger.SetFlags(0)
	logger.SetOutput(logManager)
	logManager.WriteEvent("server", "INFO", i18n.TranslateFormat(cfg.Server.I18n.DefaultLanguage, "startup.runtime_starting", map[string]string{"version": server.Version}))
	for _, key := range cfg.GeneratedSecrets {
		if err := logging.RecordAudit(logging.AuditRecord{Event: "config.secret_generated", Category: "config", Severity: "info", Actor: logging.AuditActor{Type: "system"}, Target: map[string]any{"type": "config_secret", "id": key}, Details: map[string]any{"key": key}, Result: "success"}); err != nil {
			log.Printf("generated secret audit event failed key=%q", key)
		}
	}
	var watchErr error
	db, err = database.Open(cfg.Server.Database, databaseDir)
	if err != nil {
		return fmt.Errorf("open application database: %w", err)
	}

	// Initialize anime service with embedded data
	log.Printf("%s", i18n.Translate(cfg.Server.I18n.DefaultLanguage, "startup.initializing_service"))
	animeService, err := anime.NewService(animeData)
	if err != nil {
		return fmt.Errorf("initialize anime service: %w", err)
	}

	log.Printf("%s", i18n.TranslateFormat(cfg.Server.I18n.DefaultLanguage, "startup.runtime_quotes_loaded", map[string]string{"count": strconv.Itoa(animeService.GetTotalQuotes())}))

	// Create and start HTTP server
	srv, err = server.NewServer(animeService, cfg, serverPort, serverAddress, db)
	if err != nil {
		_ = db.SQL.Close()
		return fmt.Errorf("create server: %w", err)
	}
	accessLogFile, accessLogFormat, err := openAccessLog(logsDir, cfg.Server.Logs.Access, cfg.Server.Logging.AccessFormat)
	if err != nil {
		return fmt.Errorf("open access log: %w", err)
	}
	srv.SetAccessLogger(accessLogFile, accessLogFormat)
	if previous, newVersion, ok, recordErr := updater.ConsumeApplied(dataDir); recordErr != nil {
		log.Printf("update.applied_record_read_failed: %v", recordErr)
	} else if ok {
		details, _ := json.Marshal(map[string]string{"previous_version": previous, "new_version": newVersion})
		if _, auditErr := db.SQL.Exec(`INSERT INTO audit_log (timestamp, level, category, action, target_type, target_id, details, success) VALUES (?, 'info', 'update', 'update.installed', 'version', ?, ?, 1)`, time.Now().Unix(), newVersion, string(details)); auditErr != nil {
			log.Printf("update install audit failed: %v", auditErr)
		}
		srv.QueueStartupEvent("update_installed", "INFO", "the application update was installed successfully", "update_installed:"+newVersion, map[string]string{"previous_version": previous, "new_version": newVersion})
	}
	if failedVersion, reason, ok, recordErr := updater.ConsumeFailure(dataDir); recordErr != nil {
		log.Printf("update.failure_record_read_failed: %v", recordErr)
	} else if ok {
		details, _ := json.Marshal(map[string]string{"version": failedVersion, "reason": reason})
		if _, auditErr := db.SQL.Exec(`INSERT INTO audit_log (timestamp, level, category, action, target_type, target_id, details, success) VALUES (?, 'error', 'update', 'update.failed', 'version', ?, ?, 0)`, time.Now().Unix(), failedVersion, string(details)); auditErr != nil {
			log.Printf("update failure audit failed: %v", auditErr)
		}
		srv.QueueStartupEvent("update_failed", "ERROR", "the staged update could not be installed; the previous application remains active", "update_failed:"+failedVersion, map[string]string{"version": failedVersion, "reason": reason})
	}
	if err := srv.StartOverlayListeners(cfg, configDir, dataDir, logsDir); err != nil {
		return fmt.Errorf("start overlay listeners: %w", err)
	}
	srv.SetPreboundListeners(preboundListeners)
	updateRestart := make(chan struct{}, 1)

	// The in-process scheduler owns recurring maintenance. GeoIP's first update
	// runs immediately and its normal refresh runs weekly.
	appScheduler = scheduler.New()
	schedulerLog, err = os.OpenFile(filepath.Join(logsDir, "scheduler.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return fmt.Errorf("open scheduler log: %w", err)
	}
	appScheduler.SetLogger(func(level, message string) {
		schedulerLogMu.Lock()
		defer schedulerLogMu.Unlock()
		_, _ = fmt.Fprintf(schedulerLog, "%s level=%s %s\n", time.Now().UTC().Format(time.RFC3339), level, message)
	})
	if err := appScheduler.SetTimezone(cfg.Server.Scheduler.Timezone); err != nil {
		_ = schedulerLog.Close()
		return fmt.Errorf("invalid scheduler timezone: %w", err)
	}
	beginScheduledTask := func(name string, dedicatedFailureEvent ...string) func(time.Duration, error) {
		return srv.BeginScheduledTaskAttempt(name, appScheduler.WillRetry(name), dedicatedFailureEvent...)
	}
	healthSchedule := cfg.Server.Scheduler.Tasks["healthcheck_self"]
	if healthSchedule.Schedule == "" {
		healthSchedule.Schedule = "@every 5m"
	}
	healthInterval := scheduler.ParseInterval(healthSchedule.Schedule)
	appScheduler.AddContextTaskWithSchedule("healthcheck_self", healthSchedule.Schedule, healthInterval, parseSchedulerTaskTimeout("healthcheck_self", healthSchedule.Timeout, healthInterval), healthSchedule.RetryOnFail, parseTaskRetryDelay(healthSchedule.RetryDelay), func(ctx context.Context) error {
		finish := beginScheduledTask("healthcheck_self")
		started := time.Now()
		err := db.SQL.PingContext(ctx)
		finish(time.Since(started), err)
		return err
	})
	healthProbeSchedule := cfg.Server.Scheduler.Tasks["health_probe"]
	if healthProbeSchedule.Schedule == "" {
		healthProbeSchedule.Schedule = "@every 30s"
	}
	appScheduler.AddContextTaskWithSchedule("health_probe", healthProbeSchedule.Schedule, 30*time.Second, parseSchedulerTaskTimeout("health_probe", healthProbeSchedule.Timeout, 30*time.Second), false, 0, func(ctx context.Context) error {
		finish := beginScheduledTask("health_probe")
		started := time.Now()
		if err := ctx.Err(); err != nil {
			finish(time.Since(started), err)
			return err
		}
		srv.RefreshHealth()
		finish(time.Since(started), nil)
		return nil
	})
	geoIPSchedule := cfg.Server.Scheduler.Tasks["geoip_update"]
	if geoIPSchedule.Schedule == "" {
		geoIPSchedule.Schedule = "0 3 * * 0"
	}
	geoIPInterval := scheduler.ParseInterval(geoIPSchedule.Schedule)
	appScheduler.AddContextTaskWithSchedule("geoip_update", geoIPSchedule.Schedule, geoIPInterval, parseSchedulerTaskTimeout("geoip_update", geoIPSchedule.Timeout, geoIPInterval), geoIPSchedule.RetryOnFail, parseTaskRetryDelay(geoIPSchedule.RetryDelay), func(ctx context.Context) error {
		finish := beginScheduledTask("geoip_update")
		started := time.Now()
		err := srv.UpdateGeoIPContext(ctx)
		finish(time.Since(started), err)
		return err
	})
	if geoIPSchedule.Enabled != nil && !*geoIPSchedule.Enabled {
		appScheduler.DisableTask("geoip_update")
	}
	blocklistSchedule := cfg.Server.Scheduler.Tasks["blocklist_update"]
	if blocklistSchedule.Schedule == "" {
		blocklistSchedule.Schedule = "0 4 * * *"
	}
	blocklistInterval := scheduler.ParseInterval(blocklistSchedule.Schedule)
	appScheduler.AddContextTaskWithSchedule("blocklist_update", blocklistSchedule.Schedule, blocklistInterval, parseSchedulerTaskTimeout("blocklist_update", blocklistSchedule.Timeout, blocklistInterval), blocklistSchedule.RetryOnFail, parseTaskRetryDelay(blocklistSchedule.RetryDelay), func(ctx context.Context) error {
		started := time.Now()
		finish := beginScheduledTask("blocklist_update")
		taskErr := srv.UpdateBlocklistsContext(ctx)
		finish(time.Since(started), taskErr)
		return taskErr
	})
	if blocklistSchedule.Enabled != nil && !*blocklistSchedule.Enabled {
		appScheduler.DisableTask("blocklist_update")
	}
	cveSchedule := cfg.Server.Scheduler.Tasks["cve_update"]
	if cveSchedule.Schedule == "" {
		cveSchedule.Schedule = "0 5 * * *"
	}
	cveInterval := scheduler.ParseInterval(cveSchedule.Schedule)
	appScheduler.AddContextTaskWithSchedule("cve_update", cveSchedule.Schedule, cveInterval, parseSchedulerTaskTimeout("cve_update", cveSchedule.Timeout, cveInterval), cveSchedule.RetryOnFail, parseTaskRetryDelay(cveSchedule.RetryDelay), func(ctx context.Context) error {
		started := time.Now()
		finish := beginScheduledTask("cve_update")
		currentConfig := liveConfig.Load()
		securityDataDir := securityDirectory(currentConfig, dataDir)
		var taskErr error
		nvdErr := securitydata.UpdateNVD(ctx, filepath.Join(securityDataDir, "cve"), currentConfig.Data.CVE.Source, nil, time.Now().UTC())
		taskErr = nvdErr
		var trivyErr error
		if currentConfig.Data.Trivy.Enabled {
			trivyErr = securitydata.UpdateTrivy(ctx, filepath.Join(securityDataDir, "trivy"), currentConfig.Data.Trivy.Source, nil, time.Now().UTC())
			if trivyErr != nil {
				if taskErr != nil {
					taskErr = fmt.Errorf("NVD: %v; Trivy: %w", taskErr, trivyErr)
				} else {
					taskErr = trivyErr
				}
			}
		}
		srv.RefreshHealth()
		if nvdErr != nil {
			var sourceFailure *securitydata.NVDFailure
			if errors.As(nvdErr, &sourceFailure) && (sourceFailure.Class == "GONE" || sourceFailure.Class == "CONFIGURATION") {
				srv.MarkHealthDatasetsError("cve_nvd")
			} else {
				srv.MarkHealthDatasetsDegraded("cve_nvd")
			}
		}
		if trivyErr != nil {
			srv.MarkHealthDatasetsDegraded("trivy_db")
		}
		finish(time.Since(started), taskErr)
		return taskErr
	})
	if cveSchedule.Enabled != nil && !*cveSchedule.Enabled {
		appScheduler.DisableTask("cve_update")
	}
	logRotationSchedule := cfg.Server.Scheduler.Tasks["log_rotation"]
	if logRotationSchedule.Schedule == "" {
		logRotationSchedule.Schedule = "0 0 * * *"
	}
	logRotationInterval := scheduler.ParseInterval(logRotationSchedule.Schedule)
	appScheduler.AddContextTaskWithSchedule("log_rotation", logRotationSchedule.Schedule, logRotationInterval, parseSchedulerTaskTimeout("log_rotation", logRotationSchedule.Timeout, logRotationInterval), false, 0, func(ctx context.Context) error {
		started := time.Now()
		finish := beginScheduledTask("log_rotation")
		if err := ctx.Err(); err != nil {
			finish(time.Since(started), err)
			return err
		}
		currentLogs := liveConfig.Load().Server.Logs
		_, auditErr := logManager.RotateAuditIfDue(time.Now())
		taskErr := logrotate.Rotate(logsDir, logRotationPolicies(currentLogs), time.Now())
		if taskErr == nil {
			taskErr = logManager.Reopen()
		}
		if taskErr == nil {
			currentConfig := liveConfig.Load()
			taskErr = reopenAccessLog(&accessLogFile, &accessLogMu, srv, logsDir, currentConfig.Server.Logs.Access, currentConfig.Server.Logging.AccessFormat)
		}
		taskErr = errors.Join(taskErr, auditErr)
		finish(time.Since(started), taskErr)
		return taskErr
	})
	if logRotationSchedule.Enabled != nil && !*logRotationSchedule.Enabled {
		appScheduler.DisableTask("log_rotation")
	}
	sslSchedule := cfg.Server.Scheduler.Tasks["ssl_renewal"]
	if sslSchedule.Schedule == "" {
		sslSchedule.Schedule = "0 3 * * *"
	}
	sslInterval := scheduler.ParseInterval(sslSchedule.Schedule)
	appScheduler.AddContextTaskWithSchedule("ssl_renewal", sslSchedule.Schedule, sslInterval, parseSchedulerTaskTimeout("ssl_renewal", sslSchedule.Timeout, sslInterval), false, 0, func(ctx context.Context) error {
		started := time.Now()
		finish := beginScheduledTask("ssl_renewal", "ssl_renewal_failed")
		taskErr := srv.RenewSSLCertificateContext(ctx)
		finish(time.Since(started), taskErr)
		return taskErr
	})
	if sslSchedule.Enabled != nil && !*sslSchedule.Enabled {
		appScheduler.DisableTask("ssl_renewal")
	}
	securityCleanupSchedule := cfg.Server.Scheduler.Tasks["security_cleanup"]
	if securityCleanupSchedule.Schedule == "" {
		securityCleanupSchedule.Schedule = "30 3 * * *"
	}
	securityCleanupInterval := scheduler.ParseInterval(securityCleanupSchedule.Schedule)
	appScheduler.AddContextTaskWithSchedule("security_cleanup", securityCleanupSchedule.Schedule, securityCleanupInterval, parseSchedulerTaskTimeout("security_cleanup", securityCleanupSchedule.Timeout, securityCleanupInterval), false, 0, func(ctx context.Context) error {
		started := time.Now()
		finish := beginScheduledTask("security_cleanup")
		taskErr := server.CleanupSecurityReports(ctx, db, liveConfig.Load().Server.Security.Reports.RetentionDays, configDir, time.Now().UTC())
		finish(time.Since(started), taskErr)
		return taskErr
	})
	if securityCleanupSchedule.Enabled != nil && !*securityCleanupSchedule.Enabled {
		appScheduler.DisableTask("security_cleanup")
	}
	keyserverSchedule := cfg.Server.Scheduler.Tasks["keyserver_retry"]
	if keyserverSchedule.Schedule == "" {
		keyserverSchedule.Schedule = "@every 15m"
	}
	keyserverInterval := scheduler.ParseInterval(keyserverSchedule.Schedule)
	appScheduler.AddContextTaskWithSchedule("keyserver_retry", keyserverSchedule.Schedule, keyserverInterval, parseSchedulerTaskTimeout("keyserver_retry", keyserverSchedule.Timeout, keyserverInterval), keyserverSchedule.RetryOnFail, parseTaskRetryDelay(keyserverSchedule.RetryDelay), func(ctx context.Context) error {
		started := time.Now()
		finish := beginScheduledTask("keyserver_retry")
		taskErr := server.RetrySecurityPGPKey(ctx, liveConfig.Load(), db.SQL)
		finish(time.Since(started), taskErr)
		return taskErr
	})
	if keyserverSchedule.Enabled != nil && !*keyserverSchedule.Enabled {
		appScheduler.DisableTask("keyserver_retry")
	}
	tokenCleanupSchedule := cfg.Server.Scheduler.Tasks["token_cleanup"]
	if tokenCleanupSchedule.Schedule == "" {
		tokenCleanupSchedule.Schedule = "@every 15m"
	}
	tokenCleanupInterval := scheduler.ParseInterval(tokenCleanupSchedule.Schedule)
	appScheduler.AddContextTaskWithSchedule("token_cleanup", tokenCleanupSchedule.Schedule, tokenCleanupInterval, parseSchedulerTaskTimeout("token_cleanup", tokenCleanupSchedule.Timeout, tokenCleanupInterval), false, 0, func(ctx context.Context) error {
		started := time.Now()
		finish := beginScheduledTask("token_cleanup")
		_, taskErr := db.SQL.ExecContext(ctx, `DELETE FROM captcha_challenges WHERE expires_at <= ?`, time.Now().UTC().Format(time.RFC3339))
		if idlePurgeDays := liveConfig.Load().Server.Tokens.IdlePurgeDays; taskErr == nil && idlePurgeDays > 0 {
			cutoff := time.Now().UTC().AddDate(0, 0, -idlePurgeDays).Unix()
			_, taskErr = db.SQL.ExecContext(ctx, `DELETE FROM owners WHERE last_seen_at < ?`, cutoff)
		}
		finish(time.Since(started), taskErr)
		return taskErr
	})
	if tokenCleanupSchedule.Enabled != nil && !*tokenCleanupSchedule.Enabled {
		appScheduler.DisableTask("token_cleanup")
	}
	diskSchedule := cfg.Server.Scheduler.Tasks["disk_check"]
	if diskSchedule.Schedule == "" {
		diskSchedule.Schedule = "@every 5m"
	}
	diskInterval := scheduler.ParseInterval(diskSchedule.Schedule)
	appScheduler.AddContextTaskWithSchedule("disk_check", diskSchedule.Schedule, diskInterval, parseSchedulerTaskTimeout("disk_check", diskSchedule.Timeout, diskInterval), diskSchedule.RetryOnFail, parseTaskRetryDelay(diskSchedule.RetryDelay), func(ctx context.Context) error {
		started := time.Now()
		finish := beginScheduledTask("disk_check")
		taskErr := checkDiskSpace(ctx, db.SQL, srv, []string{dataDir, logsDir, backupDir}, liveConfig.Load().Server.Notifications.DiskLow)
		finish(time.Since(started), taskErr)
		return taskErr
	})
	if diskSchedule.Enabled != nil && !*diskSchedule.Enabled {
		appScheduler.DisableTask("disk_check")
	}
	updateSchedule := cfg.Server.Scheduler.Tasks["update_check"]
	if updateSchedule.Schedule == "" {
		updateSchedule.Schedule = "0 6 * * *"
	}
	updateInterval := scheduler.ParseInterval(updateSchedule.Schedule)
	appScheduler.AddContextTaskWithSchedule("update_check", updateSchedule.Schedule, updateInterval, parseSchedulerTaskTimeout("update_check", updateSchedule.Timeout, updateInterval), updateSchedule.RetryOnFail, parseTaskRetryDelay(updateSchedule.RetryDelay), func(ctx context.Context) error {
		started := time.Now()
		finish := beginScheduledTask("update_check")
		currentConfig := liveConfig.Load()
		ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
		defer cancel()
		epoch, _ := strconv.ParseInt(BuildEpoch, 10, 64)
		release, taskErr := updater.NewClient().CheckEligible(ctx, Version, currentConfig.Server.Update.Branch, epoch, currentConfig.Server.Update.DeferDays)
		if taskErr == nil {
			taskErr = recordUpdateCheck(ctx, db.SQL, currentConfig.Server.Update.Branch, Version, release, time.Now().UTC())
		}
		if taskErr == nil && release != nil {
			var notified string
			lookupErr := db.SQL.QueryRowContext(ctx, `SELECT value FROM config WHERE key = 'update.notified_version'`).Scan(&notified)
			if lookupErr != nil && !errors.Is(lookupErr, sql.ErrNoRows) {
				taskErr = lookupErr
			}
			if taskErr == nil && notified != release.TagName {
				log.Printf("update.available version=%q channel=%q", release.TagName, currentConfig.Server.Update.Branch)
				manualCommand := commandName() + " --update yes"
				if directories.System && !startedElevated {
					manualCommand = "sudo " + manualCommand
				}
				if notifyErr := srv.SendOperatorEvent("update_available", "WARN", "a newer application version is available", "", map[string]string{"version": Version, "new_version": release.TagName, "channel": currentConfig.Server.Update.Branch, "manual_command": manualCommand}); notifyErr != nil {
					log.Printf("update available notification failed: %v", notifyErr)
				}
				if bool(currentConfig.Server.Update.AutoInstall) && startedElevated {
					updateDir := filepath.Join(dataDir, "update")
					stageErr := updater.NewClient().Stage(ctx, release, updateDir, currentConfig.Server.Update.Branch)
					if stageErr == nil {
						details, _ := json.Marshal(map[string]string{"version": release.TagName})
						_, taskErr = db.SQL.ExecContext(ctx, `INSERT INTO audit_log (timestamp, level, category, action, target_type, target_id, details, success) VALUES (?, 'info', 'update', 'update.staged', 'version', ?, ?, 1)`, time.Now().Unix(), release.TagName, string(details))
						if taskErr != nil {
							log.Printf("update staged audit failed: %v", taskErr)
						}
						if notifyErr := srv.SendOperatorEvent("update_staged", "INFO", "an update is staged and a restart will apply it", "update_staged:"+release.TagName, map[string]string{"version": release.TagName}); notifyErr != nil {
							log.Printf("update staged notification failed: %v", notifyErr)
						}
						select {
						case updateRestart <- struct{}{}:
						default:
						}
					} else {
						taskErr = stageErr
						details, _ := json.Marshal(map[string]string{"version": release.TagName, "reason": stageErr.Error()})
						if _, auditErr := db.SQL.ExecContext(ctx, `INSERT INTO audit_log (timestamp, level, category, action, target_type, target_id, details, success) VALUES (?, 'error', 'update', 'update.failed', 'version', ?, ?, 0)`, time.Now().Unix(), release.TagName, string(details)); auditErr != nil {
							log.Printf("update failure audit failed: %v", auditErr)
						}
						if notifyErr := srv.SendOperatorEvent("update_failed", "ERROR", "the update could not be staged; the running version is unchanged", "update_failed:"+release.TagName, map[string]string{"version": release.TagName, "reason": stageErr.Error()}); notifyErr != nil {
							log.Printf("update failure notification failed: %v", notifyErr)
						}
					}
				} else if bool(currentConfig.Server.Update.AutoInstall) && !startedElevated {
					details, _ := json.Marshal(map[string]string{"reason": "not_elevated", "version": release.TagName})
					_, auditErr := db.SQL.ExecContext(ctx, `INSERT INTO audit_log (timestamp, level, category, action, target_type, target_id, details, success) VALUES (?, 'info', 'update', 'update.install_skipped', 'version', ?, ?, 0)`, time.Now().Unix(), release.TagName, string(details))
					if auditErr != nil {
						taskErr = auditErr
					}
				}
				if _, persistErr := db.SQL.ExecContext(ctx, `INSERT OR REPLACE INTO config (key, value, type, updated_at) VALUES ('update.notified_version', ?, 'string', ?)`, release.TagName, time.Now().Unix()); persistErr != nil && taskErr == nil {
					taskErr = persistErr
				}
			}
		}
		finish(time.Since(started), taskErr)
		return taskErr
	})
	if updateSchedule.Enabled != nil && !*updateSchedule.Enabled {
		appScheduler.DisableTask("update_check")
	}
	backupSchedule := cfg.Server.Scheduler.Tasks["backup_daily"]
	if backupSchedule.Schedule == "" {
		backupSchedule.Schedule = "0 2 * * *"
	}
	backupInterval := scheduler.ParseInterval(backupSchedule.Schedule)
	appScheduler.AddContextTaskWithSchedule("backup_daily", backupSchedule.Schedule, backupInterval, parseSchedulerTaskTimeout("backup_daily", backupSchedule.Timeout, backupInterval), backupSchedule.RetryOnFail, parseTaskRetryDelay(backupSchedule.RetryDelay), func(ctx context.Context) error {
		currentConfig := liveConfig.Load()
		schedulerLocation, locationErr := time.LoadLocation(currentConfig.Server.Scheduler.Timezone)
		if locationErr != nil {
			schedulerLocation = time.UTC
		}
		started := time.Now()
		finish := beginScheduledTask("backup_daily", "backup_failed")
		if err := os.MkdirAll(backupDir, 0700); err != nil {
			finish(time.Since(started), err)
			return fmt.Errorf("create backup directory: %w", err)
		}
		if reason, diskErr := backupDiskSkipReason(backupDir, currentConfig.Server.Backup.EncryptionPassword, currentConfig.Server.Maintenance.Cleanup.DiskThreshold); diskErr != nil {
			finish(time.Since(started), diskErr)
			return diskErr
		} else if reason != "" {
			log.Printf("backup.skipped_disk_full level=ERROR reason=%q", reason)
			if auditErr := recordBackupSkippedContext(ctx, db.SQL, reason); auditErr != nil {
				log.Printf("backup skipped audit failed: %v", auditErr)
			}
			diskErr = fmt.Errorf("%w: %s", scheduler.ErrSkipped, reason)
			finish(time.Since(started), diskErr)
			return diskErr
		}
		snapshotAt := time.Now().UTC()
		name := "anime_backup_" + snapshotAt.In(schedulerLocation).Format("2006-01-02") + ".tar.gz"
		if currentConfig.Server.Backup.EncryptionPassword != "" {
			name += ".enc"
		}
		output := filepath.Join(backupDir, name)
		if _, statErr := os.Lstat(output); statErr == nil {
			name = "anime_backup_" + snapshotAt.In(schedulerLocation).Format("2006-01-02_150405") + ".tar.gz"
			if currentConfig.Server.Backup.EncryptionPassword != "" {
				name += ".enc"
			}
			output = filepath.Join(backupDir, name)
		} else if !os.IsNotExist(statErr) {
			finish(time.Since(started), statErr)
			return statErr
		}
		options := backup.CreateOptions{ConfigDir: configDir, DataDir: dataDir, CacheDir: cacheDir, AppVersion: Version, Password: currentConfig.Server.Backup.EncryptionPassword, Compliance: currentConfig.Server.Compliance.Enabled(), SnapshotAt: snapshotAt}
		basePath, _, baseErr := backup.NewestFull(backupDir, currentConfig.Server.Backup.EncryptionPassword)
		var taskErr error
		if baseErr == nil {
			incrementalName := "anime-daily.tar.gz"
			if currentConfig.Server.Backup.EncryptionPassword != "" {
				incrementalName += ".enc"
			}
			incrementalPath := filepath.Join(backupDir, incrementalName)
			incrementalOptions := options
			incrementalOptions.OutputPath = incrementalPath
			incremental, incErr := backup.CreateIncrementalContext(ctx, incrementalOptions, basePath)
			if incErr != nil {
				taskErr = incErr
			} else {
				taskErr = recordBackupHistoryContext(ctx, db.SQL, incrementalPath, incremental, "daily_incremental")
				if taskErr == nil {
					notifyBackupComplete(srv, incrementalPath, incremental.Encrypted)
				}
			}
		} else if !os.IsNotExist(baseErr) {
			taskErr = baseErr
		}
		if taskErr == nil {
			options.OutputPath = output
			manifest, createErr := backup.CreateContext(ctx, options)
			taskErr = createErr
			if taskErr == nil {
				taskErr = recordBackupHistoryContext(ctx, db.SQL, output, manifest, "daily")
				if taskErr == nil {
					notifyBackupComplete(srv, output, manifest.Encrypted)
				}
			}
		}
		if taskErr == nil {
			taskErr = backup.ApplyRetention(backupDir, currentConfig.Server.Backup.Retention, currentConfig.Server.Backup.EncryptionPassword)
		}
		finish(time.Since(started), taskErr)
		return taskErr
	})
	if backupSchedule.Enabled != nil && !*backupSchedule.Enabled {
		appScheduler.DisableTask("backup_daily")
	}
	hourlySchedule := cfg.Server.Scheduler.Tasks["backup_hourly"]
	if hourlySchedule.Schedule == "" {
		hourlySchedule.Schedule = "@hourly"
	}
	hourlyInterval := scheduler.ParseInterval(hourlySchedule.Schedule)
	appScheduler.AddContextTaskWithSchedule("backup_hourly", hourlySchedule.Schedule, hourlyInterval, parseSchedulerTaskTimeout("backup_hourly", hourlySchedule.Timeout, hourlyInterval), hourlySchedule.RetryOnFail, parseTaskRetryDelay(hourlySchedule.RetryDelay), func(ctx context.Context) error {
		currentConfig := liveConfig.Load()
		started := time.Now()
		finish := beginScheduledTask("backup_hourly", "backup_failed")
		if reason, diskErr := backupDiskSkipReason(backupDir, currentConfig.Server.Backup.EncryptionPassword, currentConfig.Server.Maintenance.Cleanup.DiskThreshold); diskErr != nil {
			finish(time.Since(started), diskErr)
			return diskErr
		} else if reason != "" {
			log.Printf("backup.skipped_disk_full level=ERROR reason=%q", reason)
			if auditErr := recordBackupSkippedContext(ctx, db.SQL, reason); auditErr != nil {
				log.Printf("backup skipped audit failed: %v", auditErr)
			}
			diskErr = fmt.Errorf("%w: %s", scheduler.ErrSkipped, reason)
			finish(time.Since(started), diskErr)
			return diskErr
		}
		basePath, _, baseErr := backup.NewestFull(backupDir, currentConfig.Server.Backup.EncryptionPassword)
		if os.IsNotExist(baseErr) {
			finish(time.Since(started), nil)
			return nil
		}
		if baseErr != nil {
			finish(time.Since(started), baseErr)
			return baseErr
		}
		name := "anime-hourly.tar.gz"
		if currentConfig.Server.Backup.EncryptionPassword != "" {
			name += ".enc"
		}
		output := filepath.Join(backupDir, name)
		manifest, taskErr := backup.CreateIncrementalContext(ctx, backup.CreateOptions{ConfigDir: configDir, DataDir: dataDir, CacheDir: cacheDir, OutputPath: output, AppVersion: Version, Password: currentConfig.Server.Backup.EncryptionPassword, Compliance: currentConfig.Server.Compliance.Enabled()}, basePath)
		if taskErr == nil {
			taskErr = recordBackupHistoryContext(ctx, db.SQL, output, manifest, "hourly_incremental")
			if taskErr == nil {
				notifyBackupComplete(srv, output, manifest.Encrypted)
			}
		}
		finish(time.Since(started), taskErr)
		return taskErr
	})
	if hourlySchedule.Enabled == nil || !*hourlySchedule.Enabled {
		appScheduler.DisableTask("backup_hourly")
	}
	if cfg.Tor.Enabled && torBinaryAvailable(cfg.Tor.Binary) {
		torSchedule := cfg.Server.Scheduler.Tasks["tor_health"]
		if torSchedule.Schedule == "" {
			torSchedule.Schedule = "@every 10m"
		}
		torInterval := scheduler.ParseInterval(torSchedule.Schedule)
		appScheduler.AddContextTaskWithSchedule("tor_health", torSchedule.Schedule, torInterval, parseSchedulerTaskTimeout("tor_health", torSchedule.Timeout, torInterval), true, parseTaskRetryDelay(torSchedule.RetryDelay), func(ctx context.Context) error {
			started := time.Now()
			finish := beginScheduledTask("tor_health")
			taskErr := srv.CheckTorHealthContext(ctx)
			finish(time.Since(started), taskErr)
			return taskErr
		})
	}
	i2pSchedule := cfg.Server.Scheduler.Tasks["i2p_health"]
	if i2pSchedule.Schedule == "" {
		i2pSchedule.Schedule = "@every 10m"
	}
	i2pInterval := scheduler.ParseInterval(i2pSchedule.Schedule)
	appScheduler.AddContextTaskWithSchedule("i2p_health", i2pSchedule.Schedule, i2pInterval, parseSchedulerTaskTimeout("i2p_health", i2pSchedule.Timeout, i2pInterval), true, parseTaskRetryDelay(i2pSchedule.RetryDelay), func(ctx context.Context) error {
		started := time.Now()
		finish := beginScheduledTask("i2p_health")
		taskErr := srv.CheckI2PHealthContext(ctx)
		finish(time.Since(started), taskErr)
		return taskErr
	})
	if !bool(cfg.I2P.Enabled) || (i2pSchedule.Enabled != nil && !*i2pSchedule.Enabled) {
		appScheduler.DisableTask("i2p_health")
	}
	catchUpWindow, err := time.ParseDuration(cfg.Server.Scheduler.CatchUpWindow)
	if err != nil || catchUpWindow <= 0 {
		catchUpWindow = time.Hour
	}
	appScheduler.SetCatchUpWindow(catchUpWindow)
	for name, task := range cfg.Server.Scheduler.Tasks {
		if strings.TrimSpace(task.Timeout) == "" {
			continue
		}
		timeout := parseSchedulerTaskTimeout(name, task.Timeout, scheduler.ParseInterval(task.Schedule))
		if err := appScheduler.SetTaskTimeout(name, timeout); err != nil {
			log.Printf("scheduler task timeout ignored for %q: %v", name, err)
		}
	}
	if err := appScheduler.AttachDB(db.SQL); err != nil {
		log.Printf("Scheduler persistence unavailable: %v", err)
	}
	if err := os.MkdirAll(backupDir, 0700); err != nil {
		log.Printf("backup startup retention skipped: %v", err)
	} else if err := backup.ApplyRetention(backupDir, cfg.Server.Backup.Retention, cfg.Server.Backup.EncryptionPassword); err != nil {
		log.Printf("backup startup retention failed: %v", err)
	}
	if healthSchedule.Enabled != nil && !*healthSchedule.Enabled {
		appScheduler.DisableTask("healthcheck_self")
	}
	appScheduler.Start()
	if geoIPSchedule.Enabled == nil || *geoIPSchedule.Enabled {
		go func() {
			if err := appScheduler.RunNow("geoip_update"); err != nil {
				log.Printf("GeoIP database update failed: %v", err)
			}
		}()
	}
	if blocklistSchedule.Enabled == nil || *blocklistSchedule.Enabled {
		go func() {
			if err := appScheduler.RunNow("blocklist_update"); err != nil {
				log.Printf("Blocklist update failed: %v", err)
			}
		}()
	}
	if cveSchedule.Enabled == nil || *cveSchedule.Enabled {
		go func() {
			if err := appScheduler.RunNow("cve_update"); err != nil {
				log.Printf("Security database update failed: %v", err)
			}
		}()
	}
	configWatcher, watchErr = config.Watch(configPath, func() {
		candidate, loadErr := config.LoadFile(configPath)
		if loadErr != nil {
			log.Printf("configuration reload rejected; keeping last active settings: %v", loadErr)
			return
		}
		candidate.ConfigDir, candidate.DataDir = configDir, dataDir
		previousConfig := liveConfig.Load()
		restartChanges := restartRequiredChanges(previousConfig, candidate)
		if len(restartChanges) > 0 {
			log.Printf("configuration restart required; changes pending until next startup: %s", strings.Join(restartChanges, ","))
		}
		if reloadErr := srv.ReloadConfig(candidate); reloadErr != nil {
			log.Printf("configuration reload failed; keeping current server settings: %v", reloadErr)
			return
		}
		srv.SetRestartRequired(restartChanges)
		for _, key := range candidate.GeneratedSecrets {
			if err := logging.RecordAudit(logging.AuditRecord{Event: "config.secret_generated", Category: "config", Severity: "info", Actor: logging.AuditActor{Type: "system"}, Target: map[string]any{"type": "config_secret", "id": key}, Details: map[string]any{"key": key}, Result: "success"}); err != nil {
				log.Printf("generated secret audit event failed key=%q", key)
			}
		}
		if logErr := logManager.Reconfigure(configuredLogs(candidate)); logErr != nil {
			log.Printf("log configuration reload failed; keeping current log settings: %v", logErr)
		} else if accessErr := reopenAccessLog(&accessLogFile, &accessLogMu, srv, logsDir, candidate.Server.Logs.Access, candidate.Server.Logging.AccessFormat); accessErr != nil {
			log.Printf("access log configuration reload failed: %v", accessErr)
		}
		if scheduleErr := applySchedulerSettings(appScheduler, candidate.Server.Scheduler); scheduleErr != nil {
			log.Printf("scheduler configuration reload failed: %v", scheduleErr)
		}
		geoIPTask := candidate.Server.Scheduler.Tasks["geoip_update"]
		if geoIPTask.Enabled == nil || *geoIPTask.Enabled {
			appScheduler.EnableTask("geoip_update")
		} else {
			appScheduler.DisableTask("geoip_update")
		}
		hourlyTask := candidate.Server.Scheduler.Tasks["backup_hourly"]
		if hourlyTask.Enabled != nil && *hourlyTask.Enabled {
			appScheduler.EnableTask("backup_hourly")
		} else {
			appScheduler.DisableTask("backup_hourly")
		}
		i2pTask := candidate.Server.Scheduler.Tasks["i2p_health"]
		if bool(candidate.I2P.Enabled) && (i2pTask.Enabled == nil || *i2pTask.Enabled) {
			appScheduler.EnableTask("i2p_health")
		} else {
			appScheduler.DisableTask("i2p_health")
		}
		if previousConfig != nil && !reflect.DeepEqual(previousConfig.I2P, candidate.I2P) {
			if overlayErr := srv.ReloadOverlayListeners(candidate, configDir, dataDir, logsDir); overlayErr != nil {
				log.Printf("I2P configuration reload failed: %v", overlayErr)
			}
		}
		if previousConfig == nil || !reflect.DeepEqual(previousConfig.Server.Security.Blocklists, candidate.Server.Security.Blocklists) {
			go func() {
				if err := appScheduler.RunNow("blocklist_update"); err != nil {
					log.Printf("Blocklist reload failed: %v", err)
				}
			}()
		}
		liveConfig.Store(candidate)
		if err := logging.RecordAudit(logging.AuditRecord{Event: "config.reloaded", Category: "config", Severity: "info", Actor: logging.AuditActor{Type: "system"}, Details: map[string]any{"restart_required": restartChanges}, Result: "success"}); err != nil {
			log.Printf("configuration audit event failed: %v", err)
		}
		log.Printf("configuration reloaded; live settings are active")
	})
	if watchErr != nil {
		return fmt.Errorf("start configuration watcher: %w", watchErr)
	}

	sigChan := make(chan os.Signal, 1)
	signals := []os.Signal{os.Interrupt, syscall.SIGTERM}
	switch goruntime.GOOS {
	case "linux", "android":
		signals = append(signals, syscall.Signal(1), syscall.Signal(3), syscall.Signal(10), syscall.Signal(12), syscall.Signal(37))
	case "darwin", "freebsd", "openbsd", "netbsd", "dragonfly":
		signals = append(signals, syscall.Signal(1), syscall.Signal(3), syscall.Signal(30), syscall.Signal(31))
	case "solaris":
		signals = append(signals, syscall.Signal(1), syscall.Signal(3), syscall.Signal(16), syscall.Signal(17))
	}
	signal.Notify(sigChan, signals...)
	defer signal.Stop(sigChan)
	errChan := make(chan error, 1)
	go func() { errChan <- srv.Start() }()
	primaryListener := firstRuntimeListener(preboundListeners, cfg.Server.Port, cfg.Server.SSL.Enabled)
	if primaryListener == nil {
		return errors.New("server listener was not prepared")
	}
	if err := waitForServerReady(ctx, primaryListener, cfg, errChan); err != nil {
		return err
	}
	serverReady = true
	if runtimeReadyNotifier != nil {
		runtimeReadyNotifier(primaryListener.Addr())
	}
	if err := logging.RecordAudit(logging.AuditRecord{Event: "server.started", Category: "server", Severity: "info", Actor: logging.AuditActor{Type: "system"}, Details: map[string]any{"version": Version, "mode": cfg.Server.Mode, "address": primaryListener.Addr().String()}, Result: "success"}); err != nil {
		log.Printf("startup audit event failed: %v", err)
	}
	for {
		select {
		case startErr := <-errChan:
			if startErr == nil {
				return errors.New("server stopped unexpectedly")
			}
			return fmt.Errorf("server failed: %w", startErr)
		case sig := <-sigChan:
			signalNumber, hasSignalNumber := runtimeSignalNumber(sig)
			if hasSignalNumber && signalNumber == 1 {
				log.Println("SIGHUP ignored; configuration files are monitored by the watcher")
				continue
			}
			if hasSignalNumber && signalNumber == 10 {
				if err := logManager.Reopen(); err != nil {
					log.Printf("log files reopen failed: %v", err)
				}
				if err := reopenSchedulerLog(&schedulerLog, logsDir, &schedulerLogMu); err != nil {
					log.Printf("log reopen failed: %v", err)
				}
				if err := reopenAccessLog(&accessLogFile, &accessLogMu, srv, logsDir, liveConfig.Load().Server.Logs.Access, liveConfig.Load().Server.Logging.AccessFormat); err != nil {
					log.Printf("access log reopen failed: %v", err)
				}
				continue
			}
			if hasSignalNumber && signalNumber == 12 {
				dumpRuntimeStatus(srv, appScheduler)
				continue
			}
			shutdownErr := shutdownServer(sig, srv, appScheduler, schedulerLog, &accessLogFile, &accessLogMu, db.SQL, configWatcher, options.pidFile, os.Getpid(), startedAt)
			cleanupComplete = true
			return shutdownErr
		case <-ctx.Done():
			shutdownErr := shutdownServer(syscall.SIGTERM, srv, appScheduler, schedulerLog, &accessLogFile, &accessLogMu, db.SQL, configWatcher, options.pidFile, os.Getpid(), startedAt)
			cleanupComplete = true
			return shutdownErr
		case <-updateRestart:
			log.Printf("%s", i18n.Translate(cfg.Server.I18n.DefaultLanguage, "startup.update_restart"))
			shutdownErr := shutdownServer(syscall.SIGTERM, srv, appScheduler, schedulerLog, &accessLogFile, &accessLogMu, db.SQL, configWatcher, options.pidFile, os.Getpid(), startedAt)
			cleanupComplete = true
			return errors.Join(errRuntimeRestart, shutdownErr)
		}
	}
}

func ensureRuntimeListeners(existing map[string]net.Listener, ports, address string) (map[string]net.Listener, error) {
	listeners := make(map[string]net.Listener, len(existing)+2)
	for port, listener := range existing {
		listeners[port] = listener
	}
	for _, rawPort := range strings.Split(ports, ",") {
		port := strings.TrimSpace(rawPort)
		if port == "" {
			continue
		}
		if listeners[port] == nil {
			listenAddress := net.JoinHostPort(address, port)
			if address == "::" {
				listenAddress = ":" + port
			}
			listener, err := net.Listen("tcp", listenAddress)
			if err != nil {
				for _, opened := range listeners {
					_ = opened.Close()
				}
				return nil, fmt.Errorf("listen on %s: %w", listenAddress, err)
			}
			listeners[port] = listener
		}
		if requiresLoopbackControlListener(address) && listeners["internal:"+port] == nil {
			listener, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", port))
			if err != nil {
				for _, opened := range listeners {
					_ = opened.Close()
				}
				return nil, fmt.Errorf("listen on internal loopback port %s: %w", port, err)
			}
			listeners["internal:"+port] = listener
		}
	}
	return listeners, nil
}

func requiresLoopbackControlListener(address string) bool {
	address = strings.Trim(strings.TrimSpace(address), "[]")
	if address == "" || address == "::" || address == "0.0.0.0" {
		return false
	}
	ip := net.ParseIP(address)
	return ip == nil || !ip.IsLoopback()
}

func openAccessLog(logsDir string, policy config.LogPolicyConfig, fallbackFormat string) (*os.File, string, error) {
	format := strings.ToLower(strings.TrimSpace(policy.Format))
	if format == "" {
		format = strings.ToLower(strings.TrimSpace(fallbackFormat))
	}
	if format == "" {
		format = "apache"
	}
	if !policy.Enabled {
		return nil, format, nil
	}
	filename := strings.TrimSpace(policy.Filename)
	if filename == "" {
		filename = "access.log"
	}
	if filepath.IsAbs(filename) || filepath.Base(filename) != filename || filename == "." || filename == ".." {
		return nil, "", fmt.Errorf("access log filename must be a single file name")
	}
	file, err := os.OpenFile(filepath.Join(logsDir, filename), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return nil, "", err
	}
	return file, format, nil
}

func reopenAccessLog(file **os.File, mu *sync.Mutex, srv *server.Server, logsDir string, policy config.LogPolicyConfig, fallbackFormat string) error {
	reopened, format, err := openAccessLog(logsDir, policy, fallbackFormat)
	if err != nil {
		return err
	}
	mu.Lock()
	defer mu.Unlock()
	previous := *file
	*file = reopened
	srv.SetAccessLogger(reopened, format)
	if previous != nil {
		return previous.Close()
	}
	return nil
}

func closeAccessLog(file **os.File, mu *sync.Mutex) error {
	mu.Lock()
	defer mu.Unlock()
	if *file == nil {
		return nil
	}
	current := *file
	*file = nil
	return current.Close()
}

func firstRuntimeListener(listeners map[string]net.Listener, ports string, tlsEnabled bool) net.Listener {
	var first net.Listener
	portList := strings.Split(ports, ",")
	for _, rawPort := range portList {
		port := strings.TrimSpace(rawPort)
		listener := listeners[port]
		if listener == nil {
			continue
		}
		if first == nil {
			first = listener
		}
		if tlsEnabled && (len(portList) == 1 || strings.TrimSpace(port) == strings.TrimSpace(portList[len(portList)-1])) {
			return listener
		}
	}
	return first
}

func configuredLogs(cfg *config.Config) config.LogsConfig {
	logs := cfg.Server.Logs
	if strings.TrimSpace(logs.Level) == "" {
		if mode.GetCurrentAppMode() == mode.AppModeDevelopment || mode.GetCurrentAppMode() == mode.AppModeDebug {
			logs.Level = "debug"
		} else {
			logs.Level = "info"
		}
	}
	return logs
}

func runtimeSignalNumber(sig os.Signal) (int, bool) {
	signal, ok := sig.(syscall.Signal)
	if !ok {
		return 0, false
	}
	number := int(signal)
	switch goruntime.GOOS {
	case "darwin", "freebsd", "openbsd", "netbsd", "dragonfly":
		switch number {
		case 30:
			return 10, true
		case 31:
			return 12, true
		}
	case "solaris":
		switch number {
		case 16:
			return 10, true
		case 17:
			return 12, true
		}
	}
	return number, true
}

func reopenSchedulerLog(file **os.File, logsDir string, mu *sync.Mutex) error {
	reopened, err := os.OpenFile(filepath.Join(logsDir, "scheduler.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	mu.Lock()
	defer mu.Unlock()
	previous := *file
	*file = reopened
	if previous != nil {
		return previous.Close()
	}
	return nil
}

func dumpRuntimeStatus(srv *server.Server, appScheduler *scheduler.Scheduler) {
	log.Printf("runtime.status server=running")
	if srv != nil {
		torStatus, i2pStatus := srv.OverlayStatuses()
		log.Printf("runtime.status overlay=tor status=%q", torStatus.State)
		log.Printf("runtime.status overlay=i2p status=%q", i2pStatus.State)
	}
	if appScheduler != nil {
		for _, task := range appScheduler.GetTasks() {
			log.Printf("runtime.status scheduler_task=%q enabled=%t status=%q last_run=%q next_run=%q failures=%d", task.Name, task.Enabled, task.LastStatus, task.LastRun.Format(time.RFC3339), task.NextRun.Format(time.RFC3339), task.FailCount)
		}
	}
}

func waitForServerReady(ctx context.Context, listener net.Listener, cfg *config.Config, errChan <-chan error) error {
	address, ok := listener.Addr().(*net.TCPAddr)
	if !ok {
		return fmt.Errorf("unsupported server listener address %T", listener.Addr())
	}
	host := address.IP.String()
	if address.IP.IsUnspecified() {
		if address.IP.To4() != nil {
			host = "127.0.0.1"
		} else {
			host = "::1"
		}
	}
	scheme := "http"
	portList := strings.Split(cfg.Server.Port, ",")
	tlsPort := cfg.Server.SSL.Enabled && len(portList) > 1 && strconv.Itoa(address.Port) == strings.TrimSpace(portList[len(portList)-1])
	if cfg.Server.SSL.Enabled && (tlsPort || len(portList) == 1) {
		scheme = "https"
	}
	baseURL := scheme + "://" + net.JoinHostPort(host, strconv.Itoa(address.Port)) + strings.TrimRight(cfg.Server.BaseURL, "/") + "/server/healthz"
	transport := http.DefaultTransport.(*http.Transport).Clone()
	if scheme == "https" {
		// The readiness probe is loopback-bound to the listener this process opened.
		transport.TLSClientConfig = &tls.Config{InsecureSkipVerify: true}
	}
	client := &http.Client{Transport: transport, Timeout: time.Second, CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }}
	defer transport.CloseIdleConnections()
	deadline := time.NewTimer(20 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		requestCtx, cancel := context.WithTimeout(ctx, 750*time.Millisecond)
		request, err := http.NewRequestWithContext(requestCtx, http.MethodGet, baseURL, nil)
		if err == nil {
			response, requestErr := client.Do(request)
			if requestErr == nil {
				_ = response.Body.Close()
				cancel()
				if response.StatusCode == http.StatusOK {
					return nil
				}
			} else {
				err = requestErr
			}
		}
		cancel()
		select {
		case serverErr := <-errChan:
			if serverErr == nil {
				return errors.New("server stopped before becoming ready")
			}
			return fmt.Errorf("server failed before becoming ready: %w", serverErr)
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline.C:
			if err != nil {
				return fmt.Errorf("server did not become ready: %w", err)
			}
			return errors.New("server did not become ready before timeout")
		case <-ticker.C:
		}
	}
}

func shutdownServer(sig os.Signal, srv *server.Server, appScheduler *scheduler.Scheduler, schedulerLog *os.File, accessLogFile **os.File, accessLogMu *sync.Mutex, db *sql.DB, configWatcher *config.Watcher, pidFile string, pid int, startedAt time.Time) error {
	var shutdownErrors []error
	if srv != nil {
		srv.SetShuttingDown()
		if err := srv.SendOperatorEvent("shutdown", "INFO", "application stopped", "shutdown:"+time.Now().UTC().Format(time.RFC3339), map[string]string{"reason": sig.String()}); err != nil {
			log.Printf("shutdown notification failed: %v", err)
		}
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		if err := srv.Shutdown(shutdownCtx); err != nil {
			shutdownErrors = append(shutdownErrors, fmt.Errorf("graceful HTTP shutdown: %w", err))
		}
		cancel()
	}
	if appScheduler != nil {
		appScheduler.Stop()
	}
	if configWatcher != nil {
		if err := configWatcher.Close(); err != nil {
			shutdownErrors = append(shutdownErrors, fmt.Errorf("close configuration watcher: %w", err))
		}
	}
	if srv != nil {
		if err := srv.CloseOverlayListeners(); err != nil {
			shutdownErrors = append(shutdownErrors, fmt.Errorf("close overlay listeners: %w", err))
		}
	}
	if schedulerLog != nil {
		if err := schedulerLog.Close(); err != nil {
			shutdownErrors = append(shutdownErrors, fmt.Errorf("close scheduler log: %w", err))
		}
	}
	if accessLogFile != nil && *accessLogFile != nil {
		if err := closeAccessLog(accessLogFile, accessLogMu); err != nil {
			shutdownErrors = append(shutdownErrors, fmt.Errorf("close access log: %w", err))
		}
	}
	if db != nil {
		if err := db.Close(); err != nil {
			shutdownErrors = append(shutdownErrors, fmt.Errorf("close database: %w", err))
		}
	}
	if pidFile != "" {
		if err := instance.RemovePIDFile(pidFile, pid); err != nil {
			shutdownErrors = append(shutdownErrors, fmt.Errorf("remove PID file: %w", err))
		}
	}
	if len(shutdownErrors) == 0 {
		log.Println("Shutdown complete")
	}
	shutdownErr := errors.Join(shutdownErrors...)
	audit := logging.AuditRecord{Event: "server.stopped", Category: "server", Severity: "info", Actor: logging.AuditActor{Type: "system"}, Details: map[string]any{"reason": sig.String(), "uptime_seconds": int64(time.Since(startedAt).Seconds())}, Result: "success"}
	if shutdownErr != nil {
		audit.Event = "server.shutdown_failed"
		audit.Severity = "error"
		audit.Result = "failure"
		audit.Reason = shutdownErr.Error()
	}
	if err := logging.RecordAudit(audit); err != nil {
		log.Printf("shutdown audit event failed: %v", err)
	}
	return shutdownErr
}
