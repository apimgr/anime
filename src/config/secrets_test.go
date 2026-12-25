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
	backupConfig, err := os.ReadFile(configPath + ".bak")
	if err != nil {
		t.Fatalf("read pre-migration backup: %v", err)
	}
	if !strings.Contains(string(backupConfig), key) || !strings.Contains(string(backupConfig), "mail-secret") {
		t.Fatal("pre-migration backup did not preserve the original secret values")
	}
	secretConfig, err := os.ReadFile(filepath.Join(dir, "secrets.yml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(secretConfig), key) || !strings.Contains(string(secretConfig), "mail-secret") {
		t.Fatalf("migrated secret values are missing from secrets.yml: %s", secretConfig)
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
	if !containsString(first.GeneratedSecrets, "contact.admin.webhooks_generic_secret") {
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
	if containsString(second.GeneratedSecrets, "contact.admin.webhooks_generic_secret") {
		t.Fatalf("persisted webhook signing key was incorrectly reported as newly generated: %v", second.GeneratedSecrets)
	}
}

func TestSecretsFileUsesCanonicalSecretKeysOnly(t *testing.T) {
	dir := t.TempDir()
	configPath := filepath.Join(dir, "server.yml")
	contents := "server:\n  port: \"64585\"\n  token: \"adm_testtoken\"\n  cache:\n    type: memory\n    ttl: 2h\n  metrics:\n    enabled: true\n"
	if err := os.WriteFile(configPath, []byte(contents), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadFile(configPath); err != nil {
		t.Fatal(err)
	}
	secretConfig, err := os.ReadFile(filepath.Join(dir, "secrets.yml"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(secretConfig)
	for _, forbidden := range []string{"notifications:", "encryption_password:", "type: memory", "ttl: 2h", "enabled: true"} {
		if strings.Contains(text, forbidden) {
			t.Errorf("non-secret or legacy key %q was written to secrets.yml:\n%s", forbidden, text)
		}
	}
	for _, required := range []string{"server:", "token:", "security:", "encryption_key:", "metrics:", "prometheus:", "grafana:", "loki:", "pull:"} {
		if !strings.Contains(text, required) {
			t.Errorf("canonical generated secret key %q is missing from secrets.yml:\n%s", required, text)
		}
	}
}

func TestCanonicalContactWebhookKeyLoadsAndMovesToSecrets(t *testing.T) {
	dir := t.TempDir()
	configPath := filepath.Join(dir, "server.yml")
	contents := "server:\n  port: \"64586\"\ncontact:\n  admin:\n    email: admin@example.test\n    webhooks_generic: https://hooks.example.test/incoming/key\n"
	if err := os.WriteFile(configPath, []byte(contents), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.Server.Contact.Admin.Webhooks.URLs["generic"]; got != "https://hooks.example.test/incoming/key" {
		t.Fatalf("canonical webhook URL = %q", got)
	}
	mainConfig, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	secretConfig, err := os.ReadFile(filepath.Join(dir, "secrets.yml"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(mainConfig), "hooks.example.test") {
		t.Fatal("canonical webhook URL remained in server.yml")
	}
	if !strings.Contains(string(secretConfig), "webhooks_generic:") || !strings.Contains(string(secretConfig), "webhooks_generic_secret:") {
		t.Fatalf("canonical webhook URL and generated secret were not saved at their documented paths:\n%s", secretConfig)
	}
}

func TestLibSQLURLTokenMovesToCanonicalDatabaseSecret(t *testing.T) {
	dir := t.TempDir()
	configPath := filepath.Join(dir, "server.yml")
	contents := "db:\n  driver: libsql\n  url: libsql://db.example.test?authToken=database-secret\n"
	if err := os.WriteFile(configPath, []byte(contents), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Server.Database.Token != "database-secret" {
		t.Fatalf("database token = %q", cfg.Server.Database.Token)
	}
	if strings.Contains(cfg.Server.Database.URL, "authToken=") {
		t.Fatalf("libSQL URL retained token query: %q", cfg.Server.Database.URL)
	}
	mainConfig, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(mainConfig), "database-secret") || strings.Contains(string(mainConfig), "authToken=") {
		t.Fatal("database token remained in server.yml")
	}
	secretConfig, err := os.ReadFile(filepath.Join(dir, "secrets.yml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(secretConfig), "token: database-secret") {
		t.Fatalf("database token was not persisted as db.token:\n%s", secretConfig)
	}
}

func TestSMTPEnvironmentVariablesSeedFirstRunOnly(t *testing.T) {
	dir := t.TempDir()
	configPath := filepath.Join(dir, "server.yml")
	t.Setenv("SMTP_HOST", "first.smtp.test")
	t.Setenv("SMTP_PORT", "2526")
	t.Setenv("SMTP_PASSWORD", "first-secret")
	first, err := LoadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	if first.Server.Notifications.Email.SMTP.Host != "first.smtp.test" || first.Server.Notifications.Email.SMTP.Port != 2526 {
		t.Fatalf("first-run SMTP values were not seeded: %+v", first.Server.Notifications.Email.SMTP)
	}
	if first.Server.Notifications.Email.SMTP.Password != "first-secret" {
		t.Fatal("first-run SMTP password was not loaded from secrets.yml")
	}
	t.Setenv("SMTP_HOST", "later.smtp.test")
	t.Setenv("SMTP_PORT", "2527")
	t.Setenv("SMTP_PASSWORD", "later-secret")
	second, err := LoadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	if second.Server.Notifications.Email.SMTP.Host != "first.smtp.test" || second.Server.Notifications.Email.SMTP.Port != 2526 || second.Server.Notifications.Email.SMTP.Password != "first-secret" {
		t.Fatalf("SMTP environment variables overrode saved configuration after first run: %+v", second.Server.Notifications.Email.SMTP)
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
