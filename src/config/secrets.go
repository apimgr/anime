package config

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

func loadOrCreateSecrets(configPath string, cfg *Config) error {
	cfg.GeneratedSecrets = nil
	path := filepath.Join(filepath.Dir(configPath), "secrets.yml")
	values := make(map[string]interface{})
	data, err := os.ReadFile(path)
	needsWrite := false
	if err == nil {
		if err := yaml.Unmarshal(data, &values); err != nil {
			if cached, ok := readCachedYAMLMap(path); ok {
				log.Printf("secrets file keeps last good copy: %s", filepath.Base(path))
				values = cached
			} else {
				log.Printf("secrets file ignored and regenerated: %s", filepath.Base(path))
				values = make(map[string]interface{})
				needsWrite = true
			}
		}
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("read secrets file: %w", err)
	} else {
		needsWrite = true
	}
	server := nestedMap(values, "server")
	token := stringValue(server["token"])
	if token == "" {
		token = cfg.Server.Token
	}
	if token == "" {
		var err error
		token, err = GenerateOperatorToken()
		if err != nil {
			return fmt.Errorf("generate operator token: %w", err)
		}
		cfg.GeneratedSecrets = append(cfg.GeneratedSecrets, "server.token")
	}
	if stringValue(server["token"]) != token {
		needsWrite = true
	}
	server["token"] = token
	cfg.Server.Token = token
	security := nestedMap(server, "security")
	secret := stringValue(security["encryption_key"])
	version := intValue(security["encryption_key_version"])
	if secret == "" {
		secret = cfg.Server.Security.EncryptionKey
		if secret != "" {
			needsWrite = true
		}
	}
	if secret == "" {
		key := make([]byte, 32)
		if _, err := rand.Read(key); err != nil {
			return fmt.Errorf("generate encryption key: %w", err)
		}
		secret = base64.StdEncoding.EncodeToString(key)
		needsWrite = true
		cfg.GeneratedSecrets = append(cfg.GeneratedSecrets, "server.security.encryption_key")
	}
	key, err := base64.StdEncoding.DecodeString(secret)
	if err != nil || len(key) != 32 {
		return fmt.Errorf("server.security.encryption_key must be base64-encoded 32-byte key material")
	}
	dataValues, hasData := values["data"].(map[string]interface{})
	if !hasData {
		dataValues = map[string]interface{}{}
	}
	cve, hasCVE := dataValues["cve"].(map[string]interface{})
	if !hasCVE {
		cve = map[string]interface{}{}
	}
	storedAPIKey := stringValue(cve["api_key"])
	if storedAPIKey == "" {
		storedAPIKey = cfg.Data.CVE.APIKey
	}
	if storedAPIKey != "" {
		plainAPIKey := storedAPIKey
		if strings.HasPrefix(storedAPIKey, "enc:v1:") {
			plain, err := decryptConfigSecret(key, storedAPIKey)
			if err != nil {
				return fmt.Errorf("decrypt NVD API key: %w", err)
			}
			plainAPIKey = plain
		} else {
			encrypted, err := encryptConfigSecret(key, storedAPIKey)
			if err != nil {
				return fmt.Errorf("encrypt NVD API key: %w", err)
			}
			storedAPIKey = encrypted
			needsWrite = true
		}
		if stringValue(cve["api_key"]) != storedAPIKey {
			cve["api_key"] = storedAPIKey
			dataValues["cve"] = cve
			values["data"] = dataValues
			needsWrite = true
		}
		cfg.Data.CVE.APIKey = plainAPIKey
	}
	if version == 0 {
		version = cfg.Server.Security.EncryptionKeyVersion
	}
	ssl := nestedMap(server, "ssl")
	letsencrypt := nestedMap(ssl, "letsencrypt")
	configuredCredentials := make(map[string]string)
	if cfg.Server.SSL.LetsEncrypt.DNSCredentials != nil {
		for key, value := range cfg.Server.SSL.LetsEncrypt.DNSCredentials {
			configuredCredentials[key] = value
		}
	}
	storedCredentials, _ := letsencrypt["dns_credentials"].(map[string]interface{})
	if storedCredentials == nil {
		storedCredentials = map[string]interface{}{}
	}
	resolvedCredentials := make(map[string]string)
	for name, value := range configuredCredentials {
		stored, ok := storedCredentials[name]
		if ok {
			value = stringValue(stored)
		}
		if strings.HasPrefix(value, "enc:v1:") {
			plain, err := decryptConfigSecret(key, value)
			if err != nil {
				return fmt.Errorf("decrypt DNS credential %s: %w", name, err)
			}
			if !ok {
				storedCredentials[name] = value
				needsWrite = true
			}
			value = plain
		} else if value != "" {
			encrypted, err := encryptConfigSecret(key, value)
			if err != nil {
				return fmt.Errorf("encrypt DNS credential %s: %w", name, err)
			}
			storedCredentials[name] = encrypted
			needsWrite = true
		}
		if value != "" {
			resolvedCredentials[name] = value
		}
	}
	for name, stored := range storedCredentials {
		if _, exists := resolvedCredentials[name]; exists {
			continue
		}
		value := stringValue(stored)
		if value == "" {
			continue
		}
		if !strings.HasPrefix(value, "enc:v1:") {
			encrypted, err := encryptConfigSecret(key, value)
			if err != nil {
				return fmt.Errorf("encrypt DNS credential %s: %w", name, err)
			}
			storedCredentials[name] = encrypted
			needsWrite = true
			resolvedCredentials[name] = value
			continue
		}
		plain, err := decryptConfigSecret(key, value)
		if err != nil {
			return fmt.Errorf("decrypt DNS credential %s: %w", name, err)
		}
		resolvedCredentials[name] = plain
	}
	if len(storedCredentials) > 0 {
		letsencrypt["dns_credentials"] = storedCredentials
		ssl["letsencrypt"] = letsencrypt
		server["ssl"] = ssl
		values["server"] = server
	} else {
		delete(letsencrypt, "dns_credentials")
		if len(letsencrypt) == 0 {
			delete(ssl, "letsencrypt")
		}
		if len(ssl) == 0 {
			delete(server, "ssl")
		}
	}
	cfg.Server.SSL.LetsEncrypt.DNSCredentials = resolvedCredentials
	if version == 0 {
		version = 1
		needsWrite = true
	}
	notifications := nestedMap(server, "notifications")
	email := nestedMap(notifications, "email")
	smtp := nestedMap(email, "smtp")
	smtpPassword := stringValue(smtp["password"])
	if smtpPassword == "" {
		smtpPassword = cfg.Server.Notifications.Email.SMTP.Password
		if smtpPassword != "" {
			smtp["password"] = smtpPassword
			needsWrite = true
		}
	}
	if smtpPassword != "" {
		smtp["password"] = smtpPassword
		email["smtp"] = smtp
		notifications["email"] = email
		server["notifications"] = notifications
		cfg.Server.Notifications.Email.SMTP.Password = smtpPassword
	}
	cache := nestedMap(server, "cache")
	cachePassword := stringValue(cache["password"])
	if cachePassword == "" {
		cachePassword = cfg.Server.Cache.Password
	}
	if cachePassword != "" {
		cache["password"] = cachePassword
		cfg.Server.Cache.Password = cachePassword
		needsWrite = true
	}
	cacheURL := stringValue(cache["url"])
	if cacheURL == "" {
		cacheURL = cfg.Server.Cache.URL
	}
	if cacheURL != "" && cacheURLHasCredential(cacheURL) {
		cache["url"] = cacheURL
		cfg.Server.Cache.URL = cacheURL
		needsWrite = true
	}
	if len(cache) > 0 {
		server["cache"] = cache
	}
	pages := nestedMap(server, "pages")
	contactPage := nestedMap(pages, "contact")
	captchaSecret := stringValue(contactPage["captcha_secret_key"])
	if captchaSecret == "" {
		captchaSecret = cfg.Server.Pages.Contact.CaptchaSecretKey
		if captchaSecret != "" {
			needsWrite = true
		}
	}
	if captchaSecret != "" {
		contactPage["captcha_secret_key"] = captchaSecret
		pages["contact"] = contactPage
		server["pages"] = pages
		cfg.Server.Pages.Contact.CaptchaSecretKey = captchaSecret
	}
	metrics := nestedMap(server, "metrics")
	auth := nestedMap(metrics, "auth")
	tokens := nestedMap(auth, "tokens")
	metricsTokens := &cfg.Server.Metrics.Auth.Tokens
	for _, item := range []struct {
		name   string
		target *string
	}{
		{name: "prometheus", target: &metricsTokens.Prometheus},
		{name: "grafana", target: &metricsTokens.Grafana},
		{name: "loki", target: &metricsTokens.Loki},
	} {
		token := stringValue(tokens[item.name])
		if token == "" {
			token = *item.target
		}
		if token == "" {
			generated, err := generateMetricsToken()
			if err != nil {
				return fmt.Errorf("generate %s metrics token: %w", item.name, err)
			}
			token = generated
			needsWrite = true
			cfg.GeneratedSecrets = append(cfg.GeneratedSecrets, "server.metrics.auth.tokens."+item.name)
		}
		if stringValue(tokens[item.name]) != token {
			needsWrite = true
		}
		tokens[item.name] = token
		*item.target = token
	}
	auth["tokens"] = tokens
	metrics["auth"] = auth
	server["metrics"] = metrics
	backup := nestedMap(server, "backup")
	backupPassword := stringValue(backup["encryption_password"])
	if backupPassword == "" {
		backupPassword = cfg.Server.Backup.EncryptionPassword
		if backupPassword != "" {
			needsWrite = true
		}
	}
	if backupPassword != "" {
		if stringValue(backup["encryption_password"]) != backupPassword {
			needsWrite = true
		}
		backup["encryption_password"] = backupPassword
		cfg.Server.Backup.EncryptionPassword = backupPassword
		server["backup"] = backup
	}
	cfg.Server.Backup.Encryption.Enabled = backupPassword != ""
	contactValues := nestedMap(server, "contact")
	for _, role := range []struct {
		name string
		cfg  *ContactWebhooksConfig
	}{
		{name: "admin", cfg: &cfg.Server.Contact.Admin.Webhooks},
		{name: "security", cfg: &cfg.Server.Contact.Security.Webhooks},
		{name: "abuse", cfg: &cfg.Server.Contact.Abuse.Webhooks},
		{name: "general", cfg: &cfg.Server.Contact.General.Webhooks},
	} {
		configuredURLs := role.cfg.URLs
		configuredSecrets := role.cfg.Secrets
		roleValues := nestedMap(contactValues, role.name)
		storedWebhooks := nestedMap(roleValues, "webhooks")
		urls := make(map[string]string)
		secrets := make(map[string]string)
		for name, configuredURL := range configuredURLs {
			webhookURL := stringValue(storedWebhooks[name])
			if webhookURL == "" {
				webhookURL = configuredURL
			}
			if webhookURL == "" {
				continue
			}
			urls[name] = webhookURL
			if stringValue(storedWebhooks[name]) != webhookURL {
				storedWebhooks[name] = webhookURL
				needsWrite = true
			}
			secretKey := name + "_secret"
			secret := stringValue(storedWebhooks[secretKey])
			if secret == "" {
				secret = configuredSecrets[name]
			}
			if secret != "" && !validWebhookSecret(secret) {
				log.Printf("config.invalid_secret path=server.contact.%s.webhooks.%s_secret", role.name, name)
				secret = ""
			}
			if secret == "" {
				value := make([]byte, 32)
				if _, err := rand.Read(value); err != nil {
					return fmt.Errorf("generate %s webhook secret: %w", name, err)
				}
				secret = base64.RawURLEncoding.EncodeToString(value)
				cfg.GeneratedSecrets = append(cfg.GeneratedSecrets, "server.contact."+role.name+".webhooks."+name+"_secret")
			}
			secrets[name] = secret
			if stringValue(storedWebhooks[secretKey]) != secret {
				storedWebhooks[secretKey] = secret
				needsWrite = true
			}
		}
		for name := range storedWebhooks {
			if !strings.HasSuffix(name, "_secret") {
				continue
			}
			transport := strings.TrimSuffix(name, "_secret")
			if urls[transport] == "" {
				delete(storedWebhooks, name)
				needsWrite = true
			}
		}
		for name, webhookURL := range storedWebhooks {
			if strings.HasSuffix(name, "_secret") || urls[name] != "" {
				continue
			}
			value := stringValue(webhookURL)
			if value != "" {
				urls[name] = value
				secretKey := name + "_secret"
				secret := stringValue(storedWebhooks[secretKey])
				if secret != "" && !validWebhookSecret(secret) {
					log.Printf("config.invalid_secret path=server.contact.%s.webhooks.%s_secret", role.name, name)
					secret = ""
				}
				if secret == "" {
					generated := make([]byte, 32)
					if _, err := rand.Read(generated); err != nil {
						return fmt.Errorf("generate %s webhook secret: %w", name, err)
					}
					secret = base64.RawURLEncoding.EncodeToString(generated)
					cfg.GeneratedSecrets = append(cfg.GeneratedSecrets, "server.contact."+role.name+".webhooks."+secretKey)
					storedWebhooks[secretKey] = secret
					needsWrite = true
				}
				secrets[name] = secret
			}
		}
		role.cfg.URLs = urls
		role.cfg.Secrets = secrets
		if len(storedWebhooks) == 0 {
			delete(roleValues, "webhooks")
		} else {
			roleValues["webhooks"] = storedWebhooks
			contactValues[role.name] = roleValues
		}
	}
	if len(contactValues) > 0 {
		server["contact"] = contactValues
	}
	security["encryption_key"] = secret
	security["encryption_key_version"] = version
	server["security"] = security
	values["server"] = server
	if needsWrite {
		if err := writeSecretsFile(path, values); err != nil {
			return err
		}
	} else {
		if err := os.Chmod(filepath.Dir(path), 0700); err != nil {
			return fmt.Errorf("secure secrets directory: %w", err)
		}
		if err := os.Chmod(path, 0600); err != nil {
			return fmt.Errorf("secure secrets file: %w", err)
		}
	}
	if err := removeSecretsFromMainConfig(configPath); err != nil {
		return err
	}
	if err := removeSecretsFromDropins(configurationDropinDirectory(filepath.Dir(configPath))); err != nil {
		return err
	}
	cfg.Server.Security.EncryptionKey = secret
	cfg.Server.Security.EncryptionKeyVersion = version
	return nil
}

