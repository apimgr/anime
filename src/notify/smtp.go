package notify

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"mime"
	"net"
	"net/mail"
	"net/netip"
	"net/smtp"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

// SMTPConfig contains the relay and sender settings for the email plugin.
type SMTPConfig struct {
	Host, Username, Password string
	Port                     int
	TLS                      string
	AppName                  string
	FromName, FromEmail      string
	ReplyTo                  string
	FQDN                     string
	Timeout                  time.Duration
}

// SMTPTransport sends single-recipient RFC 5322/MIME messages.
type SMTPTransport struct {
	Config    SMTPConfig
	available atomic.Bool
}

// SMTPHostCandidate is one host in the caller's ordered auto-detection list.
type SMTPHostCandidate struct {
	Host string
	Port int
}

// NewSMTPTransport validates static settings. Probe must be called after
// startup and config reload to enable delivery.
func NewSMTPTransport(config SMTPConfig) (*SMTPTransport, error) {
	if config.Host == "" {
		return nil, ErrSMTPUnavailable
	}
	if strings.TrimSpace(config.FQDN) == "" {
		return nil, ErrSMTPUnavailable
	}
	if config.Port < 1 || config.Port > 65535 {
		return nil, errors.New("invalid SMTP port")
	}
	if config.TLS == "" {
		config.TLS = "auto"
	}
	switch config.TLS {
	case "auto", "tls", "starttls", "none":
	default:
		return nil, errors.New("invalid SMTP TLS mode")
	}
	if config.Timeout <= 0 {
		config.Timeout = 10 * time.Second
	}
	if config.FromName == "" {
		config.FromName = config.AppName
		if config.FromName == "" {
			config.FromName = "Application"
		}
	}
	if config.FromEmail == "" {
		config.FromEmail = "no-reply@" + config.FQDN
	}
	return &SMTPTransport{Config: config}, nil
}

// DetectSMTP probes candidates in caller-provided priority order, using the
// configured port or the PART 17 defaults 25, 465, and 587 for each host.
func DetectSMTP(ctx context.Context, hosts []string, timeout time.Duration) (*SMTPTransport, error) {
	for _, host := range hosts {
		for _, port := range []int{25, 465, 587} {
			transport, err := NewSMTPTransport(SMTPConfig{Host: host, Port: port, TLS: "auto", Timeout: timeout})
			if err != nil {
				continue
			}
			if transport.Probe(ctx) == nil {
				return transport, nil
			}
		}
	}
	return nil, ErrSMTPUnavailable
}

func (s *SMTPTransport) Name() string                   { return "email" }
func (s *SMTPTransport) Available(context.Context) bool { return s != nil && s.available.Load() }

// Probe performs the same EHLO and TLS negotiation used for delivery.
func (s *SMTPTransport) Probe(ctx context.Context) error {
	if s == nil || s.Config.Host == "" {
		return ErrSMTPUnavailable
	}
	client, conn, tlsActive, err := s.connect(ctx)
	if err != nil {
		s.available.Store(false)
		return err
	}
	_ = client.Close()
	_ = conn.Close()
	if s.Config.Username != "" && !tlsActive {
		s.available.Store(false)
		return errors.New("SMTP credentials require TLS")
	}
	s.available.Store(true)
	return nil
}

// Deliver sends one message to exactly one address and requires successful probe.
func (s *SMTPTransport) Deliver(ctx context.Context, delivery Delivery) error {
	if !s.Available(ctx) {
		return ErrSMTPUnavailable
	}
	if len(delivery.Recipients) != 1 {
		return errors.New("SMTP delivery requires exactly one recipient")
	}
	message, err := s.message(delivery, delivery.Recipients[0])
	if err != nil {
		return err
	}
	client, conn, tlsActive, err := s.connect(ctx)
	if err != nil {
		s.available.Store(false)
		return err
	}
	defer func() { _ = client.Close() }()
	defer func() { _ = conn.Close() }()
	if s.Config.Username != "" {
		if !tlsActive {
			return errors.New("SMTP credentials require TLS")
		}
		if err := client.Auth(smtp.PlainAuth("", s.Config.Username, s.Config.Password, s.Config.Host)); err != nil {
			return errors.New("SMTP authentication failed")
		}
	}
	from, err := parseMailbox(s.Config.FromEmail)
	if err != nil {
		return errors.New("invalid SMTP sender")
	}
	to, err := parseMailbox(delivery.Recipients[0])
	if err != nil {
		return errors.New("invalid SMTP recipient")
	}
	if err = client.Mail(from); err == nil {
		err = client.Rcpt(to)
	}
	if err != nil {
		return errors.New("SMTP envelope rejected")
	}
	w, err := client.Data()
	if err != nil {
		return errors.New("SMTP message rejected")
	}
	if _, err = w.Write(message); err != nil {
		_ = w.Close()
		return errors.New("SMTP message write failed")
	}
	if err := w.Close(); err != nil {
		return errors.New("SMTP message rejected")
	}
	return nil
}

