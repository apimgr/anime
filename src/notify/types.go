// Package notify dispatches operator events to configured transports.
// Webhook retries use a bounded in-memory queue with no delivery history.
package notify

import (
	"context"
	"time"
)

// Event describes one operator notification. Fields are copied and redacted
// before delivery so transports cannot mutate data seen by other transports.
type Event struct {
	Name         string            `json:"event"`
	Severity     string            `json:"severity"`
	Message      string            `json:"message"`
	OccurredAt   time.Time         `json:"occurred_at"`
	ExecutionID  string            `json:"execution_id,omitempty"`
	Template     string            `json:"template,omitempty"`
	Language     string            `json:"language,omitempty"`
	Fields       map[string]string `json:"fields,omitempty"`
	SkipWebhooks bool              `json:"-"`
}

// Delivery is the transport-ready representation of an event.
type Delivery struct {
	Event      Event
	Subject    string
	Text       string
	HTML       string
	Recipients []string
}

// Transport is a named notification delivery plugin.
type Transport interface {
	Name() string
	Available(context.Context) bool
	Deliver(context.Context, Delivery) error
}

// Logger is the narrow structured logging interface required by Dispatcher.
type Logger interface {
	Log(level, message string, fields map[string]any)
}
