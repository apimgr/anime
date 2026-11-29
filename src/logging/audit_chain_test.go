package logging

import (
	"compress/gzip"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/apimgr/anime/src/config"
)

func TestAuditSanitizersCoverNestedValuesAndOptions(t *testing.T) {
	if got := sanitizeAuditMap(nil); got != nil {
		t.Fatalf("nil map became %#v", got)
	}
	input := map[string]any{
		"smtp_password": "mail-test",
		"email":         "person@example.test",
		"nested": map[string]any{
			"access_token": "tok_testvalue123",
			"items":        []any{"Bearer abc.def", " person@example.test ", 7},
		},
		"strings": []string{"adm_testvalue123", "safe"},
		"number":  4,
	}
	got := sanitizeAuditMap(input)
	if got["smtp_password"] != "[redacted]" || got["email"] != "[redacted]" {
		t.Fatalf("sensitive map fields were not redacted: %#v", got)
	}
	nested := got["nested"].(map[string]any)
	if nested["access_token"] != "[redacted]" {
		t.Fatalf("nested token was not redacted: %#v", nested)
	}
	items := nested["items"].([]any)
	if items[0] != "Bearer [redacted]" || items[1] != "[email]" || items[2] != float64(7) {
		t.Fatalf("nested values were not sanitized: %#v", items)
	}
	if got["number"] != float64(4) || got["strings"].([]any)[0] != "[redacted]" {
		t.Fatalf("ordinary or slice values changed unexpectedly: %#v", got)
	}
	if got := sanitizeAuditMapWithOptions(map[string]any{"email": "person@example.test"}, false); got["email"] != "person@example.test" {
		t.Fatalf("email masking override was ignored: %#v", got)
	}
	if got := sanitizeAuditMap(map[string]any{"bad": make(chan int)}); got["redacted"] != "[unserializable]" {
		t.Fatalf("unserializable input was not replaced: %#v", got)
	}
}

func TestAuditStringSanitizingAndTruncation(t *testing.T) {
	key := strings.Join([]string{"-----BEGIN", "PRIVATE", "KEY-----secret"}, " ")
	cases := []struct {
		name, input, want string
	}{
		{"private key", key, "[redacted]"},
		{"token", "token=adm_testvalue123", "token=[redacted]"},
		{"credential", "password:example", "password=[redacted]"},
		{"card", "4111111111111111", "[redacted]"},
		{"controls", " hello\nworld\u0001 ", "hello world"},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			if got := sanitizeAuditString(test.input); got != test.want {
				t.Fatalf("sanitizeAuditString() = %q, want %q", got, test.want)
			}
		})
	}
	if got := sanitizeAuditStringWithOptions("person@example.test", false); got != "person@example.test" {
		t.Fatalf("email masking override = %q", got)
	}
	if got := truncateAuditString("éclair", 1); got != "" {
		t.Fatalf("UTF-8 truncation split a rune: %q", got)
	}
	if got := truncateAuditString("éclair", 2); got != "é" {
		t.Fatalf("UTF-8 truncation = %q", got)
	}
	if got := truncateAuditString("short", 20); got != "short" || truncateAuditString("short", 0) != "short" {
		t.Fatalf("short string truncation = %q", got)
	}
}

func TestAuditPolicyHelpers(t *testing.T) {
	if got := auditEventCategory("security"); got != "security" {
		t.Fatalf("security category = %q", got)
	}
	if got := auditEventCategory("backup"); got != "backup" {
		t.Fatalf("backup category = %q", got)
	}
	if got := auditEventCategory("unqualified"); got != "server" {
		t.Fatalf("unqualified category = %q", got)
	}
	if auditFilename(config.LogPolicyConfig{}) != "audit.log" || auditFilename(config.LogPolicyConfig{Filename: " events.json "}) != "events.json" {
		t.Fatal("audit filename defaults or trims incorrectly")
	}
	firstHash := hashLine([]byte("record"))
	if secondHash := hashLine([]byte("record")); firstHash != secondHash || firstHash == hashLine([]byte("other")) {
		t.Fatal("audit hashes are not stable and content-sensitive")
	}
	first, second := newAuditID(), newAuditID()
	if !strings.HasPrefix(first, "audit_") || first == second || len(first) != len("audit_")+26 {
		t.Fatalf("invalid or duplicate audit IDs: %q %q", first, second)
	}
}

