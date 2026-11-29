package config

import (
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadCreatesPrivatePersistentEncryptionSecret(t *testing.T) {
	dir := t.TempDir()
	configPath := filepath.Join(dir, "server.yml")
	if err := os.WriteFile(configPath, []byte("server:\n  port: \"64581\"\n  token: \"adm_testtoken\"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	first, err := LoadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	key, err := base64.StdEncoding.DecodeString(first.Server.Security.EncryptionKey)
	if err != nil || len(key) != 32 || first.Server.Security.EncryptionKeyVersion != 1 {
		t.Fatalf("generated encryption key invalid: length=%d version=%d err=%v", len(key), first.Server.Security.EncryptionKeyVersion, err)
	}
	info, err := os.Stat(filepath.Join(dir, "secrets.yml"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0600 {
		t.Fatalf("secrets file permissions=%v", info.Mode().Perm())
	}
	second, err := LoadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	if first.Server.Security.EncryptionKey != second.Server.Security.EncryptionKey {
		t.Fatal("encryption key changed between config loads")
	}
}

func TestLoadMovesSecretValuesOutOfServerConfig(t *testing.T) {
	dir := t.TempDir()
	configPath := filepath.Join(dir, "server.yml")
	key := base64.StdEncoding.EncodeToString(make([]byte, 32))
	contents := fmt.Sprintf("server:\n  port: \"64582\"\n  token: \"adm_testtoken\"\n  security:\n    encryption_key: %q\n    encryption_key_version: 1\n  notifications:\n    email:\n      smtp:\n        password: \"mail-secret\"\n", key)
	if err := os.WriteFile(configPath, []byte(contents), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadFile(configPath); err != nil {
		t.Fatal(err)
	}
	mainConfig, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(mainConfig), key) || strings.Contains(string(mainConfig), "mail-secret") {
		t.Fatal("secret values remained in server.yml after migration")
	}
	secretConfig, err := os.ReadFile(filepath.Join(dir, "secrets.yml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(secretConfig), key) || !strings.Contains(string(secretConfig), "mail-secret") {
		t.Fatal("migrated secret values are missing from secrets.yml")
	}
}

func TestLoadMovesCacheCredentialsToSecrets(t *testing.T) {
	dir := t.TempDir()
	configPath := filepath.Join(dir, "server.yml")
	contents := "server:\n  port: \"64583\"\n  token: \"adm_testtoken\"\n  cache:\n    type: redis\n    url: \"redis://cache-user:cache-password@cache.example.test:6379/2\"\n    password: separate-password\n"
	if err := os.WriteFile(configPath, []byte(contents), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Server.Cache.URL == "" || cfg.Server.Cache.Password != "separate-password" {
		t.Fatalf("cache credentials were not retained in runtime config: %+v", cfg.Server.Cache)
	}
	mainConfig, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	secretConfig, err := os.ReadFile(filepath.Join(dir, "secrets.yml"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(mainConfig), "cache-password") || strings.Contains(string(mainConfig), "separate-password") || strings.Contains(string(mainConfig), "cache-user:") {
		t.Fatal("cache credentials remained in server.yml")
	}
	if !strings.Contains(string(secretConfig), "cache-password") || !strings.Contains(string(secretConfig), "separate-password") {
		t.Fatal("cache credentials were not moved to secrets.yml")
	}
}

func TestLoadMovesContactWebhooksToSecretsAndGeneratesSigningKey(t *testing.T) {
	dir := t.TempDir()
	configPath := filepath.Join(dir, "server.yml")
	contents := "server:\n  port: \"64584\"\n  contact:\n    admin:\n      email: admin@example.test\n      webhooks:\n        generic: https://hooks.example.test/incoming/secret-id\n"
	if err := os.WriteFile(configPath, []byte(contents), 0600); err != nil {
		t.Fatal(err)
	}
	first, err := LoadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	webhooks := first.Server.Contact.Admin.Webhooks
	if !containsString(first.GeneratedSecrets, "server.contact.admin.webhooks.generic_secret") {
		t.Fatalf("generated webhook signing key was not marked for audit: %v", first.GeneratedSecrets)
	}
	if webhooks.URLs["generic"] != "https://hooks.example.test/incoming/secret-id" {
		t.Fatalf("webhook URL was not retained in runtime configuration: %#v", webhooks.URLs)
	}
	secret, err := base64.RawURLEncoding.DecodeString(webhooks.Secrets["generic"])
	if err != nil || len(secret) != 32 {
		t.Fatalf("generated webhook secret length=%d err=%v", len(secret), err)
	}
	mainConfig, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(mainConfig), "hooks.example.test") || strings.Contains(string(mainConfig), webhooks.Secrets["generic"]) {
		t.Fatal("webhook URL or signing secret remained in server.yml")
	}
	secretConfig, err := os.ReadFile(filepath.Join(dir, "secrets.yml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(secretConfig), "hooks.example.test") || !strings.Contains(string(secretConfig), webhooks.Secrets["generic"]) {
		t.Fatal("webhook URL and signing secret were not persisted in secrets.yml")
	}
	second, err := LoadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	if second.Server.Contact.Admin.Webhooks.Secrets["generic"] != webhooks.Secrets["generic"] {
		t.Fatal("webhook signing secret changed between config loads")
	}
	if containsString(second.GeneratedSecrets, "server.contact.admin.webhooks.generic_secret") {
		t.Fatalf("persisted webhook signing key was incorrectly reported as newly generated: %v", second.GeneratedSecrets)
	}
}

func containsString(values []string, value string) bool {
	for _, candidate := range values {
		if candidate == value {
			return true
		}
	}
	return false
}
