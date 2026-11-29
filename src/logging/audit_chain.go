package logging

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/apimgr/anime/src/config"
)

const auditGenesis = "0000000000000000000000000000000000000000000000000000000000000000"

var auditIDFallback atomic.Uint64
var auditTokenPattern = regexp.MustCompile(`(?i)(adm_|mtr_|tok_|api_|anime_owner_)[a-z0-9_-]+`)
var auditCredentialPattern = regexp.MustCompile(`(?i)(password|secret|api[_-]?key|authorization|smtp[_-]?password)\s*[:=]\s*[^\s,;]+`)
var auditBearerPattern = regexp.MustCompile(`(?i)bearer\s+[a-z0-9._~+/-]+=*`)
var auditCardPattern = regexp.MustCompile(`\b[0-9](?:[ -]?[0-9]){12,18}\b`)

// AuditActor identifies the principal that caused an audit event. Omit ID for
// system and anonymous actors; IP is present only for network-originated work.
type AuditActor struct {
	Type string `json:"type"`
	ID   string `json:"id,omitempty"`
	IP   string `json:"ip,omitempty"`
}

// AuditRecord contains the event data supplied by the caller. ID, Time, and
// Prev are assigned by Manager.RecordAudit and cannot be supplied by callers.
type AuditRecord struct {
	Event     string         `json:"event"`
	Category  string         `json:"category"`
	Severity  string         `json:"severity"`
	Actor     AuditActor     `json:"actor"`
	Target    map[string]any `json:"target,omitempty"`
	Details   map[string]any `json:"details,omitempty"`
	Result    string         `json:"result"`
	Reason    string         `json:"reason,omitempty"`
	Source    string         `json:"source,omitempty"`
	UserAgent string         `json:"-"`
}

type auditEntry struct {
	ID       string         `json:"id"`
	Time     string         `json:"time"`
	Event    string         `json:"event"`
	Category string         `json:"category"`
	Severity string         `json:"severity"`
	Actor    AuditActor     `json:"actor"`
	Target   map[string]any `json:"target,omitempty"`
	Details  map[string]any `json:"details,omitempty"`
	Result   string         `json:"result"`
	Reason   string         `json:"reason,omitempty"`
	Source   string         `json:"source,omitempty"`
	Prev     string         `json:"prev"`
}

