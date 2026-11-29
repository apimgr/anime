package notify

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// Dispatcher logs every operator event and delivers only to enabled,
// available transports. Webhook transports enqueue work for background retries.
type Dispatcher struct {
	Registry    *Registry
	Logger      Logger
	Preferences Preferences
	Templates   *TemplateStore
	Language    string
}

// Dispatch logs an event once and delivers to configured transports.
func (d *Dispatcher) Dispatch(ctx context.Context, event Event) error {
	return d.dispatch(ctx, event, false)
}

// DispatchBatch applies PART 17's same-execution email suppression rules while
// keeping each operator event in logs and any enabled non-email transports.
func (d *Dispatcher) DispatchBatch(ctx context.Context, events []Event) error {
	dedicatedFailures := make(map[string]bool)
	for _, event := range events {
		if event.ExecutionID != "" && (event.Name == "backup_failed" || event.Name == "ssl_renewal_failed") {
			dedicatedFailures[event.ExecutionID] = true
		}
	}
	var errs []string
	for _, event := range events {
		suppressEmail := event.Name == "scheduler_error" && event.ExecutionID != "" && dedicatedFailures[event.ExecutionID]
		if err := d.dispatch(ctx, event, suppressEmail); err != nil {
			errs = append(errs, err.Error())
		}
	}
	if len(errs) != 0 {
		return fmt.Errorf("%s", strings.Join(errs, "; "))
	}
	return nil
}

func (d *Dispatcher) dispatch(ctx context.Context, event Event, suppressDelivery bool) error {
	if strings.TrimSpace(event.Name) == "" || strings.TrimSpace(event.Severity) == "" {
		return ErrInvalidEvent
	}
	if event.OccurredAt.IsZero() {
		event.OccurredAt = time.Now().UTC()
	}
	if d.Logger != nil {
		d.Logger.Log(event.Severity, event.Message, safeLogFields(event))
	}
	if d.Registry == nil {
		return nil
	}
	if suppressDelivery {
		return nil
	}
	var failures []string
	if d.Preferences.EmailEnabled(event.Name) {
		if transport, ok := d.Registry.Get("email"); ok && transport.Available(ctx) {
			delivery, err := d.renderEmail(event)
			if err == nil {
				for _, recipient := range d.Preferences.EmailRecipients {
					delivery.Recipients = []string{recipient}
					if err := transport.Deliver(ctx, delivery); err != nil {
						failures = append(failures, "email delivery failed")
						break
					}
				}
			} else {
				failures = append(failures, "email template rendering failed")
			}
		}
	}
	for _, name := range d.Registry.Names() {
		if name == "email" || event.SkipWebhooks || !d.Preferences.TransportEventEnabled(name, event.Name) {
			continue
		}
		transport, _ := d.Registry.Get(name)
		if !transport.Available(ctx) {
			continue
		}
		if err := transport.Deliver(ctx, Delivery{Event: cloneEvent(event), Subject: event.Message, Text: event.Message}); err != nil {
			failures = append(failures, fmt.Sprintf("%s delivery failed", name))
		}
	}
	if len(failures) > 0 {
		return fmt.Errorf("%s", strings.Join(failures, "; "))
	}
	return nil
}

func (d *Dispatcher) renderEmail(event Event) (Delivery, error) {
	if d.Templates == nil {
		return Delivery{}, ErrInvalidTemplate
	}
	name := event.Template
	if name == "" {
		name = event.Name
	}
	data := make(map[string]string, len(event.Fields)+4)
	for key, value := range event.Fields {
		data[key] = value
	}
	data["event"], data["message"] = event.Name, event.Message
	data["timestamp"], data["language"] = event.OccurredAt.Format(time.RFC3339), event.Language
	if data["language"] == "" {
		data["language"] = d.Language
	}
	subject, body, err := d.Templates.Render(name, data)
	if err != nil {
		return Delivery{}, err
	}
	return Delivery{Event: cloneEvent(event), Subject: subject, Text: body, HTML: "<pre>" + htmlEscape(body) + "</pre>"}, nil
}

func cloneEvent(e Event) Event {
	fields := make(map[string]string, len(e.Fields))
	for k, v := range e.Fields {
		fields[k] = v
	}
	e.Fields = fields
	return e
}

func safeLogFields(event Event) map[string]any {
	fields := map[string]any{"event": event.Name, "execution_id": event.ExecutionID}
	for key, value := range event.Fields {
		lower := strings.ToLower(key)
		if strings.Contains(lower, "password") || strings.Contains(lower, "secret") || strings.Contains(lower, "token") || strings.Contains(lower, "authorization") {
			continue
		}
		fields[key] = value
	}
	return fields
}

func htmlEscape(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", "\"", "&#34;", "'", "&#39;").Replace(s)
}
