package backup

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/apimgr/anime/src/config"
	"github.com/apimgr/anime/src/database"
)

func TestCreateContextHonorsCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := CreateContext(ctx, CreateOptions{OutputPath: filepath.Join(t.TempDir(), "backup.tar.gz")})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("CreateContext() error = %v, want context.Canceled", err)
	}
}

func TestCreateIncrementalAndFindNewestFull(t *testing.T) {
	root := t.TempDir()
	configDir := filepath.Join(root, "config")
	dataDir := filepath.Join(root, "data")
	if err := os.MkdirAll(configDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dataDir, 0700); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(configDir, "server.yml")
	if err := os.WriteFile(configPath, []byte("server:\n  mode: production\n"), 0600); err != nil {
		t.Fatal(err)
	}
	snapshotAt := time.Date(2026, time.January, 2, 3, 4, 5, 0, time.UTC)
	basePath := filepath.Join(root, "anime_backup_2026-01-02.tar.gz")
	base, err := Create(CreateOptions{ConfigDir: configDir, DataDir: dataDir, OutputPath: basePath, SnapshotAt: snapshotAt})
	if err != nil {
		t.Fatal(err)
	}
	if base.Type != "full" {
		t.Fatalf("base type = %q, want full", base.Type)
	}
	changedAt := snapshotAt.Add(time.Minute)
	if err := os.WriteFile(configPath, []byte("server:\n  mode: development\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(configPath, changedAt, changedAt); err != nil {
		t.Fatal(err)
	}
	incrementalPath := filepath.Join(root, "anime-daily.tar.gz")
	incremental, err := CreateIncremental(CreateOptions{ConfigDir: configDir, DataDir: dataDir, OutputPath: incrementalPath, SnapshotAt: changedAt}, basePath)
	if err != nil {
		t.Fatal(err)
	}
	if incremental.Type != "incremental" || incremental.BaseBackup != filepath.Base(basePath) {
		t.Fatalf("incremental manifest = %+v", incremental)
	}
	if len(incremental.Contents) != 1 || incremental.Contents[0] != "config/server.yml" {
		t.Fatalf("incremental contents = %v", incremental.Contents)
	}
	newestPath, newest, err := NewestFull(root, "")
	if err != nil || newestPath != basePath || newest.Type != "full" {
		t.Fatalf("NewestFull() = %q, %+v, %v", newestPath, newest, err)
	}
	restoredConfig := filepath.Join(root, "restored-config")
	restoredData := filepath.Join(root, "restored-data")
	if err := RestoreWithPassword(incrementalPath, restoredConfig, restoredData, "", RestoreLimits{}); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(restoredConfig, "server.yml"))
	if err != nil || string(got) != "server:\n  mode: development\n" {
		t.Fatalf("restored incremental config = %q, %v", got, err)
	}
}

