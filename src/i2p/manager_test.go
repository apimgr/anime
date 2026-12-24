package i2p

import (
	"bufio"
	"context"
	"encoding/binary"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestI2PBase64UsesCustomAlphabet(t *testing.T) {
	raw := []byte{0xfb, 0xff, 0xff, 0xff}
	encoded := i2pEncoding.EncodeToString(raw)
	if strings.ContainsAny(encoded, "+/") {
		t.Fatalf("I2P encoding used standard alphabet: %s", encoded)
	}
	decoded, err := i2pEncoding.DecodeString(encoded)
	if err != nil {
		t.Fatal(err)
	}
	if string(decoded) != string(raw) {
		t.Fatalf("round trip mismatch: %x != %x", decoded, raw)
	}
}

func TestAddressFromPrivateMatchesDestinationHash(t *testing.T) {
	raw := make([]byte, 387)
	binary.BigEndian.PutUint16(raw[385:387], 0)
	priv := i2pEncoding.EncodeToString(raw)
	got, err := AddressFromPrivate(priv)
	if err != nil {
		t.Fatal(err)
	}
	want := "gem7z2yovuoqqbg3sd5qzb5dhaiit6osezfdo3cbuonanzjsuzaq.b32.i2p"
	if got != want {
		t.Fatalf("address = %q, want %q", got, want)
	}
}

func TestDestinationRejectsInvalidAndTruncatedKeys(t *testing.T) {
	if _, err := destinationBytes("not base64!"); err == nil {
		t.Fatal("invalid key accepted")
	}
	short := i2pEncoding.EncodeToString(make([]byte, 386))
	if _, err := destinationBytes(short); err == nil {
		t.Fatal("short destination accepted")
	}
	truncated := make([]byte, 387)
	binary.BigEndian.PutUint16(truncated[385:387], 4)
	if _, err := destinationBytes(i2pEncoding.EncodeToString(truncated)); err == nil {
		t.Fatal("truncated certificate accepted")
	}
}

func TestParseSAMReply(t *testing.T) {
	reply := parseReply("SESSION STATUS RESULT=OK DESTINATION=abc\n")
	if reply.topic != "SESSION" || reply.action != "STATUS" || reply.fields["RESULT"] != "OK" || reply.fields["DESTINATION"] != "abc" {
		t.Fatalf("unexpected reply parse: %#v", reply)
	}
}

func TestWriteAtomicSecurePersistsPrivateFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "site-keys.dat")
	if err := writeAtomicSecure(path, []byte("safe-key\n")); err != nil {
		t.Fatal(err)
	}
	contents, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(contents) != "safe-key\n" {
		t.Fatalf("unexpected content: %q", contents)
	}
	if runtime.GOOS != "windows" {
		st, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if st.Mode().Perm() != 0600 {
			t.Fatalf("key mode = %o, want 600", st.Mode().Perm())
		}
	}
}

func TestDestinationIsPersistedBeforeSessionAndReused(t *testing.T) {
	path := filepath.Join(t.TempDir(), "site-keys.dat")
	raw := make([]byte, 387)
	priv := i2pEncoding.EncodeToString(raw)
	server, client := net.Pipe()
	done := make(chan struct{})
	go func() {
		defer close(done)
		reader := bufio.NewReader(server)
		command, _ := reader.ReadString('\n')
		if !strings.HasPrefix(command, "DEST GENERATE SIGNATURE_TYPE=") {
			return
		}
		_, _ = server.Write([]byte("DEST REPLY PUB=public PRIV=" + priv + "\n"))
	}()
	got, err := loadOrCreateKey(client, bufio.NewReader(client), path, 7)
	if err != nil {
		t.Fatal(err)
	}
	_ = client.Close()
	_ = server.Close()
	<-done
	if got != priv {
		t.Fatal("generated key was not returned")
	}
	second, err := loadOrCreateKey(nil, nil, path, 7)
	if err != nil || second != priv {
		t.Fatalf("persisted key not reused: %v", err)
	}
}