// RecordAudit appends one tamper-evident JSONL event. Sensitive values are
// removed or masked before serialization. The caller should pass sanitized,
// event-specific details and never include credentials.
func (m *Manager) RecordAudit(record AuditRecord) error {
	policy := m.auditPolicy()
	if !policy.Enabled {
		return nil
	}
	category := auditEventCategory(record.Category)
	if enabled, exists := policy.Events[category]; exists && !enabled {
		return nil
	}
	eventName := strings.ToLower(record.Event)
	if !policy.TokenUsage && (strings.Contains(eventName, "token.usage") || strings.Contains(eventName, "token_usage") || eventName == "token.used") {
		return nil
	}
	if strings.TrimSpace(record.Event) == "" || strings.TrimSpace(record.Category) == "" || strings.TrimSpace(record.Actor.Type) == "" {
		return errors.New("audit event, category, and actor type are required")
	}
	if record.Severity != "info" && record.Severity != "warn" && record.Severity != "error" && record.Severity != "critical" {
		return fmt.Errorf("invalid audit severity %q", record.Severity)
	}
	if record.Result != "success" && record.Result != "failure" {
		return fmt.Errorf("invalid audit result %q", record.Result)
	}
	switch record.Actor.Type {
	case "owner", "operator", "anonymous", "system":
	default:
		return fmt.Errorf("invalid audit actor type %q", record.Actor.Type)
	}
	if record.Source != "" && record.Source != "web" && record.Source != "api" && record.Source != "mcp" && record.Source != "cli" && record.Source != "scheduler" {
		return fmt.Errorf("invalid audit source %q", record.Source)
	}
	if (record.Source == "web" || record.Source == "api" || record.Source == "mcp") && strings.TrimSpace(record.Actor.IP) == "" {
		return errors.New("network audit events require the actor IP")
	}
	if record.Actor.Type == "system" || record.Actor.Type == "anonymous" {
		record.Actor.ID = ""
	} else {
		record.Actor.ID = sanitizeAuditStringWithOptions(record.Actor.ID, policy.MaskEmails)
	}
	if record.Actor.Type == "system" {
		record.Actor.IP = ""
	} else {
		record.Actor.IP = sanitizeAuditStringWithOptions(record.Actor.IP, policy.MaskEmails)
	}
	if record.Details != nil {
		details := make(map[string]any, len(record.Details)+1)
		for key, value := range record.Details {
			details[key] = value
		}
		record.Details = details
	}
	if policy.IncludeUserAgent && record.UserAgent != "" {
		if record.Details == nil {
			record.Details = make(map[string]any)
		}
		record.Details["user_agent"] = truncateAuditString(sanitizeAuditStringWithOptions(record.UserAgent, policy.MaskEmails), 512)
	} else if record.Details != nil {
		delete(record.Details, "user_agent")
	}
	entry := auditEntry{
		ID:       newAuditID(),
		Time:     time.Now().UTC().Format("2006-01-02T15:04:05.000Z"),
		Event:    sanitizeAuditStringWithOptions(record.Event, policy.MaskEmails),
		Category: sanitizeAuditStringWithOptions(record.Category, policy.MaskEmails),
		Severity: record.Severity,
		Actor:    record.Actor,
		Target:   sanitizeAuditMapWithOptions(record.Target, policy.MaskEmails),
		Details:  sanitizeAuditMapWithOptions(record.Details, policy.MaskEmails),
		Result:   record.Result,
		Reason:   sanitizeAuditStringWithOptions(record.Reason, policy.MaskEmails),
		Source:   sanitizeAuditStringWithOptions(record.Source, policy.MaskEmails),
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	entry.Prev = m.auditTail
	return m.appendAuditLocked(entry)
}

// RecordAudit writes through the active runtime manager for packages that do
// not retain a Manager reference after startup.
func RecordAudit(record AuditRecord) error {
	defaultMu.RLock()
	m := defaultManager
	defaultMu.RUnlock()
	if m == nil {
		return errors.New("audit log manager is not active")
	}
	return m.RecordAudit(record)
}

func (m *Manager) auditPolicy() config.LogPolicyConfig {
	m.mu.Lock()
	defer m.mu.Unlock()
	policy := m.policies["audit"]
	if policy.Events != nil {
		events := make(map[string]bool, len(policy.Events))
		for category, enabled := range policy.Events {
			events[category] = enabled
		}
		policy.Events = events
	}
	return policy
}

func auditEventCategory(category string) string {
	switch strings.ToLower(strings.TrimSpace(category)) {
	case "configuration", "config":
		return "configuration"
	case "security", "authentication", "auth":
		return "security"
	case "backup":
		return "backup"
	default:
		return "server"
	}
}

func (m *Manager) appendAuditLocked(entry auditEntry) error {
	file := m.files["audit"]
	if file == nil {
		return errors.New("audit log is not open")
	}
	line, err := json.Marshal(entry)
	if err != nil {
		return fmt.Errorf("encode audit event: %w", err)
	}
	line = append(line, '\n')
	written, err := file.Write(line)
	if err != nil {
		return fmt.Errorf("append audit event: %w", err)
	}
	if written != len(line) {
		return io.ErrShortWrite
	}
	m.auditTail = hashLine(bytes.TrimSuffix(line, []byte{'\n'}))
	if err := file.Sync(); err != nil {
		return fmt.Errorf("sync audit event: %w", err)
	}
	return nil
}

// RotateAuditIfDue verifies and rotates audit.log when its configured age or
// size policy is due. It writes the anchor before moving or deleting the file.
func (m *Manager) RotateAuditIfDue(now time.Time) (bool, error) {
	if now.IsZero() {
		now = time.Now()
	}
	now = now.UTC()
	m.mu.Lock()
	defer m.mu.Unlock()
	policy := m.policies["audit"]
	if !policy.Enabled {
		return false, nil
	}
	file := m.files["audit"]
	if file == nil {
		return false, errors.New("audit log is not open")
	}
	info, err := file.Stat()
	if err != nil {
		return false, err
	}
	if info.Size() == 0 || !auditRotationDue(policy.Rotate, info, now) {
		return false, nil
	}
	lastHash, broken := m.verifyAuditFileLocked()
	if broken != nil {
		m.reportBrokenLocked(broken)
		lastHash = m.auditTail
	}
	m.auditTail = lastHash
	if err := file.Sync(); err != nil {
		return false, fmt.Errorf("sync audit log before rotation: %w", err)
	}
	path := filepath.Join(m.dir, auditFilename(policy))
	if err := file.Close(); err != nil {
		if reopened, openErr := openAuditFile(path); openErr == nil {
			m.files["audit"] = reopened
		}
		return false, fmt.Errorf("close audit log before rotation: %w", err)
	}
	delete(m.files, "audit")
	rotated := path + "." + now.UTC().Format("2006-01-02")
	if _, err := os.Lstat(rotated); err == nil {
		rotated += "T" + now.UTC().Format("150405.000000000")
	}
	if err := os.Rename(path, rotated); err != nil {
		reopened, openErr := openAuditFile(path)
		if openErr == nil {
			m.files["audit"] = reopened
		}
		return false, fmt.Errorf("rename audit log: %w", err)
	}
	if err := writeAnchor(m.dir, lastHash); err != nil {
		if renameErr := os.Rename(rotated, path); renameErr == nil {
			if reopened, openErr := openAuditFile(path); openErr == nil {
				m.files["audit"] = reopened
			}
		}
		return false, fmt.Errorf("write audit anchor: %w", err)
	}
	newFile, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_APPEND|os.O_WRONLY, 0640)
	if err != nil {
		return false, fmt.Errorf("create new audit log: %w", err)
	}
	if err := newFile.Chmod(0640); err != nil {
		_ = newFile.Close()
		return false, fmt.Errorf("secure new audit log: %w", err)
	}
	m.files["audit"] = newFile
	m.auditTail = lastHash
	m.auditStartPrev = lastHash
	if policy.Compress {
		if err := compressAudit(rotated); err != nil {
			return false, fmt.Errorf("compress rotated audit log: %w", err)
		}
		rotated += ".gz"
	}
	if err := os.Chtimes(rotated, now, now); err != nil {
		return false, fmt.Errorf("set rotated audit log time: %w", err)
	}
	if policy.Keep == "" || policy.Keep == "none" {
		if err := os.Remove(rotated); err != nil {
			return false, fmt.Errorf("remove expired audit log: %w", err)
		}
	}
	if err := pruneAudit(m.dir, auditFilename(policy), policy.Keep, now); err != nil {
		return true, fmt.Errorf("prune rotated audit logs: %w", err)
	}
	return true, nil
}

