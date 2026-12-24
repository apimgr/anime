package geoip

import (
	"context"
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
	maxDatabaseSize = 1 << 30
	geoIPMaxAge     = 21 * 24 * time.Hour
)

type databaseSpec struct {
	id           string
	name         string
	databaseType string
	probeIP      string
}

var databases = []databaseSpec{
	{id: "asn", name: "origin-asn.mmdb", databaseType: "ASN (compat=GeoLite2-ASN)", probeIP: "8.8.8.8"},
	{id: "country", name: "user-country.mmdb", databaseType: "Country (compat=GeoLite2-Country)", probeIP: "8.8.8.8"},
	{id: "city_ipv4", name: "dbip-city-ipv4.mmdb", databaseType: "city ipv4", probeIP: "8.8.8.8"},
	{id: "city_ipv6", name: "dbip-city-ipv6.mmdb", databaseType: "city ipv6", probeIP: "2001:4860:4860::8888"},
}

// CountryRecord matches the ip-location-db country database fields.
type CountryRecord struct {
	Country struct {
		ISOCode string `maxminddb:"iso_code"`
	} `maxminddb:"country"`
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

// Manager loads local ip-location-db readers and updates them from upstream release assets.
type Manager struct {
	mu                         sync.RWMutex
	directory                  string
	client                     *http.Client
	health                     map[string]string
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
	m.asn = readers["origin-asn.mmdb"]
	m.country = readers["user-country.mmdb"]
	m.city4 = readers["dbip-city-ipv4.mmdb"]
	m.city6 = readers["dbip-city-ipv6.mmdb"]
	m.health = datasetStatuses(m.directory, readers, time.Now())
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
		if err := validateDatabase(reader, spec.name); err != nil {
			openErrors = append(openErrors, spec.name+": invalid database")
			_ = reader.Close()
			continue
		}
		readers[spec.name] = reader
	}
	if requireAll && len(openErrors) > 0 {
		closeReaders(readers["origin-asn.mmdb"], readers["user-country.mmdb"], readers["dbip-city-ipv4.mmdb"], readers["dbip-city-ipv6.mmdb"])
		return nil, openErrors
	}
	return readers, openErrors
}

func validateDatabase(reader *maxminddb.Reader, filename string) error {
	var spec databaseSpec
	for _, candidate := range databases {
		if candidate.name == filename {
			spec = candidate
			break
		}
	}
	if spec.name == "" {
		return errors.New("unknown GeoIP database")
	}
	metadata := reader.Metadata
	now := uint(time.Now().Unix())
	if metadata.DatabaseType != spec.databaseType || metadata.BuildEpoch == 0 || metadata.BuildEpoch > now+24*60*60 || metadata.NodeCount == 0 || metadata.RecordSize < 24 || metadata.RecordSize > 32 {
		return errors.New("invalid GeoIP database metadata")
	}
	var record map[string]interface{}
	if err := reader.Lookup(net.ParseIP(spec.probeIP), &record); err != nil {
		return errors.New("GeoIP database probe failed")
	}
	return nil
}

func writeFreshnessMarker(directory, id string, updated time.Time) error {
	marker := id + ".last_updated"
	return os.WriteFile(filepath.Join(directory, marker), []byte(updated.UTC().Format(time.RFC3339)+"\n"), 0600)
}

func datasetStatuses(directory string, readers map[string]*maxminddb.Reader, now time.Time) map[string]string {
	statuses := make(map[string]string, len(databases))
	for _, spec := range databases {
		key := "geoip_" + spec.id
		if readers[spec.name] == nil {
			statuses[key] = "degraded"
			continue
		}
		stamp, err := os.ReadFile(filepath.Join(directory, spec.id+".last_updated"))
		updated, parseErr := time.Parse(time.RFC3339, strings.TrimSpace(string(stamp)))
		if err != nil || parseErr != nil || updated.After(now.Add(time.Minute)) || now.Sub(updated) > geoIPMaxAge {
			statuses[key] = "degraded"
			continue
		}
		statuses[key] = "ok"
	}
	return statuses
}

