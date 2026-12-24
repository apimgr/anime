package paths

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestGetDefaultDirs(t *testing.T) {
	configDir, dataDir, logsDir := GetDefaultDirs("anime")

	if configDir == "" || dataDir == "" || logsDir == "" {
		t.Fatalf("expected non-empty dirs, got config=%q data=%q logs=%q", configDir, dataDir, logsDir)
	}

	if runtime.GOOS != "windows" && os.Geteuid() != 0 {
		if !filepath.IsAbs(configDir) {
			t.Errorf("expected absolute config dir, got %q", configDir)
		}
	}

	for _, dir := range []string{configDir, dataDir, logsDir} {
		if !strings.Contains(dir, "anime") {
			t.Errorf("expected dir %q to contain project %q", dir, "anime")
		}
		if !IsRunningInContainer() && !strings.Contains(dir, OrgName) {
			t.Errorf("expected native dir %q to contain org %q", dir, OrgName)
		}
	}
}

func TestEnsureDirAndEnsureDirs(t *testing.T) {
	base := t.TempDir()
	configDir := filepath.Join(base, "config")
	dataDir := filepath.Join(base, "data")
	logsDir := filepath.Join(base, "logs")

	if err := EnsureDir(configDir, false); err != nil {
		t.Fatalf("EnsureDir returned error: %v", err)
	}
	if info, err := os.Stat(configDir); err != nil || !info.IsDir() {
		t.Fatalf("expected directory to exist: %v", err)
	}

	if err := EnsureDirs(configDir, dataDir, logsDir); err != nil {
		t.Fatalf("EnsureDirs returned error: %v", err)
	}
	for _, dir := range []string{configDir, dataDir, logsDir} {
		if info, err := os.Stat(dir); err != nil || !info.IsDir() {
			t.Errorf("expected directory %q to exist: %v", dir, err)
		}
	}
}

func TestEnsureRuntimeDirectoriesCreatesCacheTemporaryDirectory(t *testing.T) {
	base := t.TempDir()
	directories := Directories{
		Config: filepath.Join(base, "config"),
		Data:   filepath.Join(base, "data"),
		Cache:  filepath.Join(base, "cache"),
		Logs:   filepath.Join(base, "logs"),
		Backup: filepath.Join(base, "backup"),
		DB:     filepath.Join(base, "db"),
	}
	if err := EnsureRuntimeDirectories(directories); err != nil {
		t.Fatalf("EnsureRuntimeDirectories() error = %v", err)
	}
	if info, err := os.Stat(filepath.Join(directories.Cache, "tmp")); err != nil || !info.IsDir() {
		t.Fatalf("cache temporary directory was not created: %v", err)
	}
}

func TestEnsureDirsFailsOnFirstError(t *testing.T) {
	base := t.TempDir()
	blocker := filepath.Join(base, "blocker")
	if err := os.WriteFile(blocker, []byte("x"), 0644); err != nil {
		t.Fatalf("failed to write blocker file: %v", err)
	}
	// blocker is a file, so MkdirAll underneath it must fail.
	configDir := filepath.Join(blocker, "config")
	dataDir := filepath.Join(base, "data")
	logsDir := filepath.Join(base, "logs")

	if err := EnsureDirs(configDir, dataDir, logsDir); err == nil {
		t.Fatal("expected error when configDir cannot be created")
	}
}

func TestEnsureDirsFailsOnDataDirError(t *testing.T) {
	base := t.TempDir()
	blocker := filepath.Join(base, "blocker")
	if err := os.WriteFile(blocker, []byte("x"), 0644); err != nil {
		t.Fatalf("failed to write blocker file: %v", err)
	}
	configDir := filepath.Join(base, "config")
	dataDir := filepath.Join(blocker, "data")
	logsDir := filepath.Join(base, "logs")

	if err := EnsureDirs(configDir, dataDir, logsDir); err == nil {
		t.Fatal("expected error when dataDir cannot be created")
	}
}

