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
	"strings"
	"testing"
	"time"
)

func TestNormalizeBranchAndBinaryName(t *testing.T) {
	for input, expected := range map[string]string{"": "stable", "stable": "stable", "beta": "beta", "daily": "devel", "rolling": "devel", "dev": "devel", "development": "devel"} {
		got, err := NormalizeBranch(input)
		if err != nil || got != expected {
			t.Errorf("NormalizeBranch(%q)=%q err=%v", input, got, err)
		}
	}
	if _, err := NormalizeBranch("unknown"); err == nil {
		t.Fatal("unknown channel succeeded")
	}
	if BinaryName("windows", "arm64") != "anime-windows-arm64.exe" {
		t.Fatal("Windows asset name is incorrect")
	}
	if BinaryName("linux", "amd64") != "anime-linux-amd64" {
		t.Fatal("Linux asset name is incorrect")
	}
}

func TestVersionComparisonAndChannelMatching(t *testing.T) {
	for _, test := range []struct {
		left, right string
		want        int
	}{
		{"v1.2.0", "1.1.9", 1},
		{"1.2.0-beta", "1.2.0", -1},
		{"1.2.0", "1.2.0-beta", 1},
		{"1.2.0", "v1.2.0", 0},
		{"1.2.0", "1.2.1", -1},
	} {
		if got := compareVersions(test.left, test.right); got != test.want {
			t.Errorf("compareVersions(%q,%q)=%d want %d", test.left, test.right, got, test.want)
		}
	}
	if !matchesBranch(Release{TagName: "v1.0.0"}, "beta") || !matchesBranch(Release{TagName: "v1.0.0-beta", Prerelease: true}, "devel") || matchesBranch(Release{TagName: "devel", Prerelease: true}, "beta") {
		t.Fatal("update channel matching failed")
	}
}

func TestCheckForUpdates(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/apimgr/anime/releases/latest":
			_, _ = fmt.Fprint(w, `{"tag_name":"v1.3.0","published_at":"2026-01-01T00:00:00Z","assets":[]}`)
		case "/repos/apimgr/anime/releases":
			_, _ = fmt.Fprint(w, `[{"tag_name":"v1.4.0-beta","prerelease":true,"published_at":"2026-02-01T00:00:00Z"},{"tag_name":"v1.3.0","published_at":"2026-01-01T00:00:00Z"},{"tag_name":"devel","prerelease":true,"published_at":"2026-03-01T00:00:00Z"}]`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	client := &Client{APIBase: server.URL + "/repos/apimgr/anime", HTTP: server.Client(), AllowHTTP: true}
	stable, err := client.Check(context.Background(), "1.2.0", "stable", 0)
	if err != nil || stable == nil || stable.TagName != "v1.3.0" {
		t.Fatalf("stable release=%#v err=%v", stable, err)
	}
	beta, err := client.Check(context.Background(), "1.2.0", "beta", 0)
	if err != nil || beta == nil || beta.TagName != "v1.4.0-beta" {
		t.Fatalf("beta release=%#v err=%v", beta, err)
	}
	devel, err := client.Check(context.Background(), "1.2.0", "daily", time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC).Unix())
	if err != nil || devel == nil || devel.TagName != "v1.4.0-beta" {
		t.Fatalf("devel release=%#v err=%v", devel, err)
	}
	none, err := client.Check(context.Background(), "1.3.0", "stable", 0)
	if err != nil || none != nil {
		t.Fatalf("current release=%#v err=%v", none, err)
	}
}

