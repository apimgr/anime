package server

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	notifications "github.com/apimgr/anime/src/notify"
)

func (s *Server) sendContactWebhookSummary(kind string) error {
	roles := []string{"general", "admin"}
	switch kind {
	case "security":
		roles = []string{"security", "admin"}
	case "abuse", "dmca":
		roles = []string{"abuse", "general", "admin"}
	case "privacy":
		roles = []string{"general", "admin"}
	}
	return s.sendWebhookSummary(roles, "contact."+kind+"_received", "New "+kind+" report", "A report was received. Review it through the configured secure delivery channel.", "info", "")
}

func (s *Server) sendSecurityWebhookSummary(trackingID, severity, component string) error {
	roles := []string{"security", "admin"}
	return s.sendWebhookSummary(roles, "security.report_received", "Security report received", "A security report is stored encrypted. Retrieve its encrypted notification with: anime --maintenance security export "+trackingID, severity, trackingID, sanitizeReportValue(component))
}

func (s *Server) sendWebhookSummary(roles []string, event, subject, body, severity string, summaryFields ...string) error {
	roleConfigs := map[string]struct {
		urls map[string]string
	}{
		"admin":    {s.cfg.Server.Contact.Admin.Webhooks.URLs},
		"security": {s.cfg.Server.Contact.Security.Webhooks.URLs},
		"abuse":    {s.cfg.Server.Contact.Abuse.Webhooks.URLs},
		"general":  {s.cfg.Server.Contact.General.Webhooks.URLs},
	}
	transports := make(map[string]bool)
	for _, role := range roles {
		for name := range roleConfigs[role].urls {
			transports[name] = true
		}
	}
	var failures []string
	configured := 0
	for name := range transports {
		var selectedRole, endpoint string
		for _, role := range roles {
			settings := roleConfigs[role]
			if endpoint = strings.TrimSpace(settings.urls[name]); endpoint != "" {
				selectedRole = role
				configured++
				break
			}
		}
		if selectedRole == "" {
			continue
		}
		if s.notificationDispatcher == nil {
			s.configureNotificationDispatcher()
		}
		transport, ok := s.notificationDispatcher.Registry.Get(selectedRole + "." + name)
		if !ok {
			failures = append(failures, selectedRole+"."+name)
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		delivery := notifications.Delivery{Event: notifications.Event{Name: event, Severity: severity, Message: body, OccurredAt: time.Now().UTC(), Fields: map[string]string{}}, Subject: subject, Text: body}
		if len(summaryFields) > 0 && summaryFields[0] != "" {
			delivery.Event.Fields["tracking_id"] = summaryFields[0]
		}
		if len(summaryFields) > 1 && summaryFields[1] != "" {
			delivery.Event.Fields["component"] = summaryFields[1]
		}
		if err := transport.Deliver(ctx, delivery); err != nil {
			failures = append(failures, selectedRole+"."+name)
		}
		cancel()
	}
	if configured == 0 {
		return errors.New("no webhook is configured for this role")
	}
	if len(failures) > 0 {
		for _, key := range failures {
			s.logWebhookFailure(key)
		}
		return fmt.Errorf("webhook notification delivery failed")
	}
	return nil
}

func (s *Server) logWebhookFailure(key string) {
	now := time.Now()
	s.webhookFailureMu.Lock()
	defer s.webhookFailureMu.Unlock()
	if s.webhookFailureLogged == nil {
		s.webhookFailureLogged = make(map[string]time.Time)
	}
	if previous := s.webhookFailureLogged[key]; !previous.IsZero() && now.Sub(previous) < time.Minute {
		return
	}
	s.webhookFailureLogged[key] = now
	log.Printf("notify.webhook_failed role_transport=%q", key)
}