func validWebhookSecret(value string) bool {
	decoded, err := base64.RawURLEncoding.DecodeString(value)
	return err == nil && len(decoded) == 32
}

func cacheURLHasCredential(value string) bool {
	parsed, err := url.Parse(value)
	if err != nil {
		return false
	}
	if parsed.User != nil {
		_, hasPassword := parsed.User.Password()
		if hasPassword {
			return true
		}
	}
	query := parsed.Query()
	return query.Get("password") != "" || query.Get("pwd") != "" || query.Get("token") != "" || query.Get("authToken") != ""
}

func generateMetricsToken() (string, error) {
	value := make([]byte, 32)
	if _, err := rand.Read(value); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(value), nil
}

func removeSecretsFromMainConfig(path string) error {
	return removeSecretsFromConfigFile(path)
}

func removeSecretsFromDropins(dir string) error {
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read drop-in directory for secret migration: %w", err)
	}
	for _, entry := range entries {
		if entry.IsDir() || strings.HasPrefix(entry.Name(), ".") || (filepath.Ext(entry.Name()) != ".yml" && filepath.Ext(entry.Name()) != ".yaml") {
			continue
		}
		if err := removeSecretsFromConfigFile(filepath.Join(dir, entry.Name())); err != nil {
			return err
		}
	}
	return nil
}

