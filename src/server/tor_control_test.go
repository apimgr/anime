package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/apimgr/anime/src/config"
	tormanager "github.com/apimgr/anime/src/tor"
)

func TestTorControlConcealsNonLoopbackAndUnauthorizedRequests(t *testing.T) {
	manager := tormanager.NewManager(context.Background(), tormanager.DefaultConfig(), tormanager.Paths{Data: t.TempDir()})
	server := &Server{cfg: &config.Config{Server: config.ServerSettings{Token: "operator-token"}}, torManager: manager}
	for _, test := range []struct {
		name  string
		peer  string
		token string
		want  int
	}{
		{name: "loopback token", peer: "127.0.0.1:4321", token: "operator-token", want: http.StatusOK},
		{name: "wrong token", peer: "127.0.0.1:4321", token: "wrong", want: http.StatusNotFound},
		{name: "remote peer", peer: "192.0.2.10:4321", token: "operator-token", want: http.StatusNotFound},
	} {
		t.Run(test.name, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodGet, "/server/tor/status", nil)
			request.RemoteAddr = test.peer
			request.Header.Set("Authorization", "Bearer "+test.token)
			response := httptest.NewRecorder()
			server.handleTorControl(response, request)
			if response.Code != test.want {
				t.Fatalf("status = %d, want %d", response.Code, test.want)
			}
			if test.want == http.StatusOK && (!strings.Contains(response.Body.String(), `"ok":true`) || !strings.Contains(response.Body.String(), `"state":"idle"`)) {
				t.Fatalf("unexpected status envelope: %s", response.Body.String())
			}
		})
	}
}

func TestTorControlConcealsMethodMismatchAndRejectsUnknownFields(t *testing.T) {
	manager := tormanager.NewManager(context.Background(), tormanager.DefaultConfig(), tormanager.Paths{Data: t.TempDir()})
	server := &Server{cfg: &config.Config{Server: config.ServerSettings{Token: "operator-token"}}, torManager: manager}
	for _, test := range []struct {
		name   string
		method string
		path   string
		body   string
		want   int
	}{
		{name: "wrong method", method: http.MethodPost, path: "/server/tor/status", body: "{}", want: http.StatusNotFound},
		{name: "unknown field", method: http.MethodPost, path: "/server/tor/regenerate", body: `{"confirm":true,"extra":true}`, want: http.StatusBadRequest},
		{name: "body not allowed", method: http.MethodPost, path: "/server/tor/restart", body: `{"extra":true}`, want: http.StatusBadRequest},
		{name: "zero workers", method: http.MethodPost, path: "/server/tor/vanity/start", body: `{"prefix":"a","workers":0}`, want: http.StatusBadRequest},
	} {
		t.Run(test.name, func(t *testing.T) {
			request := httptest.NewRequest(test.method, test.path, strings.NewReader(test.body))
			request.RemoteAddr = "[::1]:4321"
			request.Header.Set("Authorization", "Bearer operator-token")
			request.Header.Set("Content-Type", "application/json")
			response := httptest.NewRecorder()
			server.handleTorControl(response, request)
			if response.Code != test.want {
				t.Fatalf("status = %d, want %d: %s", response.Code, test.want, response.Body.String())
			}
		})
	}
}
