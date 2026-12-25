package config

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func resetConfigState(t *testing.T) {
	t.Helper()
	mu.Lock()
	current = nil
	configPath = ""
	mu.Unlock()
}

func TestLoadMergedValuesReportsUnreadableSecrets(t *testing.T) {
	dir := t.TempDir()
	mainPath := filepath.Join(dir, "server.yml")
	if err := os.WriteFile(mainPath, []byte("server:\n  port: '8080'\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "secrets.yml"), []byte("server: [invalid\n"), 0600); err != nil {
		t.Fatal(err)
	}
	_, _, reasons := loadMergedValues(mainPath)
	if len(reasons) != 1 || reasons[0] != "secrets_unreadable" {
		t.Fatalf("degraded reasons = %#v, want secrets_unreadable", reasons)
	}
}

func TestLegacyDNSProviderAliasesConflictAcrossFilesAndArePreserved(t *testing.T) {
	dir := t.TempDir()
	mainPath := filepath.Join(dir, "server.yml")
	dropDir := filepath.Join(dir, "server.d")
	if err := os.MkdirAll(dropDir, 0700); err != nil {
		t.Fatal(err)
	}
	mainContent := "server:\n  ssl:\n    dns01:\n      provider: cloudflare\n"
	dropContent := "server:\n  ssl:\n    letsencrypt:\n      provider: route53\n"
	dropPath := filepath.Join(dropDir, "ssl.yml")
	if err := os.WriteFile(mainPath, []byte(mainContent), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dropPath, []byte(dropContent), 0600); err != nil {
		t.Fatal(err)
	}
	_, _, reasons := loadMergedValues(mainPath)
	if len(reasons) != 1 || reasons[0] != "config_conflict" {
		t.Fatalf("degraded reasons = %#v, want config_conflict", reasons)
	}
	for path, want := range map[string]string{mainPath: mainContent, dropPath: dropContent} {
		content, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if string(content) != want {
			t.Fatalf("conflicting source %s changed: %s", filepath.Base(path), content)
		}
		backup, err := os.ReadFile(path + ".bak")
		if err != nil || string(backup) != want {
			t.Fatalf("conflicting backup for %s = %q, %v; want source bytes", filepath.Base(path), backup, err)
		}
	}
}

func TestLegacyDNSProviderAliasesMigrateEquallyAcrossFiles(t *testing.T) {
	dir := t.TempDir()
	mainPath := filepath.Join(dir, "server.yml")
	dropDir := filepath.Join(dir, "server.d")
	if err := os.MkdirAll(dropDir, 0700); err != nil {
		t.Fatal(err)
	}
	mainContent := "server:\n  ssl:\n    dns01:\n      provider: cloudflare\n"
	dropContent := "server:\n  ssl:\n    letsencrypt:\n      provider: cloudflare\n"
	dropPath := filepath.Join(dropDir, "ssl.yml")
	if err := os.WriteFile(mainPath, []byte(mainContent), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dropPath, []byte(dropContent), 0600); err != nil {
		t.Fatal(err)
	}
	values, _, reasons := loadMergedValues(mainPath)
	if len(reasons) != 0 {
		t.Fatalf("unexpected degraded reasons: %#v", reasons)
	}
	ssl, _ := values["ssl"].(map[string]interface{})
	letsencrypt, _ := ssl["letsencrypt"].(map[string]interface{})
	if letsencrypt["dns_provider"] != "cloudflare" {
		t.Fatalf("canonical provider = %#v, want cloudflare", letsencrypt["dns_provider"])
	}
	for _, path := range []string{mainPath, dropPath} {
		content, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var migrated map[string]interface{}
		if err := yaml.Unmarshal(content, &migrated); err != nil {
			t.Fatal(err)
		}
		ssl, _ := migrated["ssl"].(map[string]interface{})
		letsencrypt, _ := ssl["letsencrypt"].(map[string]interface{})
		_, hasDNS01 := ssl["dns01"]
		_, hasLegacyProvider := letsencrypt["provider"]
		if hasDNS01 || hasLegacyProvider || letsencrypt["dns_provider"] != "cloudflare" {
			t.Fatalf("legacy provider was not rewritten in %s: %s", filepath.Base(path), content)
		}
		if _, err := os.Stat(path + ".bak"); err != nil {
			t.Fatalf("missing migration backup for %s: %v", filepath.Base(path), err)
		}
	}
}

func TestBrandingContentAcceptsPlainAndLocalizedBodies(t *testing.T) {
	var branding struct {
		Content map[string]BrandingPageContent `yaml:"content"`
	}
	input := `content:
  about:
    format: md
    body: Plain content
  terms:
    format: md
    body:
      default: Default terms
      fr: Conditions françaises
`
	if err := yaml.Unmarshal([]byte(input), &branding); err != nil {
		t.Fatalf("unmarshal branding content: %v", err)
	}
	if got := branding.Content["about"].Body.Resolve("fr"); got != "Plain content" {
		t.Fatalf("plain body fallback = %q", got)
	}
	if got := branding.Content["terms"].Body.Resolve("fr"); got != "Conditions françaises" {
		t.Fatalf("localized body = %q", got)
	}
	if got := branding.Content["terms"].Body.Resolve("de"); got != "Default terms" {
		t.Fatalf("default body fallback = %q", got)
	}
}

func TestPrivacyConfigValidationUsesSafeDefaults(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Server.Privacy.Consent.Position = "middle"
	cfg.Server.Privacy.Consent.Policy.URL = "javascript:alert(1)"
	cfg.Server.Privacy.Cookies.Essential.Description = ""
	if err := validateServerConfig(cfg); err != nil {
		t.Fatalf("validateServerConfig returned error: %v", err)
	}
	privacy := cfg.Server.Privacy
	if privacy.Consent.Position != "bottom" || privacy.Consent.Policy.URL != "/server/privacy" || privacy.Cookies.Essential.Description == "" || !privacy.Cookies.Essential.Enabled {
		t.Fatalf("unsafe privacy values were not replaced with defaults: %+v", privacy)
	}
}

func TestGetWithNoConfigLoaded(t *testing.T) {
	resetConfigState(t)
	defer resetConfigState(t)

	cfg := Get()
	if cfg == nil {
		t.Fatal("expected Get to return a default config, got nil")
	}
	if cfg.WebUI.Theme != "dark" {
		t.Errorf("expected default theme dark, got %q", cfg.WebUI.Theme)
	}
}

func TestDefaultContactAntispamPolicy(t *testing.T) {
	policy := DefaultConfig().Server.Pages.Contact.Antispam
	if !bool(policy.Honeypot) || policy.MinFillSeconds != 3 || policy.MaxAgeSeconds != 43200 || policy.PerIP != 5 || policy.PerEmail != 3 || policy.Global != 60 || policy.Window != "1h" || policy.MaxLinks != 10 || !bool(policy.RejectMarkup) || policy.Strikes != 3 || policy.BanHours != 24 || policy.ReviewMinSeconds != 2 || policy.ReviewMaxSeconds != 900 || policy.DuplicateWindowHours != 24 {
		t.Fatalf("unexpected contact antispam defaults: %#v", policy)
	}
}

func TestDefaultWebUINotificationDurations(t *testing.T) {
	settings := DefaultConfig().Notify.WebUI
	if settings.Position != "top-right" || settings.Duration != 3 || settings.WarningDuration != 5 {
		t.Fatalf("unexpected web UI notification defaults: %+v", settings)
	}
}

func TestCanonicalConfigUsesWebAndNotifySections(t *testing.T) {
	content := generateConfigYAML(DefaultConfig())
	var values map[string]interface{}
	if err := yaml.Unmarshal([]byte(content), &values); err != nil {
		t.Fatalf("generated config is invalid YAML: %v", err)
	}
	for _, section := range []string{"tor", "i2p", "db", "cache", "metrics", "notify", "web"} {
		if _, exists := values[section]; !exists {
			t.Errorf("generated config is missing canonical top-level section %q", section)
		}
	}
	notify, _ := values["notify"].(map[string]interface{})
	if _, exists := notify["email"]; !exists {
		t.Error("generated config is missing notify.email")
	}
	web, _ := values["web"].(map[string]interface{})
	for _, section := range []string{"ui", "announcements", "robots", "llms", "security"} {
		if _, exists := web[section]; !exists {
			t.Errorf("generated config is missing web.%s", section)
		}
	}
	for _, legacy := range []string{"\nweb-ui:\n", "\nweb-robots:\n", "\nweb-security:\n", "\n  database:\n", "\n  cache:\n", "\n  metrics:\n", "\n  notifications:\n    email:\n", "\nweb-llms:\n"} {
		if strings.Contains(content, legacy) {
			t.Errorf("generated config still contains legacy section %q", legacy)
		}
	}
}

func TestLegacyServerSectionsMigrateToCanonicalTopLevel(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "server.yml")
	original := "server:\n  port: '8080'\n  database:\n    driver: sqlite\n  cache:\n    type: memory\n    ttl: 1h\n  metrics:\n    enabled: false\n"
	if err := os.WriteFile(path, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	if err := migrateLegacyOverlaySections(path); err != nil {
		t.Fatal(err)
	}
	backup, err := os.ReadFile(path + ".bak")
	if err != nil || string(backup) != original {
		t.Fatalf("backup = %q, %v; want original bytes", backup, err)
	}
	values, err := readYAMLMap(path)
	if err != nil {
		t.Fatal(err)
	}
	server, _ := values["server"].(map[string]interface{})
	if len(server) != 1 || server["port"] != "8080" {
		t.Fatalf("server identity section = %#v, want only port", server)
	}
	if values["db"] == nil || values["cache"] == nil || values["metrics"] == nil {
		t.Fatalf("canonical sections missing after migration: %#v", values)
	}
}

func TestLegacyLogAndScalarSchedulerKeysMigrateWithSpecificRules(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "server.yml")
	original := "server:\n  logging:\n    level: warn\n    access_format: json\n  logs:\n    audit:\n      filename: audit.log\n      format: json\n  schedule:\n    quote_refresh: '@every 1h'\nscheduler:\n  quote_refresh:\n    enabled: true\n"
	if err := os.WriteFile(path, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	if err := migrateLegacyOverlaySections(path); err != nil {
		t.Fatal(err)
	}
	values, err := readYAMLMap(path)
	if err != nil {
		t.Fatal(err)
	}
	logConfig, _ := values["log"].(map[string]interface{})
	access, _ := logConfig["access"].(map[string]interface{})
	audit, _ := logConfig["audit"].(map[string]interface{})
	if logConfig["level"] != "warn" || access["type"] != "json" || audit["file"] != "audit.log" || audit["type"] != "json" {
		t.Fatalf("legacy log keys were not renamed: %#v", logConfig)
	}
	scheduler, _ := values["scheduler"].(map[string]interface{})
	task, _ := scheduler["quote_refresh"].(map[string]interface{})
	if task["enabled"] != true || task["schedule"] != "@every 1h" {
		t.Fatalf("legacy scalar schedule was not preserved with task fields: %#v", task)
	}
}

func TestLegacyNotificationSMTPKeysFlattenIntoCanonicalNotifySection(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "server.yml")
	original := "server:\n  notifications:\n    email:\n      smtp:\n        host: mail.example.test\n        port: 2525\n        username: operator\n        password: secret-value\n        tls: required\n      from_name: Example\n      from_email: mail@example.test\n"
	if err := os.WriteFile(path, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	if err := migrateLegacyOverlaySections(path); err != nil {
		t.Fatal(err)
	}
	values, err := readYAMLMap(path)
	if err != nil {
		t.Fatal(err)
	}
	notify, _ := values["notify"].(map[string]interface{})
	email, _ := notify["email"].(map[string]interface{})
	for key, expected := range map[string]interface{}{
		"smtp_host": "mail.example.test", "smtp_port": 2525, "smtp_username": "operator",
		"smtp_password": "secret-value", "smtp_tls": "required", "from_name": "Example", "from_email": "mail@example.test",
	} {
		if email[key] != expected {
			t.Errorf("notify.email.%s = %#v, want %#v", key, email[key], expected)
		}
	}
	server, _ := values["server"].(map[string]interface{})
	if _, exists := server["notifications"]; exists {
		t.Fatal("legacy server.notifications remains after migration")
	}
}

func TestLegacyDatabaseKeysRenameAndPromotePrimaryValues(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "server.yml")
	original := "server:\n  database:\n    type: sqlite\n    primary:\n      url: file:anime.db\n      pool:\n        max_open: 12\ndb:\n  driver: libsql\n"
	if err := os.WriteFile(path, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	if err := migrateLegacyOverlaySections(path); err != nil {
		t.Fatal(err)
	}
	values, err := readYAMLMap(path)
	if err != nil {
		t.Fatal(err)
	}
	database, _ := values["db"].(map[string]interface{})
	pool, _ := database["pool"].(map[string]interface{})
	if database["driver"] != "libsql" || database["url"] != "file:anime.db" || pool["max_open"] != 12 {
		t.Fatalf("legacy db values were not migrated with canonical precedence: %#v", database)
	}
	if _, exists := database["type"]; exists {
		t.Fatal("legacy db.type remains after migration")
	}
	if _, exists := database["primary"]; exists {
		t.Fatal("legacy db.primary remains after migration")
	}
}

func TestLegacySchedulerLogCompressionBecomesGlobalDefault(t *testing.T) {
	values := map[string]interface{}{
		"scheduler": map[string]interface{}{"log_rotation": map[string]interface{}{"compress": true}},
	}
	normalizeLegacyLogRotationCompression(values)
	logConfig, _ := values["log"].(map[string]interface{})
	if logConfig["compress"] != true {
		t.Fatalf("legacy global compression = %#v, want true", logConfig["compress"])
	}
	scheduler, _ := values["scheduler"].(map[string]interface{})
	if _, exists := scheduler["log_rotation"]; exists {
		t.Fatal("legacy log_rotation task switch remains after migration")
	}

	values = map[string]interface{}{
		"scheduler": map[string]interface{}{"log_rotation": map[string]interface{}{"compress": true}},
		"log":       map[string]interface{}{"audit": map[string]interface{}{"compress": false}},
	}
	normalizeLegacyLogRotationCompression(values)
	logConfig, _ = values["log"].(map[string]interface{})
	if _, exists := logConfig["compress"]; exists {
		t.Fatalf("legacy compression overwrote canonical audit setting: %#v", logConfig)
	}
}

func TestLoadCanonicalTopLevelSectionsIntoRuntimeSettings(t *testing.T) {
	values := map[string]interface{}{
		"server": map[string]interface{}{"port": "8080"},
		"db":     map[string]interface{}{"driver": "sqlite"},
		"cache":  map[string]interface{}{"type": "memory", "ttl": "2h"},
		"metrics": map[string]interface{}{
			"enabled": true,
		},
	}
	cfg := DefaultConfig()
	if err := unmarshalMergedConfig(values, cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.Server.Database.Driver != "sqlite" || cfg.Server.Cache.Type != "memory" || cfg.Server.Cache.TTL != "2h" || !cfg.Server.Metrics.Enabled {
		t.Fatalf("canonical top-level sections did not populate runtime settings: db=%+v cache=%+v metrics=%+v", cfg.Server.Database, cfg.Server.Cache, cfg.Server.Metrics)
	}
}

func TestLegacyOverlaySectionsMigrateToTopLevel(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "server.yml")
	original := "server:\n  tor:\n    enabled: false\n    expose: true\n  i2p:\n    enabled: true\n"
	if err := os.WriteFile(path, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	if err := migrateLegacyOverlaySections(path); err != nil {
		t.Fatal(err)
	}
	backup, err := os.ReadFile(path + ".bak")
	if err != nil || string(backup) != original {
		t.Fatalf("backup = %q, %v; want original bytes", backup, err)
	}
	values, err := readYAMLMap(path)
	if err != nil {
		t.Fatal(err)
	}
	server, _ := values["server"].(map[string]interface{})
	if _, exists := server["tor"]; exists {
		t.Fatal("legacy server.tor remains after migration")
	}
	tor, _ := values["tor"].(map[string]interface{})
	i2p, _ := values["i2p"].(map[string]interface{})
	if tor["enabled"] != false || tor["expose"] != true || i2p["enabled"] != true {
		t.Fatalf("migrated overlay values are incorrect: tor=%#v i2p=%#v", tor, i2p)
	}
}

func TestLegacyOverlaySectionsYieldToCanonicalValues(t *testing.T) {
	values := map[string]interface{}{
		"server": map[string]interface{}{"tor": map[string]interface{}{"enabled": false, "expose": true}},
		"tor":    map[string]interface{}{"enabled": true},
	}
	normalizeLegacyOverlayValues(values)
	tor, _ := values["tor"].(map[string]interface{})
	server, _ := values["server"].(map[string]interface{})
	if tor["enabled"] != true || tor["expose"] != true {
		t.Fatalf("canonical overlay precedence failed: %#v", tor)
	}
	if _, exists := server["tor"]; exists {
		t.Fatal("legacy server.tor remains after normalization")
	}
}

func TestLoadCanonicalWebAndNotifyConfig(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yml")
	content := `notify:
  email:
    smtp_host: mail.example.test
    smtp_port: 2525
    smtp_tls: starttls
    from_name: Anime
    from_email: anime@example.test
    events_startup: true
  disk_low:
    enabled: false
    threshold_percent: 88
    repeat: 12h
  webui:
    position: bottom-left
    duration: 4
web:
  ui:
    theme: light
    accent: "#ff79c6"
  announcements:
    enabled: true
    messages:
      - id: maintenance
        type: warning
        title: Maintenance
        message: Scheduled maintenance
        dismissible: true
  robots:
    allow: ["/"]
  llms:
    include_endpoints: false
    include_schemas: true
    custom_sections: ["Custom"]
  security:
    cors: "*"
`
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatalf("write canonical config: %v", err)
	}
	cfg, err := LoadFile(path)
	if err != nil {
		t.Fatalf("load canonical config: %v", err)
	}
	if cfg.Server.Notifications.Email.SMTP.Host != "mail.example.test" || cfg.Server.Notifications.Email.SMTP.Port != 2525 || cfg.Server.Notifications.Email.SMTP.TLS != "starttls" || cfg.Server.Notifications.Email.From.Name != "Anime" || cfg.Server.Notifications.Email.From.Email != "anime@example.test" || !cfg.Server.Notifications.Email.Events["startup"] {
		t.Fatalf("canonical notify.email values were not applied: %+v", cfg.Server.Notifications.Email)
	}
	if bool(cfg.Server.Notifications.DiskLow.Enabled) || cfg.Server.Notifications.DiskLow.ThresholdPercent != 88 || cfg.Server.Notifications.DiskLow.Repeat != "12h" {
		t.Fatalf("canonical notify.disk_low values were not applied: %+v", cfg.Server.Notifications.DiskLow)
	}
	if cfg.Notify.WebUI.Position != "bottom-left" || cfg.Notify.WebUI.Duration != 4 || cfg.WebUI.Theme != "light" || cfg.WebUI.Accent != "#ff79c6" {
		t.Fatalf("canonical web.ui or notify.webui values were not applied: web=%+v notify=%+v", cfg.WebUI, cfg.Notify.WebUI)
	}
	if !bool(cfg.WebUI.Notifications.Enabled) || len(cfg.WebUI.Notifications.Announcements) != 1 || cfg.WebUI.Notifications.Announcements[0].ID != "maintenance" || cfg.WebUI.Notifications.Announcements[0].Message != "Scheduled maintenance" || !bool(cfg.WebUI.Notifications.Announcements[0].Dismissible) || cfg.WebRobots.Allow[0] != "/" || cfg.WebLLMS.IncludeEndpoints || !cfg.WebLLMS.IncludeSchemas || cfg.WebLLMS.CustomSections[0] != "Custom" || cfg.WebSecurity.CORS != "*" {
		t.Fatalf("canonical web sections were not applied: ui=%+v robots=%+v llms=%+v security=%+v", cfg.WebUI, cfg.WebRobots, cfg.WebLLMS, cfg.WebSecurity)
	}
}

func TestAccentValidationUsesBuiltInForInvalidValues(t *testing.T) {
	if !validAccentColor("#ff79c6") || validAccentColor("pink") || validAccentColor("#xyzxyz") {
		t.Fatal("accent validator accepted an invalid color or rejected a valid #RRGGBB value")
	}
	cfg := DefaultConfig()
	cfg.WebUI.Accent = "pink"
	if err := validateServerConfig(cfg); err != nil {
		t.Fatalf("validate default config: %v", err)
	}
	if cfg.WebUI.Accent != "" {
		t.Fatalf("invalid accent did not fall back to the built-in palette: %q", cfg.WebUI.Accent)
	}
}

func TestAuditLogDefaultsAndPolicySerialization(t *testing.T) {
	audit := DefaultConfig().Server.Logs.Audit
	for _, category := range []string{"configuration", "security", "backup", "server"} {
		if !audit.Events[category] {
			t.Errorf("audit event category %q is not enabled by default", category)
		}
	}
	if !audit.Enabled || audit.Format != "json" || audit.Rotate != "daily" || audit.Keep != "none" || !audit.IncludeUserAgent || !audit.MaskEmails || audit.TokenUsage {
		t.Fatalf("unexpected audit defaults: %+v", audit)
	}

	cfg := DefaultConfig()
	cfg.Server.Logs.Audit.Events = map[string]bool{"security": false}
	if err := validateServerConfig(cfg); err != nil {
		t.Fatalf("validateServerConfig returned error: %v", err)
	}
	if cfg.Server.Logs.Audit.Events["security"] || !cfg.Server.Logs.Audit.Events["backup"] || !cfg.Server.Logs.Audit.Events["configuration"] {
		t.Fatalf("audit category defaults did not preserve explicit false and fill omitted values: %#v", cfg.Server.Logs.Audit.Events)
	}
	serialized := formatLogsYAML(cfg.Server.Logs)
	for _, expected := range []string{"events:", "security: false", "include_user_agent: true", "mask_emails: true", "token_usage: false"} {
		if !strings.Contains(serialized, expected) {
			t.Errorf("serialized audit config is missing %q: %s", expected, serialized)
		}
	}
}

func TestSEOVerificationConfigValidation(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Server.SEO.Verification = VerificationSEOConfig{
		Google:    strings.Repeat("g", 43),
		Bing:      "ABCDEF0123456789",
		Yandex:    "abcdef0123456789",
		Baidu:     "Baidu123",
		Pinterest: "abcdef",
		Facebook:  "facebook123",
		Custom: []CustomVerificationMeta{
			{Name: "valid-tag_1", Content: "value <&"},
			{Name: "invalid:tag", Content: "ignored"},
			{Name: "missing-content"},
			{Name: "a", Property: "b", Content: "ignored"},
		},
	}
	cfg.Server.SEO.MetaTags = map[string]string{
		"description":  "ignored",
		"valid-name":   "value",
		"invalid name": "ignored",
	}
	if err := validateServerConfig(cfg); err != nil {
		t.Fatalf("validateServerConfig returned error: %v", err)
	}
	if cfg.Server.SEO.Verification.Google == "" || cfg.Server.SEO.Verification.Bing == "" || cfg.Server.SEO.Verification.Yandex == "" || cfg.Server.SEO.Verification.Baidu == "" || cfg.Server.SEO.Verification.Pinterest == "" || cfg.Server.SEO.Verification.Facebook == "" {
		t.Fatal("valid provider verification codes were rejected")
	}
	if len(cfg.Server.SEO.Verification.Custom) != 1 || cfg.Server.SEO.Verification.Custom[0].Name != "valid-tag_1" {
		t.Fatalf("custom verification validation produced %#v", cfg.Server.SEO.Verification.Custom)
	}
	if len(cfg.Server.SEO.MetaTags) != 1 || cfg.Server.SEO.MetaTags["valid-name"] != "value" {
		t.Fatalf("custom meta tag validation produced %#v", cfg.Server.SEO.MetaTags)
	}
	cfg.Server.SEO.Verification.Google = strings.Repeat("g", 44)
	if err := validateServerConfig(cfg); err != nil {
		t.Fatalf("validateServerConfig returned error for invalid provider tag: %v", err)
	}
	if cfg.Server.SEO.Verification.Google != "" {
		t.Fatal("invalid provider verification code was retained")
	}
}

func TestSaveCurrentWithNoConfigLoaded(t *testing.T) {
	resetConfigState(t)
	defer resetConfigState(t)

	if err := SaveCurrent(); err == nil {
		t.Fatal("expected error when no configuration is loaded")
	}
}

func TestSetPortWithNoConfigLoaded(t *testing.T) {
	resetConfigState(t)
	defer resetConfigState(t)

	if err := SetPort("9999"); err != nil {
		t.Fatalf("SetPort returned error: %v", err)
	}
	if Get().Server.Port != "9999" {
		t.Errorf("expected port 9999, got %q", Get().Server.Port)
	}
}

func TestSaveConfigInvalidDirectory(t *testing.T) {
	dir := t.TempDir()
	blocker := filepath.Join(dir, "blocker")
	if err := os.WriteFile(blocker, []byte("x"), 0644); err != nil {
		t.Fatalf("failed to write blocker file: %v", err)
	}
	// blocker is a file, not a directory, so MkdirAll underneath it must fail.
	path := filepath.Join(blocker, "sub", "config.yml")

	if err := Save(path, DefaultConfig()); err == nil {
		t.Fatal("expected error saving config under a file path")
	}
}

func TestSaveConfigWriteFileFails(t *testing.T) {
	dir := t.TempDir()
	// path is itself a directory, so os.WriteFile underneath saveConfig must fail.
	path := filepath.Join(dir, "config.yml")
	if err := os.MkdirAll(path, 0755); err != nil {
		t.Fatalf("failed to create directory at config path: %v", err)
	}

	if err := Save(path, DefaultConfig()); err == nil {
		t.Fatal("expected error writing config to a directory path")
	}
}

func TestLoadReadFileFails(t *testing.T) {
	dir := t.TempDir()
	// path is a directory, so os.Stat succeeds but os.ReadFile must fail.
	path := filepath.Join(dir, "config.yml")
	if err := os.MkdirAll(path, 0755); err != nil {
		t.Fatalf("failed to create directory at config path: %v", err)
	}

	if _, err := LoadFile(path); err == nil {
		t.Fatal("expected error reading config from a directory path")
	}
}

func TestMigrateYmlToYamlMigratesFromSibling(t *testing.T) {
	dir := t.TempDir()
	yamlPath := filepath.Join(dir, "config.yaml")
	ymlPath := filepath.Join(dir, "config.yml")
	if err := os.WriteFile(yamlPath, []byte("server:\n  port: \"5555\"\n"), 0644); err != nil {
		t.Fatalf("failed to write test config: %v", err)
	}

	cfg, err := LoadFile(ymlPath)
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	if cfg.Server.Port != "5555" {
		t.Errorf("expected port 5555, got %q", cfg.Server.Port)
	}
	if _, err := os.Stat(ymlPath); err != nil {
		t.Errorf("expected migrated .yml file to exist: %v", err)
	}
}

func TestDefaultConfig(t *testing.T) {
	cfg := DefaultConfig()
	if cfg.Tor.Expose {
		t.Fatal("Tor hostname exposure must be disabled by default")
	}
	if cfg.I2P.Expose {
		t.Fatal("I2P hostname exposure must be disabled by default")
	}
	if cfg.Server.GeoIP.UnknownBehavior != "allow" || cfg.Server.GeoIP.TorBehavior != "allow" {
		t.Fatalf("GeoIP unknown/Tor behavior defaults = %q/%q, want allow/allow", cfg.Server.GeoIP.UnknownBehavior, cfg.Server.GeoIP.TorBehavior)
	}
	healthProbe := cfg.Server.Scheduler.Tasks["health_probe"]
	if healthProbe.Schedule != "@every 30s" || healthProbe.Enabled == nil || !*healthProbe.Enabled {
		t.Fatalf("health probe defaults = %#v, want enabled every 30 seconds", healthProbe)
	}

	if cfg.Server.Address != "[::]" {
		t.Errorf("expected default address [::], got %q", cfg.Server.Address)
	}
	if cfg.Server.Mode != "production" {
		t.Errorf("expected default mode production, got %q", cfg.Server.Mode)
	}
	if cfg.Server.I18n.DefaultLanguage != "en" || len(cfg.Server.I18n.AvailableLanguages) != 6 {
		t.Errorf("expected the default i18n configuration to enable the six required languages, got %#v", cfg.Server.I18n)
	}
	if cfg.Server.Branding.Title == "" || cfg.Server.Branding.Description == "" || cfg.Server.SEO.TitleSeparator != " - " {
		t.Errorf("expected branding and SEO defaults, got branding=%#v seo=%#v", cfg.Server.Branding, cfg.Server.SEO)
	}
	if cfg.Server.Update.Branch != "stable" {
		t.Errorf("expected stable update channel, got %q", cfg.Server.Update.Branch)
	}
	if cfg.WebUI.Theme != "dark" {
		t.Errorf("expected default theme dark, got %q", cfg.WebUI.Theme)
	}
	if cfg.WebSecurity.CORS != "*" {
		t.Errorf("expected default CORS *, got %q", cfg.WebSecurity.CORS)
	}
}

func TestValidateGeoIPBehavior(t *testing.T) {
	for _, test := range []struct{ input, want string }{
		{"", "allow"}, {"allow", "allow"}, {"ALLOW", "allow"}, {"block", "block"}, {"invalid", "allow"},
	} {
		if got := validateGeoIPBehavior(test.input, "server.geoip.unknown_behavior"); got != test.want {
			t.Errorf("validateGeoIPBehavior(%q) = %q, want %q", test.input, got, test.want)
		}
	}
}

func TestCacheConfigurationDefaultsAndURLSelection(t *testing.T) {
	settings := DefaultConfig().Server.Cache
	if settings.Type != "memory" || settings.PoolSize != 10 || settings.MinIdle != 2 {
		t.Fatalf("unexpected cache defaults: %+v", settings)
	}
	settings.URL = "valkeys://:secret@cache.example.test:6379/2"
	if err := validateCacheConfig(&settings); err != nil {
		t.Fatal(err)
	}
	if settings.Type != "valkey" || !settings.TLS {
		t.Fatalf("cache URL did not select Valkey TLS: %+v", settings)
	}
	settings.URL = ("jdbc" + ":" + "redis" + ":" + "/" + "/" + "cache.example.test")
	if err := validateCacheConfig(&settings); err == nil || !strings.Contains(err.Error(), "use the URL form") {
		t.Fatalf("invalid cache URL error=%v", err)
	}
}

func TestLoadLegacyUpdateChannel(t *testing.T) {
	path := filepath.Join(t.TempDir(), "server.yml")
	if err := os.WriteFile(path, []byte("server:\n  update_branch: daily\n"), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Server.Update.Branch != "daily" {
		t.Fatalf("legacy update channel = %q", cfg.Server.Update.Branch)
	}
	if err := Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(content), "update_branch:") || !strings.Contains(string(content), "branch: \"daily\"") {
		t.Fatalf("canonical update channel not written: %s", content)
	}
}

func TestLoadRemovesLegacyGeoIPEnabledSetting(t *testing.T) {
	path := filepath.Join(t.TempDir(), "server.yml")
	input := "server:\n  port: \"5555\"\n  geoip:\n    enabled: false\n    deny_countries: []\n"
	if err := os.WriteFile(path, []byte(input), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadFile(path); err != nil {
		t.Fatal(err)
	}
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var values map[string]interface{}
	if err := yaml.Unmarshal(content, &values); err != nil {
		t.Fatalf("decode migrated config: %v", err)
	}
	server, _ := values["server"].(map[string]interface{})
	geoip, _ := server["geoip"].(map[string]interface{})
	if _, exists := geoip["enabled"]; exists {
		t.Fatalf("legacy GeoIP enabled key remains in migrated config: %s", content)
	}
}

func TestLoadRemovesLegacyGeoIPEnabledFromDropin(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "server.yml")
	dropinDir := filepath.Join(dir, "server.d")
	if err := os.MkdirAll(dropinDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("server:\n  port: \"5555\"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	dropinPath := filepath.Join(dropinDir, "security.yml")
	if err := os.WriteFile(dropinPath, []byte("server:\n  geoip:\n    enabled: false\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadFile(path); err != nil {
		t.Fatal(err)
	}
	content, err := os.ReadFile(dropinPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(content), "enabled:") {
		t.Fatalf("legacy GeoIP setting remains in the source drop-in: %s", content)
	}
}

func TestLoadCreatesDefaultWhenMissing(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yml")

	cfg, err := LoadFile(path)
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	if cfg.WebUI.Theme != "dark" {
		t.Errorf("expected default theme, got %q", cfg.WebUI.Theme)
	}
	if !strings.HasPrefix(cfg.Server.Token, "adm_") || len(cfg.Server.Token) != 36 {
		t.Errorf("expected a generated 32-character operator token, got %q", cfg.Server.Token)
	}
	if !containsString(cfg.GeneratedSecrets, "server.token") {
		t.Errorf("first-run operator token is not marked for audit: %v", cfg.GeneratedSecrets)
	}
	configData, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(configData), cfg.Server.Token) {
		t.Fatal("first-run operator token remained in the main config file")
	}
	secretData, err := os.ReadFile(filepath.Join(dir, "secrets.yml"))
	if err != nil || !strings.Contains(string(secretData), cfg.Server.Token) {
		t.Fatalf("operator token was not saved to secrets.yml: %v", err)
	}
	port, err := strconv.Atoi(cfg.Server.Port)
	if err != nil || port < 64000 || port > 64999 {
		t.Errorf("expected default port in 64000-64999, got %q", cfg.Server.Port)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("expected config file to be created: %v", err)
	}
}

func TestI2PEnabledEnvironmentSeedsOnlyFirstRun(t *testing.T) {
	t.Setenv("I2P_ENABLED", "false")
	path := filepath.Join(t.TempDir(), "server.yml")
	cfg, err := LoadFile(path)
	if err != nil {
		t.Fatalf("first LoadFile() error = %v", err)
	}
	if cfg.I2P.Enabled {
		t.Fatal("I2P_ENABLED=false did not seed the first-run config")
	}
	cfg.I2P.Enabled = true
	if err := Save(path, cfg); err != nil {
		t.Fatalf("Save() error = %v", err)
	}
	loaded, err := LoadFile(path)
	if err != nil {
		t.Fatalf("subsequent LoadFile() error = %v", err)
	}
	if !loaded.I2P.Enabled {
		t.Fatal("I2P_ENABLED overrode the saved setting after first run")
	}
}

func TestLoadExistingFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yml")

	content := `server:
  port: "9999"
  address: "127.0.0.1"
  contact:
    dpo:
      name: "Privacy Officer"
      email: "dpo@example.test"
    general:
      email: "privacy@example.test"
web-ui:
  theme: "light"
`
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatalf("failed to write test config: %v", err)
	}

	cfg, err := LoadFile(path)
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	if cfg.Server.Port != "9999" {
		t.Errorf("expected port 9999, got %q", cfg.Server.Port)
	}
	if cfg.WebUI.Theme != "light" {
		t.Errorf("expected theme light, got %q", cfg.WebUI.Theme)
	}
	if cfg.Server.Contact.DPO.Name != "Privacy Officer" || cfg.Server.Contact.DPO.Email != "dpo@example.test" || cfg.Server.Contact.General.Email != "privacy@example.test" {
		t.Errorf("DPO contact configuration was not loaded: %+v", cfg.Server.Contact)
	}
	if !strings.HasPrefix(cfg.Server.Token, "adm_") || len(cfg.Server.Token) != 36 {
		t.Errorf("expected missing operator token to be generated, got %q", cfg.Server.Token)
	}
}

func TestLoadInvalidYAML(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yml")

	if err := os.WriteFile(path, []byte("not: [valid: yaml"), 0644); err != nil {
		t.Fatalf("failed to write test config: %v", err)
	}

	if _, err := LoadFile(path); err == nil {
		t.Fatal("expected error for invalid YAML")
	}
}

func TestLoadIgnoresUnknownFieldsAndKeepsDefaults(t *testing.T) {
	path := filepath.Join(t.TempDir(), "server.yml")
	if err := os.WriteFile(path, []byte("server:\n  unknown_setting: true\n"), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadFile(path)
	if err != nil {
		t.Fatalf("Load returned error for an unknown setting: %v", err)
	}
	port, err := strconv.Atoi(cfg.Server.Port)
	if err != nil || port < 64000 || port > 64999 {
		t.Fatalf("unknown setting produced invalid default port %q", cfg.Server.Port)
	}
}

func TestLoadUsesFlexibleBooleanValues(t *testing.T) {
	path := filepath.Join(t.TempDir(), "server.yml")
	content := "server:\n  port: \"64580\"\n  metrics:\n    enabled: nope\n    include_system: on\n    include_app: deny\nweb-ui:\n  notifications:\n    enabled: yup\n"
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadFile(path)
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	if cfg.Server.Metrics.Enabled || !cfg.Server.Metrics.IncludeSystem || cfg.Server.Metrics.IncludeApp || !cfg.WebUI.Notifications.Enabled {
		t.Fatalf("flexible boolean settings parsed unexpectedly: %#v", cfg)
	}
}

func TestMigrateYamlToYml(t *testing.T) {
	dir := t.TempDir()
	yamlPath := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(yamlPath, []byte("server:\n  port: \"1234\"\n"), 0644); err != nil {
		t.Fatalf("failed to write test config: %v", err)
	}

	cfg, err := LoadFile(yamlPath)
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	if cfg.Server.Port != "1234" {
		t.Errorf("expected port 1234, got %q", cfg.Server.Port)
	}

	ymlPath := filepath.Join(dir, "config.yml")
	if _, err := os.Stat(ymlPath); err != nil {
		t.Errorf("expected migrated .yml file to exist: %v", err)
	}
	if _, err := os.Stat(yamlPath); !os.IsNotExist(err) {
		t.Errorf("expected original .yaml file to be renamed away")
	}
}

func TestSaveAndGet(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yml")

	cfg := DefaultConfig()
	cfg.Server.Port = "8080"

	if err := Save(path, cfg); err != nil {
		t.Fatalf("Save returned error: %v", err)
	}

	got := Get()
	if got.Server.Port != "8080" {
		t.Errorf("expected port 8080, got %q", got.Server.Port)
	}
}

func TestSaveNilConfig(t *testing.T) {
	if err := Save("", nil); err == nil {
		t.Fatal("expected error for nil config")
	}
}

func TestSaveCurrent(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yml")

	cfg := DefaultConfig()
	cfg.Server.Port = "7000"
	if err := Save(path, cfg); err != nil {
		t.Fatalf("Save returned error: %v", err)
	}

	if err := SaveCurrent(); err != nil {
		t.Fatalf("SaveCurrent returned error: %v", err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("failed to read saved config: %v", err)
	}
	if !strings.Contains(string(data), "7000") {
		t.Error("expected saved config file to contain updated port")
	}
}

func TestSetPort(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yml")

	if _, err := LoadFile(path); err != nil {
		t.Fatalf("Load returned error: %v", err)
	}

	if err := SetPort("4242"); err != nil {
		t.Fatalf("SetPort returned error: %v", err)
	}
	if Get().Server.Port != "4242" {
		t.Errorf("expected port 4242, got %q", Get().Server.Port)
	}
}

func TestGetTheme(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yml")
	if _, err := LoadFile(path); err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	if GetTheme() != "dark" {
		t.Errorf("expected theme dark, got %q", GetTheme())
	}
}

func TestGetCORS(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yml")

	cfg := DefaultConfig()
	cfg.WebSecurity.CORS = ""
	if err := Save(path, cfg); err != nil {
		t.Fatalf("Save returned error: %v", err)
	}
	if GetCORS() != "*" {
		t.Errorf("expected fallback CORS *, got %q", GetCORS())
	}

	cfg.WebSecurity.CORS = "https://example.com"
	if err := Save(path, cfg); err != nil {
		t.Fatalf("Save returned error: %v", err)
	}
	if GetCORS() != "https://example.com" {
		t.Errorf("expected configured CORS, got %q", GetCORS())
	}
}

func TestFormatStringSlice(t *testing.T) {
	if got := formatStringSlice(nil); got != "[]" {
		t.Errorf("expected [], got %q", got)
	}
	if got := formatStringSlice([]string{"/a", "/b"}); got != `["/a", "/b"]` {
		t.Errorf("unexpected result: %q", got)
	}
}

func TestParseBool(t *testing.T) {
	for _, test := range []struct {
		value string
		want  bool
	}{
		{value: "1", want: true},
		{value: "YES", want: true},
		{value: "enabled", want: true},
		{value: "oui", want: true},
		{value: "0", want: false},
		{value: "No", want: false},
		{value: "disabled", want: false},
		{value: "niet", want: false},
	} {
		got, err := ParseBool(test.value, !test.want)
		if err != nil {
			t.Fatalf("ParseBool(%q) returned error: %v", test.value, err)
		}
		if got != test.want {
			t.Errorf("ParseBool(%q) = %v, want %v", test.value, got, test.want)
		}
	}

	if got, err := ParseBool("", true); err != nil || !got {
		t.Errorf("ParseBool empty default = %v, %v; want true, nil", got, err)
	}
	if _, err := ParseBool("maybe", false); err == nil {
		t.Error("ParseBool accepted an invalid value")
	}
}

func TestLoadMergesOrderedYAMLDropins(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "server.yml")
	if err := os.WriteFile(path, []byte("server:\n  mode: production\n"), 0600); err != nil {
		t.Fatal(err)
	}
	dropDir := filepath.Join(dir, "server.d")
	if err := os.MkdirAll(dropDir, 0700); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{
		"20-theme.yml": "web-ui:\n  theme: light\n",
		"10-theme.yml": "web-ui:\n  theme: dark\n",
	} {
		if err := os.WriteFile(filepath.Join(dropDir, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	cfg, err := LoadFile(path)
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	if cfg.Server.Mode != "production" || cfg.WebUI.Theme != "light" {
		t.Fatalf("merged values: mode=%q theme=%q", cfg.Server.Mode, cfg.WebUI.Theme)
	}
}

func TestConfigurationDropinDirectoryMigratesLegacyDirectory(t *testing.T) {
	dir := t.TempDir()
	legacyDir := filepath.Join(dir, "yaml.d")
	if err := os.MkdirAll(legacyDir, 0700); err != nil {
		t.Fatal(err)
	}
	legacyFile := filepath.Join(legacyDir, "10-settings.yml")
	if err := os.WriteFile(legacyFile, []byte("server:\n  mode: development\n"), 0600); err != nil {
		t.Fatal(err)
	}

	got := configurationDropinDirectory(dir)
	want := filepath.Join(dir, "server.d")
	if got != want {
		t.Fatalf("configurationDropinDirectory() = %q, want %q", got, want)
	}
	if _, err := os.Stat(legacyDir); !os.IsNotExist(err) {
		t.Fatalf("legacy directory still exists after migration: %v", err)
	}
	if _, err := os.Stat(filepath.Join(want, "10-settings.yml")); err != nil {
		t.Fatalf("drop-in was not preserved during migration: %v", err)
	}
}

func TestConfigurationDropinDirectoryPrefersCurrentDirectory(t *testing.T) {
	dir := t.TempDir()
	currentDir := filepath.Join(dir, "server.d")
	legacyDir := filepath.Join(dir, "yaml.d")
	for _, path := range []string{currentDir, legacyDir} {
		if err := os.MkdirAll(path, 0700); err != nil {
			t.Fatal(err)
		}
	}

	if got := configurationDropinDirectory(dir); got != currentDir {
		t.Fatalf("configurationDropinDirectory() = %q, want %q", got, currentDir)
	}
	if _, err := os.Stat(legacyDir); err != nil {
		t.Fatalf("legacy directory was changed despite current directory existing: %v", err)
	}
}

func TestGeneratedOperatorTokenIsStoredOnlyInSecrets(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "server.yml")
	cfg, err := LoadFile(path)
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	if !strings.HasPrefix(cfg.Server.Token, "adm_") {
		t.Fatalf("generated operator token has invalid prefix: %q", cfg.Server.Token)
	}
	mainConfig, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(mainConfig), "# Base configuration. Files in server.d/ override it, credentials are in secrets.yml; see docs/configuration.md.\n") {
		t.Fatal("generated server.yml has an unexpected header comment")
	}
	secrets, err := os.ReadFile(filepath.Join(dir, "secrets.yml"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(mainConfig), cfg.Server.Token) || !strings.Contains(string(secrets), cfg.Server.Token) {
		t.Fatal("generated operator token must appear only in secrets.yml")
	}
	info, err := os.Stat(filepath.Join(dir, "secrets.yml"))
	if err != nil {
		t.Fatalf("stat secrets.yml: %v", err)
	}
	if info.Mode().Perm() != 0600 {
		t.Fatalf("secrets permissions=%v", info.Mode().Perm())
	}
}

func TestEarlyServerSettingsIncludesDaemonizeAndPIDFileDropins(t *testing.T) {
	dir := t.TempDir()
	configPath := filepath.Join(dir, "server.yml")
	if err := os.WriteFile(configPath, []byte("server:\n  port: 8080\n  address: 127.0.0.1\n  daemonize: false\n  pidfile: false\n"), 0600); err != nil {
		t.Fatal(err)
	}
	dropinDir := filepath.Join(dir, "server.d")
	if err := os.MkdirAll(dropinDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dropinDir, "runtime.yml"), []byte("server:\n  daemonize: true\n  pidfile: true\n"), 0600); err != nil {
		t.Fatal(err)
	}
	port, address, daemonize, pidfile, err := EarlyServerSettings(configPath)
	if err != nil {
		t.Fatalf("EarlyServerSettings returned error: %v", err)
	}
	if port != "8080" || address != "127.0.0.1" || !daemonize || !pidfile {
		t.Fatalf("early settings = (%q, %q, %t, %t), want (8080, 127.0.0.1, true, true)", port, address, daemonize, pidfile)
	}
}

func TestEarlyServerSettingsDefaultsPIDFileEnabled(t *testing.T) {
	path := filepath.Join(t.TempDir(), "server.yml")
	if err := os.WriteFile(path, []byte("server:\n  port: 8080\n"), 0600); err != nil {
		t.Fatal(err)
	}
	_, _, daemonize, pidfile, err := EarlyServerSettings(path)
	if err != nil {
		t.Fatalf("EarlyServerSettings returned error: %v", err)
	}
	if daemonize || !pidfile {
		t.Fatalf("early defaults daemonize=%t pidfile=%t, want false and true", daemonize, pidfile)
	}
}
