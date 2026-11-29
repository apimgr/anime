package config

import (
	"path/filepath"
	"testing"
)

func TestLoadParsesOptionsAndResolvesDirectories(t *testing.T) {
	t.Setenv("CONFIG_DIR", "")
	t.Setenv("DATA_DIR", "")
	t.Setenv("CACHE_DIR", "")
	t.Setenv("LOG_DIR", "")
	t.Setenv("BACKUP_DIR", "")
	configDir := t.TempDir()
	dataDir := t.TempDir()
	cfg, err := Load([]string{"--config", configDir, "--data", dataDir, "--port", "8123", "--maintenance", "backup"})
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.ConfigDir != configDir || cfg.DataDir != dataDir {
		t.Fatalf("resolved paths = %q, %q; want %q, %q", cfg.ConfigDir, cfg.DataDir, configDir, dataDir)
	}
	if cfg.CommandLine.Port != "8123" || cfg.CommandLine.Maintenance != "backup" {
		t.Fatalf("parsed options = %#v", cfg.CommandLine)
	}
	if got, want := cfg.CommandLine.DataDir, filepath.Clean(dataDir); got != want {
		t.Fatalf("DataDir = %q, want %q", got, want)
	}
}

func TestLoadRejectsInvalidOptionsAndUnsafePaths(t *testing.T) {
	t.Setenv("CONFIG_DIR", "")
	if _, err := Load([]string{"--unknown-option"}); err == nil {
		t.Fatal("Load() accepted an unknown option")
	}
	if _, err := Load([]string{"--config", "../unsafe"}); err == nil {
		t.Fatal("Load() accepted a parent-directory path")
	}
}

func TestLoadMakesUpdateWithoutValueExplicit(t *testing.T) {
	t.Setenv("CONFIG_DIR", "")
	cfg, err := Load([]string{"--update"})
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.CommandLine.Update != "yes" || len(cfg.Arguments) != 1 || cfg.Arguments[0] != "--update=yes" {
		t.Fatalf("normalized update options = %#v, arguments %q", cfg.CommandLine, cfg.Arguments)
	}
}
