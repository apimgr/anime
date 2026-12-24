package notify

import "strings"

// Preferences is operator-owned configuration. It is deliberately not stored
// as user state and has no persistence or history of its own.
type Preferences struct {
	EmailConfigured bool
	EmailEvents     map[string]bool
	EmailRecipients []string
	Transports      map[string]bool
	TransportEvents map[string]map[string]bool
}

var defaultEmailEvents = map[string]bool{
	"startup": false, "shutdown": false, "backup_complete": false,
	"backup_failed": true, "ssl_expiring": true, "ssl_renewed": false,
	"ssl_renewal_failed": true, "security_alert": true,
	"scheduler_error": true, "update_available": false,
	"update_installed": true, "update_failed": true, "update_staged": true,
	"database_error": true, "disk_low": true,
	"maintenance_entered": true, "self_healing_exhausted": true, "maintenance_recovered": true,
}

// EmailEnabled reports whether the configured per-event switch allows email.
func (p Preferences) EmailEnabled(event string) bool {
	if !p.EmailConfigured || len(p.EmailRecipients) == 0 {
		return false
	}
	if enabled, explicit := p.EmailEvents[event]; explicit {
		return enabled
	}
	return defaultEmailEvents[event]
}

// TransportEnabled reports whether an optional non-email transport is enabled.
// An absent entry is disabled so adding a plugin never silently sends data.
func (p Preferences) TransportEnabled(name string) bool {
	return p.Transports[strings.ToLower(name)]
}

// TransportEventEnabled requires both the transport and its explicit event
// switch, preventing an enabled webhook from receiving all event details.
func (p Preferences) TransportEventEnabled(name, event string) bool {
	if !p.TransportEnabled(name) {
		return false
	}
	events := p.TransportEvents[strings.ToLower(name)]
	if enabled, exists := events[event]; exists {
		return enabled
	}
	return events["*"]
}
