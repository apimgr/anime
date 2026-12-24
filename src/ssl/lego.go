package ssl

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/go-acme/lego/v4/certificate"
	"github.com/go-acme/lego/v4/challenge/tlsalpn01"
	"github.com/go-acme/lego/v4/lego"
	dnsproviders "github.com/go-acme/lego/v4/providers/dns"
	"github.com/go-acme/lego/v4/registration"
)

const letsEncryptProduction = "https://acme-v02.api.letsencrypt.org/directory"
const letsEncryptStaging = "https://acme-staging-v02.api.letsencrypt.org/directory"

var dnsEnvironmentMu sync.Mutex

type contextTransport struct {
	ctx  context.Context
	base http.RoundTripper
}

type cancelResponseBody struct {
	io.ReadCloser
	cancel context.CancelFunc
	stop   func() bool
	once   sync.Once
}

func (body *cancelResponseBody) Close() error {
	var err error
	body.once.Do(func() {
		err = body.ReadCloser.Close()
		body.stop()
		body.cancel()
	})
	return err
}

func (transport contextTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	if err := transport.ctx.Err(); err != nil {
		return nil, err
	}
	base := transport.base
	if base == nil {
		base = http.DefaultTransport
	}
	ctx, cancel := context.WithCancel(transport.ctx)
	stop := context.AfterFunc(request.Context(), cancel)
	response, err := base.RoundTrip(request.Clone(ctx))
	if err != nil {
		stop()
		cancel()
		return nil, err
	}
	if response.Body == nil {
		stop()
		cancel()
		return response, nil
	}
	response.Body = &cancelResponseBody{ReadCloser: response.Body, cancel: cancel, stop: stop}
	return response, nil
}

type challengeStore struct {
	mu              sync.RWMutex
	httpTokens      map[string]string
	tlsCertificates map[string]*tls.Certificate
}

func newChallengeStore() *challengeStore {
	return &challengeStore{httpTokens: map[string]string{}, tlsCertificates: map[string]*tls.Certificate{}}
}
func (s *challengeStore) Present(domain, token, keyAuth string) error {
	if keyAuth == "" || token == "" {
		return errors.New("empty ACME challenge")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.httpTokens[token] = keyAuth
	cert, err := tlsalpn01.ChallengeCert(domain, keyAuth)
	if err != nil {
		delete(s.httpTokens, token)
		return err
	}
	s.tlsCertificates[domain] = cert
	return nil
}
func (s *challengeStore) CleanUp(domain, token, _ string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.httpTokens, token)
	delete(s.tlsCertificates, domain)
	return nil
}
func (s *challengeStore) HTTP(token string) (string, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	value, ok := s.httpTokens[token]
	return value, ok
}
func (s *challengeStore) TLS(domain string) (*tls.Certificate, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	value, ok := s.tlsCertificates[domain]
	return value, ok
}

type accountState struct {
	Email        string                 `json:"email"`
	PrivateKey   []byte                 `json:"private_key"`
	Registration *registration.Resource `json:"registration,omitempty"`
}
type certificateState struct {
	CertificateURL string `json:"certificate_url"`
	StableURL      string `json:"stable_url"`
}

type legoUser struct {
	email        string
	key          crypto.PrivateKey
	registration *registration.Resource
}

func (u *legoUser) GetEmail() string                        { return u.email }
func (u *legoUser) GetRegistration() *registration.Resource { return u.registration }
func (u *legoUser) GetPrivateKey() crypto.PrivateKey        { return u.key }

// HTTPChallengeHandler serves HTTP-01 tokens on the application's HTTP listener.
func (m *Manager) HTTPChallengeHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/.well-known/acme-challenge/") {
			http.NotFound(w, r)
			return
		}
		token := strings.TrimPrefix(r.URL.Path, "/.well-known/acme-challenge/")
		if token == "" || strings.Contains(token, "/") {
			http.NotFound(w, r)
			return
		}
		if m.challenges == nil {
			http.NotFound(w, r)
			return
		}
		value, ok := m.challenges.HTTP(token)
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte(value))
	})
}

