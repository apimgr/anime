package server

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"time"

	"github.com/apimgr/anime/src/common/i18n"
)

func (s *Server) handleAuthCheck(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	token := bearerValue(r.Header.Get("Authorization"))
	if token == "" {
		s.writeAuthCheckUnauthorized(w, r)
		return
	}
	if configured := s.cfg.Server.Token; configured != "" && secureTokenEqual(configured, token) {
		writeAuthCheckResponse(w, "operator")
		return
	}
	if s.ownerTokenValidWithoutTouch(r.Context(), token) {
		writeAuthCheckResponse(w, "owner")
		return
	}
	s.writeAuthCheckUnauthorized(w, r)
}

func (s *Server) writeAuthCheckUnauthorized(w http.ResponseWriter, r *http.Request) {
	writeProblem(w, http.StatusUnauthorized, i18n.Translate(s.resolvedLanguage(r), "swagger.mcp_auth"))
}

func (s *Server) ownerTokenValidWithoutTouch(ctx context.Context, token string) bool {
	_, ok := s.ownerTokenIdentityWithoutTouch(ctx, token)
	return ok
}

func (s *Server) ownerTokenIdentityWithoutTouch(ctx context.Context, token string) (ownerTokenIdentity, bool) {
	if s.database == nil || s.database.SQL == nil || !validOwnerTokenFormat(token) {
		return ownerTokenIdentity{}, false
	}
	hash := sha256.Sum256([]byte(token))
	want := hex.EncodeToString(hash[:])
	var identity ownerTokenIdentity
	var stored string
	var revoked sql.NullInt64
	var expires sql.NullInt64
	err := s.database.SQL.QueryRowContext(ctx, `SELECT owner_id, id, kind, token_prefix, token_hash, revoked_at, expires_at FROM api_tokens WHERE token_hash = ? AND revoked_at IS NULL`, want).Scan(&identity.OwnerID, &identity.TokenID, &identity.Kind, &identity.Prefix, &stored, &revoked, &expires)
	if err != nil || revoked.Valid || expires.Valid && expires.Int64 <= time.Now().Unix() || !secureTokenEqual(stored, want) {
		return ownerTokenIdentity{}, false
	}
	return identity, true
}

func secureTokenEqual(left, right string) bool {
	leftHash := sha256.Sum256([]byte(left))
	rightHash := sha256.Sum256([]byte(right))
	return subtle.ConstantTimeCompare(leftHash[:], rightHash[:]) == 1
}

func writeAuthCheckResponse(w http.ResponseWriter, kind string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(map[string]string{"kind": kind})
}
