package notify

import (
	"bufio"
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"net/http/httptest"
	"net/mail"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRegistryRejectsDuplicateAndSortsNames(t *testing.T) {
	r := NewRegistry()
	if err := r.Register(testTransport{name: "webhook"}); err != nil {
		t.Fatal(err)
	}
	if err := r.Register(testTransport{name: "webhook"}); err == nil {
		t.Fatal("duplicate registration succeeded")
	}
	if got := strings.Join(r.Names(), ","); got != "webhook" {
		t.Fatalf("names = %q", got)
	}
}

func TestPreferencesRequireConfiguredEmailAndHonorOverrides(t *testing.T) {
	p := Preferences{EmailConfigured: true, EmailRecipients: []string{"operator@example.test"}}
	if !p.EmailEnabled("backup_failed") || p.EmailEnabled("backup_complete") {
		t.Fatal("event defaults do not match notification policy")
	}
	p.EmailEvents = map[string]bool{"backup_complete": true, "backup_failed": false}
	if !p.EmailEnabled("backup_complete") || p.EmailEnabled("backup_failed") {
		t.Fatal("explicit event overrides were ignored")
	}
	p.EmailConfigured = false
	if p.EmailEnabled("backup_complete") {
		t.Fatal("email enabled without available SMTP")
	}
	p.Transports = map[string]bool{"webhook": true}
	p.TransportEvents = map[string]map[string]bool{"webhook": {"security_alert": true}}
	if !p.TransportEventEnabled("webhook", "security_alert") || p.TransportEventEnabled("webhook", "backup_failed") {
		t.Fatal("webhook event opt-in was not enforced")
	}
}

func TestTemplateStoreReloadsAndRejectsInvalidOverride(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "backup_complete.tmpl")
	writeTemplate(t, path, "Subject: Custom {app_name}\n---\nCustom body {filename}")
	store := &TemplateStore{Dir: dir}
	subject, body, err := store.Render("backup_complete", map[string]string{"app_name": "Anime", "filename": "snapshot"})
	if err != nil || subject != "Custom Anime" || body != "Custom body snapshot" {
		t.Fatalf("render custom template = %q, %q, %v", subject, body, err)
	}
	writeTemplate(t, path, "Subject: {unknown}\n---\ninvalid")
	subject, _, err = store.Render("backup_complete", map[string]string{"app_name": "Anime"})
	if err != nil || subject != "Backup Complete - Anime" {
		t.Fatalf("invalid override did not fall back to default: %q, %v", subject, err)
	}
}

func TestMaintenanceTemplatesRenderTheirRequiredVariables(t *testing.T) {
	store := &TemplateStore{}
	tests := []struct {
		name string
		data map[string]string
		want []string
	}{
		{name: "maintenance_entered", data: map[string]string{"reason": "database_connection", "since": "2026-12-23T12:00:00Z"}, want: []string{"database_connection", "2026-12-23T12:00:00Z"}},
		{name: "self_healing_exhausted", data: map[string]string{"reason": "disk_full", "attempts": "3", "since": "2026-12-23T12:00:00Z"}, want: []string{"disk_full", "3", "2026-12-23T12:00:00Z"}},
		{name: "maintenance_recovered", data: map[string]string{"cause": "operator_restart", "recovered_at": "2026-12-23T12:10:00Z", "status": "healthy"}, want: []string{"operator_restart", "2026-12-23T12:10:00Z", "healthy"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, body, err := store.Render(test.name, test.data)
			if err != nil {
				t.Fatal(err)
			}
			for _, want := range test.want {
				if !strings.Contains(body, want) {
					t.Errorf("template body %q does not contain %q", body, want)
				}
			}
		})
	}
	preferences := Preferences{EmailConfigured: true, EmailRecipients: []string{"admin@example.test"}}
	for _, event := range []string{"maintenance_entered", "self_healing_exhausted", "maintenance_recovered"} {
		if !preferences.EmailEnabled(event) {
			t.Errorf("default email preference disables %s", event)
		}
	}
}

