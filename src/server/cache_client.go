package server

import (
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/apimgr/anime/src/config"
	"github.com/redis/go-redis/v9"
)

func newCacheClient(settings config.CacheConfig, configDir string) (*redis.Client, error) {
	if settings.Type != "redis" && settings.Type != "valkey" {
		return nil, nil
	}
	timeout, err := time.ParseDuration(settings.Timeout)
	if err != nil || timeout <= 0 {
		timeout = 5 * time.Second
	}
	var options *redis.Options
	if settings.URL != "" {
		address := settings.URL
		if strings.HasPrefix(address, "valkey://") {
			address = "redis://" + strings.TrimPrefix(address, "valkey://")
		} else if strings.HasPrefix(address, "valkeys://") {
			address = "rediss://" + strings.TrimPrefix(address, "valkeys://")
		}
		options, err = redis.ParseURL(address)
		if err != nil {
			return nil, fmt.Errorf("parse server.cache.url; use the URL form")
		}
	} else {
		options = &redis.Options{
			Addr:     net.JoinHostPort(settings.Host, fmt.Sprint(settings.Port)),
			Username: settings.Username,
			Password: settings.Password,
			DB:       settings.DB,
		}
	}
	options.PoolSize = settings.PoolSize
	options.MinIdleConns = settings.MinIdle
	options.DialTimeout = timeout
	options.ReadTimeout = timeout
	options.WriteTimeout = timeout
	if settings.TLS || options.TLSConfig != nil {
		tlsSettings := &tls.Config{MinVersion: tls.VersionTLS12, InsecureSkipVerify: settings.TLSSkipVerify}
		if settings.TLSCA != "" {
			caPath, pathErr := resolveCacheTLSPath(configDir, settings.TLSCA)
			if pathErr != nil {
				return nil, fmt.Errorf("invalid server.cache.tls_ca path")
			}
			certificate, readErr := os.ReadFile(caPath)
			if readErr != nil {
				return nil, fmt.Errorf("read server.cache.tls_ca certificate")
			}
			pool := x509.NewCertPool()
			if !pool.AppendCertsFromPEM(certificate) {
				return nil, fmt.Errorf("parse server.cache.tls_ca certificate")
			}
			tlsSettings.RootCAs = pool
			tlsSettings.InsecureSkipVerify = false
		}
		if settings.TLSCert != "" && settings.TLSKey != "" {
			certPath, certErr := resolveCacheTLSPath(configDir, settings.TLSCert)
			keyPath, keyErr := resolveCacheTLSPath(configDir, settings.TLSKey)
			if certErr != nil || keyErr != nil {
				return nil, fmt.Errorf("invalid server.cache TLS client certificate path")
			}
			pair, loadErr := tls.LoadX509KeyPair(certPath, keyPath)
			if loadErr != nil {
				return nil, fmt.Errorf("load server.cache TLS client certificate")
			}
			tlsSettings.Certificates = []tls.Certificate{pair}
		}
		options.TLSConfig = tlsSettings
	}
	return redis.NewClient(options), nil
}

func resolveCacheTLSPath(configDir, name string) (string, error) {
	name = strings.TrimSpace(name)
	if filepath.IsAbs(name) {
		return "", fmt.Errorf("absolute paths are not allowed")
	}
	cleaned := filepath.Clean(name)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("path escapes the SSL directory")
	}
	root, err := filepath.Abs(filepath.Join(configDir, "ssl"))
	if err != nil {
		return "", err
	}
	if resolvedRoot, resolveErr := filepath.EvalSymlinks(root); resolveErr == nil {
		root = resolvedRoot
	}
	path := filepath.Join(root, cleaned)
	relative, err := filepath.Rel(root, path)
	if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("path escapes the SSL directory")
	}
	if resolved, resolveErr := filepath.EvalSymlinks(path); resolveErr == nil {
		relative, err = filepath.Rel(root, resolved)
		if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
			return "", fmt.Errorf("path escapes the SSL directory")
		}
	}
	return path, nil
}
