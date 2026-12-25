package runtime

import (
	"bufio"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/apimgr/anime/src/backup"
	"github.com/apimgr/anime/src/config"
	"github.com/apimgr/anime/src/daemonize"
	"github.com/apimgr/anime/src/data"
	"github.com/apimgr/anime/src/database"
	"github.com/apimgr/anime/src/instance"
	"github.com/apimgr/anime/src/logging"
	"github.com/apimgr/anime/src/logrotate"
	"github.com/apimgr/anime/src/mode"
	"github.com/apimgr/anime/src/paths"
	"github.com/apimgr/anime/src/privilege"
	"github.com/apimgr/anime/src/scheduler"
	"github.com/apimgr/anime/src/server"
	"github.com/apimgr/anime/src/service"
	"github.com/apimgr/anime/src/updater"
	"github.com/shirou/gopsutil/v3/disk"
	"golang.org/x/term"
)

var animeData = func() []byte {
	data, err := data.ReadFile("dataset.json")
	if err != nil {
		panic(err)
	}
	return data
}()

var (
	Version      = "dev"
	CommitID     = "unknown"
	BuildEpoch   = "0"
	OfficialSite = ""
)

// SetBuildMetadata installs the metadata embedded in the server binary.
func SetBuildMetadata(version, commitID, buildEpoch, officialSite string) {
	Version = version
	CommitID = commitID
	BuildEpoch = buildEpoch
	OfficialSite = officialSite
}

const projectName = "anime"

var errPrivilegedPort = errors.New("configured listener requires elevated privileges")

var updaterClientFactory = updater.NewClient

var (
	port                  *string
	address               *string
	configDirFlag         *string
	dataDirFlag           *string
	cacheDirFlag          *string
	logsDirFlag           *string
	backupDirFlag         *string
	pidFileFlag           *string
	baseURLFlag           *string
	version               *bool
	status                *bool
	help                  *bool
	debugFlag             *bool
	daemonFlag            *bool
	colorFlag             *string
	shell                 *string
	serviceCmd            *string
	maintenanceCmd        *string
	languageFlag          *string
	modeFlag              *string
	updateCmd             *string
	includeDataFlag       bool
	includeSSLFlag        bool
	yesFlag               *bool
	invalidBackupModifier bool
)

func RegisterFlags() {
	port = flag.String("port", "", "Server port (overrides config)")
	address = flag.String("address", "", "Server address (overrides config)")
	configDirFlag = flag.String("config", "", "Configuration directory")
	dataDirFlag = flag.String("data", "", "Data directory")
	cacheDirFlag = flag.String("cache", "", "Cache directory")
	logsDirFlag = flag.String("log", "", "Log directory")
	backupDirFlag = flag.String("backup", "", "Backup directory")
	pidFileFlag = flag.String("pid", "", "PID file path")
	baseURLFlag = flag.String("baseurl", "", "URL path prefix")
	yesFlag = flag.Bool("yes", false, "Confirm destructive maintenance actions")
	version = flag.Bool("version", false, "Print version information")
	flag.BoolVar(version, "v", false, "Print version information")
	status = flag.Bool("status", false, "Check service status (for healthcheck)")
	help = flag.Bool("help", false, "Show help")
	flag.BoolVar(help, "h", false, "Show help")
	debugFlag = flag.Bool("debug", false, "Enable debug logging and debug endpoints")
	daemonFlag = flag.Bool("daemon", false, "Run in the background")
	colorFlag = flag.String("color", "auto", "Color output: auto, yes, no")
	languageFlag = flag.String("lang", "en", "Display language")
	shell = flag.String("shell", "", "Print shell completions: bash, zsh, fish")
	serviceCmd = flag.String("service", "", "Service commands: start, stop, restart, reload, --install, --uninstall, --disable, --help")
	maintenanceCmd = flag.String("maintenance", "", "Maintenance commands: backup, restore, update, mode, setup, pgp, security, tor")
	modeFlag = flag.String("mode", "", "Application mode: production, development, debug")
	updateCmd = flag.String("update", "", "Update commands: check, yes, branch {stable|beta|daily}")
}

func HandleWindowsService() bool {
	if handled, serviceErr := service.RunWindowsServiceIfAppropriate(); handled {
		if serviceErr != nil {
			log.Printf("Windows service failed: %v", serviceErr)
			os.Exit(1)
		}
		return true
	}
	return false
}

func PrepareCommandLine() {
	os.Args = append([]string{os.Args[0]}, normalizeUpdateArgs(os.Args[1:])...)
	includeDataFlag, includeSSLFlag, invalidBackupModifier = extractBackupModifiers(os.Args[1:])
}

