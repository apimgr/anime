// Package i2p manages the application's I2P eepsite through SAMv3.
package i2p

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"math/big"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Config contains I2P settings accepted under server.i2p.
type Config struct {
	Enabled          bool   `yaml:"enabled" json:"enabled"`
	Expose           bool   `yaml:"expose" json:"expose"`
	Binary           string `yaml:"binary" json:"binary"`
	SAMAddress       string `yaml:"sam_address" json:"sam_address"`
	VirtualPort      int    `yaml:"virtual_port" json:"virtual_port"`
	InboundLength    int    `yaml:"inbound_length" json:"inbound_length"`
	OutboundLength   int    `yaml:"outbound_length" json:"outbound_length"`
	InboundQuantity  int    `yaml:"inbound_quantity" json:"inbound_quantity"`
	OutboundQuantity int    `yaml:"outbound_quantity" json:"outbound_quantity"`
	SignatureType    int    `yaml:"signature_type" json:"signature_type"`
	BootstrapTimeout int    `yaml:"bootstrap_timeout" json:"bootstrap_timeout"`
}

// Paths contains application-owned configuration, data, and log roots.
type Paths struct{ Config, Data, Logs string }

// State names the detailed I2P lifecycle exposed to operators.
type State string

const (
	StateDisabled   State = "disabled"
	StateNoProvider State = "no_provider"
	StateStarting   State = "starting"
	StateBuilding   State = "building"
	StateRunning    State = "running"
	StateError      State = "error"
)

// Status includes detailed state plus the normalized PART13 health status.
type Status struct {
	Enabled      bool
	Running      bool
	State        State
	HealthStatus string
	Hostname     string
	Provider     string
}

// DefaultConfig returns the documented opt-in I2P defaults.
func DefaultConfig() Config {
	return Config{SAMAddress: "127.0.0.1:7656", VirtualPort: 80, InboundLength: 3, OutboundLength: 3, InboundQuantity: 5, OutboundQuantity: 5, SignatureType: 7, BootstrapTimeout: 300}
}

// Validate checks I2P values before any external process is started.
func (c Config) Validate() error {
	if c.VirtualPort < 1 || c.VirtualPort > 65535 {
		return errors.New("virtual_port must be 1-65535")
	}
	if c.InboundLength < 0 || c.InboundLength > 7 || c.OutboundLength < 0 || c.OutboundLength > 7 {
		return errors.New("tunnel length must be 0-7")
	}
	if c.InboundQuantity < 1 || c.InboundQuantity > 16 || c.OutboundQuantity < 1 || c.OutboundQuantity > 16 {
		return errors.New("tunnel quantity must be 1-16")
	}
	if c.SignatureType < 0 {
		return errors.New("signature_type must not be negative")
	}
	if c.BootstrapTimeout < 30 || c.BootstrapTimeout > 600 {
		return errors.New("bootstrap_timeout must be 30-600 seconds")
	}
	if c.SAMAddress == "" {
		return errors.New("sam_address must not be empty")
	}
	host, _, err := net.SplitHostPort(c.SAMAddress)
	if err != nil {
		return fmt.Errorf("invalid sam_address: %w", err)
	}
	ip := net.ParseIP(host)
	if !strings.EqualFold(host, "localhost") && (ip == nil || !ip.IsLoopback()) {
		return errors.New("sam_address must be loopback-only")
	}
	return nil
}

var i2pEncoding = base64.NewEncoding("ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-~")
var base32Encoding = base32.StdEncoding.WithPadding(base32.NoPadding)

type samReply struct {
	topic, action string
	fields        map[string]string
}

func parseReply(line string) samReply {
	f := strings.Fields(strings.TrimSpace(line))
	r := samReply{fields: make(map[string]string)}
	if len(f) > 0 {
		r.topic = f[0]
	}
	if len(f) > 1 {
		r.action = f[1]
	}
	for _, v := range f[2:] {
		k, val, ok := strings.Cut(v, "=")
		if ok {
			r.fields[k] = val
		}
	}
	return r
}

