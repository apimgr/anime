package logrotate

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestRotateByAgeAndRetention(t *testing.T) {
	directory := t.TempDir()
	path := filepath.Join(directory, "app.log")
	if err := os.WriteFile(path, []byte("old log\n"), 0600); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, time.January, 8, 0, 0, 0, 0, time.UTC)
	old := now.Add(-8 * 24 * time.Hour)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	if err := Rotate(directory, map[string]Policy{"app": {Filename: "app.log", Rotate: "weekly", Keep: "1", Enabled: true}}, now); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(path); err != nil || info.Size() != 0 {
		t.Fatalf("active log was not recreated empty: info=%v err=%v", info, err)
	}
	entries, err := filepath.Glob(path + ".*")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("expected one retained archive, got %d", len(entries))
	}
}

func TestRotateSizeAndNoneRetention(t *testing.T) {
	directory := t.TempDir()
	path := filepath.Join(directory, "error.log")
	if err := os.WriteFile(path, []byte("12345"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := Rotate(directory, map[string]Policy{"error": {Filename: "error.log", Rotate: "4B", Keep: "none", Enabled: true}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() != 0 {
		t.Fatalf("expected active log to be empty after rotation, size=%d", info.Size())
	}
	entries, err := filepath.Glob(path + ".*")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("keep=none retained %d rotated files", len(entries))
	}
}

func TestRotateCompressionAndDurationRetention(t *testing.T) {
	directory := t.TempDir()
	path := filepath.Join(directory, "server.log")
	if err := os.WriteFile(path, []byte("old server output"), 0600); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, time.January, 8, 0, 0, 0, 0, time.UTC)
	old := now.Add(-10 * 24 * time.Hour)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	if err := Rotate(directory, map[string]Policy{"server": {Filename: "server.log", Rotate: "daily,1MB", Keep: "7d", Compress: true, Enabled: true}}, now); err != nil {
		t.Fatal(err)
	}
	archives, err := filepath.Glob(path + ".*.gz")
	if err != nil || len(archives) != 1 {
		t.Fatalf("compressed archives = %v, %v", archives, err)
	}
	if info, err := os.Stat(path); err != nil || info.Size() != 0 {
		t.Fatalf("active log after rotation = %v, %v", info, err)
	}
	expired := path + ".expired.gz"
	if err := os.WriteFile(expired, []byte("expired"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(expired, old, old); err != nil {
		t.Fatal(err)
	}
	if err := Rotate(directory, map[string]Policy{"server": {Filename: "server.log", Rotate: "never", Keep: "1d", Enabled: true}}, now); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(archives[0]); err != nil {
		t.Fatalf("recent archive was removed: %v", err)
	}
	if _, err := os.Stat(expired); !os.IsNotExist(err) {
		t.Fatalf("expired archive was retained: %v", err)
	}
}

func TestRotateRejectsUnsafePathsAndRetention(t *testing.T) {
	directory := t.TempDir()
	if err := Rotate(directory, map[string]Policy{"unsafe": {Filename: "../server.log", Rotate: "daily", Keep: "1", Enabled: true}}, time.Now()); err == nil {
		t.Fatal("path traversal filename was accepted")
	}
	path := filepath.Join(directory, "symlink.log")
	if err := os.Symlink(filepath.Join(directory, "target.log"), path); err != nil {
		t.Fatal(err)
	}
	if err := Rotate(directory, map[string]Policy{"symlink": {Filename: "symlink.log", Rotate: "daily", Keep: "1", Enabled: true}}, time.Now()); err == nil {
		t.Fatal("symlink log was rotated")
	}
	if err := os.WriteFile(filepath.Join(directory, "invalid.log"), []byte("entry"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := Rotate(directory, map[string]Policy{"invalid": {Filename: "invalid.log", Rotate: "1B", Keep: "invalid", Enabled: true}}, time.Now()); err == nil {
		t.Fatal("invalid retention policy was accepted")
	}
}

func TestRotationAndRetentionParsers(t *testing.T) {
	for _, value := range []struct {
		input string
		want  int64
	}{{"1B", 1}, {"2KB", 2048}, {"3MB", 3 << 20}, {"4GB", 4 << 30}} {
		if got, err := parseSize(value.input); err != nil || got != value.want {
			t.Errorf("parseSize(%q) = %d, %v", value.input, got, err)
		}
	}
	for _, input := range []string{"0B", "-1MB", "huge", "9223372036854775807GB"} {
		if _, err := parseSize(input); err == nil {
			t.Errorf("parseSize(%q) succeeded", input)
		}
	}
	for _, value := range []struct {
		input string
		want  time.Duration
	}{{"1d", 24 * time.Hour}, {"2w", 14 * 24 * time.Hour}, {"3m", 90 * 24 * time.Hour}} {
		if got, err := parseRetention(value.input); err != nil || got != value.want {
			t.Errorf("parseRetention(%q) = %s, %v", value.input, got, err)
		}
	}
	for _, input := range []string{"-1d", "xw", "forever-ish"} {
		if _, err := parseRetention(input); err == nil {
			t.Errorf("parseRetention(%q) succeeded", input)
		}
	}
	now := time.Date(2026, time.January, 8, 0, 0, 0, 0, time.UTC)
	oldInfo, err := os.Stat(filepath.Join(t.TempDir(), "missing"))
	if err == nil && rotationDue("daily", oldInfo, now) {
		t.Fatal("missing file metadata unexpectedly triggered rotation")
	}
	file := filepath.Join(t.TempDir(), "log")
	if err := os.WriteFile(file, []byte("1234"), 0600); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	if !rotationDue("never,4B", info, now) || rotationDue("never", info, now) {
		t.Fatal("combined size and never rotation rules are incorrect")
	}
}
