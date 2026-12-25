// Package tor manages the application's dedicated Tor hidden service.
package tor

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/textproto"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/cretz/bine/control"
	"github.com/pires/go-proxyproto"
	"golang.org/x/net/proxy"
)

// Config contains the settings accepted under tor.
type Config struct {
	Enabled                   bool   `yaml:"enabled" json:"enabled"`
	Binary                    string `yaml:"binary" json:"binary"`
	Expose                    bool   `yaml:"expose" json:"expose"`
	UseNetwork                bool   `yaml:"use_network" json:"use_network"`
	MaxCircuits               int    `yaml:"max_circuits" json:"max_circuits"`
	StartupTimeout            int    `yaml:"startup_timeout" json:"startup_timeout"`
	CircuitTimeout            int    `yaml:"circuit_timeout" json:"circuit_timeout"`
	BootstrapTimeout          int    `yaml:"bootstrap_timeout" json:"bootstrap_timeout"`
	SafeLogging               bool   `yaml:"safe_logging" json:"safe_logging"`
	MaxStreamsPerCircuit      int    `yaml:"max_streams_per_circuit" json:"max_streams_per_circuit"`
	CloseCircuitOnStreamLimit bool   `yaml:"close_circuit_on_stream_limit" json:"close_circuit_on_stream_limit"`
	BandwidthRate             string `yaml:"bandwidth_rate" json:"bandwidth_rate"`
	BandwidthBurst            string `yaml:"bandwidth_burst" json:"bandwidth_burst"`
	MaxMonthlyBandwidth       string `yaml:"max_monthly_bandwidth" json:"max_monthly_bandwidth"`
	NumIntroPoints            int    `yaml:"num_intro_points" json:"num_intro_points"`
	VirtualPort               int    `yaml:"virtual_port" json:"virtual_port"`
}

// Paths are the app-owned locations used by the Tor process.
type Paths struct{ Config, Data, Logs string }

// Status is the normalized overlay state consumed by health reporting.
type Status struct {
	Enabled            bool
	Running            bool
	State              string
	Hostname           string
	BootstrapPercent   int
	PID                int
	Version            string
	CircuitEstablished bool
	Vanity             VanityStatus `json:"vanity"`
}

var ErrTorBinaryUnavailable = errors.New("tor binary not found; hidden service disabled")

// DefaultConfig returns the documented Tor defaults.
func DefaultConfig() Config {
	return Config{Enabled: true, MaxCircuits: 32, StartupTimeout: 60, CircuitTimeout: 60, BootstrapTimeout: 180, SafeLogging: true, MaxStreamsPerCircuit: 100, CloseCircuitOnStreamLimit: true, BandwidthRate: "1 MB", BandwidthBurst: "2 MB", MaxMonthlyBandwidth: "100 GB", NumIntroPoints: 3, VirtualPort: 80}
}

// Validate rejects out-of-range settings before a process is started.
func (c Config) Validate() error {
	if c.MaxCircuits < 1 || c.MaxCircuits > 128 {
		return errors.New("max_circuits must be 1-128")
	}
	if c.StartupTimeout < 10 || c.StartupTimeout > 300 {
		return errors.New("startup_timeout must be 10-300 seconds")
	}
	if c.CircuitTimeout < 10 || c.CircuitTimeout > 300 {
		return errors.New("circuit_timeout must be 10-300 seconds")
	}
	if c.BootstrapTimeout < 30 || c.BootstrapTimeout > 600 {
		return errors.New("bootstrap_timeout must be 30-600 seconds")
	}
	if c.MaxStreamsPerCircuit < 10 || c.MaxStreamsPerCircuit > 500 {
		return errors.New("max_streams_per_circuit must be 10-500")
	}
	if c.NumIntroPoints < 3 || c.NumIntroPoints > 10 {
		return errors.New("num_intro_points must be 3-10")
	}
	if c.VirtualPort < 1 || c.VirtualPort > 65535 {
		return errors.New("virtual_port must be 1-65535")
	}
	bandwidthValue := regexp.MustCompile(`^(unlimited|[0-9]+([[:space:]]+(bytes|KB|MB|GB|TB))?)$`)
	for name, value := range map[string]string{"bandwidth_rate": c.BandwidthRate, "bandwidth_burst": c.BandwidthBurst, "max_monthly_bandwidth": c.MaxMonthlyBandwidth} {
		if value != "" && !bandwidthValue.MatchString(value) {
			return fmt.Errorf("%s has an invalid Tor bandwidth value", name)
		}
	}
	return nil
}