func TestEnsureDirsFailsOnLogsDirError(t *testing.T) {
	base := t.TempDir()
	blocker := filepath.Join(base, "blocker")
	if err := os.WriteFile(blocker, []byte("x"), 0644); err != nil {
		t.Fatalf("failed to write blocker file: %v", err)
	}
	configDir := filepath.Join(base, "config")
	dataDir := filepath.Join(base, "data")
	logsDir := filepath.Join(blocker, "logs")

	if err := EnsureDirs(configDir, dataDir, logsDir); err == nil {
		t.Fatal("expected error when logsDir cannot be created")
	}
}

func TestIsRunningInContainer(t *testing.T) {
	got := IsRunningInContainer()

	want := false
	if isSystemServiceContext() {
		if got {
			t.Error("system service context must not be treated as an application container")
		}
		return
	}
	for _, marker := range []string{"/.dockerenv", "/run/.containerenv", "/dev/lxc"} {
		if _, err := os.Stat(marker); err == nil {
			want = true
		}
	}
	if os.Getenv("container") != "" || os.Getenv("KUBERNETES_SERVICE_HOST") != "" {
		want = true
	}
	if data, err := os.ReadFile("/proc/1/comm"); err == nil {
		switch strings.TrimSpace(string(data)) {
		case "tini", "dumb-init", "s6-svscan", "runsv", "runsvdir", "catatonit":
			want = true
		}
	}
	if got != want {
		t.Errorf("IsRunningInContainer() = %v, want %v", got, want)
	}
}

func TestServiceManagerContextOverridesContainerMarkers(t *testing.T) {
	t.Setenv("INVOCATION_ID", "test-unit")
	if IsRunningInContainer() {
		t.Fatal("systemd service context was treated as an application container")
	}
}

func TestSystemContainerUsesHostPaths(t *testing.T) {
	tests := []struct {
		name        string
		container   string
		process     string
		lxcMarker   bool
		systemd     bool
		openrc      bool
		wantHostDir bool
	}{
		{name: "Incus systemd", container: "lxc", process: "systemd", lxcMarker: true, systemd: true, wantHostDir: true},
		{name: "Incus OpenRC", container: "lxc", process: "init", lxcMarker: true, openrc: true, wantHostDir: true},
		{name: "application container with systemd", container: "docker", process: "systemd", systemd: true},
		{name: "systemd without container marker", process: "systemd", systemd: true},
		{name: "LXC without init manager", container: "lxc", process: "tini", lxcMarker: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := systemContainerUsesHostPaths(test.container, test.process, test.lxcMarker, test.systemd, test.openrc)
			if got != test.wantHostDir {
				t.Fatalf("systemContainerUsesHostPaths() = %v, want %v", got, test.wantHostDir)
			}
		})
	}
}

func TestGetBackupDir(t *testing.T) {
	got := GetBackupDir("anime")
	want := ResolveDefaultDirectories("anime").Backup
	if got != want {
		t.Errorf("GetBackupDir() = %q, want %q", got, want)
	}
}

func TestResolveDefaultDirectoriesByPlatform(t *testing.T) {
	linux := resolveDirectories("linux", true, false, "/home/test", "", "", "", "anime")
	if linux.Config != "/etc/apimgr/anime" || linux.Data != "/var/lib/apimgr/anime" || linux.Cache != "/var/cache/apimgr/anime" || linux.Logs != "/var/log/apimgr/anime" || linux.PID != "/var/run/apimgr/anime/anime.pid" {
		t.Fatalf("unexpected Linux system directories: %#v", linux)
	}
	bsd := resolveDirectories("freebsd", true, false, "/home/test", "", "", "", "anime")
	if bsd.Config != "/usr/local/etc/apimgr/anime" || bsd.Data != "/var/db/apimgr/anime" || bsd.PID != "/var/run/apimgr/anime/anime.pid" {
		t.Fatalf("unexpected BSD system directories: %#v", bsd)
	}
	macos := resolveDirectories("darwin", false, false, "/Users/test", "", "", "", "anime")
	if macos.Config != "/Users/test/Library/Application Support/apimgr/anime" || macos.Logs != "/Users/test/Library/Logs/apimgr/anime" {
		t.Fatalf("unexpected macOS user directories: %#v", macos)
	}
	container := resolveDirectories("linux", true, true, "/root", "", "", "", "anime")
	if container.Config != "/config/anime" || container.DB != "/data/db/sqlite" || container.Logs != "/data/log/anime" {
		t.Fatalf("unexpected container directories: %#v", container)
	}
}

