package config

import (
	"crypto/rand"
	"fmt"
	"log"
	"math/big"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	_ "time/tzdata"

	"github.com/apimgr/anime/src/common/i18n"
	i2pmanager "github.com/apimgr/anime/src/i2p"
	"github.com/apimgr/anime/src/paths"
	tormanager "github.com/apimgr/anime/src/tor"
	"gopkg.in/yaml.v3"
)

// Config represents the complete server configuration
type Config struct {
	ConfigDir        string            `yaml:"-"`
	DataDir          string            `yaml:"-"`
	Arguments        []string          `yaml:"-"`
	CommandLine      CLIOptions        `yaml:"-"`
	Version          string            `yaml:"-"`
	CommitID         string            `yaml:"-"`
	BuildEpoch       string            `yaml:"-"`
	OfficialSite     string            `yaml:"-"`
	GeneratedSecrets []string          `yaml:"-"`
	DegradedReasons  []string          `yaml:"-"`
	CLI              CLIConfig         `yaml:"cli"`
	Data             DataConfig        `yaml:"data"`
	Server           ServerSettings    `yaml:"server"`
	Tor              tormanager.Config `yaml:"tor"`
	I2P              i2pmanager.Config `yaml:"i2p"`
	WebUI            WebUIConfig       `yaml:"web-ui"`
	Notify           NotifyConfig      `yaml:"notify"`
	WebRobots        WebRobotsConfig   `yaml:"web-robots"`
	WebSecurity      WebSecurityConfig `yaml:"web-security"`
	WebLLMS          WebLLMSConfig     `yaml:"web-llms"`
}

// CLIOptions contains arguments and early path overrides parsed before application startup.
type CLIOptions struct {
	Address, Port, BaseURL                           string
	ConfigDir, DataDir, CacheDir, LogsDir, BackupDir string
	PIDFile, Color, Language, Shell                  string
	Service, Maintenance, Mode, Update               string
	Version, Status, Help, Debug, Daemonize          bool
}

// ServerConfig is the aggregate configuration passed from the entry point to the application.
type ServerConfig = Config

type DataConfig struct {
	SecurityDir string          `yaml:"security_dir"`
	CVE         CVEDataConfig   `yaml:"cve"`
	Trivy       TrivyDataConfig `yaml:"trivy"`
}
type CVEDataConfig struct {
	Source string `yaml:"source"`
}
type TrivyDataConfig struct {
	Enabled bool   `yaml:"enabled"`
	Source  string `yaml:"source"`
}

// CLIConfig contains settings for operator-provisioned CLI binary downloads.
type CLIConfig struct {
	BinaryDownload CLIBinaryDownloadConfig `yaml:"binary_download"`
}
type CLIBinaryDownloadConfig struct {
	Dir         string `yaml:"dir"`
	RequireAuth bool   `yaml:"require_auth"`
}

// ServerSettings contains server-related settings.
type ServerSettings struct {
	Port               string                    `yaml:"port"`
	Token              string                    `yaml:"token"`
	FQDN               string                    `yaml:"fqdn"`
	Address            string                    `yaml:"address"`
	BaseURL            string                    `yaml:"baseurl"`
	Daemonize          Boolean                   `yaml:"daemonize"`
	PIDFile            Boolean                   `yaml:"pid"`
	Mode               string                    `yaml:"mode"`
	Healthz            HealthzConfig             `yaml:"healthz"`
	Update             UpdateConfig              `yaml:"update"`
	LegacyUpdateBranch string                    `yaml:"update_branch,omitempty"`
	Scheduler          SchedulerConfig           `yaml:"scheduler"`
	Maintenance        MaintenanceConfig         `yaml:"maintenance"`
	GeoIP              GeoIPConfig               `yaml:"geoip"`
	Metrics            MetricsConfig             `yaml:"metrics"`
	Backup             BackupConfig              `yaml:"backup"`
	Restore            RestoreConfig             `yaml:"restore"`
	Compliance         ComplianceConfig          `yaml:"compliance"`
	Logging            LoggingConfig             `yaml:"logging"`
	Logs               LogsConfig                `yaml:"logs"`
	SSL                ServerSSLConfig           `yaml:"ssl"`
	Database           DatabaseConfig            `yaml:"database"`
	Cache              CacheConfig               `yaml:"cache"`
	Notifications      ServerNotificationsConfig `yaml:"notifications"`
	Security           ServerSecurityConfig      `yaml:"security"`
	Privacy            PrivacyConfig             `yaml:"privacy"`
	Contact            ContactConfig             `yaml:"contact"`
	Pages              PagesConfig               `yaml:"pages"`
	I18n               I18nConfig                `yaml:"i18n"`
	Branding           BrandingConfig            `yaml:"branding"`
	SEO                SEOConfig                 `yaml:"seo"`
	Tokens             TokensConfig              `yaml:"tokens"`
	RateLimit          RateLimitConfig           `yaml:"rate_limit"`
	TrustedProxies     TrustedProxiesConfig      `yaml:"trusted_proxies"`
}

type HealthzConfig struct {
	Root HealthzRootConfig `yaml:"root"`
}

type HealthzRootConfig struct {
	Enabled bool `yaml:"enabled"`
}

type I18nConfig struct {
	DefaultLanguage    string   `yaml:"default_language"`
	AvailableLanguages []string `yaml:"available_languages"`
}

type BrandingConfig struct {
	Title       string                         `yaml:"title"`
	Tagline     string                         `yaml:"tagline"`
	Description string                         `yaml:"description"`
	Favicon     string                         `yaml:"favicon"`
	Logo        string                         `yaml:"logo"`
	Content     map[string]BrandingPageContent `yaml:"content"`
}

type BrandingPageContent struct {
	Format string               `yaml:"format"`
	Body   LocalizedContentBody `yaml:"body"`
}

type SEOConfig struct {
	Keywords       []string              `yaml:"keywords"`
	Author         string                `yaml:"author"`
	OGImage        string                `yaml:"og_image"`
	TwitterHandle  string                `yaml:"twitter_handle"`
	TitleSeparator string                `yaml:"title_separator"`
	Canonical      string                `yaml:"canonical"`
	Noindex        Boolean               `yaml:"noindex"`
	MetaTags       map[string]string     `yaml:"meta_tags"`
	OpenGraph      OpenGraphSEOConfig    `yaml:"opengraph"`
	Twitter        TwitterSEOConfig      `yaml:"twitter"`
	Verification   VerificationSEOConfig `yaml:"verification"`
	Sitemap        SitemapSEOConfig      `yaml:"sitemap"`
	Feed           FeedSEOConfig         `yaml:"feed"`
}

type SitemapSEOConfig struct {
	MaxURLs       int  `yaml:"max_urls"`
	IncludeImages bool `yaml:"include_images"`
}

type FeedSEOConfig struct {
	MaxItems int    `yaml:"max_items"`
	Title    string `yaml:"title"`
}

type VerificationSEOConfig struct {
	Google    string                   `yaml:"google"`
	Bing      string                   `yaml:"bing"`
	Yandex    string                   `yaml:"yandex"`
	Baidu     string                   `yaml:"baidu"`
	Pinterest string                   `yaml:"pinterest"`
	Facebook  string                   `yaml:"facebook"`
	Custom    []CustomVerificationMeta `yaml:"custom"`
}

type CustomVerificationMeta struct {
	Name     string `yaml:"name"`
	Property string `yaml:"property"`
	Content  string `yaml:"content"`
}

type OpenGraphSEOConfig struct {
	Enabled  Boolean `yaml:"enabled"`
	Type     string  `yaml:"type"`
	SiteName string  `yaml:"site_name"`
}

type TwitterSEOConfig struct {
	Enabled Boolean `yaml:"enabled"`
	Card    string  `yaml:"card"`
	Creator string  `yaml:"creator"`
}

type RateLimitConfig struct {
	Read         RateLimitWindow `yaml:"read"`
	Write        RateLimitWindow `yaml:"write"`
	Health       RateLimitWindow `yaml:"health"`
	Strict       RateLimitWindow `yaml:"strict"`
	AuthFailures RateLimitWindow `yaml:"auth_failures"`
	GlobalBurst  int             `yaml:"global_burst"`
}

type TrustedProxiesConfig struct {
	Additional     []string `yaml:"additional"`
	ClientIPHeader string   `yaml:"client_ip_header"`
}

type RateLimitWindow struct {
	Requests int `yaml:"requests"`
	Window   int `yaml:"window"`
}

type TokensConfig struct {
	MaxLinked     int    `yaml:"max_linked"`
	CookieMaxAge  string `yaml:"cookie_max_age"`
	IdlePurgeDays int    `yaml:"idle_purge_days"`
}

// ContactConfig contains public privacy contact details.
type ContactConfig struct {
	DPO      DPOContactConfig     `yaml:"dpo"`
	General  GeneralContactConfig `yaml:"general"`
	Abuse    GeneralContactConfig `yaml:"abuse"`
	Admin    GeneralContactConfig `yaml:"admin"`
	Security GeneralContactConfig `yaml:"security"`
}

type ServerSecurityConfig struct {
	EncryptionKey        string                `yaml:"encryption_key"`
	EncryptionKeyVersion int                   `yaml:"encryption_key_version"`
	Allowlist            []string              `yaml:"allowlist"`
	Reports              SecurityReportsConfig `yaml:"reports"`
	Blocklists           BlocklistsConfig      `yaml:"blocklists"`
}

type BlocklistsConfig struct {
	Enabled      bool                    `yaml:"enabled"`
	ExtraSources []BlocklistSourceConfig `yaml:"extra_sources"`
}
type BlocklistSourceConfig struct {
	ID      string `yaml:"id"`
	Type    string `yaml:"type"`
	URL     string `yaml:"url"`
	Enabled *bool  `yaml:"enabled"`
}

type SecurityReportsConfig struct {
	RetentionDays int `yaml:"retention_days"`
}

type PrivacyConfig struct {
	Data       PrivacyDataConfig       `yaml:"data"`
	Retention  PrivacyRetentionConfig  `yaml:"retention"`
	Consent    PrivacyConsentConfig    `yaml:"consent"`
	Cookies    PrivacyCookieCategories `yaml:"cookies"`
	ThirdParty PrivacyThirdPartyConfig `yaml:"third_party"`
}

type PrivacyDataConfig struct {
	Sold           bool                      `yaml:"sold"`
	StoredOnServer bool                      `yaml:"stored_on_server"`
	Sharing        []PrivacySharingCondition `yaml:"sharing"`
}

type PrivacySharingCondition struct {
	Condition string `yaml:"condition"`
	When      string `yaml:"when"`
	Data      string `yaml:"data"`
}

type PrivacyRetentionConfig struct {
	Period            string `yaml:"period"`
	ExportAvailable   bool   `yaml:"export_available"`
	DeletionAvailable bool   `yaml:"deletion_available"`
}

type PrivacyConsentConfig struct {
	ShowUntilAcknowledged bool   `yaml:"show_until_acknowledged"`
	Message               string `yaml:"message"`
	MessageIfSold         string `yaml:"message_if_sold"`
	Policy                struct {
		Text string `yaml:"text"`
		URL  string `yaml:"url"`
	} `yaml:"policy"`
	Buttons struct {
		Decline string `yaml:"decline"`
		Accept  string `yaml:"accept"`
	} `yaml:"buttons"`
	Position        string `yaml:"position"`
	ShowPreferences bool   `yaml:"show_preferences"`
	PreferencesText string `yaml:"preferences_text"`
}

type PrivacyCookieCategories struct {
	Essential   PrivacyCookieCategory  `yaml:"essential"`
	Preferences PrivacyCookieCategory  `yaml:"preferences"`
	Analytics   PrivacyAnalyticsCookie `yaml:"analytics"`
}

type PrivacyCookieCategory struct {
	Enabled     bool   `yaml:"enabled"`
	Description string `yaml:"description"`
}

type PrivacyAnalyticsCookie struct {
	PrivacyCookieCategory    `yaml:",inline"`
	DescriptionSuffixNotSold string `yaml:"description_suffix_not_sold"`
	DescriptionSuffixSold    string `yaml:"description_suffix_sold"`
}

type PrivacyThirdPartyConfig struct {
	Services []PrivacyThirdPartyService `yaml:"services"`
}

type PrivacyThirdPartyService struct {
	Name      string `yaml:"name"`
	Purpose   string `yaml:"purpose"`
	DataSent  string `yaml:"data_sent"`
	PolicyURL string `yaml:"policy_url"`
}

type PagesConfig struct {
	Contact ContactPageConfig `yaml:"contact"`
}

type ContactPageConfig struct {
	Enabled          Boolean               `yaml:"enabled"`
	Captcha          string                `yaml:"captcha"`
	CaptchaSiteKey   string                `yaml:"captcha_site_key"`
	CaptchaSecretKey string                `yaml:"captcha_secret_key"`
	Antispam         ContactAntispamConfig `yaml:"antispam"`
	SuccessMessage   string                `yaml:"success_message"`
}

