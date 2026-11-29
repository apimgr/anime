package runtime

import (
	"context"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/apimgr/anime/src/config"
	"github.com/apimgr/anime/src/paths"
)

type runtimeTestSignal string

func (signal runtimeTestSignal) String() string { return string(signal) }
func (runtimeTestSignal) Signal()               {}

func TestRuntimePublicAndEarlyErrorPaths(t *testing.T) {
	if err := Run(context.Background(), nil); err == nil {
		t.Fatal("Run accepted a nil configuration")
	}
	if IsRestartRequired(nil) || !IsRestartRequired(errRuntimeRestart) {
		t.Fatal("restart error classification is incorrect")
	}
	previous := processRunOptions
	processRunOptions = runOptions{}
	t.Cleanup(func() { processRunOptions = previous })
	cfg := config.DefaultConfig()
	cfg.Server.Port = ""
	if err := Run(context.Background(), cfg); err == nil || !strings.Contains(err.Error(), "port is required") {
		t.Fatalf("missing port error = %v", err)
	}
}

func TestRuntimeLogAndSignalHelpers(t *testing.T) {
	dir := t.TempDir()
	if file, format, err := openAccessLog(dir, config.LogPolicyConfig{}, " JSON "); err != nil || file != nil || format != "json" {
		t.Fatalf("disabled access log = %v, %q, %v", file, format, err)
	}
	file, format, err := openAccessLog(dir, config.LogPolicyConfig{Enabled: true}, "")
	if err != nil || file == nil || format != "apache" {
		t.Fatalf("enabled access log = %v, %q, %v", file, format, err)
	}
	_ = file.Close()
	if info, err := os.Stat(filepath.Join(dir, "access.log")); err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("access log mode = %v, %v", info, err)
	}
	previous, err := os.CreateTemp(dir, "previous-log-")
	if err != nil {
		t.Fatal(err)
	}
	current := previous
	if err := reopenSchedulerLog(&current, dir, &schedulerLogMu); err != nil {
		t.Fatal(err)
	}
	if current == previous {
		t.Fatal("scheduler log was not reopened")
	}
	if _, err := previous.WriteString("closed"); err == nil {
		t.Fatal("previous scheduler log remained open")
	}
	_ = current.Close()
	if got, format := configuredLogs(&config.Config{Server: config.ServerSettings{Logs: config.LogsConfig{Level: "warn"}}}), "warn"; got.Level != format {
		t.Fatalf("configured log level = %q", got.Level)
	}
	if number, ok := runtimeSignalNumber(syscall.SIGTERM); !ok || number != int(syscall.SIGTERM) {
		t.Fatalf("SIGTERM number = %d, %t", number, ok)
	}
	if number, ok := runtimeSignalNumber(runtimeTestSignal("test")); ok || number != 0 {
		t.Fatalf("non-signal number = %d, %t", number, ok)
	}
	dumpRuntimeStatus(nil, nil)
}

func TestRuntimeServiceHelpers(t *testing.T) {
	for _, test := range []struct {
		input string
		want  bool
	}{
		{"yes\n", true}, {"Y\n", true}, {"no\n", false}, {"\n", false}, {"", false},
	} {
		read, write, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(write, test.input); err != nil {
			t.Fatal(err)
		}
		_ = write.Close()
		oldStdin := os.Stdin
		os.Stdin = read
		got := confirmServiceUninstall()
		os.Stdin = oldStdin
		_ = read.Close()
		if got != test.want {
			t.Errorf("confirmServiceUninstall(%q) = %t", test.input, got)
		}
	}
	if got := uniqueNonempty([]string{"", ".", "a/../b", "b", "c"}); strings.Join(got, ",") != "b,c" {
		t.Fatalf("unique paths = %#v", got)
	}
	if !isPathAncestor("/tmp/project", "/tmp/project/data") || isPathAncestor("/tmp/project", "/tmp/project") || isPathAncestor("/tmp/project", "/tmp/project-other") {
		t.Fatal("path ancestry checks are incorrect")
	}
	if err := removeUninstallDirectory("/"); err == nil {
		t.Fatal("filesystem root removal was accepted")
	}
	workingDirectory, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := removeUninstallDirectory(filepath.Dir(workingDirectory)); err == nil {
		t.Fatal("current directory ancestor removal was accepted")
	}
	removable := filepath.Join(t.TempDir(), "application-data")
	if err := os.Mkdir(removable, 0700); err != nil {
		t.Fatal(err)
	}
	if err := removeUninstallDirectory(removable); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(removable); !os.IsNotExist(err) {
		t.Fatalf("uninstall directory remains: %v", err)
	}
	reportServiceResult(nil)
	runCommand("true")
	runCommand("false")
}

func TestEnsureRuntimeListenersClosesPartialSetup(t *testing.T) {
	occupied, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = occupied.Close() }()
	first, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = first.Close() }()
	firstPort := strconv.Itoa(first.Addr().(*net.TCPAddr).Port)
	occupiedPort := strconv.Itoa(occupied.Addr().(*net.TCPAddr).Port)
	if _, err := ensureRuntimeListeners(map[string]net.Listener{firstPort: first}, firstPort+","+occupiedPort, "127.0.0.1"); err == nil {
		t.Fatal("occupied listener port was accepted")
	}
	if err := first.Close(); err == nil {
		t.Fatal("listener created before a bind failure was left open")
	}
}

func TestRuntimeEnvironmentHelpers(t *testing.T) {
	t.Setenv("DOMAIN", " anime.example.test ")
	if got := resolveServerFQDN(); got != "anime.example.test" {
		t.Fatalf("configured domain = %q", got)
	}
	t.Setenv("DOMAIN", " ")
	t.Setenv("HOSTNAME", "localhost")
	if got := resolveServerFQDN(); got == "" {
		t.Fatal("hostname fallback returned an empty value")
	}

	for _, key := range []string{"INVOCATION_ID", "RC_SVCNAME", "SVDIR", "S6_LOGGING"} {
		t.Setenv(key, "1")
		if !managedServiceContext() {
			t.Errorf("managed service environment %s was ignored", key)
		}
		t.Setenv(key, "")
	}
	if shouldDaemonize(true, false, true, false) || shouldDaemonize(true, false, false, true) {
		t.Fatal("daemonization was enabled for an explicit service or container")
	}
	if !shouldDaemonize(true, false, false, false) {
		t.Fatal("daemonization flag was ignored outside a service")
	}

	file := filepath.Join(t.TempDir(), "tor")
	if err := os.WriteFile(file, []byte("tor"), 0600); err != nil {
		t.Fatal(err)
	}
	if !torBinaryAvailable(file) || torBinaryAvailable(filepath.Dir(file)) || torBinaryAvailable(file+"-missing") {
		t.Fatal("configured Tor binary path validation failed")
	}
}

func TestPrepareServiceRuntimeValidatesUnprivilegedPorts(t *testing.T) {
	dirs := paths.Directories{}
	if listeners, err := prepareServiceRuntime(false, dirs, "8080, 0", "127.0.0.1"); err != nil || len(listeners) != 0 {
		t.Fatalf("unprivileged listener preparation = %#v, %v", listeners, err)
	}
	for _, port := range []string{"bad", "65536", "80"} {
		if _, err := prepareServiceRuntime(false, dirs, port, "127.0.0.1"); err == nil {
			t.Errorf("invalid or privileged port %q was accepted", port)
		}
	}
}
