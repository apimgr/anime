package geoip

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/oschwald/maxminddb-golang"
)

const (
	latestURL       = "https://github.com/sapics/ip-location-db/releases/download/latest/"
	checksumURL     = "https://github.com/sapics/ip-location-db/releases/download/checksum/"
	maxDatabaseSize = 1 << 30
)

type databaseSpec struct{ name string }

var databases = []databaseSpec{
	{name: "iptoasn-asn.mmdb"},
	{name: "iptoasn-country.mmdb"},
	{name: "dbip-city-ipv4.mmdb"},
	{name: "dbip-city-ipv6.mmdb"},
}

// CountryRecord matches the ip-location-db country database fields.
type CountryRecord struct {
	CountryCode string `maxminddb:"country_code"`
}

// ASNRecord matches the ip-location-db ASN database fields.
type ASNRecord struct {
	Number       uint   `maxminddb:"autonomous_system_number"`
	Organization string `maxminddb:"autonomous_system_organization"`
}

// CityRecord matches the custom DB-IP city database fields.
type CityRecord struct {
	City        string  `maxminddb:"city"`
	CountryCode string  `maxminddb:"country_code"`
	State1      string  `maxminddb:"state1"`
	State2      string  `maxminddb:"state2"`
	Postcode    string  `maxminddb:"postcode"`
	Latitude    float64 `maxminddb:"latitude"`
	Longitude   float64 `maxminddb:"longitude"`
	Timezone    string  `maxminddb:"timezone"`
}

// Manager loads local ip-location-db readers and updates them from the
// checksum-verified upstream release assets.
type Manager struct {
	mu                         sync.RWMutex
	directory                  string
	client                     *http.Client
	asn, country, city4, city6 *maxminddb.Reader
}

// New creates a fail-open GeoIP manager for the configured database directory.
func New(directory string) *Manager {
	return &Manager{directory: directory, client: &http.Client{Timeout: 2 * time.Minute}}
}

// Load opens any available databases; missing files are allowed so GeoIP
// failures never prevent server startup.
func (m *Manager) Load() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	readers, openErrors := openDatabaseSet(m.directory, false)
	closeReaders(m.asn, m.country, m.city4, m.city6)
	m.asn = readers["iptoasn-asn.mmdb"]
	m.country = readers["iptoasn-country.mmdb"]
	m.city4 = readers["dbip-city-ipv4.mmdb"]
	m.city6 = readers["dbip-city-ipv6.mmdb"]
	if len(openErrors) > 0 {
		return fmt.Errorf("open GeoIP databases: %s", strings.Join(openErrors, "; "))
	}
	return nil
}

func openDatabaseSet(directory string, requireAll bool) (map[string]*maxminddb.Reader, []string) {
	var openErrors []string
	readers := make(map[string]*maxminddb.Reader, len(databases))
	for _, spec := range databases {
		path := filepath.Join(directory, spec.name)
		reader, err := maxminddb.Open(path)
		if err != nil {
			if requireAll || !errors.Is(err, os.ErrNotExist) {
				openErrors = append(openErrors, spec.name+": "+err.Error())
			}
			continue
		}
		readers[spec.name] = reader
	}
	if readers["iptoasn-country.mmdb"] == nil {
		openErrors = append(openErrors, "country database is unavailable")
	}
	if requireAll && len(openErrors) > 0 {
		closeReaders(readers["iptoasn-asn.mmdb"], readers["iptoasn-country.mmdb"], readers["dbip-city-ipv4.mmdb"], readers["dbip-city-ipv6.mmdb"])
		return nil, openErrors
	}
	return readers, openErrors
}

// Update downloads and validates the complete database set before swapping the
// live directory, keeping the previous set active if any step fails.
func (m *Manager) Update(ctx context.Context) error {
	parent := filepath.Dir(m.directory)
	if err := os.MkdirAll(parent, 0700); err != nil {
		return fmt.Errorf("create GeoIP parent directory: %w", err)
	}
	stage, err := os.MkdirTemp(parent, ".geoip-stage-")
	if err != nil {
		return fmt.Errorf("create staged GeoIP set: %w", err)
	}
	defer func() { _ = os.RemoveAll(stage) }()
	if err := os.Chmod(stage, 0700); err != nil {
		return fmt.Errorf("secure staged GeoIP set: %w", err)
	}
	for _, spec := range databases {
		if err := m.stageDatabase(ctx, stage, spec.name); err != nil {
			return err
		}
	}
	readers, openErrors := openDatabaseSet(stage, true)
	if len(openErrors) > 0 {
		return fmt.Errorf("validate staged GeoIP set: %s", strings.Join(openErrors, "; "))
	}
	closeReaders(readers["iptoasn-asn.mmdb"], readers["iptoasn-country.mmdb"], readers["dbip-city-ipv4.mmdb"], readers["dbip-city-ipv6.mmdb"])
	return m.swapDatabaseSet(stage)
}