type service struct {
	cmd      *exec.Cmd
	exited   chan struct{}
	ctrl     *control.Conn
	raw      net.Conn
	listener net.Listener
	address  string
	dialer   proxy.ContextDialer
}
type processTail struct {
	mu   sync.Mutex
	data []byte
}

func (t *processTail) Write(b []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.data = append(t.data, b...)
	if len(t.data) > 8192 {
		t.data = append([]byte(nil), t.data[len(t.data)-8192:]...)
	}
	return len(b), nil
}
func (t *processTail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return strings.TrimSpace(string(t.data))
}

// Manager owns the Tor subprocess and starts it asynchronously.
type Manager struct {
	mu             sync.RWMutex
	cfg            Config
	paths          Paths
	ctx            context.Context
	cancel         context.CancelFunc
	svc            *service
	status         Status
	backend        net.Listener
	backendChanges chan net.Listener
	closed         bool
	started        bool
	recovering     bool
	generation     uint64
	vanity         *vanitySearch
}

// NewManager creates a manager. Tor directories are always derived from Paths.
func NewManager(ctx context.Context, cfg Config, paths Paths) *Manager {
	if ctx == nil {
		ctx = context.Background()
	}
	child, cancel := context.WithCancel(ctx)
	return &Manager{cfg: cfg, paths: paths, ctx: child, cancel: cancel, status: Status{State: "disabled"}, backendChanges: make(chan net.Listener, 1)}
}

// Start returns immediately; binary detection and Tor bootstrap run in a worker.
func (m *Manager) Start() error {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return errors.New("tor manager is closed")
	}
	if m.started {
		m.mu.Unlock()
		return nil
	}
	m.started = true
	if !m.cfg.Enabled {
		m.status = Status{State: "disabled"}
		m.mu.Unlock()
		return nil
	}
	m.status = Status{Enabled: true, State: "starting"}
	m.mu.Unlock()
	go m.retryStart()
	return nil
}

func (m *Manager) retryStart() {
	delay := 5 * time.Second
	for {
		if err := m.start(m.ctx); err != nil {
			log.Printf("WARN: Tor hidden service startup failed: %v", err)
		} else {
			return
		}
		select {
		case <-m.ctx.Done():
			return
		default:
		}
		m.mu.Lock()
		if !m.closed {
			if errors.Is(resolveError(m.cfg.Binary), ErrTorBinaryUnavailable) {
				log.Printf("INFO: Tor binary not found; hidden service disabled")
				m.status = Status{State: "disabled"}
				m.mu.Unlock()
				return
			}
			m.status = Status{Enabled: true, State: "unavailable"}
			m.backend = nil
		}
		m.mu.Unlock()
		select {
		case <-m.ctx.Done():
			return
		case <-time.After(delay):
		}
		if delay < 5*time.Minute {
			delay *= 2
			if delay > 5*time.Minute {
				delay = 5 * time.Minute
			}
		}
	}
}

// Status returns a race-safe snapshot using the fixed health vocabulary.
func (m *Manager) Status() Status {
	m.mu.RLock()
	status := m.status
	search := m.vanity
	m.mu.RUnlock()
	status.Vanity = search.snapshot(m.candidateAddresses())
	return status
}

// OnionAddress returns the currently published onion hostname, if healthy.
func (m *Manager) OnionAddress() string { return m.Status().Hostname }

