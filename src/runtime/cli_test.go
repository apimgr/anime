package runtime

import (
	"context"
	"database/sql"
	"errors"
	"flag"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/apimgr/anime/src/backup"
	"github.com/apimgr/anime/src/config"
	"github.com/apimgr/anime/src/database"
	"github.com/apimgr/anime/src/logrotate"
	"github.com/apimgr/anime/src/paths"
	"github.com/apimgr/anime/src/scheduler"
	"github.com/apimgr/anime/src/updater"
	"github.com/shirou/gopsutil/v3/disk"
)

// runExitingHelper re-invokes this test binary as a subprocess with the given
// helper env var set, so os.Exit/log.Fatalf branches can be exercised safely
// without terminating the actual test process.
func runExitingHelper(t *testing.T, helperEnv, testName string) {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^"+testName+"$")
	cmd.Env = append(os.Environ(), helperEnv+"=1")
	if err := cmd.Run(); err == nil {
		t.Fatalf("expected subprocess to exit with a non-zero status")
	} else if _, ok := err.(*exec.ExitError); !ok {
		t.Fatalf("expected an *exec.ExitError, got %v", err)
	}
}

func captureStdout(t *testing.T, fn func()) string {
	t.Helper()

	original := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("failed to create pipe: %v", err)
	}
	os.Stdout = w

	fn()

	if err := w.Close(); err != nil {
		t.Errorf("failed to close captured stdout: %v", err)
	}
	os.Stdout = original

	out, err := io.ReadAll(r)
	if err != nil {
		t.Fatalf("failed to read captured output: %v", err)
	}
	return string(out)
}

func TestPrintHelp(t *testing.T) {
	output := captureStdout(t, printHelp)
	if !strings.Contains(output, "Anime Quotes API Server") {
		t.Errorf("expected help banner in output, got %q", output)
	}
	if !strings.Contains(output, "--service start") {
		t.Errorf("expected service usage in output, got %q", output)
	}
}

func TestPrintHelpUsesExecutableName(t *testing.T) {
	original := os.Args[0]
	os.Args[0] = "/tmp/renamed-server"
	t.Cleanup(func() { os.Args[0] = original })

	output := captureStdout(t, printHelp)
	if !strings.Contains(output, "Usage: renamed-server [options]") {
		t.Fatalf("renamed server help does not show executable name: %q", output)
	}
}

func TestCheckHealthSuccess(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/server/healthz" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	port := server.Listener.Addr().(*net.TCPAddr).Port
	if err := checkHealth(strconv.Itoa(port)); err != nil {
		t.Fatalf("expected healthy response, got error: %v", err)
	}
}

func TestQueryServerStatusIncludesTorHealth(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/server/healthz" {
			t.Fatalf("status request path = %q", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"status":"healthy","mode":"production","uptime":"2 days 5 hours","features":{"tor":{"enabled":true,"running":true,"state":"healthy","status":"healthy","hostname":"health-check.onion"},"i2p":{"enabled":true,"running":true,"state":"running","status":"healthy","hostname":"health-check.b32.i2p","provider":"i2pd"}}}`)
	}))
	defer server.Close()
	port := strconv.Itoa(server.Listener.Addr().(*net.TCPAddr).Port)
	status, code, err := queryServerStatus(port)
	if err != nil || code != http.StatusOK {
		t.Fatalf("queryServerStatus() = %+v, %d, %v", status, code, err)
	}
	if status.Status != "healthy" || status.Mode != "production" || status.Features.Tor.Hostname != "health-check.onion" || status.Features.I2P.State != "running" || status.Features.I2P.Provider != "i2pd" || status.Features.I2P.Hostname != "health-check.b32.i2p" {
		t.Fatalf("unexpected status response: %+v", status)
	}
}

func TestPrintServerStatusReadsLocalI2PHostname(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"status":"healthy","mode":"production","uptime":"1 hour","features":{"i2p":{"enabled":true,"running":true,"state":"running","status":"healthy","hostname":"","provider":"sam"}}}`)
	}))
	defer server.Close()

	dataDir := t.TempDir()
	siteDir := filepath.Join(dataDir, "i2p", "site")
	if err := os.MkdirAll(siteDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(siteDir, "hostname"), []byte("local-address.b32.i2p\n"), 0600); err != nil {
		t.Fatal(err)
	}
	port := strconv.Itoa(server.Listener.Addr().(*net.TCPAddr).Port)
	output := captureStdout(t, func() {
		if code := printServerStatus(port, "", false, dataDir, nil); code != 0 {
			t.Fatalf("printServerStatus() exit = %d", code)
		}
	})
	if !strings.Contains(output, "I2P Eepsite: running (sam)") || !strings.Contains(output, "local-address.b32.i2p") {
		t.Fatalf("status output did not contain local I2P status and address: %q", output)
	}
}