func Bootstrap() (*config.Config, bool) {
	startedElevated := updater.StartedElevated()
	// Resolve directory mode before startup initialization and keep it fixed.
	directories := paths.ResolveDefaultDirectories(projectName)
	configDir, dataDir, logsDir := directories.Config, directories.Data, directories.Logs
	cacheDir, backupDir, pidFile, databaseDir := directories.Cache, directories.Backup, directories.PID, directories.DB

	// --color=no (or TERM=dumb under auto) disables colored output for every component via NO_COLOR; --color=yes overrides an inherited NO_COLOR
	switch *colorFlag {
	case "no":
		_ = os.Setenv("NO_COLOR", "1")
	case "yes":
		_ = os.Unsetenv("NO_COLOR")
	}

	// Handle help flag
	if *help {
		printHelp()
		os.Exit(0)
	}

	// Handle version flag
	if *version {
		printVersion()
		os.Exit(0)
	}

	if *shell != "" {
		printShellCommand(*shell, flag.Args())
		return nil, false
	}

	server.Version = Version
	server.CommitID = CommitID
	server.BuildDate = buildDate()

	// Override directories from flags
	if *configDirFlag != "" {
		configDir = *configDirFlag
	}
	if *dataDirFlag != "" {
		dataDir = *dataDirFlag
		databaseDir = filepath.Join(dataDir, "db")
	}
	if *cacheDirFlag != "" {
		cacheDir = *cacheDirFlag
	}
	if *logsDirFlag != "" {
		logsDir = *logsDirFlag
	}
	if *backupDirFlag != "" {
		backupDir = *backupDirFlag
	}
	if *pidFileFlag != "" {
		pidFile = *pidFileFlag
	}

	// Override from environment
	if envConfig := os.Getenv("CONFIG_DIR"); envConfig != "" && *configDirFlag == "" {
		configDir = envConfig
	}
	if envData := os.Getenv("DATA_DIR"); envData != "" && *dataDirFlag == "" {
		dataDir = envData
		databaseDir = filepath.Join(dataDir, "db")
	}
	if envCache := os.Getenv("CACHE_DIR"); envCache != "" && *cacheDirFlag == "" {
		cacheDir = envCache
	}
	if envLogs := os.Getenv("LOG_DIR"); envLogs != "" && *logsDirFlag == "" {
		logsDir = envLogs
	}
	if envBackup := os.Getenv("BACKUP_DIR"); envBackup != "" && *backupDirFlag == "" {
		backupDir = envBackup
	}
	if envPID := os.Getenv("PID_FILE"); envPID != "" && *pidFileFlag == "" {
		pidFile = envPID
	}
	if envDatabase := os.Getenv("DATABASE_DIR"); envDatabase != "" {
		databaseDir = envDatabase
	}

	directories.Config = configDir
	directories.Data = dataDir
	directories.Cache = cacheDir
	directories.Logs = logsDir
	directories.Backup = backupDir
	directories.PID = pidFile
	directories.DB = databaseDir
	var pathErr error
	if directories.Config, pathErr = paths.SafeDirPath(directories.Config, ""); pathErr != nil {
		log.Fatalf("Invalid config directory: %v", pathErr)
	}
	if directories.Data, pathErr = paths.SafeDirPath(directories.Data, ""); pathErr != nil {
		log.Fatalf("Invalid data directory: %v", pathErr)
	}
	if directories.Cache, pathErr = paths.SafeDirPath(directories.Cache, ""); pathErr != nil {
		log.Fatalf("Invalid cache directory: %v", pathErr)
	}
	if directories.Logs, pathErr = paths.SafeDirPath(directories.Logs, ""); pathErr != nil {
		log.Fatalf("Invalid log directory: %v", pathErr)
	}
	if directories.Backup, pathErr = paths.SafeDirPath(directories.Backup, ""); pathErr != nil {
		log.Fatalf("Invalid backup directory: %v", pathErr)
	}
	if directories.DB, pathErr = paths.SafeDirPath(directories.DB, ""); pathErr != nil {
		log.Fatalf("Invalid database directory: %v", pathErr)
	}
	if directories.PID != "" {
		if directories.PID, pathErr = paths.SafeDirPath(directories.PID, ""); pathErr != nil {
			log.Fatalf("Invalid PID file path: %v", pathErr)
		}
	}
	if pathErr = paths.ValidateRuntimeDirectories(directories, ""); pathErr != nil {
		log.Fatalf("Unsafe runtime paths: %v", pathErr)
	}
	configDir, dataDir, logsDir, backupDir, databaseDir = directories.Config, directories.Data, directories.Logs, directories.Backup, directories.DB
	if startedElevated {
		if executable, executableErr := os.Executable(); executableErr == nil {
			applied, applyErr := updater.ApplyStaged(dataDir, Version, executable, restartArguments(os.Args[1:]))
			if applyErr != nil {
				log.Printf("update.failed version=unknown reason=%q", applyErr)
			}
			if applied {
				os.Exit(0)
			}
		} else {
			log.Printf("update.failed version=unknown reason=%q", executableErr)
		}
	}

	// User-mode directories are created before loading config; system paths are
	// created by the root provisioning phase after the service account exists.
	if !startedElevated {
		if err := paths.EnsureRuntimeDirectories(directories); err != nil {
			log.Fatalf("Failed to create directories: %v", err)
		}
	}

	configPath := filepath.Join(configDir, "server.yml")
	_, configStatErr := os.Stat(configPath)
	firstRun := os.IsNotExist(configStatErr)
	// Read only startup settings before privileged setup; secrets and the
	// full configuration are loaded only after a system process drops privileges.
	earlyPort, earlyAddress, earlyDaemonize, earlyPIDFile, earlyErr := config.EarlyServerSettings(configPath)
	if earlyErr != nil {
		log.Printf("early configuration peek warning: %v", earlyErr)
	}
	serverPort := earlyPort
	if *port != "" {
		serverPort = *port
	} else if envPort := os.Getenv("PORT"); envPort != "" {
		serverPort = envPort
	}
	if serverPort == "" {
		if paths.IsRunningInContainer() {
			serverPort = "80"
		} else {
			selectedPort, selectErr := config.SelectAvailablePort()
			if selectErr != nil {
				log.Fatalf("Select server port: %v", selectErr)
			}
			serverPort = selectedPort
		}
	}
	if !validPortList(serverPort) {
		if *port != "" || os.Getenv("PORT") != "" {
			log.Fatalf("Invalid listen port %q", serverPort)
		}
		log.Printf("invalid configured server.port; selecting an available default port")
		if paths.IsRunningInContainer() {
			serverPort = "80"
		} else {
			selectedPort, selectErr := config.SelectAvailablePort()
			if selectErr != nil {
				log.Fatalf("Select server port: %v", selectErr)
			}
			serverPort = selectedPort
		}
	}
	serverAddress := earlyAddress
	if *address != "" {
		serverAddress = *address
	} else if envAddress := os.Getenv("LISTEN"); envAddress != "" {
		serverAddress = envAddress
	}
	if serverAddress == "" {
		serverAddress = "[::]"
	}
	serverAddress = strings.Trim(serverAddress, "[]")

	// Immediate commands do not initialize or drop the running server process.
	if *status {
		var statusConfig *config.Config
		if !firstRun {
			loadedConfig, loadErr := config.LoadFile(configPath)
			if loadErr == nil {
				statusConfig = loadedConfig
				statusConfig.ConfigDir = configDir
				statusConfig.DataDir = dataDir
			}
		}
		os.Exit(printServerStatus(serverPort, pidFile, earlyPIDFile, dataDir, statusConfig))
	}
	if *serviceCmd != "" {
		if *serviceCmd == "--install" && runtime.GOOS != "windows" && !startedElevated && privilege.CanEscalate() {
			fmt.Fprint(os.Stderr, "Install the system service with administrator privileges? [y/N] ")
			answer, readErr := bufio.NewReader(os.Stdin).ReadString('\n')
			if readErr == nil && (strings.EqualFold(strings.TrimSpace(answer), "y") || strings.EqualFold(strings.TrimSpace(answer), "yes")) {
				if elevateErr := privilege.Elevate(os.Args[1:]); elevateErr != nil {
					log.Fatalf("Elevated service install failed: %v", elevateErr)
				}
				return nil, false
			}
		}
		handleServiceCommand(*serviceCmd, directories)
		return nil, false
	}
	var cfg *config.Config
	if *updateCmd != "" || *maintenanceCmd != "" {
		loadedConfig, loadErr := config.LoadFile(configPath)
		if loadErr != nil {
			log.Fatalf("Failed to load configuration: %v", loadErr)
		}
		cfg = loadedConfig
		cfg.ConfigDir = configDir
		cfg.DataDir = dataDir
		maintenanceLogs, logErr := logging.Open(logsDir, configuredLogs(cfg), io.Discard)
		if logErr != nil {
			log.Fatalf("Initialize maintenance logs: %v", logErr)
		}
		defer func() { _ = maintenanceLogs.Close() }()
		if *updateCmd != "" {
			if err := handleUpdateCommand(*updateCmd, cfg, configPath); err != nil {
				log.Fatalf("Update failed: %v", err)
			}
			return nil, false
		}
		if invalidBackupModifier || ((includeSSLFlag || includeDataFlag) && *maintenanceCmd != "backup") {
			log.Fatal("--include-ssl and --include-data are only valid with --maintenance backup")
		}
		if *maintenanceCmd == "scheduler" {
			handleSchedulerCommand(flag.Args(), configPath, databaseDir)
			return nil, false
		}
		if *maintenanceCmd == "tor" {
			os.Exit(runTorMaintenance(cfg, flag.Args(), configDir, dataDir, *yesFlag))
		}
		handleMaintenanceCommandWithCache(*maintenanceCmd, configDir, dataDir, logsDir, cacheDir, backupDir, configPath, includeDataFlag, includeSSLFlag)
		return nil, false
	}
	if shouldDaemonize(*daemonFlag, earlyDaemonize, *serviceCmd != "", paths.IsRunningInContainer()) {
		child, childPID, daemonErr := daemonize.Start(os.Args[1:])
		if daemonErr != nil {
			log.Fatalf("Daemonize server: %v", daemonErr)
		}
		if !child {
			fmt.Printf("Daemon started with PID %d\n", childPID)
			os.Exit(0)
		}
	}

	fallbackPortSelected := false
	preboundListeners, err := prepareServiceRuntime(startedElevated, directories, serverPort, serverAddress)
	if err != nil {
		if errors.Is(err, errPrivilegedPort) {
			if privilege.CanEscalate() {
				fmt.Fprint(os.Stderr, "This port requires elevated privileges. Restart with administrator access? [y/N] ")
				answer, readErr := bufio.NewReader(os.Stdin).ReadString('\n')
				if readErr == nil && (strings.EqualFold(strings.TrimSpace(answer), "y") || strings.EqualFold(strings.TrimSpace(answer), "yes")) {
					if elevateErr := privilege.Elevate(os.Args[1:]); elevateErr != nil {
						log.Fatalf("Elevated restart failed: %v", elevateErr)
					}
					return nil, false
				}
			} else {
				fmt.Fprintln(os.Stderr, "This account cannot elevate privileges; using an unprivileged port instead.")
			}
			serverPort, err = config.SelectAvailablePort()
			if err != nil {
				log.Fatalf("Select unprivileged listen port: %v", err)
			}
			fallbackPortSelected = true
			preboundListeners, err = prepareServiceRuntime(false, directories, serverPort, serverAddress)
			if err != nil {
				log.Fatalf("Failed to prepare unprivileged listener: %v", err)
			}
		}
		if err != nil {
			log.Fatalf("Failed to prepare service runtime: %v", err)
		}
	}
	pidFilePath := ""
	if earlyPIDFile && runtime.GOOS != "windows" && !paths.IsRunningInContainer() && directories.PID != "" {
		running, existingPID, checkErr := instance.CheckPIDFile(directories.PID, filepath.Base(os.Args[0]))
		if checkErr != nil {
			log.Fatalf("Check server PID file: %v", checkErr)
		}
		if running {
			log.Fatalf("already running (pid %d)", existingPID)
		}
		if err := instance.WritePIDFile(directories.PID, os.Getpid()); err != nil {
			log.Fatalf("Write server PID file: %v", err)
		}
		pidFilePath = directories.PID
	}

	cfg, err = config.LoadFile(configPath)
	if err != nil {
		log.Fatalf("Failed to load configuration: %v", err)
	}
	for _, generated := range cfg.GeneratedSecrets {
		if generated == "server.token" {
			fmt.Printf("Operator token (save this now): %s\n", cfg.Server.Token)
			break
		}
	}
	cfg.ConfigDir = configDir
	cfg.DataDir = dataDir
	if strings.TrimSpace(cfg.Server.FQDN) == "" {
		cfg.Server.FQDN = resolveServerFQDN()
	}
	if firstRun || fallbackPortSelected || strings.TrimSpace(cfg.Server.Port) == "" || (*port != "") || os.Getenv("PORT") != "" {
		cfg.Server.Port = serverPort
	}
	if strings.TrimSpace(cfg.Server.Address) == "" {
		cfg.Server.Address = serverAddress
	}
	if firstRun {
		if err := config.Save(configPath, cfg); err != nil {
			log.Fatalf("Failed to save first-run configuration: %v", err)
		}
	}
	if *baseURLFlag != "" {
		cfg.Server.BaseURL = *baseURLFlag
	}

	modeFlagSet := false
	debugFlagSet := false
	flag.Visit(func(parsedFlag *flag.Flag) {
		switch parsedFlag.Name {
		case "mode":
			modeFlagSet = true
		case "debug":
			debugFlagSet = true
		}
	})
	if err := mode.ConfigureAppModeWithDefault(cfg.Server.Mode, *modeFlag, modeFlagSet, *debugFlag, debugFlagSet); err != nil {
		log.Fatalf("Failed to configure application mode: %v", err)
	}
	cfg.Server.Mode = string(mode.GetCurrentAppMode())

	processRunOptions = runOptions{
		directories:       directories,
		configPath:        configPath,
		databaseDir:       databaseDir,
		serverPort:        serverPort,
		serverAddress:     serverAddress,
		preboundListeners: preboundListeners,
		startedElevated:   startedElevated,
		pidFile:           pidFilePath,
	}
	return cfg, true
}

func shouldDaemonize(flagEnabled, configEnabled, serviceStart, inContainer bool) bool {
	if serviceStart || inContainer || managedServiceContext() {
		return false
	}
	return flagEnabled || configEnabled
}

func managedServiceContext() bool {
	for _, key := range []string{"INVOCATION_ID", "RC_SVCNAME", "SVDIR", "S6_LOGGING"} {
		if os.Getenv(key) != "" {
			return true
		}
	}
	if os.Getppid() != 1 {
		return false
	}
	for _, path := range []string{"/run/systemd/system", "/run/openrc", "/etc/rc.subr", "/etc/init.d"} {
		if _, err := os.Stat(path); err == nil {
			return true
		}
	}
	return runtime.GOOS == "darwin"
}

func prepareServiceRuntime(startedElevated bool, dirs paths.Directories, ports, address string) (map[string]net.Listener, error) {
	listeners := make(map[string]net.Listener)
	if runtime.GOOS == "windows" {
		return listeners, nil
	}
	if !startedElevated {
		for _, raw := range strings.Split(ports, ",") {
			port := strings.TrimSpace(raw)
			number, err := strconv.Atoi(port)
			if err != nil || number < 0 || number > 65535 {
				return nil, fmt.Errorf("invalid listen port %q", port)
			}
			if number > 0 && number < 1024 {
				return nil, errPrivilegedPort
			}
		}
		return listeners, nil
	}
	uid, gid, err := privilege.EnsureServiceAccount(dirs.Data)
	if err != nil {
		return nil, err
	}
	directories := []string{dirs.Config, dirs.Data, dirs.Cache, dirs.Logs, dirs.Backup, dirs.DB}
	if dirs.PID != "" {
		directories = append(directories, filepath.Dir(dirs.PID))
	}
	seen := make(map[string]bool)
	for _, directory := range directories {
		if directory == "" || seen[directory] {
			continue
		}
		seen[directory] = true
		if err := os.MkdirAll(directory, 0755); err != nil {
			return nil, fmt.Errorf("create service directory %q: %w", directory, err)
		}
		if err := privilege.ChownTree(directory, uid, gid); err != nil {
			return nil, err
		}
		if err := os.Chmod(directory, 0750); err != nil {
			return nil, fmt.Errorf("secure service directory %q: %w", directory, err)
		}
	}
	for _, raw := range strings.Split(ports, ",") {
		port := strings.TrimSpace(raw)
		number, err := strconv.Atoi(port)
		if err != nil || number < 0 || number > 65535 {
			return nil, fmt.Errorf("invalid listen port %q", port)
		}
		if number == 0 || number >= 1024 {
			continue
		}
		addr := net.JoinHostPort(address, port)
		if address == "::" {
			addr = ":" + port
		}
		listener, err := net.Listen("tcp", addr)
		if err != nil {
			for _, opened := range listeners {
				_ = opened.Close()
			}
			return nil, fmt.Errorf("bind privileged port %s: %w", addr, err)
		}
		listeners[port] = listener
		if requiresLoopbackControlListener(address) {
			internal, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", port))
			if err != nil {
				for _, opened := range listeners {
					_ = opened.Close()
				}
				return nil, fmt.Errorf("bind internal loopback port %s: %w", port, err)
			}
			listeners["internal:"+port] = internal
		}
	}
	if err := privilege.Drop(uid, gid, dirs.Data); err != nil {
		for _, opened := range listeners {
			_ = opened.Close()
		}
		return nil, err
	}
	return listeners, nil
}

