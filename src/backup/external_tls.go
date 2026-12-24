package backup

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"gopkg.in/yaml.v3"
)

type serverTLSPaths struct {
	Cache struct {
		CA   string `yaml:"tls_ca"`
		Cert string `yaml:"tls_cert"`
		Key  string `yaml:"tls_key"`
	} `yaml:"cache"`
	Log struct {
		Syslog struct {
			CA   string `yaml:"tls_ca_file"`
			Cert string `yaml:"tls_client_cert_file"`
			Key  string `yaml:"tls_client_key_file"`
		} `yaml:"syslog"`
	} `yaml:"log"`
	Server struct {
		Cache struct {
			CA   string `yaml:"tls_ca"`
			Cert string `yaml:"tls_cert"`
			Key  string `yaml:"tls_key"`
		} `yaml:"cache"`
		Log struct {
			Syslog struct {
				CA   string `yaml:"tls_ca_file"`
				Cert string `yaml:"tls_client_cert_file"`
				Key  string `yaml:"tls_client_key_file"`
			} `yaml:"syslog"`
		} `yaml:"log"`
		Logs struct {
			Syslog struct {
				CA   string `yaml:"tls_ca_file"`
				Cert string `yaml:"tls_client_cert_file"`
				Key  string `yaml:"tls_client_key_file"`
			} `yaml:"syslog"`
		} `yaml:"logs"`
		SSL struct {
			Cert string `yaml:"cert"`
			Key  string `yaml:"key"`
		} `yaml:"ssl"`
	} `yaml:"server"`
}

func referencedTLSFiles(configDir string) (map[string]string, error) {
	if configDir == "" {
		return nil, nil
	}
	contents, err := os.ReadFile(filepath.Join(configDir, "server.yml"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read referenced TLS paths from server.yml: %w", err)
	}
	var settings serverTLSPaths
	if err := yaml.Unmarshal(contents, &settings); err != nil {
		return nil, fmt.Errorf("parse referenced TLS paths from server.yml: %w", err)
	}
	sslRoot, err := filepath.Abs(filepath.Join(configDir, "ssl"))
	if err != nil {
		return nil, err
	}
	configured := []struct{ key, value string }{
		{"cache.tls_ca", settings.Cache.CA},
		{"cache.tls_cert", settings.Cache.Cert},
		{"cache.tls_key", settings.Cache.Key},
		{"log.syslog.tls_ca_file", settings.Log.Syslog.CA},
		{"log.syslog.tls_client_cert_file", settings.Log.Syslog.Cert},
		{"log.syslog.tls_client_key_file", settings.Log.Syslog.Key},
		{"cache.tls_ca", settings.Server.Cache.CA},
		{"cache.tls_cert", settings.Server.Cache.Cert},
		{"cache.tls_key", settings.Server.Cache.Key},
		{"log.syslog.tls_ca_file", settings.Server.Log.Syslog.CA},
		{"log.syslog.tls_client_cert_file", settings.Server.Log.Syslog.Cert},
		{"log.syslog.tls_client_key_file", settings.Server.Log.Syslog.Key},
		{"logs.syslog.tls_ca_file", settings.Server.Logs.Syslog.CA},
		{"logs.syslog.tls_client_cert_file", settings.Server.Logs.Syslog.Cert},
		{"logs.syslog.tls_client_key_file", settings.Server.Logs.Syslog.Key},
	}
	files := make(map[string]string)
	for _, item := range configured {
		if item.value == "" {
			continue
		}
		path := item.value
		if !filepath.IsAbs(path) {
			path = filepath.Join(sslRoot, path)
		}
		path, err = filepath.Abs(path)
		if err != nil {
			return nil, fmt.Errorf("resolve %s path: %w", item.key, err)
		}
		relative, err := filepath.Rel(sslRoot, path)
		if err != nil || relative == ".." || startsWithParent(relative) || filepath.IsAbs(relative) {
			return nil, fmt.Errorf("%s must resolve inside config ssl directory", item.key)
		}
		info, err := os.Lstat(path)
		if err != nil {
			return nil, fmt.Errorf("inspect %s file %q: %w", item.key, path, err)
		}
		if !info.Mode().IsRegular() {
			return nil, fmt.Errorf("%s path is not a regular file", item.key)
		}
		files[filepath.ToSlash(filepath.Join("config", "ssl", relative))] = path
	}
	return files, nil
}

func externalTLSFiles(configDir string) (map[string]string, error) {
	if configDir == "" {
		return nil, nil
	}
	serverConfig := filepath.Join(configDir, "server.yml")
	contents, err := os.ReadFile(serverConfig)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read TLS paths from server.yml: %w", err)
	}
	var settings serverTLSPaths
	if err := yaml.Unmarshal(contents, &settings); err != nil {
		return nil, fmt.Errorf("parse TLS paths from server.yml: %w", err)
	}
	sslRoot, err := filepath.Abs(filepath.Join(configDir, "ssl"))
	if err != nil {
		return nil, err
	}
	files := make(map[string]string)
	for _, item := range []struct{ field, value string }{{"cert", settings.Server.SSL.Cert}, {"key", settings.Server.SSL.Key}} {
		if item.value == "" {
			continue
		}
		path := item.value
		if !filepath.IsAbs(path) {
			path, err = filepath.Abs(path)
			if err != nil {
				return nil, fmt.Errorf("resolve external TLS %s path: %w", item.field, err)
			}
		}
		relative, relErr := filepath.Rel(sslRoot, path)
		if relErr != nil {
			return nil, relErr
		}
		if relative == "." || (relative != ".." && !filepath.IsAbs(relative) && !startsWithParent(relative)) {
			continue
		}
		info, err := os.Stat(path)
		if err != nil {
			return nil, fmt.Errorf("inspect external TLS %s file: %w", item.field, err)
		}
		if !info.Mode().IsRegular() {
			return nil, fmt.Errorf("external TLS %s path is not a regular file", item.field)
		}
		files[filepath.ToSlash(filepath.Join("config", "ssl-external", item.field))] = path
	}
	return files, nil
}