func TestCheckHealthNonOKStatus(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer server.Close()

	port := server.Listener.Addr().(*net.TCPAddr).Port
	if err := checkHealth(strconv.Itoa(port)); err == nil {
		t.Fatal("expected error for non-200 status")
	}
}

func TestCheckHealthConnectionRefused(t *testing.T) {
	if err := checkHealth("1"); err == nil {
		t.Fatal("expected error for unreachable port")
	}
}

func TestSetApplicationMode(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "config.yml")

	output := captureStdout(t, func() {
		setApplicationMode("development", configPath)
	})
	if !strings.Contains(output, "Application mode set to: development") {
		t.Errorf("expected mode confirmation, got %q", output)
	}

	cfg, err := config.LoadFile(configPath)
	if err != nil {
		t.Fatalf("failed to load saved config: %v", err)
	}
	if cfg.Server.Mode != "development" {
		t.Errorf("expected saved mode development, got %q", cfg.Server.Mode)
	}
}

func TestShowCurrentMode(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "config.yml")

	output := captureStdout(t, func() {
		showCurrentMode(configPath)
	})
	if !strings.Contains(output, "Current mode: production") {
		t.Errorf("expected default mode production, got %q", output)
	}
}

func TestRunInitialSetup(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "config.yml")

	output := captureStdout(t, func() {
		runInitialSetup(configPath)
	})
	if !strings.Contains(output, "Setup complete") {
		t.Errorf("expected setup completion message, got %q", output)
	}
	if !strings.Contains(output, configPath) {
		t.Errorf("expected config path in output, got %q", output)
	}
}

func TestHandleUpdateCommandCheck(t *testing.T) {
	useEmptyUpdateFeed(t)
	cfg := config.DefaultConfig()
	cfg.DataDir = t.TempDir()
	output := captureStdout(t, func() {
		if err := handleUpdateCommand("check", cfg, ""); err != nil {
			t.Errorf("check update: %v", err)
		}
	})
	if !strings.Contains(output, "up to date") {
		t.Errorf("expected update check output, got %q", output)
	}
}

func TestTorMaintenanceUsageUsesExitCodeTwo(t *testing.T) {
	if code := runTorMaintenance(nil, nil, "", "", false); code != 2 {
		t.Fatalf("runTorMaintenance() usage exit = %d, want 2", code)
	}
}

func TestHandleUpdateCommandYes(t *testing.T) {
	useEmptyUpdateFeed(t)
	cfg := config.DefaultConfig()
	output := captureStdout(t, func() {
		if err := handleUpdateCommand("yes", cfg, ""); err != nil {
			t.Errorf("update: %v", err)
		}
	})
	if !strings.Contains(output, "already up to date") {
		t.Errorf("expected install updates output, got %q", output)
	}
}

func TestHandleUpdateCommandBranchShowCurrent(t *testing.T) {
	oldArgs := os.Args
	defer func() { os.Args = oldArgs }()
	os.Args = []string{"anime"}
	flag.CommandLine = flag.NewFlagSet(os.Args[0], flag.ContinueOnError)
	flag.Parse()

	cfg := config.DefaultConfig()
	output := captureStdout(t, func() {
		if err := handleUpdateCommand("branch", cfg, ""); err != nil {
			t.Errorf("show branch: %v", err)
		}
	})
	if !strings.Contains(output, "Current update branch") {
		t.Errorf("expected current branch output, got %q", output)
	}
}

func TestHandleServiceCommandHelp(t *testing.T) {
	output := captureStdout(t, func() {
		handleServiceCommand("--help", paths.Directories{})
	})
	if !strings.Contains(output, "Service commands:") {
		t.Errorf("expected service commands help output, got %q", output)
	}
}

func TestHandleMaintenanceCommandMode(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "config.yml")
	output := captureStdout(t, func() {
		handleMaintenanceCommand("mode", "", "", "", "", configPath)
	})
	if !strings.Contains(output, "Current mode: production") {
		t.Errorf("expected current mode output, got %q", output)
	}
}

func TestHandleMaintenanceCommandSetup(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "config.yml")
	output := captureStdout(t, func() {
		handleMaintenanceCommand("setup", "", "", "", "", configPath)
	})
	if !strings.Contains(output, "Setup complete") {
		t.Errorf("expected setup completion output, got %q", output)
	}
}

func TestHandleMaintenanceCommandUpdate(t *testing.T) {
	useEmptyUpdateFeed(t)
	configPath := filepath.Join(t.TempDir(), "server.yml")
	output := captureStdout(t, func() {
		handleMaintenanceCommand("update", "", "", "", "", configPath)
	})
	if !strings.Contains(output, "already up to date") {
		t.Errorf("expected update check output, got %q", output)
	}
}

