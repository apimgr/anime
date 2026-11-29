package updater

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestStageUpdateAndConsumeStartupRecords(t *testing.T) {
	binary := []byte("staged update binary")
	hash := sha256.Sum256(binary)
	assetName := BinaryName(runtime.GOOS, runtime.GOARCH)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/binary":
			_, _ = w.Write(binary)
		case "/checksums":
			_, _ = fmt.Fprintf(w, "%s  %s\n", hex.EncodeToString(hash[:]), assetName)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	root := updateTestTempDir(t)
	updateDir := filepath.Join(root, "update")
	client := &Client{HTTP: server.Client(), TempRoot: filepath.Join(root, "downloads"), AllowHTTP: true}
	release := &Release{TagName: "v2.0.0", Assets: []Asset{
		{Name: assetName, BrowserDownloadURL: server.URL + "/binary"},
		{Name: "sha256.txt", BrowserDownloadURL: server.URL + "/checksums"},
	}}
	if err := client.Stage(context.Background(), release, updateDir, "beta"); err != nil {
		t.Fatal(err)
	}
	staged, err := os.ReadFile(filepath.Join(updateDir, projectName+".new"))
	if err != nil || string(staged) != string(binary) {
		t.Fatalf("staged binary = %q, %v", staged, err)
	}
	metadataBytes, err := os.ReadFile(filepath.Join(updateDir, projectName+".new.json"))
	if err != nil {
		t.Fatal(err)
	}
	var metadata stagedUpdate
	if err := json.Unmarshal(metadataBytes, &metadata); err != nil {
		t.Fatal(err)
	}
	if metadata.Version != release.TagName || metadata.SHA256 != hex.EncodeToString(hash[:]) || metadata.AssetName != assetName || metadata.Channel != "beta" {
		t.Fatalf("staged metadata = %#v", metadata)
	}
	if _, _, ok, err := ConsumeApplied(root); err != nil || ok {
		t.Fatalf("missing applied record = %t, %v", ok, err)
	}
	if err := writeAtomic(filepath.Join(root, "update.applied.json"), []byte(`{"previous_version":"v1.0.0","new_version":"v2.0.0"}`), 0600); err != nil {
		t.Fatal(err)
	}
	previous, current, ok, err := ConsumeApplied(root)
	if err != nil || !ok || previous != "v1.0.0" || current != "v2.0.0" {
		t.Fatalf("applied record = %q, %q, %t, %v", previous, current, ok, err)
	}
	if _, _, ok, err := ConsumeApplied(root); err != nil || ok {
		t.Fatalf("consumed applied record remained = %t, %v", ok, err)
	}
	if err := writeAtomic(filepath.Join(root, "update.failure.json"), []byte(`{"version":"v2.0.0","reason":"invalid metadata"}`), 0600); err != nil {
		t.Fatal(err)
	}
	version, reason, ok, err := ConsumeFailure(root)
	if err != nil || !ok || version != "v2.0.0" || reason != "invalid metadata" {
		t.Fatalf("failure record = %q, %q, %t, %v", version, reason, ok, err)
	}
	if _, _, ok, err := ConsumeFailure(root); err != nil || ok {
		t.Fatalf("consumed failure record remained = %t, %v", ok, err)
	}
}

func TestStageUpdateRejectsMissingReleaseVersion(t *testing.T) {
	root := updateTestTempDir(t)
	client := &Client{TempRoot: filepath.Join(root, "downloads")}
	if err := client.Stage(context.Background(), nil, filepath.Join(root, "update")); err == nil {
		t.Fatal("nil staged release was accepted")
	}
	if err := client.Stage(context.Background(), &Release{}, filepath.Join(root, "update")); err == nil {
		t.Fatal("staged release without a version was accepted")
	}
}

func updateTestTempDir(t *testing.T) string {
	t.Helper()
	base := filepath.Join(os.TempDir(), projectOrg)
	if err := os.MkdirAll(base, 0755); err != nil {
		t.Fatal(err)
	}
	directory, err := os.MkdirTemp(base, projectName+"-test-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(directory) })
	return directory
}