// HealthStatuses returns public-safe health states for each GeoIP database.
func (m *Manager) HealthStatuses() map[string]string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	readers := map[string]*maxminddb.Reader{
		"origin-asn.mmdb":     m.asn,
		"user-country.mmdb":   m.country,
		"dbip-city-ipv4.mmdb": m.city4,
		"dbip-city-ipv6.mmdb": m.city6,
	}
	statuses := datasetStatuses(m.directory, readers, time.Now())
	for key, status := range statuses {
		if status == "ok" && m.health[key] == "degraded" {
			statuses[key] = "degraded"
		}
	}
	return statuses
}

// Update downloads and validates the complete database set before swapping the
// live directory, keeping the previous set active if any step fails.
func (m *Manager) Update(ctx context.Context) error {
	updated := false
	defer func() {
		if !updated {
			m.mu.Lock()
			m.health = make(map[string]string, len(databases))
			for _, spec := range databases {
				m.health["geoip_"+spec.id] = "degraded"
			}
			m.mu.Unlock()
		}
	}()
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
		if err := writeFreshnessMarker(stage, spec.id, time.Now()); err != nil {
			return err
		}
	}
	readers, openErrors := openDatabaseSet(stage, true)
	if len(openErrors) > 0 {
		return fmt.Errorf("validate staged GeoIP set: %s", strings.Join(openErrors, "; "))
	}
	closeReaders(readers["origin-asn.mmdb"], readers["user-country.mmdb"], readers["dbip-city-ipv4.mmdb"], readers["dbip-city-ipv6.mmdb"])
	if err := m.swapDatabaseSet(stage); err != nil {
		return err
	}
	updated = true
	return nil
}

func (m *Manager) stageDatabase(ctx context.Context, stage, filename string) error {
	contents, err := m.fetch(ctx, latestURL+filename, maxDatabaseSize)
	if err != nil {
		return fmt.Errorf("download %s: %w", filename, err)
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
	if err := validateDatabase(reader, filename); err != nil {
		_ = reader.Close()
		return err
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
		closeReaders(readers["origin-asn.mmdb"], readers["user-country.mmdb"], readers["dbip-city-ipv4.mmdb"], readers["dbip-city-ipv6.mmdb"])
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
	m.asn = readers["origin-asn.mmdb"]
	m.country = readers["user-country.mmdb"]
	m.city4 = readers["dbip-city-ipv4.mmdb"]
	m.city6 = readers["dbip-city-ipv6.mmdb"]
	m.health = datasetStatuses(m.directory, readers, time.Now())
	if existed {
		if err := os.RemoveAll(backup); err != nil {
			return fmt.Errorf("GeoIP set was updated but previous set cleanup failed: %w", err)
		}
	}
	return nil
}

func (m *Manager) restoreReadersAfterFailedSwap() error {
	readers, openErrors := openDatabaseSet(m.directory, false)
	m.asn = readers["origin-asn.mmdb"]
	m.country = readers["user-country.mmdb"]
	m.city4 = readers["dbip-city-ipv4.mmdb"]
	m.city6 = readers["dbip-city-ipv6.mmdb"]
	m.health = datasetStatuses(m.directory, readers, time.Now())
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
	country, _ := m.CountryResult(ip)
	return country
}

// CountryResult distinguishes an unlocated public address from unavailable data.
func (m *Manager) CountryResult(ip net.IP) (string, bool) {
	if !publicIP(ip) {
		return "", false
	}
	m.mu.RLock()
	reader := m.country
	if reader == nil {
		m.mu.RUnlock()
		return "", false
	}
	var result CountryRecord
	err := reader.Lookup(ip, &result)
	m.mu.RUnlock()
	if err != nil {
		return "", false
	}
	return strings.ToUpper(result.Country.ISOCode), true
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
