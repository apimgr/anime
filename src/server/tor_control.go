package server

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"io"
	"mime"
	"net"
	"net/http"
	"strings"
)

func (s *Server) handleTorControl(w http.ResponseWriter, r *http.Request) {
	peer, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil || net.ParseIP(peer) == nil || !net.ParseIP(peer).IsLoopback() || !validTorOperatorToken(r, s.cfg.Server.Token) {
		http.NotFound(w, r)
		return
	}
	if s.torManager == nil {
		writeAPIError(w, http.StatusInternalServerError, "SERVER_ERROR", "tor manager is unavailable", nil)
		return
	}
	path := strings.TrimPrefix(r.URL.Path, "/server/tor")
	method := r.Method
	if path == "/status" && method == http.MethodGet {
		if !requireEmptyTorControlBody(w, r) {
			return
		}
		status := s.torManager.Status()
		data := map[string]any{"running": status.Running, "version": status.Version, "bootstrap_percent": status.BootstrapPercent, "circuit_established": status.CircuitEstablished, "vanity": status.Vanity}
		if status.Running {
			data["pid"] = status.PID
		}
		if status.Hostname != "" {
			data["onion_address"] = status.Hostname
		}
		respondJSON(w, http.StatusOK, data)
		return
	}
	if method == http.MethodPost {
		switch path {
		case "/validate":
			if !requireEmptyTorControlBody(w, r) {
				return
			}
			if err := s.cfg.Tor.Validate(); err != nil {
				writeAPIError(w, http.StatusInternalServerError, "SERVER_ERROR", err.Error(), nil)
				return
			}
			respondJSON(w, http.StatusOK, map[string]any{"valid": true, "errors": []any{}})
			return
		case "/restart":
			if !requireEmptyTorControlBody(w, r) {
				return
			}
			if err := s.torManager.Restart(); err != nil {
				writeAPIError(w, http.StatusInternalServerError, "SERVER_ERROR", err.Error(), nil)
				return
			}
			respondJSON(w, http.StatusOK, map[string]any{"restarted": true, "onion_address": s.torManager.OnionAddress()})
			return
		case "/regenerate":
			var request struct {
				Confirm bool `json:"confirm"`
			}
			if !decodeTorControlBody(w, r, &request) {
				return
			}
			if !request.Confirm {
				writeAPIError(w, http.StatusBadRequest, "VALIDATION_FAILED", "confirm must be true", map[string]any{"field": "confirm"})
				return
			}
			previous := s.torManager.OnionAddress()
			address, err := s.torManager.RegenerateAddress()
			if err != nil {
				writeAPIError(w, http.StatusInternalServerError, "SERVER_ERROR", err.Error(), nil)
				return
			}
			respondJSON(w, http.StatusOK, map[string]any{"onion_address": address, "previous_address": previous})
			return
		case "/vanity/start":
			var request struct {
				Prefix  string `json:"prefix"`
				Workers *int   `json:"workers"`
			}
			if !decodeTorControlBody(w, r, &request) {
				return
			}
			workers := 0
			if request.Workers != nil {
				workers = *request.Workers
				if workers == 0 {
					writeAPIError(w, http.StatusBadRequest, "VALIDATION_FAILED", "workers must be greater than zero", map[string]any{"field": "workers"})
					return
				}
			}
			if err := s.torManager.StartVanity(request.Prefix, workers); err != nil {
				if strings.Contains(err.Error(), "already running") {
					writeAPIError(w, http.StatusConflict, "CONFLICT", err.Error(), map[string]any{"prefix": s.torManager.Status().Vanity.Prefix})
					return
				}
				writeAPIError(w, http.StatusBadRequest, "VALIDATION_FAILED", err.Error(), nil)
				return
			}
			respondJSON(w, http.StatusAccepted, map[string]any{"state": "running", "prefix": request.Prefix, "workers": s.torManager.Status().Vanity.Workers})
			return
		case "/vanity/stop":
			if !requireEmptyTorControlBody(w, r) {
				return
			}
			stopped := s.torManager.StopVanity()
			respondJSON(w, http.StatusOK, map[string]any{"stopped": stopped, "candidates": s.torManager.Status().Vanity.Candidates})
			return
		case "/vanity/apply":
			var request struct {
				Address string `json:"address"`
				Confirm bool   `json:"confirm"`
			}
			if !decodeTorControlBody(w, r, &request) {
				return
			}
			if !request.Confirm {
				writeAPIError(w, http.StatusBadRequest, "VALIDATION_FAILED", "confirm must be true", map[string]any{"field": "confirm"})
				return
			}
			address, err := s.torManager.ApplyVanity(request.Address)
			if err != nil {
				if strings.Contains(err.Error(), "ambiguous") {
					writeAPIError(w, http.StatusConflict, "CONFLICT", err.Error(), map[string]any{"candidates": s.torManager.Status().Vanity.Candidates})
					return
				}
				if strings.Contains(err.Error(), "restart tor") || strings.Contains(err.Error(), "replace tor identity") || strings.Contains(err.Error(), "hostname mismatch") || strings.Contains(err.Error(), "stop Tor") {
					writeAPIError(w, http.StatusInternalServerError, "SERVER_ERROR", err.Error(), nil)
					return
				}
				writeAPIError(w, http.StatusBadRequest, "VALIDATION_FAILED", err.Error(), map[string]any{"field": "address"})
				return
			}
			respondJSON(w, http.StatusOK, map[string]any{"onion_address": address})
			return
		case "/import-keys":
			var request struct {
				Path    string `json:"path"`
				Confirm bool   `json:"confirm"`
			}
			if !decodeTorControlBody(w, r, &request) {
				return
			}
			if !request.Confirm {
				writeAPIError(w, http.StatusBadRequest, "VALIDATION_FAILED", "confirm must be true", map[string]any{"field": "confirm"})
				return
			}
			address, err := s.torManager.ImportKeys(request.Path)
			if err != nil {
				if strings.Contains(err.Error(), "restart tor") || strings.Contains(err.Error(), "replace tor identity") || strings.Contains(err.Error(), "hostname mismatch") || strings.Contains(err.Error(), "stop Tor") {
					writeAPIError(w, http.StatusInternalServerError, "SERVER_ERROR", err.Error(), nil)
					return
				}
				writeAPIError(w, http.StatusBadRequest, "VALIDATION_FAILED", err.Error(), map[string]any{"field": "path"})
				return
			}
			respondJSON(w, http.StatusOK, map[string]any{"onion_address": address})
			return
		}
	}
	http.NotFound(w, r)
}