func validPortList(ports string) bool {
	for _, raw := range strings.Split(ports, ",") {
		port := strings.TrimSpace(raw)
		number, err := strconv.Atoi(port)
		if err != nil || number < 0 || number > 65535 {
			return false
		}
	}
	return ports != ""
}

func parseTaskRetryDelay(value string) time.Duration {
	delay, err := time.ParseDuration(value)
	if err != nil || delay <= 0 {
		return 0
	}
	return delay
}

func parseSchedulerTaskTimeout(name, value string, interval time.Duration) time.Duration {
	defaultTimeout := scheduler.DefaultTaskTimeout(interval)
	if strings.TrimSpace(value) == "" {
		return defaultTimeout
	}
	timeout, err := time.ParseDuration(value)
	if err != nil || timeout < 10*time.Second {
		log.Printf("invalid scheduler.%s.timeout; using default %s", name, defaultTimeout)
		return defaultTimeout
	}
	return timeout
}

func restartRequiredChanges(current, candidate *config.Config) []string {
	if current == nil || candidate == nil {
		return nil
	}
	changes := make([]string, 0, 7)
	if current.Server.Port != candidate.Server.Port {
		changes = append(changes, "server.port")
	}
	if current.Server.Address != candidate.Server.Address {
		changes = append(changes, "server.address")
	}
	if !reflect.DeepEqual(current.Server.SSL, candidate.Server.SSL) {
		changes = append(changes, "ssl")
	}
	if bool(current.Server.Daemonize) != bool(candidate.Server.Daemonize) {
		changes = append(changes, "server.daemonize")
	}
	if bool(current.Server.PIDFile) != bool(candidate.Server.PIDFile) {
		changes = append(changes, "server.pid")
	}
	if !reflect.DeepEqual(current.Server.Database, candidate.Server.Database) {
		changes = append(changes, "db")
	}
	if !reflect.DeepEqual(current.Tor, candidate.Tor) {
		changes = append(changes, "tor")
	}
	return changes
}

func applySchedulerSettings(target *scheduler.Scheduler, settings config.SchedulerConfig) error {
	if target == nil {
		return errors.New("scheduler is unavailable")
	}
	catchUp := time.Hour
	if parsed, err := time.ParseDuration(settings.CatchUpWindow); err == nil && parsed > 0 {
		catchUp = parsed
	}
	tasks := make(map[string]scheduler.TaskSettings, len(settings.Tasks))
	for name, task := range settings.Tasks {
		if name == "health_probe" {
			enabled := true
			task.Enabled = &enabled
			task.Schedule = "@every 30s"
		}
		tasks[name] = scheduler.TaskSettings{Schedule: task.Schedule, Enabled: task.Enabled, RetryOnFail: task.RetryOnFail, RetryDelay: parseTaskRetryDelay(task.RetryDelay), Timeout: parseSchedulerTaskTimeout(name, task.Timeout, scheduler.ParseInterval(task.Schedule))}
	}
	return target.ApplySettings(settings.Timezone, catchUp, tasks)
}

func securityDirectory(cfg *config.Config, dataDir string) string {
	if cfg == nil || strings.TrimSpace(cfg.Data.SecurityDir) == "" {
		return filepath.Join(dataDir, "security")
	}
	return strings.ReplaceAll(cfg.Data.SecurityDir, "{data_dir}", dataDir)
}

func logRotationPolicies(logs config.LogsConfig) map[string]logrotate.Policy {
	entries := map[string]config.LogPolicyConfig{"access": logs.Access, "server": logs.Server, "error": logs.Error, "app": logs.App, "auth": logs.Auth, "security": logs.Security, "debug": logs.Debug}
	policies := make(map[string]logrotate.Policy, len(entries))
	for name, item := range entries {
		if item.Rotate == "" {
			item.Rotate = logs.Defaults.Rotate
		}
		if item.Keep == "" {
			item.Keep = logs.Defaults.Keep
		}
		policies[name] = logrotate.Policy{Filename: item.Filename, Rotate: item.Rotate, Keep: item.Keep, Compress: item.Compress, Enabled: item.Enabled}
	}
	return policies
}

func notifyBackupComplete(srv *server.Server, path string, encrypted bool) {
	info, err := os.Stat(path)
	if err != nil {
		log.Printf("backup completion notification skipped: %v", err)
		return
	}
	fields := map[string]string{"filename": filepath.Base(path), "size": strconv.FormatInt(info.Size(), 10), "encrypted": strconv.FormatBool(encrypted), "verification_status": "verified"}
	if err := srv.SendOperatorEvent("backup_complete", "INFO", "backup created and verified", "backup_complete:"+filepath.Base(path), fields); err != nil {
		log.Printf("backup completion notification failed: %v", err)
	}
}

func resolveServerFQDN() string {
	if domain := strings.TrimSpace(os.Getenv("DOMAIN")); domain != "" {
		return domain
	}
	if hostname, err := os.Hostname(); err == nil && hostname != "" && !isLoopbackHostname(hostname) {
		return hostname
	}
	if hostname := strings.TrimSpace(os.Getenv("HOSTNAME")); hostname != "" && !isLoopbackHostname(hostname) {
		return hostname
	}
	addresses, err := net.InterfaceAddrs()
	if err == nil {
		for _, item := range addresses {
			network, ok := item.(*net.IPNet)
			if !ok {
				continue
			}
			ip := network.IP
			if ip.To4() == nil && ip.IsGlobalUnicast() && !ip.IsPrivate() && !ip.IsLinkLocalUnicast() && !ip.IsLoopback() {
				return ip.String()
			}
		}
		for _, item := range addresses {
			network, ok := item.(*net.IPNet)
			if !ok {
				continue
			}
			ip := network.IP
			if ip.To4() != nil && ip.IsGlobalUnicast() && !ip.IsPrivate() && !ip.IsLinkLocalUnicast() && !ip.IsLoopback() {
				return ip.String()
			}
		}
	}
	return "localhost"
}

func isLoopbackHostname(value string) bool {
	return strings.EqualFold(value, "localhost") || net.ParseIP(value) != nil && net.ParseIP(value).IsLoopback()
}

func torBinaryAvailable(configured string) bool {
	if configured != "" {
		info, err := os.Stat(configured)
		return err == nil && !info.IsDir()
	}
	for _, candidate := range []string{"/usr/bin/tor", "/usr/sbin/tor", "/usr/local/bin/tor", "/opt/homebrew/bin/tor", `C:\Program Files\Tor\tor.exe`} {
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return true
		}
	}
	_, err := exec.LookPath("tor")
	return err == nil
}

func printHelp() {
	fmt.Printf(`Anime Quotes API Server v%s

Usage: %s [options]

Options:
  --port PORT          Server port (default: random 64xxx, 80 in container)
  --address ADDRESS    Server address (default: from config or [::])
  --config DIR         Configuration directory
  --data DIR           Data directory
  --cache DIR          Cache directory
  --log DIR            Logs directory
  --backup DIR         Backup directory
  --pid FILE           PID file path
  --baseurl PATH       URL path prefix (default: /)
  --daemon             Run in the background (manual starts only)
  -v, --version        Print version information
  --debug              Enable debug logging and debug endpoints
  --color MODE         Color output: auto, yes, no
  --lang LANG          Display language
  --yes                Confirm destructive maintenance actions
  --shell SHELL        Print shell completions: bash, zsh, fish
  --status             Check service status (for healthcheck)
  -h, --help           Show this help message

Mode Commands:
  --mode production    Run in production mode
  --mode development   Run in development mode
  --mode debug         Run in debug mode

Update Commands:
  --update check       Check for available updates
  --update yes         Install available updates
  --update branch {stable|beta|daily}  Set update branch

Service Commands:
  --service start      Start the service
  --service stop       Stop the service
  --service restart    Restart the service
  --service reload     Reload configuration
  --service --install  Install as system service
  --service --uninstall Remove system service
  --service --disable  Disable the service

Maintenance Commands:
  --maintenance backup [file]   Backup configuration and data
    --include-ssl               Include config SSL files
    --include-data              Include data directory files
  --maintenance backup test     Verify the backed-up PGP key can be decrypted
  --maintenance restore [file]  Restore from backup
  --maintenance update          Check for and install updates
  --maintenance mode            Show current application mode
  --maintenance setup           Run initial setup wizard
  --maintenance pgp generate    Generate the security reporting key
  --maintenance pgp export public [path]  Export its public key
  --maintenance tor status       Show Tor status and vanity progress
  --maintenance tor validate     Validate Tor configuration
  --maintenance tor restart      Restart Tor
  --maintenance tor regenerate   Replace the onion address
  --maintenance tor vanity ...   Manage vanity addresses
  --maintenance tor import-keys <path>  Import Tor v3 keys
  --maintenance scheduler list Show scheduled tasks and state

Environment Variables:
  PORT         Server port
  ADDRESS      Server address
  CONFIG_DIR   Configuration directory
  DATA_DIR     Data directory
  CACHE_DIR    Cache directory
  LOG_DIR      Log directory
  BACKUP_DIR   Backup directory
  PID_FILE     PID file path
  LISTEN       Listen address

Configuration:
  Root:    /etc/apimgr/anime/server.yml
  User:    ~/.config/apimgr/anime/server.yml
  Docker:  /config/anime/server.yml

`, Version, commandName())
}

func commandName() string {
	if len(os.Args) > 0 {
		if name := filepath.Base(os.Args[0]); name != "" && name != "." {
			return name
		}
	}
	return projectName
}

