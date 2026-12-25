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

func inspectLegacyDNSProviders(paths []string) (bool, bool, string) {
	canonicalExists := false
	var values []string
	for _, path := range paths {
		root, err := readYAMLMap(path)
		if err != nil {
			continue
		}
		ssl := nestedConfigMap(root, "ssl")
		if ssl == nil {
			ssl = nestedConfigMap(root, "server", "ssl")
		}
		if letsencrypt := nestedConfigMap(ssl, "letsencrypt"); letsencrypt != nil {
			if _, exists := letsencrypt["dns_provider"]; exists {
				canonicalExists = true
			}
		}
		if dns01 := nestedConfigMap(ssl, "dns01"); dns01 != nil {
			if value, exists := dns01["provider"]; exists {
				values = append(values, fmt.Sprint(value))
			}
		}
		if letsencrypt := nestedConfigMap(ssl, "letsencrypt"); letsencrypt != nil {
			if value, exists := letsencrypt["provider"]; exists {
				values = append(values, fmt.Sprint(value))
			}
		}
	}
	if canonicalExists || len(values) == 0 {
		return false, canonicalExists, ""
	}
	for _, value := range values[1:] {
		if value != values[0] {
			return true, false, ""
		}
	}
	return false, false, values[0]
}

func nestedConfigMap(root map[string]interface{}, keys ...string) map[string]interface{} {
	current := root
	for _, key := range keys {
		next, ok := current[key].(map[string]interface{})
		if !ok {
			return nil
		}
		current = next
	}
	return current
}

func normalizeLegacyDNSProviderValues(root map[string]interface{}, conflict, canonicalExists bool, value string) {
	if conflict {
		return
	}
	ssl := nestedConfigMap(root, "ssl")
	if ssl == nil {
		ssl = nestedConfigMap(root, "server", "ssl")
	}
	if ssl == nil {
		return
	}
	letsencrypt := nestedConfigMap(ssl, "letsencrypt")
	if letsencrypt == nil {
		letsencrypt = make(map[string]interface{})
		ssl["letsencrypt"] = letsencrypt
	}
	if !canonicalExists {
		if _, exists := letsencrypt["dns_provider"]; !exists {
			letsencrypt["dns_provider"] = value
		}
	}
	dns01 := nestedConfigMap(ssl, "dns01")
	if dns01 != nil {
		delete(dns01, "provider")
		if len(dns01) == 0 {
			delete(ssl, "dns01")
		}
	}
	delete(letsencrypt, "provider")
}

func migrateLegacyDNSProviderFile(path string, canonicalExists bool, value string) error {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var document yaml.Node
	if err := yaml.Unmarshal(data, &document); err != nil || len(document.Content) == 0 {
		return nil
	}
	root := document.Content[0]
	server := mappingValue(root, "server")
	ssl := mappingValue(root, "ssl")
	if ssl == nil {
		ssl = mappingValue(server, "ssl")
	}
	if ssl == nil {
		return nil
	}
	dns01 := mappingValue(ssl, "dns01")
	letsencrypt := mappingValue(ssl, "letsencrypt")
	legacyDNS01 := mappingValue(dns01, "provider")
	legacyLetsEncrypt := mappingValue(letsencrypt, "provider")
	if legacyDNS01 == nil && legacyLetsEncrypt == nil {
		return nil
	}
	if !canonicalExists && letsencrypt == nil {
		letsencrypt = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		appendYAMLMapping(ssl, "letsencrypt", letsencrypt)
	}
	if !canonicalExists && mappingValue(letsencrypt, "dns_provider") == nil {
		appendYAMLMapping(letsencrypt, "dns_provider", &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: value})
	}
	removeYAMLMapping(dns01, "provider")
	removeYAMLMapping(letsencrypt, "provider")
	if dns01 != nil && len(dns01.Content) == 0 {
		removeYAMLMapping(ssl, "dns01")
	}
	if err := writeConfigBackup(path, data); err != nil {
		return err
	}
	updated, err := marshalConfigDocument(&document)
	if err != nil {
		return err
	}
	return replaceConfigFile(path, updated, info.Mode().Perm())
}

func appendYAMLMapping(parent *yaml.Node, key string, value *yaml.Node) {
	if parent == nil || parent.Kind != yaml.MappingNode {
		return
	}
	parent.Content = append(parent.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key}, value)
}