func samDial(ctx context.Context, addr string) (net.Conn, *bufio.Reader, error) {
	d := net.Dialer{Timeout: 5 * time.Second}
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, nil, err
	}
	reader := bufio.NewReader(conn)
	reply, err := sendSAM(conn, reader, 10*time.Second, "HELLO VERSION MIN=3.1 MAX=3.3")
	if err != nil || reply.topic != "HELLO" || reply.action != "REPLY" || reply.fields["RESULT"] != "OK" {
		_ = conn.Close()
		if err != nil {
			return nil, nil, err
		}
		return nil, nil, errors.New("SAM HELLO did not negotiate a supported version")
	}
	return conn, reader, nil
}
func sendSAM(conn net.Conn, reader *bufio.Reader, timeout time.Duration, command string) (samReply, error) {
	_ = conn.SetDeadline(time.Now().Add(timeout))
	defer func() { _ = conn.SetDeadline(time.Time{}) }()
	if _, err := fmt.Fprintln(conn, command); err != nil {
		return samReply{}, fmt.Errorf("SAM command write failed: %w", err)
	}
	line, err := reader.ReadString('\n')
	if err != nil {
		return samReply{}, fmt.Errorf("SAM reply read failed: %w", err)
	}
	return parseReply(line), nil
}

func destinationBytes(priv string) ([]byte, error) {
	raw, err := i2pEncoding.DecodeString(priv)
	if err != nil || len(raw) < 387 {
		return nil, errors.New("invalid I2P destination key")
	}
	n := 387 + int(binary.BigEndian.Uint16(raw[385:387]))
	if len(raw) < n {
		return nil, errors.New("truncated I2P destination key")
	}
	return raw[:n], nil
}

// AddressFromPrivate derives the canonical b32 address from a SAM PRIV value.
func AddressFromPrivate(priv string) (string, error) {
	dest, err := destinationBytes(priv)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(dest)
	return strings.ToLower(base32Encoding.EncodeToString(sum[:])) + ".b32.i2p", nil
}

type service struct {
	provider      string
	hostname      string
	backend       net.Listener
	control       net.Conn
	controlReader *bufio.Reader
	forward       net.Conn
	cmd           *exec.Cmd
	exited        chan struct{}
	pidPath       string
	configPath    string
	keysPath      string
}

// Manager owns the SAM session and, when present, its dedicated i2pd process.
type Manager struct {
	mu             sync.RWMutex
	cfg            Config
	paths          Paths
	ctx            context.Context
	cancel         context.CancelFunc
	svc            *service
	status         Status
	backendChanges chan net.Listener
	closed         bool
	generation     uint64
}

// NewManager creates a manager. I2P remains opt-in unless configuration resolves it on.
func NewManager(ctx context.Context, cfg Config, paths Paths) *Manager {
	if ctx == nil {
		ctx = context.Background()
	}
	child, cancel := context.WithCancel(ctx)
	return &Manager{cfg: cfg, paths: paths, ctx: child, cancel: cancel, status: Status{State: StateDisabled, HealthStatus: "disabled", Provider: "none"}, backendChanges: make(chan net.Listener, 1)}
}

// Start returns immediately while provider startup proceeds asynchronously.
func (m *Manager) Start() error {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return errors.New("i2p manager is closed")
	}
	if !m.cfg.Enabled {
		m.status = Status{State: StateDisabled, HealthStatus: "disabled", Provider: "none"}
		m.mu.Unlock()
		return nil
	}
	m.status = Status{Enabled: true, State: StateStarting, HealthStatus: "starting", Provider: "none"}
	m.mu.Unlock()
	go m.retryStart()
	return nil
}