func (s *SMTPTransport) connect(ctx context.Context) (*smtp.Client, net.Conn, bool, error) {
	address := net.JoinHostPort(s.Config.Host, strconv.Itoa(s.Config.Port))
	dialer := &net.Dialer{Timeout: s.Config.Timeout}
	var conn net.Conn
	var err error
	implicit := s.Config.TLS == "tls" || (s.Config.TLS == "auto" && s.Config.Port == 465)
	if implicit {
		raw, dialErr := dialer.DialContext(ctx, "tcp", address)
		if dialErr != nil {
			return nil, nil, false, dialErr
		}
		tlsConn := tls.Client(raw, s.tlsConfig())
		if err = tlsConn.HandshakeContext(ctx); err != nil {
			_ = raw.Close()
			return nil, nil, false, err
		}
		conn = tlsConn
	} else {
		conn, err = dialer.DialContext(ctx, "tcp", address)
		if err != nil {
			return nil, nil, false, err
		}
	}
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	} else {
		_ = conn.SetDeadline(time.Now().Add(s.Config.Timeout))
	}
	client, err := smtp.NewClient(conn, s.Config.Host)
	if err != nil {
		_ = conn.Close()
		return nil, nil, false, err
	}
	tlsActive := implicit
	mode := s.Config.TLS
	if mode == "auto" || mode == "starttls" {
		offered, _ := client.Extension("STARTTLS")
		if offered {
			if err := client.StartTLS(s.tlsConfig()); err != nil {
				_ = client.Close()
				_ = conn.Close()
				return nil, nil, false, err
			}
			tlsActive = true
		} else if mode == "starttls" {
			_ = client.Close()
			_ = conn.Close()
			return nil, nil, false, errors.New("SMTP server does not offer STARTTLS")
		}
	}
	if mode == "tls" && !implicit {
		_ = client.Close()
		_ = conn.Close()
		return nil, nil, false, errors.New("SMTP TLS setup failed")
	}
	if mode == "none" {
		tlsActive = false
	}
	return client, conn, tlsActive, nil
}

func (s *SMTPTransport) tlsConfig() *tls.Config {
	cfg := &tls.Config{MinVersion: tls.VersionTLS12, ServerName: s.Config.Host}
	if ip, err := netip.ParseAddr(s.Config.Host); err == nil && (ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.Is4() && netip.MustParsePrefix("100.64.0.0/10").Contains(ip)) {
		// Only an explicitly configured private IP literal relaxes certificate validation.
		cfg.InsecureSkipVerify = true
	}
	return cfg
}