func TestWebhookPolicyAndSignature(t *testing.T) {
	if _, err := NewWebhookTransport(WebhookConfig{URL: "https://example.test/hook", Secret: []byte("too-short")}); err != ErrWeakWebhookSecret {
		t.Fatalf("short signing secret error = %v", err)
	}
	for _, target := range []string{("http" + ":" + "/" + "/" + "example.test" + "/" + "hook"), ("https" + ":" + "/" + "/" + "user" + ":" + "pass" + "@" + "example.test" + "/" + "hook"), ("https" + ":" + "/" + "/" + "example.test" + "/" + "hook" + "#" + "fragment")} {
		if _, err := NewWebhookTransport(WebhookConfig{URL: target, Secret: []byte(strings.Repeat("s", 32))}); err == nil {
			t.Fatalf("unsafe URL accepted: %s", target)
		}
	}
	if publicAddress(netip.MustParseAddr("127.0.0.1")) || publicAddress(netip.MustParseAddr("10.0.0.1")) {
		t.Fatal("private address passed public-only webhook policy")
	}
	if got := webhookSignature([]byte("secret"), []byte("{}")); len(got) != 64 {
		t.Fatalf("HMAC hex length = %d", len(got))
	}
}

func TestSMTPMessageRejectsHeaderInjectionAndHasRequiredParts(t *testing.T) {
	smtp, err := NewSMTPTransport(SMTPConfig{Host: "localhost", Port: 25, FromName: "Anime", FromEmail: "no-reply@example.test", FQDN: "example.test"})
	if err != nil {
		t.Fatal(err)
	}
	base := Delivery{Subject: "Hello", Text: "plain", HTML: "<b>html</b>", Recipients: []string{"a@example.test"}}
	message, err := smtp.message(base, base.Recipients[0])
	if err != nil {
		t.Fatal(err)
	}
	for _, header := range []string{"From:", "Subject:", "Date:", "Message-ID:", "MIME-Version: 1.0", "Auto-Submitted: auto-generated", "multipart/alternative", "text/plain", "text/html"} {
		if !strings.Contains(string(message), header) {
			t.Errorf("message missing %q", header)
		}
	}
	base.Subject = "ok\r\nBcc: victim@example.test"
	if _, err := smtp.message(base, base.Recipients[0]); err == nil {
		t.Fatal("header injection was accepted")
	}
}

func TestDispatcherSkipsOverlayWebhooks(t *testing.T) {
	transport := &recordingTransport{name: "admin.generic", available: true}
	registry := NewRegistry()
	if err := registry.Register(transport); err != nil {
		t.Fatal(err)
	}
	dispatcher := Dispatcher{Registry: registry, Preferences: Preferences{Transports: map[string]bool{"admin.generic": true}, TransportEvents: map[string]map[string]bool{"admin.generic": {"*": true}}}}
	if err := dispatcher.Dispatch(context.Background(), Event{Name: "security.report_received", Severity: "warning", SkipWebhooks: true}); err != nil {
		t.Fatal(err)
	}
	if transport.deliveries != 0 {
		t.Fatalf("overlay webhook deliveries = %d, want 0", transport.deliveries)
	}
}

func TestDispatchBatchSuppressesDuplicateSchedulerEmail(t *testing.T) {
	transport := &recordingTransport{name: "email", available: true}
	registry := NewRegistry()
	if err := registry.Register(transport); err != nil {
		t.Fatal(err)
	}
	dispatcher := Dispatcher{
		Registry:    registry,
		Preferences: Preferences{EmailConfigured: true, EmailRecipients: []string{"ops@example.test"}, EmailEvents: map[string]bool{"backup_failed": true, "scheduler_error": true}},
		Templates:   &TemplateStore{},
	}
	if err := dispatcher.DispatchBatch(context.Background(), []Event{
		{Name: "backup_failed", Severity: "ERROR", ExecutionID: "job-1"},
		{Name: "scheduler_error", Severity: "ERROR", ExecutionID: "job-1"},
	}); err != nil {
		t.Fatal(err)
	}
	if transport.deliveries != 1 {
		t.Fatalf("email deliveries = %d, want 1", transport.deliveries)
	}
}

