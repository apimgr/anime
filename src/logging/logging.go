// Package logging owns configured application log files and formats.
package logging

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/apimgr/anime/src/config"
)

type event struct {
	Time  time.Time
	Level string
	Msg   string
}

// Manager writes normalized events to the configured log files and console.
type Manager struct {
	mu                  sync.Mutex
	dir                 string
	policies            map[string]config.LogPolicyConfig
	files               map[string]*os.File
	console             io.Writer
	level               string
	auditTail           string
	auditStartPrev      string
	auditBrokenReported bool
}

var defaultMu sync.RWMutex
var defaultManager *Manager

// Open creates the configured log files with owner-only permissions.
func Open(dir string, logs config.LogsConfig, console io.Writer) (*Manager, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, fmt.Errorf("create log directory: %w", err)
	}
	policies := map[string]config.LogPolicyConfig{
		"server": logs.Server, "error": logs.Error,
		"app": logs.App, "auth": logs.Auth, "audit": logs.Audit,
		"security": logs.Security, "debug": logs.Debug,
	}
	level := strings.ToLower(strings.TrimSpace(logs.Level))
	if level == "" {
		level = "info"
	}
	m := &Manager{dir: dir, policies: policies, files: make(map[string]*os.File), console: console, level: level}
	if err := m.openFiles(false); err != nil {
		_ = m.Close()
		return nil, err
	}
	defaultMu.Lock()
	defaultManager = m
	defaultMu.Unlock()
	if logs.Audit.Enabled {
		m.initializeAudit()
	}
	return m, nil
}

func (m *Manager) openFiles(skipAudit bool) error {
	for name, policy := range m.policies {
		if skipAudit && name == "audit" {
			continue
		}
		if !policy.Enabled {
			continue
		}
		filename := policy.Filename
		if filename == "" {
			filename = name + ".log"
		}
		if filepath.Base(filename) != filename || strings.ContainsAny(filename, "/\\\x00") {
			return fmt.Errorf("invalid %s log filename", name)
		}
		path := filepath.Join(m.dir, filename)
		var file *os.File
		var err error
		if name == "audit" {
			file, err = openAuditFile(path)
		} else {
			file, err = os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
		}
		if err != nil {
			return fmt.Errorf("open %s log: %w", name, err)
		}
		mode := os.FileMode(0600)
		if name == "audit" {
			mode = 0640
		}
		if err := file.Chmod(mode); err != nil {
			_ = file.Close()
			return fmt.Errorf("secure %s log: %w", name, err)
		}
		m.files[name] = file
	}
	return nil
}

func openAuditFile(path string) (*os.File, error) {
	before, err := os.Lstat(path)
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	if err == nil && !before.Mode().IsRegular() {
		return nil, errors.New("audit log is not a regular file")
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0640)
	if err != nil {
		return nil, err
	}
	opened, openErr := file.Stat()
	current, pathErr := os.Lstat(path)
	if openErr != nil || pathErr != nil || !current.Mode().IsRegular() || !os.SameFile(opened, current) {
		_ = file.Close()
		if openErr != nil {
			return nil, openErr
		}
		if pathErr != nil {
			return nil, pathErr
		}
		return nil, errors.New("audit log changed while opening")
	}
	return file, nil
}

// Write implements io.Writer for the standard logger. General application
// events go to server.log and app.log; classified events also reach their
// dedicated error, auth, security, or debug destinations.
func (m *Manager) Write(p []byte) (int, error) {
	line := strings.TrimRight(string(p), "\r\n")
	if line == "" {
		return len(p), nil
	}
	m.WriteEvent(classify(line), parseLevel(line), line)
	return len(p), nil
}