func TestAuditRotationAndRetentionHelpers(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "audit.log")
	if err := os.WriteFile(path, []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, time.January, 8, 12, 0, 0, 0, time.UTC)
	if auditRotationDue("never", info, now) || auditRotationDue("2KB", info, now) {
		t.Fatal("rotation occurred below the configured threshold")
	}
	if !auditRotationDue("1B", info, now) {
		t.Fatal("size threshold did not trigger rotation")
	}
	old := now.AddDate(-1, 0, 0)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	info, err = os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, policy := range []string{"daily", "weekly", "monthly", "yearly"} {
		if !auditRotationDue(policy, info, now) {
			t.Errorf("old file did not trigger %s rotation", policy)
		}
	}
	if auditRotationDue("daily", info, old) {
		t.Fatal("same-day file triggered daily rotation")
	}
	for _, test := range []struct {
		value string
		want  time.Duration
	}{
		{"1d", 24 * time.Hour}, {"2w", 14 * 24 * time.Hour}, {"3m", 90 * 24 * time.Hour},
	} {
		got, err := auditRetention(test.value)
		if err != nil || got != test.want {
			t.Errorf("auditRetention(%q) = %s, %v", test.value, got, err)
		}
	}
	for _, value := range []string{"", "d", "0d", "xd", "1y"} {
		if _, err := auditRetention(value); err == nil {
			t.Errorf("invalid retention %q was accepted", value)
		}
	}
}