func startsWithParent(path string) bool {
	return path == ".." || len(path) > 3 && path[:3] == ".."+string(filepath.Separator)
}

func restoreExternalTLS(configStage, configDestination string) error {
	externalDir := filepath.Join(configStage, "ssl-external")
	certPath := filepath.Join(externalDir, "cert")
	keyPath := filepath.Join(externalDir, "key")
	certInfo, certErr := os.Lstat(certPath)
	keyInfo, keyErr := os.Lstat(keyPath)
	if errors.Is(certErr, os.ErrNotExist) {
		certErr = nil
	}
	if errors.Is(keyErr, os.ErrNotExist) {
		keyErr = nil
	}
	if certErr != nil {
		return certErr
	}
	if keyErr != nil {
		return keyErr
	}
	if certInfo == nil && keyInfo == nil {
		return nil
	}
	sslDir := filepath.Join(configStage, "ssl")
	if err := os.MkdirAll(sslDir, 0700); err != nil {
		return fmt.Errorf("create restored SSL directory: %w", err)
	}
	paths := map[string]string{}
	for _, item := range []struct {
		name string
		info os.FileInfo
	}{{"cert", certInfo}, {"key", keyInfo}} {
		if item.info == nil {
			continue
		}
		source := filepath.Join(externalDir, item.name)
		targetName := item.name + ".pem"
		target := filepath.Join(sslDir, targetName)
		mode := os.FileMode(0644)
		if item.name == "key" {
			mode = 0600
		}
		contents, err := os.ReadFile(source)
		if err != nil {
			return fmt.Errorf("read restored external TLS %s: %w", item.name, err)
		}
		if err := os.WriteFile(target, contents, mode); err != nil {
			return fmt.Errorf("write restored external TLS %s: %w", item.name, err)
		}
		absolute, err := filepath.Abs(filepath.Join(configDestination, "ssl", targetName))
		if err != nil {
			return err
		}
		paths[item.name] = absolute
	}
	serverConfig := filepath.Join(configStage, "server.yml")
	contents, err := os.ReadFile(serverConfig)
	if err != nil {
		return fmt.Errorf("read restored server.yml for TLS path rewrite: %w", err)
	}
	var root map[string]interface{}
	if err := yaml.Unmarshal(contents, &root); err != nil {
		return fmt.Errorf("parse restored server.yml for TLS path rewrite: %w", err)
	}
	server, ok := root["server"].(map[string]interface{})
	if !ok {
		return errors.New("restored server.yml has no server mapping for TLS path rewrite")
	}
	ssl, ok := server["ssl"].(map[string]interface{})
	if !ok {
		return errors.New("restored server.yml has no server.ssl mapping for TLS path rewrite")
	}
	if cert, ok := paths["cert"]; ok {
		ssl["cert"] = cert
	}
	if key, ok := paths["key"]; ok {
		ssl["key"] = key
	}
	rewritten, err := yaml.Marshal(root)
	if err != nil {
		return fmt.Errorf("encode restored server.yml TLS paths: %w", err)
	}
	if err := os.WriteFile(serverConfig, rewritten, 0600); err != nil {
		return fmt.Errorf("rewrite restored server.yml TLS paths: %w", err)
	}
	if err := os.RemoveAll(externalDir); err != nil {
		return fmt.Errorf("remove staged external TLS files: %w", err)
	}
	return nil
}
