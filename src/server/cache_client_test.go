package server

import (
	"os"
	"path/filepath"
	"testing"
)

func TestResolveCacheTLSPathKeepsPathsInsideSSLDirectory(t *testing.T) {
	configDir := t.TempDir()
	sslDir := filepath.Join(configDir, "ssl")
	if err := os.MkdirAll(sslDir, 0700); err != nil {
		t.Fatal(err)
	}
	path, err := resolveCacheTLSPath(configDir, "ca/../ca.pem")
	if err != nil {
		t.Fatalf("resolve valid relative TLS path: %v", err)
	}
	if path != filepath.Join(sslDir, "ca.pem") {
		t.Fatalf("resolved TLS path = %q, want %q", path, filepath.Join(sslDir, "ca.pem"))
	}
	for _, name := range []string{"", "../outside.pem", "../../etc/passwd", filepath.Join(string(filepath.Separator), "etc", "passwd")} {
		if _, err := resolveCacheTLSPath(configDir, name); err == nil {
			t.Errorf("resolveCacheTLSPath(%q) unexpectedly succeeded", name)
		}
	}
}

func TestResolveCacheTLSPathRejectsSymlinkEscape(t *testing.T) {
	root := t.TempDir()
	sslDir := filepath.Join(root, "config", "ssl")
	outsideDir := filepath.Join(root, "outside")
	if err := os.MkdirAll(sslDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(outsideDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outsideDir, "cert.pem"), []byte("certificate"), 0600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(sslDir, "outside")
	if err := os.Symlink(outsideDir, link); err != nil {
		t.Skipf("symlink creation unavailable: %v", err)
	}
	if _, err := resolveCacheTLSPath(filepath.Join(root, "config"), filepath.Join("outside", "cert.pem")); err == nil {
		t.Fatal("TLS path through an escaping symlink unexpectedly succeeded")
	}
}
