package config

import (
	"bytes"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"gopkg.in/yaml.v3"
)

var lastGoodFileMu sync.Mutex
var lastGoodFiles = make(map[string]map[string]interface{})
var dropinWarningOnce sync.Map

// DropinDirectory selects the server.d directory and migrates the legacy yaml.d layout when possible.
func DropinDirectory(configDir string) string {
	return configurationDropinDirectory(configDir)
}

func configurationDropinDirectory(configDir string) string {
	current := filepath.Join(configDir, "server.d")
	legacy := filepath.Join(configDir, "yaml.d")
	if _, err := os.Lstat(current); err == nil {
		if _, legacyErr := os.Lstat(legacy); legacyErr == nil {
			warnDropinDirectoryOnce(legacy, "legacy configuration directory ignored because server.d exists: %s")
		}
		return current
	} else if !os.IsNotExist(err) {
		return current
	}
	if _, err := os.Lstat(legacy); err != nil {
		if !os.IsNotExist(err) {
			warnDropinDirectoryOnce(legacy, "legacy configuration directory could not be inspected; using it as server.d: %s")
			return legacy
		}
		return current
	}
	if err := os.Rename(legacy, current); err == nil {
		return current
	}
	warnDropinDirectoryOnce(legacy, "legacy configuration directory could not be renamed; reading it as server.d: %s")
	return legacy
}

func warnDropinDirectoryOnce(path, message string) {
	key := filepath.Clean(path) + message
	if _, loaded := dropinWarningOnce.LoadOrStore(key, struct{}{}); !loaded {
		log.Printf(message, path)
	}
}

