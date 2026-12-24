package ssl

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-acme/lego/v4/certificate"
	"github.com/go-acme/lego/v4/registration"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (fn roundTripFunc) RoundTrip(request *http.Request) (*http.Response, error) {
	return fn(request)
}

func TestContextTransportCancelsACMERequest(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	transport := contextTransport{ctx: ctx, base: roundTripFunc(func(request *http.Request) (*http.Response, error) {
		<-request.Context().Done()
		return nil, request.Context().Err()
	})}
	result := make(chan error, 1)
	go func() {
		_, err := transport.RoundTrip(httptest.NewRequest(http.MethodGet, "https://example.test", nil))
		result <- err
	}()
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("RoundTrip() error = %v, want context.Canceled", err)
		}
	case <-time.After(time.Second):
		t.Fatal("ACME request did not honor the renewal context")
	}
}

func TestChallengeStoreAndHTTPChallengeHandler(t *testing.T) {
	store := newChallengeStore()
	if _, ok := store.HTTP("missing"); ok {
		t.Fatal("missing HTTP challenge was found")
	}
	if _, ok := store.TLS("example.com"); ok {
		t.Fatal("missing TLS challenge was found")
	}
	if err := store.Present("example.com", "", "key-auth"); err == nil {
		t.Fatal("empty token was accepted")
	}
	if err := store.Present("example.com", "token", ""); err == nil {
		t.Fatal("empty key authorization was accepted")
	}
	if err := store.Present("example.com", "token", "test.key-auth"); err != nil {
		t.Fatal(err)
	}
	if value, ok := store.HTTP("token"); !ok || value != "test.key-auth" {
		t.Fatalf("stored HTTP challenge = %q, %t", value, ok)
	}
	if cert, ok := store.TLS("example.com"); !ok || cert == nil {
		t.Fatalf("stored TLS challenge = %v, %t", cert, ok)
	}
	manager := &Manager{challenges: store}
	handler := manager.HTTPChallengeHandler()
	for _, path := range []string{"/elsewhere", "/.well-known/acme-challenge/", "/.well-known/acme-challenge/a/b", "/.well-known/acme-challenge/missing"} {
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest("GET", path, nil))
		if response.Code != 404 {
			t.Errorf("GET %s returned %d", path, response.Code)
		}
	}
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest("GET", "/.well-known/acme-challenge/token", nil))
	if response.Code != 200 || response.Header().Get("Content-Type") != "text/plain" || response.Body.String() != "test.key-auth" {
		t.Fatalf("challenge response = %d %q %q", response.Code, response.Header().Get("Content-Type"), response.Body.String())
	}
	manager.challenges = nil
	response = httptest.NewRecorder()
	manager.HTTPChallengeHandler().ServeHTTP(response, httptest.NewRequest("GET", "/.well-known/acme-challenge/token", nil))
	if response.Code != 404 {
		t.Fatalf("nil challenge store returned %d", response.Code)
	}
	if err := store.CleanUp("example.com", "token", ""); err != nil {
		t.Fatal(err)
	}
	if _, ok := store.HTTP("token"); ok {
		t.Fatal("HTTP challenge remained after cleanup")
	}
	if _, ok := store.TLS("example.com"); ok {
		t.Fatal("TLS challenge remained after cleanup")
	}
}