func (m *Manager) retryStart() {
	delay := 5 * time.Second
	for {
		err := m.start(m.ctx)
		if err == nil {
			return
		}
		if errors.Is(err, errNoProvider) {
			log.Printf("WARN: I2P provider unavailable; eepsite disabled")
			m.mu.Lock()
			if !m.closed {
				m.status = Status{State: StateNoProvider, HealthStatus: "disabled", Provider: "none"}
			}
			m.mu.Unlock()
			return
		}
		log.Printf("WARN: I2P unavailable: %v", err)
		m.mu.Lock()
		if !m.closed {
			m.status = Status{Enabled: true, State: StateError, HealthStatus: "unavailable", Provider: "none"}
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

var errNoProvider = errors.New("no I2P provider available")

// Status returns a race-safe lifecycle snapshot.
func (m *Manager) Status() Status { m.mu.RLock(); defer m.mu.RUnlock(); return m.status }

// UpdateConfig applies new provider settings and rebuilds the eepsite.
func (m *Manager) UpdateConfig(cfg Config) error {
	return m.UpdateConfigContext(m.ctx, cfg)
}

// UpdateConfigContext applies settings and bounds provider startup by ctx.
func (m *Manager) UpdateConfigContext(ctx context.Context, cfg Config) error {
	if ctx == nil {
		return errors.New("I2P update context is required")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := cfg.Validate(); err != nil && cfg.Enabled {
		return err
	}
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return errors.New("i2p manager is closed")
	}
	old := m.svc
	m.svc = nil
	m.generation++
	m.cfg = cfg
	if cfg.Enabled {
		m.status = Status{Enabled: true, State: StateStarting, HealthStatus: "starting", Provider: "none"}
	} else {
		m.status = Status{State: StateDisabled, HealthStatus: "disabled", Provider: "none"}
	}
	m.mu.Unlock()
	if old != nil {
		_ = closeService(old)
	}
	m.publishBackend(nil)
	if !cfg.Enabled {
		return nil
	}
	return m.start(ctx)
}

// Restart reuses the current settings and provider policy.
func (m *Manager) Restart() error {
	return m.RestartContext(m.ctx)
}

// RestartContext restores the I2P provider within ctx.
func (m *Manager) RestartContext(ctx context.Context) error {
	m.mu.RLock()
	cfg := m.cfg
	m.mu.RUnlock()
	return m.UpdateConfigContext(ctx, cfg)
}

// RegenerateAddress removes the destination identity and creates a new one.
func (m *Manager) RegenerateAddress() (string, error) {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return "", errors.New("i2p manager is closed")
	}
	if !m.cfg.Enabled {
		m.mu.Unlock()
		return "", errors.New("i2p is disabled")
	}
	old := m.svc
	m.svc = nil
	m.generation++
	path := filepath.Join(m.paths.Data, "i2p", "site")
	m.status = Status{Enabled: true, State: StateStarting, HealthStatus: "starting", Provider: "none"}
	m.mu.Unlock()
	if old != nil {
		_ = closeService(old)
	}
	m.publishBackend(nil)
	if err := os.RemoveAll(path); err != nil {
		return "", fmt.Errorf("remove old I2P destination: %w", err)
	}
	if err := m.start(m.ctx); err != nil {
		return "", err
	}
	return m.Status().Hostname, nil
}

// Backend returns the dedicated plain loopback listener after provider selection.
func (m *Manager) Backend() net.Listener {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.svc == nil {
		return nil
	}
	return m.svc.backend
}

// BackendChanges reports listeners as they become ready; nil means the prior listener stopped.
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

func (m *Manager) start(ctx context.Context) error {
	m.mu.RLock()
	cfg := m.cfg
	closed := m.closed
	generation := m.generation
	m.mu.RUnlock()
	if closed {
		return errors.New("i2p manager is closed")
	}
	if !cfg.Enabled {
		return nil
	}
	if err := cfg.Validate(); err != nil {
		return err
	}
	bin := cfg.Binary
	if bin == "" {
		for _, candidate := range []string{"/usr/bin/i2pd", "/usr/sbin/i2pd", "/usr/local/bin/i2pd", "/opt/homebrew/bin/i2pd"} {
			if st, err := os.Stat(candidate); err == nil && !st.IsDir() {
				bin = candidate
				break
			}
		}
		if bin == "" {
			bin, _ = exec.LookPath("i2pd")
		}
	} else if st, err := os.Stat(bin); err != nil || st.IsDir() {
		return fmt.Errorf("configured i2pd binary unavailable: %s", bin)
	}
	provider := "sam"
	samAddr := cfg.SAMAddress
	var cmd *exec.Cmd
	var exited chan struct{}
	pidPath := filepath.Join(m.paths.Data, "i2p", "i2pd.pid")
	configPath := filepath.Join(m.paths.Config, "i2p", "i2pd.conf")
	if bin == "" {
		probeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		conn, _, err := samDial(probeCtx, samAddr)
		cancel()
		if err != nil {
			return errNoProvider
		}
		_ = conn.Close()
	}
	// A resolved i2pd binary or a successful SAM HELLO confirms a provider.
	// Allocate the backend only after that confirmation and before forwarding.
	backend, err := listenBackend()
	if err != nil {
		return err
	}
	if bin != "" {
		provider = "i2pd"
		samAddr, cmd, exited, err = m.startI2PD(ctx, bin)
		if err != nil {
			_ = backend.Close()
			return err
		}
	}
	stopManagedI2PD := func() error {
		if cmd != nil {
			return stopI2PDAndReap(cmd, exited, pidPath, configPath)
		}
		return nil
	}
	cleanupI2PD := func(primary error) error {
		if cleanupErr := stopManagedI2PD(); cleanupErr != nil {
			return errors.Join(primary, fmt.Errorf("stop managed i2pd: %w", cleanupErr))
		}
		return primary
	}
	dataDir := filepath.Join(m.paths.Data, "i2p")
	siteDir := filepath.Join(dataDir, "site")
	for _, dir := range []string{dataDir, siteDir} {
		if err = os.MkdirAll(dir, 0700); err != nil {
			_ = backend.Close()
			return cleanupI2PD(err)
		}
		if err = securePath(dir, 0700); err != nil {
			_ = backend.Close()
			return cleanupI2PD(err)
		}
	}
	keysPath := filepath.Join(siteDir, "site-keys.dat")
	control, cr, err := samDial(ctx, samAddr)
	if err != nil {
		_ = backend.Close()
		return cleanupI2PD(err)
	}
	priv, err := loadOrCreateKey(control, cr, keysPath, cfg.SignatureType)
	if err != nil {
		_ = control.Close()
		_ = backend.Close()
		return cleanupI2PD(err)
	}
	hostname, err := AddressFromPrivate(priv)
	if err != nil {
		_ = control.Close()
		_ = backend.Close()
		return cleanupI2PD(err)
	}
	m.mu.Lock()
	m.status = Status{Enabled: true, State: StateBuilding, HealthStatus: "starting", Hostname: "", Provider: provider}
	m.mu.Unlock()
	id := fmt.Sprintf("site-%d", os.Getpid())
	command := fmt.Sprintf("SESSION CREATE STYLE=STREAM ID=%s DESTINATION=%s i2cp.leaseSetEncType=4 inbound.length=%d outbound.length=%d inbound.quantity=%d outbound.quantity=%d", id, priv, cfg.InboundLength, cfg.OutboundLength, cfg.InboundQuantity, cfg.OutboundQuantity)
	// Key data is intentionally never included in an error or log.
	reply, err := sendSAM(control, cr, time.Duration(cfg.BootstrapTimeout)*time.Second, command)
	if err == nil && reply.fields["RESULT"] == "DUPLICATED_ID" {
		id += fmt.Sprintf("-%d", time.Now().UnixNano())
		command = fmt.Sprintf("SESSION CREATE STYLE=STREAM ID=%s DESTINATION=%s i2cp.leaseSetEncType=4 inbound.length=%d outbound.length=%d inbound.quantity=%d outbound.quantity=%d", id, priv, cfg.InboundLength, cfg.OutboundLength, cfg.InboundQuantity, cfg.OutboundQuantity)
		reply, err = sendSAM(control, cr, time.Duration(cfg.BootstrapTimeout)*time.Second, command)
	}
	if err != nil || reply.fields["RESULT"] != "OK" {
		_ = control.Close()
		_ = backend.Close()
		if reply.fields["RESULT"] == "INVALID_KEY" {
			return cleanupI2PD(fmt.Errorf("SAM rejected persisted destination key in %s; regenerate the address explicitly", keysPath))
		}
		return cleanupI2PD(errors.New("SAM SESSION CREATE did not succeed"))
	}
	forward, fr, err := samDial(ctx, samAddr)
	if err != nil {
		_ = control.Close()
		_ = backend.Close()
		return cleanupI2PD(err)
	}
	reply, err = sendSAM(forward, fr, 10*time.Second, fmt.Sprintf("STREAM FORWARD ID=%s PORT=%d HOST=127.0.0.1 SILENT=true", id, backend.Addr().(*net.TCPAddr).Port))
	if err != nil || reply.fields["RESULT"] != "OK" {
		_ = forward.Close()
		_ = control.Close()
		_ = backend.Close()
		return cleanupI2PD(errors.New("SAM STREAM FORWARD failed"))
	}
	s := &service{provider: provider, hostname: hostname, backend: backend, control: control, controlReader: cr, forward: forward, cmd: cmd, exited: exited, pidPath: pidPath, configPath: configPath, keysPath: keysPath}
	m.mu.Lock()
	if m.closed || generation != m.generation {
		m.mu.Unlock()
		_ = closeService(s)
		return errors.New("i2p manager changed during startup")
	}
	m.svc = s
	m.status = Status{Enabled: true, Running: true, State: StateRunning, HealthStatus: "healthy", Hostname: hostname, Provider: provider}
	m.mu.Unlock()
	m.publishBackend(backend)
	go m.monitor(ctx, s, samAddr)
	return nil
}

func (m *Manager) startI2PD(ctx context.Context, bin string) (string, *exec.Cmd, chan struct{}, error) {
	configDir := filepath.Join(m.paths.Config, "i2p")
	dataDir := filepath.Join(m.paths.Data, "i2p")
	for _, d := range []string{configDir, dataDir, filepath.Join(configDir, "tunnels.d"), m.paths.Logs} {
		if err := os.MkdirAll(d, 0700); err != nil {
			return "", nil, nil, err
		}
		if err := securePath(d, 0700); err != nil {
			return "", nil, nil, err
		}
	}
	samListener, err := listenBackend()
	if err != nil {
		return "", nil, nil, err
	}
	samPort := samListener.Addr().(*net.TCPAddr).Port
	if err = samListener.Close(); err != nil {
		return "", nil, nil, err
	}
	samAddr := fmt.Sprintf("127.0.0.1:%d", samPort)
	conf := fmt.Sprintf("daemon = false\nipv4 = true\nipv6 = false\nnotransit = true\nfloodfill = false\nlog = file\nlogfile = %s\nloglevel = warn\n\n[http]\nenabled = false\n[httpproxy]\nenabled = false\n[socksproxy]\nenabled = false\n[sam]\nenabled = true\naddress = 127.0.0.1\nport = %d\n[bob]\nenabled = false\n[i2cp]\nenabled = false\n[i2pcontrol]\nenabled = false\n[upnp]\nenabled = false\n", filepath.Join(m.paths.Logs, "i2pd.log"), samPort)
	confPath := filepath.Join(configDir, "i2pd.conf")
	if err = reapStaleI2PD(filepath.Join(dataDir, "i2pd.pid"), confPath); err != nil {
		return "", nil, nil, err
	}
	if err = writeSecure(confPath, []byte(conf)); err != nil {
		return "", nil, nil, err
	}
	tunConf := filepath.Join(configDir, "tunnels.conf")
	if err = writeSecure(tunConf, nil); err != nil {
		return "", nil, nil, err
	}
	tunDir := filepath.Join(configDir, "tunnels.d")
	pidPath := filepath.Join(dataDir, "i2pd.pid")
	cmd := exec.Command(bin, "--conf", confPath, "--tunconf", tunConf, "--tunnelsdir", tunDir, "--datadir", dataDir, "--pidfile", pidPath)
	cmd.Stdout = os.Stderr
	cmd.Stderr = os.Stderr
	setParentDeathSignal(cmd)
	if err = cmd.Start(); err != nil {
		return "", nil, nil, err
	}
	exited := make(chan struct{})
	go func() { _ = cmd.Wait(); close(exited) }()
	deadline := time.NewTimer(60 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	for {
		probeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		conn, _, probeErr := samDial(probeCtx, samAddr)
		cancel()
		if probeErr == nil {
			_ = conn.Close()
			if err = securePath(pidPath, 0600); err != nil {
				primary := fmt.Errorf("secure i2pd pid file: %w", err)
				if cleanupErr := stopI2PDAndReap(cmd, exited, pidPath, confPath); cleanupErr != nil {
					primary = errors.Join(primary, fmt.Errorf("stop managed i2pd: %w", cleanupErr))
				}
				return "", nil, nil, primary
			}
			return samAddr, cmd, exited, nil
		}
		select {
		case <-exited:
			primary := fmt.Errorf("i2pd exited before SAM became ready: %v", cmd.ProcessState)
			if cleanupErr := stopI2PDAndReap(cmd, exited, pidPath, confPath); cleanupErr != nil {
				primary = errors.Join(primary, fmt.Errorf("stop managed i2pd: %w", cleanupErr))
			}
			return "", nil, nil, primary
		case <-ctx.Done():
			primary := ctx.Err()
			if cleanupErr := stopI2PDAndReap(cmd, exited, pidPath, confPath); cleanupErr != nil {
				primary = errors.Join(primary, fmt.Errorf("stop managed i2pd: %w", cleanupErr))
			}
			return "", nil, nil, primary
		case <-deadline.C:
			primary := fmt.Errorf("i2pd SAM port did not open within 60 seconds (see %s)", filepath.Join(m.paths.Logs, "i2pd.log"))
			if cleanupErr := stopI2PDAndReap(cmd, exited, pidPath, confPath); cleanupErr != nil {
				primary = errors.Join(primary, fmt.Errorf("stop managed i2pd: %w", cleanupErr))
			}
			return "", nil, nil, primary
		case <-ticker.C:
		}
	}
}

func loadOrCreateKey(conn net.Conn, r *bufio.Reader, path string, sigType int) (string, error) {
	b, err := os.ReadFile(path)
	if err == nil {
		priv := strings.TrimSpace(string(b))
		if _, err = destinationBytes(priv); err != nil {
			return "", fmt.Errorf("invalid destination key file %s: %w", path, err)
		}
		return priv, nil
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	reply, err := sendSAM(conn, r, 10*time.Second, fmt.Sprintf("DEST GENERATE SIGNATURE_TYPE=%d", sigType))
	if err != nil || reply.topic != "DEST" || reply.action != "REPLY" {
		return "", errors.New("SAM DEST GENERATE failed")
	}
	priv := reply.fields["PRIV"]
	if _, err = destinationBytes(priv); err != nil {
		return "", errors.New("SAM returned invalid destination key")
	}
	if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return "", err
	}
	if err = writeAtomicSecure(path, []byte(priv+"\n")); err != nil {
		return "", err
	}
	return priv, nil
}

func (m *Manager) monitor(ctx context.Context, s *service, samAddr string) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	failures := 0
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.exited:
			if s.exited != nil {
				m.recover(s, samAddr)
			}
			return
		case <-ticker.C:
			probeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			conn, reader, err := samDial(probeCtx, samAddr)
			if err == nil {
				_, err = sendSAM(conn, reader, 5*time.Second, "QUIT")
				_ = conn.Close()
			}
			cancel()
			if err != nil {
				failures++
			} else {
				failures = 0
			}
			if failures >= 3 {
				m.recover(s, samAddr)
				return
			}
		}
	}
}

