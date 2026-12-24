package securitydata

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func makeTrivyLayer(t *testing.T, metadata string, database []byte) []byte {
	t.Helper()
	var compressed bytes.Buffer
	writer := gzip.NewWriter(&compressed)
	archive := tar.NewWriter(writer)
	for name, contents := range map[string][]byte{"metadata.json": []byte(metadata), "trivy.db": database} {
		if err := archive.WriteHeader(&tar.Header{Name: name, Mode: 0600, Size: int64(len(contents)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := archive.Write(contents); err != nil {
			t.Fatal(err)
		}
	}
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return compressed.Bytes()
}

func TestParseOCIReference(t *testing.T) {
	for _, test := range []struct{ input, host, repository, reference string }{
		{"https://REGISTRY.example/team/trivy:2", "registry.example", "team/trivy", "2"},
		{"registry.example/team/trivy", "registry.example", "team/trivy", "latest"},
	} {
		host, repository, reference, err := parseOCIReference(test.input)
		if err != nil || host != test.host || repository != test.repository || reference != test.reference {
			t.Errorf("parseOCIReference(%q) = %q %q %q, %v", test.input, host, repository, reference, err)
		}
	}
	for _, input := range []string{"", "registry.example", "http://registry.example/db", "registry.example/team/db?tag=latest", "registry.example/team/db:"} {
		if _, _, _, err := parseOCIReference(input); err == nil {
			t.Errorf("parseOCIReference(%q) succeeded", input)
		}
	}
}

func TestExtractTrivyLayerValidatesFiles(t *testing.T) {
	contents := makeTrivyLayer(t, `{"NextUpdate":"2030-01-01T00:00:00Z"}`, []byte("db"))
	files, err := extractTrivyLayer(contents)
	if err != nil || string(files["trivy.db"]) != "db" || files["metadata.json"] == nil {
		t.Fatalf("extractTrivyLayer() = %#v, %v", files, err)
	}
	if _, err := extractTrivyLayer([]byte("not gzip")); err == nil {
		t.Fatal("invalid gzip layer succeeded")
	}
	var compressed bytes.Buffer
	zipper := gzip.NewWriter(&compressed)
	archive := tar.NewWriter(zipper)
	if err := archive.WriteHeader(&tar.Header{Name: "../trivy.db", Mode: 0600, Size: 2, Typeflag: tar.TypeReg}); err != nil {
		t.Fatal(err)
	}
	_, _ = archive.Write([]byte("db"))
	_ = archive.Close()
	_ = zipper.Close()
	if _, err := extractTrivyLayer(compressed.Bytes()); err == nil {
		t.Fatal("layer missing required metadata succeeded")
	}
}

func TestUpdateTrivyDownloadsAndSkipsFreshDatabase(t *testing.T) {
	layer := makeTrivyLayer(t, `{"NextUpdate":"2030-01-01T00:00:00Z"}`, []byte("db-content"))
	digest := sha256.Sum256(layer)
	manifest, _ := json.Marshal(registryManifest{SchemaVersion: 2, Layers: []struct {
		MediaType string `json:"mediaType"`
		Digest    string `json:"digest"`
		Size      int64  `json:"size"`
	}{{MediaType: trivyLayerMediaType, Digest: "sha256:" + hex.EncodeToString(digest[:]), Size: int64(len(layer))}}})
	var manifestCalls, blobCalls int
	registry := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/manifests/stable"):
			manifestCalls++
			_, _ = w.Write(manifest)
		case strings.Contains(r.URL.Path, "/blobs/"):
			blobCalls++
			_, _ = w.Write(layer)
		default:
			http.NotFound(w, r)
		}
	}))
	defer registry.Close()
	client := registry.Client()
	directory := filepath.Join(t.TempDir(), "trivy")
	now := time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)
	if err := UpdateTrivy(context.Background(), directory, strings.TrimPrefix(registry.URL, "https://")+"/team/db:stable", client, now); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join(directory, "trivy.db")); err != nil || string(data) != "db-content" {
		t.Fatalf("Trivy database = %q, %v", data, err)
	}
	if manifestCalls != 1 || blobCalls != 1 {
		t.Fatalf("registry calls = manifest %d, blob %d", manifestCalls, blobCalls)
	}
	if err := UpdateTrivy(context.Background(), directory, "invalid", client, now); err != nil {
		t.Fatalf("fresh Trivy database was not skipped: %v", err)
	}
	if manifestCalls != 1 || blobCalls != 1 {
		t.Fatalf("fresh database caused another registry request: manifest %d, blob %d", manifestCalls, blobCalls)
	}
}

