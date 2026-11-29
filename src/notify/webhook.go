package notify

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// WebhookConfig controls one HTTPS endpoint. Private destinations require an
// explicit opt-in because webhook URLs otherwise create an SSRF boundary.
type WebhookConfig struct {
	URL            string
	Secret         []byte
	Role           string
	Transport      string
	ProjectName    string
	AppName        string
	ProjectVersion string
	AppURL         string
	Timeout        time.Duration
	RetrySchedule  []time.Duration
	OnFailure      func(string)
	AllowPrivate   bool
}

// WebhookTransport delivers signed JSON over HTTPS with bounded retries.
type WebhookTransport struct {
	Config WebhookConfig
	client *http.Client
	secret []byte
	queue  chan queuedWebhook
	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{}
}

type queuedWebhook struct {
	delivery Delivery
	body     []byte
	id       string
}

// NewWebhookTransport validates and constructs an SSRF-resistant webhook.
func NewWebhookTransport(config WebhookConfig) (*WebhookTransport, error) {
	u, err := url.Parse(config.URL)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
		return nil, ErrUnsafeWebhook
	}
	if len(config.Secret) < 32 {
		return nil, ErrWeakWebhookSecret
	}
	if config.Timeout <= 0 {
		config.Timeout = 10 * time.Second
	}
	if len(config.RetrySchedule) == 0 {
		config.RetrySchedule = []time.Duration{time.Minute, 5 * time.Minute, 15 * time.Minute, time.Hour, 6 * time.Hour, 24 * time.Hour}
	} else if len(config.RetrySchedule) > 6 {
		return nil, ErrInvalidWebhookRetrySchedule
	}
	for _, delay := range config.RetrySchedule {
		if delay < 0 {
			return nil, ErrInvalidWebhookRetrySchedule
		}
	}
	transport := &http.Transport{
		Proxy:                 nil,
		TLSHandshakeTimeout:   config.Timeout,
		ResponseHeaderTimeout: config.Timeout,
		DialContext:           safeWebhookDial(config.AllowPrivate),
	}
	client := &http.Client{Transport: transport, Timeout: config.Timeout, CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }}
	ctx, cancel := context.WithCancel(context.Background())
	webhook := &WebhookTransport{Config: config, client: client, secret: append([]byte(nil), config.Secret...), queue: make(chan queuedWebhook, 100), ctx: ctx, cancel: cancel, done: make(chan struct{})}
	go webhook.runQueue()
	return webhook, nil
}

func (w *WebhookTransport) Name() string {
	if w == nil || w.Config.Role == "" || w.Config.Transport == "" {
		return "webhook"
	}
	return strings.ToLower(w.Config.Role + "." + w.Config.Transport)
}
func (w *WebhookTransport) Available(context.Context) bool { return w != nil && w.client != nil }

// Deliver queues one event for background delivery and retries.
func (w *WebhookTransport) Deliver(ctx context.Context, delivery Delivery) error {
	if !w.Available(ctx) {
		return ErrUnsafeWebhook
	}
	body, err := json.Marshal(webhookEvent(w.Config, delivery))
	if err != nil {
		return fmt.Errorf("encode webhook event")
	}
	idBytes := make([]byte, 16)
	if _, err := rand.Read(idBytes); err != nil {
		return fmt.Errorf("create webhook delivery id")
	}
	item := queuedWebhook{delivery: cloneEventDelivery(delivery), body: body, id: formatUUIDv7(idBytes, time.Now())}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-w.ctx.Done():
		return ErrUnsafeWebhook
	case w.queue <- item:
		return nil
	default:
		return ErrWebhookQueueFull
	}
}

func (w *WebhookTransport) runQueue() {
	defer close(w.done)
	for {
		select {
		case <-w.ctx.Done():
			return
		case item := <-w.queue:
			var err error
			for attempt := 0; attempt <= len(w.Config.RetrySchedule); attempt++ {
				if err = w.deliverAttempt(item); err == nil {
					break
				}
				if attempt == len(w.Config.RetrySchedule) {
					if w.Config.OnFailure != nil {
						w.Config.OnFailure(w.Name())
					}
					break
				}
				timer := time.NewTimer(w.Config.RetrySchedule[attempt])
				select {
				case <-w.ctx.Done():
					timer.Stop()
					return
				case <-timer.C:
				}
			}
		}
	}
}

func (w *WebhookTransport) deliverAttempt(item queuedWebhook) error {
	destination, contentType, payload, err := webhookRequest(w.Config, item.delivery, item.body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(w.ctx, http.MethodPost, destination, bytes.NewReader(payload))
	if err != nil {
		return ErrUnsafeWebhook
	}
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("X-Webhook-Signature", "sha256="+webhookSignature(w.secret, payload))
	req.Header.Set("X-Webhook-Timestamp", strconv.FormatInt(time.Now().Unix(), 10))
	req.Header.Set("X-Webhook-ID", item.id)
	req.Header.Set("X-Webhook-Event", item.delivery.Event.Name)
	req.Header.Set("User-Agent", fmt.Sprintf("%s/%s (+%s)", w.Config.ProjectName, w.Config.ProjectVersion, w.Config.AppURL))
	response, err := w.client.Do(req)
	if err != nil {
		return fmt.Errorf("webhook request failed")
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 4096))
	_ = response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return fmt.Errorf("webhook returned HTTP %d", response.StatusCode)
	}
	return nil
}