type ContactAntispamConfig struct {
	Honeypot             Boolean  `yaml:"honeypot"`
	MinFillSeconds       int      `yaml:"min_fill_seconds"`
	MaxAgeSeconds        int      `yaml:"max_age_seconds"`
	PerIP                int      `yaml:"per_ip"`
	PerEmail             int      `yaml:"per_email"`
	Global               int      `yaml:"global"`
	Window               string   `yaml:"window"`
	MaxLinks             int      `yaml:"max_links"`
	RejectMarkup         Boolean  `yaml:"reject_markup"`
	BlockedWords         []string `yaml:"blocked_words"`
	BlockedEmailDomains  []string `yaml:"blocked_email_domains"`
	Strikes              int      `yaml:"strikes"`
	BanHours             int      `yaml:"ban_hours"`
	ReviewMinSeconds     int      `yaml:"review_min_seconds"`
	ReviewMaxSeconds     int      `yaml:"review_max_seconds"`
	DuplicateWindowHours int      `yaml:"duplicate_window_hours"`
}

// DPOContactConfig contains the configured data protection officer contact.
type DPOContactConfig struct {
	Name  string `yaml:"name"`
	Email string `yaml:"email"`
}

// GeneralContactConfig contains the public general contact fallback.
type GeneralContactConfig struct {
	Email    string                `yaml:"email"`
	Webhooks ContactWebhooksConfig `yaml:"webhooks"`
}

type ContactWebhooksConfig struct {
	URLs    map[string]string `yaml:"-"`
	Secrets map[string]string `yaml:"-"`
}

func (c *ContactWebhooksConfig) UnmarshalYAML(node *yaml.Node) error {
	c.URLs = make(map[string]string)
	c.Secrets = make(map[string]string)
	if node.Kind != yaml.MappingNode {
		log.Printf("config.invalid_value path=contact.*.webhooks reason=expected_mapping")
		return nil
	}
	for index := 0; index+1 < len(node.Content); index += 2 {
		name := strings.TrimSpace(node.Content[index].Value)
		valueNode := node.Content[index+1]
		if name == "" || valueNode.Kind != yaml.ScalarNode || valueNode.Tag != "!!str" {
			log.Printf("config.invalid_value path=contact.*.webhooks reason=expected_string")
			continue
		}
		value := valueNode.Value
		if strings.HasSuffix(name, "_secret") {
			c.Secrets[strings.TrimSuffix(name, "_secret")] = value
			continue
		}
		c.URLs[name] = value
	}
	return nil
}

func (c ContactWebhooksConfig) MarshalYAML() (interface{}, error) {
	if c.URLs == nil {
		return map[string]string{}, nil
	}
	return c.URLs, nil
}

type ServerNotificationsConfig struct {
	Email   EmailConfig   `yaml:"email"`
	DiskLow DiskLowConfig `yaml:"disk_low"`
}

type DiskLowConfig struct {
	Enabled          Boolean `yaml:"enabled"`
	ThresholdPercent int     `yaml:"threshold_percent"`
	Repeat           string  `yaml:"repeat"`
}

type EmailConfig struct {
	SMTP    EmailSMTPConfig `yaml:"smtp"`
	From    EmailFromConfig `yaml:"from"`
	Events  map[string]bool `yaml:"events"`
	ReplyTo string          `yaml:"reply_to"`
}

type EmailSMTPConfig struct {
	Host     string `yaml:"host"`
	Port     int    `yaml:"port"`
	Username string `yaml:"username"`
	Password string `yaml:"password"`
	TLS      string `yaml:"tls"`
}

type EmailFromConfig struct {
	Name  string `yaml:"name"`
	Email string `yaml:"email"`
}

type DatabaseConfig struct {
	Driver   string       `yaml:"driver"`
	URL      string       `yaml:"url"`
	Password string       `yaml:"password"`
	Token    string       `yaml:"token"`
	Host     string       `yaml:"host"`
	Port     int          `yaml:"port"`
	Name     string       `yaml:"name"`
	Username string       `yaml:"username"`
	SSLMode  string       `yaml:"sslmode"`
	Pool     DatabasePool `yaml:"pool"`
}

type DatabasePool struct {
	MaxOpen     int    `yaml:"max_open"`
	MaxIdle     int    `yaml:"max_idle"`
	MaxLifetime string `yaml:"max_lifetime"`
	MaxIdleTime string `yaml:"max_idle_time"`
}

type CacheConfig struct {
	Type          string `yaml:"type"`
	URL           string `yaml:"url"`
	Host          string `yaml:"host"`
	Port          int    `yaml:"port"`
	Username      string `yaml:"username"`
	Password      string `yaml:"password"`
	DB            int    `yaml:"db"`
	TLS           bool   `yaml:"tls"`
	TLSSkipVerify bool   `yaml:"tls_skip_verify"`
	TLSCA         string `yaml:"tls_ca"`
	TLSCert       string `yaml:"tls_cert"`
	TLSKey        string `yaml:"tls_key"`
	PoolSize      int    `yaml:"pool_size"`
	MinIdle       int    `yaml:"min_idle"`
	Timeout       string `yaml:"timeout"`
	Prefix        string `yaml:"prefix"`
	TTL           string `yaml:"ttl"`
}

type UpdateConfig struct {
	Branch        string  `yaml:"branch"`
	AutoInstall   Boolean `yaml:"auto_install"`
	DeferDays     int     `yaml:"defer_days"`
	CLIMinVersion string  `yaml:"cli_min_version"`
}

// SchedulerConfig contains built-in scheduler configuration.
type SchedulerConfig struct {
	Timezone      string                         `yaml:"timezone"`
	CatchUpWindow string                         `yaml:"catch_up_window"`
	Tasks         map[string]SchedulerTaskConfig `yaml:"tasks"`
}

// SchedulerTaskConfig contains one task's schedule and retry policy.
type SchedulerTaskConfig struct {
	Schedule    string `yaml:"schedule"`
	Enabled     *bool  `yaml:"enabled"`
	RetryOnFail bool   `yaml:"retry_on_fail"`
	RetryDelay  string `yaml:"retry_delay"`
	Timeout     string `yaml:"timeout"`
}

type MaintenanceConfig struct {
	SelfHealing MaintenanceSelfHealingConfig `yaml:"self_healing"`
	Cleanup     MaintenanceCleanupConfig     `yaml:"cleanup"`
	Notify      MaintenanceNotifyConfig      `yaml:"notify"`
}
type MaintenanceSelfHealingConfig struct {
	RetryInterval string `yaml:"retry_interval"`
	MaxAttempts   int    `yaml:"max_attempts"`
}
type MaintenanceCleanupConfig struct {
	DiskThreshold    int `yaml:"disk_threshold"`
	LogRetentionDays int `yaml:"log_retention_days"`
}
type MaintenanceNotifyConfig struct {
	OnEnter bool `yaml:"on_enter"`
	OnExit  bool `yaml:"on_exit"`
}

// GeoIPConfig contains operator-controlled GeoIP risk signal settings.
type GeoIPConfig struct {
	DenyCountries   []string            `yaml:"deny_countries"`
	AllowCountries  []string            `yaml:"allow_countries"`
	UnknownBehavior string              `yaml:"unknown_behavior"`
	TorBehavior     string              `yaml:"tor_behavior"`
	Presets         map[string][]string `yaml:"presets"`
}

// MetricsConfig contains metrics settings.
type MetricsConfig struct {
	Enabled         Boolean           `yaml:"enabled"`
	Endpoint        string            `yaml:"endpoint"`
	IncludeSystem   Boolean           `yaml:"include_system"`
	IncludeApp      Boolean           `yaml:"include_app"`
	IncludeRuntime  Boolean           `yaml:"include_runtime"`
	Root            MetricsRootConfig `yaml:"root"`
	Auth            MetricsAuthConfig `yaml:"auth"`
	Loki            MetricsLokiConfig `yaml:"loki"`
	DurationBuckets []float64         `yaml:"duration_buckets"`
	SizeBuckets     []float64         `yaml:"size_buckets"`
}

type MetricsRootConfig struct {
	Enabled Boolean `yaml:"enabled"`
}
type MetricsAuthConfig struct {
	AllowUnauthenticated Boolean             `yaml:"allow_unauthenticated"`
	Tokens               MetricsTokensConfig `yaml:"tokens"`
}
type MetricsTokensConfig struct {
	Prometheus string `yaml:"prometheus"`
	Grafana    string `yaml:"grafana"`
	Loki       string `yaml:"loki"`
}
type MetricsLokiConfig struct {
	MaxEntries int    `yaml:"max_entries"`
	MaxAge     string `yaml:"max_age"`
}

// BackupConfig contains backup encryption and retention settings.
type BackupConfig struct {
	Encryption         BackupEncryptionConfig `yaml:"encryption"`
	EncryptionPassword string                 `yaml:"encryption_password"`
	Retention          BackupRetentionConfig  `yaml:"retention"`
}
type BackupEncryptionConfig struct {
	Enabled Boolean `yaml:"enabled"`
}
type BackupRetentionConfig struct {
	MaxBackups   int    `yaml:"max_backups"`
	KeepWeekly   int    `yaml:"keep_weekly"`
	KeepMonthly  int    `yaml:"keep_monthly"`
	KeepYearly   int    `yaml:"keep_yearly"`
	MaxTotalSize string `yaml:"max_total_size"`
}
type RestoreConfig struct {
	MaxArchiveSize  string `yaml:"max_archive_size"`
	MaxExpandedSize string `yaml:"max_expanded_size"`
	MaxFiles        int    `yaml:"max_files"`
	MaxFileSize     string `yaml:"max_file_size"`
	MaxRatio        int    `yaml:"max_ratio"`
}
type ComplianceConfig struct {
	GDPR     bool `yaml:"gdpr"`
	CCPA     bool `yaml:"ccpa"`
	HIPAA    bool `yaml:"hipaa"`
	SOC2     bool `yaml:"soc2"`
	PCIDSS   bool `yaml:"pci_dss"`
	ISO27001 bool `yaml:"iso27001"`
	FedRAMP  bool `yaml:"fedramp"`
	LGPD     bool `yaml:"lgpd"`
	PIPEDA   bool `yaml:"pipeda"`
	APPI     bool `yaml:"appi"`
	PDPA     bool `yaml:"pdpa"`
}

// Enabled reports whether any compliance standard is active.
func (c ComplianceConfig) Enabled() bool {
	return c.GDPR || c.CCPA || c.HIPAA || c.SOC2 || c.PCIDSS || c.ISO27001 || c.FedRAMP || c.LGPD || c.PIPEDA || c.APPI || c.PDPA
}

// LoggingConfig contains logging settings
type LoggingConfig struct {
	AccessFormat string `yaml:"access_format"`
	Level        string `yaml:"level"`
}

type LogsConfig struct {
	Level    string          `yaml:"level"`
	Defaults LogPolicyConfig `yaml:"defaults"`
	Access   LogPolicyConfig `yaml:"access"`
	Server   LogPolicyConfig `yaml:"server"`
	Error    LogPolicyConfig `yaml:"error"`
	App      LogPolicyConfig `yaml:"app"`
	Auth     LogPolicyConfig `yaml:"auth"`
	Audit    LogPolicyConfig `yaml:"audit"`
	Security LogPolicyConfig `yaml:"security"`
	Debug    LogPolicyConfig `yaml:"debug"`
}

type LogPolicyConfig struct {
	Enabled          bool            `yaml:"enabled"`
	Filename         string          `yaml:"filename"`
	Format           string          `yaml:"format"`
	Rotate           string          `yaml:"rotate"`
	Keep             string          `yaml:"keep"`
	Compress         bool            `yaml:"compress"`
	Events           map[string]bool `yaml:"events,omitempty"`
	IncludeUserAgent bool            `yaml:"include_user_agent,omitempty"`
	MaskEmails       bool            `yaml:"mask_emails,omitempty"`
	TokenUsage       bool            `yaml:"token_usage,omitempty"`
}

type ServerSSLConfig struct {
	Enabled     bool                    `yaml:"enabled"`
	Cert        string                  `yaml:"cert"`
	Key         string                  `yaml:"key"`
	MinVersion  string                  `yaml:"min_version"`
	LetsEncrypt ServerLetsEncryptConfig `yaml:"letsencrypt"`
}

type ServerLetsEncryptConfig struct {
	Enabled        bool              `yaml:"enabled"`
	Email          string            `yaml:"email"`
	Challenge      string            `yaml:"challenge"`
	Staging        bool              `yaml:"staging"`
	DNSProvider    string            `yaml:"dns_provider"`
	DNSCredentials map[string]string `yaml:"dns_credentials"`
}

// WebUIConfig contains web UI settings
type WebUIConfig struct {
	Theme         string              `yaml:"theme"`
	Accent        string              `yaml:"accent"`
	Logo          string              `yaml:"logo"`
	Favicon       string              `yaml:"favicon"`
	Notifications NotificationsConfig `yaml:"notifications"`
}

// NotificationsConfig contains notification settings
type NotificationsConfig struct {
	Enabled       Boolean              `yaml:"enabled"`
	Announcements []AnnouncementConfig `yaml:"announcements"`
}