func TestDownloadChecksumAndInstall(t *testing.T) {
	binary := []byte("verified new executable")
	hash := sha256.Sum256(binary)
	checksum := hex.EncodeToString(hash[:]) + "  anime-linux-amd64\n"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/binary":
			_, _ = w.Write(binary)
		case "/checksums":
			_, _ = w.Write([]byte(checksum))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	client := &Client{HTTP: server.Client(), TempRoot: t.TempDir(), AllowHTTP: true}
	release := &Release{Assets: []Asset{{Name: "anime-linux-amd64", BrowserDownloadURL: server.URL + "/binary"}, {Name: "sha256.txt", BrowserDownloadURL: server.URL + "/checksums"}}}
	verified, err := client.DownloadAndVerify(context.Background(), release)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(verified, "verified.tmp") {
		t.Fatalf("verified update path=%q", verified)
	}
	if err := VerifyChecksum(verified, hex.EncodeToString(hash[:])); err != nil {
		t.Fatal(err)
	}
	currentPath := filepath.Join(t.TempDir(), "anime")
	if err := os.WriteFile(currentPath, []byte("old executable"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := client.Install(context.Background(), release, currentPath); err != nil {
		t.Fatal(err)
	}
	installed, err := os.ReadFile(currentPath)
	if err != nil || string(installed) != string(binary) {
		t.Fatalf("installed binary=%q err=%v", installed, err)
	}
	info, err := os.Stat(currentPath)
	if err != nil || info.Mode().Perm() != 0755 {
		t.Fatalf("installed mode=%v err=%v", info, err)
	}
}

func TestDownloadRejectsInvalidAssetsAndChecksums(t *testing.T) {
	client := NewClient()
	if _, err := client.DownloadAndVerify(context.Background(), nil); err == nil {
		t.Fatal("nil release accepted")
	}
	if _, err := client.DownloadAndVerify(context.Background(), &Release{}); err == nil {
		t.Fatal("release without assets accepted")
	}
	if _, err := checksumForFile(filepath.Join(t.TempDir(), "missing"), "anime-linux-amd64"); err == nil {
		t.Fatal("missing checksum file accepted")
	}
	file := filepath.Join(t.TempDir(), "sha256.txt")
	if err := os.WriteFile(file, []byte("bad-hash  anime-linux-amd64\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := checksumForFile(file, "anime-linux-amd64"); err == nil {
		t.Fatal("malformed checksum accepted")
	}
	if err := VerifyChecksum(file, strings.Repeat("0", 64)); err == nil {
		t.Fatal("wrong checksum accepted")
	}
}

func TestApplyStagedRejectsTamperedBinaryAndMetadata(t *testing.T) {
	officialBinary := []byte("official signed release asset")
	officialHash := sha256.Sum256(officialBinary)
	checksumBody := hex.EncodeToString(officialHash[:]) + "  " + BinaryName(runtime.GOOS, runtime.GOARCH) + "\n"
	var releaseServer *httptest.Server
	releaseServer = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/apimgr/anime/releases/tags/v2.0.0":
			_, _ = fmt.Fprintf(w, `{"tag_name":"v2.0.0","assets":[{"name":"sha256.txt","browser_download_url":%q}]}`, releaseServer.URL+"/checksums")
		case "/checksums":
			_, _ = w.Write([]byte(checksumBody))
		default:
			http.NotFound(w, r)
		}
	}))
	defer releaseServer.Close()

	dataDir := t.TempDir()
	updateDir := filepath.Join(dataDir, "update")
	if err := os.Mkdir(updateDir, 0700); err != nil {
		t.Fatal(err)
	}
	malicious := []byte("attacker controlled binary")
	maliciousHash := sha256.Sum256(malicious)
	if err := os.WriteFile(filepath.Join(updateDir, projectName+".new"), malicious, 0700); err != nil {
		t.Fatal(err)
	}
	metadata, err := json.Marshal(stagedUpdate{Version: "v2.0.0", SHA256: hex.EncodeToString(maliciousHash[:]), AssetName: BinaryName(runtime.GOOS, runtime.GOARCH), Channel: "stable"})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(updateDir, projectName+".new.json"), metadata, 0600); err != nil {
		t.Fatal(err)
	}
	currentPath := filepath.Join(dataDir, projectName)
	if err := os.WriteFile(currentPath, []byte("existing root executable"), 0755); err != nil {
		t.Fatal(err)
	}
	client := &Client{APIBase: releaseServer.URL + "/repos/apimgr/anime", HTTP: releaseServer.Client(), AllowHTTP: true}
	if applied, err := ApplyStaged(dataDir, "v1.0.0", currentPath, nil, client); err == nil || applied {
		t.Fatalf("tampered staged update applied=%t err=%v", applied, err)
	}
	current, err := os.ReadFile(currentPath)
	if err != nil || string(current) != "existing root executable" {
		t.Fatalf("root executable changed to %q err=%v", current, err)
	}
}