func loadMergedValues(mainPath string) map[string]interface{} {
	merged := make(map[string]interface{})
	if err := secureConfigPath(mainPath); err != nil {
		log.Printf("configuration file permission warning: %s: %v", filepath.Base(mainPath), err)
	}
	if values, ok := readRetainedYAMLMap(mainPath); ok {
		mergeConfigMaps(merged, values)
	}

	dir := configurationDropinDirectory(filepath.Dir(mainPath))
	if info, statErr := os.Stat(dir); statErr == nil && info.IsDir() {
		if chmodErr := os.Chmod(dir, 0700); chmodErr != nil {
			log.Printf("configuration drop-in directory permission warning: %s: %v", filepath.Base(dir), chmodErr)
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil && !os.IsNotExist(err) {
		log.Printf("configuration drop-in directory unavailable: %s: %v", filepath.Base(dir), err)
	}
	if err == nil {
		seen := make(map[string]bool)
		sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
		for _, entry := range entries {
			name := entry.Name()
			if strings.HasPrefix(name, ".") || strings.HasSuffix(name, ".bak") || strings.HasSuffix(name, "~") || strings.HasSuffix(name, ".orig") {
				continue
			}
			ext := strings.ToLower(filepath.Ext(name))
			if ext != ".yml" && ext != ".yaml" {
				continue
			}
			path := filepath.Join(dir, name)
			info, statErr := os.Stat(path)
			if statErr != nil || !info.Mode().IsRegular() || !dropinPathAllowed(dir, path) {
				forgetConfigFile(path)
				continue
			}
			seen[filepath.Clean(path)] = true
			if chmodErr := secureConfigPath(path); chmodErr != nil {
				log.Printf("configuration drop-in ignored: %s: cannot secure permissions: %v", name, chmodErr)
				if values, ok := readCachedYAMLMap(path); ok {
					mergeConfigMaps(merged, values)
				}
				continue
			}
			values, ok := readRetainedYAMLMap(path)
			if !ok {
				continue
			}
			log.Printf("configuration drop-in loaded: %s", name)
			mergeConfigMaps(merged, values)
		}
		forgetRemovedDropins(dir, seen)
	} else if os.IsNotExist(err) {
		forgetRemovedDropins(dir, nil)
	}

	secretsPath := filepath.Join(filepath.Dir(mainPath), "secrets.yml")
	if err := secureConfigPath(secretsPath); err != nil {
		log.Printf("secrets file permission warning: %s: %v", filepath.Base(secretsPath), err)
	}
	if values, ok := readRetainedYAMLMap(secretsPath); ok {
		mergeConfigMaps(merged, values)
	}
	return merged
}

func readRetainedYAMLMap(path string) (map[string]interface{}, bool) {
	clean, err := filepath.Abs(path)
	if err != nil {
		clean = filepath.Clean(path)
	}
	clean = filepath.Clean(clean)
	values, readErr := readYAMLMap(clean)
	lastGoodFileMu.Lock()
	defer lastGoodFileMu.Unlock()
	if readErr == nil {
		lastGoodFiles[clean] = cloneConfigMap(values)
		return values, true
	}
	if os.IsNotExist(readErr) {
		delete(lastGoodFiles, clean)
		return nil, false
	}
	if previous, ok := lastGoodFiles[clean]; ok {
		log.Printf("configuration file keeps last good copy: %s: %v", filepath.Base(clean), readErr)
		return cloneConfigMap(previous), true
	}
	log.Printf("configuration file ignored: %s: %v", filepath.Base(clean), readErr)
	return nil, false
}

func readCachedYAMLMap(path string) (map[string]interface{}, bool) {
	clean, err := filepath.Abs(path)
	if err != nil {
		clean = filepath.Clean(path)
	}
	lastGoodFileMu.Lock()
	defer lastGoodFileMu.Unlock()
	previous, ok := lastGoodFiles[filepath.Clean(clean)]
	if !ok {
		return nil, false
	}
	return cloneConfigMap(previous), true
}

func forgetConfigFile(path string) {
	clean, err := filepath.Abs(path)
	if err != nil {
		clean = filepath.Clean(path)
	}
	lastGoodFileMu.Lock()
	delete(lastGoodFiles, filepath.Clean(clean))
	lastGoodFileMu.Unlock()
}

func forgetRemovedDropins(directory string, seen map[string]bool) {
	clean, err := filepath.Abs(directory)
	if err != nil {
		clean = filepath.Clean(directory)
	}
	clean = filepath.Clean(clean)
	lastGoodFileMu.Lock()
	defer lastGoodFileMu.Unlock()
	for file := range lastGoodFiles {
		if filepath.Dir(file) == clean && (seen == nil || !seen[file]) {
			delete(lastGoodFiles, file)
		}
	}
}

func cloneConfigMap(input map[string]interface{}) map[string]interface{} {
	output := make(map[string]interface{}, len(input))
	for key, value := range input {
		if nested, ok := value.(map[string]interface{}); ok {
			output[key] = cloneConfigMap(nested)
		} else if nested, ok := value.(map[interface{}]interface{}); ok {
			copy := make(map[string]interface{}, len(nested))
			for nestedKey, nestedValue := range nested {
				if text, ok := nestedKey.(string); ok {
					copy[text] = nestedValue
				}
			}
			output[key] = cloneConfigMap(copy)
		} else if items, ok := value.([]interface{}); ok {
			copy := make([]interface{}, len(items))
			for index, item := range items {
				if nested, ok := item.(map[string]interface{}); ok {
					copy[index] = cloneConfigMap(nested)
				} else {
					copy[index] = item
				}
			}
			output[key] = copy
		} else {
			output[key] = value
		}
	}
	return output
}

// EarlyServerSettings reads only the pre-privilege-drop settings and does
// not read secrets.yml, change permissions, validate, or rewrite configuration.
func EarlyServerSettings(mainPath string) (port, address string, daemonize, pidfile bool, err error) {
	merged := make(map[string]interface{})
	if values, readErr := readYAMLMap(mainPath); readErr == nil {
		mergeConfigMaps(merged, values)
	} else if !os.IsNotExist(readErr) {
		err = fmt.Errorf("read early server settings: %w", readErr)
	}
	dir := configurationDropinDirectory(filepath.Dir(mainPath))
	entries, readErr := os.ReadDir(dir)
	if readErr != nil && !os.IsNotExist(readErr) && err == nil {
		err = fmt.Errorf("read early configuration drop-ins: %w", readErr)
	}
	if readErr == nil {
		sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
		for _, entry := range entries {
			name := entry.Name()
			ext := strings.ToLower(filepath.Ext(name))
			if strings.HasPrefix(name, ".") || strings.HasSuffix(name, ".bak") || strings.HasSuffix(name, "~") || strings.HasSuffix(name, ".orig") || (ext != ".yml" && ext != ".yaml") {
				continue
			}
			path := filepath.Join(dir, name)
			info, statErr := os.Stat(path)
			if statErr != nil || !info.Mode().IsRegular() || !dropinPathAllowed(dir, path) {
				continue
			}
			values, fileErr := readYAMLMap(path)
			if fileErr != nil {
				continue
			}
			mergeConfigMaps(merged, values)
		}
	}
	serverValues, _ := merged["server"].(map[string]interface{})
	if serverValues == nil {
		return "", "", false, true, err
	}
	port = earlyString(serverValues["port"])
	address = earlyString(serverValues["address"])
	daemonize = earlyBoolean(serverValues["daemonize"], false)
	pidfile = earlyBoolean(serverValues["pidfile"], true)
	return port, address, daemonize, pidfile, err
}

func earlyBoolean(value interface{}, fallback bool) bool {
	switch typed := value.(type) {
	case bool:
		return typed
	case string:
		parsed, err := ParseBool(typed, fallback)
		if err == nil {
			return parsed
		}
	}
	return fallback
}

func earlyString(value interface{}) string {
	switch typed := value.(type) {
	case string:
		return strings.TrimSpace(typed)
	case int:
		return fmt.Sprint(typed)
	case int64:
		return fmt.Sprint(typed)
	case uint64:
		return fmt.Sprint(typed)
	case float64:
		return fmt.Sprint(int(typed))
	default:
		return ""
	}
}

func readYAMLMap(path string) (map[string]interface{}, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var values map[string]interface{}
	if err := yaml.Unmarshal(data, &values); err != nil {
		return nil, fmt.Errorf("parse YAML: %w", err)
	}
	if values == nil {
		values = make(map[string]interface{})
	}
	return values, nil
}

func dropinPathAllowed(dir, path string) bool {
	resolvedDir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return false
	}
	resolvedPath, err := filepath.EvalSymlinks(path)
	if err != nil {
		return false
	}
	relative, err := filepath.Rel(resolvedDir, resolvedPath)
	return err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator))
}