func TestCreateIncludesServerDropins(t *testing.T) {
	root := t.TempDir()
	configDir := filepath.Join(root, "config")
	dataDir := filepath.Join(root, "data")
	if err := os.MkdirAll(dataDir, 0700); err != nil {
		t.Fatal(err)
	}
	dropinDir := filepath.Join(configDir, "server.d")
	if err := os.MkdirAll(dropinDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(configDir, "server.yml"), []byte("server: {}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	dropinPath := filepath.Join(dropinDir, "10-runtime.yml")
	if err := os.WriteFile(dropinPath, []byte("server:\n  mode: development\n"), 0600); err != nil {
		t.Fatal(err)
	}

	manifest, err := Create(CreateOptions{
		ConfigDir:  configDir,
		DataDir:    dataDir,
		OutputPath: filepath.Join(root, "anime_backup_dropins.tar.gz"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if manifest.Files["config/server.d/10-runtime.yml"] == "" {
		t.Fatalf("server.d drop-in missing from backup manifest: %+v", manifest.Contents)
	}
}

func TestCreateOpensOnlySelectedConfigAndDataFiles(t *testing.T) {
	root := t.TempDir()
	configDir := filepath.Join(root, "config")
	dataDir := filepath.Join(root, "data")
	if err := os.MkdirAll(configDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dataDir, "db"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(configDir, "server.yml"), []byte("server: {}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dataDir, "db", "seed.bin"), []byte("seed"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "missing-target"), filepath.Join(configDir, ".service-account-created")); err != nil {
		t.Fatal(err)
	}
	withoutData, err := Create(CreateOptions{ConfigDir: configDir, DataDir: dataDir, OutputPath: filepath.Join(root, "without-data.tar.gz")})
	if err != nil {
		t.Fatalf("unselected config path affected backup: %v", err)
	}
	if _, included := withoutData.Files["data/db/seed.bin"]; included {
		t.Fatal("data file was included without --include-data")
	}
	withData, err := Create(CreateOptions{ConfigDir: configDir, DataDir: dataDir, OutputPath: filepath.Join(root, "with-data.tar.gz"), IncludeData: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, included := withData.Files["data/db/seed.bin"]; !included {
		t.Fatal("selected data file was not included with --include-data")
	}
}

func TestCreateUsesStartupCacheTemporaryDirectory(t *testing.T) {
	root := t.TempDir()
	configDir := filepath.Join(root, "config")
	dataDir := filepath.Join(root, "data")
	cacheDir := filepath.Join(root, "cache")
	if err := os.MkdirAll(configDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dataDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(configDir, "server.yml"), []byte("server: {}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	options := CreateOptions{ConfigDir: configDir, DataDir: dataDir, CacheDir: cacheDir, OutputPath: filepath.Join(root, "backup.tar.gz")}
	if _, err := Create(options); err == nil || !strings.Contains(err.Error(), filepath.Join(cacheDir, "tmp")) {
		t.Fatalf("missing startup cache tmp directory error = %v", err)
	}
	if err := os.MkdirAll(filepath.Join(cacheDir, "tmp"), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := Create(options); err != nil {
		t.Fatalf("Create() with startup cache tmp directory: %v", err)
	}
	entries, err := os.ReadDir(filepath.Join(cacheDir, "tmp"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("backup staging artifacts remain in cache tmp: %v", entries)
	}
}

func TestCreateIncludesReferencedConnectionTLSFiles(t *testing.T) {
	root := t.TempDir()
	configDir := filepath.Join(root, "config")
	dataDir := filepath.Join(root, "data")
	sslDir := filepath.Join(configDir, "ssl")
	if err := os.MkdirAll(sslDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dataDir, 0700); err != nil {
		t.Fatal(err)
	}
	configText := "cache:\n  tls_ca: cache-ca.pem\n  tls_cert: cache-client.pem\n  tls_key: cache-key.pem\nlog:\n  syslog:\n    tls_ca_file: syslog-ca.pem\n    tls_client_cert_file: syslog-client.pem\n    tls_client_key_file: syslog-key.pem\n"
	if err := os.WriteFile(filepath.Join(configDir, "server.yml"), []byte(configText), 0600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"cache-ca.pem", "cache-client.pem", "cache-key.pem", "syslog-ca.pem", "syslog-client.pem", "syslog-key.pem"} {
		if err := os.WriteFile(filepath.Join(sslDir, name), []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
	}
	archivePath := filepath.Join(root, "backup.tar.gz")
	manifest, err := Create(CreateOptions{ConfigDir: configDir, DataDir: dataDir, OutputPath: archivePath})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"cache-ca.pem", "cache-client.pem", "cache-key.pem", "syslog-ca.pem", "syslog-client.pem", "syslog-key.pem"} {
		archiveName := "config/ssl/" + name
		if _, ok := manifest.Files[archiveName]; !ok {
			t.Errorf("manifest does not include %q", archiveName)
		}
	}
	restoredConfig := filepath.Join(root, "restored-config")
	if err := Restore(archivePath, restoredConfig, filepath.Join(root, "restored-data"), RestoreLimits{}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"cache-ca.pem", "cache-client.pem", "cache-key.pem", "syslog-ca.pem", "syslog-client.pem", "syslog-key.pem"} {
		if _, err := os.Stat(filepath.Join(restoredConfig, "ssl", name)); err != nil {
			t.Errorf("restored TLS file %q: %v", name, err)
		}
	}
	keyInfo, err := os.Stat(filepath.Join(restoredConfig, "ssl", "syslog-key.pem"))
	if err != nil || keyInfo.Mode().Perm() != 0600 {
		t.Fatalf("restored syslog key mode = %v, %v; want 0600", keyInfo, err)
	}
}

func TestCreateIncrementalRejectsInvalidBaseAndOptions(t *testing.T) {
	if _, err := CreateIncremental(CreateOptions{}, ""); err == nil {
		t.Fatal("missing output and base paths were accepted")
	}
	if _, err := CreateIncremental(CreateOptions{OutputPath: "incremental.tar.gz", Compliance: true}, "base.tar.gz"); err == nil {
		t.Fatal("compliance mode accepted an unencrypted incremental")
	}
	root := t.TempDir()
	base := filepath.Join(root, "base.tar.gz")
	if err := os.WriteFile(base, []byte("not an archive"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := CreateIncremental(CreateOptions{OutputPath: filepath.Join(root, "incremental.tar.gz")}, base); err == nil {
		t.Fatal("invalid base archive was accepted")
	}
}

func TestNewestFullRejectsMissingDirectory(t *testing.T) {
	if _, _, err := NewestFull(filepath.Join(t.TempDir(), "missing"), ""); err == nil {
		t.Fatal("missing backup directory returned no error")
	}
}

func TestCreateSnapshotsSQLiteDatabase(t *testing.T) {
	root := t.TempDir()
	configDir := filepath.Join(root, "config")
	dataDir := filepath.Join(root, "data")
	if err := os.MkdirAll(configDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(configDir, "server.yml"), []byte("server: {}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	db, err := database.Open(config.DefaultConfig().Server.Database, filepath.Join(dataDir, "db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.SQL.Exec(`INSERT INTO config (key, value, type, updated_at) VALUES ('snapshot-test', 'ready', 'string', 1)`); err != nil {
		_ = db.SQL.Close()
		t.Fatal(err)
	}
	if err := db.SQL.Close(); err != nil {
		t.Fatal(err)
	}
	archivePath := filepath.Join(root, "anime_backup_snapshot.tar.gz")
	manifest, err := Create(CreateOptions{ConfigDir: configDir, DataDir: dataDir, OutputPath: archivePath})
	if err != nil {
		t.Fatal(err)
	}
	if manifest.Files["data/db/server.db"] == "" {
		t.Fatalf("SQLite database missing from full backup manifest: %+v", manifest.Contents)
	}
	if err := Verify(archivePath, "", RestoreLimits{}); err != nil {
		t.Fatalf("Verify SQLite snapshot: %v", err)
	}
}

func TestParseSize(t *testing.T) {
	for _, test := range []struct {
		value string
		want  int64
	}{{"1", 1}, {"2K", 2 << 10}, {"3M", 3 << 20}, {"4G", 4 << 30}, {"5T", 5 << 40}, {"6B", 6}} {
		got, err := ParseSize(test.value)
		if err != nil || got != test.want {
			t.Errorf("ParseSize(%q) = %d, %v; want %d", test.value, got, err, test.want)
		}
	}
	for _, value := range []string{"", "0", "-1M", "2P", "9223372036854775807T"} {
		if _, err := ParseSize(value); err == nil {
			t.Errorf("ParseSize(%q) succeeded", value)
		}
	}
}
