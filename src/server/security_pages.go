package server

import (
	"log"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/apimgr/anime/src/common/i18n"
)

type disclosurePolicySection struct {
	Title   string
	Content string
	Link    string
}

func disclosurePolicySections(host string, languages ...string) []disclosurePolicySection {
	language := "en"
	if len(languages) > 0 && languages[0] != "" {
		language = languages[0]
	}
	if host == "" {
		host = i18n.Translate(language, "info.security.policy.this_service")
	}
	return []disclosurePolicySection{
		{Title: i18n.Translate(language, "info.security.policy.scope"), Content: i18n.TranslateFormat(language, "info.security.policy.scope_content", map[string]string{"host": host})},
		{Title: i18n.Translate(language, "info.security.policy.out_of_scope"), Content: i18n.Translate(language, "info.security.policy.out_of_scope_content")},
		{Title: i18n.Translate(language, "info.security.policy.coordinated"), Content: i18n.Translate(language, "info.security.policy.coordinated_content")},
		{Title: i18n.Translate(language, "info.security.policy.safe_harbor"), Content: i18n.Translate(language, "info.security.policy.safe_harbor_content")},
		{Title: i18n.Translate(language, "info.security.policy.reporting"), Content: i18n.Translate(language, "info.security.policy.reporting_content"), Link: "/server/security"},
	}
}

func disclosurePolicyMarkdown(host string, languages ...string) string {
	sections := disclosurePolicySections(host, languages...)
	parts := make([]string, 0, len(sections))
	for _, section := range sections {
		content := section.Content
		if section.Link != "" {
			content = "[" + content + "](" + section.Link + ")"
		}
		parts = append(parts, "## "+section.Title+"\n\n"+content)
	}
	return strings.Join(parts, "\n\n")
}

func requestHostname(r *http.Request) string {
	host := r.Host
	if name, _, err := net.SplitHostPort(host); err == nil {
		return name
	}
	return strings.Trim(host, "[]")
}

func (s *Server) handleSecurityPage(w http.ResponseWriter, r *http.Request) {
	page := map[string]string{
		"/server/security":        "security",
		"/server/security/policy": "security-policy",
		"/server/security/thanks": "security-thanks",
	}[r.URL.Path]
	if page == "" {
		s.renderStatusError(w, r, http.StatusNotFound)
		return
	}
	language := s.resolvedLanguage(r)
	titles := map[string]string{
		"security":        i18n.Translate(language, "info.security.title"),
		"security-policy": i18n.Translate(language, "info.security.disclosure_policy"),
		"security-thanks": i18n.Translate(language, "info.security.acknowledgments"),
	}
	data := map[string]interface{}{
		"Title": titles[page], "Description": i18n.Translate(language, "info.security.page_description"),
		"Page": page, "ContentTemplate": "security-content", "Version": Version,
		"SecurityExpires": time.Now().UTC().AddDate(1, 0, 0).Format(time.RFC3339),
		"ReportURL":       s.securityReportURL(),
	}
	if page == "security" && s.cfg.Server.Pages.Contact.Enabled {
		data["SecurityReportURL"] = requestOrigin(r) + "/server/contact?security_id=" + s.securityID(time.Now())
		data["OtherReportURL"] = requestOrigin(r) + "/server/contact"
	}
	if page == "security" {
		data["SecurityEmail"] = s.securityContactEmail(r)
		if _, err := s.securityPublicKey(); err == nil {
			data["PGPKeyURL"] = requestOrigin(r) + "/.well-known/pgp-key.asc"
		}
	}
	if page == "security-policy" {
		data["DisclosurePolicy"] = disclosurePolicySections(requestHostname(r), language)
	}
	if page == "security-thanks" && s.database != nil && s.database.SQL != nil {
		if entries, err := s.listSecurityThanks(r.Context()); err == nil {
			data["ThanksEntries"] = entries
		}
	}
	if err := s.renderPage(w, r, data); err != nil {
		log.Printf("Error rendering security page: %v", err)
	}
}

func (s *Server) handleSecurityJSON(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/api/v1")
	origin := requestOrigin(r)
	var data interface{}
	switch path {
	case "/server/security":
		contacts := []map[string]string{{"type": "github", "value": s.securityReportURL()}}
		if s.cfg.Server.Pages.Contact.Enabled {
			contacts = append(contacts, map[string]string{"type": "contact_form", "value": origin + "/server/contact?security_id=" + s.securityID(time.Now())})
		}
		securityEmail := s.securityContactEmail(r)
		if securityEmail != "" {
			contacts = append(contacts, map[string]string{"type": "email", "value": "mailto:" + securityEmail})
		}
		pgpAvailable := false
		fingerprint := ""
		if _, err := s.securityPublicKey(); err == nil {
			fingerprint = s.securityKeyFingerprint()
			pgpAvailable = fingerprint != ""
		}
		var pgpURL interface{}
		var pgpFingerprint interface{}
		if pgpAvailable {
			pgpURL = origin + "/.well-known/pgp-key.asc"
			pgpFingerprint = fingerprint
		}
		data = map[string]interface{}{
			"contacts":   contacts,
			"expires":    time.Now().UTC().AddDate(1, 0, 0).Format(time.RFC3339),
			"pgp":        map[string]interface{}{"available": pgpAvailable, "url": pgpURL, "fingerprint": pgpFingerprint},
			"policy_url": origin + "/server/security/policy",
			"thanks_url": origin + "/server/security/thanks",
		}
		if s.cfg.Server.Pages.Contact.Enabled {
			data.(map[string]interface{})["report_url"] = origin + "/server/contact"
		}
	case "/server/security/policy":
		data = map[string]string{"policy": disclosurePolicyMarkdown(requestHostname(r), s.resolvedLanguage(r))}
	case "/server/security/thanks":
		entries := []map[string]string{}
		if s.database != nil && s.database.SQL != nil {
			entries, _ = s.listSecurityThanks(r.Context())
		}
		data = map[string]interface{}{"entries": entries}
	default:
		s.renderStatusError(w, r, http.StatusNotFound)
		return
	}
	respondJSON(w, http.StatusOK, data)
}

func (s *Server) securityContactEmail(r *http.Request) string {
	if value := strings.TrimSpace(s.cfg.WebSecurity.Contact); value != "" {
		return value
	}
	if value := strings.TrimSpace(s.cfg.Server.Contact.Security.Email); value != "" {
		return value
	}
	if value := strings.TrimSpace(s.cfg.Server.Contact.Admin.Email); value != "" {
		return value
	}
	if host := normalizeContactHost(resolvedRequestHost(r)); host != "" {
		return "security@" + host
	}
	return ""
}

func (s *Server) securityReportURL() string {
	if value := strings.TrimSpace(s.cfg.WebSecurity.ReportURL); value != "" {
		return value
	}
	return "https://github.com/apimgr/anime/security/advisories/new"
}
