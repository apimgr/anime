package server

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/apimgr/anime/src/config"
	"github.com/redis/go-redis/v9"
)

type rateLimitResult struct {
	Allowed    bool
	RetryAfter time.Duration
}

func (s *Server) configuredRateLimit() func(http.Handler) http.Handler {
	settings := normalizeRateLimitConfig(s.cfg.Server.RateLimit)
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx := r.Context()
			ip := resolvedClientIP(r)
			identity, validOwner := ownerTokenIdentity{}, false
			if r.URL.Path == "/api/v1/server/auth/check" {
				identity, validOwner = s.ownerTokenIdentityWithoutTouch(ctx, bearerValue(r.Header.Get("Authorization")))
			} else {
				identity, validOwner = s.ownerBearerIdentity(r)
			}
			if !validOwner && strings.HasPrefix(r.URL.Path, "/server/") {
				identity, validOwner = s.ownerCookieIdentity(w, r)
			}
			operator := isOperatorBearer(r, s.cfg.Server.Token)
			hasAuthorization := strings.TrimSpace(r.Header.Get("Authorization")) != ""
			if hasAuthorization && !validOwner && !operator {
				authFailures := authFailureThreshold(settings.AuthFailures)
				result, err := s.consumeRateLimit(ctx, "ip:"+ip+":auth_failures", authFailures)
				if err != nil {
					s.rateLimitStoreFailure(w, r, err)
					return
				}
				if !result.Allowed {
					s.rejectRateLimit(w, r, result.RetryAfter)
					return
				}
			} else {
				result, err := s.peekRateLimit(ctx, "ip:"+ip+":auth_failures", authFailureThreshold(settings.AuthFailures))
				if err != nil {
					s.rateLimitStoreFailure(w, r, err)
					return
				}
				if !result.Allowed {
					s.rejectRateLimit(w, r, result.RetryAfter)
					return
				}
			}

			operatorToken := ""
			if operator {
				operatorToken = bearerValue(r.Header.Get("Authorization"))
			}
			scope := routeRateLimitScope(r, ip, identity, validOwner, operatorToken)

			if ownerTokenStrictAction(r.URL.Path, r.Method) {
				strictScope := scope
				if validOwner {
					strictScope = "owner:" + identity.OwnerID
				}
				if !validOwner && !operator && strings.HasPrefix(r.URL.Path, "/server/preferences/token") {
					if cookieIdentity, ok := s.ownerCookieIdentity(w, r); ok {
						strictScope = "owner:" + cookieIdentity.OwnerID
					}
				}
				if !validOwner && !operator && !strings.HasPrefix(strictScope, "ip:") && !strings.HasPrefix(strictScope, "owner:") {
					strictScope = "ip:" + ip
				}
				result, err := s.consumeRateLimit(ctx, strictScope+":strict", settings.Strict)
				if err != nil {
					s.rateLimitStoreFailure(w, r, err)
					return
				}
				if !result.Allowed {
					s.rejectRateLimit(w, r, result.RetryAfter)
					return
				}
			}

			class, setting := rateLimitClass(r, settings)
			result, err := s.consumeRateLimit(ctx, scope+":"+class, setting)
			if err != nil {
				s.rateLimitStoreFailure(w, r, err)
				return
			}
			if !result.Allowed {
				s.rejectRateLimit(w, r, result.RetryAfter)
				return
			}
			burst := config.RateLimitWindow{Requests: settings.GlobalBurst, Window: 60}
			result, err = s.consumeRateLimit(ctx, scope+":global", burst)
			if err != nil {
				s.rateLimitStoreFailure(w, r, err)
				return
			}
			if !result.Allowed {
				s.rejectRateLimit(w, r, result.RetryAfter)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func routeRateLimitScope(r *http.Request, ip string, identity ownerTokenIdentity, validOwner bool, operatorToken string) string {
	if strings.HasPrefix(r.URL.Path, "/api/v1/server/reports/") {
		return "ip:" + ip
	}
	return clientRateLimitScope(r, ip, identity, validOwner, operatorToken)
}

func clientRateLimitScope(r *http.Request, ip string, identity ownerTokenIdentity, validOwner bool, operatorToken string) string {
	scope := "ip:" + ip
	if validOwner {
		scope = "token:" + strconv.FormatInt(identity.TokenID, 10)
	} else if operatorToken != "" {
		digest := sha256.Sum256([]byte(operatorToken))
		scope = "token:operator-" + hex.EncodeToString(digest[:])
	}
	if network, ok := r.Context().Value(overlayNetworkContextKey{}).(string); ok && network == "tor" {
		if circuitID, ok := r.Context().Value(torCircuitIDContextKey{}).(string); ok && circuitID != "" {
			return "tor:" + circuitID
		}
		return "tor"
	}
	return scope
}

func authFailureThreshold(setting config.RateLimitWindow) config.RateLimitWindow {
	if setting.Requests > 1 {
		setting.Requests--
	}
	return setting
}

func normalizeRateLimitConfig(settings config.RateLimitConfig) config.RateLimitConfig {
	defaults := config.RateLimitConfig{
		Read:         config.RateLimitWindow{Requests: 120, Window: 60},
		Write:        config.RateLimitWindow{Requests: 10, Window: 60},
		Health:       config.RateLimitWindow{Requests: 120, Window: 60},
		Strict:       config.RateLimitWindow{Requests: 10, Window: 900},
		AuthFailures: config.RateLimitWindow{Requests: 5, Window: 900},
		GlobalBurst:  240,
	}
	if settings.Read.Requests > 0 {
		defaults.Read = settings.Read
	}
	if settings.Write.Requests > 0 {
		defaults.Write = settings.Write
	}
	if settings.Health.Requests > 0 {
		defaults.Health = settings.Health
	}
	if settings.Strict.Requests > 0 {
		defaults.Strict = settings.Strict
	}
	if settings.AuthFailures.Requests > 0 {
		defaults.AuthFailures = settings.AuthFailures
	}
	if settings.GlobalBurst > 0 {
		defaults.GlobalBurst = settings.GlobalBurst
	}
	for _, setting := range []*config.RateLimitWindow{&defaults.Read, &defaults.Write, &defaults.Health, &defaults.Strict, &defaults.AuthFailures} {
		if setting.Window <= 0 {
			setting.Window = 60
		}
	}
	return defaults
}

func rateLimitClass(r *http.Request, settings config.RateLimitConfig) (string, config.RateLimitWindow) {
	switch r.URL.Path {
	case "/server/healthz", "/api/healthz", "/api/v1/server/healthz", "/api/v1/server/healthz.txt":
		return "health", settings.Health
	}
	if r.Method == http.MethodGet || r.Method == http.MethodHead || r.Method == http.MethodOptions {
		return "read", settings.Read
	}
	return "write", settings.Write
}

type rateLimitCounts struct {
	Count, Previous int64
	WindowStart     int64
}

func (s *Server) consumeRateLimit(ctx context.Context, key string, setting config.RateLimitWindow) (rateLimitResult, error) {
	return s.rateLimitState(ctx, key, setting, true)
}

func (s *Server) peekRateLimit(ctx context.Context, key string, setting config.RateLimitWindow) (rateLimitResult, error) {
	return s.rateLimitState(ctx, key, setting, false)
}

func (s *Server) rateLimitState(ctx context.Context, key string, setting config.RateLimitWindow, consume bool) (rateLimitResult, error) {
	if s.cacheClient != nil {
		result, err := s.redisRateLimitState(ctx, key, setting, consume)
		if err == nil {
			s.cacheDegraded.Store(false)
			return result, nil
		}
		s.cacheDegraded.Store(true)
		if s.cacheFailureLogged.CompareAndSwap(false, true) {
			log.Printf("external cache unavailable; rate limits are using the in-process fallback")
		}
		return s.memoryRateLimitState(key, setting, consume), nil
	}
	if s.database == nil || s.database.SQL == nil {
		return rateLimitResult{}, errorsRateLimitDatabaseUnavailable
	}
	if setting.Requests < 1 {
		setting.Requests = 1
	}
	if setting.Window < 1 {
		setting.Window = 60
	}
	now := time.Now().Unix()
	window := int64(setting.Window)
	var tx *sql.Tx
	var err error
	if consume {
		tx, err = s.database.SQL.BeginTx(ctx, nil)
		if err != nil {
			return rateLimitResult{}, err
		}
		defer func() { _ = tx.Rollback() }()
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO rate_limits (key, count, prev_count, window_start, updated_at) VALUES (?, 0, 0, ?, ?)`, key, now, now); err != nil {
			return rateLimitResult{}, err
		}
		_, err = tx.ExecContext(ctx, `UPDATE rate_limits SET prev_count = CASE WHEN ? - window_start >= ? * 2 THEN 0 WHEN ? - window_start >= ? THEN count ELSE prev_count END, count = CASE WHEN ? - window_start >= ? THEN 1 ELSE count + 1 END, window_start = CASE WHEN ? - window_start >= ? THEN ? ELSE window_start END, updated_at = ? WHERE key = ?`, now, window, now, window, now, window, now, window, now, now, key)
		if err != nil {
			return rateLimitResult{}, err
		}
	} else {
		tx, err = s.database.SQL.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
		if err != nil {
			return rateLimitResult{}, err
		}
		defer func() { _ = tx.Rollback() }()
	}
	var counts rateLimitCounts
	err = tx.QueryRowContext(ctx, `SELECT count, prev_count, window_start FROM rate_limits WHERE key = ?`, key).Scan(&counts.Count, &counts.Previous, &counts.WindowStart)
	if err == sql.ErrNoRows {
		return rateLimitResult{Allowed: true}, nil
	}
	if err != nil {
		return rateLimitResult{}, err
	}
	elapsed := now - counts.WindowStart
	if elapsed < 0 {
		elapsed = 0
	}
	if elapsed > window {
		elapsed = window
	}
	weighted := float64(counts.Previous)*(1-float64(elapsed)/float64(window)) + float64(counts.Count)
	retry := time.Duration(window-(elapsed%window)) * time.Second
	if retry < time.Second {
		retry = time.Second
	}
	if consume {
		if err := tx.Commit(); err != nil {
			return rateLimitResult{}, err
		}
	}
	return rateLimitResult{Allowed: weighted <= float64(setting.Requests), RetryAfter: retry}, nil
}

var rateLimitRedisScript = redis.NewScript(`
local key = KEYS[1]
local now = tonumber(ARGV[1])
local cutoff = tonumber(ARGV[2])
local member = ARGV[3]
local consume = ARGV[4] == '1'
local window = tonumber(ARGV[5])
redis.call('ZREMRANGEBYSCORE', key, '-inf', cutoff)
if consume then redis.call('ZADD', key, now, member) end
local count = redis.call('ZCARD', key)
local oldest = redis.call('ZRANGE', key, 0, 0, 'WITHSCORES')
local first = now
if #oldest >= 2 then first = tonumber(oldest[2]) end
redis.call('PEXPIRE', key, window * 2)
return {count, first}
`)

func (s *Server) redisRateLimitState(ctx context.Context, key string, setting config.RateLimitWindow, consume bool) (rateLimitResult, error) {
	if setting.Requests < 1 {
		setting.Requests = 1
	}
	if setting.Window < 1 {
		setting.Window = 60
	}
	timeout, timeoutErr := time.ParseDuration(s.cfg.Server.Cache.Timeout)
	if timeoutErr != nil || timeout <= 0 {
		timeout = 5 * time.Second
	}
	cacheContext, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	now := time.Now().UnixMilli()
	window := int64(setting.Window) * 1000
	consumeArgument := "0"
	if consume {
		consumeArgument = "1"
	}
	prefix := s.cfg.Server.Cache.Prefix
	if prefix == "" {
		prefix = "anime:"
	}
	value, err := rateLimitRedisScript.Run(cacheContext, s.cacheClient, []string{prefix + "rate-limit:" + key}, now, now-window, fmt.Sprintf("%d:%d", now, time.Now().UnixNano()), consumeArgument, window).Slice()
	if err != nil {
		return rateLimitResult{}, err
	}
	if len(value) != 2 {
		return rateLimitResult{}, fmt.Errorf("external cache returned an invalid rate limit result")
	}
	count, err := redisInt64(value[0])
	if err != nil {
		return rateLimitResult{}, err
	}
	oldest, err := redisInt64(value[1])
	if err != nil {
		return rateLimitResult{}, err
	}
	retry := time.Duration(oldest+window-now) * time.Millisecond
	if retry < time.Second {
		retry = time.Second
	}
	return rateLimitResult{Allowed: count <= int64(setting.Requests), RetryAfter: retry}, nil
}

func redisInt64(value interface{}) (int64, error) {
	switch number := value.(type) {
	case int64:
		return number, nil
	case string:
		return strconv.ParseInt(number, 10, 64)
	case []byte:
		return strconv.ParseInt(string(number), 10, 64)
	default:
		return 0, fmt.Errorf("external cache returned an invalid counter")
	}
}

func (s *Server) memoryRateLimitState(key string, setting config.RateLimitWindow, consume bool) rateLimitResult {
	if setting.Requests < 1 {
		setting.Requests = 1
	}
	if setting.Window < 1 {
		setting.Window = 60
	}
	now := time.Now().UnixMilli()
	cutoff := now - int64(setting.Window)*1000
	s.rateLimitMemoryMu.Lock()
	defer s.rateLimitMemoryMu.Unlock()
	if s.rateLimitMemory == nil {
		s.rateLimitMemory = make(map[string][]int64)
	}
	requests := s.rateLimitMemory[key]
	firstValid := 0
	for firstValid < len(requests) && requests[firstValid] <= cutoff {
		firstValid++
	}
	requests = append([]int64(nil), requests[firstValid:]...)
	if consume {
		requests = append(requests, now)
	}
	if len(requests) == 0 {
		delete(s.rateLimitMemory, key)
		return rateLimitResult{Allowed: true}
	}
	s.rateLimitMemory[key] = requests
	retry := time.Duration(requests[0]+int64(setting.Window)*1000-now) * time.Millisecond
	if retry < time.Second {
		retry = time.Second
	}
	return rateLimitResult{Allowed: len(requests) <= setting.Requests, RetryAfter: retry}
}

func (s *Server) checkCache(parent context.Context) string {
	if s.cacheClient == nil {
		const key = "healthz:probe"
		now := time.Now().UnixMilli()
		s.rateLimitMemoryMu.Lock()
		if s.rateLimitMemory == nil {
			s.rateLimitMemory = make(map[string][]int64)
		}
		s.rateLimitMemory[key] = []int64{now}
		valid := len(s.rateLimitMemory[key]) == 1 && s.rateLimitMemory[key][0] == now
		delete(s.rateLimitMemory, key)
		s.rateLimitMemoryMu.Unlock()
		if !valid {
			return "error"
		}
		return "ok"
	}
	ctx, cancel := context.WithTimeout(parent, time.Second)
	defer cancel()
	const key = "healthz:probe"
	const value = "ok"
	if err := s.cacheClient.Set(ctx, key, value, time.Second).Err(); err != nil {
		s.cacheDegraded.Store(true)
		if s.cacheFailureLogged.CompareAndSwap(false, true) {
			log.Printf("external cache unavailable; rate limits are using the in-process fallback")
		}
		return "error"
	}
	got, err := s.cacheClient.Get(ctx, key).Result()
	deleteErr := s.cacheClient.Del(ctx, key).Err()
	if err != nil || got != value || deleteErr != nil {
		s.cacheDegraded.Store(true)
		if s.cacheFailureLogged.CompareAndSwap(false, true) {
			log.Printf("external cache probe failed; rate limits are using the in-process fallback")
		}
		return "error"
	}
	s.cacheDegraded.Store(false)
	s.cacheFailureLogged.Store(false)
	return "ok"
}

func (s *Server) rejectRateLimit(w http.ResponseWriter, r *http.Request, retry time.Duration) {
	seconds := int64(retry.Seconds())
	if seconds < 1 {
		seconds = 1
	}
	w.Header().Set("Retry-After", strconv.FormatInt(seconds, 10))
	if err := s.SendOperatorEvent("security_alert", "WARN", "request rate limit exceeded", "rate_limit:"+resolvedClientIP(r), map[string]string{"event": "Rate limit exceeded", "ip": resolvedClientIP(r), "user_agent": r.UserAgent(), "details": r.Method + " " + sanitizeRequestURI(r.RequestURI)}); err != nil {
		log.Printf("rate limit security notification failed: %v", err)
	}
	if wantsHTML(r) {
		s.renderStatusError(w, r, http.StatusTooManyRequests)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusTooManyRequests)
	_, _ = w.Write([]byte(`{"ok":false,"error":"RATE_LIMITED","message":"Too many requests"}`))
}

func (s *Server) rateLimitStoreFailure(w http.ResponseWriter, r *http.Request, err error) {
	log.Printf("rate limit store unavailable: %v", err)
	if wantsHTML(r) {
		s.renderStatusError(w, r, http.StatusServiceUnavailable)
		return
	}
	writeProblem(w, http.StatusServiceUnavailable, "rate limit store unavailable")
}

var errorsRateLimitDatabaseUnavailable = fmt.Errorf("database is unavailable for rate limiting")