func TestTLSConfigChallengeAndCertificateFallback(t *testing.T) {
	manager := NewManager(Config{MinVersion: "tls1.3"})
	if err := manager.challenges.Present("example.com", "token", "key-auth"); err != nil {
		t.Fatal(err)
	}
	config := manager.TLSConfig([]string{"example.com"})
	if config.MinVersion != tls.VersionTLS13 {
		t.Fatalf("minimum TLS version = %x", config.MinVersion)
	}
	cert, err := config.GetCertificate(&tls.ClientHelloInfo{ServerName: "example.com", SupportedProtos: []string{"acme-tls/1"}})
	if err != nil || cert == nil {
		t.Fatalf("ACME challenge certificate = %v, %v", cert, err)
	}
	if _, err := config.GetCertificate(&tls.ClientHelloInfo{ServerName: "example.com"}); err == nil {
		t.Fatal("missing fallback certificate was accepted")
	}

	manager = NewManager(Config{CertPath: t.TempDir()})
	certPEM, keyPEM := generateTestCertPEM(t)
	certPath := filepath.Join(manager.config.CertPath, "local", "example.com", "cert.pem")
	keyPath := filepath.Join(manager.config.CertPath, "local", "example.com", "key.pem")
	if err := os.MkdirAll(filepath.Dir(certPath), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(certPath, certPEM, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyPath, keyPEM, 0600); err != nil {
		t.Fatal(err)
	}
	cert, err = manager.TLSConfig([]string{"example.com"}).GetCertificate(&tls.ClientHelloInfo{ServerName: "example.com"})
	if err != nil || cert == nil {
		t.Fatalf("fallback certificate = %v, %v", cert, err)
	}
	if _, _, err := manager.certificatePaths([]string{"other.example"}); err == nil {
		t.Fatal("certificate for a different domain was accepted")
	}
	if expiry, err := manager.CertificateExpiry([]string{"example.com"}); err != nil || !expiry.After(time.Now()) {
		t.Fatalf("certificate expiry = %v, %v", expiry, err)
	}
}

func TestConfiguredDomainsAndAccountPersistence(t *testing.T) {
	got := configuredDomains(" Example.COM, example.com, , anime.test ")
	if strings.Join(got, ",") != "example.com,anime.test" {
		t.Fatalf("configured domains = %#v", got)
	}
	dir := t.TempDir()
	manager := NewManager(Config{CertPath: dir, LetsEncrypt: LetsEncryptConfig{Email: "operator@example.test"}})
	if user, err := manager.loadAccount(); err != nil || user == nil || user.email != "operator@example.test" {
		t.Fatalf("new account = %#v, %v", user, err)
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	registrationInfo := &registration.Resource{URI: "account:test"}
	user := &legoUser{email: "operator@example.test", key: key, registration: registrationInfo}
	if err := manager.saveAccount(user); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "letsencrypt", "account.json")
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("account file mode = %v, %v", info, err)
	}
	loaded, err := manager.loadAccount()
	if err != nil || loaded.email != user.email || loaded.registration.URI != registrationInfo.URI {
		t.Fatalf("loaded account = %#v, %v", loaded, err)
	}
	manager.config.LetsEncrypt.Email = "different@example.test"
	if _, err := manager.loadAccount(); err == nil {
		t.Fatal("account with changed email was reused")
	}
	if err := os.WriteFile(path, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.loadAccount(); err == nil {
		t.Fatal("malformed account state was accepted")
	}
	if err := os.WriteFile(path, []byte(`{"email":"different@example.test","private_key":"bad"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.loadAccount(); err == nil {
		t.Fatal("invalid account key was accepted")
	}
}

func TestCertificatePersistenceAndRenewalShortCircuits(t *testing.T) {
	dir := t.TempDir()
	manager := NewManager(Config{CertPath: dir})
	resource := &certificate.Resource{Certificate: []byte("certificate"), PrivateKey: []byte("private"), CertURL: "cert:url", CertStableURL: "stable:url"}
	if err := manager.saveCertificate("example.com", resource); err != nil {
		t.Fatal(err)
	}
	certDir := filepath.Join(dir, "letsencrypt", "example.com")
	for _, name := range []string{"fullchain.pem", "privkey.pem", "certificate.json"} {
		info, err := os.Stat(filepath.Join(certDir, name))
		if err != nil || info.Mode().Perm() != 0600 {
			t.Errorf("certificate file %s mode=%v err=%v", name, info, err)
		}
	}
	metadata, err := os.ReadFile(filepath.Join(certDir, "certificate.json"))
	if err != nil {
		t.Fatal(err)
	}
	var state certificateState
	if err := json.Unmarshal(metadata, &state); err != nil || state.CertificateURL != resource.CertURL || state.StableURL != resource.CertStableURL {
		t.Fatalf("certificate metadata = %#v, %v", state, err)
	}
	if renewed, expiry, err := manager.RenewIfDue(); err != nil || renewed || !expiry.IsZero() {
		t.Fatalf("disabled renewal = %t, %v, %v", renewed, expiry, err)
	}
	manager.config.Enabled = true
	manager.config.LetsEncrypt.Enabled = true
	manager.config.FQDN = ""
	if renewed, _, err := manager.RenewIfDue(); err != nil || renewed {
		t.Fatalf("renewal without a domain = %t, %v", renewed, err)
	}
	manager.config.FQDN = "example.com"
	if renewed, _, err := manager.RenewIfDue(); err == nil || renewed {
		t.Fatal("invalid existing certificate did not stop renewal")
	}
}
