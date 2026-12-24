package server

import (
	"context"
	"encoding/base64"
	"fmt"
	"log"
	"sort"
	"strings"
	"time"

	"github.com/apimgr/anime/src/config"
	"github.com/apimgr/anime/src/logging"
	notifications "github.com/apimgr/anime/src/notify"
)

type operatorEventLogger struct{}

func (operatorEventLogger) Log(level, message string, fields map[string]any) {
	keys := make([]string, 0, len(fields))
	for key := range fields {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	var attributes strings.Builder
	for _, key := range keys {
		fmt.Fprintf(&attributes, " %s=%q", key, fmt.Sprint(fields[key]))
	}
	log.Printf("operator_event level=%s message=%q%s", level, message, attributes.String())
}

func (s *Server) configureNotificationDispatcher() {
	registry := notifications.NewRegistry()
	if s.emailTransport != nil {
		if err := registry.Register(s.emailTransport); err != nil {
			log.Printf("email.transport_register_failed")
		}
	}
	webhookEnabled := make(map[string]bool)
	webhookEvents := make(map[string]map[string]bool)
	for _, role := range []struct {
		name string
		cfg  *config.ContactWebhooksConfig
	}{
		{name: "admin", cfg: &s.cfg.Server.Contact.Admin.Webhooks},
		{name: "security", cfg: &s.cfg.Server.Contact.Security.Webhooks},
		{name: "abuse", cfg: &s.cfg.Server.Contact.Abuse.Webhooks},
		{name: "general", cfg: &s.cfg.Server.Contact.General.Webhooks},
	} {
		for name, endpoint := range role.cfg.URLs {
			secret, err := base64.RawURLEncoding.DecodeString(role.cfg.Secrets[name])
			if err != nil || len(secret) != 32 {
				log.Printf("notification.webhook_config_invalid role=%s transport=%s", role.name, name)
				continue
			}
			transport, err := notifications.NewWebhookTransport(notifications.WebhookConfig{URL: endpoint, Secret: secret, Role: role.name, Transport: name, ProjectName: "anime", AppName: s.notificationAppName(), ProjectVersion: Version, AppURL: s.notificationAppURL(), OnFailure: s.logWebhookFailure})
			if err != nil {
				log.Printf("notification.webhook_config_invalid role=%s transport=%s", role.name, name)
				continue
			}
			if err := registry.Register(transport); err != nil {
				transport.Close()
				log.Printf("notification.webhook_register_failed role=%s transport=%s", role.name, name)
				continue
			}
			if role.name == "admin" {
				webhookEnabled[transport.Name()] = true
				webhookEvents[transport.Name()] = map[string]bool{"*": true}
			}
		}
	}
	s.notificationRegistries = append(s.notificationRegistries, registry)
	recipients := []string(nil)
	if address := strings.TrimSpace(s.cfg.Server.Contact.Admin.Email); address != "" {
		recipients = append(recipients, address)
	}
	s.notificationDispatcher = &notifications.Dispatcher{
		Registry:    registry,
		Logger:      operatorEventLogger{},
		Preferences: notifications.Preferences{EmailConfigured: s.smtpAvailable, EmailEvents: s.cfg.Server.Notifications.Email.Events, EmailRecipients: recipients, Transports: webhookEnabled, TransportEvents: webhookEvents},
		Templates:   s.emailTemplates,
		Language:    s.cfg.Server.I18n.DefaultLanguage,
	}
}

func (s *Server) notificationAppName() string {
	if s.cfg != nil {
		if value := strings.TrimSpace(s.cfg.Server.Branding.Title); value != "" {
			return value
		}
	}
	return "anime"
}

func (s *Server) notificationAppURL() string {
	values := []string{OfficialSite}
	if s.cfg != nil {
		values = append(values, s.cfg.Server.BaseURL)
	}
	for _, value := range values {
		if value = strings.TrimRight(strings.TrimSpace(value), "/"); value != "" {
			return value
		}
	}
	if s.cfg != nil {
		if value := strings.TrimSpace(s.cfg.Server.FQDN); value != "" {
			return "https://" + value
		}
	}
	return ""
}

// SendOperatorEvent records an operator event and sends enabled notifications.
func (s *Server) SendOperatorEvent(name, severity, message, executionID string, fields map[string]string) error {
	return s.sendOperatorEvent(name, severity, message, executionID, fields, false)
}

func (s *Server) sendOperatorEventWithoutWebhooks(name, severity, message, executionID string, fields map[string]string) error {
	return s.sendOperatorEvent(name, severity, message, executionID, fields, true)
}

func (s *Server) sendOperatorEvent(name, severity, message, executionID string, fields map[string]string, skipWebhooks bool) error {
	if name != "startup" {
		actor := logging.AuditActor{Type: "system"}
		if ip := strings.TrimSpace(fields["ip"]); ip != "" {
			actor = logging.AuditActor{Type: "anonymous", IP: ip}
		}
		category := "server"
		lowerName := strings.ToLower(name)
		switch {
		case strings.Contains(lowerName, "security"), strings.Contains(lowerName, "blocklist"), strings.Contains(lowerName, "rate_limit"):
			category = "security"
		case strings.Contains(lowerName, "backup"):
			category = "backup"
		case strings.Contains(lowerName, "token"), strings.Contains(lowerName, "auth"):
			category = "authentication"
		}
		level := strings.ToLower(severity)
		if level != "warn" && level != "error" && level != "critical" {
			level = "info"
		}
		result := "success"
		if strings.Contains(lowerName, "failed") || strings.Contains(lowerName, "failure") || strings.Contains(lowerName, "error") || strings.Contains(lowerName, "blocked") || strings.Contains(lowerName, "rate_limit") || lowerName == "security_alert" || lowerName == "disk_low" {
			result = "failure"
		}
		attributes := make(map[string]any, len(fields))
		userAgent := fields["user_agent"]
		for key, value := range fields {
			if key == "user_agent" {
				continue
			}
			attributes[key] = value
		}
		auditEvent := name
		switch name {
		case "maintenance_entered":
			auditEvent = "server.maintenance_entered"
		case "maintenance_recovered":
			auditEvent = "server.maintenance_exited"
		case "self_healing_exhausted":
			auditEvent = "server.self_healing_exhausted"
		}
		_ = logging.RecordAudit(logging.AuditRecord{Event: auditEvent, Category: category, Severity: level, Actor: actor, Target: map[string]any{"type": "event", "id": executionID}, Details: attributes, Result: result, UserAgent: userAgent})
	}
	if s.cfg != nil && ((name == "maintenance_entered" && !s.cfg.Server.Maintenance.Notify.OnEnter) || (name == "maintenance_recovered" && !s.cfg.Server.Maintenance.Notify.OnExit)) {
		return nil
	}
	if s.notificationDispatcher == nil {
		s.configureNotificationDispatcher()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return s.notificationDispatcher.Dispatch(ctx, notifications.Event{Name: name, Severity: severity, Message: message, ExecutionID: executionID, Fields: fields, OccurredAt: time.Now().UTC(), SkipWebhooks: skipWebhooks})
}
