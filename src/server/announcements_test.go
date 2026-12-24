package server

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/apimgr/anime/src/config"
)

func TestSiteAnnouncementsRenderAndDismiss(t *testing.T) {
	s := newTestServer(t)
	s.cfg.WebUI.Notifications.Enabled = config.Boolean(true)
	s.cfg.WebUI.Notifications.Announcements = []config.AnnouncementConfig{{
		ID: "maintenance-1", Type: "warning", Title: "Maintenance", Message: "Scheduled maintenance", Dismissible: config.Boolean(true),
	}}

	request := httptest.NewRequest(http.MethodGet, "http://example.com/quotes", nil)
	recorder := httptest.NewRecorder()
	s.router.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK || !strings.Contains(recorder.Body.String(), `class="site-banner site-banner-warning" role="alert" data-announcement-id="maintenance-1"`) {
		t.Fatalf("announcement was not rendered with alert semantics: status=%d", recorder.Code)
	}
	if !strings.Contains(recorder.Body.String(), `action="/server/announcements/dismiss"`) || !strings.Contains(recorder.Body.String(), `name="return_to" value="/quotes"`) {
		t.Fatal("dismissible announcement form is missing its route or return target")
	}

	csrf := regexp.MustCompile(`name="csrf_token" value="([^"]+)"`).FindStringSubmatch(recorder.Body.String())
	if len(csrf) != 2 {
		t.Fatal("announcement page did not render a CSRF token")
	}
	form := url.Values{"csrf_token": {csrf[1]}, "id": {"maintenance-1"}, "return_to": {"/quotes"}}
	request = httptest.NewRequest(http.MethodPost, "http://example.com/server/announcements/dismiss", strings.NewReader(form.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.Header.Set("Origin", "http://example.com")
	recorder = httptest.NewRecorder()
	s.router.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusSeeOther || recorder.Header().Get("Location") != "/quotes" {
		t.Fatalf("dismissal status=%d location=%q", recorder.Code, recorder.Header().Get("Location"))
	}
	var dismissalCookie *http.Cookie
	for _, cookie := range recorder.Result().Cookies() {
		if cookie.Name == dismissedAnnouncementsCookieName {
			dismissalCookie = cookie
		}
	}
	if dismissalCookie == nil || dismissalCookie.Value != "maintenance-1" || dismissalCookie.SameSite != http.SameSiteLaxMode {
		t.Fatalf("dismissal cookie is invalid: %#v", dismissalCookie)
	}

	request = httptest.NewRequest(http.MethodGet, "http://example.com/quotes", nil)
	request.AddCookie(dismissalCookie)
	recorder = httptest.NewRecorder()
	s.router.ServeHTTP(recorder, request)
	if strings.Contains(recorder.Body.String(), `data-announcement-id="maintenance-1"`) {
		t.Fatal("dismissed announcement was rendered again")
	}
}

func TestSiteAnnouncementsOmitDismissFormOnPreferences(t *testing.T) {
	s := newTestServer(t)
	s.cfg.WebUI.Notifications.Enabled = config.Boolean(true)
	s.cfg.WebUI.Notifications.Announcements = []config.AnnouncementConfig{{
		ID: "maintenance-1", Type: "info", Message: "Scheduled maintenance", Dismissible: config.Boolean(true),
	}}
	request := httptest.NewRequest(http.MethodGet, "http://example.com/server/preferences", nil)
	recorder := httptest.NewRecorder()
	s.router.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK || !strings.Contains(recorder.Body.String(), `data-announcement-id="maintenance-1"`) {
		t.Fatalf("announcement was not rendered on preferences: status=%d", recorder.Code)
	}
	if strings.Contains(recorder.Body.String(), `action="/server/announcements/dismiss"`) {
		t.Fatal("preferences page rendered an announcement dismissal form")
	}
}

func TestAnnouncementActiveUsesUTCWindow(t *testing.T) {
	now := time.Date(2026, time.January, 2, 12, 0, 0, 0, time.UTC)
	message := config.AnnouncementConfig{Start: "2026-01-02T12:00:00Z", End: "2026-01-02T13:00:00Z"}
	if !announcementActive(message, now) {
		t.Fatal("announcement was not active at its inclusive start")
	}
	message.End = "2026-01-02T12:00:00Z"
	if announcementActive(message, now) {
		t.Fatal("announcement remained active at its exclusive end")
	}
}
