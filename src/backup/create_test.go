package backup

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/apimgr/anime/src/config"
	"github.com/apimgr/anime/src/database"
)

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