func (m *Manager) stageDatabase(ctx context.Context, stage, filename string) error {
	checksum, err := m.fetch(ctx, checksumURL+filename+".sha256", 4096)
	if err != nil {
		return fmt.Errorf("fetch %s checksum: %w", filename, err)
	}
	fields := strings.Fields(string(checksum))
	if len(fields) == 0 || len(fields[0]) != sha256.Size*2 {
		return fmt.Errorf("invalid checksum for %s", filename)
	}
	want, err := hex.DecodeString(fields[0])
	if err != nil {
		return fmt.Errorf("invalid checksum for %s", filename)
	}
	contents, err := m.fetch(ctx, latestURL+filename, maxDatabaseSize)
	if err != nil {
		return fmt.Errorf("download %s: %w", filename, err)
	}
	actual := sha256.Sum256(contents)
	if !equalBytes(actual[:], want) {
		return fmt.Errorf("checksum mismatch for %s", filename)
	}
	temp, err := os.OpenFile(filepath.Join(stage, filename), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return fmt.Errorf("create staged GeoIP database: %w", err)
	}
	if err := temp.Chmod(0600); err != nil {
		_ = temp.Close()
		return err
	}
	if _, err := temp.Write(contents); err != nil {
		_ = temp.Close()
		return fmt.Errorf("write staged GeoIP database: %w", err)
	}
	if err := temp.Sync(); err != nil {
		_ = temp.Close()
		return fmt.Errorf("sync staged GeoIP database: %w", err)
	}
	if err := temp.Close(); err != nil {
		return err
	}
	reader, err := maxminddb.Open(filepath.Join(stage, filename))
	if err != nil {
		return fmt.Errorf("validate staged GeoIP database: %w", err)
	}
	if err := reader.Close(); err != nil {
		return err
	}
	return nil
}

func (m *Manager) swapDatabaseSet(stage string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if info, err := os.Lstat(m.directory); err == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return fmt.Errorf("GeoIP destination %q is not a directory", m.directory)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("inspect GeoIP destination: %w", err)
	}
	oldReaders := []*maxminddb.Reader{m.asn, m.country, m.city4, m.city6}
	closeReaders(oldReaders...)
	m.asn, m.country, m.city4, m.city6 = nil, nil, nil, nil
	backup, err := unusedGeoIPSibling(m.directory)
	if err != nil {
		if restoreErr := m.restoreReadersAfterFailedSwap(); restoreErr != nil {
			return fmt.Errorf("prepare GeoIP set swap: %w; reopen previous set: %v", err, restoreErr)
		}
		return err
	}
	existed := false
	if _, err := os.Lstat(m.directory); err == nil {
		if err := os.Rename(m.directory, backup); err != nil {
			if restoreErr := m.restoreReadersAfterFailedSwap(); restoreErr != nil {
				return fmt.Errorf("stage previous GeoIP set: %w; reopen previous set: %v", err, restoreErr)
			}
			return fmt.Errorf("stage previous GeoIP set: %w", err)
		}
		existed = true
	} else if !errors.Is(err, os.ErrNotExist) {
		if restoreErr := m.restoreReadersAfterFailedSwap(); restoreErr != nil {
			return fmt.Errorf("inspect previous GeoIP set: %w; reopen previous set: %v", err, restoreErr)
		}
		return fmt.Errorf("inspect previous GeoIP set: %w", err)
	}
	if err := os.Rename(stage, m.directory); err != nil {
		if existed {
			if rollbackErr := os.Rename(backup, m.directory); rollbackErr != nil {
				return fmt.Errorf("publish GeoIP set: %w; restore previous set: %v", err, rollbackErr)
			}
		}
		if restoreErr := m.restoreReadersAfterFailedSwap(); restoreErr != nil {
			return fmt.Errorf("publish GeoIP set: %w; reopen previous set: %v", err, restoreErr)
		}
		return fmt.Errorf("publish GeoIP set: %w", err)
	}
	readers, openErrors := openDatabaseSet(m.directory, true)
	if len(openErrors) > 0 {
		closeReaders(readers["iptoasn-asn.mmdb"], readers["iptoasn-country.mmdb"], readers["dbip-city-ipv4.mmdb"], readers["dbip-city-ipv6.mmdb"])
		if removeErr := os.RemoveAll(m.directory); removeErr != nil {
			return fmt.Errorf("remove invalid published GeoIP set: %w", removeErr)
		}
		if existed {
			if rollbackErr := os.Rename(backup, m.directory); rollbackErr != nil {
				return fmt.Errorf("open new GeoIP set: %s; restore previous set: %w", strings.Join(openErrors, "; "), rollbackErr)
			}
		}
		if restoreErr := m.restoreReadersAfterFailedSwap(); restoreErr != nil {
			return fmt.Errorf("open new GeoIP set: %s; reopen previous set: %v", strings.Join(openErrors, "; "), restoreErr)
		}
		return fmt.Errorf("open new GeoIP set: %s", strings.Join(openErrors, "; "))
	}
	m.asn = readers["iptoasn-asn.mmdb"]
	m.country = readers["iptoasn-country.mmdb"]
	m.city4 = readers["dbip-city-ipv4.mmdb"]
	m.city6 = readers["dbip-city-ipv6.mmdb"]
	if existed {
		if err := os.RemoveAll(backup); err != nil {
			return fmt.Errorf("GeoIP set was updated but previous set cleanup failed: %w", err)
		}
	}
	return nil
}

