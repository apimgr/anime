package logging

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/apimgr/anime/src/config"
)

func TestAuditRecordAndFilenameReload(t *testing.T) {
	dir := t.TempDir()
	logs := config.LogsConfig{Audit: config.LogPolicyConfig{Enabled: true, Filename: "audit.log", Format: "json"}}
	manager, err := Open(dir, logs, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = manager.Close() }()

	if err := manager.RecordAudit(AuditRecord{Event: "server.started", Category: "server", Severity: "info", Actor: AuditActor{Type: "system"}, Result: "success"}); err != nil {
		t.Fatal(err)
	}
	oldPath := filepath.Join(dir, "audit.log")
	oldData, err := os.ReadFile(oldPath)
	if err != nil {
		t.Fatal(err)
	}
	var first auditEntry
	if err := json.Unmarshal([]byte(strings.TrimSpace(string(oldData))), &first); err != nil {
		t.Fatal(err)
	}
	if first.ID == "" || first.Prev != auditGenesis || first.Actor.Type != "system" {
		t.Fatalf("unexpected first audit entry: %+v", first)
	}
	oldRotated := filepath.Join(dir, "audit.log.2026-11-23.gz")
	if err := os.WriteFile(oldRotated, []byte("retained history"), 0640); err != nil {
		t.Fatal(err)
	}

	logs.Audit.Filename = "renamed-audit.log"
	if err := manager.Reconfigure(logs); err != nil {
		t.Fatal(err)
	}
	newPath := filepath.Join(dir, "renamed-audit.log")
	if _, err := os.Stat(oldPath); !os.IsNotExist(err) {
		t.Fatalf("old active audit path still exists: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "renamed-audit.log.2026-11-23.gz")); err != nil {
		t.Fatalf("rotated audit history was not moved: %v", err)
	}
	if err := manager.RecordAudit(AuditRecord{Event: "server.stopped", Category: "server", Severity: "info", Actor: AuditActor{Type: "system"}, Result: "success"}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(newPath)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected two chained records after reload, got %d", len(lines))
	}
	var second auditEntry
	if err := json.Unmarshal([]byte(lines[1]), &second); err != nil {
		t.Fatal(err)
	}
	if second.Prev != hashLine([]byte(lines[0])) {
		t.Fatalf("reloaded audit chain does not continue: prev=%s", second.Prev)
	}
}

func TestAuditRecordRejectsVisitorActor(t *testing.T) {
	manager, err := Open(t.TempDir(), config.LogsConfig{Audit: config.LogPolicyConfig{Enabled: true}}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = manager.Close() }()
	err = manager.RecordAudit(AuditRecord{Event: "request", Category: "access", Severity: "info", Actor: AuditActor{Type: "visitor"}, Result: "success"})
	if err == nil {
		t.Fatal("visitor actor was accepted despite canonical anonymous actor type")
	}
}

func TestAuditPolicyControlsEventsUserAgentAndEmailMasking(t *testing.T) {
	dir := t.TempDir()
	logs := config.LogsConfig{Audit: config.LogPolicyConfig{
		Enabled: true, Filename: "audit.log", Format: "json",
		Events:           map[string]bool{"configuration": false, "security": true, "backup": true, "server": true},
		IncludeUserAgent: true, MaskEmails: true,
	}}
	manager, err := Open(dir, logs, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = manager.Close() }()
	if err := manager.RecordAudit(AuditRecord{Event: "config.reloaded", Category: "config", Severity: "info", Actor: AuditActor{Type: "system"}, Result: "success"}); err != nil {
		t.Fatal(err)
	}
	if err := manager.RecordAudit(AuditRecord{Event: "security.reported", Category: "security", Severity: "warn", Actor: AuditActor{Type: "anonymous", IP: "203.0.113.8"}, Details: map[string]any{"reporter": "researcher@example.test"}, UserAgent: "agent@example.test", Result: "failure"}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "audit.log"))
	if err != nil {
		t.Fatal(err)
	}
	content := string(data)
	if strings.Contains(content, "config.reloaded") || strings.Contains(content, "researcher@example.test") || strings.Contains(content, "agent@example.test") || !strings.Contains(content, "[email]") || !strings.Contains(content, "user_agent") {
		t.Fatalf("audit policy was not applied: %s", content)
	}
}

func TestAuditFilenameReloadRejectsUnsafePathWithoutStoppingWrites(t *testing.T) {
	dir := t.TempDir()
	logs := config.LogsConfig{Audit: config.LogPolicyConfig{Enabled: true, Filename: "audit.log", Format: "json"}}
	manager, err := Open(dir, logs, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = manager.Close() }()
	if err := manager.RecordAudit(AuditRecord{Event: "first", Category: "server", Severity: "info", Actor: AuditActor{Type: "system"}, Result: "success"}); err != nil {
		t.Fatal(err)
	}
	logs.Audit.Filename = "../outside.log"
	if err := manager.Reconfigure(logs); err == nil {
		t.Fatal("unsafe audit filename was accepted")
	}
	if err := manager.RecordAudit(AuditRecord{Event: "second", Category: "server", Severity: "info", Actor: AuditActor{Type: "system"}, Result: "success"}); err != nil {
		t.Fatalf("audit manager stopped writing after rejected reload: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "audit.log"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(strings.TrimSpace(string(data)), "\n") != 1 {
		t.Fatalf("expected two intact audit records, got %s", data)
	}
}