func (s *SMTPTransport) message(delivery Delivery, recipient string) ([]byte, error) {
	if strings.ContainsAny(s.Config.FromName+s.Config.FromEmail+s.Config.ReplyTo+recipient+delivery.Subject, "\r\n") {
		return nil, errors.New("SMTP headers may not contain CR or LF")
	}
	if strings.TrimSpace(delivery.Subject) == "" || strings.TrimSpace(delivery.Text) == "" || strings.TrimSpace(delivery.HTML) == "" {
		return nil, errors.New("SMTP subject and message bodies are required")
	}
	from, err := parseMailbox(s.Config.FromEmail)
	if err != nil {
		return nil, errors.New("invalid SMTP sender")
	}
	to, err := parseMailbox(recipient)
	if err != nil {
		return nil, errors.New("invalid SMTP recipient")
	}
	boundaryBytes := make([]byte, 18)
	if _, err := rand.Read(boundaryBytes); err != nil {
		return nil, errors.New("could not create MIME boundary")
	}
	messageIDBytes := make([]byte, 16)
	if _, err := rand.Read(messageIDBytes); err != nil {
		return nil, errors.New("could not create message id")
	}
	boundary := "anime-" + fmt.Sprintf("%x", boundaryBytes)
	idHost := s.Config.FQDN
	if len(idHost) > 253 || strings.ContainsAny(idHost, " <>\r\n") {
		idHost = "localhost"
	}
	fromHeader := (&mail.Address{Name: s.Config.FromName, Address: from}).String()
	toHeader := (&mail.Address{Address: to}).String()
	encodedSubject := mime.QEncoding.Encode("UTF-8", delivery.Subject)
	var b strings.Builder
	for _, header := range [][2]string{
		{"From", fromHeader}, {"To", toHeader}, {"Subject", encodedSubject},
		{"Date", time.Now().Format(time.RFC1123Z)}, {"Message-ID", fmt.Sprintf("<%x@%s>", messageIDBytes, idHost)},
		{"MIME-Version", "1.0"}, {"Auto-Submitted", "auto-generated"},
		{"Content-Type", fmt.Sprintf("multipart/alternative; boundary=\"%s\"", boundary)},
	} {
		if err := writeFoldedHeader(&b, header[0], header[1]); err != nil {
			return nil, err
		}
	}
	if s.Config.ReplyTo != "" {
		if strings.ContainsAny(s.Config.ReplyTo, "\r\n") {
			return nil, errors.New("SMTP headers may not contain CR or LF")
		}
		reply, err := parseMailbox(s.Config.ReplyTo)
		if err != nil {
			return nil, errors.New("invalid SMTP Reply-To")
		}
		if err := writeFoldedHeader(&b, "Reply-To", reply); err != nil {
			return nil, err
		}
	}
	fmt.Fprintf(&b, "\r\n--%s\r\nContent-Type: text/plain; charset=UTF-8\r\nContent-Transfer-Encoding: base64\r\n\r\n%s\r\n--%s\r\nContent-Type: text/html; charset=UTF-8\r\nContent-Transfer-Encoding: base64\r\n\r\n%s\r\n--%s--\r\n", boundary, wrapBase64([]byte(delivery.Text)), boundary, wrapBase64([]byte(delivery.HTML)), boundary)
	return []byte(b.String()), nil
}

func writeFoldedHeader(builder *strings.Builder, name, value string) error {
	if strings.ContainsAny(value, "\r\n") {
		return errors.New("SMTP headers may not contain CR or LF")
	}
	words := strings.Fields(value)
	if len(words) == 0 {
		return errors.New("SMTP header value is empty")
	}
	line := name + ":"
	for _, word := range words {
		if len(word)+1 > 998 {
			return errors.New("SMTP header exceeds 998 octets")
		}
		if len(line)+1+len(word) > 78 && line != name+":" {
			builder.WriteString(line + "\r\n")
			line = " " + word
		} else if len(line)+1+len(word) > 998 {
			builder.WriteString(line + "\r\n")
			line = " " + word
		} else {
			line += " " + word
		}
	}
	if len(line) > 998 {
		return errors.New("SMTP header exceeds 998 octets")
	}
	builder.WriteString(line + "\r\n")
	return nil
}

func parseMailbox(input string) (string, error) {
	if strings.ContainsAny(input, "\r\n") {
		return "", errors.New("newline in mailbox")
	}
	address, err := mail.ParseAddress(input)
	if err != nil || address.Address == "" || strings.ContainsAny(address.Address, " <>\r\n") {
		return "", errors.New("invalid mailbox")
	}
	return address.Address, nil
}

func wrapBase64(data []byte) string {
	encoded := base64.StdEncoding.EncodeToString(data)
	var wrapped strings.Builder
	for len(encoded) > 76 {
		wrapped.WriteString(encoded[:76])
		wrapped.WriteString("\r\n")
		encoded = encoded[76:]
	}
	wrapped.WriteString(encoded)
	return wrapped.String()
}