func TestMaintenanceBackup(t *testing.T) {
	base := t.TempDir()
	configDir := filepath.Join(base, "config")
	dataDir := filepath.Join(base, "data")
	if err := os.MkdirAll(configDir, 0755); err != nil {
		t.Fatalf("failed to create config dir: %v", err)
	}
	if err := os.MkdirAll(dataDir, 0755); err != nil {
		t.Fatalf("failed to create data dir: %v", err)
	}
	configPath := filepath.Join(configDir, "server.yml")
	if err := os.WriteFile(configPath, []byte("server: {}\n"), 0644); err != nil {
		t.Fatalf("failed to write sample config file: %v", err)
	}
	backupFile := filepath.Join(base, "backup.tar.gz")

	output := captureStdout(t, func() {
		if err := maintenanceBackup(configDir, dataDir, backupFile, configPath, filepath.Join(base, "backups")); err != nil {
			t.Errorf("maintenance backup failed: %v", err)
		}
	})
	if !strings.Contains(output, "Backup created successfully") {
		t.Errorf("expected backup success output, got %q", output)
	}
	if _, err := os.Stat(backupFile); err != nil {
		t.Errorf("expected backup file to exist: %v", err)
	}
}

func TestMaintenanceBackupTestWithoutPGPKey(t *testing.T) {
	base := t.TempDir()
	configDir := filepath.Join(base, "config")
	dataDir := filepath.Join(base, "data")
	configPath := filepath.Join(configDir, "server.yml")
	var backupErr error
	output := captureStdout(t, func() {
		backupErr = maintenanceBackupTest(configDir, dataDir, configPath)
	})
	if backupErr != nil {
		t.Fatalf("maintenanceBackupTest returned error: %v", backupErr)
	}
	if !strings.Contains(output, "no PGP keypair is configured") {
		t.Fatalf("backup test output=%q", output)
	}
}

func TestHandleMaintenanceCommandBackup(t *testing.T) {
	base := t.TempDir()
	configDir := filepath.Join(base, "config")
	dataDir := filepath.Join(base, "data")
	configPath := filepath.Join(configDir, "server.yml")
	if err := os.MkdirAll(configDir, 0755); err != nil {
		t.Fatalf("failed to create config dir: %v", err)
	}
	if err := os.MkdirAll(dataDir, 0755); err != nil {
		t.Fatalf("failed to create data dir: %v", err)
	}
	if err := os.WriteFile(configPath, []byte("server: {}\n"), 0600); err != nil {
		t.Fatalf("failed to write config file: %v", err)
	}
	backupDir := filepath.Join(base, "backups")
	if err := os.MkdirAll(backupDir, 0700); err != nil {
		t.Fatalf("failed to create backup dir: %v", err)
	}
	backupFile := filepath.Join(base, "explicit-backup.tar.gz")

	oldArgs := os.Args
	defer func() { os.Args = oldArgs }()
	os.Args = []string{"anime", backupFile}
	flag.CommandLine = flag.NewFlagSet(os.Args[0], flag.ContinueOnError)
	flag.Parse()

	output := captureStdout(t, func() {
		handleMaintenanceCommand("backup", configDir, dataDir, "", backupDir, configPath)
	})
	if !strings.Contains(output, "Backup created successfully") {
		t.Errorf("expected backup success output, got %q", output)
	}
	if _, err := os.Stat(backupFile); err != nil {
		t.Errorf("expected explicit backup file to exist: %v", err)
	}
}

func TestSetApplicationModeInvalidModeHelper(t *testing.T) {
	if os.Getenv("ANIME_HELPER_INVALID_MODE") != "1" {
		t.Skip("only runs as a subprocess helper")
	}
	setApplicationMode("bogus", filepath.Join(t.TempDir(), "config.yml"))
}

func TestSetApplicationModeInvalidMode(t *testing.T) {
	runExitingHelper(t, "ANIME_HELPER_INVALID_MODE", "TestSetApplicationModeInvalidModeHelper")
}

func TestHandleUpdateCommandInvalidBranch(t *testing.T) {
	oldArgs := os.Args
	defer func() { os.Args = oldArgs }()
	os.Args = []string{"anime", "nightly"}
	flag.CommandLine = flag.NewFlagSet(os.Args[0], flag.ContinueOnError)
	flag.Parse()
	if err := handleUpdateCommand("branch", config.DefaultConfig(), ""); err == nil {
		t.Fatal("invalid channel accepted")
	}
}

func TestHandleUpdateCommandUnknown(t *testing.T) {
	if err := handleUpdateCommand("bogus", config.DefaultConfig(), ""); err == nil {
		t.Fatal("unknown command accepted")
	}
}