func marshalConfigDocument(document *yaml.Node) ([]byte, error) {
	var output bytes.Buffer
	encoder := yaml.NewEncoder(&output)
	encoder.SetIndent(2)
	if err := encoder.Encode(document); err != nil {
		_ = encoder.Close()
		return nil, err
	}
	if err := encoder.Close(); err != nil {
		return nil, err
	}
	return output.Bytes(), nil
}

func removeYAMLMapping(parent *yaml.Node, key string) {
	if parent == nil || parent.Kind != yaml.MappingNode {
		return
	}
	for index := 0; index+1 < len(parent.Content); index += 2 {
		if parent.Content[index].Value == key {
			parent.Content = append(parent.Content[:index], parent.Content[index+2:]...)
			return
		}
	}
}

func loadMergedValues(mainPath string) (map[string]interface{}, bool, []string) {
	merged := make(map[string]interface{})
	var degradedReasons []string
	dir := configurationDropinDirectory(filepath.Dir(mainPath))
	legacyPaths := []string{mainPath}
	if entries, readErr := os.ReadDir(dir); readErr == nil {
		for _, entry := range entries {
			ext := strings.ToLower(filepath.Ext(entry.Name()))
			if !entry.IsDir() && (ext == ".yml" || ext == ".yaml") && !strings.HasPrefix(entry.Name(), ".") {
				legacyPaths = append(legacyPaths, filepath.Join(dir, entry.Name()))
			}
		}
	}
	legacyPaths = append(legacyPaths, filepath.Join(filepath.Dir(mainPath), "secrets.yml"))
	legacyDNSConflict, canonicalDNSExists, legacyDNSValue := inspectLegacyDNSProviders(legacyPaths)
	if legacyDNSConflict {
		degradedReasons = append(degradedReasons, "config_conflict")
		log.Printf("configuration conflict: server.ssl.dns01.provider and server.ssl.letsencrypt.provider differ without server.ssl.letsencrypt.dns_provider")
		for _, path := range legacyPaths {
			if err := backupLegacyDNSProviderFile(path); err != nil && !os.IsNotExist(err) {
				log.Printf("legacy DNS provider backup failed for %s: %v", filepath.Base(path), err)
			}
		}
	} else {
		for _, path := range legacyPaths {
			if err := migrateLegacyDNSProviderFile(path, canonicalDNSExists, legacyDNSValue); err != nil && !os.IsNotExist(err) {
				log.Printf("legacy DNS provider migration deferred for %s: %v", filepath.Base(path), err)
			}
		}
	}
	if !legacyDNSConflict {
		for _, path := range legacyPaths {
			if err := migrateLegacyOverlaySections(path); err != nil && !os.IsNotExist(err) {
				log.Printf("configuration section migration deferred: %s: %v", filepath.Base(path), err)
			}
		}
	}
	legacyGeoIPEnabled := removeLegacyGeoIPEnabledFile(mainPath)
	if err := secureConfigPath(mainPath); err != nil {
		log.Printf("configuration file permission warning: %s: %v", filepath.Base(mainPath), err)
	}
	if values, ok := readRetainedYAMLMap(mainPath); ok {
		normalizeLegacyOverlayValues(values)
		normalizeLegacyDNSProviderValues(values, legacyDNSConflict, canonicalDNSExists, legacyDNSValue)
		mergeConfigMaps(merged, values)
	}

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
			if removeLegacyGeoIPEnabledFile(path) {
				legacyGeoIPEnabled = true
			}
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
			normalizeLegacyOverlayValues(values)
			normalizeLegacyDNSProviderValues(values, legacyDNSConflict, canonicalDNSExists, legacyDNSValue)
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
		normalizeLegacyOverlayValues(values)
		normalizeLegacyDNSProviderValues(values, legacyDNSConflict, canonicalDNSExists, legacyDNSValue)
		mergeConfigMaps(merged, values)
	}
	if _, err := readYAMLMap(secretsPath); err != nil && !os.IsNotExist(err) {
		degradedReasons = append(degradedReasons, "secrets_unreadable")
	}
	return merged, legacyGeoIPEnabled, degradedReasons
}

