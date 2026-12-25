package tor

import (
	"bytes"
	"context"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pires/go-proxyproto"
)

func TestDefaultConfigValid(t *testing.T) {
	if err := DefaultConfig().Validate(); err != nil {
		t.Fatalf("documented defaults invalid: %v", err)
	}
}

func TestConfigRejectsOutOfRange(t *testing.T) {
	cfg := DefaultConfig()
	cfg.MaxCircuits = 129
	if err := cfg.Validate(); err == nil {
		t.Fatal("expected max_circuits validation error")
	}
}

func TestTorrcUsesDedicatedBackendAndNoDefaultPorts(t *testing.T) {
	cfg := DefaultConfig()
	text := generateTorrc(cfg, "/data/app/tor", "/data/app/tor/site", "/data/log/app", 64123)
	for _, want := range []string{"ControlPort 127.0.0.1:auto", "SocksPort 0", "HiddenServicePort 80 127.0.0.1:64123", "HiddenServiceExportCircuitID haproxy", "__OwningControllerProcess"} {
		if !strings.Contains(text, want) {
			t.Errorf("torrc lacks %q", want)
		}
	}
	if strings.Contains(text, "9050") || strings.Contains(text, "9051") || strings.Contains(text, "ADD_ONION") {
		t.Fatal("torrc uses a forbidden default port or ADD_ONION")
	}
}

func TestWaitControlPortRequiresCompleteLoopbackLine(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "control_port")
	if err := os.WriteFile(path, []byte("PORT=127.0.0.1:123"), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if addr, err := waitControl(ctx, nil, make(chan struct{}), path, 0); err == nil || addr != "" {
		t.Fatalf("partial line accepted: %q, %v", addr, err)
	}
	if err := os.WriteFile(path, []byte("PORT=0.0.0.0:123\n"), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel = context.WithCancel(context.Background())
	cancel()
	if addr, err := waitControl(ctx, nil, make(chan struct{}), path, 0); err == nil || addr != "" {
		t.Fatalf("non-loopback line accepted: %q, %v", addr, err)
	}
}

func TestOnionAddressValidation(t *testing.T) {
	if !validOnion("abcdefghijklmnopqrstuvwxyz234567abcdefghijklmnopqrstuvwx.onion") {
		t.Fatal("valid v3 address rejected")
	}
	for _, bad := range []string{"example.onion", "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567abcdefghijklmnopqrstuvwx.onion", "abcdefghijklmnopqrstuvwxyz234567abcdefghijklmnopqrstuvwx.i2p"} {
		if validOnion(bad) {
			t.Errorf("invalid onion accepted: %s", bad)
		}
	}
}

func TestProxyBackendBindsLoopbackAndRequiresProxyHeader(t *testing.T) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	pl := &proxyproto.Listener{Listener: ln, ReadHeaderTimeout: time.Second, ConnPolicy: func(proxyproto.ConnPolicyOptions) (proxyproto.Policy, error) { return proxyproto.REQUIRE, nil }}
	defer func() { _ = pl.Close() }()
	if host, _, err := net.SplitHostPort(pl.Addr().String()); err != nil || host != "127.0.0.1" {
		t.Fatalf("backend is not loopback-bound: %s", pl.Addr())
	}
	client, err := net.Dial("tcp", pl.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Close() }()
	server, err := pl.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = server.Close() }()
	_, err = server.Read(make([]byte, 1))
	if err == nil {
		t.Fatal("backend accepted a connection without the required PROXY header")
	}
}

