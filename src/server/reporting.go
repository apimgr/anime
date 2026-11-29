package server

import (
	"encoding/json"
	"io"
	"log"
	"mime"
	"net/http"
	"net/url"
	"strings"

	"github.com/gorilla/mux"
)

const maxBrowserReportBytes = 1 << 20

// handleBrowserReport accepts browser reporting payloads without retaining
// their user-controlled contents or returning any report data.
func (s *Server) handleBrowserReport(w http.ResponseWriter, r *http.Request) {
	name := strings.ToLower(strings.TrimSpace(muxVars(r, "name")))
	if name != "csp" && name != "nel" && name != "default" {
		http.NotFound(w, r)
		return
	}
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || (mediaType != "application/csp-report" && mediaType != "application/reports+json") {
		http.Error(w, http.StatusText(http.StatusUnsupportedMediaType), http.StatusUnsupportedMediaType)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBrowserReportBytes))
	if err != nil {
		if _, ok := err.(*http.MaxBytesError); ok {
			http.Error(w, http.StatusText(http.StatusRequestEntityTooLarge), http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, http.StatusText(http.StatusBadRequest), http.StatusBadRequest)
		return
	}
	blocked, directive, valid := parseBrowserReport(mediaType, body)
	if !valid {
		http.Error(w, http.StatusText(http.StatusBadRequest), http.StatusBadRequest)
		return
	}
	if name == "csp" || name == "default" {
		log.Printf("security.csp_violation ip=%s blocked-uri=%q violated-directive=%q", resolvedClientIP(r), sanitizeReportURL(blocked), sanitizeReportValue(directive))
	}
	w.WriteHeader(http.StatusNoContent)
}

func parseBrowserReport(mediaType string, body []byte) (string, string, bool) {
	var document any
	decoder := json.NewDecoder(strings.NewReader(string(body)))
	if err := decoder.Decode(&document); err != nil {
		return "", "", false
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return "", "", false
	}
	if mediaType == "application/csp-report" {
		outer, ok := document.(map[string]any)
		if !ok {
			return "", "", false
		}
		fields, ok := outer["csp-report"].(map[string]any)
		if !ok {
			return "", "", false
		}
		return reportString(fields, "blocked-uri"), reportString(fields, "violated-directive"), true
	}
	reports, ok := document.([]any)
	if !ok {
		return "", "", false
	}
	for _, raw := range reports {
		entry, ok := raw.(map[string]any)
		if !ok {
			return "", "", false
		}
		if entry["type"] != "csp-violation" {
			continue
		}
		fields, _ := entry["body"].(map[string]any)
		return reportString(fields, "blockedURL"), reportString(fields, "effectiveDirective"), true
	}
	return "", "", true
}

func reportString(fields map[string]any, key string) string {
	if value, ok := fields[key].(string); ok {
		return value
	}
	return ""
}

func sanitizeReportValue(value string) string {
	value = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, value)
	if len(value) > 256 {
		return value[:256]
	}
	return value
}

func sanitizeReportURL(value string) string {
	value = sanitizeReportValue(value)
	parsed, err := url.Parse(value)
	if err != nil {
		return ""
	}
	parsed.User = nil
	parsed.RawQuery = ""
	parsed.ForceQuery = false
	parsed.Fragment = ""
	parsed.RawFragment = ""
	return parsed.String()
}

// muxVars isolates route-variable reads so malformed/direct handler requests
// do not panic outside the router.
func muxVars(r *http.Request, key string) string {
	return mux.Vars(r)[key]
}