// TLSConfig serves challenge certificates first and configured certificates otherwise.
func (m *Manager) TLSConfig(domains []string) *tls.Config {
	minimum := uint16(tls.VersionTLS12)
	if strings.EqualFold(m.config.MinVersion, "TLS1.3") {
		minimum = tls.VersionTLS13
	}
	return &tls.Config{MinVersion: minimum, GetCertificate: func(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
		if m.challenges != nil {
			for _, protocol := range hello.SupportedProtos {
				if protocol == "acme-tls/1" {
					if cert, ok := m.challenges.TLS(hello.ServerName); ok {
						return cert, nil
					}
				}
			}
		}
		cert, key, err := m.certificatePaths(domains)
		if err != nil {
			return nil, err
		}
		certificate, err := tls.LoadX509KeyPair(cert, key)
		if err != nil {
			return nil, err
		}
		return &certificate, nil
	}}
}

func (m *Manager) certificatePaths(domains []string) (string, string, error) {
	var candidates [][2]string
	if m.config.CertFile != "" || m.config.KeyFile != "" {
		candidates = append(candidates, [2]string{m.config.CertFile, m.config.KeyFile})
	}
	primaryDomain := ""
	if len(domains) > 0 {
		primaryDomain = domains[0]
	}
	if m.config.CertPath != "" && primaryDomain != "" {
		candidates = append(candidates, [2]string{filepath.Join(m.config.CertPath, "letsencrypt", primaryDomain, "fullchain.pem"), filepath.Join(m.config.CertPath, "letsencrypt", primaryDomain, "privkey.pem")}, [2]string{filepath.Join(m.config.CertPath, "local", primaryDomain, "cert.pem"), filepath.Join(m.config.CertPath, "local", primaryDomain, "key.pem")})
	}
	for _, domain := range domains {
		candidates = append([][2]string{{filepath.Join("/etc/letsencrypt/live", domain, "fullchain.pem"), filepath.Join("/etc/letsencrypt/live", domain, "privkey.pem")}}, candidates...)
	}
	if m.config.CertPath != "" {
		candidates = append(candidates, [2]string{filepath.Join(m.config.CertPath, "fullchain.pem"), filepath.Join(m.config.CertPath, "privkey.pem")})
	}
	if primaryDomain != "" && m.config.CertPath != "" {
		candidates = append(candidates, [2]string{filepath.Join(m.config.CertPath, primaryDomain+".crt"), filepath.Join(m.config.CertPath, primaryDomain+".key")})
	}
	for _, candidate := range candidates {
		if _, err := os.Stat(candidate[0]); err != nil {
			continue
		}
		if _, err := os.Stat(candidate[1]); err != nil {
			continue
		}
		pair, err := tls.LoadX509KeyPair(candidate[0], candidate[1])
		if err != nil {
			continue
		}
		if len(pair.Certificate) == 0 {
			continue
		}
		leaf, err := x509.ParseCertificate(pair.Certificate[0])
		if err != nil {
			continue
		}
		validFor := true
		for _, domain := range domains {
			if err := leaf.VerifyHostname(domain); err != nil {
				validFor = false
				break
			}
		}
		if !validFor || time.Now().After(leaf.NotAfter) {
			continue
		}
		return candidate[0], candidate[1], nil
	}
	return "", "", errors.New("no valid TLS certificate matches the configured FQDN")
}

// RenewIfDue issues or renews the app-managed certificate when it expires within seven days.
func (m *Manager) RenewIfDue() (bool, time.Time, error) {
	return m.RenewIfDueContext(context.Background())
}

// RenewIfDueContext renews the managed certificate using ctx for ACME requests.
func (m *Manager) RenewIfDueContext(ctx context.Context) (bool, time.Time, error) {
	if ctx == nil {
		return false, time.Time{}, errors.New("certificate renewal context is required")
	}
	renewed, expiry, err := m.renewIfDue(ctx)
	if err != nil {
		message := err.Error()
		for _, secret := range m.config.LetsEncrypt.DNSCredentials {
			if secret != "" {
				message = strings.ReplaceAll(message, secret, "[redacted]")
			}
		}
		return false, time.Time{}, errors.New(message)
	}
	return renewed, expiry, nil
}

