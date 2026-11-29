package backup

import (
	"archive/tar"
	"compress/gzip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func writeTestArchive(t *testing.T, path string, entries []tar.Header, contents []string) {
	t.Helper()
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	gz := gzip.NewWriter(file)
	writer := tar.NewWriter(gz)
	for index, header := range entries {
		if err := writer.WriteHeader(&header); err != nil {
			t.Fatal(err)
		}
		if header.Typeflag == tar.TypeReg {
			if _, err := writer.Write([]byte(contents[index])); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestRestoreLegacyArchive(t *testing.T) {
	root := t.TempDir()
	archive := filepath.Join(root, "backup.tar.gz")
	writeTestArchive(t, archive, []tar.Header{
		{Name: "config/server.yml", Typeflag: tar.TypeReg, Mode: 0600, Size: int64(len("server: {}\n"))},
		{Name: "data/db/seed.bin", Typeflag: tar.TypeReg, Mode: 0600, Size: int64(len("database"))},
	}, []string{"server: {}\n", "database"})
	configDir, dataDir := filepath.Join(root, "config"), filepath.Join(root, "data")
	if err := Restore(archive, configDir, dataDir, RestoreLimits{}); err != nil {
		t.Fatal(err)
	}
	configBytes, err := os.ReadFile(filepath.Join(configDir, "server.yml"))
	if err != nil || string(configBytes) != "server: {}\n" {
		t.Fatalf("restored config = %q, err = %v", configBytes, err)
	}
	dbBytes, err := os.ReadFile(filepath.Join(dataDir, "db", "seed.bin"))
	if err != nil || string(dbBytes) != "database" {
		t.Fatalf("restored data = %q, err = %v", dbBytes, err)
	}
}

func TestRestoreRemovesStaleFilesFromBothTrees(t *testing.T) {
	root := t.TempDir()
	archive := filepath.Join(root, "backup.tar.gz")
	writeTestArchive(t, archive, []tar.Header{
		{Name: "config/server.yml", Typeflag: tar.TypeReg, Mode: 0600, Size: int64(len("server: {}\n"))},
		{Name: "data/db/seed.bin", Typeflag: tar.TypeReg, Mode: 0600, Size: int64(len("restored"))},
	}, []string{"server: {}\n", "restored"})
	configDir, dataDir := filepath.Join(root, "config"), filepath.Join(root, "data")
	if err := os.MkdirAll(configDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dataDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(configDir, "stale.conf"), []byte("stale"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dataDir, "stale.dat"), []byte("stale"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := Restore(archive, configDir, dataDir, RestoreLimits{}); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{filepath.Join(configDir, "stale.conf"), filepath.Join(dataDir, "stale.dat")} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Errorf("stale restore path %q remains: %v", path, err)
		}
	}
}

func TestRestoreRollsBackWhenSecondTreePublishFails(t *testing.T) {
	root := t.TempDir()
	configDir, dataDir := filepath.Join(root, "config"), filepath.Join(root, "data")
	configStage, dataStage := filepath.Join(root, "staged-config"), filepath.Join(root, "staged-data")
	for _, directory := range []string{configDir, dataDir, configStage, dataStage} {
		if err := os.MkdirAll(directory, 0700); err != nil {
			t.Fatal(err)
		}
	}
	for _, item := range []struct{ directory, name, value string }{
		{configDir, "state", "old-config"}, {dataDir, "state", "old-data"},
		{configStage, "state", "new-config"}, {dataStage, "state", "new-data"},
	} {
		if err := os.WriteFile(filepath.Join(item.directory, item.name), []byte(item.value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	call := 0
	rename := func(oldPath, newPath string) error {
		call++
		if call == 4 {
			return os.ErrPermission
		}
		return os.Rename(oldPath, newPath)
	}
	err := replaceRestorePairUsing(configStage, dataStage, configDir, dataDir, rename)
	if err == nil {
		t.Fatal("expected second destination publish failure")
	}
	for _, item := range []struct{ path, want string }{{filepath.Join(configDir, "state"), "old-config"}, {filepath.Join(dataDir, "state"), "old-data"}} {
		contents, err := os.ReadFile(item.path)
		if err != nil || string(contents) != item.want {
			t.Fatalf("rollback did not preserve %q: got %q, err %v", item.path, contents, err)
		}
	}
}

func TestRestoreIncludesAndRewritesExternalTLSFiles(t *testing.T) {
	root := t.TempDir()
	configDir, dataDir := filepath.Join(root, "config"), filepath.Join(root, "data")
	if err := os.MkdirAll(configDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dataDir, 0700); err != nil {
		t.Fatal(err)
	}
	certPath, keyPath := filepath.Join(root, "external-cert.pem"), filepath.Join(root, "external-key.pem")
	if err := os.WriteFile(certPath, []byte("certificate"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyPath, []byte("private key"), 0600); err != nil {
		t.Fatal(err)
	}
	serverConfig := "server:\n  ssl:\n    cert: " + certPath + "\n    key: " + keyPath + "\n"
	if err := os.WriteFile(filepath.Join(configDir, "server.yml"), []byte(serverConfig), 0600); err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(root, "backup.tar.gz")
	if _, err := Create(CreateOptions{ConfigDir: configDir, DataDir: dataDir, OutputPath: archive}); err != nil {
		t.Fatal(err)
	}
	restoredConfig, restoredData := filepath.Join(root, "restored-config"), filepath.Join(root, "restored-data")
	if err := Restore(archive, restoredConfig, restoredData, RestoreLimits{}); err != nil {
		t.Fatal(err)
	}
	for _, item := range []struct{ name, want string }{{"cert.pem", "certificate"}, {"key.pem", "private key"}} {
		path := filepath.Join(restoredConfig, "ssl", item.name)
		contents, err := os.ReadFile(path)
		if err != nil || string(contents) != item.want {
			t.Fatalf("restored TLS file %q = %q, err = %v", item.name, contents, err)
		}
	}
	var settings serverTLSPaths
	contents, err := os.ReadFile(filepath.Join(restoredConfig, "server.yml"))
	if err != nil {
		t.Fatal(err)
	}
	if err := yaml.Unmarshal(contents, &settings); err != nil {
		t.Fatal(err)
	}
	if settings.Server.SSL.Cert != filepath.Join(restoredConfig, "ssl", "cert.pem") || settings.Server.SSL.Key != filepath.Join(restoredConfig, "ssl", "key.pem") {
		t.Fatalf("restored TLS paths = %q / %q", settings.Server.SSL.Cert, settings.Server.SSL.Key)
	}
	keyInfo, err := os.Stat(filepath.Join(restoredConfig, "ssl", "key.pem"))
	if err != nil || keyInfo.Mode().Perm() != 0600 {
		t.Fatalf("restored TLS key mode = %v, err = %v", keyInfo, err)
	}
}

func TestRestoreRejectsTraversalBeforeWriting(t *testing.T) {
	root := t.TempDir()
	archive := filepath.Join(root, "backup.tar.gz")
	writeTestArchive(t, archive, []tar.Header{{Name: "config/../../outside", Typeflag: tar.TypeReg, Mode: 0600, Size: 4}}, []string{"evil"})
	configDir, dataDir := filepath.Join(root, "config"), filepath.Join(root, "data")
	if err := os.MkdirAll(configDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dataDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(configDir, "existing.conf"), []byte("old config"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dataDir, "existing.dat"), []byte("old data"), 0600); err != nil {
		t.Fatal(err)
	}
	err := Restore(archive, configDir, dataDir, RestoreLimits{})
	if err == nil || !strings.Contains(err.Error(), "unsafe path") {
		t.Fatalf("expected traversal rejection, got %v", err)
	}
	for _, item := range []struct{ path, want string }{{filepath.Join(configDir, "existing.conf"), "old config"}, {filepath.Join(dataDir, "existing.dat"), "old data"}} {
		contents, err := os.ReadFile(item.path)
		if err != nil || string(contents) != item.want {
			t.Fatalf("failed restore changed %q: got %q, err %v", item.path, contents, err)
		}
	}
}

func TestRestoreRejectsLinks(t *testing.T) {
	root := t.TempDir()
	archive := filepath.Join(root, "backup.tar.gz")
	writeTestArchive(t, archive, []tar.Header{{Name: "config/link", Typeflag: tar.TypeSymlink, Linkname: "../../outside"}}, []string{""})
	err := Restore(archive, filepath.Join(root, "config"), filepath.Join(root, "data"), RestoreLimits{})
	if err == nil || !strings.Contains(err.Error(), "unsupported file type") {
		t.Fatalf("expected link rejection, got %v", err)
	}
}

func TestEncryptedBackupCreateAndRestore(t *testing.T) {
	root := t.TempDir()
	configDir, dataDir := filepath.Join(root, "config"), filepath.Join(root, "data")
	if err := os.MkdirAll(configDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dataDir, "db"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(configDir, "server.yml"), []byte("server: {}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dataDir, "db", "seed.bin"), []byte("database bytes"), 0600); err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(root, "anime_backup.tar.gz")
	manifest, err := Create(CreateOptions{ConfigDir: configDir, DataDir: dataDir, OutputPath: archive, AppVersion: "1.2.3", Password: "correct horse battery staple", IncludeData: true})
	if err != nil {
		t.Fatal(err)
	}
	archive += ".enc"
	if !manifest.Encrypted || manifest.EncryptionMethod != "AES-256-GCM" {
		t.Fatalf("unexpected encryption manifest: %+v", manifest)
	}
	wrongPasswordTarget := filepath.Join(root, "wrong-config")
	if err := RestoreWithPassword(archive, wrongPasswordTarget, filepath.Join(root, "wrong-data"), "wrong password", RestoreLimits{}); err == nil {
		t.Fatal("expected wrong password rejection")
	}
	if _, err := os.Stat(wrongPasswordTarget); !os.IsNotExist(err) {
		t.Fatalf("restore modified destination before password validation: %v", err)
	}
	restoredConfig, restoredData := filepath.Join(root, "restored-config"), filepath.Join(root, "restored-data")
	if err := RestoreWithPassword(archive, restoredConfig, restoredData, "correct horse battery staple", RestoreLimits{}); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(restoredData, "db", "seed.bin"))
	if err != nil || string(got) != "database bytes" {
		t.Fatalf("restored data = %q, err = %v", got, err)
	}
}

func TestComplianceBlocksUnencryptedBackup(t *testing.T) {
	root := t.TempDir()
	configDir := filepath.Join(root, "config")
	if err := os.Mkdir(configDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(configDir, "server.yml"), []byte("server: {}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	_, err := Create(CreateOptions{ConfigDir: configDir, OutputPath: filepath.Join(root, "backup.tar.gz"), Compliance: true})
	if err == nil {
		t.Fatal("expected compliance mode to refuse an unencrypted backup")
	}
}