func handleSchedulerCommand(args []string, configPath, databaseDir string) {
	if len(args) == 0 {
		log.Fatalf("usage: %s --maintenance scheduler {list|show|run|enable|disable|history} [task-id]", commandName())
	}
	cfg, err := config.LoadFile(configPath)
	if err != nil {
		log.Fatalf("load scheduler configuration: %v", err)
	}
	db, err := database.Open(cfg.Server.Database, databaseDir)
	if err != nil {
		log.Fatalf("open scheduler database: %v", err)
	}
	defer func() {
		if err := db.SQL.Close(); err != nil {
			log.Printf("close scheduler database: %v", err)
		}
	}()
	command := args[0]
	if command == "list" {
		rows, err := db.SQL.Query(`SELECT id, schedule, enabled, last_run, next_run, last_status, run_count, fail_count FROM scheduler_tasks ORDER BY id`)
		if err != nil {
			log.Fatalf("list scheduler tasks: %v", err)
		}
		defer func() { _ = rows.Close() }()
		fmt.Printf("%-22s %-20s %-8s %-20s %-20s %-12s %s\n", "TASK", "SCHEDULE", "ENABLED", "LAST RUN", "NEXT RUN", "STATUS", "RUNS/FAILS")
		for rows.Next() {
			var id, schedule string
			var enabled int
			var lastRun, nextRun sql.NullInt64
			var status sql.NullString
			var runs, fails uint64
			if err := rows.Scan(&id, &schedule, &enabled, &lastRun, &nextRun, &status, &runs, &fails); err != nil {
				log.Fatalf("read scheduler task: %v", err)
			}
			fmt.Printf("%-22s %-20s %-8t %-20s %-20s %-12s %d/%d\n", id, schedule, enabled != 0, formatSchedulerTime(lastRun), formatSchedulerTime(nextRun), status.String, runs, fails)
		}
		if err := rows.Err(); err != nil {
			log.Fatalf("iterate scheduler tasks: %v", err)
		}
		return
	}
	if len(args) != 2 {
		log.Fatal("scheduler command requires exactly one task id")
	}
	id := args[1]
	switch command {
	case "show":
		var name, schedule string
		var enabled int
		var lastRun, nextRun sql.NullInt64
		var status, taskError sql.NullString
		var runs, fails uint64
		err := db.SQL.QueryRow(`SELECT name, schedule, enabled, last_run, next_run, last_status, last_error, run_count, fail_count FROM scheduler_tasks WHERE id = ?`, id).Scan(&name, &schedule, &enabled, &lastRun, &nextRun, &status, &taskError, &runs, &fails)
		if err != nil {
			log.Fatalf("show scheduler task %q: %v", id, err)
		}
		fmt.Printf("Task: %s\nSchedule: %s\nEnabled: %t\nLast run: %s\nNext run: %s\nStatus: %s\nLast error: %s\nRuns: %d\nFailures: %d\n", name, schedule, enabled != 0, formatSchedulerTime(lastRun), formatSchedulerTime(nextRun), status.String, taskError.String, runs, fails)
	case "enable", "disable":
		enabled, nextRun := 1, time.Now().Unix()
		if command == "disable" {
			enabled, nextRun = 0, 0
		}
		result, err := db.SQL.Exec(`UPDATE scheduler_tasks SET enabled = ?, next_run = ? WHERE id = ?`, enabled, nullableUnix(nextRun), id)
		if err != nil {
			log.Fatalf("%s scheduler task %q: %v", command, id, err)
		}
		changed, err := result.RowsAffected()
		if err != nil {
			log.Fatalf("check scheduler task update: %v", err)
		}
		if changed == 0 {
			log.Fatalf("scheduler task %q is not registered; start the server once to register built-in tasks", id)
		}
		fmt.Printf("Scheduler task %s %s\n", id, command)
	case "run":
		result, err := db.SQL.Exec(`UPDATE scheduler_tasks SET next_run = ? WHERE id = ? AND enabled = 1`, time.Now().Unix(), id)
		if err != nil {
			log.Fatalf("queue scheduler task %q: %v", id, err)
		}
		changed, err := result.RowsAffected()
		if err != nil {
			log.Fatalf("check scheduler task queue: %v", err)
		}
		if changed == 0 {
			log.Fatalf("scheduler task %q is not registered or is disabled", id)
		}
		fmt.Printf("Scheduler task %s queued for immediate execution by the running scheduler or at next startup\n", id)
	case "history":
		rows, err := db.SQL.Query(`SELECT started_at, finished_at, status, error, duration_ms FROM scheduler_history WHERE task_id = ? ORDER BY started_at DESC LIMIT 50`, id)
		if err != nil {
			log.Fatalf("read scheduler history for %q: %v", id, err)
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var start int64
			var finish sql.NullInt64
			var status, taskError sql.NullString
			var duration sql.NullInt64
			if err := rows.Scan(&start, &finish, &status, &taskError, &duration); err != nil {
				log.Fatalf("read scheduler history: %v", err)
			}
			fmt.Printf("%s  %-8s %s (%d ms)\n", time.Unix(start, 0).Format(time.RFC3339), status.String, taskError.String, duration.Int64)
		}
		if err := rows.Err(); err != nil {
			log.Fatalf("iterate scheduler history: %v", err)
		}
	default:
		log.Fatalf("unknown scheduler command %q", command)
	}
}

func formatSchedulerTime(value sql.NullInt64) string {
	if !value.Valid || value.Int64 == 0 {
		return "-"
	}
	return time.Unix(value.Int64, 0).Format(time.RFC3339)
}
func nullableUnix(value int64) interface{} {
	if value == 0 {
		return nil
	}
	return value
}

func checkHealth(port string) error {
	url := fmt.Sprintf("http://127.0.0.1:%s/api/v1/server/healthz", port)
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Get(url)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("health check returned status %d", resp.StatusCode)
	}
	return nil
}

func handleServiceCommand(cmd string, dirs paths.Directories) {
	switch cmd {
	case "start":
		reportServiceResult(service.Start())
	case "stop":
		reportServiceResult(service.Stop())
	case "restart":
		reportServiceResult(service.Restart())
	case "reload":
		reportServiceResult(service.Reload())
	case "--install":
		reportServiceResult(service.Install())
	case "--uninstall":
		if !confirmServiceUninstall() {
			fmt.Println("Uninstall cancelled")
			return
		}
		if err := paths.ValidateRuntimeDirectories(dirs, ""); err != nil {
			log.Fatalf("Refusing unsafe service data removal: %v", err)
		}
		if err := service.Uninstall(); err != nil {
			log.Fatalf("Service removal failed: %v", err)
		}
		for _, path := range uniqueNonempty([]string{dirs.Config, dirs.Data, dirs.Cache, dirs.Logs, dirs.Backup}) {
			if err := removeUninstallDirectory(path); err != nil {
				log.Fatalf("Remove service data %q: %v", path, err)
			}
		}
		if dirs.PID != "" {
			if err := os.Remove(dirs.PID); err != nil && !errors.Is(err, os.ErrNotExist) {
				log.Fatalf("Remove PID file %q: %v", dirs.PID, err)
			}
		}
		if runtime.GOOS != "windows" && updater.StartedElevated() {
			if err := privilege.RemoveServiceAccount(dirs.Data); err != nil {
				log.Fatalf("Remove service account: %v", err)
			}
		}
		fmt.Println("Service and application data removed; the binary remains installed")
	case "--disable":
		reportServiceResult(service.Disable())
	case "--help":
		fmt.Println("Service commands: start, stop, restart, reload, --install, --uninstall, --disable")
	default:
		fmt.Printf("Unknown service command: %s\n", cmd)
		os.Exit(1)
	}
}

func removeUninstallDirectory(path string) error {
	absolute, err := filepath.Abs(filepath.Clean(path))
	if err != nil {
		return err
	}
	volumeRoot := filepath.VolumeName(absolute) + string(os.PathSeparator)
	if filepath.Clean(absolute) == filepath.Clean(volumeRoot) {
		return fmt.Errorf("refusing to remove filesystem root")
	}
	workingDirectory, err := os.Getwd()
	if err == nil && (filepath.Clean(absolute) == filepath.Clean(workingDirectory) || isPathAncestor(absolute, workingDirectory)) {
		return fmt.Errorf("refusing to remove the current working directory or an ancestor")
	}
	return os.RemoveAll(absolute)
}

func isPathAncestor(parent, child string) bool {
	relative, err := filepath.Rel(filepath.Clean(parent), filepath.Clean(child))
	return err == nil && relative != "." && relative != ".." && !strings.HasPrefix(relative, ".."+string(os.PathSeparator))
}

func reportServiceResult(err error) {
	if err != nil {
		log.Fatalf("Service command failed: %v", err)
	}
}

func confirmServiceUninstall() bool {
	fmt.Fprint(os.Stderr, "This will delete all application data, configuration, backups, logs, and the system service account. Continue? [y/N] ")
	answer, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		log.Printf("Read uninstall confirmation: %v", err)
		return false
	}
	return strings.EqualFold(strings.TrimSpace(answer), "y") || strings.EqualFold(strings.TrimSpace(answer), "yes")
}

func uniqueNonempty(pathsToClean []string) []string {
	seen := make(map[string]bool)
	result := make([]string, 0, len(pathsToClean))
	for _, path := range pathsToClean {
		if path == "" || path == "." {
			continue
		}
		clean := filepath.Clean(path)
		if seen[clean] {
			continue
		}
		seen[clean] = true
		result = append(result, clean)
	}
	return result
}

func handleMaintenanceCommand(cmd, configDir, dataDir, logsDir, backupDir, configPath string, backupOptions ...bool) {
	handleMaintenanceCommandWithCache(cmd, configDir, dataDir, logsDir, "", backupDir, configPath, backupOptions...)
}