func TestTorConfigAndPureHelpers(t *testing.T) {
	base := DefaultConfig()
	for _, invalid := range []Config{
		func() Config { c := base; c.StartupTimeout = 9; return c }(),
		func() Config { c := base; c.CircuitTimeout = 301; return c }(),
		func() Config { c := base; c.BootstrapTimeout = 601; return c }(),
		func() Config { c := base; c.MaxStreamsPerCircuit = 9; return c }(),
		func() Config { c := base; c.NumIntroPoints = 2; return c }(),
		func() Config { c := base; c.VirtualPort = 65536; return c }(),
		func() Config { c := base; c.BandwidthRate = "fast"; return c }(),
	} {
		if err := invalid.Validate(); err == nil {
			t.Errorf("invalid Tor config accepted: %#v", invalid)
		}
	}
	var tail processTail
	_, _ = tail.Write([]byte(" first "))
	if tail.String() != "first" || withTail(errors.New("start failed"), &tail).Error() != "start failed; Tor stderr: first" {
		t.Fatal("Tor process tail formatting failed")
	}
	if got := bootstrapProgress("TAG=done PROGRESS=92 TAG=ok"); got != 92 {
		t.Fatalf("bootstrap progress = %d", got)
	}
	for _, input := range []string{"PROGRESS=101", "PROGRESS=x", "PROGRESS"} {
		if bootstrapProgress(input) != 0 {
			t.Errorf("invalid progress %q was accepted", input)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := waitHostname(ctx, filepath.Join(t.TempDir(), "hostname")); err == nil {
		t.Fatal("hostname wait ignored cancellation")
	}
	validHost := strings.Repeat("a", 56) + ".onion\n"
	hostPath := filepath.Join(t.TempDir(), "hostname")
	if err := os.WriteFile(hostPath, []byte(validHost), 0600); err != nil {
		t.Fatal(err)
	}
	if hostname, err := waitHostname(context.Background(), hostPath); err != nil || hostname != strings.TrimSpace(validHost) {
		t.Fatalf("waitHostname() = %q, %v", hostname, err)
	}
	var large processTail
	_, _ = large.Write(bytes.Repeat([]byte("x"), 9000))
	if len(large.String()) != 8192 {
		t.Fatalf("process tail retained %d bytes", len(large.String()))
	}
	path := filepath.Join(t.TempDir(), "tor")
	if err := os.WriteFile(path, []byte("binary"), 0700); err != nil {
		t.Fatal(err)
	}
	if resolved, err := resolveBinary(path); err != nil || resolved != path {
		t.Fatalf("resolve configured binary = %q, %v", resolved, err)
	}
	missingBinary := filepath.Join(t.TempDir(), "missing")
	if _, err := resolveBinary(missingBinary); err == nil {
		t.Fatal("missing configured Tor binary succeeded")
	} else if !errors.Is(err, ErrTorBinaryUnavailable) {
		t.Fatalf("missing configured Tor binary error = %v, want ErrTorBinaryUnavailable", err)
	}
	if err := resolveError(missingBinary); !errors.Is(err, ErrTorBinaryUnavailable) {
		t.Fatal("missing configured Tor binary produced no error")
	}
	if err := withTail(nil, nil); err != nil {
		t.Fatalf("empty process tail changed nil error: %v", err)
	}
	validControl := filepath.Join(t.TempDir(), "control-port")
	if err := os.WriteFile(validControl, []byte("PORT=127.0.0.1:65535\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if address, err := waitControl(context.Background(), &exec.Cmd{}, make(chan struct{}), validControl, time.Second); err != nil || address != "127.0.0.1:65535" {
		t.Fatalf("waitControl() = %q, %v", address, err)
	}
}

func TestTorFilesAndManagerShutdown(t *testing.T) {
	config := DefaultConfig()
	config.SafeLogging = false
	config.UseNetwork = true
	config.MaxMonthlyBandwidth = "unlimited"
	config.CloseCircuitOnStreamLimit = false
	torrc := generateTorrc(config, "/data/tor", "/data/tor/site", "/logs", 64123)
	for _, expected := range []string{"SocksPort 127.0.0.1:auto", "SafeLogging 0", "HiddenServiceMaxStreamsCloseCircuit 0", "BandwidthRate 1 MB"} {
		if !strings.Contains(torrc, expected) {
			t.Errorf("generated torrc is missing %q", expected)
		}
	}
	private := filepath.Join(t.TempDir(), "private")
	if err := writePrivate(private, []byte("secret")); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(private); err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("private file permissions = %v, %v", info, err)
	}
	if err := privateMode(private, 0600); err != nil {
		t.Fatal(err)
	}
	listener, err := listenBackend()
	if err != nil {
		t.Fatal(err)
	}
	if host, _, err := net.SplitHostPort(listener.Addr().String()); err != nil || host != "127.0.0.1" {
		t.Fatalf("Tor backend is not loopback-bound: %s", listener.Addr())
	}
	_ = listener.Close()
	ctx, cancel := context.WithCancel(context.Background())
	manager := NewManager(ctx, DefaultConfig(), Paths{})
	cancel()
	if err := manager.Close(); err != nil {
		t.Fatal(err)
	}
	if err := manager.Close(); err != nil {
		t.Fatalf("second close should be idempotent: %v", err)
	}
	if manager.Status().State != "disabled" {
		t.Fatalf("closed Tor state = %s", manager.Status().State)
	}
	if err := stop(nil, nil, nil); err != nil {
		t.Fatalf("stop without a process: %v", err)
	}
}

func TestManagerStartupAndPublicLifecycle(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	config := DefaultConfig()
	config.Binary = filepath.Join(t.TempDir(), "missing-tor")
	manager := NewManager(ctx, config, Paths{Config: t.TempDir(), Data: t.TempDir(), Logs: t.TempDir()})
	if err := manager.Start(); err != nil {
		t.Fatal(err)
	}
	if err := manager.Start(); err != nil {
		t.Fatalf("repeated start was not idempotent: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for manager.Status().State != "disabled" && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if status := manager.Status(); status.State != "disabled" || status.Enabled {
		t.Fatalf("missing Tor process state = %#v", status)
	}
	if manager.OnionAddress() != "" || manager.Backend() != nil {
		t.Fatal("unavailable Tor manager exposed an onion address or backend")
	}
	if manager.BackendChanges() == nil {
		t.Fatal("backend change channel is nil")
	}
	if manager.HTTPClient(true).Timeout != 30*time.Second || manager.HTTPClient(false).Timeout != 30*time.Second {
		t.Fatal("Tor client was enabled without a running Tor process")
	}
	if err := manager.UpdateConfig(Config{}); err == nil {
		t.Fatal("invalid Tor config was accepted")
	}
	updateContext, stopUpdate := context.WithCancel(context.Background())
	stopUpdate()
	if err := manager.UpdateConfigContext(updateContext, DefaultConfig()); err != context.Canceled {
		t.Fatalf("canceled Tor update error = %v, want context.Canceled", err)
	}
	cancel()
	if err := manager.Close(); err != nil {
		t.Fatal(err)
	}
	if err := manager.Start(); err == nil {
		t.Fatal("closed Tor manager restarted")
	}
	if err := manager.UpdateConfig(DefaultConfig()); err == nil {
		t.Fatal("closed Tor manager accepted config")
	}
	if err := manager.Restart(); err == nil {
		t.Fatal("closed Tor manager restarted with current config")
	}
	if _, err := manager.RegenerateAddress(); err == nil {
		t.Fatal("closed Tor manager regenerated its address")
	}
}

func TestManagerConfigChangesWithoutTorBinary(t *testing.T) {
	config := DefaultConfig()
	config.Binary = filepath.Join(t.TempDir(), "missing-tor")
	manager := NewManager(context.Background(), config, Paths{Config: t.TempDir(), Data: t.TempDir(), Logs: t.TempDir()})
	if err := manager.UpdateConfig(config); err == nil {
		t.Fatal("config update succeeded without a Tor binary")
	}
	if err := manager.Restart(); err == nil {
		t.Fatal("restart succeeded without a Tor binary")
	}
	if _, err := manager.RegenerateAddress(); err == nil {
		t.Fatal("address regeneration succeeded without a Tor binary")
	}
	if err := manager.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestPublishBackendKeepsOnlyLatestListener(t *testing.T) {
	manager := NewManager(context.Background(), DefaultConfig(), Paths{})
	first, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	second, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		_ = first.Close()
		t.Fatal(err)
	}
	defer func() { _ = first.Close() }()
	defer func() { _ = second.Close() }()
	manager.publishBackend(first)
	manager.publishBackend(second)
	select {
	case got := <-manager.BackendChanges():
		if got != second {
			t.Fatalf("published listener = %v, want latest %v", got, second)
		}
	default:
		t.Fatal("backend change was not published")
	}
}

func TestVanitySearchWritesTorCompatibleCandidate(t *testing.T) {
	dir := t.TempDir()
	manager := NewManager(context.Background(), DefaultConfig(), Paths{Data: dir})
	if err := manager.StartVanity("a", 1); err != nil {
		t.Fatalf("StartVanity() error = %v", err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		status := manager.Status().Vanity
		if len(status.Candidates) == 1 {
			candidateDir := filepath.Join(dir, "tor", "vanity", status.Candidates[0])
			for _, name := range []string{"hs_ed25519_secret_key", "hs_ed25519_public_key", "hostname"} {
				info, err := os.Stat(filepath.Join(candidateDir, name))
				if err != nil || info.Mode().Perm() != 0600 {
					t.Fatalf("candidate file %s mode/error = %v, %v", name, info, err)
				}
			}
			if status.State != "found" || !strings.HasPrefix(strings.TrimSuffix(status.Candidates[0], ".onion"), "a") {
				t.Fatalf("unexpected vanity status: %+v", status)
			}
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("vanity search did not produce a candidate before timeout")
}