func removeSecretsFromConfigFile(path string) error {
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read main config for secret migration: %w", err)
	}
	values := make(map[string]interface{})
	if err := yaml.Unmarshal(data, &values); err != nil {
		return fmt.Errorf("parse main config for secret migration: %w", err)
	}
	server, _ := values["server"].(map[string]interface{})
	if server == nil {
		server = make(map[string]interface{})
	}
	security, ok := server["security"].(map[string]interface{})
	secretMoved := false
	if _, present := server["token"]; present {
		delete(server, "token")
		secretMoved = true
	}
	if ok {
		_, hasKey := security["encryption_key"]
		_, hasVersion := security["encryption_key_version"]
		secretMoved = secretMoved || hasKey || hasVersion
		delete(security, "encryption_key")
		delete(security, "encryption_key_version")
		if len(security) == 0 {
			delete(server, "security")
		}
	}
	if notifications, exists := server["notifications"].(map[string]interface{}); exists {
		if email, exists := notifications["email"].(map[string]interface{}); exists {
			if smtp, exists := email["smtp"].(map[string]interface{}); exists {
				if _, present := smtp["password"]; present {
					delete(smtp, "password")
					secretMoved = true
				}
				if len(smtp) == 0 {
					delete(email, "smtp")
				}
				if len(email) == 0 {
					delete(notifications, "email")
				}
				if len(notifications) == 0 {
					delete(server, "notifications")
				}
			}
		}
	}
	if cache, exists := server["cache"].(map[string]interface{}); exists {
		if _, present := cache["password"]; present {
			delete(cache, "password")
			secretMoved = true
		}
		if value, present := cache["url"]; present && cacheURLHasCredential(stringValue(value)) {
			delete(cache, "url")
			secretMoved = true
		}
		if len(cache) == 0 {
			delete(server, "cache")
		}
	}
	if pages, exists := server["pages"].(map[string]interface{}); exists {
		if contact, exists := pages["contact"].(map[string]interface{}); exists {
			if _, present := contact["captcha_secret_key"]; present {
				delete(contact, "captcha_secret_key")
				secretMoved = true
			}
			if len(contact) == 0 {
				delete(pages, "contact")
			}
			if len(pages) == 0 {
				delete(server, "pages")
			}
		}
	}
	if metrics, exists := server["metrics"].(map[string]interface{}); exists {
		if auth, exists := metrics["auth"].(map[string]interface{}); exists {
			if tokens, exists := auth["tokens"].(map[string]interface{}); exists {
				for _, key := range []string{"prometheus", "grafana", "loki"} {
					if _, present := tokens[key]; present {
						delete(tokens, key)
						secretMoved = true
					}
				}
				if len(tokens) == 0 {
					delete(auth, "tokens")
				}
			}
			if len(auth) == 0 {
				delete(metrics, "auth")
			}
		}
		if len(metrics) == 0 {
			delete(server, "metrics")
		}
	}
	if backup, exists := server["backup"].(map[string]interface{}); exists {
		if _, present := backup["encryption_password"]; present {
			delete(backup, "encryption_password")
			secretMoved = true
		}
		if len(backup) == 0 {
			delete(server, "backup")
		}
	}
	if ssl, exists := server["ssl"].(map[string]interface{}); exists {
		if letsencrypt, exists := ssl["letsencrypt"].(map[string]interface{}); exists {
			if _, present := letsencrypt["dns_credentials"]; present {
				delete(letsencrypt, "dns_credentials")
				secretMoved = true
			}
			if len(letsencrypt) == 0 {
				delete(ssl, "letsencrypt")
			}
			if len(ssl) == 0 {
				delete(server, "ssl")
			}
		}
	}
	if contact, exists := server["contact"].(map[string]interface{}); exists {
		for _, role := range []string{"admin", "security", "abuse", "general"} {
			if roleValues, exists := contact[role].(map[string]interface{}); exists {
				if _, present := roleValues["webhooks"]; present {
					delete(roleValues, "webhooks")
					secretMoved = true
				}
				if len(roleValues) == 0 {
					delete(contact, role)
				}
			}
		}
		if len(contact) == 0 {
			delete(server, "contact")
		}
	}
	if data, exists := values["data"].(map[string]interface{}); exists {
		if cve, exists := data["cve"].(map[string]interface{}); exists {
			if _, present := cve["api_key"]; present {
				delete(cve, "api_key")
				secretMoved = true
			}
			if len(cve) == 0 {
				delete(data, "cve")
			}
			if len(data) == 0 {
				delete(values, "data")
			}
		}
	}
	if !secretMoved {
		return nil
	}
	content, err := yaml.Marshal(values)
	if err != nil {
		return fmt.Errorf("encode migrated main config: %w", err)
	}
	if err := writePrivateAtomic(path, content); err != nil {
		return fmt.Errorf("write migrated main config: %w", err)
	}
	return nil
}