func TestHandleServiceCommandUnknownHelper(t *testing.T) {
	if os.Getenv("ANIME_HELPER_UNKNOWN_SERVICE") != "1" {
		t.Skip("only runs as a subprocess helper")
	}
	handleServiceCommand("bogus", paths.Directories{})
}

func TestHandleServiceCommandUnknown(t *testing.T) {
	runExitingHelper(t, "ANIME_HELPER_UNKNOWN_SERVICE", "TestHandleServiceCommandUnknownHelper")
}

func TestHandleMaintenanceCommandUnknownHelper(t *testing.T) {
	if os.Getenv("ANIME_HELPER_UNKNOWN_MAINTENANCE") != "1" {
		t.Skip("only runs as a subprocess helper")
	}
	handleMaintenanceCommand("bogus", "", "", "", "", "")
}

func TestHandleMaintenanceCommandUnknown(t *testing.T) {
	runExitingHelper(t, "ANIME_HELPER_UNKNOWN_MAINTENANCE", "TestHandleMaintenanceCommandUnknownHelper")
}

func TestHandleMaintenanceCommandRestoreNoArgsHelper(t *testing.T) {
	if os.Getenv("ANIME_HELPER_RESTORE_NO_ARGS") != "1" {
		t.Skip("only runs as a subprocess helper")
	}
	os.Args = []string{"anime"}
	flag.CommandLine = flag.NewFlagSet(os.Args[0], flag.ContinueOnError)
	flag.Parse()
	handleMaintenanceCommand("restore", "", "", "", "", "")
}

func TestHandleMaintenanceCommandRestoreNoArgs(t *testing.T) {
	runExitingHelper(t, "ANIME_HELPER_RESTORE_NO_ARGS", "TestHandleMaintenanceCommandRestoreNoArgsHelper")
}

func TestHandleUpdateCommandBranchSet(t *testing.T) {
	oldArgs := os.Args
	defer func() { os.Args = oldArgs }()
	os.Args = []string{"anime", "beta"}
	flag.CommandLine = flag.NewFlagSet(os.Args[0], flag.ContinueOnError)
	flag.Parse()

	cfg := config.DefaultConfig()
	configPath := filepath.Join(t.TempDir(), "server.yml")
	output := captureStdout(t, func() {
		if err := handleUpdateCommand("branch", cfg, configPath); err != nil {
			t.Errorf("set branch: %v", err)
		}
	})
	if !strings.Contains(output, "Update branch set to: beta") {
		t.Errorf("expected branch set confirmation, got %q", output)
	}
	if cfg.Server.Update.Branch != "beta" {
		t.Errorf("expected cfg.Server.Update.Branch to be beta, got %q", cfg.Server.Update.Branch)
	}
	loaded, err := config.LoadFile(configPath)
	if err != nil || loaded.Server.Update.Branch != "beta" {
		t.Fatalf("persisted branch=%v err=%v", loaded, err)
	}
}

func TestMainShellHelp(t *testing.T) {
	output := invokeBootstrapWithArgs(t, "--shell", "help")
	if !strings.Contains(output, "Shell integration for anime") {
		t.Fatalf("shell help output = %q", output)
	}
}