func handleMaintenanceCommandWithCache(cmd, configDir, dataDir, logsDir, cacheDir, backupDir, configPath string, backupOptions ...bool) {
	args := flag.Args()

	switch cmd {
	case "backup":
		if len(args) > 0 && args[0] == "test" {
			if len(args) > 2 {
				log.Fatalf("usage: %s --maintenance backup test [file]", commandName())
			}
			backupFile := ""
			if len(args) == 2 {
				backupFile = args[1]
			} else {
				var err error
				backupFile, err = newestBackup(backupDir)
				if err != nil {
					log.Fatalf("Backup test failed: %v", err)
				}
			}
			password := ""
			if strings.HasSuffix(strings.ToLower(backupFile), ".enc") {
				var err error
				password, err = promptSecret("Enter backup password: ")
				if err != nil {
					log.Fatalf("Backup test password prompt failed: %v", err)
				}
			}
			cfg, err := config.LoadFile(configPath)
			if err != nil {
				log.Fatalf("Backup test failed to load configuration: %v", err)
			}
			if err := backup.Verify(backupFile, password, configuredRestoreLimits(cfg)); err != nil {
				log.Fatalf("Backup test failed: %v", err)
			}
			if err := maintenanceBackupTest(configDir, dataDir, configPath); err != nil {
				log.Fatalf("Backup test failed: %v", err)
			}
			fmt.Printf("Backup test passed: %s\n", backupFile)
			return
		}
		backupFile := ""
		if len(args) > 0 {
			backupFile = args[0]
		} else {
			if err := os.MkdirAll(backupDir, 0755); err != nil {
				log.Fatalf("Failed to create backup directory: %v", err)
			}
			timestamp := time.Now().Format("2006-01-02_150405")
			backupFile = filepath.Join(backupDir, fmt.Sprintf("anime_backup_%s.tar.gz", timestamp))
		}
		includeData, includeSSL := false, false
		if len(backupOptions) > 0 {
			includeData = backupOptions[0]
		}
		if len(backupOptions) > 1 {
			includeSSL = backupOptions[1]
		}
		if err := maintenanceBackupWithOptions(configDir, dataDir, backupFile, configPath, cacheDir, backupDir, includeData, includeSSL); err != nil {
			log.Fatalf("Backup failed: %v", err)
		}
	case "restore":
		if len(args) == 0 {
			fmt.Printf("Usage: %s --maintenance restore <backup-file>\n", commandName())
			os.Exit(1)
		}
		if err := maintenanceRestore(args[0], configDir, dataDir, configPath); err != nil {
			log.Fatalf("Restore failed: %v", err)
		}
	case "update":
		cfg, err := config.LoadFile(configPath)
		if err != nil {
			log.Fatalf("Failed to load config: %v", err)
		}
		updateCommand := "yes"
		if len(args) > 0 {
			updateCommand = args[0]
		}
		if err := handleUpdateCommand(updateCommand, cfg, configPath); err != nil {
			log.Fatalf("Update failed: %v", err)
		}
	case "mode":
		if len(args) == 0 {
			showCurrentMode(configPath)
			return
		}
		setApplicationMode(args[0], configPath)
	case "setup":
		runInitialSetup(configPath)
	case "pgp":
		cfg, err := config.LoadFile(configPath)
		if err != nil {
			log.Fatalf("Failed to load config: %v", err)
		}
		if err := handlePGPMaintenance(args, cfg, dataDir); err != nil {
			log.Fatalf("PGP maintenance failed: %v", err)
		}
	case "security":
		cfg, err := config.LoadFile(configPath)
		if err != nil {
			log.Fatalf("Failed to load config: %v", err)
		}
		if err := handleSecurityMaintenance(args, cfg, dataDir); err != nil {
			log.Fatalf("Security maintenance failed: %v", err)
		}
	default:
		fmt.Printf("Unknown maintenance command: %s\n", cmd)
		fmt.Println("Available commands: backup, restore, update, mode, setup, pgp, security, tor")
		os.Exit(1)
	}
}

func newestBackup(directory string) (string, error) {
	entries, err := os.ReadDir(directory)
	if err != nil {
		return "", fmt.Errorf("read backup directory: %w", err)
	}
	var newest string
	var newestTime time.Time
	for _, entry := range entries {
		if entry.IsDir() || (!strings.HasPrefix(entry.Name(), "anime_backup_") && !strings.HasPrefix(entry.Name(), "anime-backup-")) {
			continue
		}
		if !strings.HasSuffix(entry.Name(), ".tar.gz") && !strings.HasSuffix(entry.Name(), ".tar.gz.enc") {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		if newest == "" || info.ModTime().After(newestTime) {
			newest = filepath.Join(directory, entry.Name())
			newestTime = info.ModTime()
		}
	}
	if newest == "" {
		return "", fmt.Errorf("no backup archive found in %s", directory)
	}
	return newest, nil
}

func handlePGPMaintenance(args []string, cfg *config.Config, dataDir string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: %s --maintenance pgp {generate|rotate|publish|import <file>|export public [path]|export private <path>|delete}", commandName())
	}
	if err := authorizeMaintenance(cfg); err != nil {
		return err
	}
	db, err := database.Open(cfg.Server.Database, filepath.Join(dataDir, "db"))
	if err != nil {
		return err
	}
	defer func() {
		if err := db.SQL.Close(); err != nil {
			log.Printf("database close failed: %v", err)
		}
	}()
	installationSecret, err := database.AppSecret(context.Background(), db.SQL, "installation_secret")
	if err != nil {
		return err
	}
	securityDir := filepath.Join(cfg.ConfigDir, "security")
	switch args[0] {
	case "generate":
		contact := strings.TrimSpace(cfg.Server.Contact.Security.Email)
		if contact == "" {
			contact = strings.TrimSpace(cfg.Server.Contact.Admin.Email)
		}
		if contact == "" && cfg.Server.FQDN != "" {
			contact = "security@" + strings.TrimSpace(cfg.Server.FQDN)
		}
		if contact == "" {
			return fmt.Errorf("configure contact.security.email or server.fqdn before generating the security key")
		}
		fingerprint, err := server.GenerateSecurityPGPKey(cfg.ConfigDir, installationSecret, "Anime Security", contact, time.Now().UTC())
		if err != nil {
			return err
		}
		created := time.Now().UTC()
		_, err = db.SQL.Exec(`INSERT INTO security_pgp_metadata (id, fingerprint, created_at, expires_at, revoked) VALUES (1, ?, ?, ?, 0) ON CONFLICT(id) DO UPDATE SET fingerprint=excluded.fingerprint, created_at=excluded.created_at, expires_at=excluded.expires_at, last_rotated_at=NULL, revoked=0`, fingerprint, created.Format(time.RFC3339), created.AddDate(2, 0, 0).Format(time.RFC3339))
		if err != nil {
			_ = os.Remove(filepath.Join(securityDir, "pgp.pub.asc"))
			_ = os.Remove(filepath.Join(securityDir, "pgp.priv.asc.enc"))
			return err
		}
		cfg.WebSecurity.PublishPGPKey = true
		if err := config.Save(filepath.Join(cfg.ConfigDir, "server.yml"), cfg); err != nil {
			return err
		}
		fmt.Printf("Generated security PGP key %s\n", fingerprint)
		if err := server.PublishSecurityPGPKey(context.Background(), cfg, db.SQL); err != nil {
			log.Printf("security.pgp_publish_pending reason=%q", err.Error())
		}
		return nil
	case "import":
		if len(args) != 2 {
			return fmt.Errorf("usage: %s --maintenance pgp import <file>", commandName())
		}
		if err := authorizeMaintenance(cfg); err != nil {
			return err
		}
		private, err := os.ReadFile(args[1])
		if err != nil {
			return err
		}
		fingerprint, identityEmail, err := server.InspectSecurityPGPPrivateKey(private)
		if err != nil {
			return err
		}
		if existingPublic, readErr := os.ReadFile(filepath.Join(securityDir, "pgp.pub.asc")); readErr == nil {
			existingFingerprint, parseErr := server.InspectSecurityPGPPublicKey(existingPublic)
			if parseErr != nil {
				return parseErr
			}
			if existingFingerprint != fingerprint {
				return fmt.Errorf("a different security key is active; rotate it rather than importing over retained reports")
			}
		} else if !os.IsNotExist(readErr) {
			return readErr
		}
		var storedFingerprint string
		metadataErr := db.SQL.QueryRow(`SELECT fingerprint FROM security_pgp_metadata WHERE id = 1`).Scan(&storedFingerprint)
		if metadataErr == nil && storedFingerprint != fingerprint {
			return fmt.Errorf("imported key does not match the recorded security key; retained reports may require the original key")
		}
		if metadataErr == sql.ErrNoRows {
			var encryptedReports int
			if err := db.SQL.QueryRow(`SELECT COUNT(*) FROM security_reports WHERE body_alg = 'pgp'`).Scan(&encryptedReports); err != nil {
				return err
			}
			if encryptedReports > 0 {
				return fmt.Errorf("cannot import an unknown key while PGP-encrypted reports exist")
			}
		} else if metadataErr != nil {
			return metadataErr
		}
		expectedEmail := strings.TrimSpace(cfg.Server.Contact.Security.Email)
		if expectedEmail == "" {
			expectedEmail = strings.TrimSpace(cfg.Server.Contact.Admin.Email)
		}
		if expectedEmail == "" && strings.TrimSpace(cfg.Server.FQDN) != "" {
			expectedEmail = "security@" + strings.TrimSpace(cfg.Server.FQDN)
		}
		if expectedEmail != "" && !strings.EqualFold(expectedEmail, identityEmail) {
			fmt.Printf("Warning: imported key identity %s does not match configured security contact %s. Type IMPORT KEY to override: ", identityEmail, expectedEmail)
			confirmation, readErr := bufio.NewReader(os.Stdin).ReadString('\n')
			if readErr != nil || strings.TrimSpace(confirmation) != "IMPORT KEY" {
				return fmt.Errorf("key identity mismatch; import cancelled")
			}
		}
		fingerprint, _, err = server.ImportSecurityPGPPrivateKey(cfg.ConfigDir, installationSecret, private)
		if err != nil {
			return err
		}
		created := time.Now().UTC()
		_, err = db.SQL.Exec(`INSERT INTO security_pgp_metadata (id, fingerprint, created_at, expires_at, revoked) VALUES (1, ?, ?, ?, 0) ON CONFLICT(id) DO UPDATE SET fingerprint=excluded.fingerprint, created_at=excluded.created_at, expires_at=excluded.expires_at, last_rotated_at=NULL, revoked=0`, fingerprint, created.Format(time.RFC3339), created.AddDate(2, 0, 0).Format(time.RFC3339))
		if err != nil {
			return err
		}
		cfg.WebSecurity.PublishPGPKey = true
		if err := config.Save(filepath.Join(cfg.ConfigDir, "server.yml"), cfg); err != nil {
			return err
		}
		if err := server.PublishSecurityPGPKey(context.Background(), cfg, db.SQL); err != nil {
			log.Printf("security.pgp_publish_pending reason=%q", err.Error())
		}
		fmt.Printf("Imported security PGP key %s\n", fingerprint)
		return nil
	case "publish":
		if len(args) != 1 {
			return fmt.Errorf("usage: %s --maintenance pgp publish", commandName())
		}
		return server.PublishSecurityPGPKey(context.Background(), cfg, db.SQL)
	case "rotate":
		if len(args) != 1 {
			return fmt.Errorf("usage: %s --maintenance pgp rotate", commandName())
		}
		contact := strings.TrimSpace(cfg.Server.Contact.Security.Email)
		if contact == "" {
			contact = strings.TrimSpace(cfg.Server.Contact.Admin.Email)
		}
		if contact == "" && cfg.Server.FQDN != "" {
			contact = "security@" + strings.TrimSpace(cfg.Server.FQDN)
		}
		if contact == "" {
			return fmt.Errorf("configure contact.security.email or server.fqdn before rotating the security key")
		}
		fingerprint, err := server.RotateSecurityPGPKey(cfg.ConfigDir, installationSecret, db.SQL, "Anime Security", contact, time.Now().UTC())
		if err != nil {
			return err
		}
		cfg.WebSecurity.PublishPGPKey = true
		if err := config.Save(filepath.Join(cfg.ConfigDir, "server.yml"), cfg); err != nil {
			return err
		}
		if err := server.PublishSecurityPGPKey(context.Background(), cfg, db.SQL); err != nil {
			log.Printf("security.pgp_publish_pending reason=%q", err.Error())
		}
		fmt.Printf("Rotated security PGP key %s\n", fingerprint)
		return nil
	case "export":
		if len(args) < 2 {
			return fmt.Errorf("usage: %s --maintenance pgp export {public [path]|private <path>}", commandName())
		}
		switch args[1] {
		case "public":
			key, err := os.ReadFile(filepath.Join(securityDir, "pgp.pub.asc"))
			if err != nil {
				return err
			}
			if len(args) < 3 {
				_, err = os.Stdout.Write(key)
				return err
			}
			return os.WriteFile(args[2], key, 0644)
		case "private":
			if len(args) != 3 {
				return fmt.Errorf("usage: %s --maintenance pgp export private <path>", commandName())
			}
			if err := authorizeMaintenance(cfg); err != nil {
				return err
			}
			var previousExport string
			err := db.SQL.QueryRow(`SELECT exported_at FROM security_pgp_exports WHERE id = 1`).Scan(&previousExport)
			if err == nil {
				last, parseErr := time.Parse(time.RFC3339, previousExport)
				if parseErr == nil && time.Since(last) < time.Hour {
					return fmt.Errorf("private-key export is limited to once per hour")
				}
			} else if err != sql.ErrNoRows {
				return err
			}
			reader := bufio.NewReader(os.Stdin)
			fmt.Print("Reason for exporting the private key: ")
			reason, err := reader.ReadString('\n')
			if err != nil || strings.TrimSpace(reason) == "" {
				return fmt.Errorf("an export reason is required")
			}
			fmt.Print("Type EXPORT PRIVATE SECURITY KEY to continue: ")
			confirmation, err := reader.ReadString('\n')
			if err != nil || strings.TrimSpace(confirmation) != "EXPORT PRIVATE SECURITY KEY" {
				return fmt.Errorf("confirmation did not match")
			}
			if err := server.ExportSecurityPGPPrivateKey(cfg.ConfigDir, installationSecret, args[2]); err != nil {
				return err
			}
			exportedAt := time.Now().UTC().Format(time.RFC3339)
			_, err = db.SQL.Exec(`INSERT INTO security_pgp_exports (id, exported_at) VALUES (1, ?) ON CONFLICT(id) DO UPDATE SET exported_at=excluded.exported_at`, exportedAt)
			if err != nil {
				return err
			}
			operatorIP := "local"
			if remote := strings.Fields(os.Getenv("SSH_CLIENT")); len(remote) > 0 {
				operatorIP = remote[0]
			}
			_, _ = db.SQL.Exec(`INSERT INTO audit_log (timestamp, level, category, action, actor_ip, target_type, target_id, details, success) VALUES (?, 'warning', 'security', 'private_key_exported', ?, 'pgp_key', 'project', ?, 1)`, time.Now().UTC().Unix(), operatorIP, strings.TrimSpace(reason))
			_ = logging.RecordAudit(logging.AuditRecord{Event: "private_key_exported", Category: "security", Severity: "warn", Actor: logging.AuditActor{Type: "operator"}, Target: map[string]any{"type": "pgp_key", "id": "project"}, Details: map[string]any{"reason": strings.TrimSpace(reason)}, Result: "success", Source: "cli"})
			log.Printf("security.private_key_exported operator_ip=%q path=%q reason=%q", operatorIP, args[2], strings.TrimSpace(reason))
			return nil
		default:
			return fmt.Errorf("unknown PGP export type %q", args[1])
		}
	case "delete":
		if err := authorizeMaintenance(cfg); err != nil {
			return err
		}
		fmt.Println("Warning: retained PGP-encrypted reports will no longer be decryptable.")
		fmt.Print("Type DELETE SECURITY PGP KEY to continue: ")
		confirmation, err := bufio.NewReader(os.Stdin).ReadString('\n')
		if err != nil || strings.TrimSpace(confirmation) != "DELETE SECURITY PGP KEY" {
			return fmt.Errorf("confirmation did not match")
		}
		for _, filename := range []string{"pgp.pub.asc", "pgp.pub.asc.sig", "pgp.pub.old.asc", "pgp.priv.asc.enc", "pgp.priv.old.asc.enc"} {
			if err := os.Remove(filepath.Join(securityDir, filename)); err != nil && !os.IsNotExist(err) {
				return err
			}
		}
		_, err = db.SQL.Exec(`UPDATE security_pgp_metadata SET revoked=1 WHERE id=1`)
		if err != nil {
			return err
		}
		cfg.WebSecurity.PublishPGPKey = false
		err = config.Save(filepath.Join(cfg.ConfigDir, "server.yml"), cfg)
		return err
	default:
		return fmt.Errorf("unknown PGP action %q; available: generate, rotate, publish, import, export, delete", args[0])
	}
}

