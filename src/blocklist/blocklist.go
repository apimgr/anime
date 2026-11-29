// Package blocklist downloads, validates and serves operator-configured blocklists.
package blocklist

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/apimgr/anime/src/config"
	"golang.org/x/net/idna"
	"golang.org/x/net/publicsuffix"
)

const maxSourceBytes = 32 << 20
const maxSourceAge = 72 * time.Hour

const fireholID = "firehol_level1"
const fireholURL = "https://raw.githubusercontent.com/firehol/blocklist-ipsets/master/firehol_level1.netset"

type source struct{ id, kind, url string }

// SourceStatus reports the last known state of one source.
type SourceStatus struct {
	ID          string    `json:"id"`
	State       string    `json:"state"`
	Count       int       `json:"count"`
	LastUpdated time.Time `json:"last_updated,omitempty"`
	Skipped     int       `json:"skipped"`
}

type loadedSource struct {
	ips     []netip.Prefix
	domains []string
	status  SourceStatus
}

// Manager loads local data at startup and atomically replaces it after a valid update.
type Manager struct {
	mu        sync.RWMutex
	updateMu  sync.Mutex
	directory string
	sources   []source
	loaded    map[string]loadedSource
	client    *http.Client
}

// NewManager creates a manager and loads any previously downloaded sources.
func NewManager(directory string, settings config.BlocklistsConfig) (*Manager, error) {
	if strings.TrimSpace(directory) == "" {
		return nil, errors.New("blocklist directory is required")
	}
	m := &Manager{directory: directory, loaded: make(map[string]loadedSource), client: &http.Client{Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	m.sources = append(m.sources, source{id: fireholID, kind: "ip", url: fireholURL})
	if settings.Enabled {
		for _, item := range settings.ExtraSources {
			if item.Enabled != nil && !*item.Enabled {
				continue
			}
			m.sources = append(m.sources, source{id: item.ID, kind: item.Type, url: item.URL})
		}
	}
	if err := os.MkdirAll(directory, 0700); err != nil {
		return nil, fmt.Errorf("create blocklist directory: %w", err)
	}
	for _, item := range m.sources {
		m.loadCached(item)
	}
	return m, nil
}

// Update downloads all enabled sources; failures leave each last-good copy active.
func (m *Manager) Update(ctx context.Context) error {
	if m == nil {
		return errors.New("blocklist manager is unavailable")
	}
	m.updateMu.Lock()
	defer m.updateMu.Unlock()
	updated := make(map[string]loadedSource, len(m.sources))
	contentsByID := make(map[string][]byte, len(m.sources))
	for _, item := range m.sources {
		contents, err := m.download(ctx, item.url)
		if err != nil {
			m.markAllFailures()
			return fmt.Errorf("download blocklist %s: %w", item.id, err)
		}
		parsed, err := parseSource(item, contents, time.Now().UTC())
		if err != nil {
			m.markAllFailures()
			return fmt.Errorf("validate blocklist %s: %w", item.id, err)
		}
		updated[item.id], contentsByID[item.id] = parsed, contents
	}
	if err := m.persistDirectory(contentsByID); err != nil {
		m.markAllFailures()
		return err
	}
	updatedAt := time.Now().UTC()
	m.mu.Lock()
	for id, value := range updated {
		value.status.LastUpdated = updatedAt
		m.loaded[id] = value
	}
	m.mu.Unlock()
	return nil
}

func (m *Manager) download(ctx context.Context, address string) ([]byte, error) {
	parsed, err := url.Parse(address)
	if err != nil || parsed.Scheme != "https" || parsed.Hostname() == "" || parsed.User != nil {
		return nil, errors.New("blocklist source URL must use HTTPS")
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, parsed.String(), nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("User-Agent", "anime-blocklist-updater")
	response, err := m.client.Do(request)
	if err != nil {
		return nil, err
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("source returned HTTP %d", response.StatusCode)
	}
	contents, err := io.ReadAll(io.LimitReader(response.Body, maxSourceBytes+1))
	if err != nil {
		return nil, err
	}
	if len(contents) == 0 || len(contents) > maxSourceBytes {
		return nil, errors.New("blocklist source is empty or exceeds size limit")
	}
	return contents, nil
}

func parseSource(item source, contents []byte, updated time.Time) (loadedSource, error) {
	parsed := loadedSource{status: SourceStatus{ID: item.id, State: "healthy", LastUpdated: updated}}
	scanner := bufio.NewScanner(strings.NewReader(string(contents)))
	scanner.Buffer(make([]byte, 4096), 1<<20)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		if index := strings.IndexAny(line, " \t;"); index >= 0 {
			line = strings.TrimSpace(line[:index])
		}
		if line == "" {
			continue
		}
		if item.kind == "ip" {
			prefix, err := parsePrefix(line)
			if err != nil {
				parsed.status.Skipped++
				continue
			}
			if unsafePrefix(prefix) {
				parsed.status.Skipped++
				continue
			}
			parsed.ips = append(parsed.ips, prefix)
		} else {
			domain, err := normalizeDomain(line)
			if err != nil {
				parsed.status.Skipped++
				continue
			}
			parsed.domains = append(parsed.domains, domain)
		}
	}
	if err := scanner.Err(); err != nil {
		return loadedSource{}, err
	}
	if len(parsed.ips)+len(parsed.domains) == 0 {
		return loadedSource{}, errors.New("blocklist source contains no valid entries")
	}
	parsed.status.Count = len(parsed.ips) + len(parsed.domains)
	sort.Slice(parsed.ips, func(i, j int) bool { return parsed.ips[i].String() < parsed.ips[j].String() })
	sort.Strings(parsed.domains)
	return parsed, nil
}

func parsePrefix(value string) (netip.Prefix, error) {
	if prefix, err := netip.ParsePrefix(value); err == nil {
		return prefix.Masked(), nil
	}
	address, err := netip.ParseAddr(value)
	if err != nil {
		return netip.Prefix{}, err
	}
	return netip.PrefixFrom(address, address.BitLen()), nil
}

var trustedPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("10.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"), netip.MustParsePrefix("127.0.0.0/8"), netip.MustParsePrefix("169.254.0.0/16"), netip.MustParsePrefix("172.16.0.0/12"), netip.MustParsePrefix("192.168.0.0/16"),
	netip.MustParsePrefix("::1/128"), netip.MustParsePrefix("fc00::/7"), netip.MustParsePrefix("fe80::/10"),
}

func unsafePrefix(candidate netip.Prefix) bool {
	for _, trusted := range trustedPrefixes {
		if candidate.Overlaps(trusted) {
			return true
		}
	}
	return false
}

func normalizeDomain(value string) (string, error) {
	value = strings.TrimSpace(value)
	wildcard := strings.HasPrefix(value, "*.")
	if wildcard {
		value = strings.TrimPrefix(value, "*.")
	}
	value = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(value)), ".")
	if value == "" || strings.ContainsAny(value, "/:@[]") {
		return "", errors.New("invalid domain")
	}
	ascii, err := idna.Lookup.ToASCII(value)
	if err != nil || ascii == "" {
		return "", errors.New("invalid domain")
	}
	if wildcard {
		suffix, _ := publicsuffix.PublicSuffix(ascii)
		if suffix == ascii {
			return "", errors.New("wildcard over public suffix is not allowed")
		}
		return "*." + ascii, nil
	}
	return ascii, nil
}