type AnnouncementConfig struct {
	ID          string  `yaml:"id"`
	Type        string  `yaml:"type"`
	Title       string  `yaml:"title"`
	Message     string  `yaml:"message"`
	Start       string  `yaml:"start"`
	End         string  `yaml:"end"`
	Dismissible Boolean `yaml:"dismissible"`
}

type NotifyConfig struct {
	WebUI NotifyWebUIConfig `yaml:"webui"`
}

type NotifyWebUIConfig struct {
	Position        string `yaml:"position"`
	Duration        int    `yaml:"duration"`
	WarningDuration int    `yaml:"warning_duration"`
}

// WebRobotsConfig contains robots.txt settings
type WebRobotsConfig struct {
	Allow []string `yaml:"allow"`
	Deny  []string `yaml:"deny"`
}

// WebLLMSConfig controls AI discovery output.
type WebLLMSConfig struct {
	IncludeEndpoints bool     `yaml:"include_endpoints"`
	IncludeSchemas   bool     `yaml:"include_schemas"`
	CustomSections   []string `yaml:"custom_sections"`
}

// WebSecurityConfig contains security settings
type WebSecurityConfig struct {
	Admin         string   `yaml:"admin"`
	CORS          string   `yaml:"cors"`
	ReportURL     string   `yaml:"report_url"`
	Contact       string   `yaml:"contact"`
	Policy        string   `yaml:"policy"`
	Expires       string   `yaml:"expires"`
	Keyservers    []string `yaml:"keyservers"`
	PublishPGPKey Boolean  `yaml:"publish_pgp_key"`
}

var (
	current    *Config
	mu         sync.RWMutex
	configPath string
)

// DefaultConfig returns the default configuration
func DefaultConfig() *Config {
	i2pDefaults := i2pmanager.DefaultConfig()
	i2pDefaults.Enabled = paths.IsRunningInContainer()
	return &Config{
		CLI:  CLIConfig{BinaryDownload: CLIBinaryDownloadConfig{Dir: "{data_dir}/cli", RequireAuth: false}},
		Data: DataConfig{SecurityDir: "{data_dir}/security", CVE: CVEDataConfig{Source: "https://nvd.nist.gov/feeds/json/cve/2.0"}, Trivy: TrivyDataConfig{Enabled: false, Source: "ghcr.io/aquasecurity/trivy-db:2"}},
		Server: ServerSettings{
			Port:           "",
			FQDN:           "",
			Address:        "[::]",
			BaseURL:        "/",
			PIDFile:        true,
			TrustedProxies: TrustedProxiesConfig{Additional: []string{}, ClientIPHeader: "auto"},
			Mode:           "production",
			Maintenance:    MaintenanceConfig{SelfHealing: MaintenanceSelfHealingConfig{RetryInterval: "30s"}, Cleanup: MaintenanceCleanupConfig{DiskThreshold: 90, LogRetentionDays: 7}, Notify: MaintenanceNotifyConfig{OnEnter: true, OnExit: true}},
			I18n:           I18nConfig{DefaultLanguage: "en", AvailableLanguages: i18n.Languages()},
			Branding: BrandingConfig{
				Title:       "anime",
				Description: "A full-stack application serving anime quotes from a curated collection through a public read-only API and browser interface.",
			},
			SEO: SEOConfig{
				Keywords: []string{"anime", "quotes", "api", "anime quotes", "random quotes"}, Author: "apimgr", TitleSeparator: " - ",
				OpenGraph: OpenGraphSEOConfig{Enabled: true, Type: "website"},
				Twitter:   TwitterSEOConfig{Enabled: true, Card: "summary_large_image"},
				Sitemap:   SitemapSEOConfig{MaxURLs: 50000},
				Feed:      FeedSEOConfig{MaxItems: 50},
			},
			Privacy: PrivacyConfig{
				Data:      PrivacyDataConfig{StoredOnServer: true, Sharing: []PrivacySharingCondition{{Condition: "user_initiated", When: "When a visitor submits a report", Data: "The name, reply address, and report content supplied by the visitor."}}},
				Retention: PrivacyRetentionConfig{Period: "Quote data is embedded in the application. Browser preferences remain in first-party cookies. Operational log retention is controlled by the operator's deployment configuration.", ExportAvailable: true, DeletionAvailable: true},
				Consent: PrivacyConsentConfig{ShowUntilAcknowledged: true, Position: "bottom", ShowPreferences: true, PreferencesText: "Manage preferences", Policy: struct {
					Text string `yaml:"text"`
					URL  string `yaml:"url"`
				}{Text: "Privacy policy", URL: "/server/privacy"}, Buttons: struct {
					Decline string `yaml:"decline"`
					Accept  string `yaml:"accept"`
				}{Decline: "Decline", Accept: "I Agree"}},
				Cookies:    PrivacyCookieCategories{Essential: PrivacyCookieCategory{Enabled: true, Description: "Required for browser form security and service operation."}, Preferences: PrivacyCookieCategory{Enabled: true, Description: "Remember theme and language choices in this browser."}, Analytics: PrivacyAnalyticsCookie{PrivacyCookieCategory: PrivacyCookieCategory{Enabled: true, Description: "Analytics tracking is not configured for this service."}, DescriptionSuffixNotSold: "Analytics data is anonymized and never sold.", DescriptionSuffixSold: "Analytics data may be shared with third parties."}},
				ThirdParty: PrivacyThirdPartyConfig{Services: []PrivacyThirdPartyService{}},
			},
			Security: ServerSecurityConfig{Reports: SecurityReportsConfig{RetentionDays: 365}, Blocklists: BlocklistsConfig{Enabled: true, ExtraSources: []BlocklistSourceConfig{}}},
			Pages: PagesConfig{Contact: ContactPageConfig{
				Enabled: true, Captcha: "simple", SuccessMessage: "Thank you for your message. We'll respond soon.",
				Antispam: ContactAntispamConfig{Honeypot: true, MinFillSeconds: 3, MaxAgeSeconds: 43200, PerIP: 5, PerEmail: 3, Global: 60, Window: "1h", MaxLinks: 10, RejectMarkup: true, BlockedWords: []string{}, BlockedEmailDomains: []string{}, Strikes: 3, BanHours: 24, ReviewMinSeconds: 2, ReviewMaxSeconds: 900, DuplicateWindowHours: 24},
			}},
			Tokens:    TokensConfig{MaxLinked: 25, CookieMaxAge: "1y", IdlePurgeDays: 0},
			RateLimit: RateLimitConfig{Read: RateLimitWindow{Requests: 120, Window: 60}, Write: RateLimitWindow{Requests: 10, Window: 60}, Health: RateLimitWindow{Requests: 120, Window: 60}, Strict: RateLimitWindow{Requests: 10, Window: 900}, AuthFailures: RateLimitWindow{Requests: 5, Window: 900}, GlobalBurst: 240},
			Database: DatabaseConfig{
				Driver: "sqlite",
				Pool: DatabasePool{
					MaxOpen: 25, MaxIdle: 5, MaxLifetime: "5m", MaxIdleTime: "1m",
				},
			},
			Cache:         CacheConfig{Type: "memory", Host: "localhost", Port: 6379, TLSSkipVerify: true, PoolSize: 10, MinIdle: 2, Timeout: "5s", Prefix: "anime:", TTL: "1h"},
			Notifications: ServerNotificationsConfig{Email: EmailConfig{SMTP: EmailSMTPConfig{Port: 587, TLS: "auto"}, Events: map[string]bool{"startup": false, "shutdown": false, "backup_complete": false, "backup_failed": true, "ssl_expiring": true, "ssl_renewed": false, "ssl_renewal_failed": true, "security_alert": true, "database_error": true, "scheduler_error": true, "update_available": false, "update_installed": true, "update_failed": true, "update_staged": true}}, DiskLow: DiskLowConfig{Enabled: true, ThresholdPercent: 85, Repeat: "24h"}},
			Update:        UpdateConfig{Branch: "stable"},
			Metrics: MetricsConfig{
				Enabled:         true,
				Endpoint:        "/metrics",
				IncludeSystem:   true,
				IncludeApp:      true,
				IncludeRuntime:  true,
				Root:            MetricsRootConfig{Enabled: true},
				Loki:            MetricsLokiConfig{MaxEntries: 1000, MaxAge: "1h"},
				DurationBuckets: []float64{0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10},
				SizeBuckets:     []float64{100, 1000, 10000, 100000, 1000000, 10000000},
			},
			GeoIP:     GeoIPConfig{DenyCountries: []string{}, AllowCountries: []string{}, UnknownBehavior: "allow", TorBehavior: "allow", Presets: map[string][]string{}},
			Scheduler: SchedulerConfig{Timezone: "America/New_York", CatchUpWindow: "1h", Tasks: defaultSchedulerTasks()},
			Backup:    BackupConfig{Retention: BackupRetentionConfig{MaxBackups: 1, MaxTotalSize: "10%"}},
			Restore:   RestoreConfig{MaxArchiveSize: "1G", MaxExpandedSize: "4G", MaxFiles: 10000, MaxFileSize: "512M", MaxRatio: 100},
			Logging: LoggingConfig{
				AccessFormat: "apache",
				Level:        "info",
			},
			Logs: LogsConfig{
				Level: "", Defaults: LogPolicyConfig{Enabled: true, Rotate: "weekly,50MB", Keep: "none"},
				Access:   LogPolicyConfig{Enabled: true, Filename: "access.log", Format: "apache", Rotate: "monthly", Keep: "none"},
				Server:   LogPolicyConfig{Enabled: true, Filename: "server.log", Format: "text"},
				Error:    LogPolicyConfig{Enabled: true, Filename: "error.log", Format: "text"},
				App:      LogPolicyConfig{Enabled: true, Filename: "app.log", Format: "logfmt"},
				Auth:     LogPolicyConfig{Enabled: true, Filename: "auth.log", Format: "syslog"},
				Audit:    LogPolicyConfig{Enabled: true, Filename: "audit.log", Format: "json", Rotate: "daily", Keep: "none", Compress: false, Events: map[string]bool{"configuration": true, "security": true, "backup": true, "server": true}, IncludeUserAgent: true, MaskEmails: true},
				Security: LogPolicyConfig{Enabled: true, Filename: "security.log", Format: "fail2ban"},
				Debug:    LogPolicyConfig{Enabled: false, Filename: "debug.log", Format: "text"},
			},
			SSL: ServerSSLConfig{Enabled: false, Cert: "", Key: "", MinVersion: "TLS1.2", LetsEncrypt: ServerLetsEncryptConfig{Enabled: false, Email: "", Challenge: "http-01", DNSCredentials: map[string]string{}}},
		},
		Tor: tormanager.DefaultConfig(),
		I2P: i2pDefaults,
		WebUI: WebUIConfig{
			Theme:   "dark",
			Logo:    "",
			Favicon: "",
			Notifications: NotificationsConfig{
				Enabled:       true,
				Announcements: []AnnouncementConfig{},
			},
		},
		Notify: NotifyConfig{WebUI: NotifyWebUIConfig{Position: "top-right", Duration: 3, WarningDuration: 5}},
		WebRobots: WebRobotsConfig{
			Allow: []string{"/", "/api"},
			Deny:  []string{"/debug"},
		},
		WebSecurity: WebSecurityConfig{
			Admin:         "",
			CORS:          "*",
			ReportURL:     "https://github.com/apimgr/anime/security/advisories/new",
			Contact:       "",
			Policy:        "",
			Expires:       "{1year}",
			Keyservers:    []string{},
			PublishPGPKey: false,
		},
		WebLLMS: WebLLMSConfig{IncludeEndpoints: true},
	}
}

func defaultSchedulerTasks() map[string]SchedulerTaskConfig {
	task := func(schedule string, enabled, retry bool, retryDelay string) SchedulerTaskConfig {
		value := enabled
		return SchedulerTaskConfig{Schedule: schedule, Enabled: &value, RetryOnFail: retry, RetryDelay: retryDelay}
	}
	return map[string]SchedulerTaskConfig{
		"ssl_renewal":      task("0 3 * * *", true, false, ""),
		"geoip_update":     task("0 3 * * 0", true, true, "1h"),
		"blocklist_update": task("0 4 * * *", true, true, "1h"),
		"security_cleanup": task("30 3 * * *", true, false, ""),
		"keyserver_retry":  task("@every 15m", true, true, "5m"),
		"cve_update":       task("0 5 * * *", true, true, "1h"),
		"update_check":     task("0 6 * * *", true, false, ""),
		"token_cleanup":    task("@every 15m", true, false, ""),
		"log_rotation":     task("0 0 * * *", true, false, ""),
		"backup_daily":     task("0 2 * * *", true, true, "5m"),
		"backup_hourly":    task("@hourly", false, true, "5m"),
		"disk_check":       task("@every 5m", true, false, ""),
		"healthcheck_self": task("@every 5m", true, false, ""),
		"health_probe":     task("@every 30s", true, false, ""),
		"tor_health":       task("@every 10m", true, true, "5m"),
		"i2p_health":       task("@every 10m", true, true, "5m"),
	}
}

