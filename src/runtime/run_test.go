package runtime

import (
	"context"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/apimgr/anime/src/config"
	"github.com/apimgr/anime/src/instance"
	"github.com/apimgr/anime/src/paths"
)

func TestCloseAccessLogIsIdempotent(t *testing.T) {
	file, err := os.CreateTemp(t.TempDir(), "access.log")
	if err != nil {
		t.Fatalf("create access log: %v", err)
	}
	var mu sync.Mutex

	if err := closeAccessLog(&file, &mu); err != nil {
		t.Fatalf("close access log: %v", err)
	}
	if err := closeAccessLog(&file, &mu); err != nil {
		t.Fatalf("close access log twice: %v", err)
	}
	if file != nil {
		t.Fatal("closed access log handle was not cleared")
	}
}

func TestRunStartsServesAndStopsWithContext(t *testing.T) {
	root := t.TempDir()
	directories := paths.Directories{
		Config: filepath.Join(root, "config"),
		Data:   filepath.Join(root, "data"),
		Cache:  filepath.Join(root, "cache"),
		Logs:   filepath.Join(root, "logs"),
		Backup: filepath.Join(root, "backup"),
		DB:     filepath.Join(root, "data", "db"),
	}
	for _, directory := range []string{directories.Config, directories.Data, directories.Cache, directories.Logs, directories.Backup, directories.DB} {
		if err := os.MkdirAll(directory, 0700); err != nil {
			t.Fatalf("create runtime test directory: %v", err)
		}
	}
	cfg := config.DefaultConfig()
	cfg.ConfigDir, cfg.DataDir = directories.Config, directories.Data
	cfg.Server.Port, cfg.Server.Address = "0", "127.0.0.1"
	cfg.Tor.Binary = filepath.Join(root, "missing-tor")
	cfg.I2P.Enabled = false
	cfg.Server.Security.Blocklists.Enabled = false
	disabled := false
	for _, task := range []string{"blocklist_update", "cve_update", "geoip_update"} {
		settings := cfg.Server.Scheduler.Tasks[task]
		settings.Enabled = &disabled
		cfg.Server.Scheduler.Tasks[task] = settings
	}
	configPath := filepath.Join(directories.Config, "server.yml")
	if err := config.Save(configPath, cfg); err != nil {
		t.Fatalf("write runtime test config: %v", err)
	}
	previousOptions, previousNotifier := processRunOptions, runtimeReadyNotifier
	pidFile := filepath.Join(directories.Data, "anime.pid")
	if err := instance.WritePIDFile(pidFile, os.Getpid()); err != nil {
		t.Fatalf("write runtime PID file: %v", err)
	}
	processRunOptions = runOptions{
		directories:   directories,
		configPath:    configPath,
		databaseDir:   directories.DB,
		serverPort:    "0",
		serverAddress: "127.0.0.1",
		pidFile:       pidFile,
	}
	ready := make(chan net.Addr, 1)
	runtimeReadyNotifier = func(address net.Addr) { ready <- address }
	t.Cleanup(func() {
		processRunOptions, runtimeReadyNotifier = previousOptions, previousNotifier
	})

	ctx, cancel := context.WithCancel(context.Background())
	runResult := make(chan error, 1)
	go func() { runResult <- run(ctx, cfg) }()
	var address net.Addr
	select {
	case address = <-ready:
	case err := <-runResult:
		cancel()
		t.Fatalf("runtime exited before readiness: %v", err)
	case <-time.After(20 * time.Second):
		cancel()
		t.Fatal("runtime did not signal readiness")
	}
	response, err := http.Get("http://" + address.String() + "/server/healthz")
	if err != nil {
		cancel()
		t.Fatalf("request ready runtime: %v", err)
	}
	_ = response.Body.Close()
	if response.StatusCode != http.StatusOK {
		cancel()
		t.Fatalf("health page status = %d", response.StatusCode)
	}
	cancel()
	select {
	case err := <-runResult:
		if err != nil {
			t.Fatalf("runtime returned after cancellation: %v", err)
		}
		if _, err := os.Stat(pidFile); !os.IsNotExist(err) {
			t.Fatalf("runtime PID file remains after shutdown: %v", err)
		}
	case <-time.After(35 * time.Second):
		t.Fatal("runtime did not stop after context cancellation")
	}
}

func TestFirstRuntimeListenerPrefersSecondDualPortTLSListener(t *testing.T) {
	first, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = first.Close() }()
	second, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = second.Close() }()
	ports := first.Addr().(*net.TCPAddr).Port
	tlsPort := second.Addr().(*net.TCPAddr).Port
	listeners := map[string]net.Listener{
		strconv.Itoa(ports):   first,
		strconv.Itoa(tlsPort): second,
	}
	if got := firstRuntimeListener(listeners, strconv.Itoa(ports)+","+strconv.Itoa(tlsPort), true); got != second {
		t.Fatal("firstRuntimeListener did not select the configured dual-port TLS listener")
	}
}

func TestRequiresLoopbackControlListener(t *testing.T) {
	for _, test := range []struct {
		address string
		want    bool
	}{
		{address: "0.0.0.0", want: false},
		{address: "::", want: false},
		{address: "127.0.0.1", want: false},
		{address: "[::1]", want: false},
		{address: "192.0.2.10", want: true},
		{address: "control.example.test", want: true},
	} {
		if got := requiresLoopbackControlListener(test.address); got != test.want {
			t.Errorf("requiresLoopbackControlListener(%q) = %t, want %t", test.address, got, test.want)
		}
	}
}

func TestWaitForServerReadyReturnsServerFailure(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen for readiness failure test: %v", err)
	}
	defer func() { _ = listener.Close() }()
	serverErr := make(chan error, 1)
	serverErr <- os.ErrClosed
	if err := waitForServerReady(ctx, listener, config.DefaultConfig(), serverErr); err == nil {
		t.Fatal("waitForServerReady returned nil after server failure")
	}
}

func TestWaitForServerReadyHonorsCanceledContext(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen for readiness cancellation test: %v", err)
	}
	defer func() { _ = listener.Close() }()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := waitForServerReady(ctx, listener, config.DefaultConfig(), make(chan error)); err == nil {
		t.Fatal("waitForServerReady returned nil for canceled context")
	}
}