func backupLegacyDNSProviderFile(path string) error {
	root, err := readYAMLMap(path)
	if err != nil {
		return err
	}
	ssl := nestedConfigMap(root, "ssl")
	if ssl == nil {
		ssl = nestedConfigMap(root, "server", "ssl")
	}
	dns01 := nestedConfigMap(ssl, "dns01")
	letsencrypt := nestedConfigMap(ssl, "letsencrypt")
	if (dns01 == nil || dns01["provider"] == nil) && (letsencrypt == nil || letsencrypt["provider"] == nil) {
		return nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return writeConfigBackup(path, data)
}

func writeConfigBackup(path string, data []byte) error {
	backup := path + ".bak"
	if err := os.WriteFile(backup, data, 0600); err != nil {
		return err
	}
	return os.Chmod(backup, 0600)
}

func removeLegacyGeoIPEnabledFile(path string) bool {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	var document yaml.Node
	if yaml.Unmarshal(data, &document) != nil || len(document.Content) == 0 {
		return false
	}
	geoip := mappingValue(document.Content[0], "geoip")
	if geoip == nil {
		geoip = mappingValue(mappingValue(document.Content[0], "server"), "geoip")
	}
	if geoip == nil || geoip.Kind != yaml.MappingNode {
		return false
	}
	for index := 0; index+1 < len(geoip.Content); index += 2 {
		if geoip.Content[index].Value != "enabled" {
			continue
		}
		geoip.Content = append(geoip.Content[:index], geoip.Content[index+2:]...)
		updated, err := marshalConfigDocument(&document)
		if err != nil {
			return false
		}
		return replaceConfigFile(path, updated, info.Mode().Perm()) == nil
	}
	return false
}

func mappingValue(node *yaml.Node, key string) *yaml.Node {
	if node == nil || node.Kind != yaml.MappingNode {
		return nil
	}
	for index := 0; index+1 < len(node.Content); index += 2 {
		if node.Content[index].Value == key {
			return node.Content[index+1]
		}
	}
	return nil
}

func replaceConfigFile(path string, data []byte, mode os.FileMode) error {
	temporary, err := os.CreateTemp(filepath.Dir(path), ".config-migration-")
	if err != nil {
		return err
	}
	temporaryPath := temporary.Name()
	defer func() { _ = os.Remove(temporaryPath) }()
	if err := temporary.Chmod(mode); err != nil {
		_ = temporary.Close()
		return err
	}
	if _, err := temporary.Write(data); err != nil {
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
	return os.Rename(temporaryPath, path)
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
	pidValue, hasPID := serverValues["pid"]
	if !hasPID {
		pidValue = serverValues["pidfile"]
	}
	pidfile = earlyBoolean(pidValue, true)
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
	normalizeLegacyOverlayValues(values)
	normalizeCanonicalSectionsForServer(values)
	normalizeCanonicalContact(values)
	server, _ := values["server"].(map[string]interface{})
	if server != nil {
		if _, exists := server["logging"]; !exists {
			if logs, ok := server["logs"]; ok {
				server["logging"] = logs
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
			mergedUI := configMapCopy(values["web-ui"])
			if canonicalUI, ok := ui.(map[string]interface{}); ok {
				mergeConfigMaps(mergedUI, canonicalUI)
			}
			values["web-ui"] = mergedUI
		}
		if announcements, ok := web["announcements"]; ok {
			values["web-ui"] = mergeAnnouncementConfig(values["web-ui"], announcements)
		}
		if robots, ok := web["robots"]; ok {
			values["web-robots"] = robots
		}
		if security, ok := web["security"].(map[string]interface{}); ok {
			values["web-security"] = security
		}
	}
	normalizeNotifyConfig(values)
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

func normalizeCanonicalContact(values map[string]interface{}) {
	server, _ := values["server"].(map[string]interface{})
	contact, _ := server["contact"].(map[string]interface{})
	for _, roleName := range []string{"admin", "security", "abuse", "general"} {
		role, _ := contact[roleName].(map[string]interface{})
		if role == nil {
			continue
		}
		webhooks := configMapCopy(role["webhooks"])
		for key, value := range role {
			if !strings.HasPrefix(key, "webhooks_") {
				continue
			}
			webhooks[strings.TrimPrefix(key, "webhooks_")] = value
			delete(role, key)
		}
		if len(webhooks) > 0 {
			role["webhooks"] = webhooks
		}
	}
}

func normalizeCanonicalSectionsForServer(values map[string]interface{}) {
	server := configMapCopy(values["server"])
	for _, mapping := range legacyServerSections {
		if mapping.legacy == "tor" || mapping.legacy == "i2p" || mapping.legacy == "logging" || mapping.legacy == "logs" || mapping.legacy == "notifications" {
			continue
		}
		canonical, exists := values[mapping.canonical]
		if !exists {
			continue
		}
		legacyValue, exists := server[mapping.legacy]
		if !exists {
			server[mapping.legacy] = canonical
		} else {
			merged := configMapCopy(legacyValue)
			if canonicalMap, ok := canonical.(map[string]interface{}); ok {
				mergeConfigMaps(merged, canonicalMap)
			} else {
				server[mapping.legacy] = canonical
				delete(values, mapping.canonical)
				continue
			}
			server[mapping.legacy] = merged
		}
		delete(values, mapping.canonical)
	}
	normalizeCanonicalLogSection(values, server)
	values["server"] = server
}

func normalizeCanonicalLogSection(values, server map[string]interface{}) {
	logConfig, ok := values["log"].(map[string]interface{})
	if !ok {
		return
	}
	logging := configMapCopy(server["logging"])
	logs := configMapCopy(server["logs"])
	if level, exists := logConfig["level"]; exists {
		logging["level"] = level
		logs["level"] = level
	}
	if compress, exists := logConfig["compress"]; exists {
		defaults := configMapCopy(logs["defaults"])
		defaults["compress"] = compress
		logs["defaults"] = defaults
	}
	for key, value := range logConfig {
		if key == "level" || key == "compress" {
			continue
		}
		policy, ok := value.(map[string]interface{})
		if !ok {
			continue
		}
		if key == "access" {
			if logType, exists := policy["type"]; exists {
				logging["access_format"] = logType
			}
		}
		logs[key] = value
	}
	if len(logging) > 0 {
		server["logging"] = logging
	}
	if len(logs) > 0 {
		server["logs"] = logs
	}
	delete(values, "log")
}

type legacySectionMapping struct {
	legacy    string
	canonical string
}

var legacyServerSections = []legacySectionMapping{
	{legacy: "tor", canonical: "tor"},
	{legacy: "i2p", canonical: "i2p"},
	{legacy: "update", canonical: "update"},
	{legacy: "scheduler", canonical: "scheduler"},
	{legacy: "maintenance", canonical: "maintenance"},
	{legacy: "geoip", canonical: "geoip"},
	{legacy: "metrics", canonical: "metrics"},
	{legacy: "backup", canonical: "backup"},
	{legacy: "restore", canonical: "restore"},
	{legacy: "compliance", canonical: "compliance"},
	{legacy: "logging", canonical: "log"},
	{legacy: "logs", canonical: "log"},
	{legacy: "ssl", canonical: "ssl"},
	{legacy: "database", canonical: "db"},
	{legacy: "cache", canonical: "cache"},
	{legacy: "notifications", canonical: "notify"},
	{legacy: "security", canonical: "security"},
	{legacy: "privacy", canonical: "privacy"},
	{legacy: "contact", canonical: "contact"},
	{legacy: "pages", canonical: "page"},
	{legacy: "i18n", canonical: "i18n"},
	{legacy: "branding", canonical: "branding"},
	{legacy: "seo", canonical: "seo"},
	{legacy: "tokens", canonical: "token"},
	{legacy: "rate_limit", canonical: "limit"},
	{legacy: "trusted_proxies", canonical: "proxy"},
	{legacy: "healthz", canonical: "healthz"},
}

func normalizeLegacyOverlayValues(values map[string]interface{}) {
	normalizeLegacyDatabaseValues(values)
	server, _ := values["server"].(map[string]interface{})
	if server == nil {
		normalizeLegacyNotifyValues(values)
		return
	}
	if legacyPID, exists := server["pidfile"]; exists {
		if _, canonicalExists := server["pid"]; !canonicalExists {
			server["pid"] = legacyPID
		}
		delete(server, "pidfile")
	}
	legacyEmail := configMapCopy(server["email"])
	legacyNotifications := configMapCopy(server["notifications"])
	legacyNotifyEmail := configMapCopy(legacyNotifications["email"])
	if len(legacyEmail) > 0 {
		legacyNotifyEmail = mergeLegacyNotifyEmail(legacyNotifyEmail, legacyEmail)
	}
	if len(legacyNotifyEmail) > 0 {
		legacyNotifications["email"] = legacyNotifyEmail
		server["notifications"] = legacyNotifications
	}
	for _, mapping := range legacyServerSections {
		legacy, exists := server[mapping.legacy]
		if !exists {
			continue
		}
		canonical, canonicalExists := values[mapping.canonical]
		legacyMap, legacyIsMap := legacy.(map[string]interface{})
		canonicalMap, canonicalIsMap := canonical.(map[string]interface{})
		if !canonicalExists {
			values[mapping.canonical] = legacy
		} else if legacyIsMap && canonicalIsMap {
			merged := configMapCopy(legacyMap)
			mergeConfigMaps(merged, canonicalMap)
			values[mapping.canonical] = merged
		}
		delete(server, mapping.legacy)
	}
	normalizeLegacyDatabaseValues(values)
	normalizeLegacyLogRotationCompression(values)
	if scheduler, ok := values["scheduler"].(map[string]interface{}); ok {
		delete(scheduler, "enabled")
	}
	normalizeLegacyNotifyValues(values)
}

func normalizeLegacyLogRotationCompression(values map[string]interface{}) {
	scheduler, _ := values["scheduler"].(map[string]interface{})
	task, _ := scheduler["log_rotation"].(map[string]interface{})
	compress, exists := task["compress"]
	if !exists {
		return
	}
	logConfig := configMapCopy(values["log"])
	audit := configMapCopy(logConfig["audit"])
	if _, canonicalExists := logConfig["compress"]; !canonicalExists {
		if _, auditOverride := audit["compress"]; !auditOverride {
			logConfig["compress"] = compress
		}
	}
	values["log"] = logConfig
	delete(task, "compress")
	if len(task) == 0 {
		delete(scheduler, "log_rotation")
	}
}

func normalizeLegacyDatabaseValues(values map[string]interface{}) {
	database, ok := values["db"].(map[string]interface{})
	if !ok {
		return
	}
	if oldType, exists := database["type"]; exists {
		if _, canonicalExists := database["driver"]; !canonicalExists {
			database["driver"] = oldType
		}
		delete(database, "type")
	}
	if primary, exists := database["primary"].(map[string]interface{}); exists {
		for key, value := range primary {
			if _, canonicalExists := database[key]; !canonicalExists {
				database[key] = value
			}
		}
		delete(database, "primary")
	}
}

func normalizeLegacyNotifyValues(values map[string]interface{}) {
	notify, ok := values["notify"].(map[string]interface{})
	if !ok {
		return
	}
	email, ok := notify["email"].(map[string]interface{})
	if !ok {
		return
	}
	notify["email"] = mergeLegacyNotifyEmail(email, email)
}

func mergeLegacyNotifyEmail(target, source map[string]interface{}) map[string]interface{} {
	target = configMapCopy(target)
	smtp := configMapCopy(source["smtp"])
	for old, canonical := range map[string]string{
		"host": "smtp_host", "port": "smtp_port", "username": "smtp_username", "password": "smtp_password", "tls": "smtp_tls",
	} {
		if value, exists := smtp[old]; exists {
			if _, canonicalExists := target[canonical]; !canonicalExists {
				target[canonical] = value
			}
		}
	}
	if value, exists := source["from_name"]; exists {
		if _, canonicalExists := target["from_name"]; !canonicalExists {
			target["from_name"] = value
		}
	}
	if value, exists := source["from_email"]; exists {
		if _, canonicalExists := target["from_email"]; !canonicalExists {
			target["from_email"] = value
		}
	}
	return target
}

func migrateLegacyOverlaySections(path string) error {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var document yaml.Node
	if err := yaml.Unmarshal(data, &document); err != nil || len(document.Content) == 0 {
		return nil
	}
	root := document.Content[0]
	server := mappingValue(root, "server")
	changed := canonicalizeLegacyDatabase(root)
	if server != nil {
		changed = canonicalizeLegacyServerSections(root) || changed
	}
	if !changed {
		return nil
	}
	if err := writeConfigBackup(path, data); err != nil {
		return err
	}
	updated, err := marshalConfigDocument(&document)
	if err != nil {
		return err
	}
	return replaceConfigFile(path, updated, info.Mode().Perm())
}

func canonicalizeLegacyServerSections(root *yaml.Node) bool {
	server := mappingValue(root, "server")
	if server == nil {
		return false
	}
	changed := false
	changed = canonicalizeLegacyDatabase(root) || changed
	changed = canonicalizeLegacyNotify(root, server) || changed
	if legacyPID := mappingValue(server, "pidfile"); legacyPID != nil {
		if mappingValue(server, "pid") == nil {
			removeYAMLMapping(server, "pidfile")
			appendYAMLMapping(server, "pid", legacyPID)
		} else {
			removeYAMLMapping(server, "pidfile")
		}
		changed = true
	}
	changed = canonicalizeLegacyLogging(server, root) || changed
	changed = canonicalizeLegacySchedules(server, root) || changed
	for _, mapping := range legacyServerSections {
		legacy := mappingValue(server, mapping.legacy)
		if legacy == nil {
			continue
		}
		canonical := mappingValue(root, mapping.canonical)
		if canonical == nil {
			removeYAMLMapping(server, mapping.legacy)
			appendYAMLMapping(root, mapping.canonical, legacy)
		} else if legacy.Kind == yaml.MappingNode && canonical.Kind == yaml.MappingNode {
			mergeYAMLMappingMissing(canonical, legacy)
			removeYAMLMapping(server, mapping.legacy)
		} else {
			removeYAMLMapping(server, mapping.legacy)
		}
		changed = true
	}
	changed = canonicalizeLegacyDatabase(root) || changed
	changed = canonicalizeLegacyLogRotationCompression(root) || changed
	changed = canonicalizeLegacyNotify(root, server) || changed
	changed = canonicalizeLegacyContact(root) || changed
	if scheduler := mappingValue(root, "scheduler"); scheduler != nil && mappingValue(scheduler, "enabled") != nil {
		removeYAMLMapping(scheduler, "enabled")
		changed = true
	}
	return changed
}

func canonicalizeLegacyContact(root *yaml.Node) bool {
	contact := mappingValue(root, "contact")
	if contact == nil || contact.Kind != yaml.MappingNode {
		return false
	}
	changed := false
	for _, roleName := range []string{"admin", "security", "abuse", "general"} {
		role := mappingValue(contact, roleName)
		if role == nil || role.Kind != yaml.MappingNode {
			continue
		}
		webhooks := mappingValue(role, "webhooks")
		if webhooks == nil || webhooks.Kind != yaml.MappingNode {
			continue
		}
		for index := 0; index+1 < len(webhooks.Content); index += 2 {
			name := webhooks.Content[index].Value
			value := webhooks.Content[index+1]
			canonicalName := "webhooks_" + name
			if mappingValue(role, canonicalName) == nil {
				appendYAMLMapping(role, canonicalName, value)
			}
		}
		removeYAMLMapping(role, "webhooks")
		changed = true
	}
	return changed
}

func canonicalizeLegacyLogRotationCompression(root *yaml.Node) bool {
	scheduler := mappingValue(root, "scheduler")
	task := mappingValue(scheduler, "log_rotation")
	compress := mappingValue(task, "compress")
	if compress == nil {
		return false
	}
	logConfig := mappingValue(root, "log")
	if logConfig == nil {
		logConfig = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		appendYAMLMapping(root, "log", logConfig)
	}
	audit := mappingValue(logConfig, "audit")
	if mappingValue(logConfig, "compress") == nil && mappingValue(audit, "compress") == nil {
		appendYAMLMapping(logConfig, "compress", compress)
	}
	removeYAMLMapping(task, "compress")
	if task != nil && len(task.Content) == 0 {
		removeYAMLMapping(scheduler, "log_rotation")
	}
	return true
}

func canonicalizeLegacyDatabase(root *yaml.Node) bool {
	database := mappingValue(root, "db")
	if database == nil || database.Kind != yaml.MappingNode {
		return false
	}
	changed := false
	if oldType := mappingValue(database, "type"); oldType != nil {
		if mappingValue(database, "driver") == nil {
			appendYAMLMapping(database, "driver", oldType)
		}
		removeYAMLMapping(database, "type")
		changed = true
	}
	if primary := mappingValue(database, "primary"); primary != nil {
		mergeYAMLMappingMissing(database, primary)
		removeYAMLMapping(database, "primary")
		changed = true
	}
	return changed
}

func canonicalizeLegacyNotify(root, server *yaml.Node) bool {
	legacyEmail := mappingValue(server, "email")
	notify := mappingValue(root, "notify")
	if notify == nil && legacyEmail == nil {
		return false
	}
	if notify == nil {
		notify = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		appendYAMLMapping(root, "notify", notify)
	}
	email := mappingValue(notify, "email")
	if email == nil {
		email = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		appendYAMLMapping(notify, "email", email)
	}
	changed := false
	if legacyEmail != nil && legacyEmail.Kind == yaml.MappingNode {
		mergeYAMLMappingMissing(email, legacyEmail)
		for _, key := range []string{"smtp", "from_name", "from_email"} {
			if mappingValue(legacyEmail, key) != nil {
				changed = true
			}
		}
		removeYAMLMapping(server, "email")
	}
	smtp := mappingValue(email, "smtp")
	if smtp != nil && smtp.Kind == yaml.MappingNode {
		for _, field := range []string{"host", "port", "username", "password", "tls"} {
			legacy := mappingValue(smtp, field)
			if legacy == nil {
				continue
			}
			canonical := "smtp_" + field
			if mappingValue(email, canonical) == nil {
				appendYAMLMapping(email, canonical, legacy)
			}
			removeYAMLMapping(smtp, field)
			changed = true
		}
		if len(smtp.Content) == 0 {
			removeYAMLMapping(email, "smtp")
		}
	}
	return changed
}

func canonicalizeLegacyLogging(server, root *yaml.Node) bool {
	legacyLogging := mappingValue(server, "logging")
	legacyLogs := mappingValue(server, "logs")
	if legacyLogging == nil && legacyLogs == nil {
		return false
	}
	canonical := mappingValue(root, "log")
	if canonical == nil {
		canonical = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		appendYAMLMapping(root, "log", canonical)
	}
	for _, section := range []*yaml.Node{legacyLogging, legacyLogs} {
		if section == nil || section.Kind != yaml.MappingNode {
			continue
		}
		for index := 0; index+1 < len(section.Content); index += 2 {
			key := section.Content[index].Value
			value := section.Content[index+1]
			if key == "access_format" {
				access := mappingValue(canonical, "access")
				if access == nil {
					access = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
					appendYAMLMapping(canonical, "access", access)
				}
				if mappingValue(access, "type") == nil {
					appendYAMLMapping(access, "type", value)
				}
				continue
			}
			if key == "level" {
				if mappingValue(canonical, "level") == nil {
					appendYAMLMapping(canonical, "level", value)
				}
				continue
			}
			if value.Kind == yaml.MappingNode {
				for nested := 0; nested+1 < len(value.Content); nested += 2 {
					switch value.Content[nested].Value {
					case "filename":
						value.Content[nested].Value = "file"
					case "format":
						value.Content[nested].Value = "type"
					}
				}
			}
			if mappingValue(canonical, key) == nil {
				appendYAMLMapping(canonical, key, value)
			}
		}
		removeYAMLMapping(server, map[bool]string{true: "logging", false: "logs"}[section == legacyLogging])
	}
	return true
}

func canonicalizeLegacySchedules(server, root *yaml.Node) bool {
	legacy := mappingValue(server, "schedule")
	if legacy == nil || legacy.Kind != yaml.MappingNode {
		return false
	}
	scheduler := mappingValue(root, "scheduler")
	if scheduler == nil {
		scheduler = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		appendYAMLMapping(root, "scheduler", scheduler)
	}
	for index := 0; index+1 < len(legacy.Content); index += 2 {
		id := legacy.Content[index].Value
		oldTask := legacy.Content[index+1]
		if id == "enabled" || id == "notifications" {
			continue
		}
		if oldTask.Kind != yaml.ScalarNode {
			continue
		}
		task := mappingValue(scheduler, id)
		if task == nil {
			task = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
			appendYAMLMapping(scheduler, id, task)
		}
		if mappingValue(task, "schedule") == nil {
			appendYAMLMapping(task, "schedule", oldTask)
		}
	}
	removeYAMLMapping(server, "schedule")
	return true
}

func canonicalizeGeneratedConfig(content string) string {
	var document yaml.Node
	if err := yaml.Unmarshal([]byte(content), &document); err != nil || len(document.Content) == 0 {
		return content
	}
	if !canonicalizeLegacyServerSections(document.Content[0]) {
		return content
	}
	updated, err := marshalConfigDocument(&document)
	if err != nil {
		return content
	}
	return string(updated)
}

func mergeYAMLMappingMissing(target, source *yaml.Node) {
	if target == nil || source == nil || target.Kind != yaml.MappingNode || source.Kind != yaml.MappingNode {
		return
	}
	for index := 0; index+1 < len(source.Content); index += 2 {
		key := source.Content[index].Value
		current := mappingValue(target, key)
		if current == nil {
			appendYAMLMapping(target, key, source.Content[index+1])
			continue
		}
		mergeYAMLMappingMissing(current, source.Content[index+1])
	}
}

func mergeAnnouncementConfig(existing, canonical interface{}) map[string]interface{} {
	mergedUI := configMapCopy(existing)
	canonicalAnnouncements, ok := canonical.(map[string]interface{})
	if !ok {
		return mergedUI
	}
	mergedAnnouncements := configMapCopy(mergedUI["notifications"])
	if enabled, ok := canonicalAnnouncements["enabled"]; ok {
		mergedAnnouncements["enabled"] = enabled
	}
	if messages, ok := canonicalAnnouncements["messages"]; ok {
		mergedAnnouncements["announcements"] = messages
	}
	mergedUI["notifications"] = mergedAnnouncements
	return mergedUI
}

func configMapCopy(value interface{}) map[string]interface{} {
	copy := make(map[string]interface{})
	if values, ok := value.(map[string]interface{}); ok {
		mergeConfigMaps(copy, values)
	}
	return copy
}

func normalizeNotifyConfig(values map[string]interface{}) {
	notify, ok := values["notify"].(map[string]interface{})
	if !ok {
		return
	}
	canonicalEmail, hasEmail := notify["email"].(map[string]interface{})
	canonicalDiskLow, hasDiskLow := notify["disk_low"].(map[string]interface{})
	if !hasEmail && !hasDiskLow {
		return
	}
	server := configMapCopy(values["server"])
	notifications := configMapCopy(server["notifications"])
	if hasEmail {
		email := configMapCopy(notifications["email"])
		smtp := configMapCopy(email["smtp"])
		from := configMapCopy(email["from"])
		events := configMapCopy(email["events"])
		for key, value := range canonicalEmail {
			switch key {
			case "smtp_host":
				smtp["host"] = value
			case "smtp_port":
				smtp["port"] = value
			case "smtp_username":
				smtp["username"] = value
			case "smtp_password":
				smtp["password"] = value
			case "smtp_tls":
				smtp["tls"] = value
			case "from_name":
				from["name"] = value
			case "from_email":
				from["email"] = value
			case "reply_to":
				email["reply_to"] = value
			case "events":
				if configuredEvents, ok := value.(map[string]interface{}); ok {
					mergeConfigMaps(events, configuredEvents)
				}
			default:
				if strings.HasPrefix(key, "events_") {
					events[strings.TrimPrefix(key, "events_")] = value
				}
			}
		}
		email["smtp"] = smtp
		email["from"] = from
		email["events"] = events
		notifications["email"] = email
	}
	if hasDiskLow {
		diskLow := configMapCopy(notifications["disk_low"])
		mergeConfigMaps(diskLow, canonicalDiskLow)
		delete(diskLow, "check_interval")
		notifications["disk_low"] = diskLow
	}
	server["notifications"] = notifications
	values["server"] = server
}

func removeLegacyGeoIPEnabled(values map[string]interface{}) bool {
	server, ok := values["server"].(map[string]interface{})
	if !ok {
		return false
	}
	geoip, ok := server["geoip"].(map[string]interface{})
	if !ok {
		return false
	}
	if _, exists := geoip["enabled"]; !exists {
		return false
	}
	delete(geoip, "enabled")
	return true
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