func cloneEventDelivery(delivery Delivery) Delivery {
	delivery.Event = cloneEvent(delivery.Event)
	delivery.Recipients = append([]string(nil), delivery.Recipients...)
	return delivery
}

// Close releases idle HTTP connections owned by this transport.
func (w *WebhookTransport) Close() {
	if w != nil && w.client != nil {
		w.cancel()
		w.client.CloseIdleConnections()
		<-w.done
	}
}

func webhookSignature(secret, body []byte) string {
	mac := hmac.New(sha256.New, secret)
	mac.Write(body)
	return hex.EncodeToString(mac.Sum(nil))
}

func webhookEvent(config WebhookConfig, delivery Delivery) map[string]any {
	event := delivery.Event
	severity := webhookSeverity(event.Severity)
	payload := map[string]any{
		"role": config.Role, "event": event.Name, "subject": delivery.Subject,
		"body": delivery.Text, "severity": severity,
		"timestamp":    event.OccurredAt.UTC().Truncate(time.Second).Format("2006-01-02T15:04:05Z"),
		"project_name": config.ProjectName, "project_version": config.ProjectVersion, "app_url": config.AppURL,
	}
	if trackingID := event.Fields["tracking_id"]; trackingID != "" {
		payload["tracking_id"] = trackingID
	}
	if component := event.Fields["component"]; component != "" {
		payload["component"] = component
	}
	if payload["subject"] == "" {
		payload["subject"] = event.Message
	}
	if payload["body"] == "" {
		payload["body"] = event.Message
	}
	return payload
}

func webhookSeverity(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "warn", "warning", "medium":
		return "warning"
	case "error", "critical", "fatal", "high":
		return "critical"
	default:
		return "info"
	}
}

func webhookRequest(config WebhookConfig, delivery Delivery, generic []byte) (string, string, []byte, error) {
	u, err := url.Parse(config.URL)
	if err != nil {
		return "", "", nil, ErrUnsafeWebhook
	}
	var payload []byte
	contentType := "application/json"
	switch strings.ToLower(config.Transport) {
	case "telegram":
		query := u.Query()
		query.Set("text", delivery.Subject+"\n"+delivery.Text)
		u.RawQuery = query.Encode()
		payload = []byte{}
	case "discord":
		payload, err = json.Marshal(map[string]string{"content": delivery.Subject + "\n" + delivery.Text, "username": config.AppName})
	case "slack", "mattermost":
		payload, err = json.Marshal(map[string]string{"text": delivery.Subject + "\n" + delivery.Text})
	case "pushover":
		query := u.Query()
		values := url.Values{}
		values.Set("user", query.Get("user"))
		values.Set("token", query.Get("token"))
		values.Set("title", delivery.Subject)
		values.Set("message", delivery.Text)
		priority := "0"
		if webhookSeverity(delivery.Event.Severity) == "critical" {
			priority = "1"
		}
		values.Set("priority", priority)
		query.Del("user")
		query.Del("token")
		u.RawQuery = query.Encode()
		contentType = "application/x-www-form-urlencoded"
		payload = []byte(values.Encode())
	case "gotify":
		query := u.Query()
		token := query.Get("token")
		query.Del("token")
		u.Path = strings.TrimRight(u.Path, "/") + "/message"
		query.Set("token", token)
		u.RawQuery = query.Encode()
		priority := 2
		switch webhookSeverity(delivery.Event.Severity) {
		case "warning":
			priority = 5
		case "critical":
			priority = 8
		}
		payload, err = json.Marshal(map[string]any{"title": delivery.Subject, "message": delivery.Text, "priority": priority})
	default:
		payload = generic
	}
	if err != nil {
		return "", "", nil, fmt.Errorf("encode webhook request")
	}
	return u.String(), contentType, payload, nil
}

func formatUUIDv7(random []byte, now time.Time) string {
	value := append([]byte(nil), random...)
	millis := uint64(now.UnixMilli())
	for index := 5; index >= 0; index-- {
		value[index] = byte(millis)
		millis >>= 8
	}
	value[6] = (value[6] & 0x0f) | 0x70
	value[8] = (value[8] & 0x3f) | 0x80
	encoded := hex.EncodeToString(value)
	return encoded[:8] + "-" + encoded[8:12] + "-" + encoded[12:16] + "-" + encoded[16:20] + "-" + encoded[20:]
}

func safeWebhookDial(allowPrivate bool) func(context.Context, string, string) (net.Conn, error) {
	dialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(address)
		if err != nil {
			return nil, ErrUnsafeWebhook
		}
		ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		if err != nil || len(ips) == 0 {
			return nil, ErrUnsafeWebhook
		}
		for _, ip := range ips {
			if !ip.IsValid() || ip.IsUnspecified() || ip.IsLoopback() || ip.IsMulticast() || ip.IsLinkLocalMulticast() {
				return nil, ErrUnsafeWebhook
			}
			if !allowPrivate && !publicAddress(ip) {
				return nil, ErrUnsafeWebhook
			}
		}
		var lastErr error
		for _, ip := range ips {
			conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
			if err == nil {
				return conn, nil
			}
			lastErr = err
		}
		return nil, lastErr
	}
}

func publicAddress(ip netip.Addr) bool {
	if !ip.IsValid() || !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsMulticast() || ip.IsUnspecified() || ip.Is4In6() {
		return false
	}
	if ip.Is4() && netip.MustParsePrefix("100.64.0.0/10").Contains(ip) {
		return false
	}
	return true
}