func TestDefaultWebhookRetrySchedule(t *testing.T) {
	transport, err := NewWebhookTransport(WebhookConfig{URL: "https://example.test/hook", Secret: bytes.Repeat([]byte("s"), 32)})
	if err != nil {
		t.Fatal(err)
	}
	want := []time.Duration{time.Minute, 5 * time.Minute, 15 * time.Minute, time.Hour, 6 * time.Hour, 24 * time.Hour}
	if len(transport.Config.RetrySchedule) != len(want) {
		t.Fatalf("retry schedule = %v", transport.Config.RetrySchedule)
	}
	for index := range want {
		if transport.Config.RetrySchedule[index] != want[index] {
			t.Fatalf("retry schedule = %v", transport.Config.RetrySchedule)
		}
	}
	transport.Close()
}

func TestWebhookSeverityMapsSecurityReportLevels(t *testing.T) {
	for _, test := range []struct {
		input string
		want  string
	}{{"informational", "info"}, {"low", "info"}, {"medium", "warning"}, {"high", "critical"}, {"critical", "critical"}} {
		t.Run(test.input, func(t *testing.T) {
			if got := webhookSeverity(test.input); got != test.want {
				t.Fatalf("webhookSeverity(%q) = %q, want %q", test.input, got, test.want)
			}
		})
	}
}

func TestWebhookTransportPayloadAdapters(t *testing.T) {
	delivery := Delivery{Subject: "Security summary", Text: "Read the encrypted report", Event: Event{Name: "security.report_received", Severity: "critical", OccurredAt: time.Date(2026, 1, 15, 10, 30, 0, 0, time.UTC)}}
	tests := []struct {
		name, target string
		check        func(*testing.T, string, string, []byte)
	}{
		{name: "telegram", target: "https://api.telegram.org/bot123/sendMessage?chat_id=456", check: func(t *testing.T, target, contentType string, body []byte) {
			parsed, err := url.Parse(target)
			if err != nil || parsed.Query().Get("chat_id") != "456" || parsed.Query().Get("text") != "Security summary\nRead the encrypted report" || len(body) != 0 {
				t.Fatalf("Telegram request = %q, %q, %q, %v", target, contentType, body, err)
			}
		}},
		{name: "discord", target: "https://discord.com/api/webhooks/id/token", check: func(t *testing.T, _ string, _ string, body []byte) {
			var payload map[string]string
			if err := json.Unmarshal(body, &payload); err != nil || payload["content"] != "Security summary\nRead the encrypted report" || payload["username"] != "Anime" {
				t.Fatalf("Discord payload = %s, %v", body, err)
			}
		}},
		{name: "slack", target: "https://hooks.slack.com/services/a/b/c", check: func(t *testing.T, _ string, _ string, body []byte) {
			var payload map[string]string
			if err := json.Unmarshal(body, &payload); err != nil || payload["text"] != "Security summary\nRead the encrypted report" {
				t.Fatalf("Slack payload = %s, %v", body, err)
			}
		}},
		{name: "pushover", target: "https://api.pushover.net/1/messages.json?user=user-id&token=app-token", check: func(t *testing.T, target, contentType string, body []byte) {
			values, err := url.ParseQuery(string(body))
			parsed, parseErr := url.Parse(target)
			if err != nil || parseErr != nil || contentType != "application/x-www-form-urlencoded" || values.Get("user") != "user-id" || values.Get("token") != "app-token" || values.Get("priority") != "1" || parsed.Query().Get("token") != "" {
				t.Fatalf("Pushover request = %q, %q, %q, %v, %v", target, contentType, body, err, parseErr)
			}
		}},
		{name: "gotify", target: "https://push.example.test?token=app-token", check: func(t *testing.T, target, _ string, body []byte) {
			parsed, err := url.Parse(target)
			var payload map[string]any
			decodeErr := json.Unmarshal(body, &payload)
			if err != nil || decodeErr != nil || parsed.Path != "/message" || parsed.Query().Get("token") != "app-token" || payload["priority"] != float64(8) {
				t.Fatalf("Gotify request = %q, %s, %v, %v", target, body, err, decodeErr)
			}
		}},
		{name: "generic", target: "https://hooks.example.test/events", check: func(t *testing.T, _ string, _ string, body []byte) {
			var payload map[string]any
			if err := json.Unmarshal(body, &payload); err != nil || payload["severity"] != "critical" || payload["timestamp"] != "2026-01-15T10:30:00Z" {
				t.Fatalf("generic payload = %s, %v", body, err)
			}
		}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			config := WebhookConfig{URL: test.target, Transport: test.name, ProjectName: "anime", AppName: "Anime"}
			generic, err := json.Marshal(webhookEvent(config, delivery))
			if err != nil {
				t.Fatal(err)
			}
			target, contentType, body, err := webhookRequest(config, delivery, generic)
			if err != nil {
				t.Fatal(err)
			}
			test.check(t, target, contentType, body)
		})
	}
}