// UpdateConfig replaces the operator settings and restarts the dedicated process.
func (m *Manager) UpdateConfig(cfg Config) error {
	return m.UpdateConfigContext(m.ctx, cfg)
}

// UpdateConfigContext applies settings and bounds process startup by ctx.
func (m *Manager) UpdateConfigContext(ctx context.Context, cfg Config) error {
	if ctx == nil {
		return errors.New("tor update context is required")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := cfg.Validate(); err != nil {
		return err
	}
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return errors.New("tor manager is closed")
	}
	m.cfg = cfg
	m.generation++
	svc := m.svc
	m.svc = nil
	m.backend = nil
	m.status = Status{Enabled: true, State: "starting"}
	m.mu.Unlock()
	if svc != nil {
		_ = stop(svc.cmd, svc.exited, svc.ctrl)
		_ = svc.listener.Close()
	}
	m.publishBackend(nil)
	return m.start(ctx)
}

// Restart stops and recreates the dedicated Tor process with its current config.
func (m *Manager) Restart() error {
	return m.RestartContext(m.ctx)
}

// RestartContext restarts the dedicated Tor process within ctx.
func (m *Manager) RestartContext(ctx context.Context) error {
	m.mu.RLock()
	cfg := m.cfg
	m.mu.RUnlock()
	return m.UpdateConfigContext(ctx, cfg)
}

// RegenerateAddress removes the persisted hidden-service keys and waits for a new address.
func (m *Manager) RegenerateAddress() (string, error) {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return "", errors.New("tor manager is closed")
	}
	svc := m.svc
	m.generation++
	m.svc = nil
	m.backend = nil
	m.status = Status{Enabled: true, State: "starting"}
	keyDir := filepath.Join(m.paths.Data, "tor", "site")
	m.mu.Unlock()
	if svc != nil {
		_ = stop(svc.cmd, svc.exited, svc.ctrl)
		_ = svc.listener.Close()
	}
	m.publishBackend(nil)
	if err := os.RemoveAll(keyDir); err != nil {
		return "", fmt.Errorf("remove old onion identity: %w", err)
	}
	if err := m.start(m.ctx); err != nil {
		return "", err
	}
	return m.OnionAddress(), nil
}

// Backend returns the dedicated PROXY-protocol listener, if Tor is available.
func (m *Manager) Backend() net.Listener { m.mu.RLock(); defer m.mu.RUnlock(); return m.backend }

// BackendChanges reports backend listeners as they become ready; nil means the prior listener stopped.
func (m *Manager) BackendChanges() <-chan net.Listener { return m.backendChanges }

func (m *Manager) publishBackend(listener net.Listener) {
	select {
	case m.backendChanges <- listener:
	default:
		select {
		case <-m.backendChanges:
		default:
		}
		select {
		case m.backendChanges <- listener:
		default:
		}
	}
}

// HTTPClient returns a direct client or one routed through the managed Tor SOCKS port.
func (m *Manager) HTTPClient(useTor bool) *http.Client {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if useTor && m.svc != nil && m.svc.dialer != nil {
		return &http.Client{Timeout: 60 * time.Second, Transport: &http.Transport{DialContext: m.svc.dialer.DialContext}}
	}
	return &http.Client{Timeout: 30 * time.Second}
}