func (m *Manager) recover(s *service, samAddr string) {
	m.mu.Lock()
	current := m.svc == s && !m.closed
	if current {
		m.svc = nil
		m.status = Status{Enabled: true, State: StateError, HealthStatus: "unavailable", Provider: s.provider}
	}
	m.mu.Unlock()
	if !current {
		return
	}
	m.publishBackend(nil)
	_ = closeService(s)
	delay := 5 * time.Second
	for {
		select {
		case <-m.ctx.Done():
			return
		case <-time.After(delay):
		}
		if err := m.start(m.ctx); err == nil {
			return
		}
		if delay < 5*time.Minute {
			delay *= 2
			if delay > 5*time.Minute {
				delay = 5 * time.Minute
			}
		}
	}
}

// Close stops the session and any app-owned i2pd process.
func (m *Manager) Close() error {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil
	}
	m.closed = true
	m.generation++
	m.cancel()
	s := m.svc
	m.svc = nil
	m.status = Status{State: StateDisabled, HealthStatus: "disabled", Provider: "none"}
	m.mu.Unlock()
	m.publishBackend(nil)
	if s == nil {
		return nil
	}
	return closeService(s)
}
func closeService(s *service) error {
	var first error
	if s.forward != nil {
		if err := s.forward.Close(); err != nil {
			first = err
		}
	}
	if s.control != nil {
		if err := s.control.Close(); err != nil && first == nil {
			first = err
		}
	}
	if s.backend != nil {
		if err := s.backend.Close(); err != nil && first == nil {
			first = err
		}
	}
	if s.cmd != nil {
		if err := stopI2PDAndReap(s.cmd, s.exited, s.pidPath, s.configPath); err != nil {
			first = errors.Join(first, fmt.Errorf("stop managed i2pd: %w", err))
		}
	}
	return first
}

