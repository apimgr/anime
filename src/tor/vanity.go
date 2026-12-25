package tor

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cretz/bine/torutil"
	bineed25519 "github.com/cretz/bine/torutil/ed25519"
)

// VanityStatus describes the current in-process search and persisted candidates.
type VanityStatus struct {
	State          string   `json:"state"`
	Prefix         string   `json:"prefix,omitempty"`
	Workers        int      `json:"workers,omitempty"`
	Attempts       uint64   `json:"attempts,omitempty"`
	Rate           float64  `json:"rate,omitempty"`
	ElapsedSeconds float64  `json:"elapsed_seconds,omitempty"`
	Candidates     []string `json:"candidates,omitempty"`
}

type vanitySearch struct {
	mu       sync.RWMutex
	prefix   string
	workers  int
	attempts atomic.Uint64
	started  time.Time
	cancel   context.CancelFunc
	done     atomic.Bool
}

func (v *vanitySearch) snapshot(candidates []string) VanityStatus {
	if v == nil {
		if len(candidates) > 0 {
			return VanityStatus{State: "found", Candidates: candidates}
		}
		return VanityStatus{State: "idle"}
	}
	v.mu.RLock()
	defer v.mu.RUnlock()
	elapsed := time.Since(v.started).Seconds()
	rate := float64(0)
	if elapsed > 0 {
		rate = float64(v.attempts.Load()) / elapsed
	}
	state := "running"
	if v.done.Load() {
		state = "found"
	}
	return VanityStatus{State: state, Prefix: v.prefix, Workers: v.workers, Attempts: v.attempts.Load(), Rate: rate, ElapsedSeconds: elapsed, Candidates: candidates}
}

// StartVanity begins one bounded-worker v3 onion address search.
func (m *Manager) StartVanity(prefix string, workers int) error {
	if len(prefix) < 1 || len(prefix) > 6 {
		return errors.New("prefix must be 1-6 lowercase base32 characters")
	}
	for _, char := range prefix {
		if !strings.ContainsRune("abcdefghijklmnopqrstuvwxyz234567", char) {
			return errors.New("prefix must be 1-6 lowercase base32 characters")
		}
	}
	maxWorkers := runtime.NumCPU()
	if workers == 0 {
		workers = maxWorkers - 1
		if workers < 1 {
			workers = 1
		}
	}
	if workers < 1 || workers > maxWorkers {
		return fmt.Errorf("workers must be 1-%d", maxWorkers)
	}
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return errors.New("tor manager is closed")
	}
	if m.vanity != nil && !m.vanity.done.Load() {
		runningPrefix := m.vanity.prefix
		m.mu.Unlock()
		return fmt.Errorf("vanity search for %q is already running", runningPrefix)
	}
	ctx, cancel := context.WithCancel(m.ctx)
	search := &vanitySearch{prefix: prefix, workers: workers, started: time.Now(), cancel: cancel}
	m.vanity = search
	m.mu.Unlock()
	for worker := 0; worker < workers; worker++ {
		go m.runVanityWorker(ctx, search)
	}
	return nil
}

func (m *Manager) runVanityWorker(ctx context.Context, search *vanitySearch) {
	for ctx.Err() == nil {
		key, err := bineed25519.GenerateKey(rand.Reader)
		if err != nil {
			return
		}
		search.attempts.Add(1)
		address := torutil.OnionServiceIDFromV3PublicKey(key.PublicKey()) + ".onion"
		if !strings.HasPrefix(strings.TrimSuffix(address, ".onion"), search.prefix) {
			continue
		}
		if err := m.writeCandidate(address, key.PrivateKey(), key.PublicKey()); err != nil {
			return
		}
		m.mu.Lock()
		if m.vanity == search {
			search.done.Store(true)
			search.cancel()
		}
		m.mu.Unlock()
		return
	}
}