func TestI2PDisabledManagerDoesNotContactProvider(t *testing.T) {
	cfg := DefaultConfig()
	manager := NewManager(context.Background(), cfg, Paths{Config: t.TempDir(), Data: t.TempDir(), Logs: t.TempDir()})
	if err := manager.Start(); err != nil {
		t.Fatal(err)
	}
	status := manager.Status()
	if status.State != StateDisabled || status.HealthStatus != "disabled" || status.Provider != "none" || status.Enabled {
		t.Fatalf("unexpected disabled status: %#v", status)
	}
	if manager.Backend() != nil {
		t.Fatal("disabled I2P allocated a listener")
	}
	if err := manager.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestSAMCommandSocketCanNegotiate(t *testing.T) {
	server, client := net.Pipe()
	defer func() { _ = server.Close() }()
	defer func() { _ = client.Close() }()
	done := make(chan struct{})
	go func() {
		defer close(done)
		reader := bufio.NewReader(server)
		line, _ := reader.ReadString('\n')
		if strings.TrimSpace(line) != "HELLO VERSION MIN=3.1 MAX=3.3" {
			return
		}
		_, _ = server.Write([]byte("HELLO REPLY RESULT=OK VERSION=3.3\n"))
	}()
	reply, err := sendSAM(client, bufio.NewReader(client), time.Second, "HELLO VERSION MIN=3.1 MAX=3.3")
	if err != nil {
		t.Fatal(err)
	}
	if reply.fields["RESULT"] != "OK" {
		t.Fatalf("HELLO result = %q", reply.fields["RESULT"])
	}
	<-done
}

func TestConfigValidationAndDisabledLifecycle(t *testing.T) {
	valid := DefaultConfig()
	if err := valid.Validate(); err != nil {
		t.Fatalf("default I2P config is invalid: %v", err)
	}
	for _, invalid := range []Config{
		func() Config { c := valid; c.VirtualPort = 0; return c }(),
		func() Config { c := valid; c.InboundLength = 8; return c }(),
		func() Config { c := valid; c.OutboundQuantity = 17; return c }(),
		func() Config { c := valid; c.SignatureType = -1; return c }(),
		func() Config { c := valid; c.BootstrapTimeout = 29; return c }(),
		func() Config { c := valid; c.SAMAddress = ""; return c }(),
		func() Config { c := valid; c.SAMAddress = "192.0.2.4:7656"; return c }(),
	} {
		if err := invalid.Validate(); err == nil {
			t.Errorf("invalid config was accepted: %#v", invalid)
		}
	}
	manager := NewManager(context.Background(), valid, Paths{Config: t.TempDir(), Data: t.TempDir(), Logs: t.TempDir()})
	if err := manager.Start(); err != nil {
		t.Fatal(err)
	}
	if err := manager.UpdateConfig(valid); err != nil {
		t.Fatalf("update disabled config: %v", err)
	}
	if err := manager.Restart(); err != nil {
		t.Fatalf("restart disabled config: %v", err)
	}
	updateContext, stopUpdate := context.WithCancel(context.Background())
	stopUpdate()
	if err := manager.UpdateConfigContext(updateContext, valid); err != context.Canceled {
		t.Fatalf("canceled I2P update error = %v, want context.Canceled", err)
	}
	if _, err := manager.RegenerateAddress(); err == nil {
		t.Fatal("regenerate address succeeded while disabled")
	}
	if err := manager.Close(); err != nil {
		t.Fatal(err)
	}
	if err := manager.Start(); err == nil {
		t.Fatal("closed manager restarted")
	}
	if err := manager.UpdateConfig(valid); err == nil {
		t.Fatal("closed manager accepted config update")
	}
	if _, err := manager.RegenerateAddress(); err == nil {
		t.Fatal("closed manager regenerated address")
	}
}

func TestSecurePathBackendAndChangeQueue(t *testing.T) {
	directory := t.TempDir()
	file := filepath.Join(directory, "private")
	if err := os.WriteFile(file, []byte("private"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := securePath(file, 0600); err != nil {
		t.Fatalf("secure private file: %v", err)
	}
	if err := securePath(directory, 0700); err != nil {
		t.Fatalf("secure private directory: %v", err)
	}
	if err := securePath(filepath.Join(directory, "missing"), 0600); err == nil {
		t.Fatal("missing private path succeeded")
	}
	listener, err := listenBackend()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(listener.Addr().String(), "127.0.0.1:") {
		t.Fatalf("I2P backend is not loopback-only: %s", listener.Addr())
	}
	_ = listener.Close()
	manager := NewManager(context.Background(), DefaultConfig(), Paths{})
	first, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	second, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		_ = first.Close()
		t.Fatal(err)
	}
	defer func() { _ = first.Close() }()
	defer func() { _ = second.Close() }()
	manager.publishBackend(first)
	manager.publishBackend(second)
	select {
	case got := <-manager.BackendChanges():
		if got != second {
			t.Fatalf("backend change retained stale listener %v", got)
		}
	default:
		t.Fatal("backend change was not published")
	}
	if err := manager.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestSAMProviderStartsAndPersistsEepsite(t *testing.T) {
	for _, candidate := range []string{"/usr/bin/i2pd", "/usr/sbin/i2pd", "/usr/local/bin/i2pd", "/opt/homebrew/bin/i2pd"} {
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			t.Skipf("system i2pd binary at %s prevents testing the external SAM provider", candidate)
		}
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	key := i2pEncoding.EncodeToString(make([]byte, 387))
	serverDone := make(chan struct{})
	var connections sync.WaitGroup
	go func() {
		defer close(serverDone)
		for {
			conn, acceptErr := listener.Accept()
			if acceptErr != nil {
				return
			}
			connections.Add(1)
			go func() {
				defer connections.Done()
				defer func() { _ = conn.Close() }()
				reader := bufio.NewReader(conn)
				line, readErr := reader.ReadString('\n')
				if readErr != nil || !strings.HasPrefix(line, "HELLO VERSION ") {
					return
				}
				_, _ = conn.Write([]byte("HELLO REPLY RESULT=OK VERSION=3.3\n"))
				for {
					line, readErr = reader.ReadString('\n')
					if readErr != nil {
						return
					}
					switch {
					case strings.HasPrefix(line, "DEST GENERATE "):
						_, _ = conn.Write([]byte("DEST REPLY PUB=public PRIV=" + key + "\n"))
					case strings.HasPrefix(line, "SESSION CREATE "):
						_, _ = conn.Write([]byte("SESSION STATUS RESULT=OK\n"))
					case strings.HasPrefix(line, "STREAM FORWARD "):
						_, _ = conn.Write([]byte("STREAM STATUS RESULT=OK\n"))
					default:
						return
					}
				}
			}()
		}
	}()
	t.Cleanup(func() {
		_ = listener.Close()
		<-serverDone
		connections.Wait()
	})
	t.Setenv("PATH", t.TempDir())
	root := t.TempDir()
	paths := Paths{Config: filepath.Join(root, "config"), Data: filepath.Join(root, "data"), Logs: filepath.Join(root, "logs")}
	cfg := DefaultConfig()
	cfg.Enabled = true
	cfg.SAMAddress = listener.Addr().String()
	manager := NewManager(context.Background(), cfg, paths)
	t.Cleanup(func() { _ = manager.Close() })
	if err := manager.Start(); err != nil {
		t.Fatalf("start external SAM provider: %v", err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for manager.Status().State != StateRunning && time.Now().Before(deadline) {
		status := manager.Status()
		if status.State == StateError || status.State == StateNoProvider {
			t.Fatalf("SAM provider entered %s state", status.State)
		}
		time.Sleep(10 * time.Millisecond)
	}
	status := manager.Status()
	if status.State != StateRunning || !status.Running || status.Provider != "sam" || !strings.HasSuffix(status.Hostname, ".b32.i2p") {
		t.Fatalf("running status = %#v", status)
	}
	if manager.Backend() == nil {
		t.Fatal("successful SAM forwarding did not publish the backend listener")
	}
	keyPath := filepath.Join(paths.Data, "i2p", "site", "site-keys.dat")
	stored, err := os.ReadFile(keyPath)
	if err != nil || string(stored) != key+"\n" {
		t.Fatalf("persisted destination key = %q, %v", stored, err)
	}
	if info, err := os.Stat(keyPath); err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("destination key mode = %v, %v", info, err)
	}
	address, err := manager.RegenerateAddress()
	if err != nil || address != status.Hostname || manager.Status().State != StateRunning {
		t.Fatalf("regenerate I2P address = %q, status %#v, error %v", address, manager.Status(), err)
	}
	if err := manager.Close(); err != nil {
		t.Fatalf("close SAM provider: %v", err)
	}
	if manager.Backend() != nil || manager.Status().Running {
		t.Fatal("closed SAM provider still reports a running backend")
	}
}