// LoadFile loads configuration from a YAML file.
func LoadFile(path string) (*Config, error) {
	mu.Lock()
	defer mu.Unlock()

	// Migrate .yaml to .yml if needed
	path = migrateYamlToYml(path)
	configPath = path

	if _, err := os.Stat(path); os.IsNotExist(err) {
		cfg := DefaultConfig()
		cfg.ConfigDir = filepath.Dir(path)
		applyFirstRunEnvironment(cfg)
		port, err := SelectAvailablePort()
		if err != nil {
			return nil, fmt.Errorf("failed to select a default server port: %w", err)
		}
		cfg.Server.Port = port
		if err := validateCacheConfig(&cfg.Server.Cache); err != nil {
			return nil, err
		}
		if err := loadOrCreateSecrets(path, cfg); err != nil {
			return nil, err
		}
		if err := saveConfig(cfg, path); err != nil {
			return nil, fmt.Errorf("failed to create default config: %w", err)
		}
		if err := validateServerConfig(cfg); err != nil {
			return nil, err
		}
		current = cfg
		return cfg, nil
	}

	cfg := DefaultConfig()
	cfg.ConfigDir = filepath.Dir(path)
	cfg.Server.Update.Branch = ""
	mergedValues, legacyGeoIPEnabled, degradedReasons := loadMergedValues(path)
	cfg.DegradedReasons = append(cfg.DegradedReasons, degradedReasons...)
	if removeLegacyGeoIPEnabled(mergedValues) {
		legacyGeoIPEnabled = true
	}
	if err := unmarshalMergedConfig(mergedValues, cfg); err != nil {
		log.Printf("configuration values could not be decoded; using built-in defaults: %v", err)
		cfg = DefaultConfig()
		cfg.ConfigDir = filepath.Dir(path)
		cfg.DegradedReasons = append(cfg.DegradedReasons, degradedReasons...)
	}
	if err := loadOrCreateSecrets(path, cfg); err != nil {
		if strings.Contains(err.Error(), "DNS credential") {
			cfg.DegradedReasons = append(cfg.DegradedReasons, "config_migration_failed")
			cfg.Server.SSL.LetsEncrypt.DNSCredentials = map[string]string{}
			log.Printf("DNS credential configuration migration failed; the affected credentials remain unavailable")
		} else {
			return nil, err
		}
	}
	if err := validateServerConfig(cfg); err != nil {
		return nil, err
	}
	if cfg.Server.Update.Branch == "" {
		cfg.Server.Update.Branch = cfg.Server.LegacyUpdateBranch
	}
	if cfg.Server.Update.Branch == "" {
		cfg.Server.Update.Branch = "stable"
	}
	needsSave := legacyGeoIPEnabled
	if strings.TrimSpace(cfg.Server.Port) == "" {
		port, err := SelectAvailablePort()
		if err != nil {
			return nil, fmt.Errorf("failed to select a default server port: %w", err)
		}
		cfg.Server.Port = port
		needsSave = true
	}
	if needsSave {
		if err := saveConfig(cfg, path); err != nil {
			return nil, fmt.Errorf("failed to save generated configuration defaults: %w", err)
		}
	}
	cfg.Server.LegacyUpdateBranch = ""

	current = cfg
	return cfg, nil
}

// GenerateOperatorToken returns a fresh server-wide token using the required base62 alphabet.
func GenerateOperatorToken() (string, error) {
	const alphabet = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"
	const tokenLength = 32
	token := make([]byte, tokenLength)
	limit := big.NewInt(int64(len(alphabet)))
	for i := range token {
		value, err := rand.Int(rand.Reader, limit)
		if err != nil {
			return "", err
		}
		token[i] = alphabet[value.Int64()]
	}
	return "adm_" + string(token), nil
}

// SelectAvailablePort returns an unused port in the default 64000–64999 range.
func SelectAvailablePort() (string, error) {
	for attempt := 0; attempt < 100; attempt++ {
		var randomValue [4]byte
		if _, err := rand.Read(randomValue[:]); err != nil {
			return "", fmt.Errorf("generate random port candidate: %w", err)
		}
		randomNumber := int(randomValue[0])*256 + int(randomValue[1])
		portNumber := 64000 + randomNumber%1000
		listener, err := net.Listen("tcp", net.JoinHostPort("", strconv.Itoa(portNumber)))
		if err != nil {
			continue
		}
		if err := listener.Close(); err != nil {
			return "", fmt.Errorf("release default port candidate: %w", err)
		}
		return strconv.Itoa(portNumber), nil
	}
	return "", fmt.Errorf("no unused port found in default range 64000–64999")
}

// migrateYamlToYml migrates config from .yaml to .yml extension
func migrateYamlToYml(path string) string {
	// If path ends with .yaml, check if we need to migrate
	if strings.HasSuffix(path, ".yaml") {
		ymlPath := strings.TrimSuffix(path, ".yaml") + ".yml"
		// If .yml doesn't exist but .yaml does, rename
		if _, err := os.Stat(ymlPath); os.IsNotExist(err) {
			if _, err := os.Stat(path); err == nil {
				if err := os.Rename(path, ymlPath); err == nil {
					fmt.Printf("Migrated config from %s to %s\n", path, ymlPath)
				}
			}
		}
		return ymlPath
	}
	// If path ends with .yml, check for .yaml to migrate
	if strings.HasSuffix(path, ".yml") {
		yamlPath := strings.TrimSuffix(path, ".yml") + ".yaml"
		if _, err := os.Stat(path); os.IsNotExist(err) {
			if _, err := os.Stat(yamlPath); err == nil {
				if err := os.Rename(yamlPath, path); err == nil {
					fmt.Printf("Migrated config from %s to %s\n", yamlPath, path)
				}
			}
		}
	}
	return path
}

// Get returns the current configuration
func Get() *Config {
	mu.RLock()
	defer mu.RUnlock()
	if current == nil {
		return DefaultConfig()
	}
	return current
}

// Save saves the specified configuration to the specified path
func Save(path string, cfg *Config) error {
	mu.Lock()
	defer mu.Unlock()
	if cfg == nil {
		return fmt.Errorf("configuration is nil")
	}
	current = cfg
	if cfg.Server.Update.Branch == "" {
		cfg.Server.Update.Branch = cfg.Server.LegacyUpdateBranch
	}
	if cfg.Server.Update.Branch == "" {
		cfg.Server.Update.Branch = "stable"
	}
	cfg.Server.LegacyUpdateBranch = ""
	if path != "" {
		configPath = path
	}
	return saveConfig(cfg, path)
}

// SaveCurrent saves the current configuration to file
func SaveCurrent() error {
	mu.Lock()
	defer mu.Unlock()
	if current == nil || configPath == "" {
		return fmt.Errorf("no configuration loaded")
	}
	return saveConfig(current, configPath)
}

// SetPort updates the port in configuration
func SetPort(port string) error {
	mu.Lock()
	defer mu.Unlock()
	if current == nil {
		current = DefaultConfig()
	}
	current.Server.Port = port
	if configPath != "" {
		return saveConfig(current, configPath)
	}
	return nil
}

// saveConfig writes configuration to a YAML file
func saveConfig(cfg *Config, path string) error {
	dir := filepath.Dir(path)
	dirMode := os.FileMode(0700)
	fileMode := os.FileMode(0600)
	if err := os.MkdirAll(dir, dirMode); err != nil {
		return fmt.Errorf("failed to create config directory: %w", err)
	}

	content := generateConfigYAML(cfg)
	if err := os.WriteFile(path, []byte(content), fileMode); err != nil {
		return fmt.Errorf("failed to write config file: %w", err)
	}
	if err := os.Chmod(path, fileMode); err != nil {
		return fmt.Errorf("failed to set configuration file permissions: %w", err)
	}

	return nil
}

func applyFirstRunEnvironment(cfg *Config) {
	if value, ok := os.LookupEnv("APPLICATION_NAME"); ok {
		cfg.Server.Branding.Title = strings.TrimSpace(value)
	}
	if value, ok := os.LookupEnv("APPLICATION_TAGLINE"); ok {
		cfg.Server.Branding.Tagline = strings.TrimSpace(value)
	}
	if value, ok := os.LookupEnv("I2P_ENABLED"); ok {
		if enabled, err := ParseBool(value, cfg.I2P.Enabled); err == nil {
			cfg.I2P.Enabled = enabled
		} else {
			log.Printf("invalid I2P_ENABLED value; retaining configured setting")
		}
	}
	if databaseURL, ok := os.LookupEnv("DATABASE_URL"); ok && strings.TrimSpace(databaseURL) != "" {
		cfg.Server.Database.URL = strings.TrimSpace(databaseURL)
		if parsed, err := url.Parse(cfg.Server.Database.URL); err == nil {
			switch strings.ToLower(parsed.Scheme) {
			case "libsql", "turso":
				cfg.Server.Database.Driver = "libsql"
			case "postgres", "postgresql":
				cfg.Server.Database.Driver = "postgres"
			case "mysql", "mariadb":
				cfg.Server.Database.Driver = "mysql"
			case "sqlserver", "mssql":
				cfg.Server.Database.Driver = "mssql"
			case "file", "":
				cfg.Server.Database.Driver = "sqlite"
			}
		}
		if initVariablesSet("DB_TYPE", "DATABASE_DRIVER", "DB_HOST", "DB_PORT", "DB_NAME", "DB_USER", "DB_PASSWORD", "DB_TOKEN") {
			log.Printf("DATABASE_URL overrides DB_TYPE, DATABASE_DRIVER, DB_HOST, DB_PORT, DB_NAME, DB_USER, DB_PASSWORD, DB_TOKEN")
		}
	} else {
		typeValue := strings.TrimSpace(os.Getenv("DB_TYPE"))
		legacyType := strings.TrimSpace(os.Getenv("DATABASE_DRIVER"))
		if typeValue == "" {
			typeValue = legacyType
		} else if legacyType != "" && !strings.EqualFold(typeValue, legacyType) {
			log.Printf("DB_TYPE overrides DATABASE_DRIVER")
		}
		if typeValue != "" {
			cfg.Server.Database.Driver = normalizeDatabaseDriver(typeValue)
		}
		cfg.Server.Database.Host = strings.TrimSpace(os.Getenv("DB_HOST"))
		if value := strings.TrimSpace(os.Getenv("DB_PORT")); value != "" {
			if port, err := strconv.Atoi(value); err == nil && port >= 0 && port <= 65535 {
				cfg.Server.Database.Port = port
			} else {
				log.Printf("invalid DB_PORT value; retaining the default")
			}
		}
		cfg.Server.Database.Name = strings.TrimSpace(os.Getenv("DB_NAME"))
		cfg.Server.Database.Username = os.Getenv("DB_USER")
		cfg.Server.Database.Password = os.Getenv("DB_PASSWORD")
		cfg.Server.Database.Token = os.Getenv("DB_TOKEN")
		if cfg.Server.Database.Driver == "sqlite" && cfg.Server.Database.Host != "" {
			host := cfg.Server.Database.Host
			if strings.HasPrefix(host, "file:") || filepath.IsAbs(host) {
				cfg.Server.Database.URL = host
			}
		} else if cfg.Server.Database.Driver == "libsql" && cfg.Server.Database.Host != "" {
			host := strings.TrimPrefix(strings.TrimPrefix(cfg.Server.Database.Host, "libsql://"), "turso://")
			cfg.Server.Database.URL = "libsql://" + host
		}
	}
	if cacheURL, ok := os.LookupEnv("CACHE_URL"); ok && strings.TrimSpace(cacheURL) != "" {
		cfg.Server.Cache.URL = strings.TrimSpace(cacheURL)
		if initVariablesSet("CACHE_TYPE", "CACHE_HOST", "CACHE_PORT", "CACHE_DB", "CACHE_USER", "CACHE_PASSWORD") {
			log.Printf("CACHE_URL overrides CACHE_TYPE, CACHE_HOST, CACHE_PORT, CACHE_DB, CACHE_USER, CACHE_PASSWORD")
		}
	} else {
		if value := strings.TrimSpace(os.Getenv("CACHE_TYPE")); value != "" {
			cfg.Server.Cache.Type = strings.ToLower(value)
		}
		if value := strings.TrimSpace(os.Getenv("CACHE_HOST")); value != "" {
			cfg.Server.Cache.Host = value
			if cfg.Server.Cache.Type == "memory" {
				cfg.Server.Cache.Type = "valkey"
			}
		}
		if value := strings.TrimSpace(os.Getenv("CACHE_PORT")); value != "" {
			if port, err := strconv.Atoi(value); err == nil && port > 0 && port <= 65535 {
				cfg.Server.Cache.Port = port
			}
		}
		if value := strings.TrimSpace(os.Getenv("CACHE_DB")); value != "" {
			if database, err := strconv.Atoi(value); err == nil && database >= 0 {
				cfg.Server.Cache.DB = database
			}
		}
		cfg.Server.Cache.Username = os.Getenv("CACHE_USER")
		cfg.Server.Cache.Password = os.Getenv("CACHE_PASSWORD")
	}
	if value, ok := os.LookupEnv("SMTP_HOST"); ok {
		cfg.Server.Notifications.Email.SMTP.Host = strings.TrimSpace(value)
	}
	if value, ok := os.LookupEnv("SMTP_PORT"); ok {
		if port, err := strconv.Atoi(value); err == nil && port > 0 && port <= 65535 {
			cfg.Server.Notifications.Email.SMTP.Port = port
		}
	}
	if value, ok := os.LookupEnv("SMTP_USERNAME"); ok {
		cfg.Server.Notifications.Email.SMTP.Username = value
	}
	if value, ok := os.LookupEnv("SMTP_PASSWORD"); ok {
		cfg.Server.Notifications.Email.SMTP.Password = value
	}
	if value, ok := os.LookupEnv("SMTP_TLS"); ok {
		cfg.Server.Notifications.Email.SMTP.TLS = strings.ToLower(strings.TrimSpace(value))
	}
	if value, ok := os.LookupEnv("SMTP_FROM_NAME"); ok {
		cfg.Server.Notifications.Email.From.Name = value
	}
	if value, ok := os.LookupEnv("SMTP_FROM_EMAIL"); ok {
		cfg.Server.Notifications.Email.From.Email = strings.TrimSpace(value)
	}
}

