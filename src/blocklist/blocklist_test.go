package blocklist

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/apimgr/anime/src/config"
)

func TestParseIPSourceSkipsInvalidAndTrustedRanges(t *testing.T) {
	parsed, err := parseSource(source{id: "ips", kind: "ip"}, []byte("# comment\n8.8.8.8/24 note\n10.0.0.1\nnot-an-ip\n2001:4860::1\n"), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if parsed.status.Count != 2 || parsed.status.Skipped != 2 || len(parsed.ips) != 2 {
		t.Fatalf("parsed source = %#v", parsed)
	}
	if parsed.ips[0].String() != "2001:4860::1/128" || parsed.ips[1].String() != "8.8.8.0/24" {
		t.Fatalf("parsed prefixes = %v", parsed.ips)
	}
	if _, err := parseSource(source{id: "empty", kind: "ip"}, []byte("# no entries\n"), time.Now()); err == nil {
		t.Fatal("empty blocklist source was accepted")
	}
}

func TestNormalizeDomainAndWildcardBoundaries(t *testing.T) {
	got, err := normalizeDomain(" *.Bücher.example. ")
	if err != nil || got != "*.xn--bcher-kva.example" {
		t.Fatalf("normalizeDomain() = %q, %v", got, err)
	}
	if _, err := normalizeDomain("*.co.uk"); err == nil {
		t.Fatal("wildcard over public suffix was accepted")
	}
	parsed, err := parseSource(source{id: "domains", kind: "domain"}, []byte("example.com\n*.ads.example\ninvalid_domain\n"), time.Now())
	if err != nil || parsed.status.Count != 2 || parsed.status.Skipped != 1 {
		t.Fatalf("parsed domains = %#v, %v", parsed, err)
	}
}

func TestManagerLoadsCachedSourcesAndMatchesRequests(t *testing.T) {
	directory := t.TempDir()
	if err := os.WriteFile(filepath.Join(directory, "domains.txt"), []byte("example.com\n*.ads.example\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, ".last_updated"), []byte(time.Now().UTC().Format(time.RFC3339)+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	manager, err := NewManager(directory, config.BlocklistsConfig{Enabled: true, ExtraSources: []config.BlocklistSourceConfig{{ID: "domains", Type: "domain", URL: "https://lists.example/domains.txt"}}})
	if err != nil {
		t.Fatal(err)
	}
	for _, value := range []struct {
		request string
		want    bool
	}{{"example.com", true}, {"sub.ads.example", true}, {"ads.example", false}, {"notexample.com", false}, {("https" + ":" + "/" + "/" + "user" + ":" + "secret" + "@" + "example.com" + ":" + "8443" + "/" + "path"), true}, {"192.0.2.1", false}} {
		_, denied := manager.DenyDomain(value.request)
		if denied != value.want {
			t.Errorf("DenyDomain(%q) denied=%t, want %t", value.request, denied, value.want)
		}
	}
	statuses := manager.Status()
	if len(statuses) != 2 || statuses[0].ID != "domains" || statuses[0].State != "healthy" || statuses[1].ID != fireholID || statuses[1].State != "error" {
		t.Fatalf("source statuses = %#v", statuses)
	}
	if id, denied := manager.DenyIP(netip.MustParseAddr("8.8.8.8")); denied || id != "" {
		t.Fatalf("unexpected IP deny result: id=%q denied=%t", id, denied)
	}
}

func TestUpdatePersistsAndKeepsLastGoodOnFailure(t *testing.T) {
	serveFailure := false
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if serveFailure {
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte("203.0.113.8\n"))
	}))
	defer upstream.Close()
	manager, err := NewManager(t.TempDir(), config.BlocklistsConfig{})
	if err != nil {
		t.Fatal(err)
	}
	manager.sources = []source{{id: "test", kind: "ip", url: upstream.URL}}
	manager.client = upstream.Client()
	if err := manager.Update(context.Background()); err != nil {
		t.Fatal(err)
	}
	if id, denied := manager.DenyIP(netip.MustParseAddr("203.0.113.8")); !denied || id != "test" {
		t.Fatalf("updated IP result: id=%q denied=%t", id, denied)
	}
	if contents, err := os.ReadFile(filepath.Join(manager.directory, "test.txt")); err != nil || !strings.Contains(string(contents), "203.0.113.8") {
		t.Fatalf("persisted blocklist = %q, %v", contents, err)
	}
	serveFailure = true
	if err := manager.Update(context.Background()); err == nil {
		t.Fatal("failed source update succeeded")
	}
	if id, denied := manager.DenyIP(netip.MustParseAddr("203.0.113.8")); !denied || id != "test" {
		t.Fatalf("last-good IP result: id=%q denied=%t", id, denied)
	}
	statuses := manager.Status()
	var testStatus *SourceStatus
	for i := range statuses {
		if statuses[i].ID == "test" {
			testStatus = &statuses[i]
		}
	}
	if testStatus == nil || testStatus.State != "degraded" {
		t.Fatalf("failure status = %#v", statuses)
	}
}

func TestDownloadRejectsUnsafeSourceURLs(t *testing.T) {
	manager := &Manager{client: http.DefaultClient}
	for _, address := range []string{"http://example.com/list", "https://user@example.com/list", "file:///tmp/list"} {
		if _, err := manager.download(context.Background(), address); err == nil {
			t.Errorf("download(%q) succeeded", address)
		}
	}
}