func (m *Manager) restoreReadersAfterFailedSwap() error {
	readers, openErrors := openDatabaseSet(m.directory, false)
	m.asn = readers["iptoasn-asn.mmdb"]
	m.country = readers["iptoasn-country.mmdb"]
	m.city4 = readers["dbip-city-ipv4.mmdb"]
	m.city6 = readers["dbip-city-ipv6.mmdb"]
	if len(openErrors) > 0 {
		return fmt.Errorf("%s", strings.Join(openErrors, "; "))
	}
	return nil
}

func unusedGeoIPSibling(directory string) (string, error) {
	path, err := os.MkdirTemp(filepath.Dir(directory), ".geoip-previous-")
	if err != nil {
		return "", err
	}
	if err := os.Remove(path); err != nil {
		return "", err
	}
	return path, nil
}

func (m *Manager) fetch(ctx context.Context, target string, limit int64) ([]byte, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, err
	}
	response, err := m.client.Do(request)
	if err != nil {
		return nil, err
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("upstream returned HTTP %d", response.StatusCode)
	}
	contents, err := io.ReadAll(io.LimitReader(response.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(contents)) > limit {
		return nil, errors.New("upstream response exceeds size limit")
	}
	return contents, nil
}

// Country returns the ISO alpha-2 country code. Internal IP addresses are
// deliberately not looked up; unavailable data returns an empty code.
func (m *Manager) Country(ip net.IP) string {
	if !publicIP(ip) {
		return ""
	}
	m.mu.RLock()
	reader := m.country
	if reader == nil {
		m.mu.RUnlock()
		return ""
	}
	var result CountryRecord
	err := reader.Lookup(ip, &result)
	m.mu.RUnlock()
	if err != nil {
		return ""
	}
	return strings.ToUpper(result.CountryCode)
}

// ASN returns the upstream autonomous system number and organization name.
func (m *Manager) ASN(ip net.IP) (ASNRecord, bool) {
	if !publicIP(ip) {
		return ASNRecord{}, false
	}
	m.mu.RLock()
	reader := m.asn
	if reader == nil {
		m.mu.RUnlock()
		return ASNRecord{}, false
	}
	var result ASNRecord
	err := reader.Lookup(ip, &result)
	m.mu.RUnlock()
	if err != nil {
		return ASNRecord{}, false
	}
	return result, true
}

// City returns the DB-IP city record from the IPv4 or IPv6 database.
func (m *Manager) City(ip net.IP) (CityRecord, bool) {
	if !publicIP(ip) {
		return CityRecord{}, false
	}
	m.mu.RLock()
	reader := m.city6
	if ip.To4() != nil {
		reader = m.city4
	}
	if reader == nil {
		m.mu.RUnlock()
		return CityRecord{}, false
	}
	var result CityRecord
	err := reader.Lookup(ip, &result)
	m.mu.RUnlock()
	if err != nil {
		return CityRecord{}, false
	}
	return result, true
}

// Denied reports a country policy denial. Allow lists take precedence; an
// empty or unavailable lookup always fails open.
func (m *Manager) Denied(ip net.IP, deny, allow []string) bool {
	if !publicIP(ip) || (len(deny) == 0 && len(allow) == 0) {
		return false
	}
	country := m.Country(ip)
	if country == "" {
		return false
	}
	if len(allow) > 0 {
		return !containsCountry(allow, country)
	}
	return containsCountry(deny, country)
}

func containsCountry(countries []string, country string) bool {
	for _, value := range countries {
		if strings.EqualFold(strings.TrimSpace(value), country) {
			return true
		}
	}
	return false
}

func publicIP(ip net.IP) bool {
	return ip != nil && ip.IsGlobalUnicast() && !ip.IsPrivate() && !ip.IsLoopback() && !ip.IsLinkLocalUnicast() && !ip.IsLinkLocalMulticast() && !ip.IsUnspecified()
}

func closeReaders(readers ...*maxminddb.Reader) {
	for _, reader := range readers {
		if reader != nil {
			_ = reader.Close()
		}
	}
}

func equalBytes(left, right []byte) bool {
	if len(left) != len(right) {
		return false
	}
	var result byte
	for index := range left {
		result |= left[index] ^ right[index]
	}
	return result == 0
}