// WriteEvent writes an event to its category and the server log.
func (m *Manager) WriteEvent(category, level, message string) {
	message = sanitize(message)
	if message == "" {
		return
	}
	e := event{Time: time.Now(), Level: strings.ToUpper(level), Msg: message}
	if e.Level == "" {
		e.Level = "INFO"
	}
	if levelRank(e.Level) < levelRank(strings.ToUpper(m.level)) {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if category == "" {
		category = "app"
	}
	if category == "audit" {
		category = "server"
	}
	if category != "server" && category != "app" {
		m.writeLocked(category, e)
	}
	m.writeLocked("server", e)
	if category == "app" || category == "server" {
		m.writeLocked("app", e)
	}
	if m.console != nil {
		_, _ = fmt.Fprintf(m.console, "%s [%s] %s\n", e.Time.Format(time.RFC3339), e.Level, e.Msg)
	}
}

func (m *Manager) writeLocked(name string, e event) {
	f := m.files[name]
	if f == nil {
		return
	}
	policy := m.policies[name]
	format := strings.ToLower(strings.TrimSpace(policy.Format))
	if format == "" || !validFormat(name, format) {
		format = defaultFormat(name)
	}
	line := formatEvent(format, name, e)
	_, _ = io.WriteString(f, line+"\n")
}

func defaultFormat(name string) string {
	switch name {
	case "app":
		return "logfmt"
	case "auth":
		return "syslog"
	case "audit":
		return "json"
	case "security":
		return "fail2ban"
	default:
		return "text"
	}
}

func sanitize(value string) string {
	var out strings.Builder
	for _, r := range value {
		if r >= 0x20 && r <= 0x7e {
			out.WriteRune(r)
		} else if r == '\t' {
			out.WriteByte(' ')
		}
	}
	return strings.TrimSpace(out.String())
}

func validFormat(category, format string) bool {
	allowed := map[string][]string{
		"server": {"text", "json"}, "error": {"text", "json"},
		"app": {"logfmt", "json"}, "auth": {"syslog", "json"},
		"audit": {"json"}, "security": {"fail2ban", "syslog", "cef", "json", "text"},
		"debug": {"text", "json"}, "access": {"apache", "nginx", "json"},
	}
	for _, item := range allowed[category] {
		if item == format {
			return true
		}
	}
	return false
}

func formatEvent(format, category string, e event) string {
	switch format {
	case "json":
		data, _ := json.Marshal(map[string]string{"time": e.Time.UTC().Format(time.RFC3339), "level": e.Level, "msg": e.Msg})
		return string(data)
	case "logfmt":
		return "time=" + e.Time.Format(time.RFC3339) + " level=" + e.Level + " msg=" + strconvQuote(e.Msg)
	case "syslog":
		host, _ := os.Hostname()
		if category == "security" {
			return fmt.Sprintf("<%d>1 %s %s anime %d %s - %s", 10*8+syslogSeverity(e.Level), e.Time.Format(time.RFC3339), host, os.Getpid(), category, e.Msg)
		}
		return fmt.Sprintf("%s %s[%d]: %s: %s", e.Time.Format("Jan _2 15:04:05"), host, os.Getpid(), category, e.Msg)
	case "cef":
		return fmt.Sprintf("CEF:0|Anime|Anime Quotes API|1|%s|%s|%d|msg=%s", category, e.Level, severity(e.Level), cefEscape(e.Msg))
	case "fail2ban":
		return fmt.Sprintf("%s [%s] %s", e.Time.Format(time.RFC3339), category, e.Msg)
	default:
		return fmt.Sprintf("%s [%s] %s", e.Time.Format(time.RFC3339), e.Level, e.Msg)
	}
}

func classify(line string) string {
	lower := strings.ToLower(line)
	switch {
	case strings.Contains(lower, "auth:") || strings.Contains(lower, "auth.") || strings.Contains(lower, "token."):
		return "auth"
	case strings.Contains(lower, "security:") || strings.Contains(lower, "security.") || strings.Contains(lower, "rate limit") || strings.Contains(lower, "blocked"):
		return "security"
	case strings.Contains(lower, "debug"):
		return "debug"
	case strings.Contains(lower, "error") || strings.Contains(lower, "failed") || strings.Contains(lower, "failure") || strings.Contains(lower, "panic"):
		return "error"
	default:
		return "app"
	}
}

func parseLevel(line string) string {
	lower := strings.ToLower(line)
	switch {
	case strings.Contains(lower, "panic"):
		return "ERROR"
	case strings.Contains(lower, "error") || strings.Contains(lower, "failed") || strings.Contains(lower, "failure"):
		return "ERROR"
	case strings.Contains(lower, "warn"):
		return "WARN"
	case strings.Contains(lower, "debug"):
		return "DEBUG"
	default:
		return "INFO"
	}
}

func severity(level string) int {
	if level == "ERROR" {
		return 8
	}
	if level == "WARN" {
		return 5
	}
	return 3
}

func syslogSeverity(level string) int {
	switch level {
	case "ERROR":
		return 3
	case "WARN":
		return 4
	case "DEBUG":
		return 7
	default:
		return 6
	}
}

func levelRank(level string) int {
	switch strings.ToLower(level) {
	case "debug":
		return 0
	case "info":
		return 1
	case "warn", "warning":
		return 2
	case "error":
		return 3
	default:
		return 1
	}
}

func cefEscape(value string) string {
	value = strings.ReplaceAll(value, `\`, `\\`)
	value = strings.ReplaceAll(value, "=", `\=`)
	return strings.ReplaceAll(value, "|", `\|`)
}

func strconvQuote(value string) string {
	if !strings.ContainsAny(value, " \t=\"") {
		return value
	}
	return fmt.Sprintf("%q", value)
}

// Reopen replaces active descriptors after rotation.
func (m *Manager) Reopen() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	old := m.files
	auditFile := old["audit"]
	m.files = make(map[string]*os.File)
	if auditFile != nil {
		m.files["audit"] = auditFile
	}
	if err := m.openFiles(true); err != nil {
		for _, file := range m.files {
			if file != auditFile {
				_ = file.Close()
			}
		}
		m.files = old
		return err
	}
	for _, file := range old {
		if file != auditFile {
			_ = file.Close()
		}
	}
	return nil
}

// Reconfigure applies new file policies and level after opening all new logs.
func (m *Manager) Reconfigure(logs config.LogsConfig) error {
	policies := map[string]config.LogPolicyConfig{
		"server": logs.Server, "error": logs.Error,
		"app": logs.App, "auth": logs.Auth, "audit": logs.Audit,
		"security": logs.Security, "debug": logs.Debug,
	}
	level := strings.ToLower(strings.TrimSpace(logs.Level))
	if level == "" {
		level = "info"
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	oldFiles, oldPolicies, oldLevel := m.files, m.policies, m.level
	oldAuditName := auditFilename(oldPolicies["audit"])
	newAuditName := auditFilename(policies["audit"])
	if filepath.Base(newAuditName) != newAuditName || strings.ContainsAny(newAuditName, "/\\\x00") {
		return errors.New("invalid audit log filename")
	}
	oldAuditFile := oldFiles["audit"]
	m.files = make(map[string]*os.File)
	m.policies = policies
	m.level = level
	if err := m.openFiles(true); err != nil {
		for _, file := range m.files {
			_ = file.Close()
		}
		m.files, m.policies, m.level = oldFiles, oldPolicies, oldLevel
		return err
	}
	var auditFile *os.File
	if policies["audit"].Enabled {
		var err error
		switch {
		case oldAuditFile != nil && oldAuditName == newAuditName:
			auditFile = oldAuditFile
		case oldAuditFile != nil:
			auditFile, err = moveAuditFile(m.dir, oldAuditName, newAuditName, oldAuditFile)
		case oldAuditFile == nil:
			auditFile, err = openAuditFile(filepath.Join(m.dir, newAuditName))
		}
		if err != nil {
			for _, file := range m.files {
				_ = file.Close()
			}
			if auditFile != nil {
				oldFiles["audit"] = auditFile
			}
			m.files, m.policies, m.level = oldFiles, oldPolicies, oldLevel
			return err
		}
		m.files["audit"] = auditFile
	}
	for _, file := range oldFiles {
		if file != auditFile || !policies["audit"].Enabled {
			_ = file.Close()
		}
	}
	if auditFile != nil && oldFiles["audit"] == nil {
		m.initializeAuditLocked()
	}
	return nil
}

func moveAuditFile(dir, oldName, newName string, oldFile *os.File) (*os.File, error) {
	oldPath, newPath := filepath.Join(dir, oldName), filepath.Join(dir, newName)
	if err := oldFile.Sync(); err != nil {
		return nil, fmt.Errorf("sync audit log before reconfiguration: %w", err)
	}
	rotated, err := filepath.Glob(oldPath + ".*")
	if err != nil {
		return nil, fmt.Errorf("list rotated audit logs: %w", err)
	}
	for _, path := range rotated {
		target := newPath + strings.TrimPrefix(path, oldPath)
		if _, err := os.Lstat(target); err == nil {
			return nil, fmt.Errorf("reconfigured audit rotation path already exists: %s", filepath.Base(target))
		} else if !os.IsNotExist(err) {
			return nil, err
		}
	}
	if info, err := os.Lstat(newPath); err == nil {
		if !info.Mode().IsRegular() {
			return nil, errors.New("new audit log path is not a regular file")
		}
		if info.Size() != 0 {
			return nil, errors.New("new audit log path already contains data")
		}
		if err := os.Remove(newPath); err != nil {
			return nil, fmt.Errorf("replace empty audit log path: %w", err)
		}
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	if err := oldFile.Close(); err != nil {
		reopened, openErr := openAuditFile(oldPath)
		if openErr != nil {
			return nil, errors.Join(fmt.Errorf("close audit log before reconfiguration: %w", err), fmt.Errorf("reopen previous audit log: %w", openErr))
		}
		return reopened, fmt.Errorf("close audit log before reconfiguration: %w", err)
	}
	restoreOld := func(cause error) (*os.File, error) {
		if err := os.Rename(newPath, oldPath); err != nil {
			return nil, errors.Join(cause, fmt.Errorf("restore previous audit log path: %w", err))
		}
		reopened, openErr := openAuditFile(oldPath)
		if openErr != nil {
			return nil, errors.Join(cause, fmt.Errorf("reopen previous audit log: %w", openErr))
		}
		return reopened, cause
	}
	if err := os.Rename(oldPath, newPath); err != nil {
		reopened, openErr := openAuditFile(oldPath)
		if openErr != nil {
			return nil, errors.Join(fmt.Errorf("move audit log: %w", err), fmt.Errorf("reopen previous audit log: %w", openErr))
		}
		return reopened, fmt.Errorf("move audit log: %w", err)
	}
	newFile, err := openAuditFile(newPath)
	if err != nil {
		return restoreOld(fmt.Errorf("open reconfigured audit log: %w", err))
	}
	moved := make([]string, 0, len(rotated))
	for _, path := range rotated {
		target := newPath + strings.TrimPrefix(path, oldPath)
		if err := os.Rename(path, target); err != nil {
			_ = newFile.Close()
			var rollbackErrors []error
			for i := len(moved) - 1; i >= 0; i-- {
				oldRotated := moved[i]
				if rollbackErr := os.Rename(newPath+strings.TrimPrefix(oldRotated, oldPath), oldRotated); rollbackErr != nil {
					rollbackErrors = append(rollbackErrors, rollbackErr)
				}
			}
			if rollbackErr := os.Rename(newPath, oldPath); rollbackErr != nil {
				rollbackErrors = append(rollbackErrors, rollbackErr)
			}
			if len(rollbackErrors) != 0 {
				return nil, errors.Join(append([]error{fmt.Errorf("move rotated audit log: %w", err)}, rollbackErrors...)...)
			}
			reopened, openErr := openAuditFile(oldPath)
			if openErr != nil {
				return nil, errors.Join(fmt.Errorf("move rotated audit log: %w", err), fmt.Errorf("reopen previous audit log: %w", openErr))
			}
			return reopened, fmt.Errorf("move rotated audit log: %w", err)
		}
		moved = append(moved, path)
	}
	return newFile, nil
}

// Close flushes and closes all configured log files.
func (m *Manager) Close() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	var first error
	for name, file := range m.files {
		if err := file.Close(); err != nil && first == nil {
			first = fmt.Errorf("close %s log: %w", name, err)
		}
		delete(m.files, name)
	}
	defaultMu.Lock()
	if defaultManager == m {
		defaultManager = nil
	}
	defaultMu.Unlock()
	return first
}

// Event writes a categorized event to the active runtime log manager.
func Event(category, level, message string) {
	defaultMu.RLock()
	m := defaultManager
	defaultMu.RUnlock()
	if m != nil {
		m.WriteEvent(category, level, message)
	}
}