func TestTemplateTranslationAndInvalidFiles(t *testing.T) {
	store := &TemplateStore{Translate: func(language, key string, values map[string]string) string {
		if language != "es" {
			t.Errorf("translation language = %q", language)
		}
		if key == "email.templates.test.subject" {
			return "Prueba " + values["app_name"]
		}
		if key == "email.templates.test.body" {
			return "Hola " + values["app_name"]
		}
		return key
	}}
	subject, body, err := store.Render("test", map[string]string{"language": "es", "app_name": "Anime"})
	if err != nil || subject != "Prueba Anime" || body != "Hola Anime" {
		t.Fatalf("translated template = %q, %q, %v", subject, body, err)
	}
	if _, _, err := store.Render("missing", nil); !errors.Is(err, ErrInvalidTemplate) {
		t.Fatalf("unknown template error = %v", err)
	}
	if err := validateTemplate("backup_complete", emailTemplate{subject: "", body: "body"}); !errors.Is(err, ErrInvalidTemplate) {
		t.Fatalf("empty subject validation = %v", err)
	}
	if err := validateTemplate("backup_complete", emailTemplate{subject: "subject", body: "{not_allowed}"}); !errors.Is(err, ErrInvalidTemplate) {
		t.Fatalf("unknown variable validation = %v", err)
	}
	if err := validateTemplate("backup_complete", emailTemplate{subject: "subject", body: "unmatched {"}); !errors.Is(err, ErrInvalidTemplate) {
		t.Fatalf("malformed variable validation = %v", err)
	}
	if _, err := readTemplate(t.TempDir(), "../backup_complete"); !errors.Is(err, ErrInvalidTemplate) {
		t.Fatalf("traversal template name error = %v", err)
	}
}

func TestWebhookEventSummaryAndPublicAddress(t *testing.T) {
	event := Event{Name: "security_alert", Fields: map[string]string{
		"source_ip": "192.0.2.1", "api_token": "hidden", "operator_password": "hidden",
		"client_secret": "hidden", "authorization": "hidden", "credential_id": "hidden",
	}}
	encoded, err := json.Marshal(webhookEvent(WebhookConfig{Role: "admin", Transport: "generic"}, Delivery{Event: event}))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), "hidden") || strings.Contains(string(encoded), "192.0.2.1") {
		t.Fatalf("webhook event sensitive fields = %s", encoded)
	}
	for _, ip := range []netip.Addr{netip.MustParseAddr("192.0.2.1"), netip.MustParseAddr("8.8.8.8")} {
		if !publicAddress(ip) {
			t.Errorf("public address rejected: %s", ip)
		}
	}
	for _, ip := range []netip.Addr{netip.MustParseAddr("100.64.0.1"), netip.MustParseAddr("169.254.1.1"), netip.MustParseAddr("::ffff:8.8.8.8"), netip.Addr{}} {
		if publicAddress(ip) {
			t.Errorf("non-public address accepted: %s", ip)
		}
	}
}