type auditIssue struct {
	file   string
	line   int
	reason string
}

func (m *Manager) initializeAudit() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.initializeAuditLocked()
}

func (m *Manager) initializeAuditLocked() {
	if m.files["audit"] == nil {
		return
	}
	anchor, hasAnchor, anchorErr := readAnchor(m.dir)
	if !hasAnchor {
		anchor = auditGenesis
	}
	info, err := m.files["audit"].Stat()
	if err != nil {
		return
	}
	if info.Size() == 0 {
		m.auditTail, m.auditStartPrev = anchor, anchor
		if anchorErr != nil {
			m.reportBrokenLocked(&auditIssue{file: filepath.Base(m.auditPathLocked()), reason: "anchor_mismatch"})
			return
		}
		oldFiles, _ := filepath.Glob(m.auditPathLocked() + ".*")
		if len(oldFiles) != 0 {
			recovered, issue := recoverPendingAuditRotation(oldFiles, anchor, hasAnchor)
			if issue == nil && recovered != "" {
				m.auditTail, m.auditStartPrev = recovered, recovered
				_ = writeAnchor(m.dir, recovered)
				return
			}
			last, _ := recoverRotatedAuditTail(oldFiles)
			if hasAnchor && last == anchor {
				return
			}
			if !hasAnchor && last != "" {
				m.auditTail, m.auditStartPrev = last, last
			}
			reason := "anchor_mismatch"
			if !hasAnchor {
				reason = "anchor_missing"
			}
			m.reportBrokenLocked(&auditIssue{file: filepath.Base(m.auditPathLocked()), reason: reason})
			return
		}
		if !hasAnchor {
			reset := event{Time: time.Now(), Level: "INFO", Msg: "audit chain initialized at genesis"}
			m.writeLocked("server", reset)
			m.writeLocked("app", reset)
			if m.console != nil {
				_, _ = fmt.Fprintf(m.console, "%s [%s] %s\n", reset.Time.Format(time.RFC3339), reset.Level, reset.Msg)
			}
		}
		return
	}
	last, issue := verifyAuditFile(m.auditPathLocked(), anchor, hasAnchor)
	m.auditTail, m.auditStartPrev = last, anchor
	if anchorErr != nil {
		m.reportBrokenLocked(&auditIssue{file: filepath.Base(m.auditPathLocked()), reason: "anchor_mismatch"})
		return
	}
	if issue != nil {
		m.reportBrokenLocked(issue)
	}
}