func mergeConfigMaps(target, source map[string]interface{}) {
	for key, incoming := range source {
		if incoming == nil {
			continue
		}
		incomingMap, isMap := incoming.(map[string]interface{})
		if !isMap {
			if genericMap, ok := incoming.(map[interface{}]interface{}); ok {
				incomingMap = make(map[string]interface{}, len(genericMap))
				for nestedKey, nestedValue := range genericMap {
					if textKey, ok := nestedKey.(string); ok {
						incomingMap[textKey] = nestedValue
					}
				}
				isMap = true
			}
		}
		if isMap {
			current, ok := target[key].(map[string]interface{})
			if !ok {
				current = make(map[string]interface{})
				target[key] = current
			}
			mergeConfigMaps(current, incomingMap)
			continue
		}
		target[key] = incoming
	}
}

func unmarshalMergedConfig(values map[string]interface{}, cfg *Config) error {
	server, _ := values["server"].(map[string]interface{})
	if server != nil {
		if _, exists := server["logging"]; !exists {
			if logs, ok := server["logs"]; ok {
				server["logging"] = logs
			}
		}
		if _, exists := server["schedule"]; !exists {
			if scheduler, ok := server["scheduler"]; ok {
				server["schedule"] = scheduler
			}
		}
		if cors, ok := server["cors"]; ok {
			security, _ := values["web-security"].(map[string]interface{})
			if security == nil {
				security = make(map[string]interface{})
				values["web-security"] = security
			}
			security["cors"] = cors
		}
	}
	web, _ := values["web"].(map[string]interface{})
	if web != nil {
		if llms, ok := web["llms"]; ok {
			values["web-llms"] = llms
		}
		if ui, ok := web["ui"]; ok {
			values["web-ui"] = ui
		}
		if robots, ok := web["robots"]; ok {
			values["web-robots"] = robots
		}
		if security, ok := web["security"].(map[string]interface{}); ok {
			values["web-security"] = security
		}
	}
	data, err := yaml.Marshal(values)
	if err != nil {
		return fmt.Errorf("encode merged configuration: %w", err)
	}
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	if err := decoder.Decode(cfg); err != nil {
		return fmt.Errorf("decode merged configuration: %w", err)
	}
	return nil
}

func secureConfigPath(path string) error {
	if _, err := os.Stat(path); os.IsNotExist(err) {
		return nil
	}
	if err := os.Chmod(path, 0600); err != nil {
		return err
	}
	return nil
}
