package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"
)

func TestCompareCLIVersions(t *testing.T) {
	for _, test := range []struct {
		left, right string
		want        int
	}{
		{left: "1.2.0", right: "1.1.9", want: 1},
		{left: "v1.2.0", right: "1.2", want: 0},
		{left: "1.2.0-beta", right: "1.2.0", want: -1},
		{left: "dev", right: "1.0.0", want: -1},
	} {
		if got := compareCLIVersions(test.left, test.right); (got < 0) != (test.want < 0) || (got > 0) != (test.want > 0) {
			t.Errorf("compareCLIVersions(%q, %q) = %d, want sign %d", test.left, test.right, got, test.want)
		}
	}
}

func TestStripCLIUpdateYes(t *testing.T) {
	for _, args := range [][]string{
		{"--update", "yes", "--lang", "fr"},
		{"--update=yes", "--lang", "fr"},
		{"-update", "yes", "--lang", "fr"},
		{"-update=yes", "--lang", "fr"},
	} {
		got := stripCLIUpdateYes(args)
		if strings.Join(got, " ") != "--lang fr" {
			t.Errorf("stripCLIUpdateYes(%q) = %q, want --lang fr", args, got)
		}
	}
}

func TestCheckCLIUpdateReadsDiscoveryEnvelope(t *testing.T) {
	oldVersion := Version
	Version = "1.0.0"
	defer func() { Version = oldVersion }()
	platform := runtime.GOOS + "-" + runtime.GOARCH
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Errorf("autodiscover request unexpectedly sent Authorization header")
		}
		if r.URL.Path != "/api/autodiscover" {
			http.NotFound(w, r)
			return
		}
		_, _ = fmt.Fprintf(w, `{"ok":true,"data":{"name":"anime","cli_versions":{"%s":{"version":"2.0.0","sha256":"%s"}}}}`, platform, strings.Repeat("a", 64))
	}))
	defer server.Close()
	update, err := checkCLIUpdate(server.URL, "2s", "en")
	if err != nil {
		t.Fatal(err)
	}
	if update == nil || update.Version != "2.0.0" {
		t.Fatalf("discovered update = %#v", update)
	}
}

func TestCheckCLIUpdateMarksMinimumVersionAsForced(t *testing.T) {
	oldVersion := Version
	Version = "1.0.0"
	defer func() { Version = oldVersion }()
	platform := runtime.GOOS + "-" + runtime.GOARCH
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprintf(w, `{"ok":true,"data":{"name":"anime","cli_versions":{"%s":{"version":"2.0.0","sha256":"%s"}},"cli_min_version":"1.5.0"}}`, platform, strings.Repeat("a", 64))
	}))
	defer server.Close()
	update, err := checkCLIUpdate(server.URL, "2s", "en")
	if err != nil {
		t.Fatal(err)
	}
	if update == nil || !update.Forced || update.Minimum != "1.5.0" {
		t.Fatalf("forced update metadata = %#v", update)
	}
}

func TestPromptForServerURLTestsAndReturnsConfiguredURL(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/autodiscover" {
			http.NotFound(w, r)
			return
		}
		_, _ = fmt.Fprintln(w, `{"ok":true,"data":{"name":"anime"}}`)
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	var output strings.Builder
	configured, err := promptForServerURL(strings.NewReader(server.URL+"\n"), &output, "en")
	if err != nil {
		t.Fatal(err)
	}
	if configured != server.URL {
		t.Fatalf("configured URL = %q, want %q", configured, server.URL)
	}
}