func recoverRotatedAuditTail(files []string) (string, error) {
	sort.Strings(files)
	for i := len(files) - 1; i >= 0; i-- {
		last, err := readLastAuditHash(files[i])
		if err == nil && last != "" {
			return last, nil
		}
	}
	return "", errors.New("no readable rotated audit log")
}

func recoverPendingAuditRotation(files []string, anchor string, hasAnchor bool) (string, *auditIssue) {
	sort.Strings(files)
	for i := len(files) - 1; i >= 0; i-- {
		last, err := readLastAuditHash(files[i])
		if err != nil || last == "" {
			continue
		}
		if hasAnchor && last == anchor {
			return "", nil
		}
		verified, issue := verifyAuditFile(files[i], anchor, hasAnchor)
		if issue == nil {
			return verified, nil
		}
	}
	reason := "anchor_mismatch"
	if !hasAnchor {
		reason = "anchor_missing"
	}
	return "", &auditIssue{reason: reason}
}

func readLastAuditHash(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = file.Close() }()
	var reader io.Reader = file
	if strings.HasSuffix(path, ".gz") {
		gzipReader, err := gzip.NewReader(file)
		if err != nil {
			return "", err
		}
		defer func() { _ = gzipReader.Close() }()
		reader = gzipReader
	}
	buffered := bufio.NewReader(reader)
	last := ""
	for {
		line, err := buffered.ReadString('\n')
		if len(line) > 0 {
			line = strings.TrimSuffix(line, "\n")
			last = hashLine([]byte(line))
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				return last, nil
			}
			return "", err
		}
	}
}

func (m *Manager) verifyAuditFileLocked() (string, *auditIssue) {
	return verifyAuditFile(m.auditPathLocked(), m.auditStartPrev, true)
}

func (m *Manager) auditPathLocked() string {
	return filepath.Join(m.dir, auditFilename(m.policies["audit"]))
}

func verifyAuditFile(path, anchor string, hasAnchor bool) (string, *auditIssue) {
	file, err := os.Open(path)
	if err != nil {
		return anchor, &auditIssue{file: filepath.Base(path), reason: "anchor_mismatch"}
	}
	defer func() { _ = file.Close() }()
	var input io.Reader = file
	if strings.HasSuffix(path, ".gz") {
		compressed, err := gzip.NewReader(file)
		if err != nil {
			return anchor, &auditIssue{file: filepath.Base(path), reason: "anchor_mismatch"}
		}
		defer func() { _ = compressed.Close() }()
		input = compressed
	}
	reader := bufio.NewReader(input)
	expected := anchor
	last := anchor
	lineNumber := 0
	for {
		line, readErr := reader.ReadString('\n')
		if len(line) > 0 {
			lineNumber++
			if !strings.HasSuffix(line, "\n") {
				return hashLine([]byte(line)), &auditIssue{file: filepath.Base(path), line: lineNumber}
			}
			line = strings.TrimSuffix(line, "\n")
			var fields struct {
				Prev string `json:"prev"`
			}
			if err := json.Unmarshal([]byte(line), &fields); err != nil {
				return hashLine([]byte(line)), &auditIssue{file: filepath.Base(path), line: lineNumber}
			}
			if lineNumber == 1 && !hasAnchor && fields.Prev != auditGenesis {
				return hashLine([]byte(line)), &auditIssue{file: filepath.Base(path), reason: "anchor_missing"}
			}
			if fields.Prev != expected {
				return hashLine([]byte(line)), &auditIssue{file: filepath.Base(path), line: lineNumber, reason: "anchor_mismatch"}
			}
			expected = hashLine([]byte(line))
			last = expected
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				break
			}
			return last, &auditIssue{file: filepath.Base(path), line: lineNumber + 1}
		}
	}
	return last, nil
}