func TestUpdateNVDAndPreservesDataOnHTTPError(t *testing.T) {
	var status int
	feed := []byte(`{"vulnerabilities":[{"cve":{"id":"CVE-2026-0001","published":"2026-01-01T00:00:00.000","lastModified":"2026-01-01T00:00:00.000Z"}}]}`)
	checksum := sha256.Sum256(feed)
	meta := []byte("sha256: " + hex.EncodeToString(checksum[:]) + "\n")
	var compressed bytes.Buffer
	zipper := gzip.NewWriter(&compressed)
	_, _ = zipper.Write(feed)
	_ = zipper.Close()
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if status != 0 {
			w.WriteHeader(status)
			return
		}
		if strings.HasSuffix(r.URL.Path, ".meta") {
			_, _ = w.Write(meta)
			return
		}
		_, _ = w.Write(compressed.Bytes())
	}))
	defer server.Close()
	directory := filepath.Join(t.TempDir(), "nvd")
	now := time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)
	if err := UpdateNVD(context.Background(), directory, server.URL, server.Client(), now); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(directory, "nvd.json")
	before, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(before), "CVE-2026-0001") {
		t.Fatalf("NVD data = %q, %v", before, err)
	}
	status = http.StatusTooManyRequests
	err = UpdateNVD(context.Background(), directory, server.URL, server.Client(), now.Add(time.Hour))
	if err == nil || !strings.Contains(err.Error(), "TRANSIENT") {
		t.Fatalf("transient error = %v", err)
	}
	after, err := os.ReadFile(path)
	if err != nil || string(after) != string(before) {
		t.Fatalf("NVD last-good data changed: before=%q after=%q err=%v", before, after, err)
	}
}

func TestAtomicDataDirectoryRejectsPathTraversal(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "data")
	if err := atomicDataDirectory(directory, map[string][]byte{"../escaped": []byte("bad")}, time.Now()); err == nil {
		t.Fatal("path traversal filename was accepted")
	}
}

func TestParseNVDTimeAcceptsUTCAndExplicitZones(t *testing.T) {
	for _, value := range []string{"1988-10-01T04:00:00.000", "1988-10-01T04:00:00Z", "1988-10-01T06:00:00+02:00"} {
		parsed, err := parseNVDTime(value)
		if err != nil || !parsed.Equal(time.Date(1988, time.October, 1, 4, 0, 0, 0, time.UTC)) {
			t.Errorf("parseNVDTime(%q) = %v, %v", value, parsed, err)
		}
	}
	if _, err := parseNVDTime("1988-10-01T04:00:00.invalid"); err == nil {
		t.Fatal("invalid timestamp was accepted")
	}
}

func TestValidateNVDRecordRequiresParseableTimestamps(t *testing.T) {
	valid := []byte(`{"id":"CVE-2026-0001","published":"1988-10-01T04:00:00.000","lastModified":"1988-10-01T06:00:00+02:00"}`)
	if id, ok := validateNVDRecord(valid); !ok || id != "CVE-2026-0001" {
		t.Fatalf("valid record = %q, %v", id, ok)
	}
	invalid := []byte(`{"id":"CVE-2026-0002","published":"bad","lastModified":"1988-10-01T04:00:00.000"}`)
	if _, ok := validateNVDRecord(invalid); ok {
		t.Fatal("record with invalid published timestamp was accepted")
	}
}