func TestWebhookDeliverySigningRetryAndErrors(t *testing.T) {
	secret := bytes.Repeat([]byte("s"), 32)
	failed := make(chan string, 1)
	transport, err := NewWebhookTransport(WebhookConfig{
		URL: "https://example.test/hook", Secret: secret,
		RetrySchedule: []time.Duration{0}, OnFailure: func(name string) { failed <- name },
	})
	if err != nil {
		t.Fatal(err)
	}
	if !transport.Available(context.Background()) || transport.Name() != "webhook" {
		t.Fatal("valid webhook transport is unavailable")
	}
	attempts := make(chan string, 2)
	attemptCount := 0
	transport.client = &http.Client{Transport: roundTripFunc(func(request *http.Request) (*http.Response, error) {
		attemptCount++
		body, err := io.ReadAll(request.Body)
		if err != nil {
			t.Errorf("read signed request: %v", err)
		}
		mac := hmac.New(sha256.New, secret)
		_, _ = mac.Write(body)
		want := "sha256=" + hex.EncodeToString(mac.Sum(nil))
		if request.Header.Get("X-Webhook-Signature") != want {
			t.Errorf("signature = %q, want %q", request.Header.Get("X-Webhook-Signature"), want)
		}
		if strings.Contains(string(body), "private-value") || request.Header.Get("X-Webhook-Event") != "test" || request.Header.Get("X-Webhook-Id") == "" || request.Header.Get("X-Webhook-Timestamp") == "" {
			t.Errorf("unsafe webhook payload or missing headers: %s", body)
		}
		status := http.StatusServiceUnavailable
		if request.Header.Get("X-Webhook-Timestamp") != "" {
			select {
			case attempts <- request.Header.Get("X-Webhook-ID"):
			default:
			}
		}
		if attemptCount == 2 {
			status = http.StatusNoContent
		}
		return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("")), Request: request}, nil
	})}
	if err := transport.Deliver(context.Background(), Delivery{Event: Event{Name: "test", Fields: map[string]string{"token": "private-value", "visible": "ok"}}}); err != nil {
		t.Fatalf("enqueue webhook delivery: %v", err)
	}
	firstID, secondID := "", ""
	for index := 0; index < 2; index++ {
		select {
		case id := <-attempts:
			if firstID == "" {
				firstID = id
			} else {
				secondID = id
			}
		case <-time.After(time.Second):
			t.Fatal("webhook retries did not run")
		}
	}
	if firstID == "" || firstID != secondID {
		t.Fatalf("delivery ID changed across retries: %q, %q", firstID, secondID)
	}
	transport.client = &http.Client{Transport: roundTripFunc(func(request *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusBadRequest, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("")), Request: request}, nil
	})}
	if err := transport.Deliver(context.Background(), Delivery{Event: Event{Name: "test"}}); err != nil {
		t.Fatalf("enqueue failed delivery: %v", err)
	}
	select {
	case <-failed:
	case <-time.After(time.Second):
		t.Fatal("exhausted webhook retries were not reported")
	}
	transport.Close()
	var unavailable *WebhookTransport
	if unavailable.Available(context.Background()) {
		t.Fatal("nil webhook transport is available")
	}
	if err := unavailable.Deliver(context.Background(), Delivery{}); !errors.Is(err, ErrUnsafeWebhook) {
		t.Fatalf("nil webhook delivery error = %v", err)
	}
}

func TestSMTPDefaultsTLSAndMailboxValidation(t *testing.T) {
	if _, err := NewSMTPTransport(SMTPConfig{Host: "mail.example.test", Port: 25}); !errors.Is(err, ErrSMTPUnavailable) {
		t.Fatalf("empty FQDN SMTP error = %v", err)
	}
	transport, err := NewSMTPTransport(SMTPConfig{Host: "mail.example.test", Port: 25, AppName: "Anime", FQDN: "example.test"})
	if err != nil {
		t.Fatal(err)
	}
	if transport.Config.TLS != "auto" || transport.Config.FromName != "Anime" || transport.Config.FromEmail != "no-reply@example.test" {
		t.Fatalf("SMTP defaults = %+v", transport.Config)
	}
	for _, input := range []SMTPConfig{
		{Host: "mail.example.test", Port: 0, FQDN: "example.test"},
		{Host: "mail.example.test", Port: 25, TLS: "unknown", FQDN: "example.test"},
	} {
		if _, err := NewSMTPTransport(input); err == nil {
			t.Errorf("invalid SMTP config accepted: %+v", input)
		}
	}
	private := []string{"10.0.0.1", "172.16.0.1", "192.168.0.1", "100.64.0.1", "127.0.0.1", "169.254.0.1", "::1", "fc00::1", "fe80::1"}
	for _, host := range private {
		transport.Config.Host = host
		if !transport.tlsConfig().InsecureSkipVerify {
			t.Errorf("private SMTP host %q did not use the configured private-host TLS policy", host)
		}
	}
	for _, host := range []string{"8.8.8.8", "mail.example.test"} {
		transport.Config.Host = host
		if transport.tlsConfig().InsecureSkipVerify {
			t.Errorf("SMTP host %q skipped certificate verification", host)
		}
	}
	for _, input := range []string{"ops@example.test", "Anime Ops <ops@example.test>"} {
		if _, err := parseMailbox(input); err != nil {
			t.Errorf("parseMailbox(%q): %v", input, err)
		}
	}
	for _, input := range []string{"", "bad", "ops@example.test\r\nBcc: victim@example.test"} {
		if _, err := parseMailbox(input); err == nil {
			t.Errorf("invalid mailbox accepted: %q", input)
		}
	}
}