func (m *Manager) writeCandidate(address string, secret, public []byte) error {
	root := filepath.Join(m.paths.Data, "tor", "vanity")
	if err := os.MkdirAll(root, 0700); err != nil {
		return err
	}
	if err := os.Chmod(root, 0700); err != nil {
		return err
	}
	temporary, err := os.MkdirTemp(root, ".candidate-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(temporary) }()
	files := map[string][]byte{
		"hs_ed25519_secret_key": append([]byte("== ed25519v1-secret: type0 ==\x00"), secret...),
		"hs_ed25519_public_key": append([]byte("== ed25519v1-public: type0 ==\x00"), public...),
		"hostname":              []byte(address + "\n"),
	}
	for name, data := range files {
		if err := os.WriteFile(filepath.Join(temporary, name), data, 0600); err != nil {
			return err
		}
		if err := os.Chmod(filepath.Join(temporary, name), 0600); err != nil {
			return err
		}
	}
	if err := os.Chmod(temporary, 0700); err != nil {
		return err
	}
	return os.Rename(temporary, filepath.Join(root, address))
}

// StopVanity cancels the active search while preserving candidates.
func (m *Manager) StopVanity() bool {
	m.mu.Lock()
	search := m.vanity
	if search != nil && !search.done.Load() {
		search.cancel()
		m.vanity = nil
	} else {
		search = nil
	}
	m.mu.Unlock()
	return search != nil
}

// ApplyVanity installs the only candidate matching addressPrefix and verifies the restarted hostname.
func (m *Manager) ApplyVanity(addressPrefix string) (string, error) {
	candidates := m.candidateAddresses()
	matches := make([]string, 0, len(candidates))
	for _, candidate := range candidates {
		if addressPrefix == "" || strings.HasPrefix(candidate, addressPrefix) {
			matches = append(matches, candidate)
		}
	}
	if len(matches) == 0 {
		return "", fmt.Errorf("no vanity candidate matches %q", addressPrefix)
	}
	if len(matches) > 1 {
		return "", fmt.Errorf("ambiguous vanity candidate prefix %q", addressPrefix)
	}
	if err := m.replaceIdentity(filepath.Join(m.paths.Data, "tor", "vanity", matches[0])); err != nil {
		return "", err
	}
	return matches[0], nil
}

// ImportKeys validates and installs an existing Tor v3 key directory.
func (m *Manager) ImportKeys(source string) (string, error) {
	if !filepath.IsAbs(source) {
		return "", errors.New("key directory path must be absolute")
	}
	address, _, _, err := readKeyDirectory(source)
	if err != nil {
		return "", err
	}
	if err := m.replaceIdentity(source); err != nil {
		return "", err
	}
	return address, nil
}

func (m *Manager) replaceIdentity(source string) error {
	address, secret, public, err := readKeyDirectory(source)
	if err != nil {
		return err
	}
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return errors.New("tor manager is closed")
	}
	svc := m.svc
	m.svc = nil
	m.backend = nil
	m.generation++
	m.status = Status{Enabled: true, State: "starting"}
	m.mu.Unlock()
	if svc != nil {
		if err := stop(svc.cmd, svc.exited, svc.ctrl); err != nil {
			return fmt.Errorf("stop Tor before replacing identity: %w", err)
		}
		_ = svc.listener.Close()
	}
	m.publishBackend(nil)
	destination := filepath.Join(m.paths.Data, "tor", "site")
	if err := os.RemoveAll(destination); err != nil {
		return fmt.Errorf("replace tor identity: remove old onion identity: %w", err)
	}
	if err := os.MkdirAll(destination, 0700); err != nil {
		return fmt.Errorf("replace tor identity: create site directory: %w", err)
	}
	if err := os.Chmod(destination, 0700); err != nil {
		return fmt.Errorf("replace tor identity: secure site directory: %w", err)
	}
	for name, data := range map[string][]byte{"hs_ed25519_secret_key": secret, "hs_ed25519_public_key": public, "hostname": []byte(address + "\n")} {
		if err := os.WriteFile(filepath.Join(destination, name), data, 0600); err != nil {
			return fmt.Errorf("replace tor identity: write %s: %w", name, err)
		}
		if err := os.Chmod(filepath.Join(destination, name), 0600); err != nil {
			return fmt.Errorf("replace tor identity: secure %s: %w", name, err)
		}
	}
	if err := m.start(m.ctx); err != nil {
		return fmt.Errorf("restart tor with replacement identity: %w", err)
	}
	if got := m.OnionAddress(); got != address {
		return fmt.Errorf("tor hostname mismatch after restart: got %s, want %s", got, address)
	}
	vanityRoot := filepath.Join(m.paths.Data, "tor", "vanity")
	if strings.HasPrefix(source, vanityRoot+string(os.PathSeparator)) {
		if err := os.RemoveAll(source); err != nil {
			return fmt.Errorf("replace tor identity: remove applied vanity candidate: %w", err)
		}
	}
	return nil
}

func readKeyDirectory(directory string) (string, []byte, []byte, error) {
	secretFile, err := os.ReadFile(filepath.Join(directory, "hs_ed25519_secret_key"))
	if err != nil {
		return "", nil, nil, fmt.Errorf("read tor secret key: %w", err)
	}
	publicFile, err := os.ReadFile(filepath.Join(directory, "hs_ed25519_public_key"))
	if err != nil {
		return "", nil, nil, fmt.Errorf("read tor public key: %w", err)
	}
	const secretHeader = "== ed25519v1-secret: type0 ==\x00"
	const publicHeader = "== ed25519v1-public: type0 ==\x00"
	if !strings.HasPrefix(string(secretFile), secretHeader) || len(secretFile) != len(secretHeader)+bineed25519.PrivateKeySize || !strings.HasPrefix(string(publicFile), publicHeader) || len(publicFile) != len(publicHeader)+bineed25519.PublicKeySize {
		return "", nil, nil, errors.New("tor v3 key files are malformed")
	}
	secret := append([]byte(nil), secretFile[len(secretHeader):]...)
	public := append([]byte(nil), publicFile[len(publicHeader):]...)
	if string(bineed25519.PrivateKey(secret).PublicKey()) != string(public) {
		return "", nil, nil, errors.New("tor v3 public and private keys do not match")
	}
	address := torutil.OnionServiceIDFromV3PublicKey(bineed25519.PublicKey(public)) + ".onion"
	hostname, err := os.ReadFile(filepath.Join(directory, "hostname"))
	if err != nil {
		return "", nil, nil, fmt.Errorf("read tor hostname: %w", err)
	}
	if strings.TrimSpace(string(hostname)) != address {
		return "", nil, nil, errors.New("tor v3 hostname does not match key files")
	}
	return address, secretFile, publicFile, nil
}

func (m *Manager) candidateAddresses() []string {
	dir := filepath.Join(m.paths.Data, "tor", "vanity")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	addresses := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() && strings.HasSuffix(entry.Name(), ".onion") {
			addresses = append(addresses, entry.Name())
		}
	}
	sort.Strings(addresses)
	return addresses
}
