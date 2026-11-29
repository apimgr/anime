package server

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/apimgr/anime/src/logging"
)

const ownerTokenCookieName = "anime_owner_token_qmzrjvka"
const ownerTokenLegacyCookieName = "anime_owner_token_4mxwkxfqGg"
const ownerTokenLegacyMigrationStartedKey = "owner_token.legacy_migration_started_at"
const ownerTokenViewCookieLifetime = time.Minute

type ownerTokenIdentity struct {
	OwnerID string
	TokenID int64
	Kind    string
	Prefix  string
}

type ownerTokenListItem struct {
	ID              int64         `json:"id"`
	Name            string        `json:"name,omitempty"`
	Prefix          string        `json:"prefix"`
	Last4           string        `json:"last4"`
	Masked          string        `json:"-"`
	CreatedAt       int64         `json:"created_at"`
	LastUsed        sql.NullInt64 `json:"-"`
	ExpiresAt       sql.NullInt64 `json:"-"`
	RevokedAt       sql.NullInt64 `json:"-"`
	LastUsedAt      *int64        `json:"last_used_at"`
	ExpiresAtValue  *int64        `json:"expires_at"`
	Status          string        `json:"status"`
	CreatedDisplay  string        `json:"-"`
	LastUsedDisplay string        `json:"-"`
	ExpiresDisplay  string        `json:"-"`
	RevealedToken   string        `json:"-"`
}

type ownerRevocationCounts struct {
	Tokens    int
	Resources int
}

var errOwnerConfirmation = errors.New("owner confirmation did not match")

func (s *Server) handleTokensPage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method == http.MethodPost {
		s.handleTokenWebAction(w, r)
		return
	}
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET, POST")
		writeProblem(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	viewName := ownerTokenViewCookie(r)
	s.clearOwnerTokenViewCookies(w, r)
	identity, ok := s.ownerCookieIdentity(w, r)
	data := map[string]interface{}{
		"Title": "Owner tokens", "Description": "Manage the API tokens associated with this browser.",
		"Page": "preferences-tokens", "ContentTemplate": "tokens-content", "Version": Version,
		"HasOwner": ok, "CSRFToken": s.csrfToken(time.Now()), "OwnerTokenCookie": ownerTokenCookieName,
		"Error": r.URL.Query().Get("error"),
	}
	if ok && identity.Kind == "primary" {
		items, err := s.listOwnerTokens(r.Context(), identity.OwnerID)
		if err != nil {
			writeProblem(w, http.StatusServiceUnavailable, "token data is unavailable")
			return
		}
		data["Tokens"] = items
		data["LinkedCount"] = max(0, len(items)-1)
		if len(items) > 0 {
			data["PrimaryToken"] = items[0].Masked
		}
		data["OwnerID"] = identity.OwnerID
		var last4 string
		if err := s.database.SQL.QueryRowContext(r.Context(), `SELECT token_last4 FROM api_tokens WHERE owner_id = ? AND id = ? AND kind = 'primary' AND revoked_at IS NULL`, identity.OwnerID, identity.TokenID).Scan(&last4); err != nil {
			writeProblem(w, http.StatusServiceUnavailable, "token data is unavailable")
			return
		}
		data["PrimaryLast4"] = last4
		data["OwnerTokenCount"] = len(items)
		data["OwnerResourceCount"] = 0
		if viewName != "" {
			var tokenID int64
			kind := "linked"
			if viewName == "primary" {
				tokenID = identity.TokenID
				kind = "primary"
			} else {
				tokenID, _ = strconv.ParseInt(viewName, 10, 64)
			}
			if tokenID > 0 {
				var encrypted string
				err := s.database.SQL.QueryRowContext(r.Context(), `SELECT token_enc FROM api_tokens WHERE owner_id = ? AND id = ? AND kind = ? AND revoked_at IS NULL`, identity.OwnerID, tokenID, kind).Scan(&encrypted)
				if err == nil {
					token, err := s.decryptOwnerToken(encrypted)
					if err == nil && validOwnerTokenFormat(token) {
						if kind == "primary" && tokenID == identity.TokenID {
							data["SecretToken"] = token
							data["PrimarySecret"] = true
						} else if kind == "linked" {
							for index := range items {
								if items[index].ID == tokenID {
									items[index].RevealedToken = token
									break
								}
							}
						}
					}
				}
			}
		}
		data["Tokens"] = items
	}
	if err := s.renderPage(w, r, data); err != nil {
		return
	}
}

func (s *Server) handleTokenWebAction(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil || !sameOriginPreferenceRequest(r) || !s.validCSRFToken(r.PostFormValue("csrf_token"), time.Now()) {
		s.renderStatusError(w, r, http.StatusForbidden)
		return
	}
	path := strings.TrimSuffix(r.URL.Path, "/")
	switch path {
	case "/server/preferences/token/create":
		if _, ok := s.ownerRequestIdentity(w, r); ok {
			s.renderStatusError(w, r, http.StatusConflict)
			return
		} else if token, ownerID, prefix, err := s.createOwnerPrimary(r.Context()); err == nil {
			s.setOwnerTokenCookie(w, r, token)
			s.setOwnerTokenViewCookie(w, r, "primary")
			s.auditOwnerToken(r, "token.created", ownerID, prefix, "issue")
			http.Redirect(w, r, "/server/preferences/tokens#primary", http.StatusSeeOther)
			return
		} else {
			s.renderStatusError(w, r, http.StatusServiceUnavailable)
			return
		}
	case "/server/preferences/token/restore":
		token := strings.TrimSpace(r.PostFormValue("token"))
		identity, ok := s.resolveOwnerToken(r.Context(), token)
		if !ok || identity.Kind != "primary" {
			http.Redirect(w, r, "/server/preferences/tokens?error=restore", http.StatusSeeOther)
			return
		}
		s.setOwnerTokenCookie(w, r, token)
		s.auditOwnerToken(r, "token.restored", identity.OwnerID, identity.Prefix, "restore")
		http.Redirect(w, r, "/server/preferences/tokens", http.StatusSeeOther)
		return
	case "/server/preferences/token/forget":
		if _, ok := s.ownerCookieIdentity(w, r); !ok {
			http.Redirect(w, r, "/server/preferences/tokens", http.StatusSeeOther)
			return
		}
		s.clearOwnerTokenCookie(w, r)
		w.Header().Set("Clear-Site-Data", `"storage"`)
		http.Redirect(w, r, "/server/preferences/tokens", http.StatusSeeOther)
		return
	case "/server/preferences/token/reveal", "/server/preferences/token/rotate", "/server/preferences/token/revoke",
		"/server/preferences/tokens", "/server/preferences/tokens/primary":
		s.runTokenManagementAction(w, r, nil, path)
		return
	}
	parts := strings.Split(strings.TrimPrefix(path, "/server/preferences/tokens/"), "/")
	if len(parts) == 2 {
		id, err := strconv.ParseInt(parts[0], 10, 64)
		if err != nil || id < 1 {
			s.renderStatusError(w, r, http.StatusNotFound)
			return
		}
		s.runTokenManagementAction(w, r, &id, path)
		return
	}
	s.renderStatusError(w, r, http.StatusNotFound)
}