func (m *Manager) renewIfDue(ctx context.Context) (bool, time.Time, error) {
	if err := ctx.Err(); err != nil {
		return false, time.Time{}, err
	}
	domains := configuredDomains(m.config.FQDN)
	domain := ""
	if len(domains) > 0 {
		domain = domains[0]
	}
	if !m.config.Enabled || !m.config.LetsEncrypt.Enabled || domain == "" {
		return false, time.Time{}, nil
	}
	certPath := filepath.Join(m.config.CertPath, "letsencrypt", domain, "fullchain.pem")
	keyPath := filepath.Join(m.config.CertPath, "letsencrypt", domain, "privkey.pem")
	var resource *certificate.Resource
	if certData, err := os.ReadFile(certPath); err == nil {
		block, _ := pem.Decode(certData)
		if block == nil {
			return false, time.Time{}, errors.New("app-managed certificate is invalid")
		}
		parsed, parseErr := x509.ParseCertificate(block.Bytes)
		if parseErr != nil {
			return false, time.Time{}, fmt.Errorf("parse app-managed certificate: %w", parseErr)
		}
		if time.Until(parsed.NotAfter) > 7*24*time.Hour {
			return false, parsed.NotAfter, nil
		}
		privateKey, keyErr := os.ReadFile(keyPath)
		if keyErr != nil {
			return false, time.Time{}, keyErr
		}
		stateData, stateErr := os.ReadFile(filepath.Join(filepath.Dir(certPath), "certificate.json"))
		if stateErr != nil {
			return false, time.Time{}, errors.New("app-managed certificate metadata is missing")
		}
		var state certificateState
		if err := json.Unmarshal(stateData, &state); err != nil {
			return false, time.Time{}, err
		}
		resource = &certificate.Resource{Domain: domain, CertURL: state.CertificateURL, CertStableURL: state.StableURL, Certificate: certData, PrivateKey: privateKey}
	}
	user, err := m.loadAccount()
	if err != nil {
		return false, time.Time{}, err
	}
	legoConfig := lego.NewConfig(user)
	if m.config.LetsEncrypt.Staging {
		legoConfig.CADirURL = letsEncryptStaging
	} else {
		legoConfig.CADirURL = letsEncryptProduction
	}
	legoConfig.HTTPClient = &http.Client{Timeout: 2 * time.Minute, Transport: contextTransport{ctx: ctx, base: http.DefaultTransport}}
	client, err := lego.NewClient(legoConfig)
	if err != nil {
		return false, time.Time{}, err
	}
	if err := m.configureChallenge(client); err != nil {
		return false, time.Time{}, err
	}
	if user.registration == nil {
		registered, err := client.Registration.Register(registration.RegisterOptions{TermsOfServiceAgreed: true})
		if err != nil {
			return false, time.Time{}, err
		}
		user.registration = registered
		if err := m.saveAccount(user); err != nil {
			return false, time.Time{}, err
		}
	}
	var issued *certificate.Resource
	if resource == nil {
		issued, err = client.Certificate.Obtain(certificate.ObtainRequest{Domains: domains, Bundle: true})
	} else {
		issued, err = client.Certificate.RenewWithOptions(*resource, &certificate.RenewOptions{Bundle: true})
	}
	if err != nil {
		return false, time.Time{}, err
	}
	if err := m.saveCertificate(domain, issued); err != nil {
		return false, time.Time{}, err
	}
	block, _ := pem.Decode(issued.Certificate)
	if block == nil {
		return false, time.Time{}, errors.New("issued certificate is invalid")
	}
	parsed, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return false, time.Time{}, err
	}
	return true, parsed.NotAfter, nil
}

func configuredDomains(value string) []string {
	seen := map[string]bool{}
	var domains []string
	for _, domain := range strings.Split(value, ",") {
		domain = strings.ToLower(strings.TrimSpace(domain))
		if domain != "" && !seen[domain] {
			seen[domain] = true
			domains = append(domains, domain)
		}
	}
	return domains
}

// CertificateExpiry returns the expiry of the currently selected valid certificate.
func (m *Manager) CertificateExpiry(domains []string) (time.Time, error) {
	cert, key, err := m.certificatePaths(domains)
	if err != nil {
		return time.Time{}, err
	}
	pair, err := tls.LoadX509KeyPair(cert, key)
	if err != nil {
		return time.Time{}, err
	}
	if len(pair.Certificate) == 0 {
		return time.Time{}, errors.New("TLS certificate is empty")
	}
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		return time.Time{}, err
	}
	return leaf.NotAfter, nil
}