func invokeBootstrapWithArgs(t *testing.T, commandArgs ...string) string {
	t.Helper()
	oldArgs, oldFlags := os.Args, flag.CommandLine
	t.Cleanup(func() { os.Args, flag.CommandLine = oldArgs, oldFlags })
	tempParent := filepath.Join(os.TempDir(), "apimgr")
	if err := os.MkdirAll(tempParent, 0700); err != nil {
		t.Fatalf("create test temp parent: %v", err)
	}
	base, err := os.MkdirTemp(tempParent, "anime-")
	if err != nil {
		t.Fatalf("create test temp directory: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(base) })
	os.Args = append([]string{"anime", "--config", filepath.Join(base, "config"), "--data", filepath.Join(base, "data"), "--cache", filepath.Join(base, "cache"), "--log", filepath.Join(base, "logs"), "--backup", filepath.Join(base, "backups"), "--pid", filepath.Join(base, "run", "anime.pid"), "--port", "8080"}, commandArgs...)
	flag.CommandLine = flag.NewFlagSet(os.Args[0], flag.ContinueOnError)
	PrepareCommandLine()
	RegisterFlags()
	if err := flag.CommandLine.Parse(os.Args[1:]); err != nil {
		t.Fatalf("parse bootstrap arguments: %v", err)
	}
	return captureStdout(t, func() {
		if _, shouldRun := Bootstrap(); shouldRun {
			t.Fatal("command unexpectedly entered server runtime")
		}
	})
}

func TestMainServiceHelpCommand(t *testing.T) {
	output := invokeBootstrapWithArgs(t, "--service", "--help")
	if !strings.Contains(output, "Service commands:") {
		t.Fatalf("service help output = %q", output)
	}
}

func TestMainMaintenanceModeCommand(t *testing.T) {
	output := invokeBootstrapWithArgs(t, "--maintenance", "mode")
	if !strings.Contains(output, "Current mode: production") {
		t.Fatalf("maintenance mode output = %q", output)
	}
}

func TestMainUpdateCheckCommand(t *testing.T) {
	useEmptyUpdateFeed(t)
	output := invokeBootstrapWithArgs(t, "--update", "check")
	if !strings.Contains(output, "up to date") {
		t.Fatalf("update check output = %q", output)
	}
}

func TestMainConfigurationHelpers(t *testing.T) {
	if !shouldDaemonize(true, false, false, false) || !shouldDaemonize(false, true, false, false) || shouldDaemonize(true, true, true, false) || shouldDaemonize(true, true, false, true) {
		t.Fatal("shouldDaemonize did not respect manual, service, and container rules")
	}
	if !validPortList("0, 8080,65535") || validPortList("") || validPortList("80,bad") || validPortList("65536") {
		t.Fatal("validPortList did not enforce numeric port bounds")
	}
	if parseTaskRetryDelay("2m") != 2*time.Minute || parseTaskRetryDelay("0s") != 0 || parseTaskRetryDelay("invalid") != 0 {
		t.Fatal("parseTaskRetryDelay returned an unexpected duration")
	}
	if _, err := prepareServiceRuntime(false, paths.Directories{}, "8080", "127.0.0.1"); err != nil {
		t.Fatalf("unprivileged listener validation: %v", err)
	}
	if _, err := prepareServiceRuntime(false, paths.Directories{}, "80", "127.0.0.1"); !errors.Is(err, errPrivilegedPort) {
		t.Fatalf("privileged listener error = %v", err)
	}
	if _, err := prepareServiceRuntime(false, paths.Directories{}, "invalid", "127.0.0.1"); err == nil {
		t.Fatal("invalid listener port succeeded")
	}
	current, candidate := config.DefaultConfig(), config.DefaultConfig()
	candidate.Server.Port = "8081"
	candidate.Server.Address = "127.0.0.1"
	candidate.Server.Daemonize = true
	candidate.Server.PIDFile = false
	changes := restartRequiredChanges(current, candidate)
	if strings.Join(changes, ",") != "server.port,server.address,server.daemonize,server.pid" || restartRequiredChanges(nil, candidate) != nil {
		t.Fatalf("restart-required changes = %v", changes)
	}
	if got := securityDirectory(nil, "/data/anime"); got != "/data/anime/security" {
		t.Fatalf("default security directory = %q", got)
	}
	current.Data.SecurityDir = "{data_dir}/custom-security"
	if got := securityDirectory(current, "/data/anime"); got != "/data/anime/custom-security" {
		t.Fatalf("configured security directory = %q", got)
	}
	policies := logRotationPolicies(config.LogsConfig{Defaults: config.LogPolicyConfig{Rotate: "daily", Keep: "7"}, Access: config.LogPolicyConfig{Enabled: true}, Audit: config.LogPolicyConfig{Enabled: true}})
	if policies["access"].Rotate != "daily" || policies["access"].Keep != "7" || policies["access"].Filename != "" || policies["server"].Enabled || policies["audit"].Enabled {
		t.Fatalf("log rotation policies = %#v", policies)
	}
	t.Setenv("DOMAIN", "quotes.example.org")
	if resolveServerFQDN() != "quotes.example.org" || !isLoopbackHostname("LOCALHOST") || !isLoopbackHostname("127.0.0.1") || isLoopbackHostname("192.0.2.1") {
		t.Fatal("FQDN or loopback resolution failed")
	}
	configuredTor := filepath.Join(t.TempDir(), "tor")
	if err := os.WriteFile(configuredTor, []byte("binary"), 0600); err != nil {
		t.Fatal(err)
	}
	if !torBinaryAvailable(configuredTor) || torBinaryAvailable(filepath.Join(t.TempDir(), "missing")) || torBinaryAvailable(t.TempDir()) {
		t.Fatal("configured Tor binary detection failed")
	}
}

func TestMainMaintenanceAndPathHelpers(t *testing.T) {
	oldArgs := os.Args
	defer func() { os.Args = oldArgs }()
	if formatSchedulerTime(sql.NullInt64{}) != "-" || formatSchedulerTime(sql.NullInt64{Int64: 0, Valid: true}) != "-" || formatSchedulerTime(sql.NullInt64{Int64: 1, Valid: true}) == "-" {
		t.Fatal("scheduler timestamp formatting failed")
	}
	if nullableUnix(0) != nil || nullableUnix(42) != int64(42) {
		t.Fatal("nullable Unix timestamp conversion failed")
	}
	if !isPathAncestor("/tmp/a", "/tmp/a/b") || isPathAncestor("/tmp/a", "/tmp/ab") || isPathAncestor("/tmp/a", "/tmp/a") {
		t.Fatal("path ancestry check is incorrect")
	}
	pathsToClean := uniqueNonempty([]string{"", ".", "./logs", "logs", "data"})
	if strings.Join(pathsToClean, ",") != "logs,data" {
		t.Fatalf("unique paths = %v", pathsToClean)
	}
	base := t.TempDir()
	directory := filepath.Join(base, "backups")
	if err := os.MkdirAll(directory, 0700); err != nil {
		t.Fatal(err)
	}
	first := filepath.Join(directory, "anime_backup_old.tar.gz")
	second := filepath.Join(directory, "anime-backup-new.tar.gz.enc")
	for _, file := range []string{first, second, filepath.Join(directory, "unrelated.tar.gz")} {
		if err := os.WriteFile(file, []byte("backup"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(first, old, old); err != nil {
		t.Fatal(err)
	}
	if got, err := newestBackup(directory); err != nil || got != second {
		t.Fatalf("newest backup = %q, %v", got, err)
	}
	if _, err := newestBackup(t.TempDir()); err == nil {
		t.Fatal("missing backup archive was accepted")
	}
	if err := removeUninstallDirectory("."); err == nil {
		t.Fatal("uninstall removed an ancestor of the current working directory")
	}
	removable := filepath.Join(base, "removable")
	if err := os.Mkdir(removable, 0700); err != nil {
		t.Fatal(err)
	}
	if err := removeUninstallDirectory(removable); err != nil {
		t.Fatalf("remove temporary application directory: %v", err)
	}
	if _, err := os.Stat(removable); !os.IsNotExist(err) {
		t.Fatalf("uninstall directory remains: %v", err)
	}
	if err := removeUninstallDirectory(string(filepath.Separator)); err == nil {
		t.Fatal("filesystem root removal was accepted")
	}
	if data, ssl, invalid := extractBackupModifiers([]string{"--maintenance", "backup", "--include-data", "--include-ssl"}); !data || !ssl || invalid {
		t.Fatalf("backup modifiers = %t %t %t", data, ssl, invalid)
	}
	if data, _, invalid := extractBackupModifiers([]string{"--maintenance", "backup", "--include-data", "--include-data"}); !data || invalid {
		t.Fatal("repeated backup modifier was not handled idempotently")
	}
	if _, err := backupDiskSkipReason(directory, "", 90); err != nil {
		t.Fatalf("backup disk check: %v", err)
	}
	cfg := config.DefaultConfig()
	if limits := configuredRestoreLimits(cfg); limits.MaxArchiveSize <= 0 || limits.MaxExpandedSize <= 0 || limits.MaxFileSize <= 0 || limits.MaxFiles <= 0 || limits.MaxRatio <= 0 {
		t.Fatalf("restore limits = %#v", limits)
	}
	if err := authorizeRestore(cfg, filepath.Join(t.TempDir(), "empty-data")); err != nil {
		t.Fatalf("new SQLite install should not require restore authorization: %v", err)
	}
}

func TestMainUpdateAndSchedulerHelpers(t *testing.T) {
	if got := normalizeUpdateArgs([]string{"--update", "--debug", "--update", "check"}); strings.Join(got, " ") != "--update=yes --debug --update check" {
		t.Fatalf("normalized update arguments = %v", got)
	}
	if got := restartArguments([]string{"--update", "yes", "--debug", "--maintenance", "update", "--port", "8080", "--update=check"}); strings.Join(got, " ") != "--debug --port 8080" {
		t.Fatalf("restart arguments = %v", got)
	}
	oldEpoch := BuildEpoch
	defer func() { BuildEpoch = oldEpoch }()
	BuildEpoch = "0"
	if buildDate() != "N/A" {
		t.Fatal("empty build epoch did not return N/A")
	}
	BuildEpoch = "1767225600"
	if !strings.HasPrefix(buildDate(), "2026-01-01") {
		t.Fatalf("build date = %q", buildDate())
	}
	if got := captureStdout(t, printVersion); !strings.Contains(got, Version) || !strings.Contains(got, runtime.GOOS+"/"+runtime.GOARCH) {
		t.Fatalf("version output = %q", got)
	}
	if got := captureStdout(t, func() { printShellCommand("help", nil) }); !strings.Contains(got, "--shell init") {
		t.Fatalf("shell help = %q", got)
	}
	if got := captureStdout(t, func() { printShellCommand("init", []string{"bash"}) }); !strings.Contains(got, "source <(") {
		t.Fatalf("shell init = %q", got)
	}
	if err := applySchedulerSettings(nil, config.SchedulerConfig{}); err == nil {
		t.Fatal("nil scheduler was accepted")
	}
	instance := scheduler.New()
	instance.AddTask("test", time.Minute, func() error { return nil })
	instance.AddTask("health_probe", 30*time.Second, func() error { return nil })
	disabled := false
	settings := config.SchedulerConfig{Timezone: "UTC", CatchUpWindow: "2h", Tasks: map[string]config.SchedulerTaskConfig{
		"test":         {Schedule: "@every 2m", Enabled: &disabled, RetryOnFail: true, RetryDelay: "3s"},
		"health_probe": {Schedule: "@every 5m", Enabled: &disabled},
	}}
	if err := applySchedulerSettings(instance, settings); err != nil {
		t.Fatal(err)
	}
	tasks := instance.GetTasks()
	if len(tasks) != 2 {
		t.Fatalf("applied scheduler task count = %#v", tasks)
	}
	for _, task := range tasks {
		if task.Name == "test" && (task.Enabled || task.Schedule != "@every 2m") {
			t.Fatalf("applied test scheduler task = %#v", task)
		}
		if task.Name == "health_probe" && (!task.Enabled || task.Schedule != "@every 30s") {
			t.Fatalf("health probe was disabled or rescheduled: %#v", task)
		}
	}
	if restartRequiredChanges(config.DefaultConfig(), nil) != nil {
		t.Fatal("nil candidate should not require restart")
	}
}

func TestMainRuntimeLoggerAndNotificationHelpers(t *testing.T) {
	if err := logrotate.Rotate(t.TempDir(), logRotationPolicies(config.LogsConfig{}), time.Now()); err != nil {
		t.Fatalf("empty log rotation: %v", err)
	}
	notifyBackupComplete(nil, filepath.Join(t.TempDir(), "missing-backup.tar.gz"), true)
}

func TestHandleSchedulerCommandLifecycle(t *testing.T) {
	root := t.TempDir()
	configDir := filepath.Join(root, "config")
	databaseDir := filepath.Join(root, "data", "db")
	if err := os.MkdirAll(configDir, 0700); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(configDir, "server.yml")
	cfg := config.DefaultConfig()
	if err := config.Save(configPath, cfg); err != nil {
		t.Fatal(err)
	}
	db, err := database.Open(cfg.Server.Database, databaseDir)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.SQL.Exec(`INSERT INTO scheduler_tasks (id, name, enabled, schedule, next_run) VALUES ('healthcheck_self', 'Health check', 1, '@every 5m', 0)`)
	if err != nil {
		_ = db.SQL.Close()
		t.Fatal(err)
	}
	_, err = db.SQL.Exec(`INSERT INTO scheduler_history (task_id, started_at, finished_at, status, error, duration_ms) VALUES ('healthcheck_self', 1760000000, 1760000001, 'success', '', 12)`)
	if err != nil {
		_ = db.SQL.Close()
		t.Fatal(err)
	}
	if err := db.SQL.Close(); err != nil {
		t.Fatal(err)
	}
	if output := captureStdout(t, func() { handleSchedulerCommand([]string{"list"}, configPath, databaseDir) }); !strings.Contains(output, "healthcheck_self") {
		t.Fatalf("scheduler list output = %q", output)
	}
	if output := captureStdout(t, func() { handleSchedulerCommand([]string{"show", "healthcheck_self"}, configPath, databaseDir) }); !strings.Contains(output, "Task: Health check") {
		t.Fatalf("scheduler show output = %q", output)
	}
	if output := captureStdout(t, func() { handleSchedulerCommand([]string{"history", "healthcheck_self"}, configPath, databaseDir) }); !strings.Contains(output, "success") {
		t.Fatalf("scheduler history output = %q", output)
	}
	if output := captureStdout(t, func() { handleSchedulerCommand([]string{"disable", "healthcheck_self"}, configPath, databaseDir) }); !strings.Contains(output, " disable") {
		t.Fatalf("scheduler disable output = %q", output)
	}
	if output := captureStdout(t, func() { handleSchedulerCommand([]string{"enable", "healthcheck_self"}, configPath, databaseDir) }); !strings.Contains(output, " enable") {
		t.Fatalf("scheduler enable output = %q", output)
	}
	if output := captureStdout(t, func() { handleSchedulerCommand([]string{"run", "healthcheck_self"}, configPath, databaseDir) }); !strings.Contains(output, "queued for immediate execution") {
		t.Fatalf("scheduler run output = %q", output)
	}
}

func TestSecurityMaintenanceWorkflows(t *testing.T) {
	root := t.TempDir()
	configDir := filepath.Join(root, "config")
	dataDir := filepath.Join(root, "data")
	if err := os.MkdirAll(configDir, 0700); err != nil {
		t.Fatal(err)
	}
	cfg := config.DefaultConfig()
	cfg.ConfigDir = configDir
	cfg.DataDir = dataDir
	cfg.Server.Contact.Security.Email = "security@example.test"
	configPath := filepath.Join(configDir, "server.yml")
	if err := config.Save(configPath, cfg); err != nil {
		t.Fatal(err)
	}
	if err := handlePGPMaintenance([]string{"generate"}, cfg, dataDir); err != nil {
		t.Fatalf("generate security key: %v", err)
	}
	for _, expected := range []struct {
		name string
		mode os.FileMode
	}{{"pgp.pub.asc", 0644}, {"pgp.priv.asc.enc", 0600}} {
		if info, err := os.Stat(filepath.Join(configDir, "security", expected.name)); err != nil || info.Mode().Perm() != expected.mode {
			t.Errorf("generated key file %s mode: info=%v err=%v", expected.name, info, err)
		}
	}
	publicExport := filepath.Join(root, "public.asc")
	if err := handlePGPMaintenance([]string{"export", "public", publicExport}, cfg, dataDir); err != nil {
		t.Fatalf("export public security key: %v", err)
	}
	if info, err := os.Stat(publicExport); err != nil || info.Mode().Perm() != 0644 {
		t.Fatalf("public key export mode: info=%v err=%v", info, err)
	}
	if err := handleSecurityMaintenance([]string{"list"}, cfg, dataDir); err != nil {
		t.Fatalf("list security reports: %v", err)
	}
	if err := handleSecurityMaintenance(nil, cfg, dataDir); err == nil {
		t.Fatal("empty security maintenance command succeeded")
	}
}

func TestBackupAuditAndDiskHelpers(t *testing.T) {
	dataDir := filepath.Join(t.TempDir(), "data")
	db, err := database.Open(config.DefaultConfig().Server.Database, filepath.Join(dataDir, "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.SQL.Close() }()
	archive := filepath.Join(t.TempDir(), "backup.tar.gz")
	if err := os.WriteFile(archive, []byte("verified archive"), 0600); err != nil {
		t.Fatal(err)
	}
	manifest := backup.Manifest{Version: "1.0.0", Type: "full", Checksum: "sha256:fixture", Contents: []string{"config/server.yml"}}
	if err := recordBackupHistory(db.SQL, archive, manifest, "manual"); err != nil {
		t.Fatalf("record backup history: %v", err)
	}
	if err := recordBackupSkipped(db.SQL, "fixture: low disk"); err != nil {
		t.Fatalf("record skipped backup: %v", err)
	}
	if err := checkDiskSpace(context.Background(), db.SQL, nil, []string{t.TempDir(), "", t.TempDir()}, config.DiskLowConfig{ThresholdPercent: 100, Repeat: "1h"}); err != nil {
		t.Fatalf("check available disk space: %v", err)
	}
	if err := checkDiskSpace(context.Background(), nil, nil, nil, config.DiskLowConfig{}); err == nil {
		t.Fatal("disk check without a database succeeded")
	}
	if reason, err := backupDiskSkipReason(t.TempDir(), "", 100); err != nil || reason != "" {
		t.Fatalf("backup disk check = %q, %v", reason, err)
	}
	if err := maintenanceRestore(filepath.Join(t.TempDir(), "missing.tar.gz"), t.TempDir(), t.TempDir(), ""); err == nil {
		t.Fatal("restore accepted a missing archive")
	}
	if err := authorizeRestore(config.DefaultConfig(), filepath.Join(t.TempDir(), "empty-data")); err != nil {
		t.Fatalf("first-run restore authorization: %v", err)
	}
}

func TestBackupDiskThresholdIsStrictAndDeterministic(t *testing.T) {
	for _, test := range []struct {
		name        string
		usedPercent float64
		wantReason  string
	}{
		{name: "at threshold", usedPercent: 90},
		{name: "above threshold", usedPercent: 90.2, wantReason: "volume usage 90.2% exceeds 90%"},
	} {
		t.Run(test.name, func(t *testing.T) {
			reason, err := backupDiskSkipReasonWithUsage(t.TempDir(), "", 90, &disk.UsageStat{UsedPercent: test.usedPercent})
			if err != nil || reason != test.wantReason {
				t.Fatalf("disk skip reason = %q, %v; want %q", reason, err, test.wantReason)
			}
		})
	}
}

func useEmptyUpdateFeed(t *testing.T) {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNotFound) }))
	previous := updaterClientFactory
	updaterClientFactory = func() *updater.Client {
		return &updater.Client{APIBase: server.URL + "/repos/apimgr/anime", HTTP: server.Client(), AllowHTTP: true}
	}
	t.Cleanup(func() { updaterClientFactory = previous; server.Close() })
}