func (s *Server) handleTokensAPI(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	path := strings.TrimSuffix(r.URL.Path, "/")
	if path == "/api/v1/server/preferences/tokens/primary" && r.Method == http.MethodDelete {
		s.runTokenAPIPrimaryAction(w, r, "revoke")
		return
	}
	if path == "/api/v1/server/preferences/tokens/primary" && r.Method == http.MethodPost {
		if _, ok := s.ownerBearerIdentity(r); ok || isOperatorBearer(r, s.cfg.Server.Token) {
			writeProblem(w, http.StatusConflict, "a valid token is already present")
			return
		}
		token, ownerID, prefix, err := s.createOwnerPrimary(r.Context())
		if err != nil {
			writeProblem(w, http.StatusServiceUnavailable, "token issuance is unavailable")
			return
		}
		s.auditOwnerToken(r, "token.created", ownerID, prefix, "issue")
		respondJSON(w, http.StatusCreated, map[string]string{"owner_token": token})
		return
	}
	if path == "/api/v1/server/preferences/tokens" {
		if r.Method == http.MethodGet {
			identity, ok := s.ownerBearerIdentity(r)
			if !ok || identity.Kind != "primary" {
				s.writeTokenAuthError(w, r, identity, ok)
				return
			}
			items, err := s.listOwnerTokens(r.Context(), identity.OwnerID)
			if err != nil {
				writeProblem(w, http.StatusServiceUnavailable, "token data is unavailable")
				return
			}
			respondJSON(w, http.StatusOK, map[string]interface{}{"tokens": items})
			return
		}
		if r.Method == http.MethodPost {
			identity, ok := s.ownerBearerIdentity(r)
			if !ok || identity.Kind != "primary" {
				s.writeTokenAuthError(w, r, identity, ok)
				return
			}
			var input struct {
				Name   string `json:"name"`
				Expiry string `json:"expiry"`
			}
			if err := decodeOwnerTokenJSON(w, r, &input); err != nil {
				writeProblem(w, http.StatusBadRequest, "a valid token request is required")
				return
			}
			token, item, err := s.createLinkedToken(r.Context(), identity.OwnerID, strings.TrimSpace(input.Name), input.Expiry)
			if err != nil {
				writeProblem(w, ownerTokenStatus(err), ownerTokenMessage(err))
				return
			}
			s.auditOwnerToken(r, "token.created", identity.OwnerID, item.Prefix, "linked")
			respondJSON(w, http.StatusCreated, map[string]interface{}{"token": token, "metadata": item})
			return
		}
		w.Header().Set("Allow", "GET, POST")
		writeProblem(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	parts := strings.Split(strings.TrimPrefix(path, "/api/v1/server/preferences/tokens/"), "/")
	if len(parts) == 2 && parts[0] == "primary" {
		s.runTokenAPIPrimaryAction(w, r, parts[1])
		return
	}
	if len(parts) == 2 {
		id, err := strconv.ParseInt(parts[0], 10, 64)
		if err != nil || id < 1 {
			writeProblem(w, http.StatusNotFound, "token not found")
			return
		}
		s.runTokenAPILinkedAction(w, r, id, parts[1])
		return
	}
	if len(parts) == 1 {
		id, err := strconv.ParseInt(parts[0], 10, 64)
		if err != nil || id < 1 {
			writeProblem(w, http.StatusNotFound, "token not found")
			return
		}
		s.runTokenAPILinkedAction(w, r, id, "")
		return
	}
	writeProblem(w, http.StatusNotFound, "token route not found")
}

func (s *Server) runTokenManagementAction(w http.ResponseWriter, r *http.Request, linkedID *int64, path string) {
	identity, ok := s.ownerCookieIdentity(w, r)
	if !ok || identity.Kind != "primary" {
		http.Redirect(w, r, "/server/preferences/tokens?error=restore", http.StatusSeeOther)
		return
	}
	if linkedID != nil {
		parts := strings.Split(strings.TrimPrefix(path, "/server/preferences/tokens/"), "/")
		if len(parts) != 2 {
			s.renderStatusError(w, r, http.StatusNotFound)
			return
		}
		s.runLinkedWebAction(w, r, identity, *linkedID, parts[1])
		return
	}
	switch path {
	case "/server/preferences/token/reveal":
		_, err := s.revealOwnerToken(r.Context(), identity.OwnerID, identity.TokenID)
		if err != nil {
			s.renderStatusError(w, r, http.StatusServiceUnavailable)
			return
		}
		s.auditOwnerToken(r, "token.revealed", identity.OwnerID, identity.Prefix, "primary")
		s.setOwnerTokenViewCookie(w, r, "primary")
		http.Redirect(w, r, "/server/preferences/tokens#primary", http.StatusSeeOther)
	case "/server/preferences/token/revoke":
		counts, err := s.revokeOwner(r.Context(), identity.OwnerID, r.PostFormValue("confirm"))
		if errors.Is(err, errOwnerConfirmation) {
			s.renderStatusError(w, r, http.StatusBadRequest)
			return
		}
		if err != nil {
			s.renderStatusError(w, r, http.StatusServiceUnavailable)
			return
		}
		s.auditOwnerRevocation(r, identity.OwnerID, counts, "web")
		s.clearOwnerTokenCookie(w, r)
		w.Header().Set("Clear-Site-Data", `"storage"`)
		http.Redirect(w, r, "/server/preferences/tokens", http.StatusSeeOther)
	case "/server/preferences/token/rotate":
		if r.PostFormValue("confirm") != "yes" {
			s.renderStatusError(w, r, http.StatusBadRequest)
			return
		}
		token, prefix, err := s.rotateOwnerToken(r.Context(), identity.OwnerID, identity.TokenID)
		if err != nil {
			s.renderStatusError(w, r, http.StatusServiceUnavailable)
			return
		}
		s.setOwnerTokenCookie(w, r, token)
		s.setOwnerTokenViewCookie(w, r, "primary")
		identity.Prefix = prefix
		s.auditOwnerToken(r, "token.rotated", identity.OwnerID, prefix, "primary")
		http.Redirect(w, r, "/server/preferences/tokens#primary", http.StatusSeeOther)
	case "/server/preferences/tokens", "/server/preferences/tokens/primary":
		expiry := r.PostFormValue("expiry")
		if custom := r.PostFormValue("custom_expiry"); custom != "" {
			expiry = custom
		}
		_, item, err := s.createLinkedToken(r.Context(), identity.OwnerID, strings.TrimSpace(r.PostFormValue("name")), expiry)
		if err != nil {
			http.Redirect(w, r, "/server/preferences/tokens?error="+url.QueryEscape(ownerTokenMessage(err)), http.StatusSeeOther)
			return
		}
		s.auditOwnerToken(r, "token.created", identity.OwnerID, item.Prefix, "linked")
		viewName := strconv.FormatInt(item.ID, 10)
		s.setOwnerTokenViewCookie(w, r, viewName)
		http.Redirect(w, r, "/server/preferences/tokens#token-"+viewName, http.StatusSeeOther)
	default:
		s.renderStatusError(w, r, http.StatusNotFound)
	}
}

func (s *Server) runLinkedWebAction(w http.ResponseWriter, r *http.Request, identity ownerTokenIdentity, id int64, action string) {
	switch action {
	case "reveal":
		_, prefix, err := s.revealLinkedToken(r.Context(), identity.OwnerID, id)
		if err != nil {
			s.renderStatusError(w, r, http.StatusNotFound)
			return
		}
		s.auditOwnerToken(r, "token.revealed", identity.OwnerID, prefix, "linked")
		viewName := strconv.FormatInt(id, 10)
		s.setOwnerTokenViewCookie(w, r, viewName)
		http.Redirect(w, r, "/server/preferences/tokens#token-"+viewName, http.StatusSeeOther)
	case "rotate":
		if r.PostFormValue("confirm") != "yes" {
			s.renderStatusError(w, r, http.StatusBadRequest)
			return
		}
		_, prefix, err := s.rotateLinkedToken(r.Context(), identity.OwnerID, id)
		if err != nil {
			s.renderStatusError(w, r, http.StatusNotFound)
			return
		}
		s.auditOwnerToken(r, "token.rotated", identity.OwnerID, prefix, "linked")
		viewName := strconv.FormatInt(id, 10)
		s.setOwnerTokenViewCookie(w, r, viewName)
		http.Redirect(w, r, "/server/preferences/tokens#token-"+viewName, http.StatusSeeOther)
	case "update":
		name, expiry := strings.TrimSpace(r.PostFormValue("name")), r.PostFormValue("expiry")
		if custom := r.PostFormValue("custom_expiry"); custom != "" {
			expiry = custom
		}
		if err := s.updateLinkedToken(r.Context(), identity.OwnerID, id, name, expiry); err != nil {
			http.Redirect(w, r, "/server/preferences/tokens?error="+url.QueryEscape(ownerTokenMessage(err))+"#token-"+strconv.FormatInt(id, 10), http.StatusSeeOther)
			return
		}
		http.Redirect(w, r, "/server/preferences/tokens#token-"+strconv.FormatInt(id, 10), http.StatusSeeOther)
	case "revoke":
		if r.PostFormValue("confirm") != "yes" {
			s.renderStatusError(w, r, http.StatusBadRequest)
			return
		}
		prefix, err := s.revokeLinkedToken(r.Context(), identity.OwnerID, id)
		if err != nil {
			s.renderStatusError(w, r, http.StatusNotFound)
			return
		}
		s.auditOwnerToken(r, "token.revoked", identity.OwnerID, prefix, "owner_revoked")
		http.Redirect(w, r, "/server/preferences/tokens#token-"+strconv.FormatInt(id, 10), http.StatusSeeOther)
	default:
		s.renderStatusError(w, r, http.StatusNotFound)
	}
}

func (s *Server) runTokenAPIPrimaryAction(w http.ResponseWriter, r *http.Request, action string) {
	identity, ok := s.ownerBearerIdentity(r)
	if !ok || identity.Kind != "primary" {
		s.writeTokenAuthError(w, r, identity, ok)
		return
	}
	if action == "revoke" {
		if r.Method != http.MethodDelete {
			w.Header().Set("Allow", http.MethodDelete)
			writeProblem(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		var input struct {
			Confirm string `json:"confirm"`
		}
		if err := decodeOwnerTokenJSON(w, r, &input); err != nil {
			writeProblem(w, http.StatusBadRequest, "a valid confirmation is required")
			return
		}
		counts, err := s.revokeOwner(r.Context(), identity.OwnerID, input.Confirm)
		if errors.Is(err, errOwnerConfirmation) {
			writeProblem(w, http.StatusBadRequest, "owner confirmation did not match")
			return
		}
		if err != nil {
			writeProblem(w, http.StatusServiceUnavailable, "owner token revocation is unavailable")
			return
		}
		s.auditOwnerRevocation(r, identity.OwnerID, counts, "api")
		respondJSON(w, http.StatusOK, map[string]int{"tokens": counts.Tokens, "resources": counts.Resources})
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeProblem(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	switch action {
	case "reveal":
		token, err := s.revealOwnerToken(r.Context(), identity.OwnerID, identity.TokenID)
		if err != nil {
			writeProblem(w, http.StatusServiceUnavailable, "token data is unavailable")
			return
		}
		s.auditOwnerToken(r, "token.revealed", identity.OwnerID, identity.Prefix, "primary")
		respondJSON(w, http.StatusOK, map[string]string{"token": token})
	case "rotate":
		token, prefix, err := s.rotateOwnerToken(r.Context(), identity.OwnerID, identity.TokenID)
		if err != nil {
			writeProblem(w, http.StatusServiceUnavailable, "token rotation is unavailable")
			return
		}
		s.auditOwnerToken(r, "token.rotated", identity.OwnerID, prefix, "primary")
		respondJSON(w, http.StatusOK, map[string]string{"token": token})
	default:
		writeProblem(w, http.StatusNotFound, "token route not found")
	}
}

func (s *Server) runTokenAPILinkedAction(w http.ResponseWriter, r *http.Request, id int64, action string) {
	identity, ok := s.ownerBearerIdentity(r)
	if !ok || identity.Kind != "primary" {
		s.writeTokenAuthError(w, r, identity, ok)
		return
	}
	if r.Method == http.MethodPost {
		switch action {
		case "reveal":
			token, prefix, err := s.revealLinkedToken(r.Context(), identity.OwnerID, id)
			if err != nil {
				writeProblem(w, http.StatusNotFound, "token not found")
				return
			}
			s.auditOwnerToken(r, "token.revealed", identity.OwnerID, prefix, "linked")
			respondJSON(w, http.StatusOK, map[string]string{"token": token})
			return
		case "rotate":
			token, prefix, err := s.rotateLinkedToken(r.Context(), identity.OwnerID, id)
			if err != nil {
				writeProblem(w, http.StatusNotFound, "token not found")
				return
			}
			s.auditOwnerToken(r, "token.rotated", identity.OwnerID, prefix, "linked")
			respondJSON(w, http.StatusOK, map[string]string{"token": token})
			return
		}
	}
	if r.Method == http.MethodPatch && action == "" {
		var input struct {
			Name   string `json:"name"`
			Expiry string `json:"expiry"`
		}
		if err := decodeOwnerTokenJSON(w, r, &input); err != nil {
			writeProblem(w, http.StatusBadRequest, "a valid token update is required")
			return
		}
		if err := s.updateLinkedToken(r.Context(), identity.OwnerID, id, strings.TrimSpace(input.Name), input.Expiry); err != nil {
			writeProblem(w, ownerTokenStatus(err), ownerTokenMessage(err))
			return
		}
		respondJSON(w, http.StatusOK, map[string]bool{"updated": true})
		return
	}
	if r.Method == http.MethodDelete && action == "" {
		prefix, err := s.revokeLinkedToken(r.Context(), identity.OwnerID, id)
		if err != nil {
			writeProblem(w, http.StatusNotFound, "token not found")
			return
		}
		s.auditOwnerToken(r, "token.revoked", identity.OwnerID, prefix, "owner_revoked")
		respondJSON(w, http.StatusOK, map[string]bool{"revoked": true})
		return
	}
	w.Header().Set("Allow", "POST, PATCH, DELETE")
	writeProblem(w, http.StatusMethodNotAllowed, "method not allowed")
}

func (s *Server) ownerCookieIdentity(w http.ResponseWriter, r *http.Request) (ownerTokenIdentity, bool) {
	canonical, canonicalErr := r.Cookie(ownerTokenCookieName)
	if canonicalErr == nil {
		identity, ok := s.resolveOwnerToken(r.Context(), canonical.Value)
		if ok && identity.Kind == "primary" {
			s.setOwnerTokenCookie(w, r, canonical.Value)
			if _, err := r.Cookie(ownerTokenLegacyCookieName); err == nil {
				s.clearLegacyOwnerTokenCookie(w, r)
			}
			return identity, true
		}
	}
	legacy, legacyErr := r.Cookie(ownerTokenLegacyCookieName)
	if legacyErr == nil && s.ownerLegacyCookieMigrationActive(r.Context(), time.Now()) {
		identity, ok := s.resolveOwnerToken(r.Context(), legacy.Value)
		if ok && identity.Kind == "primary" {
			s.setOwnerTokenCookie(w, r, legacy.Value)
			s.clearLegacyOwnerTokenCookie(w, r)
			return identity, true
		}
	}
	if canonicalErr == nil {
		s.clearOwnerTokenCookie(w, r)
	}
	if legacyErr == nil {
		s.clearLegacyOwnerTokenCookie(w, r)
	}
	return ownerTokenIdentity{}, false
}

func (s *Server) ownerLegacyCookieMigrationActive(ctx context.Context, now time.Time) bool {
	if s.database == nil || s.database.SQL == nil {
		return false
	}
	if now.IsZero() {
		now = time.Now()
	}
	var stored string
	if err := s.database.SQL.QueryRowContext(ctx, `SELECT value FROM config WHERE key = ?`, ownerTokenLegacyMigrationStartedKey).Scan(&stored); err != nil {
		return false
	}
	startedUnix, err := strconv.ParseInt(stored, 10, 64)
	if err != nil || startedUnix <= 0 {
		return false
	}
	deadline := time.Unix(startedUnix, 0).Add(ownerTokenCookieMaxAge(s.cfg.Server.Tokens.CookieMaxAge))
	return now.Before(deadline)
}

func (s *Server) initializeOwnerTokenLegacyMigration(ctx context.Context, now time.Time) error {
	if s.database == nil || s.database.SQL == nil {
		return nil
	}
	if now.IsZero() {
		now = time.Now()
	}
	startedAt := now.UTC().Unix()
	_, err := s.database.SQL.ExecContext(ctx, `INSERT OR IGNORE INTO config (key, value, type, updated_at) VALUES (?, ?, 'integer', ?)`, ownerTokenLegacyMigrationStartedKey, strconv.FormatInt(startedAt, 10), startedAt)
	return err
}

func (s *Server) ownerBearerIdentity(r *http.Request) (ownerTokenIdentity, bool) {
	return s.resolveOwnerToken(r.Context(), bearerValue(r.Header.Get("Authorization")))
}

func (s *Server) ownerRequestIdentity(w http.ResponseWriter, r *http.Request) (ownerTokenIdentity, bool) {
	if token := bearerValue(r.Header.Get("Authorization")); token != "" {
		return s.resolveOwnerToken(r.Context(), token)
	}
	return s.ownerCookieIdentity(w, r)
}

func (s *Server) resolveOwnerToken(ctx context.Context, token string) (ownerTokenIdentity, bool) {
	if s.database == nil || s.database.SQL == nil || !validOwnerTokenFormat(token) {
		return ownerTokenIdentity{}, false
	}
	hash := sha256.Sum256([]byte(token))
	var identity ownerTokenIdentity
	var storedHash string
	var revoked sql.NullInt64
	var expires sql.NullInt64
	err := s.database.SQL.QueryRowContext(ctx, `SELECT owner_id, id, kind, token_prefix, token_hash, revoked_at, expires_at FROM api_tokens WHERE token_hash = ? AND revoked_at IS NULL`, hex.EncodeToString(hash[:])).Scan(&identity.OwnerID, &identity.TokenID, &identity.Kind, &identity.Prefix, &storedHash, &revoked, &expires)
	if err != nil || subtle.ConstantTimeCompare([]byte(storedHash), []byte(hex.EncodeToString(hash[:]))) != 1 || revoked.Valid || expires.Valid && expires.Int64 <= time.Now().Unix() {
		return ownerTokenIdentity{}, false
	}
	identity.Prefix = token[:12]
	_, _ = s.database.SQL.ExecContext(ctx, `UPDATE api_tokens SET last_used_at = CASE WHEN last_used_at IS NULL OR last_used_at < ? THEN ? ELSE last_used_at END WHERE id = ?`, time.Now().Unix()-60, time.Now().Unix(), identity.TokenID)
	_, _ = s.database.SQL.ExecContext(ctx, `UPDATE owners SET last_seen_at = ? WHERE id = ?`, time.Now().Unix(), identity.OwnerID)
	return identity, true
}

func bearerValue(header string) string {
	parts := strings.Fields(header)
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
		return ""
	}
	return parts[1]
}

func validOwnerTokenFormat(token string) bool {
	if len(token) != 36 || !strings.HasPrefix(token, "own_") {
		return false
	}
	for _, char := range token[4:] {
		if (char < 'a' || char > 'z') && (char < 'A' || char > 'Z') && (char < '0' || char > '9') {
			return false
		}
	}
	return true
}

func generateOwnerToken() (string, error) {
	const alphabet = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"
	var output strings.Builder
	output.Grow(36)
	output.WriteString("own_")
	limit := big.NewInt(int64(len(alphabet)))
	for range 32 {
		value, err := rand.Int(rand.Reader, limit)
		if err != nil {
			return "", err
		}
		output.WriteByte(alphabet[value.Int64()])
	}
	return output.String(), nil
}

func (s *Server) createOwnerPrimary(ctx context.Context) (string, string, string, error) {
	if s.database == nil || s.database.SQL == nil {
		return "", "", "", fmt.Errorf("database unavailable")
	}
	token, err := generateOwnerToken()
	if err != nil {
		return "", "", "", err
	}
	ownerBytes := make([]byte, 16)
	if _, err := rand.Read(ownerBytes); err != nil {
		return "", "", "", err
	}
	ownerID := hex.EncodeToString(ownerBytes)
	enc, err := s.encryptOwnerToken(token)
	if err != nil {
		return "", "", "", err
	}
	hash := sha256.Sum256([]byte(token))
	prefix := token[:12]
	tx, err := s.database.SQL.BeginTx(ctx, nil)
	if err != nil {
		return "", "", "", err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `INSERT INTO owners (id, created_at, last_seen_at) VALUES (?, ?, ?)`, ownerID, time.Now().Unix(), time.Now().Unix()); err != nil {
		return "", "", "", err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO api_tokens (owner_id, kind, name, token_hash, token_prefix, token_last4, token_enc, created_at) VALUES (?, 'primary', NULL, ?, ?, ?, ?, ?)`, ownerID, hex.EncodeToString(hash[:]), prefix, token[len(token)-4:], enc, time.Now().Unix()); err != nil {
		return "", "", "", err
	}
	if err := tx.Commit(); err != nil {
		return "", "", "", err
	}
	return token, ownerID, prefix, nil
}

func (s *Server) encryptOwnerToken(token string) (string, error) {
	key, err := base64.StdEncoding.DecodeString(s.cfg.Server.Security.EncryptionKey)
	if err != nil || len(key) != 32 {
		return "", fmt.Errorf("owner token encryption key is unavailable")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(append(nonce, gcm.Seal(nil, nonce, []byte(token), nil)...)), nil
}

func (s *Server) decryptOwnerToken(value string) (string, error) {
	key, err := base64.StdEncoding.DecodeString(s.cfg.Server.Security.EncryptionKey)
	if err != nil || len(key) != 32 {
		return "", fmt.Errorf("owner token encryption key is unavailable")
	}
	sealed, err := base64.StdEncoding.DecodeString(value)
	if err != nil {
		return "", err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	if len(sealed) < gcm.NonceSize() {
		return "", fmt.Errorf("encrypted token is truncated")
	}
	plain, err := gcm.Open(nil, sealed[:gcm.NonceSize()], sealed[gcm.NonceSize():], nil)
	return string(plain), err
}

func (s *Server) migrateOwnerTokenLast4(ctx context.Context) error {
	if s.database == nil || s.database.SQL == nil {
		return nil
	}
	rows, err := s.database.SQL.QueryContext(ctx, `SELECT id, token_enc FROM api_tokens WHERE token_last4 = ''`)
	if err != nil {
		return err
	}
	type legacyToken struct {
		id        int64
		encrypted string
	}
	var pending []legacyToken
	for rows.Next() {
		var item legacyToken
		if err := rows.Scan(&item.id, &item.encrypted); err != nil {
			_ = rows.Close()
			return err
		}
		pending = append(pending, item)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	for _, item := range pending {
		token, err := s.decryptOwnerToken(item.encrypted)
		if err != nil || !validOwnerTokenFormat(token) {
			return fmt.Errorf("migrate owner-token mask for token %d: encrypted token cannot be read", item.id)
		}
		if _, err := s.database.SQL.ExecContext(ctx, `UPDATE api_tokens SET token_last4 = ? WHERE id = ? AND token_last4 = ''`, token[len(token)-4:], item.id); err != nil {
			return err
		}
	}
	return nil
}

func (s *Server) setOwnerTokenCookie(w http.ResponseWriter, r *http.Request, token string) {
	maxAge := ownerTokenCookieMaxAge(s.cfg.Server.Tokens.CookieMaxAge)
	http.SetCookie(w, &http.Cookie{Name: ownerTokenCookieName, Value: token, Path: "/", MaxAge: int(maxAge.Seconds()), Expires: time.Now().Add(maxAge), HttpOnly: true, Secure: ownerTokenCookieSecure(r), SameSite: http.SameSiteStrictMode})
}

func (s *Server) setOwnerTokenViewCookie(w http.ResponseWriter, r *http.Request, viewName string) {
	s.clearOwnerTokenViewCookies(w, r)
	maxAge := int(ownerTokenViewCookieLifetime.Seconds())
	http.SetCookie(w, &http.Cookie{Name: ownerTokenViewCookieName(), Value: viewName, Path: "/server/preferences/tokens", MaxAge: maxAge, Expires: time.Now().Add(ownerTokenViewCookieLifetime), HttpOnly: true, Secure: ownerTokenCookieSecure(r), SameSite: http.SameSiteStrictMode})
}

func ownerTokenViewCookie(r *http.Request) string {
	cookie, err := r.Cookie(ownerTokenViewCookieName())
	if err != nil {
		return ""
	}
	return cookie.Value
}

func ownerTokenViewCookieName() string {
	projectName := strings.SplitN(ownerTokenCookieName, "_owner_token_", 2)[0]
	return projectName + "_token_view"
}

func (s *Server) clearOwnerTokenViewCookies(w http.ResponseWriter, r *http.Request) {
	for _, cookie := range r.Cookies() {
		if cookie.Name != ownerTokenViewCookieName() {
			continue
		}
		http.SetCookie(w, &http.Cookie{Name: cookie.Name, Value: "", Path: "/server/preferences/tokens", MaxAge: -1, Expires: time.Unix(1, 0), HttpOnly: true, Secure: ownerTokenCookieSecure(r), SameSite: http.SameSiteStrictMode})
	}
}

func ownerTokenCookieSecure(r *http.Request) bool {
	if r == nil {
		return true
	}
	host := r.Host
	if host == "" && r.URL != nil {
		host = r.URL.Host
	}
	if parsed, err := url.Parse("//" + host); err == nil && parsed.Hostname() != "" {
		host = parsed.Hostname()
	}
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	return !strings.HasSuffix(host, ".i2p")
}

func ownerTokenCookieMaxAge(value string) time.Duration {
	value = strings.TrimSpace(value)
	if strings.HasSuffix(value, "y") {
		years, err := strconv.Atoi(strings.TrimSuffix(value, "y"))
		if err == nil && years > 0 && years <= 20 {
			return time.Duration(years) * 365 * 24 * time.Hour
		}
	}
	if strings.HasSuffix(value, "d") {
		days, err := strconv.Atoi(strings.TrimSuffix(value, "d"))
		if err == nil && days > 0 && days <= 7300 {
			return time.Duration(days) * 24 * time.Hour
		}
	}
	if duration, err := time.ParseDuration(value); err == nil && duration > 0 && duration <= 20*365*24*time.Hour {
		return duration
	}
	return 365 * 24 * time.Hour
}

func (s *Server) clearOwnerTokenCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{Name: ownerTokenCookieName, Value: "", Path: "/", MaxAge: -1, Expires: time.Unix(1, 0), HttpOnly: true, Secure: ownerTokenCookieSecure(r), SameSite: http.SameSiteStrictMode})
}

func (s *Server) clearLegacyOwnerTokenCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{Name: ownerTokenLegacyCookieName, Value: "", Path: "/", MaxAge: -1, Expires: time.Unix(1, 0), HttpOnly: true, Secure: ownerTokenCookieSecure(r), SameSite: http.SameSiteStrictMode})
}

func (s *Server) listOwnerTokens(ctx context.Context, ownerID string) ([]ownerTokenListItem, error) {
	rows, err := s.database.SQL.QueryContext(ctx, `SELECT id, COALESCE(name, ''), token_prefix, token_last4, created_at, last_used_at, expires_at, revoked_at FROM api_tokens WHERE owner_id = ? ORDER BY kind = 'linked', created_at, id`, ownerID)
	if err != nil {
		return nil, err
	}
	defer closeAndLog(rows, "owner token rows")
	items := make([]ownerTokenListItem, 0)
	for rows.Next() {
		var item ownerTokenListItem
		if err := rows.Scan(&item.ID, &item.Name, &item.Prefix, &item.Last4, &item.CreatedAt, &item.LastUsed, &item.ExpiresAt, &item.RevokedAt); err != nil {
			return nil, err
		}
		item.Masked = maskOwnerTokenLast4(item.Last4)
		item.Status = "active"
		item.CreatedDisplay = time.Unix(item.CreatedAt, 0).UTC().Format("2006-01-02 15:04 UTC")
		if item.LastUsed.Valid {
			lastUsed := item.LastUsed.Int64
			item.LastUsedAt = &lastUsed
			item.LastUsedDisplay = time.Unix(lastUsed, 0).UTC().Format("2006-01-02 15:04 UTC")
		} else {
			item.LastUsedDisplay = "Never"
		}
		if item.ExpiresAt.Valid {
			expiresAt := item.ExpiresAt.Int64
			item.ExpiresAtValue = &expiresAt
			item.ExpiresDisplay = time.Unix(expiresAt, 0).UTC().Format("2006-01-02 15:04 UTC")
		} else {
			item.ExpiresDisplay = "Never"
		}
		if item.RevokedAt.Valid {
			item.Status = "revoked"
		} else if item.ExpiresAt.Valid && item.ExpiresAt.Int64 <= time.Now().Unix() {
			item.Status = "expired"
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func maskOwnerTokenLast4(last4 string) string {
	if len(last4) != 4 {
		return "own_••••••••••••••••••••••••"
	}
	return "own_••••••••••••••••••••••••" + last4
}

func (s *Server) revealOwnerToken(ctx context.Context, ownerID string, tokenID int64) (string, error) {
	var encrypted string
	if err := s.database.SQL.QueryRowContext(ctx, `SELECT token_enc FROM api_tokens WHERE owner_id = ? AND id = ? AND kind = 'primary' AND revoked_at IS NULL`, ownerID, tokenID).Scan(&encrypted); err != nil {
		return "", err
	}
	return s.decryptOwnerToken(encrypted)
}

func (s *Server) rotateOwnerToken(ctx context.Context, ownerID string, tokenID int64) (string, string, error) {
	token, err := generateOwnerToken()
	if err != nil {
		return "", "", err
	}
	enc, err := s.encryptOwnerToken(token)
	if err != nil {
		return "", "", err
	}
	hash := sha256.Sum256([]byte(token))
	prefix := token[:12]
	result, err := s.database.SQL.ExecContext(ctx, `UPDATE api_tokens SET token_hash = ?, token_prefix = ?, token_last4 = ?, token_enc = ?, rotated_at = ? WHERE owner_id = ? AND id = ? AND kind = 'primary' AND revoked_at IS NULL`, hex.EncodeToString(hash[:]), prefix, token[len(token)-4:], enc, time.Now().Unix(), ownerID, tokenID)
	if err != nil {
		return "", "", err
	}
	count, err := result.RowsAffected()
	if err != nil || count != 1 {
		return "", "", sql.ErrNoRows
	}
	return token, prefix, nil
}

func (s *Server) createLinkedToken(ctx context.Context, ownerID, name, expiry string) (string, ownerTokenListItem, error) {
	if len(name) < 1 || len(name) > 64 || strings.TrimSpace(name) != name {
		return "", ownerTokenListItem{}, errOwnerTokenName
	}
	expiresAt, err := parseOwnerTokenExpiry(expiry)
	if err != nil {
		return "", ownerTokenListItem{}, err
	}
	var count int
	if err := s.database.SQL.QueryRowContext(ctx, `SELECT COUNT(*) FROM api_tokens WHERE owner_id = ? AND kind = 'linked' AND revoked_at IS NULL AND (expires_at IS NULL OR expires_at > ?)`, ownerID, time.Now().Unix()).Scan(&count); err != nil {
		return "", ownerTokenListItem{}, err
	}
	maxLinked := s.cfg.Server.Tokens.MaxLinked
	if maxLinked <= 0 {
		maxLinked = 25
	}
	if count >= maxLinked {
		return "", ownerTokenListItem{}, errOwnerTokenLimit
	}
	var duplicate int
	if err := s.database.SQL.QueryRowContext(ctx, `SELECT COUNT(*) FROM api_tokens WHERE owner_id = ? AND kind = 'linked' AND lower(name) = lower(?)`, ownerID, name).Scan(&duplicate); err != nil {
		return "", ownerTokenListItem{}, err
	}
	if duplicate > 0 {
		return "", ownerTokenListItem{}, errOwnerTokenDuplicate
	}
	token, err := generateOwnerToken()
	if err != nil {
		return "", ownerTokenListItem{}, err
	}
	enc, err := s.encryptOwnerToken(token)
	if err != nil {
		return "", ownerTokenListItem{}, err
	}
	hash := sha256.Sum256([]byte(token))
	now := time.Now().Unix()
	var expires interface{}
	if expiresAt != 0 {
		expires = expiresAt
	}
	result, err := s.database.SQL.ExecContext(ctx, `INSERT INTO api_tokens (owner_id, kind, name, token_hash, token_prefix, token_last4, token_enc, created_at, expires_at) VALUES (?, 'linked', ?, ?, ?, ?, ?, ?, ?)`, ownerID, name, hex.EncodeToString(hash[:]), token[:12], token[len(token)-4:], enc, now, expires)
	if err != nil {
		return "", ownerTokenListItem{}, err
	}
	id, err := result.LastInsertId()
	if err != nil {
		return "", ownerTokenListItem{}, err
	}
	item := ownerTokenListItem{ID: id, Name: name, Prefix: token[:12], Last4: token[len(token)-4:], Masked: maskOwnerTokenLast4(token[len(token)-4:]), CreatedAt: now, CreatedDisplay: time.Unix(now, 0).UTC().Format("2006-01-02 15:04 UTC"), LastUsedDisplay: "Never", ExpiresDisplay: "Never", Status: "active"}
	if expiresAt != 0 {
		item.ExpiresAt = sql.NullInt64{Int64: expiresAt, Valid: true}
		item.ExpiresAtValue = &expiresAt
		item.ExpiresDisplay = time.Unix(expiresAt, 0).UTC().Format("2006-01-02 15:04 UTC")
	}
	return token, item, nil
}

func parseOwnerTokenExpiry(value string) (int64, error) {
	now := time.Now()
	switch value {
	case "", "never":
		return 0, nil
	case "7d":
		return now.Add(7 * 24 * time.Hour).Unix(), nil
	case "30d":
		return now.Add(30 * 24 * time.Hour).Unix(), nil
	case "90d":
		return now.Add(90 * 24 * time.Hour).Unix(), nil
	case "1y":
		return now.AddDate(1, 0, 0).Unix(), nil
	}
	if day, err := time.Parse("2006-01-02", value); err == nil {
		end := day.Add(24*time.Hour - time.Second)
		if end.After(now) {
			return end.Unix(), nil
		}
	}
	return 0, errOwnerTokenExpiry
}

func (s *Server) revealLinkedToken(ctx context.Context, ownerID string, id int64) (string, string, error) {
	var encrypted, prefix string
	if err := s.database.SQL.QueryRowContext(ctx, `SELECT token_enc, token_prefix FROM api_tokens WHERE owner_id = ? AND id = ? AND kind = 'linked' AND revoked_at IS NULL`, ownerID, id).Scan(&encrypted, &prefix); err != nil {
		return "", "", err
	}
	token, err := s.decryptOwnerToken(encrypted)
	return token, prefix, err
}

func (s *Server) rotateLinkedToken(ctx context.Context, ownerID string, id int64) (string, string, error) {
	token, err := generateOwnerToken()
	if err != nil {
		return "", "", err
	}
	enc, err := s.encryptOwnerToken(token)
	if err != nil {
		return "", "", err
	}
	hash := sha256.Sum256([]byte(token))
	result, err := s.database.SQL.ExecContext(ctx, `UPDATE api_tokens SET token_hash = ?, token_prefix = ?, token_last4 = ?, token_enc = ?, rotated_at = ? WHERE owner_id = ? AND id = ? AND kind = 'linked' AND revoked_at IS NULL`, hex.EncodeToString(hash[:]), token[:12], token[len(token)-4:], enc, time.Now().Unix(), ownerID, id)
	if err != nil {
		return "", "", err
	}
	count, err := result.RowsAffected()
	if err != nil || count != 1 {
		return "", "", sql.ErrNoRows
	}
	return token, token[:12], nil
}

func (s *Server) updateLinkedToken(ctx context.Context, ownerID string, id int64, name, expiry string) error {
	if len(name) < 1 || len(name) > 64 || strings.TrimSpace(name) != name {
		return errOwnerTokenName
	}
	expiresAt, err := parseOwnerTokenExpiry(expiry)
	if err != nil {
		return err
	}
	var duplicate int
	if err := s.database.SQL.QueryRowContext(ctx, `SELECT COUNT(*) FROM api_tokens WHERE owner_id = ? AND kind = 'linked' AND lower(name) = lower(?) AND id != ?`, ownerID, name, id).Scan(&duplicate); err != nil {
		return err
	}
	if duplicate > 0 {
		return errOwnerTokenDuplicate
	}
	var expires interface{}
	if expiresAt != 0 {
		expires = expiresAt
	}
	result, err := s.database.SQL.ExecContext(ctx, `UPDATE api_tokens SET name = ?, expires_at = ? WHERE owner_id = ? AND id = ? AND kind = 'linked' AND revoked_at IS NULL`, name, expires, ownerID, id)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil || count != 1 {
		return sql.ErrNoRows
	}
	return nil
}

func (s *Server) revokeLinkedToken(ctx context.Context, ownerID string, id int64) (string, error) {
	var prefix string
	if err := s.database.SQL.QueryRowContext(ctx, `SELECT token_prefix FROM api_tokens WHERE owner_id = ? AND id = ? AND kind = 'linked' AND revoked_at IS NULL`, ownerID, id).Scan(&prefix); err != nil {
		return "", err
	}
	result, err := s.database.SQL.ExecContext(ctx, `UPDATE api_tokens SET revoked_at = ?, revoked_reason = 'owner_revoked' WHERE owner_id = ? AND id = ? AND kind = 'linked' AND revoked_at IS NULL`, time.Now().Unix(), ownerID, id)
	if err != nil {
		return "", err
	}
	count, err := result.RowsAffected()
	if err != nil || count != 1 {
		return "", sql.ErrNoRows
	}
	return prefix, nil
}

func (s *Server) revokeOwner(ctx context.Context, ownerID, confirmation string) (ownerRevocationCounts, error) {
	var counts ownerRevocationCounts
	var last4 string
	tx, err := s.database.SQL.BeginTx(ctx, nil)
	if err != nil {
		return counts, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := tx.QueryRowContext(ctx, `SELECT token_last4 FROM api_tokens WHERE owner_id = ? AND kind = 'primary' AND revoked_at IS NULL`, ownerID).Scan(&last4); err != nil {
		return counts, err
	}
	if len(confirmation) != len(last4) || subtle.ConstantTimeCompare([]byte(confirmation), []byte(last4)) != 1 {
		return counts, errOwnerConfirmation
	}
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM api_tokens WHERE owner_id = ?`, ownerID).Scan(&counts.Tokens); err != nil {
		return counts, err
	}
	result, err := tx.ExecContext(ctx, `DELETE FROM owners WHERE id = ?`, ownerID)
	if err != nil {
		return counts, err
	}
	deleted, err := result.RowsAffected()
	if err != nil || deleted != 1 {
		return counts, sql.ErrNoRows
	}
	counts.Resources = 0
	if err := tx.Commit(); err != nil {
		return counts, err
	}
	return counts, nil
}

func (s *Server) auditOwnerRevocation(r *http.Request, ownerID string, counts ownerRevocationCounts, source string) {
	if s.database == nil || s.database.SQL == nil {
		return
	}
	details, _ := json.Marshal(map[string]interface{}{"owner_id": ownerID, "scope": "owner", "tokens": counts.Tokens, "resources": counts.Resources, "source": source})
	_, _ = s.database.SQL.ExecContext(r.Context(), `INSERT INTO audit_log (timestamp, level, category, action, actor_ip, target_type, target_id, details, success) VALUES (?, 'info', 'token', 'token.revoked', ?, 'owner', ?, ?, 1)`, time.Now().Unix(), clientIP(r), ownerID, string(details))
	_ = logging.RecordAudit(logging.AuditRecord{Event: "token.revoked", Category: "authentication", Severity: "info", Actor: logging.AuditActor{Type: "owner", ID: ownerID, IP: clientIP(r)}, Target: map[string]any{"type": "owner", "id": ownerID}, Details: map[string]any{"scope": "owner", "tokens": counts.Tokens, "resources": counts.Resources}, Result: "success", Source: source, UserAgent: r.UserAgent()})
}

func ownerTokenStrictAction(path, method string) bool {
	if path == "/api/v1/server/preferences/tokens/primary" && method == http.MethodDelete {
		return true
	}
	if method != http.MethodPost {
		return false
	}
	if path == "/server/preferences/token/create" || path == "/server/preferences/tokens" || path == "/server/preferences/token/restore" ||
		path == "/server/preferences/token/reveal" || path == "/server/preferences/token/rotate" || path == "/server/preferences/token/revoke" ||
		path == "/api/v1/server/preferences/tokens/primary" ||
		path == "/api/v1/server/preferences/tokens/primary/reveal" ||
		path == "/api/v1/server/preferences/tokens/primary/rotate" || path == "/api/v1/server/preferences/tokens" {
		return true
	}
	for _, prefix := range []string{"/server/preferences/tokens/", "/api/v1/server/preferences/tokens/"} {
		if strings.HasSuffix(path, "/reveal") || strings.HasSuffix(path, "/rotate") {
			return strings.HasPrefix(path, prefix)
		}
	}
	return false
}

func (s *Server) auditOwnerToken(r *http.Request, action, ownerID, prefix, source string) {
	if s.database == nil || s.database.SQL == nil {
		return
	}
	details, _ := json.Marshal(map[string]string{"owner_id": ownerID, "token_prefix": prefix, "source": source})
	_, _ = s.database.SQL.ExecContext(r.Context(), `INSERT INTO audit_log (timestamp, level, category, action, actor_ip, target_type, target_id, details, success) VALUES (?, 'info', 'token', ?, ?, 'owner', ?, ?, 1)`, time.Now().Unix(), action, clientIP(r), ownerID, string(details))
	_ = logging.RecordAudit(logging.AuditRecord{Event: action, Category: "authentication", Severity: "info", Actor: logging.AuditActor{Type: "owner", ID: ownerID, IP: clientIP(r)}, Target: map[string]any{"type": "owner", "id": ownerID}, Details: map[string]any{"token_prefix": prefix, "operation": source}, Result: "success", Source: ownerTokenAuditSource(r), UserAgent: r.UserAgent()})
}

func ownerTokenAuditSource(r *http.Request) string {
	if strings.HasPrefix(r.URL.Path, "/mcp") {
		return "mcp"
	}
	if strings.HasPrefix(r.URL.Path, "/api/") {
		return "api"
	}
	return "web"
}

func clientIP(r *http.Request) string {
	return resolvedClientIP(r)
}

func (s *Server) writeTokenAuthError(w http.ResponseWriter, r *http.Request, identity ownerTokenIdentity, ok bool) {
	if !ok {
		_ = logging.RecordAudit(logging.AuditRecord{Event: "authentication.failed", Category: "authentication", Severity: "warn", Actor: logging.AuditActor{Type: "anonymous", IP: clientIP(r)}, Details: map[string]any{"reason": "invalid_or_revoked_token"}, Result: "failure", Source: ownerTokenAuditSource(r), UserAgent: r.UserAgent()})
		w.Header().Set("WWW-Authenticate", `Bearer realm="anime"`)
		writeProblem(w, http.StatusUnauthorized, "a valid primary owner token is required")
		return
	}
	if identity.Kind != "primary" {
		_ = logging.RecordAudit(logging.AuditRecord{Event: "authentication.insufficient_scope", Category: "authentication", Severity: "warn", Actor: logging.AuditActor{Type: "owner", ID: identity.OwnerID, IP: clientIP(r)}, Details: map[string]any{"reason": "primary_token_required"}, Result: "failure", Source: ownerTokenAuditSource(r), UserAgent: r.UserAgent()})
		writeProblem(w, http.StatusForbidden, "primary token required")
		return
	}
	_ = logging.RecordAudit(logging.AuditRecord{Event: "authentication.failed", Category: "authentication", Severity: "warn", Actor: logging.AuditActor{Type: "owner", ID: identity.OwnerID, IP: clientIP(r)}, Details: map[string]any{"reason": "primary_token_required"}, Result: "failure", Source: ownerTokenAuditSource(r), UserAgent: r.UserAgent()})
	writeProblem(w, http.StatusUnauthorized, "a valid primary owner token is required")
}

func isOperatorBearer(r *http.Request, configured string) bool {
	token := bearerValue(r.Header.Get("Authorization"))
	if token == "" || configured == "" {
		return false
	}
	want, got := sha256.Sum256([]byte(configured)), sha256.Sum256([]byte(token))
	return subtle.ConstantTimeCompare(want[:], got[:]) == 1
}

func (s *Server) mcpOwnerIdentity(r *http.Request) (ownerTokenIdentity, bool) {
	if isOperatorBearer(r, s.cfg.Server.Token) {
		return ownerTokenIdentity{Kind: "operator"}, true
	}
	return s.ownerBearerIdentity(r)
}

func (s *Server) writeMCPUnauthorized(w http.ResponseWriter) {
	w.Header().Set("WWW-Authenticate", `Bearer realm="anime"`)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusUnauthorized)
	_ = json.NewEncoder(w).Encode(map[string]interface{}{"jsonrpc": "2.0", "id": nil, "error": map[string]interface{}{"code": -32001, "message": "A valid Bearer token is required"}})
}

func decodeOwnerTokenJSON(w http.ResponseWriter, r *http.Request, target interface{}) error {
	if !strings.Contains(strings.ToLower(r.Header.Get("Content-Type")), "application/json") {
		return fmt.Errorf("expected application/json")
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	var trailing interface{}
	if err := decoder.Decode(&trailing); err == io.EOF {
		return nil
	}
	return fmt.Errorf("request must contain one JSON value")
}

var (
	errOwnerTokenName      = fmt.Errorf("token name must contain 1 to 64 characters")
	errOwnerTokenLimit     = fmt.Errorf("active linked token limit reached")
	errOwnerTokenDuplicate = fmt.Errorf("token name is already used")
	errOwnerTokenExpiry    = fmt.Errorf("expiry must be never, 7d, 30d, 90d, 1y, or a future date")
)

func ownerTokenStatus(err error) int {
	switch err {
	case errOwnerTokenName, errOwnerTokenExpiry, errOwnerTokenDuplicate:
		return http.StatusBadRequest
	case errOwnerTokenLimit:
		return http.StatusConflict
	default:
		return http.StatusServiceUnavailable
	}
}

func ownerTokenMessage(err error) string {
	if err == nil {
		return "token request failed"
	}
	if err == errOwnerTokenName || err == errOwnerTokenExpiry || err == errOwnerTokenDuplicate || err == errOwnerTokenLimit {
		return err.Error()
	}
	return "token request failed"
}