func stopI2PDAndReap(cmd *exec.Cmd, exited <-chan struct{}, pidPath, configPath string) error {
	stopI2PD(cmd, exited)
	if pidPath == "" || configPath == "" {
		return nil
	}
	return reapStaleI2PD(pidPath, configPath)
}

func stopI2PD(cmd *exec.Cmd, exited <-chan struct{}) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	if runtime.GOOS != "windows" {
		_ = cmd.Process.Signal(syscall.SIGTERM)
	} else {
		_ = cmd.Process.Kill()
	}
	select {
	case <-exited:
	case <-time.After(10 * time.Second):
		_ = cmd.Process.Kill()
		select {
		case <-exited:
		case <-time.After(2 * time.Second):
		}
	}
}
func securePath(path string, mode os.FileMode) error {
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
		probe, e := os.CreateTemp(path, ".i2p-probe-")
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
	return nil, errors.New("no unused I2P backend port in 64000-64999")
}
func writeSecure(path string, b []byte) error {
	if err := os.WriteFile(path, b, 0600); err != nil {
		return err
	}
	return securePath(path, 0600)
}
func writeAtomicSecure(path string, b []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".site-keys-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer func() { _ = os.Remove(name) }()
	if err = tmp.Chmod(0600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err = tmp.Write(b); err != nil {
		_ = tmp.Close()
		return err
	}
	if err = tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err = tmp.Close(); err != nil {
		return err
	}
	if err = os.Rename(name, path); err != nil {
		return err
	}
	if err = securePath(path, 0600); err != nil {
		return err
	}
	if runtime.GOOS == "windows" {
		return nil
	}
	dir, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()
	return dir.Sync()
}