func (m *Manager) reportBrokenLocked(issue *auditIssue) {
	if issue == nil || m.auditBrokenReported {
		return
	}
	m.auditBrokenReported = true
	details := map[string]any{"file_name": filepath.Base(issue.file)}
	if issue.reason != "" {
		details["reason"] = issue.reason
	} else {
		details["line_number"] = issue.line
	}
	entry := auditEntry{
		ID: newAuditID(), Time: time.Now().UTC().Format("2006-01-02T15:04:05.000Z"),
		Event: "security.audit_chain_broken", Category: "security", Severity: "critical",
		Actor: AuditActor{Type: "system"}, Details: sanitizeAuditMapWithOptions(details, m.policies["audit"].MaskEmails), Result: "failure", Prev: m.auditTail,
	}
	_ = m.appendAuditLocked(entry)
}

func readAnchor(dir string) (string, bool, error) {
	path := filepath.Join(dir, "audit.anchor")
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	if !info.Mode().IsRegular() {
		return "", false, errors.New("audit anchor is not a regular file")
	}
	if info.Mode().Perm() != 0600 {
		return "", false, errors.New("audit anchor permissions are not 0600")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", false, err
	}
	hash := strings.TrimSpace(string(data))
	if len(hash) != 64 || strings.ToLower(hash) != hash {
		return "", false, errors.New("audit anchor is invalid")
	}
	if _, err := hex.DecodeString(hash); err != nil {
		return "", false, errors.New("audit anchor is invalid")
	}
	return hash, true, nil
}

