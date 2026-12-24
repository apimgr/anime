package server

import (
	"net/http"
	"strings"
	"time"

	"github.com/apimgr/anime/src/config"
)

const dismissedAnnouncementsCookieName = "dismissed_announcements"

type siteAnnouncement struct {
	ID          string
	Type        string
	Title       string
	Message     string
	Icon        string
	Dismissible bool
}

func (s *Server) siteAnnouncements(r *http.Request, now time.Time) []siteAnnouncement {
	if s.cfg == nil || !bool(s.cfg.WebUI.Notifications.Enabled) {
		return nil
	}
	dismissed := make(map[string]struct{})
	if cookie, err := r.Cookie(dismissedAnnouncementsCookieName); err == nil {
		for _, id := range strings.Split(cookie.Value, ",") {
			if id != "" {
				dismissed[id] = struct{}{}
			}
		}
	}
	active := make([]siteAnnouncement, 0, len(s.cfg.WebUI.Notifications.Announcements))
	for _, message := range s.cfg.WebUI.Notifications.Announcements {
		if _, exists := dismissed[message.ID]; exists || !announcementActive(message, now) {
			continue
		}
		icon := "ℹ"
		switch message.Type {
		case "warning":
			icon = "⚠"
		case "error":
			icon = "⛔"
		case "success":
			icon = "✓"
		}
		active = append(active, siteAnnouncement{
			ID: message.ID, Type: message.Type, Title: message.Title,
			Message: message.Message, Icon: icon, Dismissible: bool(message.Dismissible),
		})
	}
	return active
}

func announcementActive(message config.AnnouncementConfig, now time.Time) bool {
	if message.Start != "" {
		start, err := time.Parse(time.RFC3339, message.Start)
		if err != nil || now.Before(start) {
			return false
		}
	}
	if message.End != "" {
		end, err := time.Parse(time.RFC3339, message.End)
		if err != nil || !now.Before(end) {
			return false
		}
	}
	return true
}

func (s *Server) handleAnnouncementDismiss(w http.ResponseWriter, r *http.Request) {
	if r.ParseForm() != nil || !sameOriginPreferenceRequest(r) || !s.validCSRFToken(r.PostFormValue("csrf_token"), time.Now()) {
		s.renderStatusError(w, r, http.StatusForbidden)
		return
	}
	id := r.PostFormValue("id")
	if !validAnnouncementForDismissal(s.cfg, id) {
		s.renderStatusError(w, r, http.StatusNotFound)
		return
	}
	ids := make([]string, 0, len(s.siteAnnouncements(r, time.Now()))+1)
	seen := make(map[string]struct{})
	if cookie, err := r.Cookie(dismissedAnnouncementsCookieName); err == nil {
		for _, current := range strings.Split(cookie.Value, ",") {
			if current != "" {
				if _, exists := seen[current]; !exists {
					seen[current] = struct{}{}
					ids = append(ids, current)
				}
			}
		}
	}
	if _, exists := seen[id]; !exists {
		ids = append(ids, id)
	}
	http.SetCookie(w, preferenceCookie(r, dismissedAnnouncementsCookieName, strings.Join(ids, ",")))
	target, ok := validatedConsentRedirect(r.PostFormValue("return_to"))
	if !ok {
		target, ok = consentRefererRedirect(r)
	}
	if !ok {
		target = "/"
	}
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, target, http.StatusSeeOther)
}

func validAnnouncementForDismissal(cfg *config.Config, id string) bool {
	if cfg == nil {
		return false
	}
	for _, message := range cfg.WebUI.Notifications.Announcements {
		if message.ID == id && bool(message.Dismissible) {
			return true
		}
	}
	return false
}