func (m *Manager) start(ctx context.Context) error {
	m.mu.RLock()
	cfg := m.cfg
	closed := m.closed
	generation := m.generation
	m.mu.RUnlock()
	if closed {
		return errors.New("tor manager is closed")
	}
	bin, err := resolveBinary(cfg.Binary)
	if err != nil {
		return err
	}
	if err = cfg.Validate(); err != nil {
		return err
	}
	confDir := filepath.Join(m.paths.Config, "tor")
	dataDir := filepath.Join(m.paths.Data, "tor")
	hsDir := filepath.Join(dataDir, "site")
	for _, d := range []string{confDir, dataDir, hsDir, m.paths.Logs} {
		if err = os.MkdirAll(d, 0700); err != nil {
			return err
		}
		if err = privateMode(d, 0700); err != nil {
			return err
		}
	}
	base, err := listenBackend()
	if err != nil {
		return err
	}
	proxyListener := &proxyproto.Listener{Listener: base, ReadHeaderTimeout: 10 * time.Second, ConnPolicy: func(proxyproto.ConnPolicyOptions) (proxyproto.Policy, error) { return proxyproto.REQUIRE, nil }}
	backendPort := base.Addr().(*net.TCPAddr).Port
	torrc := generateTorrc(cfg, dataDir, hsDir, m.paths.Logs, backendPort)
	torrcPath := filepath.Join(confDir, "torrc")
	if err = writePrivate(torrcPath, []byte(torrc)); err != nil {
		_ = proxyListener.Close()
		return err
	}
	controlFile := filepath.Join(dataDir, "control_port")
	if err = os.Remove(controlFile); err != nil && !os.IsNotExist(err) {
		_ = proxyListener.Close()
		return fmt.Errorf("remove stale Tor control port file: %w", err)
	}
	tail := &processTail{}
	cmd := exec.Command(bin, "-f", torrcPath)
	cmd.Stdout = tail
	cmd.Stderr = tail
	if err = cmd.Start(); err != nil {
		_ = proxyListener.Close()
		return err
	}
	exited := make(chan struct{})
	go func() { _ = cmd.Wait(); close(exited) }()
	ctrlAddr, err := waitControl(ctx, cmd, exited, controlFile, time.Duration(cfg.StartupTimeout)*time.Second)
	if err != nil {
		_ = stop(cmd, exited, nil)
		_ = proxyListener.Close()
		return withTail(err, tail)
	}
	raw, ctrl, err := connectControl(ctx, ctrlAddr)
	if err != nil {
		_ = stop(cmd, exited, nil)
		_ = proxyListener.Close()
		return withTail(err, tail)
	}
	bootCtx, cancel := context.WithTimeout(ctx, time.Duration(cfg.BootstrapTimeout)*time.Second)
	defer cancel()
	if err = bootstrap(bootCtx, ctrlAddr, ctrl, func(percent int) {
		m.mu.Lock()
		if generation == m.generation && !m.closed {
			m.status.BootstrapPercent = percent
		}
		m.mu.Unlock()
	}); err != nil {
		_ = stop(cmd, exited, ctrl)
		_ = proxyListener.Close()
		return withTail(err, tail)
	}
	address, err := waitHostname(bootCtx, filepath.Join(hsDir, "hostname"))
	if err != nil {
		_ = stop(cmd, exited, ctrl)
		_ = proxyListener.Close()
		return withTail(err, tail)
	}
	for _, privateFile := range []string{controlFile, filepath.Join(dataDir, "control_auth_cookie"), filepath.Join(dataDir, "tor.pid")} {
		if err = privateMode(privateFile, 0600); err != nil {
			_ = stop(cmd, exited, ctrl)
			_ = proxyListener.Close()
			return fmt.Errorf("secure Tor runtime file %s: %w", privateFile, err)
		}
	}
	s := &service{cmd: cmd, exited: exited, ctrl: ctrl, raw: raw, listener: proxyListener, address: address}
	if cfg.UseNetwork {
		if vals, e := ctrl.GetInfo("net/listeners/socks"); e == nil {
			for _, v := range vals {
				if strings.HasPrefix(v.Val, "127.0.0.1:") {
					d, e := proxy.SOCKS5("tcp", v.Val, nil, proxy.Direct)
					if e == nil {
						if cd, ok := d.(proxy.ContextDialer); ok {
							s.dialer = cd
						}
					}
					break
				}
			}
		}
	}
	version := ""
	if values, e := ctrl.GetInfo("version"); e == nil && len(values) > 0 {
		version = values[0].Val
	}
	circuit := false
	if values, e := ctrl.GetInfo("status/circuit-established"); e == nil && len(values) > 0 {
		circuit = strings.EqualFold(values[0].Val, "1") || strings.EqualFold(values[0].Val, "true")
	}
	m.mu.Lock()
	if m.closed || generation != m.generation {
		m.mu.Unlock()
		_ = stop(cmd, exited, ctrl)
		_ = proxyListener.Close()
		return errors.New("tor manager changed during startup")
	}
	m.svc = s
	m.backend = proxyListener
	m.status = Status{Enabled: true, Running: true, State: "healthy", Hostname: address, BootstrapPercent: 100, PID: cmd.Process.Pid, Version: version, CircuitEstablished: circuit}
	m.mu.Unlock()
	m.publishBackend(proxyListener)
	go m.monitor(ctx, s)
	return nil
}