func nestedMap(parent map[string]interface{}, key string) map[string]interface{} {
	if child, ok := parent[key].(map[string]interface{}); ok {
		return child
	}
	child := make(map[string]interface{})
	parent[key] = child
	return child
}

func encryptConfigSecret(key []byte, plaintext string) (string, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	sealed := aead.Seal(nonce, nonce, []byte(plaintext), nil)
	return "enc:v1:" + base64.StdEncoding.EncodeToString(sealed), nil
}

func decryptConfigSecret(key []byte, encrypted string) (string, error) {
	if !strings.HasPrefix(encrypted, "enc:v1:") {
		return "", fmt.Errorf("unsupported encrypted secret version")
	}
	data, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(encrypted, "enc:v1:"))
	if err != nil {
		return "", err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	if len(data) < aead.NonceSize() {
		return "", fmt.Errorf("encrypted secret is truncated")
	}
	nonce, ciphertext := data[:aead.NonceSize()], data[aead.NonceSize():]
	plain, err := aead.Open(nil, nonce, ciphertext, nil)
	if err != nil {
		return "", err
	}
	return string(plain), nil
}

func stringValue(value interface{}) string {
	text, _ := value.(string)
	return text
}

func intValue(value interface{}) int {
	switch number := value.(type) {
	case int:
		return number
	case int64:
		return int(number)
	case uint64:
		return int(number)
	default:
		return 0
	}
}