func TestSafeDirPathPreservesAbsoluteAndRejectsTraversal(t *testing.T) {
	cwd := filepath.Join(string(os.PathSeparator), "work", "project")
	absolute := filepath.Join(string(os.PathSeparator), "srv", "anime data")
	got, err := SafeDirPath(absolute, cwd)
	if err != nil || got != absolute {
		t.Fatalf("SafeDirPath(%q)=%q err=%v", absolute, got, err)
	}
	if _, err := SafeDirPath("../outside", cwd); err == nil {
		t.Fatal("parent traversal accepted")
	}
	if _, err := SafeDirPath("bad\x00path", cwd); err == nil {
		t.Fatal("NUL accepted")
	}
	if _, err := SafeDirPath("bad\npath", cwd); err == nil {
		t.Fatal("control character accepted")
	}
}

func TestValidateRuntimeDirectoriesRejectsUnsafePaths(t *testing.T) {
	cwd := filepath.Join(string(os.PathSeparator), "work", "project")
	valid := Directories{Config: filepath.Join(cwd, "config"), Data: filepath.Join(cwd, "data"), Cache: filepath.Join(cwd, "cache"), Logs: filepath.Join(cwd, "logs"), Backup: filepath.Join(cwd, "backup"), DB: filepath.Join(cwd, "data", "db"), PID: filepath.Join(cwd, "data", "anime.pid")}
	if err := ValidateRuntimeDirectories(valid, cwd); err != nil {
		t.Fatalf("valid app paths rejected: %v", err)
	}
	unsafe := valid
	unsafe.Data = string(os.PathSeparator)
	if err := ValidateRuntimeDirectories(unsafe, cwd); err == nil {
		t.Fatal("filesystem root accepted")
	}
	unsafe = valid
	unsafe.Config = filepath.Join(string(os.PathSeparator), "work")
	if err := ValidateRuntimeDirectories(unsafe, cwd); err == nil {
		t.Fatal("working-directory ancestor accepted")
	}
	unsafe = valid
	unsafe.Logs = filepath.Join(unsafe.Data, "nested")
	if err := ValidateRuntimeDirectories(unsafe, cwd); err == nil {
		t.Fatal("unapproved overlapping path accepted")
	}
	unsafe = valid
	unsafe.DB = cwd
	if err := ValidateRuntimeDirectories(unsafe, cwd); err == nil {
		t.Fatal("database ancestor of data accepted")
	}
}

func TestValidateRuntimeDirectoriesAllowsSystemBackupFallback(t *testing.T) {
	cwd := filepath.Join(string(os.PathSeparator), "work", "project")
	directories := Directories{
		Config: filepath.Join(string(os.PathSeparator), "etc", "apimgr", "anime"),
		Data:   filepath.Join(string(os.PathSeparator), "var", "lib", "apimgr", "anime"),
		Cache:  filepath.Join(string(os.PathSeparator), "var", "cache", "apimgr", "anime"),
		Logs:   filepath.Join(string(os.PathSeparator), "var", "log", "apimgr", "anime"),
		Backup: filepath.Join(string(os.PathSeparator), "var", "lib", "apimgr", "anime", "backup"),
		DB:     filepath.Join(string(os.PathSeparator), "var", "lib", "apimgr", "anime", "db"),
		PID:    filepath.Join(string(os.PathSeparator), "var", "run", "apimgr", "anime", "anime.pid"),
	}
	if err := ValidateRuntimeDirectories(directories, cwd); err != nil {
		t.Fatalf("system backup fallback rejected: %v", err)
	}
}