func (m *Manager) monitor(ctx context.Context, s *service) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	failed := false
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.exited:
			failed = true
		case <-ticker.C:
			if _, err := s.ctrl.GetInfo("version"); err != nil {
				failed = true
			}
		}
		if failed {
			m.mu.Lock()
			shouldRecover := m.svc == s && !m.closed && !m.recovering
			if m.svc == s && !m.closed {
				m.status = Status{Enabled: true, State: "unavailable"}
				m.backend = nil
				m.svc = nil
			}
			if shouldRecover {
				m.recovering = true
			}
			m.mu.Unlock()
			_ = s.listener.Close()
			m.publishBackend(nil)
			if shouldRecover {
				go func() { m.retryStart(); m.mu.Lock(); m.recovering = false; m.mu.Unlock() }()
			}
			return
		}
	}
}

// Close stops Tor and closes its backend listener.
func (m *Manager) Close() error {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil
	}
	m.closed = true
	m.generation++
	m.cancel()
	if m.vanity != nil {
		m.vanity.cancel()
		m.vanity = nil
	}
	s := m.svc
	m.svc = nil
	m.backend = nil
	m.status = Status{State: "disabled"}
	m.mu.Unlock()
	m.publishBackend(nil)
	if s == nil {
		return nil
	}
	err := stop(s.cmd, s.exited, s.ctrl)
	le := s.listener.Close()
	if err != nil {
		return err
	}
	return le
}

var controlPortRE = regexp.MustCompile(`^PORT=(127\.0\.0\.1:([0-9]{1,5}))\n$`)

