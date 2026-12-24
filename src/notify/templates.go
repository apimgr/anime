package notify

import (
	"bufio"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

type emailTemplate struct{ subject, body string }

// EmailTranslator resolves catalog keys and interpolates values before the
// plain substitution pass. The server adapts common/i18n.TranslateFormat.
type EmailTranslator func(language, key string, values map[string]string) string

var variablePattern = regexp.MustCompile(`\{([a-zA-Z_][a-zA-Z0-9_]*)\}`)

var globalVariables = map[string]struct{}{
	"app_name": {}, "app_url": {}, "fqdn": {}, "onion_url": {}, "onion_address": {},
	"i2p_url": {}, "i2p_address": {}, "notification_reply_to": {}, "timestamp": {}, "year": {},
}

var templateVariables = map[string][]string{
	"security_alert":         {"event", "ip", "details"},
	"backup_complete":        {"filename", "size"},
	"backup_failed":          {"filename", "size", "error"},
	"ssl_expiring":           {"expires_in", "expiry_date"},
	"ssl_renewed":            {"valid_until"},
	"ssl_renewal_failed":     {"error", "expires_in", "expiry_date", "next_retry"},
	"scheduler_error":        {"task_name", "error", "next_run"},
	"startup":                {"hostname", "version", "mode"},
	"shutdown":               {"hostname", "version", "mode", "reason"},
	"disk_low":               {"path", "used_percent", "free", "threshold_percent"},
	"database_error":         {"error", "since"},
	"update_available":       {"version", "new_version", "channel"},
	"update_installed":       {"previous_version", "new_version"},
	"update_failed":          {"new_version", "error"},
	"update_staged":          {"staged_version"},
	"maintenance_entered":    {"reason", "since"},
	"self_healing_exhausted": {"reason", "attempts", "since"},
	"maintenance_recovered":  {"cause", "recovered_at", "status"},
}

var builtinTemplates = map[string]emailTemplate{
	"security_alert":         {"Security Alert - {app_name}", "SECURITY ALERT\n\nFrom: {app_name} ({fqdn})\nTime: {timestamp}\n\n{event}\n\nDetails:\n{details}\n\n{app_name}\n{app_url}"},
	"backup_complete":        {"Backup Complete - {app_name}", "BACKUP COMPLETE\n\nFrom: {app_name} ({fqdn})\nTime: {timestamp}\n\nYour backup completed successfully.\n\nFilename: {filename}\nSize: {size}\n\n{app_name}\n{app_url}"},
	"backup_failed":          {"Backup Failed - {app_name}", "BACKUP FAILED\n\nFrom: {app_name} ({fqdn})\nTime: {timestamp}\n\nThe backup failed.\n\nFilename: {filename}\nError: {error}\n\n{app_name}\n{app_url}"},
	"ssl_expiring":           {"SSL Certificate Expiring - {app_name}", "SSL CERTIFICATE EXPIRING\n\nFrom: {app_name} ({fqdn})\nTime: {timestamp}\n\nCertificate for {fqdn} expires in {expires_in} days ({expiry_date}).\n\n{app_name}\n{app_url}"},
	"ssl_renewed":            {"SSL Certificate Renewed - {app_name}", "SSL CERTIFICATE RENEWED\n\nFrom: {app_name} ({fqdn})\nTime: {timestamp}\n\nCertificate for {fqdn} is valid until {valid_until}.\n\n{app_name}\n{app_url}"},
	"ssl_renewal_failed":     {"SSL Renewal Failed - {app_name}", "SSL RENEWAL FAILED\n\nFrom: {app_name} ({fqdn})\nTime: {timestamp}\n\nRenewal for {fqdn} failed: {error}\nExpires in {expires_in} days ({expiry_date}). Next retry: {next_retry}.\n\n{app_name}\n{app_url}"},
	"scheduler_error":        {"Scheduled Task Failed - {app_name}", "SCHEDULED TASK FAILED\n\nFrom: {app_name} ({fqdn})\nTime: {timestamp}\n\nThe scheduled task \"{task_name}\" failed.\n\nError: {error}\nNext run: {next_run}\n\n{app_name}\n{app_url}"},
	"startup":                {"Server Started - {app_name}", "SERVER STARTED\n\nFrom: {app_name} ({fqdn})\nTime: {timestamp}\n\nVersion: {version}\nMode: {mode}\nHost: {hostname}\n\n{app_name}\n{app_url}"},
	"shutdown":               {"Server Stopped - {app_name}", "SERVER STOPPED\n\nFrom: {app_name} ({fqdn})\nTime: {timestamp}\n\nVersion: {version}\nMode: {mode}\nReason: {reason}\n\n{app_name}\n{app_url}"},
	"disk_low":               {"Disk Space Low - {app_name}", "DISK SPACE LOW\n\nFrom: {app_name} ({fqdn})\nTime: {timestamp}\n\nPath: {path}\nUsed: {used_percent}%\nFree: {free}\nThreshold: {threshold_percent}%\n\n{app_name}\n{app_url}"},
	"database_error":         {"Database Connection Problem - {app_name}", "DATABASE CONNECTION PROBLEM\n\nFrom: {app_name} ({fqdn})\nTime: {timestamp}\n\n{error}\nSince: {since}\n\n{app_name}\n{app_url}"},
	"update_available":       {"Update Available - {app_name}", "UPDATE AVAILABLE\n\nFrom: {app_name} ({fqdn})\nTime: {timestamp}\n\nCurrent version: {version}\nNew version: {new_version}\nChannel: {channel}\n\n{app_name}\n{app_url}"},
	"update_installed":       {"Update Installed - {app_name}", "UPDATE INSTALLED\n\nFrom: {app_name} ({fqdn})\nTime: {timestamp}\n\nPrevious version: {previous_version}\nNew version: {new_version}\n\n{app_name}\n{app_url}"},
	"update_failed":          {"Update Failed - {app_name}", "UPDATE FAILED\n\nFrom: {app_name} ({fqdn})\nTime: {timestamp}\n\nVersion: {new_version}\nFailure: {error}\nThe previous binary remains active.\n\n{app_name}\n{app_url}"},
	"update_staged":          {"Update Staged - {app_name}", "UPDATE STAGED\n\nFrom: {app_name} ({fqdn})\nTime: {timestamp}\n\nVersion {staged_version} is staged. A restart will apply it.\n\n{app_name}\n{app_url}"},
	"test":                   {"Test Email - {app_name}", "This is a test email from {app_name} ({fqdn}).\nTime: {timestamp}\n{app_url}"},
	"maintenance_entered":    {"Maintenance Started - {app_name}", "MAINTENANCE MODE\n\nFrom: {app_name} ({fqdn})\nTime: {timestamp}\n\nReason: {reason}\nSince: {since}\n\n{app_name}\n{app_url}"},
	"self_healing_exhausted": {"Maintenance Requires Operator Action - {app_name}", "SELF-HEALING EXHAUSTED\n\nFrom: {app_name} ({fqdn})\nTime: {timestamp}\n\nReason: {reason}\nAttempts: {attempts}\nSince: {since}\nOperator action is required.\n\n{app_name}\n{app_url}"},
	"maintenance_recovered":  {"Server Recovered - {app_name}", "MAINTENANCE RECOVERED\n\nFrom: {app_name} ({fqdn})\nTime: {timestamp}\n\nCause: {cause}\nRecovered at: {recovered_at}\nStatus: {status}\n\n{app_name}\n{app_url}"},
}

// TemplateStore reads custom templates on every render, so file changes take
// effect immediately without keeping watcher goroutines alive.
type TemplateStore struct {
	Dir       string
	Logger    Logger
	Translate EmailTranslator
}

// Render applies a validated override or the embedded default using plain
// substitution only. Invalid overrides are ignored in favor of the default.
func (s *TemplateStore) Render(name string, data map[string]string) (string, string, error) {
	def, ok := builtinTemplates[name]
	if !ok {
		return "", "", ErrInvalidTemplate
	}
	template := def
	custom := false
	subjectTranslated, bodyTranslated := false, false
	if s != nil && s.Dir != "" {
		if override, err := readTemplate(s.Dir, name); err == nil {
			if validateErr := validateTemplate(name, override); validateErr == nil {
				template = override
				custom = true
			} else if s.Logger != nil {
				s.Logger.Log("WARN", "invalid email template override; embedded default used", map[string]any{"template": name})
			}
		} else if !os.IsNotExist(err) && s.Logger != nil {
			s.Logger.Log("WARN", "email template override could not be read; embedded default used", map[string]any{"template": name})
		}
	}
	if !custom && s != nil && s.Translate != nil {
		language := data["language"]
		if value := s.Translate(language, "email.templates."+name+".subject", data); value != "" && value != "email.templates."+name+".subject" {
			template.subject = value
			subjectTranslated = true
		}
		if value := s.Translate(language, "email.templates."+name+".body", data); value != "" && value != "email.templates."+name+".body" {
			template.body = value
			bodyTranslated = true
		}
	}
	substitute := func(input string) string {
		return variablePattern.ReplaceAllStringFunc(input, func(match string) string {
			return data[match[1:len(match)-1]]
		})
	}
	if !subjectTranslated {
		template.subject = substitute(template.subject)
	}
	if !bodyTranslated {
		template.body = substitute(template.body)
	}
	return template.subject, template.body, nil
}

func readTemplate(root, name string) (emailTemplate, error) {
	if filepath.Base(name) != name || strings.ContainsAny(name, `/\\`) {
		return emailTemplate{}, ErrInvalidTemplate
	}
	path := filepath.Join(root, name+".tmpl")
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 64*1024 {
		return emailTemplate{}, ErrInvalidTemplate
	}
	file, err := os.Open(path)
	if err != nil {
		return emailTemplate{}, err
	}
	defer func() { _ = file.Close() }()
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 1024), 64*1024)
	var lines []string
	for scanner.Scan() {
		lines = append(lines, scanner.Text())
	}
	if err := scanner.Err(); err != nil {
		return emailTemplate{}, err
	}
	content := strings.ReplaceAll(strings.Join(lines, "\n"), "\r\n", "\n")
	separator := strings.Index(content, "\n---\n")
	if separator < 0 || !strings.HasPrefix(content, "Subject: ") {
		return emailTemplate{}, ErrInvalidTemplate
	}
	return emailTemplate{subject: strings.TrimPrefix(content[:separator], "Subject: "), body: strings.TrimSpace(content[separator+5:])}, nil
}

func validateTemplate(name string, t emailTemplate) error {
	if strings.TrimSpace(t.subject) == "" || strings.TrimSpace(t.body) == "" || strings.ContainsAny(t.subject, "\r\n") {
		return ErrInvalidTemplate
	}
	for _, part := range []string{t.subject, t.body} {
		for _, match := range variablePattern.FindAllStringSubmatch(part, -1) {
			if _, ok := globalVariables[match[1]]; ok {
				continue
			}
			allowed := false
			for _, variable := range templateVariables[name] {
				if variable == match[1] {
					allowed = true
					break
				}
			}
			if !allowed {
				return ErrInvalidTemplate
			}
		}
		withoutVars := variablePattern.ReplaceAllString(part, "")
		if strings.ContainsAny(withoutVars, "{}") {
			return ErrInvalidTemplate
		}
	}
	return nil
}
