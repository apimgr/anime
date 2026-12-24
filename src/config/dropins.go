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
		ssl := nestedConfigMap(root, "server", "ssl")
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
	ssl := nestedConfigMap(root, "server", "ssl")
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
	ssl := mappingValue(server, "ssl")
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
	updated, err := yaml.Marshal(&document)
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
	legacyGeoIPEnabled := removeLegacyGeoIPEnabledFile(mainPath)
	if err := secureConfigPath(mainPath); err != nil {
		log.Printf("configuration file permission warning: %s: %v", filepath.Base(mainPath), err)
	}
	if values, ok := readRetainedYAMLMap(mainPath); ok {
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
	ssl := nestedConfigMap(root, "server", "ssl")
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
	geoip := mappingValue(mappingValue(document.Content[0], "server"), "geoip")
	if geoip == nil || geoip.Kind != yaml.MappingNode {
		return false
	}
	for index := 0; index+1 < len(geoip.Content); index += 2 {
		if geoip.Content[index].Value != "enabled" {
			continue
		}
		geoip.Content = append(geoip.Content[:index], geoip.Content[index+2:]...)
		updated, err := yaml.Marshal(&document)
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