func (m *Manager) configureChallenge(client *lego.Client) error {
	switch strings.ToLower(m.config.LetsEncrypt.Challenge) {
	case "http-01", "http01", "http":
		if err := client.Challenge.SetHTTP01Provider(m.challenges); err != nil {
			return fmt.Errorf("configure HTTP-01 challenge: %w", err)
		}
	case "tls-alpn-01", "tlsalpn01", "tls-alpn", "tls":
		if err := client.Challenge.SetTLSALPN01Provider(m.challenges); err != nil {
			return fmt.Errorf("configure TLS-ALPN-01 challenge: %w", err)
		}
	case "dns-01", "dns01", "dns":
		providerName := strings.TrimSpace(m.config.LetsEncrypt.DNSProvider)
		if providerName == "" {
			return errors.New("DNS-01 requires server.ssl.letsencrypt.dns_provider")
		}
		dnsEnvironmentMu.Lock()
		defer dnsEnvironmentMu.Unlock()
		previous := make(map[string]*string, len(m.config.LetsEncrypt.DNSCredentials))
		for key, value := range m.config.LetsEncrypt.DNSCredentials {
			if current, ok := os.LookupEnv(key); ok {
				copy := current
				previous[key] = &copy
			} else {
				previous[key] = nil
			}
			if err := os.Setenv(key, value); err != nil {
				if restoreErr := restoreEnvironment(previous); restoreErr != nil {
					return fmt.Errorf("set DNS credential %s: %v; restore environment: %w", key, err, restoreErr)
				}
				return fmt.Errorf("set DNS credential %s: %w", key, err)
			}
		}
		provider, err := dnsproviders.NewDNSChallengeProviderByName(providerName)
		if restoreErr := restoreEnvironment(previous); restoreErr != nil {
			return fmt.Errorf("restore DNS credential environment: %w", restoreErr)
		}
		if err != nil {
			return fmt.Errorf("configure DNS provider %s: %w", providerName, err)
		}
		if err := client.Challenge.SetDNS01Provider(provider); err != nil {
			return fmt.Errorf("configure DNS-01 challenge: %w", err)
		}
	default:
		return fmt.Errorf("unsupported ACME challenge %q", m.config.LetsEncrypt.Challenge)
	}
	return nil
}

func restoreEnvironment(previous map[string]*string) error {
	var failures []string
	for key, value := range previous {
		var err error
		if value == nil {
			err = os.Unsetenv(key)
		} else {
			err = os.Setenv(key, *value)
		}
		if err != nil {
			failures = append(failures, key)
		}
	}
	if len(failures) > 0 {
		return fmt.Errorf("could not restore environment variables %s", strings.Join(failures, ","))
	}
	return nil
}

func (m *Manager) loadAccount() (*legoUser, error) {
	path := filepath.Join(m.config.CertPath, "letsencrypt", "account.json")
	data, err := os.ReadFile(path)
	if err == nil {
		var state accountState
		if err := json.Unmarshal(data, &state); err != nil {
			return nil, err
		}
		block, _ := pem.Decode(state.PrivateKey)
		if block == nil {
			return nil, errors.New("ACME account key is invalid")
		}
		key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
		if err != nil {
			return nil, err
		}
		if state.Email != m.config.LetsEncrypt.Email {
			return nil, errors.New("ACME account email changed; existing account registration cannot be reused")
		}
		return &legoUser{email: state.Email, key: key, registration: state.Registration}, nil
	}
	if !os.IsNotExist(err) {
		return nil, err
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	return &legoUser{email: m.config.LetsEncrypt.Email, key: key}, nil
}

func (m *Manager) saveAccount(user *legoUser) error {
	key, err := x509.MarshalPKCS8PrivateKey(user.key)
	if err != nil {
		return err
	}
	data, err := json.Marshal(accountState{Email: user.email, PrivateKey: pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: key}), Registration: user.registration})
	if err != nil {
		return err
	}
	path := filepath.Join(m.config.CertPath, "letsencrypt", "account.json")
	return writePrivate(path, append(data, '\n'))
}

func (m *Manager) saveCertificate(domain string, resource *certificate.Resource) error {
	directory := filepath.Join(m.config.CertPath, "letsencrypt", domain)
	if err := os.MkdirAll(directory, 0700); err != nil {
		return err
	}
	if err := writePrivate(filepath.Join(directory, "fullchain.pem"), resource.Certificate); err != nil {
		return err
	}
	if err := writePrivate(filepath.Join(directory, "privkey.pem"), resource.PrivateKey); err != nil {
		return err
	}
	metadata, err := json.Marshal(certificateState{CertificateURL: resource.CertURL, StableURL: resource.CertStableURL})
	if err != nil {
		return err
	}
	return writePrivate(filepath.Join(directory, "certificate.json"), append(metadata, '\n'))
}

func writePrivate(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".ssl-*")
	if err != nil {
		return err
	}
	temp := file.Name()
	defer func() { _ = os.Remove(temp) }()
	if err := file.Chmod(0600); err != nil {
		_ = file.Close()
		return err
	}
	if _, err := file.Write(data); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return os.Rename(temp, path)
}
