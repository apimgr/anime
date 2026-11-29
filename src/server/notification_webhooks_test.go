package server

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/apimgr/anime/src/config"
	notifications "github.com/apimgr/anime/src/notify"
)

type webhookRecorder struct {
	name     string
	delivery notifications.Delivery
}

func (w *webhookRecorder) Name() string                   { return w.name }
func (w *webhookRecorder) Available(context.Context) bool { return true }
func (w *webhookRecorder) Deliver(_ context.Context, delivery notifications.Delivery) error {
	w.delivery = delivery
	return nil
}

func TestSecurityWebhookSummaryFallsBackToAdmin(t *testing.T) {
	recorder := &webhookRecorder{name: "admin.generic"}
	registry := notifications.NewRegistry()
	if err := registry.Register(recorder); err != nil {
		t.Fatal(err)
	}
	server := &Server{cfg: &config.Config{}}
	server.cfg.Server.Contact.Admin.Webhooks.URLs = map[string]string{"generic": "https://hooks.example.test/admin"}
	server.notificationDispatcher = &notifications.Dispatcher{Registry: registry}
	if err := server.sendSecurityWebhookSummary("sec_123", "high", "api\nservice"); err != nil {
		t.Fatal(err)
	}
	if recorder.delivery.Event.Name != "security.report_received" || recorder.delivery.Event.Fields["tracking_id"] != "sec_123" {
		t.Fatalf("security summary delivery = %+v", recorder.delivery)
	}
	if !strings.Contains(recorder.delivery.Text, "--maintenance security export sec_123") || strings.Contains(recorder.delivery.Text, "report body") {
		t.Fatalf("security summary contains incorrect content: %q", recorder.delivery.Text)
	}
	if got := recorder.delivery.Event.Fields["component"]; got != "apiservice" {
		t.Fatalf("security webhook component = %q, want sanitized value", got)
	}
}

func TestContactWebhookSummaryUsesGeneralFallbackAndOmitsSenderData(t *testing.T) {
	recorder := &webhookRecorder{name: "general.discord"}
	registry := notifications.NewRegistry()
	if err := registry.Register(recorder); err != nil {
		t.Fatal(err)
	}
	server := &Server{cfg: &config.Config{}}
	server.cfg.Server.Contact.General.Webhooks.URLs = map[string]string{"discord": "https://hooks.example.test/general"}
	server.notificationDispatcher = &notifications.Dispatcher{Registry: registry}
	if err := server.sendContactWebhookSummary("abuse"); err != nil {
		t.Fatal(err)
	}
	if recorder.delivery.Event.Name != "contact.abuse_received" {
		t.Fatalf("contact event = %q", recorder.delivery.Event.Name)
	}
	for _, privateValue := range []string{"sender@example.test", "private report text"} {
		if strings.Contains(recorder.delivery.Text, privateValue) || strings.Contains(recorder.delivery.Subject, privateValue) {
			t.Fatalf("webhook summary exposed %q", privateValue)
		}
	}
	if recorder.delivery.Event.OccurredAt.After(time.Now()) || recorder.delivery.Event.OccurredAt.IsZero() {
		t.Fatalf("event timestamp is not populated: %v", recorder.delivery.Event.OccurredAt)
	}
}