func (m *Manager) persistDirectory(contents map[string][]byte) error {
	parent := filepath.Dir(m.directory)
	if err := os.MkdirAll(parent, 0700); err != nil {
		return err
	}
	temp, err := os.MkdirTemp(parent, ".blocklists-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(temp) }()
	for id, data := range contents {
		path := filepath.Join(temp, id+".txt")
		if err := os.WriteFile(path, data, 0600); err != nil {
			return err
		}
	}
	if err := os.WriteFile(filepath.Join(temp, ".last_updated"), []byte(time.Now().UTC().Format(time.RFC3339)+"\n"), 0600); err != nil {
		return err
	}
	old := m.directory + ".old-" + time.Now().UTC().Format("20060102T150405.000000000")
	if err := os.Rename(m.directory, old); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.Rename(temp, m.directory); err != nil {
		if restoreErr := os.Rename(old, m.directory); restoreErr != nil {
			return fmt.Errorf("replace blocklist directory: %v (restore previous directory: %w)", err, restoreErr)
		}
		return err
	}
	return os.RemoveAll(old)
}

func (m *Manager) loadCached(item source) {
	contents, err := os.ReadFile(filepath.Join(m.directory, item.id+".txt"))
	if err != nil {
		m.loaded[item.id] = loadedSource{status: SourceStatus{ID: item.id, State: "error"}}
		return
	}
	info, err := os.Stat(filepath.Join(m.directory, ".last_updated"))
	if err != nil {
		m.loaded[item.id] = loadedSource{status: SourceStatus{ID: item.id, State: "degraded"}}
		return
	}
	updated := info.ModTime().UTC()
	parsed, err := parseSource(item, contents, updated)
	if err != nil {
		m.loaded[item.id] = loadedSource{status: SourceStatus{ID: item.id, State: "error"}}
		return
	}
	if time.Since(updated) > maxSourceAge {
		parsed.status.State = "degraded"
	}
	m.loaded[item.id] = parsed
}

func (m *Manager) markFailure(id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	current := m.loaded[id]
	current.status.ID = id
	if current.status.Count == 0 {
		current.status.State = "error"
	} else {
		current.status.State = "degraded"
	}
	m.loaded[id] = current
}

func (m *Manager) markAllFailures() {
	for _, item := range m.sources {
		m.markFailure(item.id)
	}
}

// DenyIP reports whether the address belongs to an active IP source.
func (m *Manager) DenyIP(address netip.Addr) (string, bool) {
	if m == nil || !address.IsValid() {
		return "", false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	for id, loaded := range m.loaded {
		for _, prefix := range loaded.ips {
			if prefix.Contains(address) {
				return id, true
			}
		}
	}
	return "", false
}

// DenyDomain reports a domain match at a label boundary.
func (m *Manager) DenyDomain(value string) (string, bool) {
	if m == nil {
		return "", false
	}
	domain, err := normalizeRequestDomain(value)
	if err != nil {
		return "", false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	for id, loaded := range m.loaded {
		for _, entry := range loaded.domains {
			if entry == domain || (strings.HasPrefix(entry, "*.") && strings.HasSuffix(domain, "."+strings.TrimPrefix(entry, "*.")) && domain != strings.TrimPrefix(entry, "*.")) {
				return id, true
			}
		}
	}
	return "", false
}

func normalizeRequestDomain(value string) (string, error) {
	if parsed, err := url.Parse(value); err == nil && parsed.Hostname() != "" {
		value = parsed.Hostname()
	}
	value = strings.TrimSpace(value)
	if host, _, err := net.SplitHostPort(value); err == nil {
		value = host
	}
	if address, err := netip.ParseAddr(value); err == nil {
		return address.String(), nil
	}
	return normalizeDomain(value)
}

// Status returns the per-source health checks in deterministic order.
func (m *Manager) Status() []SourceStatus {
	if m == nil {
		return nil
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	statuses := make([]SourceStatus, 0, len(m.loaded))
	for _, value := range m.loaded {
		status := value.status
		if status.Count > 0 && (status.LastUpdated.IsZero() || time.Since(status.LastUpdated) > maxSourceAge) {
			status.State = "degraded"
		}
		statuses = append(statuses, status)
	}
	sort.Slice(statuses, func(i, j int) bool { return statuses[i].ID < statuses[j].ID })
	return statuses
}