func handleSecurityMaintenance(args []string, cfg *config.Config, dataDir string) error {
	if err := authorizeMaintenance(cfg); err != nil {
		return err
	}
	db, err := database.Open(cfg.Server.Database, filepath.Join(dataDir, "db"))
	if err != nil {
		return err
	}
	defer func() {
		if err := db.SQL.Close(); err != nil {
			log.Printf("database close failed: %v", err)
		}
	}()
	return server.MaintainSecurityReports(context.Background(), db, cfg, args, os.Stdout)
}

func authorizeMaintenance(cfg *config.Config) error {
	if paths.IsElevated() {
		return nil
	}
	fmt.Print("Operator token: ")
	provided, err := term.ReadPassword(int(os.Stdin.Fd()))
	fmt.Println()
	if err != nil {
		return fmt.Errorf("read operator token: %w", err)
	}
	providedHash := sha256.Sum256(provided)
	configuredHash := sha256.Sum256([]byte(cfg.Server.Token))
	valid := subtle.ConstantTimeCompare(providedHash[:], configuredHash[:])
	valid &= subtle.ConstantTimeEq(int32(len(provided)), int32(len(cfg.Server.Token)))
	if cfg.Server.Token == "" || valid != 1 {
		return fmt.Errorf("invalid credentials")
	}
	return nil
}

func setApplicationMode(value, configPath string) {
	selectedMode, err := mode.ParseAppMode(value)
	if err != nil {
		log.Fatalf("Invalid application mode: %v", err)
	}
	cfg, err := config.LoadFile(configPath)
	if err != nil {
		log.Fatalf("Failed to load config: %v", err)
	}
	if !paths.IsElevated() {
		fmt.Print("Operator token: ")
		provided, err := term.ReadPassword(int(os.Stdin.Fd()))
		fmt.Println()
		if err != nil {
			log.Fatalf("Failed to read operator token: %v", err)
		}
		providedHash := sha256.Sum256(provided)
		configuredHash := sha256.Sum256([]byte(cfg.Server.Token))
		valid := subtle.ConstantTimeCompare(providedHash[:], configuredHash[:])
		valid &= subtle.ConstantTimeEq(int32(len(provided)), int32(len(cfg.Server.Token)))
		if cfg.Server.Token == "" || valid != 1 {
			log.Fatal("Invalid credentials")
		}
	}
	cfg.Server.Mode = string(selectedMode)
	if err := config.Save(configPath, cfg); err != nil {
		log.Fatalf("Failed to save application mode: %v", err)
	}
	fmt.Printf("Application mode set to: %s\n", selectedMode)
}

// Maintenance functions
func maintenanceBackup(configDir, dataDir, backupFile, configPath, backupDir string) error {
	return maintenanceBackupWithOptions(configDir, dataDir, backupFile, configPath, "", backupDir, false, false)
}

func extractBackupModifiers(args []string) (includeData, includeSSL, invalid bool) {
	clean := make([]string, 0, len(args))
	maintenanceBackup := false
	for index := 0; index < len(args); index++ {
		argument := args[index]
		if argument == "--maintenance" && index+1 < len(args) {
			maintenanceBackup = args[index+1] == "backup"
		}
		if strings.HasPrefix(argument, "--maintenance=") {
			maintenanceBackup = strings.TrimPrefix(argument, "--maintenance=") == "backup"
		}
		if argument == "--include-data" {
			if maintenanceBackup {
				includeData = true
			} else {
				invalid = true
			}
			continue
		}
		if argument == "--include-ssl" {
			if maintenanceBackup {
				includeSSL = true
			} else {
				invalid = true
			}
			continue
		}
		clean = append(clean, argument)
	}
	os.Args = append([]string{os.Args[0]}, clean...)
	return includeData, includeSSL, invalid
}

func maintenanceBackupWithOptions(configDir, dataDir, backupFile, configPath, cacheDir, backupDir string, includeData, includeSSL bool) error {
	cfg, err := config.LoadFile(configPath)
	if err != nil {
		return fmt.Errorf("load backup configuration: %w", err)
	}
	if cfg.Server.Backup.EncryptionPassword != "" && !strings.HasSuffix(backupFile, ".enc") {
		backupFile += ".enc"
	}
	_, err = backup.Create(backup.CreateOptions{
		ConfigDir:   configDir,
		DataDir:     dataDir,
		CacheDir:    cacheDir,
		OutputPath:  backupFile,
		AppVersion:  Version,
		Password:    cfg.Server.Backup.EncryptionPassword,
		Compliance:  cfg.Server.Compliance.Enabled(),
		IncludeData: includeData,
		IncludeSSL:  includeSSL,
	})
	if err != nil {
		return err
	}
	if cfg.Server.Backup.EncryptionPassword == "" {
		fmt.Println("⚠ BACKUP ENCRYPTION NOT CONFIGURED")
		fmt.Println("Backups are unencrypted. Set backup.encryption.password in secrets.yml to encrypt them.")
	}
	if err := backup.ApplyRetention(backupDir, cfg.Server.Backup.Retention, cfg.Server.Backup.EncryptionPassword); err != nil {
		log.Printf("backup retention cleanup failed: %v", err)
	}
	fmt.Printf("Backup created successfully: %s\n", backupFile)
	return nil
}

func recordBackupHistory(db *sql.DB, backupPath string, manifest backup.Manifest, kind string) error {
	return recordBackupHistoryContext(context.Background(), db, backupPath, manifest, kind)
}