func waitControl(ctx context.Context, cmd *exec.Cmd, exited <-chan struct{}, path string, timeout time.Duration) (string, error) {
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-exited:
			return "", fmt.Errorf("tor exited before control port was ready: %v", cmd.ProcessState)
		default:
		}
		if b, err := os.ReadFile(path); err == nil {
			if m := controlPortRE.FindSubmatch(b); m != nil {
				port, e := strconv.Atoi(string(m[2]))
				if e == nil && port > 0 && port <= 65535 {
					return string(m[1]), nil
				}
			}
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-timer.C:
			return "", fmt.Errorf("control port file %s not ready after %s", path, timeout)
		case <-exited:
			return "", fmt.Errorf("tor exited before control port was ready: %v", cmd.ProcessState)
		case <-ticker.C:
		}
	}
}
func connectControl(ctx context.Context, addr string) (net.Conn, *control.Conn, error) {
	d := net.Dialer{Timeout: 10 * time.Second}
	raw, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, nil, err
	}
	ctrl := control.NewConn(textproto.NewConn(raw))
	if err = ctrl.Authenticate(""); err != nil {
		_ = raw.Close()
		return nil, nil, fmt.Errorf("tor control authentication failed: %w", err)
	}
	return raw, ctrl, nil
}
func bootstrap(ctx context.Context, controlAddress string, c *control.Conn, onProgress func(int)) error {
	eventRaw, eventConn, err := connectControl(ctx, controlAddress)
	if err != nil {
		return fmt.Errorf("connect Tor event listener: %w", err)
	}
	defer func() { _ = eventRaw.Close() }()
	events := make(chan control.Event, 32)
	if err := eventConn.AddEventListener(events, control.EventCodeStatusClient, control.EventCodeHSDesc); err != nil {
		return err
	}
	eventErrors := make(chan error, 1)
	go func() { eventErrors <- eventConn.HandleEvents(ctx) }()
	bootstrapped := make(chan struct{})
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case ev := <-events:
				status, ok := ev.(*control.StatusEvent)
				if !ok || status.Action != "BOOTSTRAP" {
					continue
				}
				progress := 0
				if n, err := strconv.Atoi(status.Arguments["PROGRESS"]); err == nil && n >= 0 && n <= 100 {
					progress = n
				}
				onProgress(progress)
				if progress == 100 {
					select {
					case bootstrapped <- struct{}{}:
					default:
					}
				}
			}
		}
	}()
	if err := c.SetConf(&control.KeyVal{Key: "DisableNetwork", Val: "0"}); err != nil {
		return err
	}
	if vals, err := c.GetInfo("status/bootstrap-phase"); err == nil && len(vals) > 0 {
		progress := bootstrapProgress(vals[0].Val)
		onProgress(progress)
		if progress == 100 {
			return nil
		}
	}
	select {
	case <-ctx.Done():
		return fmt.Errorf("tor bootstrap timeout: %w", ctx.Err())
	case <-bootstrapped:
		return nil
	case err := <-eventErrors:
		return fmt.Errorf("tor control event listener stopped: %w", err)
	}
}
func bootstrapProgress(value string) int {
	for _, field := range strings.Fields(value) {
		key, val, ok := strings.Cut(field, "=")
		if key == "PROGRESS" && ok {
			progress, err := strconv.Atoi(val)
			if err == nil && progress >= 0 && progress <= 100 {
				return progress
			}
		}
	}
	return 0
}
func waitHostname(ctx context.Context, path string) (string, error) {
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for {
		if b, err := os.ReadFile(path); err == nil {
			host := strings.TrimSpace(string(b))
			if validOnion(host) {
				return host, nil
			}
		}
		select {
		case <-ctx.Done():
			return "", fmt.Errorf("onion hostname did not become ready: %w", ctx.Err())
		case <-ticker.C:
		}
	}
}
func validOnion(s string) bool {
	if !strings.HasSuffix(s, ".onion") {
		return false
	}
	h := strings.TrimSuffix(s, ".onion")
	if len(h) != 56 {
		return false
	}
	for _, r := range h {
		validCharacter := r >= 'a' && r <= 'z' || r >= '2' && r <= '7'
		if !validCharacter {
			return false
		}
	}
	return true
}
func stop(cmd *exec.Cmd, exited <-chan struct{}, ctrl *control.Conn) error {
	if ctrl != nil {
		_ = ctrl.Signal("SHUTDOWN")
		_ = ctrl.Close()
	}
	if cmd == nil || cmd.Process == nil {
		return nil
	}
	select {
	case <-exited:
		return nil
	case <-time.After(10 * time.Second):
	}
	_ = cmd.Process.Signal(syscall.SIGTERM)
	select {
	case <-exited:
		return nil
	case <-time.After(5 * time.Second):
	}
	_ = cmd.Process.Kill()
	select {
	case <-exited:
		return nil
	case <-time.After(2 * time.Second):
		return errors.New("tor process did not exit after kill")
	}
}
func resolveBinary(configured string) (string, error) {
	if configured != "" {
		st, err := os.Stat(configured)
		if err != nil || st.IsDir() {
			return "", fmt.Errorf("%w: configured path %s", ErrTorBinaryUnavailable, configured)
		}
		return configured, nil
	}
	for _, p := range []string{"/usr/bin/tor", "/usr/sbin/tor", "/usr/local/bin/tor", "/opt/homebrew/bin/tor", `C:\Program Files\Tor\tor.exe`} {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p, nil
		}
	}
	if p, err := exec.LookPath("tor"); err == nil {
		return p, nil
	}
	return "", ErrTorBinaryUnavailable
}
func listenBackend() (net.Listener, error) {
	start, err := rand.Int(rand.Reader, big.NewInt(1000))
	if err != nil {
		return nil, err
	}
	for offset := int64(0); offset < 1000; offset++ {
		port := 64000 + (start.Int64()+offset)%1000
		listener, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", port))
		if err == nil {
			return listener, nil
		}
	}
	return nil, errors.New("no unused Tor backend port in 64000-64999")
}
func resolveError(configured string) error { _, err := resolveBinary(configured); return err }
func withTail(err error, tail *processTail) error {
	if tail == nil || tail.String() == "" {
		return err
	}
	return fmt.Errorf("%w; Tor stderr: %s", err, tail.String())
}
func generateTorrc(c Config, dataDir, hsDir, logDir string, backend int) string {
	safe := "0"
	if c.SafeLogging {
		safe = "1"
	}
	closeCircuit := "0"
	if c.CloseCircuitOnStreamLimit {
		closeCircuit = "1"
	}
	socks := "SocksPort 0"
	if c.UseNetwork {
		socks = "SocksPort 127.0.0.1:auto"
	}
	accounting := ""
	if c.MaxMonthlyBandwidth != "" && c.MaxMonthlyBandwidth != "unlimited" {
		accounting = fmt.Sprintf("AccountingStart month 1 00:00\nAccountingMax %s\n", c.MaxMonthlyBandwidth)
	}
	return fmt.Sprintf("DataDirectory %s\nPidFile %s\nControlPort 127.0.0.1:auto\nControlPortWriteToFile %s\nCookieAuthentication 1\nDisableNetwork 1\n__OwningControllerProcess %d\n%s\nLog notice file %s\nSafeLogging %s\nMaxCircuitDirtiness 600\nMaxClientCircuitsPending %d\nLearnCircuitBuildTimeout 0\nCircuitBuildTimeout %d\nBandwidthRate %s\nBandwidthBurst %s\n%sExitRelay 0\nExitPolicy reject *:*\nORPort 0\nDirPort 0\nVanguardsLiteEnabled 1\nFetchDirInfoEarly 1\nFetchDirInfoExtraEarly 1\nDisableDebuggerAttachment 1\nHiddenServiceDir %s\nHiddenServiceVersion 3\nHiddenServiceNumIntroductionPoints %d\nHiddenServiceMaxStreams %d\nHiddenServiceMaxStreamsCloseCircuit %s\nHiddenServicePort %d 127.0.0.1:%d\nHiddenServiceExportCircuitID haproxy\n", dataDir, filepath.Join(dataDir, "tor.pid"), filepath.Join(dataDir, "control_port"), os.Getpid(), socks, filepath.Join(logDir, "tor.log"), safe, c.MaxCircuits, c.CircuitTimeout, c.BandwidthRate, c.BandwidthBurst, accounting, hsDir, c.NumIntroPoints, c.MaxStreamsPerCircuit, closeCircuit, c.VirtualPort, backend)
}
func privateMode(path string, mode os.FileMode) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if info.Mode().Perm() != mode {
		if err = os.Chmod(path, mode); err != nil {
			if !errors.Is(err, os.ErrPermission) || info.Mode().Perm()&0o077 != 0 {
				return err
			}
		}
	}
	if info.IsDir() {
		probe, e := os.CreateTemp(path, ".tor-probe-")
		if e != nil {
			return e
		}
		if e = probe.Close(); e != nil {
			return e
		}
		return os.Remove(probe.Name())
	}
	file, e := os.OpenFile(path, os.O_RDWR, 0)
	if e != nil {
		return e
	}
	return file.Close()
}
func writePrivate(path string, data []byte) error {
	if err := os.WriteFile(path, data, 0600); err != nil {
		return err
	}
	return privateMode(path, 0600)
}
