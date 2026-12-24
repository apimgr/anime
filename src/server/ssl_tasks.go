package server

import (
	"context"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

func (s *Server) RenewSSLCertificate() error {
	return s.RenewSSLCertificateContext(context.Background())
}

// RenewSSLCertificateContext renews the managed certificate within ctx.
func (s *Server) RenewSSLCertificateContext(ctx context.Context) error {
	if ctx == nil {
		return fmt.Errorf("certificate renewal context is required")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.sslManager == nil || !s.cfg.Server.SSL.Enabled || !s.cfg.Server.SSL.LetsEncrypt.Enabled {
		return nil
	}
	domains := strings.Split(s.cfg.Server.FQDN, ",")
	for i := range domains {
		domains[i] = strings.TrimSpace(domains[i])
	}
	if expiry, expiryErr := s.sslManager.CertificateExpiry(domains); expiryErr == nil {
		days := int(math.Ceil(time.Until(expiry).Hours() / 24))
		if days == 7 || days == 3 || days == 1 {
			if err := s.sendSSLExpiryWarning(ctx, days, expiry); err != nil {
				return err
			}
		}
	}
	renewed, expiry, err := s.sslManager.RenewIfDueContext(ctx)
	if err != nil {
		return fmt.Errorf("certificate renewal failed: %w", err)
	}
	if !renewed {
		return nil
	}
	domain := s.cfg.Server.FQDN
	fields := map[string]string{"fqdn": domain, "timestamp": time.Now().UTC().Format(time.RFC3339), "valid_until": expiry.UTC().Format(time.RFC3339)}
	if err := s.SendOperatorEvent("ssl_renewed", "info", "SSL certificate renewed", "ssl_renewed:"+domain, fields); err != nil {
		return fmt.Errorf("dispatch certificate renewal event: %w", err)
	}
	return nil
}

func (s *Server) sendSSLExpiryWarning(ctx context.Context, days int, expiry time.Time) error {
	if s.database == nil || s.database.SQL == nil {
		return nil
	}
	key := fmt.Sprintf("ssl.expiry_notified:%s:%s:%d", s.cfg.Server.FQDN, expiry.UTC().Format("2006-01-02"), days)
	result, err := s.database.SQL.ExecContext(ctx, `INSERT OR IGNORE INTO config (key,value,type,updated_at) VALUES (?,?,'string',?)`, key, expiry.UTC().Format(time.RFC3339), time.Now().Unix())
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil || count == 0 {
		return err
	}
	fields := map[string]string{"fqdn": s.cfg.Server.FQDN, "expires_in": strconv.Itoa(days), "expiry_date": expiry.UTC().Format(time.RFC3339)}
	if err := s.SendOperatorEvent("ssl_expiring", "WARN", "TLS certificate is approaching expiry", key, fields); err != nil {
		if _, rollbackErr := s.database.SQL.ExecContext(ctx, `DELETE FROM config WHERE key = ?`, key); rollbackErr != nil {
			return fmt.Errorf("dispatch expiry warning: %v; reset deduplication marker: %w", err, rollbackErr)
		}
		return err
	}
	return nil
}