func TestAuditCompressionAndPruning(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "audit.log")
	if err := os.WriteFile(path, []byte("audit history\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := compressAudit(path); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("uncompressed audit file remains: %v", err)
	}
	compressed, err := os.Open(path + ".gz")
	if err != nil {
		t.Fatal(err)
	}
	reader, err := gzip.NewReader(compressed)
	if err != nil {
		t.Fatal(err)
	}
	contents, err := io.ReadAll(reader)
	if err != nil || string(contents) != "audit history\n" {
		t.Fatalf("compressed history = %q, %v", contents, err)
	}
	_ = reader.Close()
	_ = compressed.Close()
	if err := compressAudit(filepath.Join(dir, "missing")); err == nil {
		t.Fatal("missing source was compressed")
	}
	if err := os.WriteFile(path, []byte("new history\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := compressAudit(path); err == nil {
		t.Fatal("existing compressed destination was overwritten")
	}

	for i, age := range []time.Duration{72 * time.Hour, 48 * time.Hour, time.Hour} {
		name := filepath.Join(dir, "audit.log."+string(rune('a'+i)))
		if err := os.WriteFile(name, []byte("archive"), 0600); err != nil {
			t.Fatal(err)
		}
		stamp := time.Now().Add(-age)
		if err := os.Chtimes(name, stamp, stamp); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now()
	for _, keep := range []string{"", "none", "forever"} {
		if err := pruneAudit(dir, "audit.log", keep, now); err != nil {
			t.Fatalf("prune with %q: %v", keep, err)
		}
	}
	if err := pruneAudit(dir, "audit.log", "1", now); err != nil {
		t.Fatal(err)
	}
	entries, err := filepath.Glob(filepath.Join(dir, "audit.log.*"))
	if err != nil || len(entries) != 1 {
		t.Fatalf("count retention left %d entries: %v", len(entries), err)
	}
	if err := pruneAudit(dir, "audit.log", "bad", now); err == nil {
		t.Fatal("invalid retention policy was accepted")
	}
}

func TestAuditAnchorAndChainValidation(t *testing.T) {
	dir := t.TempDir()
	if _, found, err := readAnchor(dir); err != nil || found {
		t.Fatalf("missing anchor = found %t, err %v", found, err)
	}
	if err := writeAnchor(dir, auditGenesis); err != nil {
		t.Fatal(err)
	}
	anchor, found, err := readAnchor(dir)
	if err != nil || !found || anchor != auditGenesis {
		t.Fatalf("read anchor = %q, %t, %v", anchor, found, err)
	}
	logPath := filepath.Join(dir, "audit.log")
	first := `{"event":"first","prev":"` + auditGenesis + `"}`
	firstHash := hashLine([]byte(first))
	second := `{"event":"second","prev":"` + firstHash + `"}`
	if err := os.WriteFile(logPath, []byte(first+"\n"+second+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	last, issue := verifyAuditFile(logPath, auditGenesis, true)
	if issue != nil || last != hashLine([]byte(second)) {
		t.Fatalf("valid audit chain = %q, %#v", last, issue)
	}
	if err := os.WriteFile(logPath, []byte(first+"\n{"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, issue := verifyAuditFile(logPath, auditGenesis, true); issue == nil || issue.line != 2 {
		t.Fatalf("malformed chain issue = %#v", issue)
	}
	if err := os.WriteFile(filepath.Join(dir, "audit.anchor"), []byte("invalid\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := readAnchor(dir); err == nil {
		t.Fatal("invalid anchor was accepted")
	}
}

func TestAuditRotationPersistsAnchorAndContinuesChain(t *testing.T) {
	dir := t.TempDir()
	logs := config.LogsConfig{Audit: config.LogPolicyConfig{
		Enabled: true, Filename: "audit.log", Format: "json", Rotate: "1B", Keep: "2", Compress: true,
	}}
	manager, err := Open(dir, logs, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = manager.Close() }()
	first := AuditRecord{Event: "server.started", Category: "server", Severity: "info", Actor: AuditActor{Type: "system"}, Result: "success"}
	if err := manager.RecordAudit(first); err != nil {
		t.Fatal(err)
	}
	rotated, err := manager.RotateAuditIfDue(time.Now())
	if err != nil || !rotated {
		t.Fatalf("rotation = %t, %v", rotated, err)
	}
	archives, err := filepath.Glob(filepath.Join(dir, "audit.log.*.gz"))
	if err != nil || len(archives) != 1 {
		t.Fatalf("rotated archives = %#v, %v", archives, err)
	}
	anchor, found, err := readAnchor(dir)
	if err != nil || !found || anchor == auditGenesis {
		t.Fatalf("rotation anchor = %q, %t, %v", anchor, found, err)
	}
	active, err := os.Stat(filepath.Join(dir, "audit.log"))
	if err != nil || active.Size() != 0 {
		t.Fatalf("new active audit file = %v, %v", active, err)
	}
	if err := manager.RecordAudit(AuditRecord{Event: "server.stopped", Category: "server", Severity: "info", Actor: AuditActor{Type: "system"}, Result: "success"}); err != nil {
		t.Fatal(err)
	}
	last, issue := verifyAuditFile(filepath.Join(dir, "audit.log"), anchor, true)
	if issue != nil || last == anchor {
		t.Fatalf("post-rotation chain = %q, %#v", last, issue)
	}
	if lastHash, err := readLastAuditHash(archives[0]); err != nil || lastHash != anchor {
		t.Fatalf("compressed history hash = %q, %v", lastHash, err)
	}
}

func TestAuditRecoveryHelpers(t *testing.T) {
	dir := t.TempDir()
	firstPath := filepath.Join(dir, "audit.log.2026-01-01.gz")
	if _, err := recoverRotatedAuditTail(nil); err == nil {
		t.Fatal("empty archive set recovered a tail")
	}
	first := `{"event":"first","prev":"` + auditGenesis + `"}`
	file, err := os.Create(firstPath)
	if err != nil {
		t.Fatal(err)
	}
	writer := gzip.NewWriter(file)
	if _, err := writer.Write([]byte(first + "\n")); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	want := hashLine([]byte(first))
	if got, err := readLastAuditHash(firstPath); err != nil || got != want {
		t.Fatalf("last compressed hash = %q, %v", got, err)
	}
	if got, err := recoverRotatedAuditTail([]string{firstPath}); err != nil || got != want {
		t.Fatalf("recovered tail = %q, %v", got, err)
	}
	if got, issue := recoverPendingAuditRotation([]string{firstPath}, auditGenesis, false); issue != nil || got != want {
		t.Fatalf("pending rotation recovery = %q, %#v", got, issue)
	}
	if got, issue := recoverPendingAuditRotation([]string{firstPath}, "different-anchor", true); issue == nil || got != "" {
		t.Fatalf("mismatched anchor recovery = %q, %#v", got, issue)
	}
}
