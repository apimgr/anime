package backup

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/apimgr/anime/src/config"
)

func TestRetentionKeepsNewestCountAndIncrementals(t *testing.T) {
	directory := t.TempDir()
	old := filepath.Join(directory, "anime_backup_2025-01-01.tar.gz")
	newest := filepath.Join(directory, "anime_backup_2025-01-02.tar.gz")
	incremental := filepath.Join(directory, "anime-daily.tar.gz")
	for _, path := range []string{old, newest, incremental} {
		if err := os.WriteFile(path, []byte("archive"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := ApplyRetention(directory, config.BackupRetentionConfig{MaxBackups: 1}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Fatalf("old backup was retained: %v", err)
	}
	for _, path := range []string{newest, incremental} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("expected retained file %s: %v", path, err)
		}
	}
}