func recordBackupHistoryContext(ctx context.Context, db *sql.DB, backupPath string, manifest backup.Manifest, kind string) error {
	if db == nil {
		return fmt.Errorf("backup history database is unavailable")
	}
	info, err := os.Stat(backupPath)
	if err != nil {
		return fmt.Errorf("inspect created backup for history: %w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin backup history transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO backups (filename, filepath, size_bytes, type, created_at, checksum, notes) VALUES (?, ?, ?, ?, ?, ?, ?)`, filepath.Base(backupPath), backupPath, info.Size(), kind, manifest.CreatedAt.Unix(), manifest.Checksum, "verified"); err != nil {
		return fmt.Errorf("record backup history: %w", err)
	}
	details, _ := json.Marshal(map[string]interface{}{"filename": filepath.Base(backupPath), "size_bytes": info.Size(), "type": kind, "checksum": manifest.Checksum})
	if _, err := tx.ExecContext(ctx, `INSERT INTO audit_log (timestamp, level, category, action, target_type, target_id, details, success) VALUES (?, 'info', 'backup', 'backup.created', 'backup', ?, ?, 1)`, manifest.CreatedAt.Unix(), filepath.Base(backupPath), string(details)); err != nil {
		return fmt.Errorf("audit backup history: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit backup history: %w", err)
	}
	_ = logging.RecordAudit(logging.AuditRecord{Event: "backup.created", Category: "backup", Severity: "info", Actor: logging.AuditActor{Type: "system"}, Target: map[string]any{"type": "backup", "id": filepath.Base(backupPath)}, Details: map[string]any{"size_bytes": info.Size(), "type": kind, "checksum": manifest.Checksum}, Result: "success"})
	return nil
}

func recordBackupSkipped(db *sql.DB, reason string) error {
	return recordBackupSkippedContext(context.Background(), db, reason)
}

func recordBackupSkippedContext(ctx context.Context, db *sql.DB, reason string) error {
	if db == nil {
		return fmt.Errorf("backup audit database is unavailable")
	}
	details, err := json.Marshal(map[string]string{"reason": reason})
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	_, err = db.ExecContext(ctx, `INSERT INTO audit_log (timestamp, level, category, action, target_type, target_id, details, success) VALUES (?, 'error', 'backup', 'backup.skipped_disk_full', 'backup', '', ?, 0)`, time.Now().Unix(), string(details))
	if err == nil {
		_ = logging.RecordAudit(logging.AuditRecord{Event: "backup.skipped_disk_full", Category: "backup", Severity: "error", Actor: logging.AuditActor{Type: "system"}, Details: map[string]any{"reason": reason}, Result: "failure"})
	}
	return err
}

func checkDiskSpace(ctx context.Context, db *sql.DB, srv *server.Server, directories []string, settings config.DiskLowConfig) error {
	if db == nil {
		return fmt.Errorf("disk check database is unavailable")
	}
	threshold := settings.ThresholdPercent
	if threshold < 1 || threshold > 100 {
		threshold = 85
	}
	repeat, err := time.ParseDuration(settings.Repeat)
	if err != nil || repeat <= 0 {
		repeat = 24 * time.Hour
	}
	seen := make(map[string]bool)
	for _, directory := range directories {
		if strings.TrimSpace(directory) == "" {
			continue
		}
		usage, err := disk.Usage(directory)
		if err != nil {
			return fmt.Errorf("inspect disk usage for %s: %w", directory, err)
		}
		volume := usage.Path
		if volume == "" {
			volume = directory
		}
		if seen[volume] {
			continue
		}
		seen[volume] = true
		key := "notifications.disk_low." + volume
		var lastNotice int64
		queryErr := db.QueryRowContext(ctx, `SELECT value FROM config WHERE key = ?`, key).Scan(&lastNotice)
		if queryErr != nil && !errors.Is(queryErr, sql.ErrNoRows) {
			return fmt.Errorf("load disk warning state: %w", queryErr)
		}
		if usage.UsedPercent >= float64(threshold) {
			now := time.Now().UTC()
			if errors.Is(queryErr, sql.ErrNoRows) || now.Sub(time.Unix(lastNotice, 0)) >= repeat {
				if bool(settings.Enabled) {
					_ = srv.SendOperatorEvent("disk_low", "WARN", "disk space low", "", map[string]string{"path": directory, "used_percent": fmt.Sprintf("%.1f", usage.UsedPercent), "free": fmt.Sprintf("%d bytes", usage.Free), "threshold_percent": fmt.Sprint(threshold)})
				}
				if _, err := db.ExecContext(ctx, `INSERT OR REPLACE INTO config (key, value, type, updated_at) VALUES (?, ?, 'integer', ?)`, key, fmt.Sprint(now.Unix()), now.Unix()); err != nil {
					return fmt.Errorf("save disk warning state: %w", err)
				}
			}
			continue
		}
		if usage.UsedPercent <= float64(threshold-5) && queryErr == nil {
			if _, err := db.ExecContext(ctx, `DELETE FROM config WHERE key = ?`, key); err != nil {
				return fmt.Errorf("clear disk warning state: %w", err)
			}
			log.Printf("operator_event level=INFO message=%q path=%q", "Disk space recovered", directory)
		}
	}
	return nil
}

func backupDiskSkipReason(directory, password string, threshold int) (string, error) {
	usage, err := disk.Usage(directory)
	if err != nil {
		return "", fmt.Errorf("inspect backup volume capacity: %w", err)
	}
	return backupDiskSkipReasonWithUsage(directory, password, threshold, usage)
}

func backupDiskSkipReasonWithUsage(directory, password string, threshold int, usage *disk.UsageStat) (string, error) {
	if threshold < 1 || threshold > 100 {
		threshold = 90
	}
	if usage.UsedPercent > float64(threshold) {
		return fmt.Sprintf("volume usage %.1f%% exceeds %d%%", usage.UsedPercent, threshold), nil
	}
	basePath, _, err := backup.NewestFull(directory, password)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("inspect most recent full backup: %w", err)
	}
	info, err := os.Stat(basePath)
	if err != nil {
		return "", fmt.Errorf("inspect most recent full backup size: %w", err)
	}
	if uint64(info.Size()) > usage.Free/2 {
		return fmt.Sprintf("free space %d bytes is below twice the previous backup size %d bytes", usage.Free, info.Size()), nil
	}
	return "", nil
}

func maintenanceBackupTest(configDir, dataDir, configPath string) error {
	cfg, err := config.LoadFile(configPath)
	if err != nil {
		return err
	}
	privatePath := filepath.Join(configDir, "security", "pgp.priv.asc.enc")
	publicPath := filepath.Join(configDir, "security", "pgp.pub.asc")
	if _, err := os.Stat(privatePath); os.IsNotExist(err) {
		if _, publicErr := os.Stat(publicPath); os.IsNotExist(publicErr) {
			fmt.Println("Backup test: no PGP keypair is configured")
			return nil
		}
	}
	db, err := database.OpenReadOnly(cfg.Server.Database, filepath.Join(dataDir, "db"))
	if err != nil {
		return err
	}
	defer func() {
		if err := db.SQL.Close(); err != nil {
			log.Printf("database close failed: %v", err)
		}
	}()
	installationSecret, err := database.AppSecret(context.Background(), db.SQL, "installation_secret")
	if err != nil {
		return err
	}
	private, err := server.DecryptSecurityPGPPrivateKey(privatePath, installationSecret)
	if err != nil {
		return fmt.Errorf("encrypted private key cannot be decrypted: %w", err)
	}
	defer func() {
		for index := range private {
			private[index] = 0
		}
	}()
	privateFingerprint, _, err := server.InspectSecurityPGPPrivateKey(private)
	if err != nil {
		return fmt.Errorf("decrypted private key is invalid: %w", err)
	}
	public, err := os.ReadFile(publicPath)
	if err != nil {
		return fmt.Errorf("read public key: %w", err)
	}
	publicFingerprint, err := server.InspectSecurityPGPPublicKey(public)
	if err != nil {
		return fmt.Errorf("public key is invalid: %w", err)
	}
	if privateFingerprint != publicFingerprint {
		return fmt.Errorf("public and private key fingerprints do not match")
	}
	var recordedFingerprint string
	if err := db.SQL.QueryRow(`SELECT fingerprint FROM security_pgp_metadata WHERE id = 1`).Scan(&recordedFingerprint); err != nil {
		return fmt.Errorf("read PGP key metadata: %w", err)
	}
	if recordedFingerprint != privateFingerprint {
		return fmt.Errorf("database and keypair fingerprints do not match")
	}
	fmt.Printf("Backup test passed: encrypted PGP private key decrypts and matches fingerprint %s\n", privateFingerprint)
	return nil
}

func maintenanceRestore(backupFile, configDir, dataDir, configPath string) (returnErr error) {
	defer func() {
		record := logging.AuditRecord{Event: "backup.restored", Category: "backup", Severity: "info", Actor: logging.AuditActor{Type: "operator"}, Target: map[string]any{"type": "backup", "id": filepath.Base(backupFile)}, Result: "success", Source: "cli"}
		if returnErr != nil {
			record.Event = "backup.restore_failed"
			record.Severity = "error"
			record.Result = "failure"
			record.Reason = returnErr.Error()
		}
		_ = logging.RecordAudit(record)
	}()
	fmt.Printf("Restoring from backup: %s\n", backupFile)

	if _, err := os.Stat(backupFile); err != nil {
		return fmt.Errorf("backup file is unavailable: %w", err)
	}
	cfg, err := config.LoadFile(configPath)
	if err != nil {
		return fmt.Errorf("load configuration for restore: %w", err)
	}
	if err := authorizeRestore(cfg, dataDir); err != nil {
		return fmt.Errorf("restore authorization failed: %w", err)
	}
	password := ""
	if strings.HasSuffix(strings.ToLower(backupFile), ".enc") {
		password, err = promptSecret("Enter backup password: ")
		if err != nil {
			return fmt.Errorf("restore password prompt failed: %w", err)
		}
	}
	limits := configuredRestoreLimits(cfg)
	if err := backup.Verify(backupFile, password, limits); err != nil {
		return fmt.Errorf("backup verification failed: %w", err)
	}
	wasRunning, err := service.IsRunning()
	if err != nil {
		return fmt.Errorf("inspect service state before restore: %w", err)
	}
	if wasRunning {
		if err := service.Stop(); err != nil {
			return fmt.Errorf("stop service before restore: %w", err)
		}
	}

	// Validate and stage the complete archive before copying any files into
	// configured locations. Restore never extracts an untrusted archive at /
	// or follows archive-provided links.
	if err := backup.RestoreWithPassword(backupFile, configDir, dataDir, password, limits); err != nil {
		if wasRunning {
			if restartErr := service.Start(); restartErr != nil {
				return fmt.Errorf("restore failed: %v; restarting the original service also failed: %w", err, restartErr)
			}
		}
		return fmt.Errorf("restore: %w", err)
	}
	restoredConfig, loadErr := config.LoadFile(filepath.Join(configDir, "server.yml"))
	if loadErr != nil {
		if wasRunning {
			if restartErr := service.Start(); restartErr != nil {
				return fmt.Errorf("restore completed but restored configuration could not load (%v) and service restart failed: %w", loadErr, restartErr)
			}
		}
		return fmt.Errorf("restore completed but restored configuration could not load: %w", loadErr)
	}
	if restoredConfig != nil {
		if keyExists, _ := os.Stat(filepath.Join(configDir, "security", "pgp.pub.asc")); keyExists != nil {
			if db, openErr := database.Open(restoredConfig.Server.Database, filepath.Join(dataDir, "db")); openErr == nil {
				if publishErr := server.PublishSecurityPGPKey(context.Background(), restoredConfig, db.SQL); publishErr != nil {
					log.Printf("security.pgp_restore_publish_pending reason=%q", publishErr.Error())
				}
				if closeErr := db.SQL.Close(); closeErr != nil {
					log.Printf("restore database close failed: %v", closeErr)
				}
			} else {
				log.Printf("security.pgp_restore_publish_pending reason=database_unavailable")
			}
		}
	}

	if wasRunning {
		if err := service.Start(); err != nil {
			return fmt.Errorf("restore completed but service restart failed: %w", err)
		}
	}
	fmt.Println("Restore completed successfully")
	return nil
}

