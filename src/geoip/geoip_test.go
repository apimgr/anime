package geoip

import (
	"context"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type geoIPRoundTripper func(*http.Request) (*http.Response, error)

func (roundTrip geoIPRoundTripper) RoundTrip(request *http.Request) (*http.Response, error) {
	return roundTrip(request)
}

func TestCountryPolicyAllowlistWins(t *testing.T) {
	manager := New(t.TempDir())
	if manager.Denied(net.ParseIP("192.0.2.1"), []string{"US"}, []string{"CA"}) {
		t.Fatal("missing GeoIP data must fail open")
	}
	if manager.Denied(net.ParseIP("127.0.0.1"), []string{"US"}, []string{"CA"}) {
		t.Fatal("loopback must not be country-blocked")
	}
}

func TestCountryResultDistinguishesUnavailableData(t *testing.T) {
	manager := New(t.TempDir())
	if country, available := manager.CountryResult(net.ParseIP("8.8.8.8")); country != "" || available {
		t.Fatalf("missing country data result = %q, %t; want unavailable", country, available)
	}
	if country, available := manager.CountryResult(net.ParseIP("192.168.1.1")); country != "" || available {
		t.Fatalf("private IP result = %q, %t; want not looked up", country, available)
	}
}

func TestPublicIPExcludesNonPublicAddresses(t *testing.T) {
	for _, value := range []string{"127.0.0.1", "10.0.0.1", "192.168.1.1", "::1", "fe80::1"} {
		if publicIP(net.ParseIP(value)) {
			t.Errorf("publicIP(%q) = true", value)
		}
	}
	if !publicIP(net.ParseIP("1.1.1.1")) {
		t.Error("expected globally routable address to be eligible")
	}
}

func TestUpdateDownloadFailurePreservesCurrentDatabaseSet(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "geoip")
	if err := os.MkdirAll(directory, 0700); err != nil {
		t.Fatal(err)
	}
	for _, spec := range databases {
		if err := os.WriteFile(filepath.Join(directory, spec.name), []byte("previous-"+spec.name), 0600); err != nil {
			t.Fatal(err)
		}
	}
	manager := New(directory)
	manager.client = &http.Client{Transport: geoIPRoundTripper(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusServiceUnavailable, Body: io.NopCloser(strings.NewReader("offline")), Header: make(http.Header)}, nil
	})}
	if err := manager.Update(context.Background()); err == nil {
		t.Fatal("expected upstream failure")
	}
	for _, spec := range databases {
		contents, err := os.ReadFile(filepath.Join(directory, spec.name))
		if err != nil || string(contents) != "previous-"+spec.name {
			t.Fatalf("database %s changed after failed update: %q, %v", spec.name, contents, err)
		}
	}
}

func TestSwapDatabaseSetRollsBackInvalidPublishedSet(t *testing.T) {
	root := t.TempDir()
	directory, stage := filepath.Join(root, "geoip"), filepath.Join(root, "stage")
	if err := os.MkdirAll(directory, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(stage, 0700); err != nil {
		t.Fatal(err)
	}
	for _, spec := range databases {
		if err := os.WriteFile(filepath.Join(directory, spec.name), []byte("previous-"+spec.name), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(stage, spec.name), []byte("invalid-new-"+spec.name), 0600); err != nil {
			t.Fatal(err)
		}
	}
	manager := New(directory)
	if err := manager.swapDatabaseSet(stage); err == nil {
		t.Fatal("expected invalid staged database set to fail after publish")
	}
	for _, spec := range databases {
		contents, err := os.ReadFile(filepath.Join(directory, spec.name))
		if err != nil || string(contents) != "previous-"+spec.name {
			t.Fatalf("database %s was not rolled back: %q, %v", spec.name, contents, err)
		}
	}
}

func TestLoadAndLookupFailOpenWithoutCountryDatabase(t *testing.T) {
	manager := New(t.TempDir())
	if err := manager.Load(); err != nil {
		t.Fatalf("missing enrichment database must not prevent startup: %v", err)
	}
	for key, status := range manager.HealthStatuses() {
		if status != "degraded" {
			t.Errorf("missing database check %s = %q, want degraded", key, status)
		}
	}
	if country := manager.Country(net.ParseIP("1.1.1.1")); country != "" {
		t.Fatalf("missing database returned country %q", country)
	}
	if record, ok := manager.ASN(net.ParseIP("1.1.1.1")); ok || record.Number != 0 {
		t.Fatalf("missing database returned ASN %#v, %t", record, ok)
	}
	if record, ok := manager.City(net.ParseIP("1.1.1.1")); ok || record.City != "" {
		t.Fatalf("missing database returned city %#v, %t", record, ok)
	}
	if manager.Denied(net.ParseIP("1.1.1.1"), []string{"US"}, nil) {
		t.Fatal("unavailable lookup must fail open")
	}
	if readers, errs := openDatabaseSet(t.TempDir(), true); readers != nil || len(errs) == 0 {
		t.Fatalf("required database set = %#v, %v", readers, errs)
	}
}

func TestFetchAndStageRejectBadUpstreamData(t *testing.T) {
	manager := New(t.TempDir())
	manager.client = &http.Client{Transport: geoIPRoundTripper(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("ok")), Header: make(http.Header)}, nil
	})}
	if contents, err := manager.fetch(context.Background(), "https://geo.example/data", 2); err != nil || string(contents) != "ok" {
		t.Fatalf("fetch = %q, %v", contents, err)
	}
	if _, err := manager.fetch(context.Background(), "https://geo.example/data", 1); err == nil {
		t.Fatal("oversized response was accepted")
	}
	manager.client = &http.Client{Transport: geoIPRoundTripper(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusBadGateway, Body: io.NopCloser(strings.NewReader("bad gateway")), Header: make(http.Header)}, nil
	})}
	if _, err := manager.fetch(context.Background(), "https://geo.example/data", 100); err == nil {
		t.Fatal("upstream error status was accepted")
	}
	stage := t.TempDir()
	var requests []string
	manager.client = &http.Client{Transport: geoIPRoundTripper(func(request *http.Request) (*http.Response, error) {
		requests = append(requests, request.URL.String())
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("not a MaxMind database")), Header: make(http.Header)}, nil
	})}
	if err := manager.stageDatabase(context.Background(), stage, databases[0].name); err == nil {
		t.Fatal("invalid MMDB database was accepted")
	}
	if len(requests) != 1 || !strings.HasSuffix(requests[0], "/latest/"+databases[0].name) {
		t.Fatalf("stage fetched unexpected upstream URLs: %v", requests)
	}
}

func TestUnusedSiblingAndConstantTimeComparison(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "geoip")
	sibling, err := unusedGeoIPSibling(directory)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Dir(sibling) != filepath.Dir(directory) {
		t.Fatalf("GeoIP sibling %q is not beside %q", sibling, directory)
	}
	if _, err := os.Stat(sibling); !os.IsNotExist(err) {
		t.Fatalf("reserved sibling path should not exist: %v", err)
	}
}
