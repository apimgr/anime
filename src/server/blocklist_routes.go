package server

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"github.com/apimgr/anime/src/blocklist"
)

func (s *Server) UpdateBlocklists() error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	return s.UpdateBlocklistsContext(ctx)
}

// UpdateBlocklistsContext refreshes sources within the scheduler deadline.
func (s *Server) UpdateBlocklistsContext(ctx context.Context) error {
	if s.blocklists == nil {
		return nil
	}
	err := s.blocklists.Update(ctx)
	s.RefreshHealth()
	return err
}

func (s *Server) blocklistStatuses() []blocklist.SourceStatus {
	if s.blocklists == nil {
		return nil
	}
	return s.blocklists.Status()
}

func (s *Server) blocklistMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.blocklists == nil {
			next.ServeHTTP(w, r)
			return
		}
		if address, err := netip.ParseAddr(resolvedClientIP(r)); err == nil {
			if id, denied := s.blocklists.DenyIP(address); denied {
				log.Printf("blocklist.ip_blocked source=%q", id)
				if err := s.SendOperatorEvent("security_alert", "WARN", "request blocked by IP blocklist", "blocklist:"+id+":"+address.String(), map[string]string{"event": "IP blocked by blocklist", "ip": address.String(), "user_agent": r.UserAgent(), "details": "source=" + id}); err != nil {
					log.Printf("blocklist security notification failed: %v", err)
				}
				http.Error(w, "request denied", http.StatusForbidden)
				return
			}
		}
		target := r.Header.Get("Origin")
		if target == "" {
			target = r.Header.Get("Referer")
		}
		if id, denied := s.blocklists.DenyDomain(target); denied {
			log.Printf("blocklist.domain_blocked source=%q", id)
			if err := s.SendOperatorEvent("security_alert", "WARN", "request blocked by domain blocklist", "blocklist_domain:"+id, map[string]string{"event": "Domain blocked by blocklist", "ip": resolvedClientIP(r), "user_agent": r.UserAgent(), "details": "source=" + id}); err != nil {
				log.Printf("blocklist security notification failed: %v", err)
			}
			http.Error(w, "request denied", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) checkSubmittedBlocklistValues(values url.Values) error {
	if s.blocklists == nil {
		return nil
	}
	for _, entries := range values {
		for _, value := range entries {
			for _, token := range strings.Fields(value) {
				candidate := strings.Trim(token, "\"'()[]{}.,!?;:")
				if strings.Contains(candidate, "@") {
					_, domain, ok := strings.Cut(candidate, "@")
					if ok {
						if id, denied := s.blocklists.DenyDomain(domain); denied {
							return fmt.Errorf("submission matches domain blocklist %s", id)
						}
					}
				}
				if !strings.Contains(candidate, ".") && !strings.Contains(candidate, "://") {
					continue
				}
				if !strings.Contains(candidate, "://") {
					candidate = "https://" + candidate
				}
				parsed, err := url.Parse(candidate)
				if err != nil || parsed.Hostname() == "" {
					continue
				}
				if id, denied := s.blocklists.DenyDomain(parsed.Hostname()); denied {
					return fmt.Errorf("submission matches domain blocklist %s", id)
				}
			}
		}
	}
	return nil
}