func configuredRestoreLimits(cfg *config.Config) backup.RestoreLimits {
	defaults := backup.RestoreLimits{}
	archiveSize, err := backup.ParseSize(cfg.Server.Restore.MaxArchiveSize)
	if err != nil {
		log.Printf("invalid restore.max_archive_size; using default 1G")
		archiveSize = 1 << 30
	}
	expandedSize, err := backup.ParseSize(cfg.Server.Restore.MaxExpandedSize)
	if err != nil {
		log.Printf("invalid restore.max_expanded_size; using default 4G")
		expandedSize = 4 << 30
	}
	fileSize, err := backup.ParseSize(cfg.Server.Restore.MaxFileSize)
	if err != nil {
		log.Printf("invalid restore.max_file_size; using default 512M")
		fileSize = 512 << 20
	}
	limits := backup.RestoreLimits{MaxArchiveSize: archiveSize, MaxExpandedSize: expandedSize, MaxFileSize: fileSize, MaxFiles: cfg.Server.Restore.MaxFiles, MaxRatio: int64(cfg.Server.Restore.MaxRatio)}
	if cfg.Server.Restore.MaxFiles < 1 {
		log.Printf("invalid restore.max_files; using default 10000")
		limits.MaxFiles = defaults.MaxFiles
	}
	if cfg.Server.Restore.MaxRatio < 1 {
		log.Printf("invalid restore.max_ratio; using default 100")
		limits.MaxRatio = defaults.MaxRatio
	}
	return limits
}

func authorizeRestore(cfg *config.Config, dataDir string) error {
	if cfg.Server.Database.Driver == "sqlite" {
		databaseFile := filepath.Join(dataDir, "db", "server.db")
		if info, err := os.Stat(databaseFile); os.IsNotExist(err) || (err == nil && info.Size() == 0) {
			return nil
		}
	}
	if paths.IsElevated() {
		fmt.Print("This will overwrite the current configuration and data. Type RESTORE to continue: ")
		var confirmation string
		if _, err := fmt.Fscan(bufio.NewReader(os.Stdin), &confirmation); err != nil {
			return err
		}
		if confirmation != "RESTORE" {
			return fmt.Errorf("restore was not confirmed")
		}
		return nil
	}
	provided, err := promptSecret("Operator token: ")
	if err != nil {
		return err
	}
	if len(provided) != len(cfg.Server.Token) || subtle.ConstantTimeCompare([]byte(provided), []byte(cfg.Server.Token)) != 1 {
		return fmt.Errorf("operator token is invalid")
	}
	return nil
}

func promptSecret(prompt string) (string, error) {
	fmt.Print(prompt)
	value, err := term.ReadPassword(int(os.Stdin.Fd()))
	fmt.Println()
	if err != nil {
		return "", err
	}
	return string(value), nil
}

// setApplicationMode sets the application mode
// showCurrentMode displays the current application mode
func showCurrentMode(configPath string) {
	cfg, err := config.LoadFile(configPath)
	if err != nil {
		log.Fatalf("Failed to load config: %v", err)
	}

	mode := cfg.Server.Mode
	if mode == "" {
		mode = "production"
	}
	fmt.Printf("Current mode: %s\n", mode)
}

// runInitialSetup runs the initial setup wizard
func runInitialSetup(configPath string) {
	fmt.Println("Anime API Initial Setup")
	fmt.Println("========================")

	cfg, err := config.LoadFile(configPath)
	if err != nil {
		log.Fatalf("Failed to load config: %v", err)
	}

	// Interactive setup would go here
	// For now, just show current configuration
	fmt.Printf("\nConfiguration file: %s\n", configPath)
	fmt.Printf("Current port: %s\n", cfg.Server.Port)
	fmt.Printf("Current mode: %s\n", cfg.Server.Mode)
	fmt.Println("\nSetup complete. Edit the configuration file to customize settings.")
}

// handleUpdateCommand handles update-related commands
func handleUpdateCommand(cmd string, cfg *config.Config, configPath string) error {
	args := flag.Args()

	switch cmd {
	case "check":
		release, err := checkForUpdate(cfg)
		if err != nil {
			return err
		}
		if err := persistUpdateCheck(cfg, release); err != nil {
			return fmt.Errorf("persist update check result: %w", err)
		}
		if release == nil {
			fmt.Printf("%s is up to date on the %s channel.\n", Version, cfg.Server.Update.Branch)
			return nil
		}
		fmt.Printf("Update available: %s (current: %s)\n", release.TagName, Version)
		return nil
	case "yes":
		release, err := checkForUpdate(cfg)
		if err != nil {
			return err
		}
		if release == nil {
			fmt.Printf("%s is already up to date.\n", Version)
			return nil
		}
		executable, err := os.Executable()
		if err != nil {
			return fmt.Errorf("locate current executable: %w", err)
		}
		client := updater.NewClient()
		if err := client.Install(context.Background(), release, executable); err != nil {
			_ = logging.RecordAudit(logging.AuditRecord{Event: "update.failed", Category: "update", Severity: "error", Actor: logging.AuditActor{Type: "operator"}, Target: map[string]any{"type": "version", "id": release.TagName}, Details: map[string]any{"reason": err.Error()}, Result: "failure", Source: "cli"})
			return err
		}
		_ = logging.RecordAudit(logging.AuditRecord{Event: "update.installed", Category: "update", Severity: "info", Actor: logging.AuditActor{Type: "operator"}, Target: map[string]any{"type": "version", "id": release.TagName}, Details: map[string]any{"previous_version": Version}, Result: "success", Source: "cli"})
		fmt.Printf("Installed update %s. Restarting.\n", release.TagName)
		if updater.IsServiceProcess() {
			return service.Restart()
		}
		return updater.RestartSelf(restartArguments(os.Args[1:]))
	case "branch":
		if len(args) == 0 {
			fmt.Printf("Current update branch: %s\n", cfg.Server.Update.Branch)
			fmt.Printf("Usage: %s --update branch {stable|beta|devel}\n", commandName())
			return nil
		}
		branch, err := updater.NormalizeBranch(args[0])
		if err != nil {
			return err
		}
		cfg.Server.Update.Branch = branch
		if err := config.Save(configPath, cfg); err != nil {
			return fmt.Errorf("save update channel: %w", err)
		}
		_ = logging.RecordAudit(logging.AuditRecord{Event: "config.updated", Category: "config", Severity: "info", Actor: logging.AuditActor{Type: "operator"}, Target: map[string]any{"type": "config", "id": "update.branch"}, Details: map[string]any{"value": branch}, Result: "success", Source: "cli"})
		fmt.Printf("Update branch set to: %s\n", branch)
		return nil
	default:
		return fmt.Errorf("unknown update command %q; expected check, yes, or branch", cmd)
	}
}

func checkForUpdate(cfg *config.Config) (*updater.Release, error) {
	buildEpoch, err := strconv.ParseInt(BuildEpoch, 10, 64)
	if err != nil {
		buildEpoch = 0
	}
	client := updaterClientFactory()
	return client.Check(context.Background(), Version, cfg.Server.Update.Branch, buildEpoch)
}

func normalizeUpdateArgs(args []string) []string {
	result := make([]string, 0, len(args))
	for index, arg := range args {
		if arg == "--update" && (index+1 == len(args) || strings.HasPrefix(args[index+1], "-")) {
			result = append(result, "--update=yes")
		} else {
			result = append(result, arg)
		}
	}
	return result
}

func restartArguments(args []string) []string {
	result := make([]string, 0, len(args))
	for index := 0; index < len(args); index++ {
		arg := args[index]
		if arg == "--update" {
			if index+1 < len(args) && !strings.HasPrefix(args[index+1], "-") {
				index++
			}
			continue
		}
		if strings.HasPrefix(arg, "--update=") || arg == "--maintenance=update" {
			continue
		}
		if arg == "--maintenance" {
			if index+1 < len(args) && args[index+1] == "update" {
				index++
				continue
			}
		}
		result = append(result, arg)
	}
	return result
}

func runCommand(name string, args ...string) {
	cmd := exec.Command(name, args...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		log.Printf("Command failed: %s %v: %v", name, args, err)
	}
}

func buildDate() string {
	seconds, err := strconv.ParseInt(BuildEpoch, 10, 64)
	if err != nil || seconds <= 0 {
		return "N/A"
	}
	return time.Unix(seconds, 0).UTC().Format(time.RFC3339)
}

func printVersion() {
	name := filepath.Base(os.Args[0])
	fmt.Printf("%s %s\nBuilt: %s\nGo: %s\nOS/Arch: %s/%s\n", name, Version, buildDate(), runtime.Version(), runtime.GOOS, runtime.GOARCH)
}

func printShellCommand(command string, args []string) {
	shell := ""
	if len(args) > 0 {
		shell = args[0]
	} else {
		shell = filepath.Base(os.Getenv("SHELL"))
	}
	if shell == "" {
		shell = "bash"
	}
	name := filepath.Base(os.Args[0])
	if command == "help" {
		fmt.Printf("Shell integration for %s: --shell completions [SHELL] or --shell init [SHELL]\n", name)
		return
	}
	if command == "init" {
		switch shell {
		case "bash", "zsh":
			fmt.Printf("source <(%s --shell completions %s)\n", name, shell)
		case "fish":
			fmt.Printf("%s --shell completions fish | source\n", name)
		default:
			fmt.Fprintf(os.Stderr, "unsupported shell %q\n", shell)
			os.Exit(2)
		}
		return
	}
	if command != "completions" {
		shell = command
	}
	switch shell {
	case "bash":
		fmt.Printf("complete -W '--help --version --port --address --config --data --cache --log --backup --pid --baseurl --daemon --debug --color --lang --shell --status --mode --service --maintenance --update --yes' %s\n", name)
	case "zsh":
		fmt.Printf("#compdef %s\n_arguments '*:command:(--help --version --port --address --config --data --cache --log --backup --pid --baseurl --daemon --debug --color --lang --shell --status --mode --service --maintenance --update --yes)'\n", name)
	case "fish":
		fmt.Printf("complete -c %s -f -a '--help --version --port --address --config --data --cache --log --backup --pid --baseurl --daemon --debug --color --lang --shell --status --mode --service --maintenance --update --yes'\n", name)
	default:
		fmt.Fprintf(os.Stderr, "unsupported shell %q\n", shell)
		os.Exit(2)
	}
}