func validTorOperatorToken(r *http.Request, configured string) bool {
	authorization := r.Header.Get("Authorization")
	if !strings.HasPrefix(authorization, "Bearer ") {
		return false
	}
	provided := strings.TrimPrefix(authorization, "Bearer ")
	wantHash := sha256.Sum256([]byte(configured))
	gotHash := sha256.Sum256([]byte(provided))
	return configured != "" && subtle.ConstantTimeCompare(wantHash[:], gotHash[:]) == 1 && len(configured) == len(provided)
}

func decodeTorControlBody(w http.ResponseWriter, r *http.Request, target any) bool {
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		writeAPIError(w, http.StatusBadRequest, "BAD_REQUEST", "Content-Type must be application/json", nil)
		return false
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		writeAPIError(w, http.StatusBadRequest, "BAD_REQUEST", err.Error(), nil)
		return false
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		writeAPIError(w, http.StatusBadRequest, "BAD_REQUEST", "request body must contain one JSON object", nil)
		return false
	}
	return true
}

func requireEmptyTorControlBody(w http.ResponseWriter, r *http.Request) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	body, err := io.ReadAll(r.Body)
	if err != nil || len(body) != 0 {
		writeAPIError(w, http.StatusBadRequest, "BAD_REQUEST", "request body must be empty", nil)
		return false
	}
	return true
}