func TestSMTPMessageEncodingAndHelpers(t *testing.T) {
	transport, err := NewSMTPTransport(SMTPConfig{Host: "mail.example.test", Port: 25, TLS: "none", FQDN: "example.test", FromName: "Anime Équipe", FromEmail: "anime@example.test"})
	if err != nil {
		t.Fatal(err)
	}
	message, err := transport.message(Delivery{Subject: "Prueba café", Text: "plain body", HTML: "<b>html body</b>", Recipients: []string{"ops@example.test"}}, "ops@example.test")
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := mail.ReadMessage(bytes.NewReader(message))
	if err != nil {
		t.Fatal(err)
	}
	decoder := new(mime.WordDecoder)
	for header, want := range map[string]string{"From": "Anime Équipe <anime@example.test>", "Subject": "Prueba café"} {
		got, err := decoder.DecodeHeader(parsed.Header.Get(header))
		if err != nil || got != want {
			t.Errorf("decoded %s = %q, %v; want %q", header, got, err, want)
		}
	}
	if len(wrapBase64(bytes.Repeat([]byte("a"), 90))) <= 76 {
		t.Fatal("base64 helper did not wrap long data")
	}
	var header strings.Builder
	if err := writeFoldedHeader(&header, "Subject", strings.Repeat("word ", 20)); err != nil || !strings.Contains(header.String(), "\r\n ") {
		t.Fatalf("folded header = %q, %v", header.String(), err)
	}
	for _, value := range []string{"", "bad\r\nBcc: victim@example.test", strings.Repeat("x", 1000)} {
		header.Reset()
		if err := writeFoldedHeader(&header, "Subject", value); err == nil {
			t.Errorf("invalid folded header accepted: %q", value[:min(len(value), 20)])
		}
	}
	for _, test := range []Delivery{
		{Subject: "", Text: "plain", HTML: "<p>html</p>"},
		{Subject: "ok", Text: "", HTML: "<p>html</p>"},
		{Subject: "ok", Text: "plain", HTML: ""},
	} {
		if _, err := transport.message(test, "ops@example.test"); err == nil {
			t.Errorf("incomplete SMTP message accepted: %+v", test)
		}
	}
}