func writeSecretsFile(path string, values map[string]interface{}) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return fmt.Errorf("create secrets directory: %w", err)
	}
	if err := os.Chmod(dir, 0700); err != nil {
		return fmt.Errorf("secure secrets directory: %w", err)
	}
	content, err := yaml.Marshal(values)
	if err != nil {
		return fmt.Errorf("encode secrets file: %w", err)
	}
	temporary, err := os.CreateTemp(dir, ".secrets.yml-*")
	if err != nil {
		return fmt.Errorf("create temporary secrets file: %w", err)
	}
	temporaryPath := temporary.Name()
	defer func() {
		if err := os.Remove(temporaryPath); err != nil && !os.IsNotExist(err) {
			log.Printf("temporary secrets file cleanup failed: %v", err)
		}
	}()
	if err := temporary.Chmod(0600); err != nil {
		_ = temporary.Close()
		return fmt.Errorf("secure temporary secrets file: %w", err)
	}
	if _, err := temporary.Write(content); err != nil {
		_ = temporary.Close()
		return fmt.Errorf("write secrets file: %w", err)
	}
	if err := temporary.Sync(); err != nil {
		_ = temporary.Close()
		return fmt.Errorf("sync secrets file: %w", err)
	}
	if err := temporary.Close(); err != nil {
		return fmt.Errorf("close secrets file: %w", err)
	}
	if err := os.Rename(temporaryPath, path); err != nil {
		return fmt.Errorf("install secrets file: %w", err)
	}
	if err := os.Chmod(path, 0600); err != nil {
		return fmt.Errorf("secure secrets file: %w", err)
	}
	if err := syncDirectory(dir); err != nil {
		return fmt.Errorf("sync secrets directory: %w", err)
	}
	return nil
}

func writePrivateAtomic(path string, content []byte) error {
	dir := filepath.Dir(path)
	temporary, err := os.CreateTemp(dir, ".config-migrate-*")
	if err != nil {
		return err
	}
	temporaryPath := temporary.Name()
	defer func() {
		if err := os.Remove(temporaryPath); err != nil && !os.IsNotExist(err) {
			log.Printf("temporary configuration file cleanup failed: %v", err)
		}
	}()
	if err := temporary.Chmod(0600); err != nil {
		_ = temporary.Close()
		return err
	}
	if _, err := temporary.Write(content); err != nil {
		_ = temporary.Close()
		return err
	}
	if err := temporary.Sync(); err != nil {
		_ = temporary.Close()
		return err
	}
	if err := temporary.Close(); err != nil {
		return err
	}
	if err := os.Rename(temporaryPath, path); err != nil {
		return err
	}
	if err := os.Chmod(path, 0600); err != nil {
		return err
	}
	return syncDirectory(dir)
}

func syncDirectory(path string) error {
	directory, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() {
		if err := directory.Close(); err != nil {
			log.Printf("configuration directory close failed: %v", err)
		}
	}()
	return directory.Sync()
}