func writeAnchor(dir, hash string) error {
	tmp, err := os.CreateTemp(dir, ".audit.anchor-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer func() { _ = os.Remove(name) }()
	if err := tmp.Chmod(0600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := io.WriteString(tmp, hash+"\n"); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	anchorPath := filepath.Join(dir, "audit.anchor")
	if err := os.Rename(name, anchorPath); err != nil {
		if removeErr := os.Remove(anchorPath); removeErr != nil {
			return err
		}
		if renameErr := os.Rename(name, anchorPath); renameErr != nil {
			return renameErr
		}
	}
	if runtime.GOOS == "windows" {
		return nil
	}
	directory, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer func() { _ = directory.Close() }()
	return directory.Sync()
}

func auditFilename(policy config.LogPolicyConfig) string {
	filename := strings.TrimSpace(policy.Filename)
	if filename == "" {
		return "audit.log"
	}
	return filename
}

func hashLine(line []byte) string {
	hash := sha256.Sum256(line)
	return hex.EncodeToString(hash[:])
}

func newAuditID() string {
	var raw [16]byte
	millis := uint64(time.Now().UnixMilli())
	raw[0] = byte(millis >> 40)
	raw[1] = byte(millis >> 32)
	raw[2] = byte(millis >> 24)
	raw[3] = byte(millis >> 16)
	raw[4] = byte(millis >> 8)
	raw[5] = byte(millis)
	if _, err := rand.Read(raw[6:]); err != nil {
		counter := auditIDFallback.Add(1)
		fallback := fmt.Sprintf("%016x%016x", time.Now().UnixNano(), counter)
		copy(raw[6:], fallback[len(fallback)-10:])
	}
	number := new(big.Int).SetBytes(raw[:])
	alphabet := "0123456789ABCDEFGHJKMNPQRSTVWXYZ"
	encoded := make([]byte, 26)
	base := big.NewInt(32)
	for i := len(encoded) - 1; i >= 0; i-- {
		digit := new(big.Int)
		number.QuoRem(number, base, digit)
		encoded[i] = alphabet[digit.Int64()]
	}
	return "audit_" + string(encoded)
}

func sanitizeAuditMap(input map[string]any) map[string]any {
	return sanitizeAuditMapWithOptions(input, true)
}

func sanitizeAuditMapWithOptions(input map[string]any, maskEmails bool) map[string]any {
	if input == nil {
		return nil
	}
	encoded, err := json.Marshal(input)
	if err != nil {
		return map[string]any{"redacted": "[unserializable]"}
	}
	var decoded map[string]any
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		return map[string]any{"redacted": "[unserializable]"}
	}
	output := make(map[string]any, len(decoded))
	for key, value := range decoded {
		lower := strings.ToLower(key)
		if sensitiveAuditKey(lower, maskEmails) {
			output[key] = "[redacted]"
			continue
		}
		output[key] = sanitizeAuditValueWithOptions(value, maskEmails)
	}
	return output
}

func sanitizeAuditValueWithOptions(value any, maskEmails bool) any {
	switch item := value.(type) {
	case string:
		return sanitizeAuditStringWithOptions(item, maskEmails)
	case map[string]any:
		return sanitizeAuditMapWithOptions(item, maskEmails)
	case []any:
		out := make([]any, len(item))
		for i, entry := range item {
			out[i] = sanitizeAuditValueWithOptions(entry, maskEmails)
		}
		return out
	case []string:
		out := make([]string, len(item))
		for i, entry := range item {
			out[i] = sanitizeAuditStringWithOptions(entry, maskEmails)
		}
		return out
	default:
		return value
	}
}

func sensitiveAuditKey(value string, maskEmails bool) bool {
	if maskEmails && strings.Contains(value, "email") {
		return true
	}
	for _, word := range []string{"password", "secret", "credential", "_key", "access_token", "refresh_token", "authorization", "smtp", "token"} {
		if strings.Contains(value, word) {
			return true
		}
	}
	return false
}

func sanitizeAuditString(value string) string {
	return sanitizeAuditStringWithOptions(value, true)
}

func sanitizeAuditStringWithOptions(value string, maskEmails bool) string {
	value = strings.TrimSpace(value)
	if strings.Contains(strings.ToUpper(value), "PRIVATE KEY-----") {
		return "[redacted]"
	}
	value = auditTokenPattern.ReplaceAllString(value, "[redacted]")
	value = auditCredentialPattern.ReplaceAllString(value, "$1=[redacted]")
	value = auditBearerPattern.ReplaceAllString(value, "Bearer [redacted]")
	value = auditCardPattern.ReplaceAllString(value, "[redacted]")
	if maskEmails && strings.Contains(value, "@") {
		parts := strings.Fields(value)
		for i, part := range parts {
			if strings.Contains(part, "@") {
				parts[i] = "[email]"
			}
		}
		value = strings.Join(parts, " ")
	}
	var out strings.Builder
	for _, r := range value {
		if r >= 0x20 && r <= 0x7e {
			out.WriteRune(r)
		} else if r == '\t' || r == '\n' || r == '\r' {
			out.WriteByte(' ')
		}
	}
	return strings.TrimSpace(out.String())
}

func truncateAuditString(value string, maximum int) string {
	if maximum <= 0 || len(value) <= maximum {
		return value
	}
	for maximum > 0 && value[maximum]&0xc0 == 0x80 {
		maximum--
	}
	return value[:maximum]
}

func auditRotationDue(policy string, info os.FileInfo, now time.Time) bool {
	for _, rule := range strings.Split(policy, ",") {
		rule = strings.TrimSpace(rule)
		if rule == "" || rule == "never" {
			continue
		}
		upper := strings.ToUpper(rule)
		unit := int64(1)
		number := upper
		for _, suffix := range []struct {
			name string
			unit int64
		}{{"GB", 1 << 30}, {"MB", 1 << 20}, {"KB", 1 << 10}, {"B", 1}} {
			if strings.HasSuffix(upper, suffix.name) {
				unit = suffix.unit
				number = strings.TrimSuffix(upper, suffix.name)
				break
			}
		}
		if size, err := strconv.ParseInt(number, 10, 64); err == nil && size > 0 && size <= (1<<62)/unit {
			if info.Size() >= size*unit {
				return true
			}
			continue
		}
		modified := info.ModTime().UTC()
		switch rule {
		case "daily":
			if modified.Year() != now.Year() || modified.YearDay() != now.YearDay() {
				return true
			}
		case "weekly":
			oldYear, oldWeek := modified.ISOWeek()
			year, week := now.ISOWeek()
			if oldYear != year || oldWeek != week {
				return true
			}
		case "monthly":
			if modified.Year() != now.Year() || modified.Month() != now.Month() {
				return true
			}
		case "yearly":
			if modified.Year() != now.Year() {
				return true
			}
		}
	}
	return false
}

func compressAudit(path string) error {
	in, err := os.Open(path)
	if err != nil {
		return err
	}
	out, err := os.OpenFile(path+".gz", os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0640)
	if err != nil {
		_ = in.Close()
		return err
	}
	writer := gzip.NewWriter(out)
	_, copyErr := io.Copy(writer, in)
	closeWriterErr := writer.Close()
	closeInErr := in.Close()
	closeOutErr := out.Close()
	if copyErr != nil {
		return copyErr
	}
	if closeWriterErr != nil {
		return closeWriterErr
	}
	if closeInErr != nil {
		return closeInErr
	}
	if closeOutErr != nil {
		return closeOutErr
	}
	return os.Remove(path)
}

func pruneAudit(dir, filename, keep string, now time.Time) error {
	if keep == "" || keep == "none" || keep == "forever" {
		return nil
	}
	entries, err := filepath.Glob(filepath.Join(dir, filename) + ".*")
	if err != nil {
		return err
	}
	type retained struct {
		path string
		info os.FileInfo
	}
	var files []retained
	for _, path := range entries {
		info, err := os.Stat(path)
		if err == nil && info.Mode().IsRegular() {
			files = append(files, retained{path: path, info: info})
		}
	}
	sort.Slice(files, func(i, j int) bool { return files[i].info.ModTime().After(files[j].info.ModTime()) })
	if count, err := strconv.Atoi(keep); err == nil {
		if count < 0 {
			return fmt.Errorf("invalid audit retention %q", keep)
		}
		for i := count; i < len(files); i++ {
			if err := os.Remove(files[i].path); err != nil {
				return err
			}
		}
		return nil
	}
	if strings.HasSuffix(keep, "m") {
		count, err := strconv.Atoi(strings.TrimSuffix(keep, "m"))
		if err != nil || count < 1 {
			return fmt.Errorf("invalid audit retention %q", keep)
		}
		cutoff := now.AddDate(0, -count, 0)
		for _, file := range files {
			if file.info.ModTime().Before(cutoff) {
				if err := os.Remove(file.path); err != nil {
					return err
				}
			}
		}
		return nil
	}
	retention, err := auditRetention(keep)
	if err != nil {
		return err
	}
	for _, file := range files {
		if now.Sub(file.info.ModTime()) > retention {
			if err := os.Remove(file.path); err != nil {
				return err
			}
		}
	}
	return nil
}

func auditRetention(value string) (time.Duration, error) {
	if len(value) < 2 {
		return 0, fmt.Errorf("invalid audit retention %q", value)
	}
	count, err := strconv.Atoi(value[:len(value)-1])
	if err != nil || count < 1 {
		return 0, fmt.Errorf("invalid audit retention %q", value)
	}
	unit := time.Hour * 24
	switch value[len(value)-1] {
	case 'd':
	case 'w':
		unit *= 7
	case 'm':
		unit *= 30
	default:
		return 0, fmt.Errorf("invalid audit retention %q", value)
	}
	return time.Duration(count) * unit, nil
}