func initVariablesSet(names ...string) bool {
	for _, name := range names {
		if _, exists := os.LookupEnv(name); exists {
			return true
		}
	}
	return false
}

func normalizeDatabaseDriver(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "sqlite", "sqlite3":
		return "sqlite"
	case "postgres", "postgresql", "pgsql":
		return "postgres"
	case "mysql", "mariadb":
		return "mysql"
	case "mssql", "sqlserver":
		return "mssql"
	case "libsql", "turso":
		return "libsql"
	default:
		return strings.ToLower(strings.TrimSpace(value))
	}
}

func validateServerConfig(cfg *Config) error {
	if err := validateCacheConfig(&cfg.Server.Cache); err != nil {
		return err
	}
	webUINotificationDefaults := DefaultConfig().Notify.WebUI
	switch cfg.Notify.WebUI.Position {
	case "top-right", "top-left", "bottom-right", "bottom-left":
	default:
		log.Printf("invalid configuration notify.webui.position; using %s", webUINotificationDefaults.Position)
		cfg.Notify.WebUI.Position = webUINotificationDefaults.Position
	}
	if cfg.Notify.WebUI.Duration < 0 {
		log.Printf("invalid configuration notify.webui.duration; using %d", webUINotificationDefaults.Duration)
		cfg.Notify.WebUI.Duration = webUINotificationDefaults.Duration
	}
	if cfg.Notify.WebUI.WarningDuration < 0 {
		log.Printf("invalid configuration notify.webui.warning_duration; using %d", webUINotificationDefaults.WarningDuration)
		cfg.Notify.WebUI.WarningDuration = webUINotificationDefaults.WarningDuration
	}
	if cfg.WebUI.Accent != "" && !validAccentColor(cfg.WebUI.Accent) {
		log.Printf("invalid configuration web.ui.accent; using built-in accent")
		cfg.WebUI.Accent = ""
	}
	cfg.WebUI.Notifications.Announcements = validateAnnouncements(cfg.WebUI.Notifications.Announcements)
	auditDefaults := DefaultConfig().Server.Logs.Audit
	if cfg.Server.Logs.Audit.Events == nil {
		cfg.Server.Logs.Audit.Events = make(map[string]bool, len(auditDefaults.Events))
	}
	for category, enabled := range auditDefaults.Events {
		if _, exists := cfg.Server.Logs.Audit.Events[category]; !exists {
			cfg.Server.Logs.Audit.Events[category] = enabled
		}
	}
	if cfg.Data.CVE.Source == "" {
		cfg.Data.CVE.Source = DefaultConfig().Data.CVE.Source
	}
	cveURL, cveErr := url.Parse(cfg.Data.CVE.Source)
	if cveErr != nil || cveURL.Scheme != "https" || cveURL.Hostname() == "" {
		return fmt.Errorf("data.cve.source must use HTTPS")
	}
	if cfg.Data.Trivy.Source == "" {
		cfg.Data.Trivy.Source = DefaultConfig().Data.Trivy.Source
	}
	if cfg.Data.Trivy.Enabled && (strings.ContainsAny(cfg.Data.Trivy.Source, " \t\r\n") || !strings.Contains(cfg.Data.Trivy.Source, "/")) {
		return fmt.Errorf("data.trivy.source must be a registry/repository OCI reference")
	}
	if cfg.Server.SSL.MinVersion != "" && cfg.Server.SSL.MinVersion != "TLS1.2" && cfg.Server.SSL.MinVersion != "TLS1.3" {
		return fmt.Errorf("ssl.min_version must be TLS1.2 or TLS1.3")
	}
	if (cfg.Server.SSL.Cert == "") != (cfg.Server.SSL.Key == "") {
		return fmt.Errorf("ssl.cert and ssl.key must be configured together")
	}
	if cfg.Server.SSL.LetsEncrypt.Enabled {
		switch cfg.Server.SSL.LetsEncrypt.Challenge {
		case "http-01", "tls-alpn-01", "dns-01":
		default:
			return fmt.Errorf("ssl.letsencrypt.challenge must be http-01, tls-alpn-01, or dns-01")
		}
		if cfg.Server.SSL.LetsEncrypt.Email == "" {
			cfg.Server.SSL.LetsEncrypt.Email = "admin@{fqdn}"
		}
		if cfg.Server.SSL.LetsEncrypt.Challenge == "dns-01" && strings.TrimSpace(cfg.Server.SSL.LetsEncrypt.DNSProvider) == "" {
			return fmt.Errorf("ssl.letsencrypt.dns_provider is required for DNS-01")
		}
	}
	if strings.TrimSpace(cfg.CLI.BinaryDownload.Dir) == "" {
		cfg.CLI.BinaryDownload.Dir = "{data_dir}/cli"
	}
	if strings.ContainsRune(cfg.CLI.BinaryDownload.Dir, '\x00') {
		log.Printf("invalid configuration cli.binary_download.dir; using default {data_dir}/cli")
		cfg.CLI.BinaryDownload.Dir = "{data_dir}/cli"
	}
	validateI18nConfig(&cfg.Server.I18n)
	if err := validateBlocklists(cfg.Server.Security.Blocklists); err != nil {
		return err
	}
	if err := cfg.Tor.Validate(); err != nil {
		return fmt.Errorf("invalid tor configuration: %w", err)
	}
	if cfg.I2P.Enabled {
		if err := cfg.I2P.Validate(); err != nil {
			return fmt.Errorf("invalid i2p configuration: %w", err)
		}
	}
	validatePrivacyConfig(&cfg.Server.Privacy)
	cfg.Server.GeoIP.DenyCountries = validateCountryCodes(cfg.Server.GeoIP.DenyCountries, "geoip.deny_countries")
	cfg.Server.GeoIP.AllowCountries = validateCountryCodes(cfg.Server.GeoIP.AllowCountries, "geoip.allow_countries")
	cfg.Server.GeoIP.UnknownBehavior = validateGeoIPBehavior(cfg.Server.GeoIP.UnknownBehavior, "geoip.unknown_behavior")
	cfg.Server.GeoIP.TorBehavior = validateGeoIPBehavior(cfg.Server.GeoIP.TorBehavior, "geoip.tor_behavior")
	if cfg.Server.GeoIP.Presets == nil {
		cfg.Server.GeoIP.Presets = map[string][]string{}
	}
	for name, countries := range cfg.Server.GeoIP.Presets {
		if strings.TrimSpace(name) == "" || strings.ContainsAny(name, "\x00\r\n") {
			delete(cfg.Server.GeoIP.Presets, name)
			log.Printf("invalid configuration geoip.presets; invalid preset name ignored")
			continue
		}
		cfg.Server.GeoIP.Presets[name] = validateCountryCodes(countries, "geoip.presets."+name)
	}
	if cfg.Server.Scheduler.Timezone == "" {
		cfg.Server.Scheduler.Timezone = "America/New_York"
	}
	if _, err := time.LoadLocation(cfg.Server.Scheduler.Timezone); err != nil {
		log.Printf("invalid scheduler.timezone %q, using default America/New_York", cfg.Server.Scheduler.Timezone)
		cfg.Server.Scheduler.Timezone = "America/New_York"
		if _, err := time.LoadLocation(cfg.Server.Scheduler.Timezone); err != nil {
			log.Printf("scheduler default timezone America/New_York unavailable, using UTC")
			cfg.Server.Scheduler.Timezone = "UTC"
		}
	}
	if strings.TrimSpace(cfg.Server.Branding.Title) == "" {
		cfg.Server.Branding.Title = DefaultConfig().Server.Branding.Title
	}
	if strings.TrimSpace(cfg.Server.Branding.Description) == "" {
		cfg.Server.Branding.Description = DefaultConfig().Server.Branding.Description
	}
	if cfg.Server.SEO.TitleSeparator == "" {
		cfg.Server.SEO.TitleSeparator = " - "
	}
	if len(cfg.Server.SEO.TitleSeparator) > 8 {
		log.Printf("invalid configuration seo.title_separator; using default")
		cfg.Server.SEO.TitleSeparator = " - "
	}
	filteredMetaTags := make(map[string]string, min(len(cfg.Server.SEO.MetaTags), 20))
	for name, content := range cfg.Server.SEO.MetaTags {
		if !validMetaTagName(name) || len(filteredMetaTags) >= 20 {
			log.Printf("invalid configuration seo.meta_tags; invalid or excess entry ignored")
			continue
		}
		filteredMetaTags[name] = content
	}
	cfg.Server.SEO.MetaTags = filteredMetaTags
	validateVerificationCode(&cfg.Server.SEO.Verification.Google, "seo.verification.google", func(value string) bool {
		return len(value) <= 43 && asciiRunes(value, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_-")
	})
	validateVerificationCode(&cfg.Server.SEO.Verification.Bing, "seo.verification.bing", func(value string) bool {
		return len(value) <= 32 && asciiRunes(value, "ABCDEF0123456789")
	})
	validateVerificationCode(&cfg.Server.SEO.Verification.Yandex, "seo.verification.yandex", func(value string) bool {
		return len(value) <= 32 && asciiRunes(value, "abcdef0123456789")
	})
	validateVerificationCode(&cfg.Server.SEO.Verification.Baidu, "seo.verification.baidu", func(value string) bool {
		return len(value) <= 32 && asciiRunes(value, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789")
	})
	validateVerificationCode(&cfg.Server.SEO.Verification.Pinterest, "seo.verification.pinterest", func(value string) bool {
		return len(value) <= 32 && asciiRunes(value, "abcdef0123456789")
	})
	validateVerificationCode(&cfg.Server.SEO.Verification.Facebook, "seo.verification.facebook", func(value string) bool {
		return len(value) <= 64 && asciiRunes(value, "abcdefghijklmnopqrstuvwxyz0123456789")
	})
	validCustom := make([]CustomVerificationMeta, 0, len(cfg.Server.SEO.Verification.Custom))
	for _, tag := range cfg.Server.SEO.Verification.Custom {
		name := tag.Name != "" && tag.Property == "" && validVerificationAttribute(tag.Name)
		property := tag.Property != "" && tag.Name == "" && validVerificationAttribute(tag.Property)
		if (!name && !property) || tag.Content == "" || len(tag.Content) > 256 {
			log.Printf("invalid configuration seo.verification.custom; invalid tag ignored")
			continue
		}
		validCustom = append(validCustom, tag)
	}
	cfg.Server.SEO.Verification.Custom = validCustom
	if cfg.Server.SEO.Canonical != "" {
		canonicalURL, err := url.Parse(cfg.Server.SEO.Canonical)
		if err != nil || canonicalURL.Scheme != "https" || canonicalURL.Host == "" || canonicalURL.User != nil {
			log.Printf("invalid configuration seo.canonical; using request origin")
			cfg.Server.SEO.Canonical = ""
		}
	}
	if cfg.Server.SEO.OpenGraph.Type == "" {
		cfg.Server.SEO.OpenGraph.Type = "website"
	}
	if cfg.Server.SEO.Twitter.Card == "" {
		cfg.Server.SEO.Twitter.Card = "summary_large_image"
	}
	if cfg.Server.SEO.Sitemap.MaxURLs < 1 || cfg.Server.SEO.Sitemap.MaxURLs > 50000 {
		log.Printf("invalid configuration seo.sitemap.max_urls; using default 50000")
		cfg.Server.SEO.Sitemap.MaxURLs = 50000
	}
	if cfg.Server.SEO.Feed.MaxItems < 1 || cfg.Server.SEO.Feed.MaxItems > 200 {
		log.Printf("invalid configuration seo.feed.max_items; using default 50")
		cfg.Server.SEO.Feed.MaxItems = 50
	}
	if cfg.Server.Security.Reports.RetentionDays <= 0 {
		cfg.Server.Security.Reports.RetentionDays = 365
	}
	provider := strings.ToLower(strings.TrimSpace(cfg.Server.Pages.Contact.Captcha))
	if provider == "" {
		provider = "simple"
		cfg.Server.Pages.Contact.Captcha = provider
	}
	if provider != "simple" && provider != "recaptcha" && provider != "hcaptcha" {
		log.Printf("invalid configuration page.contact.captcha; using default simple")
		provider = "simple"
		cfg.Server.Pages.Contact.Captcha = provider
	}
	if provider != "simple" && (strings.TrimSpace(cfg.Server.Pages.Contact.CaptchaSiteKey) == "" || strings.TrimSpace(cfg.Server.Pages.Contact.CaptchaSecretKey) == "") {
		log.Printf("invalid configuration page.contact.captcha; missing provider keys, using default simple")
		cfg.Server.Pages.Contact.Captcha = "simple"
	}
	window := strings.TrimSpace(cfg.Server.Pages.Contact.Antispam.Window)
	if window == "" {
		window = "1h"
		cfg.Server.Pages.Contact.Antispam.Window = window
	}
	if _, err := time.ParseDuration(window); err != nil {
		log.Printf("invalid configuration page.contact.antispam.window; using default 1h")
		cfg.Server.Pages.Contact.Antispam.Window = "1h"
	}
	if cfg.Server.Pages.Contact.Antispam.MinFillSeconds < 0 || cfg.Server.Pages.Contact.Antispam.MaxAgeSeconds < 0 || cfg.Server.Pages.Contact.Antispam.MaxLinks < 0 || cfg.Server.Pages.Contact.Antispam.Strikes < 0 || cfg.Server.Pages.Contact.Antispam.BanHours < 0 || cfg.Server.Pages.Contact.Antispam.ReviewMinSeconds < 0 || cfg.Server.Pages.Contact.Antispam.ReviewMaxSeconds < 0 || cfg.Server.Pages.Contact.Antispam.DuplicateWindowHours < 0 {
		log.Printf("invalid configuration page.contact.antispam; negative values use defaults")
		cfg.Server.Pages.Contact.Antispam = DefaultConfig().Server.Pages.Contact.Antispam
	}
	tlsMode := strings.ToLower(strings.TrimSpace(cfg.Server.Notifications.Email.SMTP.TLS))
	if tlsMode == "" {
		tlsMode = "auto"
		cfg.Server.Notifications.Email.SMTP.TLS = tlsMode
	}
	if tlsMode != "auto" && tlsMode != "starttls" && tlsMode != "tls" && tlsMode != "none" {
		log.Printf("invalid configuration notify.email.smtp_tls; using default auto")
		cfg.Server.Notifications.Email.SMTP.TLS = "auto"
	}
	port := cfg.Server.Notifications.Email.SMTP.Port
	if port < 0 || port > 65535 {
		log.Printf("invalid configuration notify.email.smtp_port; using default 587")
		cfg.Server.Notifications.Email.SMTP.Port = 587
	}
	diskLow := &cfg.Server.Notifications.DiskLow
	if diskLow.ThresholdPercent < 1 || diskLow.ThresholdPercent > 100 {
		diskLow.ThresholdPercent = 85
	}
	if repeat, err := time.ParseDuration(diskLow.Repeat); err != nil || repeat < time.Hour {
		diskLow.Repeat = "24h"
	}
	if cfg.Server.Notifications.Email.Events == nil {
		cfg.Server.Notifications.Email.Events = DefaultConfig().Server.Notifications.Email.Events
	}
	if cfg.Server.Maintenance.Cleanup.DiskThreshold < 1 || cfg.Server.Maintenance.Cleanup.DiskThreshold > 100 {
		cfg.Server.Maintenance.Cleanup.DiskThreshold = 90
	}
	if cfg.Server.Maintenance.Cleanup.LogRetentionDays < 0 {
		cfg.Server.Maintenance.Cleanup.LogRetentionDays = 7
	}
	if interval, err := time.ParseDuration(cfg.Server.Maintenance.SelfHealing.RetryInterval); err != nil || interval <= 0 {
		cfg.Server.Maintenance.SelfHealing.RetryInterval = "30s"
	}
	if cfg.Server.Maintenance.SelfHealing.MaxAttempts < 0 {
		cfg.Server.Maintenance.SelfHealing.MaxAttempts = 0
	}
	return nil
}

func validateAnnouncements(messages []AnnouncementConfig) []AnnouncementConfig {
	valid := make([]AnnouncementConfig, 0, len(messages))
	seen := make(map[string]struct{}, len(messages))
	for index, message := range messages {
		message.ID = strings.TrimSpace(message.ID)
		if !validAnnouncementID(message.ID) || strings.TrimSpace(message.Message) == "" {
			log.Printf("invalid configuration web.announcements.messages[%d]; skipping message with missing or invalid id or message", index)
			continue
		}
		if _, exists := seen[message.ID]; exists {
			log.Printf("invalid configuration web.announcements.messages[%d].id; duplicate id, skipping message", index)
			continue
		}
		seen[message.ID] = struct{}{}
		message.Type = strings.ToLower(strings.TrimSpace(message.Type))
		if message.Type == "" {
			message.Type = "info"
		}
		switch message.Type {
		case "info", "warning", "error", "success":
		default:
			log.Printf("invalid configuration web.announcements.messages[%d].type; using info", index)
			message.Type = "info"
		}
		start, hasStart := parseAnnouncementTime(message.Start)
		end, hasEnd := parseAnnouncementTime(message.End)
		if message.Start != "" && !hasStart || message.End != "" && !hasEnd || hasStart && hasEnd && !end.After(start) {
			log.Printf("invalid configuration web.announcements.messages[%d] time window; skipping message", index)
			continue
		}
		valid = append(valid, message)
	}
	return valid
}

func validAnnouncementID(value string) bool {
	if len(value) == 0 || len(value) > 64 {
		return false
	}
	first := value[0]
	if (first < 'a' || first > 'z') && (first < '0' || first > '9') {
		return false
	}
	for _, character := range value {
		if character >= 'a' && character <= 'z' || character >= '0' && character <= '9' || character == '-' {
			continue
		}
		return false
	}
	return true
}

func parseAnnouncementTime(value string) (time.Time, bool) {
	if value == "" {
		return time.Time{}, false
	}
	parsed, err := time.Parse(time.RFC3339, value)
	if err != nil {
		return time.Time{}, false
	}
	_, offset := parsed.Zone()
	return parsed.UTC(), offset == 0
}

func validAccentColor(value string) bool {
	if len(value) != 7 || value[0] != '#' {
		return false
	}
	for _, character := range value[1:] {
		if character < '0' || character > '9' {
			if character < 'a' || character > 'f' {
				if character < 'A' || character > 'F' {
					return false
				}
			}
		}
	}
	return true
}

func validateCacheConfig(settings *CacheConfig) error {
	if settings.Type == "" {
		settings.Type = "memory"
	}
	if settings.URL != "" {
		parsed, err := url.Parse(settings.URL)
		if err != nil || parsed.Hostname() == "" || parsed.User != nil && parsed.User.Username() == "" && parsed.User.String() == "" {
			return fmt.Errorf("cache.url is invalid; use the URL form")
		}
		switch parsed.Scheme {
		case "redis", "rediss":
			settings.Type = "redis"
			settings.TLS = settings.TLS || parsed.Scheme == "rediss"
		case "valkey", "valkeys":
			settings.Type = "valkey"
			settings.TLS = settings.TLS || parsed.Scheme == "valkeys"
		default:
			return fmt.Errorf("cache.url is invalid; use the URL form")
		}
	}
	switch settings.Type {
	case "none", "memory":
		return nil
	case "valkey", "redis":
	default:
		log.Printf("invalid cache.type %q; using memory", settings.Type)
		settings.Type = "memory"
		return nil
	}
	if settings.URL == "" && (strings.TrimSpace(settings.Host) == "" || settings.Port < 1 || settings.Port > 65535) {
		return fmt.Errorf("cache host and port are invalid")
	}
	if settings.PoolSize <= 0 {
		settings.PoolSize = 10
	}
	if settings.MinIdle < 0 || settings.MinIdle > settings.PoolSize {
		settings.MinIdle = 2
	}
	if _, err := time.ParseDuration(settings.Timeout); err != nil || settings.Timeout == "" {
		settings.Timeout = "5s"
	}
	if settings.Prefix == "" {
		settings.Prefix = "anime:"
	}
	if _, err := time.ParseDuration(settings.TTL); err != nil || settings.TTL == "" {
		settings.TTL = "1h"
	}
	if (settings.TLSCert == "") != (settings.TLSKey == "") {
		return fmt.Errorf("cache.tls_cert and cache.tls_key must be configured together")
	}
	return nil
}

func validateBlocklists(settings BlocklistsConfig) error {
	seen := map[string]bool{"firehol_level1": true}
	for _, source := range settings.ExtraSources {
		id := strings.TrimSpace(source.ID)
		if id == "" || strings.ToLower(id) != id {
			return fmt.Errorf("security.blocklists.extra_sources id must be lowercase")
		}
		for _, char := range id {
			validCharacter := char >= 'a' && char <= 'z' || char >= '0' && char <= '9'
			if !validCharacter && char != '_' {
				return fmt.Errorf("security.blocklists.extra_sources id %q is invalid", id)
			}
		}
		if seen[id] {
			return fmt.Errorf("security.blocklists.extra_sources id %q is duplicated or reserved", id)
		}
		seen[id] = true
		if source.Type != "ip" && source.Type != "domain" {
			return fmt.Errorf("security.blocklists.extra_sources %q type must be ip or domain", id)
		}
		parsed, err := url.Parse(strings.TrimSpace(source.URL))
		if err != nil || parsed.Scheme != "https" || parsed.Hostname() == "" || parsed.User != nil {
			return fmt.Errorf("security.blocklists.extra_sources %q url must use HTTPS", id)
		}
	}
	return nil
}

func validateCountryCodes(countries []string, key string) []string {
	valid := make([]string, 0, len(countries))
	seen := make(map[string]struct{}, len(countries))
	for _, country := range countries {
		country = strings.TrimSpace(country)
		if len(country) != 2 || country != strings.ToUpper(country) || !asciiRunes(country, "ABCDEFGHIJKLMNOPQRSTUVWXYZ") {
			log.Printf("invalid configuration %s; country code ignored", key)
			continue
		}
		if _, exists := seen[country]; exists {
			continue
		}
		seen[country] = struct{}{}
		valid = append(valid, country)
	}
	return valid
}

func validateGeoIPBehavior(value, key string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "", "allow":
		return "allow"
	case "block":
		return "block"
	default:
		log.Printf("invalid configuration %s; using allow", key)
		return "allow"
	}
}

func validatePrivacyConfig(privacy *PrivacyConfig) {
	defaults := DefaultConfig().Server.Privacy
	if privacy.Consent.Position != "top" && privacy.Consent.Position != "bottom" {
		log.Printf("invalid configuration privacy.consent.position; using default bottom")
		privacy.Consent.Position = "bottom"
	}
	policyURL := strings.TrimSpace(privacy.Consent.Policy.URL)
	if policyURL == "" {
		privacy.Consent.Policy.URL = defaults.Consent.Policy.URL
	} else {
		parsed, err := url.Parse(policyURL)
		validRelative := err == nil && !parsed.IsAbs() && parsed.Host == "" && strings.HasPrefix(parsed.Path, "/") && !strings.HasPrefix(parsed.Path, "//")
		validAbsolute := err == nil && parsed.Scheme == "https" && parsed.Host != "" && parsed.User == nil
		if !validRelative && !validAbsolute {
			log.Printf("invalid configuration privacy.consent.policy.url; using default")
			privacy.Consent.Policy.URL = defaults.Consent.Policy.URL
		}
	}
	if privacy.Consent.Policy.Text == "" {
		privacy.Consent.Policy.Text = defaults.Consent.Policy.Text
	}
	if privacy.Consent.Buttons.Decline == "" {
		privacy.Consent.Buttons.Decline = defaults.Consent.Buttons.Decline
	}
	if privacy.Consent.Buttons.Accept == "" {
		privacy.Consent.Buttons.Accept = defaults.Consent.Buttons.Accept
	}
	if privacy.Retention.Period == "" {
		privacy.Retention.Period = defaults.Retention.Period
	}
	if privacy.Cookies.Essential.Description == "" {
		privacy.Cookies.Essential = defaults.Cookies.Essential
	}
	privacy.Cookies.Essential.Enabled = true
	if privacy.Cookies.Preferences.Description == "" {
		privacy.Cookies.Preferences = defaults.Cookies.Preferences
	}
	if privacy.Cookies.Analytics.Description == "" {
		privacy.Cookies.Analytics = defaults.Cookies.Analytics
	}
	if privacy.Cookies.Analytics.DescriptionSuffixNotSold == "" {
		privacy.Cookies.Analytics.DescriptionSuffixNotSold = defaults.Cookies.Analytics.DescriptionSuffixNotSold
	}
	if privacy.Cookies.Analytics.DescriptionSuffixSold == "" {
		privacy.Cookies.Analytics.DescriptionSuffixSold = defaults.Cookies.Analytics.DescriptionSuffixSold
	}
}

func validateVerificationCode(value *string, key string, valid func(string) bool) {
	if *value != "" && !valid(*value) {
		log.Printf("invalid configuration %s; tag will not be rendered", key)
		*value = ""
	}
}

func asciiRunes(value, allowed string) bool {
	if value == "" {
		return false
	}
	for _, char := range value {
		if !strings.ContainsRune(allowed, char) {
			return false
		}
	}
	return true
}

func validVerificationAttribute(value string) bool {
	if value == "" {
		return false
	}
	for _, char := range value {
		if (char < 'a' || char > 'z') && (char < 'A' || char > 'Z') && (char < '0' || char > '9') && char != '-' && char != '_' {
			return false
		}
	}
	return true
}

func validMetaTagName(name string) bool {
	if name == "" {
		return false
	}
	for _, char := range name {
		if (char < 'a' || char > 'z') && (char < '0' || char > '9') && !strings.ContainsRune(":_.-", char) {
			return false
		}
	}
	switch name {
	case "description", "keywords", "author", "robots", "viewport":
		return false
	default:
		return true
	}
}

func validateI18nConfig(cfg *I18nConfig) {
	defaults := i18n.Languages()
	if len(cfg.AvailableLanguages) == 0 {
		cfg.AvailableLanguages = defaults
	}
	available := make(map[string]bool, len(cfg.AvailableLanguages))
	valid := true
	for _, language := range cfg.AvailableLanguages {
		canonical, ok := i18n.CanonicalLanguage(language)
		if !ok || canonical != language || available[language] {
			valid = false
			break
		}
		available[language] = true
	}
	for _, language := range i18n.RequiredLanguages() {
		if !available[language] {
			valid = false
		}
	}
	defaultLanguage, ok := i18n.CanonicalLanguage(cfg.DefaultLanguage)
	if !ok || defaultLanguage != cfg.DefaultLanguage || !available[defaultLanguage] {
		valid = false
	}
	if !valid {
		log.Printf("invalid configuration i18n; using default languages")
		cfg.DefaultLanguage = "en"
		cfg.AvailableLanguages = defaults
	}
}

// generateConfigYAML generates YAML content with comments
func generateConfigYAML(cfg *Config) string {
	cacheURL := cfg.Server.Cache.URL
	if cacheURLHasCredential(cacheURL) {
		cacheURL = ""
	}
	generated := fmt.Sprintf(`# Base configuration. Files in server.d/ override it, credentials are in secrets.yml; see docs/configuration.md.

server:
  port: "%s"
  fqdn: "%s"
  address: "%s"
  pid: %t
  daemonize: %t
  database:
    driver: "%s"
    url: "%s"
    pool:
      max_open: %d
      max_idle: %d
      max_lifetime: "%s"
      max_idle_time: "%s"
  cache:
    type: "%s"
    url: "%s"
    host: "%s"
    port: %d
    username: "%s"
    db: %d
    tls: %t
    tls_skip_verify: %t
    tls_ca: "%s"
    tls_cert: "%s"
    tls_key: "%s"
    pool_size: %d
    min_idle: %d
    timeout: "%s"
    prefix: "%s"
    ttl: "%s"
  baseurl: "%s"
  mode: "%s"
  update:
    branch: "%s"
    auto_install: %t
    defer_days: %d
    cli_min_version: "%s"

  metrics:
    enabled: %t
    endpoint: "%s"
    include_system: %t
    include_app: %t
    include_runtime: %t
    root:
      enabled: %t
    auth:
      allow_unauthenticated: %t
    loki:
      max_entries: %d
      max_age: "%s"
    duration_buckets: %s
    size_buckets: %s

  scheduler:
    timezone: "%s"
    catch_up_window: "%s"
    tasks:
%s

  geoip:
    deny_countries: %s
    allow_countries: %s
    unknown_behavior: %q
    tor_behavior: %q
    presets: %s

  backup:
    encryption:
      enabled: %t
    retention:
      max_backups: %d
      keep_weekly: %d
      keep_monthly: %d
      keep_yearly: %d
      max_total_size: "%s"

  restore:
    max_archive_size: "%s"
    max_expanded_size: "%s"
    max_files: %d
    max_file_size: "%s"
    max_ratio: %d

  compliance:
    gdpr: %t
    ccpa: %t
    hipaa: %t
    soc2: %t
    pci_dss: %t
    iso27001: %t
    fedramp: %t
    lgpd: %t
    pipeda: %t
    appi: %t
    pdpa: %t

  logging:
    access_format: "%s"
    level: "%s"

  privacy:
    data:
      sold: %t

  contact:
    admin:
      email: "%s"
    security:
      email: "%s"
    abuse:
      email: "%s"
    dpo:
      name: "%s"
      email: "%s"
    general:
      email: "%s"
  security:
    reports:
      retention_days: %d
    blocklists:
      enabled: true
      extra_sources: []
  notifications:
    email:
      smtp:
        host: "%s"
        port: %d
        username: "%s"
        tls: "%s"
      from:
        name: "%s"
        email: "%s"
      events:
        startup: false
        shutdown: false
        backup_complete: false
        backup_failed: true
        ssl_expiring: true
        ssl_renewed: false
        ssl_renewal_failed: true
        security_alert: true
        database_error: true
        scheduler_error: true
        update_available: false
        update_installed: true
        update_failed: true
        update_staged: true
    disk_low:
      enabled: true
      threshold_percent: 85
      check_interval: 5m
      repeat: 24h
  pages:
    contact:
      enabled: %t
      captcha: "%s"
      captcha_site_key: "%s"
      success_message: "%s"
      antispam:
        honeypot: %t
        min_fill_seconds: %d
        max_age_seconds: %d
        per_ip: %d
        per_email: %d
        global: %d
        window: "%s"
        max_links: %d
        reject_markup: %t
        blocked_words: %s
        blocked_email_domains: %s
        strikes: %d
        ban_hours: %d
        review_min_seconds: %d
        review_max_seconds: %d
        duplicate_window_hours: %d

notify:
  webui:
    position: "%s"
    duration: %d
    warning_duration: %d

web-ui:
  theme: "%s"
  logo: "%s"
  favicon: "%s"
  notifications:
    enabled: %t
    announcements: %s

web-robots:
  allow: %s
  deny: %s

web-security:
  admin: "%s"
  cors: "%s"
  report_url: "%s"
  contact: "%s"
  policy: "%s"
  keyservers: %s
  publish_pgp_key: %t

cli:
  binary_download:
    dir: "%s"
    require_auth: %t
`,
		cfg.Server.Port,
		cfg.Server.FQDN,
		cfg.Server.Address,
		cfg.Server.PIDFile,
		cfg.Server.Daemonize,
		cfg.Server.Database.Driver,
		cfg.Server.Database.URL,
		cfg.Server.Database.Pool.MaxOpen,
		cfg.Server.Database.Pool.MaxIdle,
		cfg.Server.Database.Pool.MaxLifetime,
		cfg.Server.Database.Pool.MaxIdleTime,
		cfg.Server.Cache.Type,
		cacheURL,
		cfg.Server.Cache.Host,
		cfg.Server.Cache.Port,
		cfg.Server.Cache.Username,
		cfg.Server.Cache.DB,
		cfg.Server.Cache.TLS,
		cfg.Server.Cache.TLSSkipVerify,
		cfg.Server.Cache.TLSCA,
		cfg.Server.Cache.TLSCert,
		cfg.Server.Cache.TLSKey,
		cfg.Server.Cache.PoolSize,
		cfg.Server.Cache.MinIdle,
		cfg.Server.Cache.Timeout,
		cfg.Server.Cache.Prefix,
		cfg.Server.Cache.TTL,
		cfg.Server.BaseURL,
		cfg.Server.Mode,
		cfg.Server.Update.Branch,
		cfg.Server.Update.AutoInstall,
		cfg.Server.Update.DeferDays,
		cfg.Server.Update.CLIMinVersion,
		cfg.Server.Metrics.Enabled,
		cfg.Server.Metrics.Endpoint,
		cfg.Server.Metrics.IncludeSystem,
		cfg.Server.Metrics.IncludeApp,
		cfg.Server.Metrics.IncludeRuntime,
		cfg.Server.Metrics.Root.Enabled,
		cfg.Server.Metrics.Auth.AllowUnauthenticated,
		cfg.Server.Metrics.Loki.MaxEntries,
		cfg.Server.Metrics.Loki.MaxAge,
		formatFloatSlice(cfg.Server.Metrics.DurationBuckets),
		formatFloatSlice(cfg.Server.Metrics.SizeBuckets),
		cfg.Server.Scheduler.Timezone,
		cfg.Server.Scheduler.CatchUpWindow,
		formatSchedulerTasks(cfg.Server.Scheduler.Tasks),
		formatStringSlice(cfg.Server.GeoIP.DenyCountries),
		formatStringSlice(cfg.Server.GeoIP.AllowCountries),
		cfg.Server.GeoIP.UnknownBehavior,
		cfg.Server.GeoIP.TorBehavior,
		formatCountryPresets(cfg.Server.GeoIP.Presets),
		cfg.Server.Backup.Encryption.Enabled,
		cfg.Server.Backup.Retention.MaxBackups,
		cfg.Server.Backup.Retention.KeepWeekly,
		cfg.Server.Backup.Retention.KeepMonthly,
		cfg.Server.Backup.Retention.KeepYearly,
		cfg.Server.Backup.Retention.MaxTotalSize,
		cfg.Server.Restore.MaxArchiveSize,
		cfg.Server.Restore.MaxExpandedSize,
		cfg.Server.Restore.MaxFiles,
		cfg.Server.Restore.MaxFileSize,
		cfg.Server.Restore.MaxRatio,
		cfg.Server.Compliance.GDPR,
		cfg.Server.Compliance.CCPA,
		cfg.Server.Compliance.HIPAA,
		cfg.Server.Compliance.SOC2,
		cfg.Server.Compliance.PCIDSS,
		cfg.Server.Compliance.ISO27001,
		cfg.Server.Compliance.FedRAMP,
		cfg.Server.Compliance.LGPD,
		cfg.Server.Compliance.PIPEDA,
		cfg.Server.Compliance.APPI,
		cfg.Server.Compliance.PDPA,
		cfg.Server.Logging.AccessFormat,
		cfg.Server.Logging.Level,
		cfg.Server.Privacy.Data.Sold,
		cfg.Server.Contact.Admin.Email,
		cfg.Server.Contact.Security.Email,
		cfg.Server.Contact.Abuse.Email,
		cfg.Server.Contact.DPO.Name,
		cfg.Server.Contact.DPO.Email,
		cfg.Server.Contact.General.Email,
		cfg.Server.Security.Reports.RetentionDays,
		cfg.Server.Notifications.Email.SMTP.Host,
		cfg.Server.Notifications.Email.SMTP.Port,
		cfg.Server.Notifications.Email.SMTP.Username,
		cfg.Server.Notifications.Email.SMTP.TLS,
		cfg.Server.Notifications.Email.From.Name,
		cfg.Server.Notifications.Email.From.Email,
		cfg.Server.Pages.Contact.Enabled,
		cfg.Server.Pages.Contact.Captcha,
		cfg.Server.Pages.Contact.CaptchaSiteKey,
		cfg.Server.Pages.Contact.SuccessMessage,
		cfg.Server.Pages.Contact.Antispam.Honeypot,
		cfg.Server.Pages.Contact.Antispam.MinFillSeconds,
		cfg.Server.Pages.Contact.Antispam.MaxAgeSeconds,
		cfg.Server.Pages.Contact.Antispam.PerIP,
		cfg.Server.Pages.Contact.Antispam.PerEmail,
		cfg.Server.Pages.Contact.Antispam.Global,
		cfg.Server.Pages.Contact.Antispam.Window,
		cfg.Server.Pages.Contact.Antispam.MaxLinks,
		cfg.Server.Pages.Contact.Antispam.RejectMarkup,
		formatStringSlice(cfg.Server.Pages.Contact.Antispam.BlockedWords),
		formatStringSlice(cfg.Server.Pages.Contact.Antispam.BlockedEmailDomains),
		cfg.Server.Pages.Contact.Antispam.Strikes,
		cfg.Server.Pages.Contact.Antispam.BanHours,
		cfg.Server.Pages.Contact.Antispam.ReviewMinSeconds,
		cfg.Server.Pages.Contact.Antispam.ReviewMaxSeconds,
		cfg.Server.Pages.Contact.Antispam.DuplicateWindowHours,
		cfg.Notify.WebUI.Position,
		cfg.Notify.WebUI.Duration,
		cfg.Notify.WebUI.WarningDuration,
		cfg.WebUI.Theme,
		cfg.WebUI.Logo,
		cfg.WebUI.Favicon,
		cfg.WebUI.Notifications.Enabled,
		formatAnnouncementMessages(cfg.WebUI.Notifications.Announcements),
		formatStringSlice(cfg.WebRobots.Allow),
		formatStringSlice(cfg.WebRobots.Deny),
		cfg.WebSecurity.Admin,
		cfg.WebSecurity.CORS,
		cfg.WebSecurity.ReportURL,
		cfg.WebSecurity.Contact,
		cfg.WebSecurity.Policy,
		formatStringSlice(cfg.WebSecurity.Keyservers),
		cfg.WebSecurity.PublishPGPKey,
		cfg.CLI.BinaryDownload.Dir,
		cfg.CLI.BinaryDownload.RequireAuth,
	)
	generated = strings.Replace(generated, "\n  logging:\n", "\n"+formatLogsYAML(cfg.Server.Logs)+"\n  logging:\n", 1)
	generated = strings.Replace(generated, "\n  logging:\n", "\n"+formatSSLConfigYAML(cfg.Server.SSL)+"\n  logging:\n", 1)
	torAndI2P := fmt.Sprintf(`tor:
  enabled: %t
  binary: %q
  expose: %t
  use_network: %t
  max_circuits: %d
  startup_timeout: %d
  circuit_timeout: %d
  bootstrap_timeout: %d
  safe_logging: %t
  max_streams_per_circuit: %d
  close_circuit_on_stream_limit: %t
  bandwidth_rate: %q
  bandwidth_burst: %q
  max_monthly_bandwidth: %q
  num_intro_points: %d
  virtual_port: %d

i2p:
  enabled: %t
  expose: %t
  binary: %q
  sam_address: %q
  virtual_port: %d
  inbound_length: %d
  outbound_length: %d
  inbound_quantity: %d
  outbound_quantity: %d
  signature_type: %d
  bootstrap_timeout: %d

`, cfg.Tor.Enabled, cfg.Tor.Binary, cfg.Tor.Expose, cfg.Tor.UseNetwork, cfg.Tor.MaxCircuits, cfg.Tor.StartupTimeout, cfg.Tor.CircuitTimeout, cfg.Tor.BootstrapTimeout, cfg.Tor.SafeLogging, cfg.Tor.MaxStreamsPerCircuit, cfg.Tor.CloseCircuitOnStreamLimit, cfg.Tor.BandwidthRate, cfg.Tor.BandwidthBurst, cfg.Tor.MaxMonthlyBandwidth, cfg.Tor.NumIntroPoints, cfg.Tor.VirtualPort, cfg.I2P.Enabled, cfg.I2P.Expose, cfg.I2P.Binary, cfg.I2P.SAMAddress, cfg.I2P.VirtualPort, cfg.I2P.InboundLength, cfg.I2P.OutboundLength, cfg.I2P.InboundQuantity, cfg.I2P.OutboundQuantity, cfg.I2P.SignatureType, cfg.I2P.BootstrapTimeout)
	generated = strings.Replace(generated, "\n  scheduler:", fmt.Sprintf("\n  maintenance:\n    self_healing:\n      retry_interval: %s\n      max_attempts: %d\n    cleanup:\n      disk_threshold: %d\n      log_retention_days: %d\n    notify:\n      on_enter: %t\n      on_exit: %t\n\n  scheduler:", cfg.Server.Maintenance.SelfHealing.RetryInterval, cfg.Server.Maintenance.SelfHealing.MaxAttempts, cfg.Server.Maintenance.Cleanup.DiskThreshold, cfg.Server.Maintenance.Cleanup.LogRetentionDays, cfg.Server.Maintenance.Notify.OnEnter, cfg.Server.Maintenance.Notify.OnExit), 1)
	generated = strings.Replace(generated, "\ncli:\n  binary_download:", fmt.Sprintf("\ndata:\n  security_dir: %q\n  cve:\n    source: %q\n  trivy:\n    enabled: %t\n    source: %q\n\ncli:\n  binary_download:", cfg.Data.SecurityDir, cfg.Data.CVE.Source, cfg.Data.Trivy.Enabled, cfg.Data.Trivy.Source), 1)
	generated = replaceConfigSection(generated, "\n  notifications:\n", "\n  pages:", "")
	generated = replaceConfigSection(generated, "\nnotify:\n", "\nweb-ui:", formatNotifyYAML(cfg))
	generated = replaceConfigSection(generated, "\nweb-ui:\n", "\ncli:\n", formatWebYAML(cfg))
	generated = strings.Replace(generated, "\nweb:\n", "\n"+torAndI2P+"web:\n", 1)
	return canonicalizeGeneratedConfig(generated)
}

func replaceConfigSection(content, startMarker, endMarker, replacement string) string {
	start := strings.Index(content, startMarker)
	if start < 0 {
		return content
	}
	end := strings.Index(content[start+len(startMarker):], endMarker)
	if end < 0 {
		return content
	}
	end += start + len(startMarker)
	return content[:start] + "\n" + replacement + content[end:]
}

func formatNotifyYAML(cfg *Config) string {
	settings := cfg.Server.Notifications
	var output strings.Builder
	output.WriteString("notify:\n  email:\n")
	fmt.Fprintf(&output, "    smtp_host: %q\n    smtp_port: %d\n    smtp_username: %q\n    smtp_tls: %q\n", settings.Email.SMTP.Host, settings.Email.SMTP.Port, settings.Email.SMTP.Username, settings.Email.SMTP.TLS)
	fmt.Fprintf(&output, "    from_name: %q\n    from_email: %q\n    reply_to: %q\n", settings.Email.From.Name, settings.Email.From.Email, settings.Email.ReplyTo)
	events := settings.Email.Events
	if events == nil {
		events = DefaultConfig().Server.Notifications.Email.Events
	}
	eventNames := make([]string, 0, len(events))
	for name := range events {
		eventNames = append(eventNames, name)
	}
	sort.Strings(eventNames)
	for _, name := range eventNames {
		fmt.Fprintf(&output, "    events_%s: %t\n", name, events[name])
	}
	fmt.Fprintf(&output, "  disk_low:\n    enabled: %t\n    threshold_percent: %d\n    repeat: %s\n", bool(settings.DiskLow.Enabled), settings.DiskLow.ThresholdPercent, settings.DiskLow.Repeat)
	fmt.Fprintf(&output, "  webui:\n    position: %q\n    duration: %d\n    warning_duration: %d\n", cfg.Notify.WebUI.Position, cfg.Notify.WebUI.Duration, cfg.Notify.WebUI.WarningDuration)
	return output.String()
}

func formatWebYAML(cfg *Config) string {
	var output strings.Builder
	output.WriteString("web:\n  ui:\n")
	fmt.Fprintf(&output, "    theme: %q\n    accent: %q\n    logo: %q\n    favicon: %q\n", cfg.WebUI.Theme, cfg.WebUI.Accent, cfg.WebUI.Logo, cfg.WebUI.Favicon)
	fmt.Fprintf(&output, "  announcements:\n    enabled: %t\n    messages:\n", bool(cfg.WebUI.Notifications.Enabled))
	output.WriteString(formatAnnouncementMessages(cfg.WebUI.Notifications.Announcements))
	fmt.Fprintf(&output, "  robots:\n    allow: %s\n    deny: %s\n", formatStringSlice(cfg.WebRobots.Allow), formatStringSlice(cfg.WebRobots.Deny))
	fmt.Fprintf(&output, "  llms:\n    include_endpoints: %t\n    include_schemas: %t\n    custom_sections: %s\n", cfg.WebLLMS.IncludeEndpoints, cfg.WebLLMS.IncludeSchemas, formatStringSlice(cfg.WebLLMS.CustomSections))
	fmt.Fprintf(&output, "  security:\n    admin: %q\n    cors: %q\n    report_url: %q\n    contact: %q\n    policy: %q\n    expires: %q\n    keyservers: %s\n    publish_pgp_key: %t\n", cfg.WebSecurity.Admin, cfg.WebSecurity.CORS, cfg.WebSecurity.ReportURL, cfg.WebSecurity.Contact, cfg.WebSecurity.Policy, cfg.WebSecurity.Expires, formatStringSlice(cfg.WebSecurity.Keyservers), bool(cfg.WebSecurity.PublishPGPKey))
	return output.String()
}

func formatAnnouncementMessages(messages []AnnouncementConfig) string {
	if len(messages) == 0 {
		return "      []\n"
	}
	encoded, err := yaml.Marshal(messages)
	if err != nil {
		return "      []\n"
	}
	lines := strings.Split(strings.TrimSuffix(string(encoded), "\n"), "\n")
	var output strings.Builder
	for _, line := range lines {
		output.WriteString("      " + line + "\n")
	}
	return output.String()
}

func formatLogsYAML(logs LogsConfig) string {
	format := func(name string, item LogPolicyConfig) string {
		output := fmt.Sprintf("    %s:\n      enabled: %t\n      filename: %q\n      format: %q\n      rotate: %q\n      keep: %q\n      compress: %t\n", name, item.Enabled, item.Filename, item.Format, item.Rotate, item.Keep, item.Compress)
		if name == "audit" {
			output += "      events:\n"
			for _, category := range []string{"configuration", "security", "backup", "server"} {
				output += fmt.Sprintf("        %s: %t\n", category, item.Events[category])
			}
			output += fmt.Sprintf("      include_user_agent: %t\n      mask_emails: %t\n      token_usage: %t\n", item.IncludeUserAgent, item.MaskEmails, item.TokenUsage)
		}
		return output
	}
	var out strings.Builder
	out.WriteString("  logs:\n    level: " + strconv.Quote(logs.Level) + "\n    defaults:\n      rotate: " + strconv.Quote(logs.Defaults.Rotate) + "\n      keep: " + strconv.Quote(logs.Defaults.Keep) + "\n")
	for _, entry := range []struct {
		name   string
		config LogPolicyConfig
	}{{"access", logs.Access}, {"server", logs.Server}, {"error", logs.Error}, {"app", logs.App}, {"auth", logs.Auth}, {"audit", logs.Audit}, {"security", logs.Security}, {"debug", logs.Debug}} {
		out.WriteString(format(entry.name, entry.config))
	}
	return out.String()
}

func formatSSLConfigYAML(ssl ServerSSLConfig) string {
	return fmt.Sprintf(`  ssl:
    enabled: %t
    cert: %q
    key: %q
    min_version: %q
    letsencrypt:
      enabled: %t
      email: %q
      challenge: %q
      staging: %t
      dns_provider: %q
      dns_credentials: {}
`, ssl.Enabled, ssl.Cert, ssl.Key, ssl.MinVersion, ssl.LetsEncrypt.Enabled, ssl.LetsEncrypt.Email, ssl.LetsEncrypt.Challenge, ssl.LetsEncrypt.Staging, ssl.LetsEncrypt.DNSProvider)
}

func formatStringSlice(s []string) string {
	if len(s) == 0 {
		return "[]"
	}
	result := "["
	for i, v := range s {
		if i > 0 {
			result += ", "
		}
		result += fmt.Sprintf("\"%s\"", v)
	}
	result += "]"
	return result
}

func formatFloatSlice(values []float64) string {
	if len(values) == 0 {
		return "[]"
	}
	parts := make([]string, 0, len(values))
	for _, value := range values {
		parts = append(parts, strconv.FormatFloat(value, 'f', -1, 64))
	}
	return "[" + strings.Join(parts, ", ") + "]"
}

func formatCountryPresets(presets map[string][]string) string {
	if len(presets) == 0 {
		return "{}"
	}
	names := make([]string, 0, len(presets))
	for name := range presets {
		names = append(names, name)
	}
	sort.Strings(names)
	parts := make([]string, 0, len(names))
	for _, name := range names {
		parts = append(parts, strconv.Quote(name)+": "+formatStringSlice(presets[name]))
	}
	return "{" + strings.Join(parts, ", ") + "}"
}

func formatSchedulerTasks(tasks map[string]SchedulerTaskConfig) string {
	if len(tasks) == 0 {
		return "      {}"
	}
	names := make([]string, 0, len(tasks))
	for name := range tasks {
		names = append(names, name)
	}
	sort.Strings(names)
	var builder strings.Builder
	for _, name := range names {
		task := tasks[name]
		fmt.Fprintf(&builder, "      %s:\n        schedule: %s\n", strconv.Quote(name), strconv.Quote(task.Schedule))
		if task.Enabled != nil {
			fmt.Fprintf(&builder, "        enabled: %t\n", *task.Enabled)
		}
		if task.RetryOnFail {
			builder.WriteString("        retry_on_fail: true\n")
		}
		if task.RetryDelay != "" {
			fmt.Fprintf(&builder, "        retry_delay: %s\n", strconv.Quote(task.RetryDelay))
		}
		if task.Timeout != "" {
			fmt.Fprintf(&builder, "        timeout: %s\n", strconv.Quote(task.Timeout))
		}
	}
	return strings.TrimSuffix(builder.String(), "\n")
}

// GetTheme returns the current theme
func GetTheme() string {
	cfg := Get()
	return cfg.WebUI.Theme
}

// GetCORS returns the CORS setting
func GetCORS() string {
	cfg := Get()
	if cfg.WebSecurity.CORS == "" {
		return "*"
	}
	return cfg.WebSecurity.CORS
}