func TestSMTPProbeDeliveryAndStartTLSRequirement(t *testing.T) {
	host, port, stop := startSMTPTestServer(t, false)
	defer stop()
	transport, err := NewSMTPTransport(SMTPConfig{Host: host, Port: port, TLS: "auto", FQDN: "example.test", FromEmail: "anime@example.test"})
	if err != nil {
		t.Fatal(err)
	}
	if err := transport.Probe(context.Background()); err != nil || !transport.Available(context.Background()) {
		t.Fatalf("plain SMTP probe = %v, available=%t", err, transport.Available(context.Background()))
	}
	if err := transport.Deliver(context.Background(), Delivery{Subject: "hello", Text: "plain", HTML: "<b>html</b>", Recipients: []string{"ops@example.test"}}); err != nil {
		t.Fatalf("SMTP delivery = %v", err)
	}
	noTLSHost, noTLSPort, stopNoTLS := startSMTPTestServer(t, false)
	defer stopNoTLS()
	strict, err := NewSMTPTransport(SMTPConfig{Host: noTLSHost, Port: noTLSPort, TLS: "starttls", FQDN: "example.test"})
	if err != nil {
		t.Fatal(err)
	}
	if err := strict.Probe(context.Background()); err == nil || !strings.Contains(err.Error(), "STARTTLS") {
		t.Fatalf("STARTTLS probe without extension = %v", err)
	}
	plainCredentials, err := NewSMTPTransport(SMTPConfig{Host: noTLSHost, Port: noTLSPort, TLS: "auto", Username: "user", Password: "password", FQDN: "example.test"})
	if err != nil {
		t.Fatal(err)
	}
	if err := plainCredentials.Probe(context.Background()); err == nil || !strings.Contains(err.Error(), "require TLS") {
		t.Fatalf("credentialed plain SMTP probe = %v", err)
	}
	if err := plainCredentials.Deliver(context.Background(), Delivery{}); !errors.Is(err, ErrSMTPUnavailable) {
		t.Fatalf("unavailable SMTP delivery = %v", err)
	}
	tlsHost, tlsPort, stopTLS := startSMTPTestServer(t, true)
	defer stopTLS()
	automaticTLS, err := NewSMTPTransport(SMTPConfig{Host: tlsHost, Port: tlsPort, TLS: "auto", FQDN: "example.test"})
	if err != nil {
		t.Fatal(err)
	}
	if err := automaticTLS.Probe(context.Background()); err != nil {
		t.Fatalf("automatic STARTTLS probe = %v", err)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(request *http.Request) (*http.Response, error) { return f(request) }

func startSMTPTestServer(t *testing.T, startTLS bool) (string, int, func()) {
	t.Helper()
	var certificate tls.Certificate
	if startTLS {
		tlsServer := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
		certificate = tlsServer.TLS.Certificates[0]
		tlsServer.Close()
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := listener.Addr().(*net.TCPAddr)
	ready := make(chan struct{})
	go func() {
		defer close(ready)
		for {
			connection, err := listener.Accept()
			if err != nil {
				return
			}
			func() {
				defer func() { _ = connection.Close() }()
				reader := bufio.NewReader(connection)
				_, _ = io.WriteString(connection, "220 mail.example.test ESMTP\r\n")
				for {
					line, readErr := reader.ReadString('\n')
					if readErr != nil {
						return
					}
					command := strings.TrimSpace(line)
					switch {
					case strings.HasPrefix(command, "EHLO "):
						if startTLS {
							_, _ = io.WriteString(connection, "250-mail.example.test\r\n250 STARTTLS\r\n")
						} else {
							_, _ = io.WriteString(connection, "250 mail.example.test\r\n")
						}
					case command == "STARTTLS" && startTLS:
						_, _ = io.WriteString(connection, "220 begin TLS\r\n")
						tlsConnection := tls.Server(connection, &tls.Config{Certificates: []tls.Certificate{certificate}, MinVersion: tls.VersionTLS12})
						if handshakeErr := tlsConnection.Handshake(); handshakeErr != nil {
							return
						}
						connection = tlsConnection
						reader = bufio.NewReader(connection)
					case strings.HasPrefix(command, "MAIL FROM:") || strings.HasPrefix(command, "RCPT TO:"):
						_, _ = io.WriteString(connection, "250 accepted\r\n")
					case command == "DATA":
						_, _ = io.WriteString(connection, "354 send data\r\n")
						for {
							dataLine, readErr := reader.ReadString('\n')
							if readErr != nil || strings.TrimSpace(dataLine) == "." {
								break
							}
						}
						_, _ = io.WriteString(connection, "250 queued\r\n")
					case command == "QUIT":
						_, _ = io.WriteString(connection, "221 goodbye\r\n")
						return
					default:
						_, _ = io.WriteString(connection, "502 unsupported\r\n")
					}
				}
			}()
		}
	}()
	stop := func() {
		_ = listener.Close()
		select {
		case <-ready:
		case <-time.After(time.Second):
			t.Error("SMTP test server did not stop")
		}
	}
	return "127.0.0.1", address.Port, stop
}

func writeTemplate(t *testing.T, path, value string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(value), 0600); err != nil {
		t.Fatal(err)
	}
}

type testTransport struct{ name string }

func (t testTransport) Name() string                          { return t.name }
func (testTransport) Available(context.Context) bool          { return true }
func (testTransport) Deliver(context.Context, Delivery) error { return nil }

type recordingTransport struct {
	name       string
	available  bool
	deliveries int
}

func (t *recordingTransport) Name() string                            { return t.name }
func (t *recordingTransport) Available(context.Context) bool          { return t.available }
func (t *recordingTransport) Deliver(context.Context, Delivery) error { t.deliveries++; return nil }
