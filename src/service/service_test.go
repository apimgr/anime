package service

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestDetectServiceManager(t *testing.T) {
	got := DetectServiceManager()

	switch runtime.GOOS {
	case "darwin":
		if got != ServiceLaunchd {
			t.Errorf("expected ServiceLaunchd on darwin, got %v", got)
		}
	case "windows":
		if got != ServiceWindows {
			t.Errorf("expected ServiceWindows on windows, got %v", got)
		}
	case "freebsd", "openbsd", "netbsd":
		if got != ServiceBSDRC {
			t.Errorf("expected ServiceBSDRC on %s, got %v", runtime.GOOS, got)
		}
	case "linux":
		if got != ServiceSystemd && got != ServiceRunit && got != ServiceUnknown {
			t.Errorf("unexpected service manager on linux: %v", got)
		}
	default:
		if got != ServiceUnknown {
			t.Errorf("expected ServiceUnknown on %s, got %v", runtime.GOOS, got)
		}
	}
}

func TestGetBinaryPath(t *testing.T) {
	got := GetBinaryPath()
	if got == "" {
		t.Fatal("expected non-empty binary path")
	}

	if runtime.GOOS == "windows" {
		if !strings.Contains(got, "anime.exe") {
			t.Errorf("expected windows path to contain anime.exe, got %q", got)
		}
	} else {
		if got != "/usr/local/bin/anime" {
			t.Errorf("expected /usr/local/bin/anime, got %q", got)
		}
	}
}

func TestCopyBinary(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src-binary")
	if err := os.WriteFile(src, []byte("binary-content"), 0644); err != nil {
		t.Fatalf("failed to write source file: %v", err)
	}
	dst := filepath.Join(dir, "nested", "dst-binary")

	if err := copyBinary(src, dst); err != nil {
		t.Fatalf("copyBinary returned error: %v", err)
	}

	data, err := os.ReadFile(dst)
	if err != nil {
		t.Fatalf("failed to read copied binary: %v", err)
	}
	if string(data) != "binary-content" {
		t.Errorf("expected copied content to match, got %q", string(data))
	}
}

func TestCopyBinaryMissingSource(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "missing-src")
	dst := filepath.Join(dir, "dst-binary")

	if err := copyBinary(src, dst); err == nil {
		t.Fatal("expected error when source file does not exist")
	}
}

func TestCopyBinaryDestDirBlocked(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src-binary")
	if err := os.WriteFile(src, []byte("x"), 0644); err != nil {
		t.Fatalf("failed to write source file: %v", err)
	}
	blocker := filepath.Join(dir, "blocker")
	if err := os.WriteFile(blocker, []byte("x"), 0644); err != nil {
		t.Fatalf("failed to write blocker file: %v", err)
	}
	dst := filepath.Join(blocker, "sub", "dst-binary")

	if err := copyBinary(src, dst); err == nil {
		t.Fatal("expected error when destination directory cannot be created")
	}
}

// TestStartStopRestartReloadUnsupportedManager only asserts the error branch:
// it is safe to run only because this container has no systemd/runit/launchd
// present, so DetectServiceManager() returns ServiceUnknown and none of
// Start/Stop/Restart/Reload issue any real exec.Command call.
func TestStartStopRestartReloadUnsupportedManager(t *testing.T) {
	if DetectServiceManager() != ServiceUnknown {
		t.Skip("service manager detected on this host; skipping to avoid invoking real service commands")
	}

	if err := Start(); err == nil {
		t.Error("expected error for unsupported service manager")
	}
	if err := Stop(); err == nil {
		t.Error("expected error for unsupported service manager")
	}
	if err := Restart(); err == nil {
		t.Error("expected error for unsupported service manager")
	}
	if err := Reload(); err == nil {
		t.Error("expected error for unsupported service manager")
	}
}

func TestInstallUninstallUnsupportedManager(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" && runtime.GOOS != "windows" &&
		runtime.GOOS != "freebsd" && runtime.GOOS != "openbsd" && runtime.GOOS != "netbsd" {
		if err := Install(); err == nil {
			t.Error("expected error for unsupported OS")
		}
		if err := Uninstall(); err == nil {
			t.Error("expected error for unsupported OS")
		}
	}
}

func TestSystemdInstallAndUninstall(t *testing.T) {
	if _, err := os.Stat("/.dockerenv"); err != nil {
		t.Skip("system service files are exercised only in an ephemeral Docker test container")
	}
	servicePath := "/etc/systemd/system/anime.service"
	binaryPath := GetBinaryPath()
	ownedDirs := []string{"/var/lib/apimgr/anime", "/var/log/apimgr/anime", "/etc/apimgr/anime"}
	for _, path := range append([]string{servicePath, binaryPath}, ownedDirs...) {
		if _, err := os.Lstat(path); err == nil {
			t.Skipf("refusing to touch pre-existing service path %s", path)
		}
	}
	unitDirectory := "/etc/systemd/system"
	_, statErr := os.Stat(unitDirectory)
	if err := os.MkdirAll(unitDirectory, 0755); err != nil {
		t.Fatalf("create temporary unit directory: %v", err)
	}
	commandLog := filepath.Join(t.TempDir(), "systemctl.log")
	commandDir := t.TempDir()
	command := filepath.Join(commandDir, "systemctl")
	if err := os.WriteFile(command, []byte("#!/bin/sh\nprintf '%s\\n' \"$*\" >> \""+commandLog+"\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	previousPath := os.Getenv("PATH")
	t.Setenv("PATH", commandDir+string(os.PathListSeparator)+previousPath)
	t.Cleanup(func() {
		_ = os.Remove(servicePath)
		_ = os.Remove(binaryPath)
		for _, directory := range ownedDirs {
			_ = os.RemoveAll(directory)
		}
		if os.IsNotExist(statErr) {
			_ = os.Remove(unitDirectory)
		}
	})
	if err := installSystemd(); err != nil {
		t.Fatalf("installSystemd(): %v", err)
	}
	unit, err := os.ReadFile(servicePath)
	if err != nil || !strings.Contains(string(unit), "ExecStart=/usr/local/bin/anime") || !strings.Contains(string(unit), "ProtectSystem=true") {
		t.Fatalf("systemd unit = %q, %v", unit, err)
	}
	if err := uninstallSystemd(); err != nil {
		t.Fatalf("uninstallSystemd(): %v", err)
	}
	if _, err := os.Stat(servicePath); !os.IsNotExist(err) {
		t.Fatalf("systemd unit remains after uninstall: %v", err)
	}
	commands, err := os.ReadFile(commandLog)
	if err != nil || !strings.Contains(string(commands), "daemon-reload") || !strings.Contains(string(commands), "enable anime") || !strings.Contains(string(commands), "start anime") || !strings.Contains(string(commands), "stop anime") || !strings.Contains(string(commands), "disable anime") {
		t.Fatalf("systemctl calls = %q, %v", commands, err)
	}
}

func TestOpenRCInstallAndUninstall(t *testing.T) {
	if _, err := os.Stat("/.dockerenv"); err != nil {
		t.Skip("system service files are exercised only in an ephemeral Docker test container")
	}
	servicePath := "/etc/init.d/anime"
	binaryPath := GetBinaryPath()
	for _, path := range []string{servicePath, binaryPath} {
		if _, err := os.Lstat(path); err == nil {
			t.Skipf("refusing to touch pre-existing service path %s", path)
		}
	}
	commandLog := installMockServiceCommands(t, "rc-update", "rc-service")
	t.Cleanup(func() {
		_ = os.Remove(servicePath)
		_ = os.Remove(binaryPath)
	})
	if err := installOpenRC(); err != nil {
		t.Fatalf("installOpenRC(): %v", err)
	}
	contents, err := os.ReadFile(servicePath)
	if err != nil || !strings.Contains(string(contents), "command=\"/usr/local/bin/anime\"") || !strings.Contains(string(contents), "retry=\"SIGTERM/60/SIGKILL/5\"") || !strings.Contains(string(contents), "start_pre()") {
		t.Fatalf("OpenRC service = %q, %v", contents, err)
	}
	if err := uninstallOpenRC(); err != nil {
		t.Fatalf("uninstallOpenRC(): %v", err)
	}
	commands, err := os.ReadFile(commandLog)
	if err != nil || !strings.Contains(string(commands), "add anime default") || !strings.Contains(string(commands), "anime start") || !strings.Contains(string(commands), "anime stop") || !strings.Contains(string(commands), "del anime default") {
		t.Fatalf("OpenRC commands = %q, %v", commands, err)
	}
}

func TestSysVInstallAndUninstall(t *testing.T) {
	if _, err := os.Stat("/.dockerenv"); err != nil {
		t.Skip("system service files are exercised only in an ephemeral Docker test container")
	}
	servicePath := "/etc/init.d/anime"
	binaryPath := GetBinaryPath()
	for _, path := range []string{servicePath, binaryPath} {
		if _, err := os.Lstat(path); err == nil {
			t.Skipf("refusing to touch pre-existing service path %s", path)
		}
	}
	commandLog := installMockServiceCommands(t, "update-rc.d", "service")
	t.Cleanup(func() {
		_ = os.Remove(servicePath)
		_ = os.Remove(binaryPath)
	})
	if err := installSysV(); err != nil {
		t.Fatalf("installSysV(): %v", err)
	}
	contents, err := os.ReadFile(servicePath)
	if err != nil || !strings.Contains(string(contents), "start-stop-daemon") || !strings.Contains(string(contents), "DAEMON_USER=anime") {
		t.Fatalf("SysV service = %q, %v", contents, err)
	}
	if err := uninstallSysV(); err != nil {
		t.Fatalf("uninstallSysV(): %v", err)
	}
	commands, err := os.ReadFile(commandLog)
	if err != nil || !strings.Contains(string(commands), "anime defaults") || !strings.Contains(string(commands), "anime start") || !strings.Contains(string(commands), "anime stop") || !strings.Contains(string(commands), "-f anime remove") {
		t.Fatalf("SysV commands = %q, %v", commands, err)
	}
}

func installMockServiceCommands(t *testing.T, names ...string) string {
	t.Helper()
	commandDir := t.TempDir()
	commandLog := filepath.Join(commandDir, "commands.log")
	for _, name := range names {
		path := filepath.Join(commandDir, name)
		if err := os.WriteFile(path, []byte("#!/bin/sh\nprintf '%s\\n' \"$0 $*\" >> \""+commandLog+"\"\n"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", commandDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return commandLog
}

func TestSystemdCommandLifecycleUsesServiceManager(t *testing.T) {
	if _, err := os.Stat("/.dockerenv"); err != nil {
		t.Skip("service-manager command paths are mocked only in an ephemeral Docker test container")
	}
	systemdDirectory := "/run/systemd/system"
	if _, err := os.Lstat(systemdDirectory); err == nil {
		t.Skip("refusing to alter service-manager detection on a systemd host")
	}
	parentDirectory := filepath.Dir(systemdDirectory)
	_, parentErr := os.Stat(parentDirectory)
	if err := os.MkdirAll(systemdDirectory, 0755); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = os.Remove(systemdDirectory)
		if os.IsNotExist(parentErr) {
			_ = os.Remove(parentDirectory)
		}
	})
	commandDirectory := t.TempDir()
	commandLog := filepath.Join(commandDirectory, "systemctl.log")
	command := filepath.Join(commandDirectory, "systemctl")
	script := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> \"" + commandLog + "\"\nif [ \"$1\" = is-active ]; then printf active; fi\n"
	if err := os.WriteFile(command, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", commandDirectory+string(os.PathListSeparator)+os.Getenv("PATH"))
	for name, action := range map[string]func() error{
		"start": Start, "stop": Stop, "restart": Restart, "reload": Reload, "status": Status, "disable": Disable,
	} {
		if err := action(); err != nil {
			t.Errorf("%s service: %v", name, err)
		}
	}
	if running, err := IsRunning(); err != nil || !running {
		t.Fatalf("IsRunning() = %v, %v", running, err)
	}
	calls, err := os.ReadFile(commandLog)
	if err != nil {
		t.Fatal(err)
	}
	for _, expected := range []string{"start anime", "stop anime", "restart anime", "reload anime", "status anime", "disable anime", "is-active --quiet anime"} {
		if !strings.Contains(string(calls), expected) {
			t.Errorf("systemctl calls %q lack %q", calls, expected)
		}
	}
}

func TestLinuxUserServiceLifecycle(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux user service files are only available on Linux")
	}
	root := t.TempDir()
	configHome := filepath.Join(root, "config")
	commandDir := filepath.Join(root, "bin")
	if err := os.MkdirAll(commandDir, 0700); err != nil {
		t.Fatal(err)
	}
	commandLog := filepath.Join(root, "systemctl.log")
	command := filepath.Join(commandDir, "systemctl")
	if err := os.WriteFile(command, []byte("#!/bin/sh\nprintf '%s\\n' \"$*\" >> \"$SYSTEMCTL_LOG\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", commandDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("HOME", root)
	t.Setenv("XDG_CONFIG_HOME", configHome)
	t.Setenv("SYSTEMCTL_LOG", commandLog)
	if err := installUserService(); err != nil {
		t.Fatal(err)
	}
	unitPath := filepath.Join(configHome, "systemd", "user", appName+".service")
	unit, err := os.ReadFile(unitPath)
	if err != nil || !strings.Contains(string(unit), "ExecStart=") || !strings.Contains(string(unit), "Restart=on-failure") {
		t.Fatalf("user service unit = %q, %v", unit, err)
	}
	for name, action := range map[string]func() error{
		"start": startUserService, "stop": stopUserService, "restart": restartUserService,
		"status": statusUserService, "disable": disableUserService,
	} {
		if err := action(); err != nil {
			t.Errorf("user service %s: %v", name, err)
		}
	}
	if err := uninstallUserService(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(unitPath); !os.IsNotExist(err) {
		t.Fatalf("user service unit remained after uninstall: %v", err)
	}
	calls, err := os.ReadFile(commandLog)
	if err != nil {
		t.Fatal(err)
	}
	for _, expected := range []string{"--user daemon-reload", "--user enable --now anime", "--user start anime", "--user stop anime", "--user restart anime", "--user status anime", "--user disable --now anime"} {
		if !strings.Contains(string(calls), expected) {
			t.Errorf("systemctl calls %q lack %q", calls, expected)
		}
	}
}

func TestRunitServiceLifecycle(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("runit service management is Linux-only")
	}
	if _, err := os.Stat("/.dockerenv"); err != nil {
		t.Skip("system service paths are modified only in an ephemeral Docker test container")
	}
	for _, path := range []string{"/run/systemd/system", "/sbin/openrc-run", "/etc/runit", "/etc/sv/anime", "/var/service/anime", GetBinaryPath()} {
		if _, err := os.Lstat(path); err == nil {
			t.Skipf("refusing to alter pre-existing service path %s", path)
		}
	}
	parents := []string{"/etc/sv", "/var/service"}
	parentExisted := make(map[string]bool, len(parents))
	for _, directory := range parents {
		_, err := os.Stat(directory)
		parentExisted[directory] = err == nil
		if err := os.MkdirAll(directory, 0755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir("/etc/runit", 0755); err != nil {
		t.Fatal(err)
	}
	commandLog := installMockServiceCommands(t, "sv")
	t.Cleanup(func() {
		_ = os.RemoveAll("/etc/sv/anime")
		_ = os.Remove("/var/service/anime")
		_ = os.Remove("/etc/runit")
		for _, directory := range parents {
			if !parentExisted[directory] {
				_ = os.Remove(directory)
			}
		}
	})
	if manager := DetectServiceManager(); manager != ServiceRunit {
		t.Fatalf("detected service manager = %v, want runit", manager)
	}
	if err := installRunit(); err != nil {
		t.Fatalf("installRunit(): %v", err)
	}
	runScript, err := os.ReadFile("/etc/sv/anime/run")
	if err != nil || !strings.Contains(string(runScript), "exec /usr/local/bin/anime 2>&1") {
		t.Fatalf("runit run script = %q, %v", runScript, err)
	}
	for name, action := range map[string]func() error{
		"start": Start, "stop": Stop, "restart": Restart, "reload": Reload, "status": Status,
	} {
		if err := action(); err != nil {
			t.Errorf("runit %s: %v", name, err)
		}
	}
	if running, err := IsRunning(); err != nil || !running {
		t.Fatalf("runit IsRunning() = %v, %v", running, err)
	}
	if err := Disable(); err != nil {
		t.Fatalf("runit Disable(): %v", err)
	}
	if _, err := os.Lstat("/var/service/anime"); !os.IsNotExist(err) {
		t.Fatalf("runit service remains enabled after Disable(): %v", err)
	}
	if err := installRunit(); err != nil {
		t.Fatalf("reinstall runit service: %v", err)
	}
	if err := Uninstall(); err != nil {
		t.Fatalf("runit Uninstall(): %v", err)
	}
	if _, err := os.Stat("/etc/sv/anime"); !os.IsNotExist(err) {
		t.Fatalf("runit service directory remains after uninstall: %v", err)
	}
	calls, err := os.ReadFile(commandLog)
	if err != nil {
		t.Fatal(err)
	}
	for _, expected := range []string{"start anime", "stop anime", "restart anime", "hup anime", "status anime"} {
		if !strings.Contains(string(calls), expected) {
			t.Errorf("runit commands %q lack %q", calls, expected)
		}
	}
}

func TestS6ServiceLifecycle(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("s6 service management is Linux-only")
	}
	if _, err := os.Stat("/.dockerenv"); err != nil {
		t.Skip("system service paths are modified only in an ephemeral Docker test container")
	}
	if findS6ScanDirectory() != "/run/service" {
		t.Skip("refusing to alter a running s6 scan directory")
	}
	for _, path := range []string{"/etc/s6/sv/anime", "/run/service/anime", GetBinaryPath()} {
		if _, err := os.Lstat(path); err == nil {
			t.Skipf("refusing to alter pre-existing service path %s", path)
		}
	}
	_, s6RootErr := os.Stat("/etc/s6")
	_, svRootErr := os.Stat("/etc/s6/sv")
	_, scanRootErr := os.Stat("/run/service")
	if err := os.MkdirAll("/etc/s6/sv", 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll("/run/service", 0755); err != nil {
		t.Fatal(err)
	}
	commandLog := installMockServiceCommands(t, "s6-svc", "s6-svscanctl", "s6-svstat")
	t.Cleanup(func() {
		_ = os.RemoveAll("/etc/s6/sv/anime")
		_ = os.Remove("/run/service/anime")
		_ = os.Remove(GetBinaryPath())
		if os.IsNotExist(svRootErr) {
			_ = os.Remove("/etc/s6/sv")
		}
		if os.IsNotExist(s6RootErr) {
			_ = os.Remove("/etc/s6")
		}
		if os.IsNotExist(scanRootErr) {
			_ = os.Remove("/run/service")
		}
	})
	if manager := DetectServiceManager(); manager != ServiceS6 {
		t.Fatalf("detected service manager = %v, want s6", manager)
	}
	if err := installS6(); err != nil {
		t.Fatalf("installS6(): %v", err)
	}
	runScript, err := os.ReadFile("/etc/s6/sv/anime/run")
	if err != nil || !strings.Contains(string(runScript), "exec /usr/local/bin/anime 2>&1") {
		t.Fatalf("s6 run script = %q, %v", runScript, err)
	}
	for name, action := range map[string]func() error{
		"start": Start, "stop": Stop, "restart": Restart, "reload": Reload, "status": Status,
	} {
		if err := action(); err != nil {
			t.Errorf("s6 %s: %v", name, err)
		}
	}
	if running, err := IsRunning(); err != nil || running {
		t.Fatalf("s6 IsRunning() = %v, %v; empty status should be down", running, err)
	}
	if err := Disable(); err != nil {
		t.Fatalf("s6 Disable(): %v", err)
	}
	if err := installS6(); err != nil {
		t.Fatalf("reinstall s6 service: %v", err)
	}
	if err := Uninstall(); err != nil {
		t.Fatalf("s6 Uninstall(): %v", err)
	}
	if _, err := os.Stat("/etc/s6/sv/anime"); !os.IsNotExist(err) {
		t.Fatalf("s6 service directory remains after uninstall: %v", err)
	}
	calls, err := os.ReadFile(commandLog)
	if err != nil {
		t.Fatal(err)
	}
	for _, expected := range []string{"-a /run/service", "-u /run/service/anime", "-d /run/service/anime", "-r /run/service/anime", "-h /run/service/anime"} {
		if !strings.Contains(string(calls), expected) {
			t.Errorf("s6 commands %q lack %q", calls, expected)
		}
	}
}

func TestLaunchdServiceLifecycleInIsolatedContainer(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("macOS service files are tested only in the isolated Linux container")
	}
	if _, err := os.Stat("/.dockerenv"); err != nil {
		t.Skip("system service paths are modified only in an ephemeral Docker test container")
	}
	plist := "/Library/LaunchDaemons/io.github.apimgr.anime.plist"
	binary := GetBinaryPath()
	for _, path := range []string{plist, binary} {
		if _, err := os.Lstat(path); err == nil {
			t.Skipf("refusing to alter pre-existing service path %s", path)
		}
	}
	parents := []string{"/Library/LaunchDaemons", "/Library/Application Support/apimgr", "/Library/Logs/apimgr", "/Library/Application Support", "/Library/Logs"}
	parentExisted := make(map[string]bool, len(parents))
	for _, directory := range parents {
		_, err := os.Stat(directory)
		parentExisted[directory] = err == nil
	}
	if err := os.MkdirAll("/Library/LaunchDaemons", 0755); err != nil {
		t.Fatal(err)
	}
	commandLog := installMockServiceCommands(t, "launchctl")
	t.Cleanup(func() {
		_ = os.Remove(plist)
		_ = os.Remove(binary)
		_ = os.RemoveAll("/Library/Application Support/apimgr/anime")
		_ = os.RemoveAll("/Library/Logs/apimgr/anime")
		for _, directory := range parents {
			if !parentExisted[directory] {
				_ = os.Remove(directory)
			}
		}
	})
	if err := installLaunchd(); err != nil {
		t.Fatalf("installLaunchd(): %v", err)
	}
	contents, err := os.ReadFile(plist)
	if err != nil || !strings.Contains(string(contents), "io.github.apimgr.anime") || !strings.Contains(string(contents), "KeepAlive") {
		t.Fatalf("launchd plist = %q, %v", contents, err)
	}
	if err := uninstallLaunchd(); err != nil {
		t.Fatalf("uninstallLaunchd(): %v", err)
	}
	calls, err := os.ReadFile(commandLog)
	if err != nil || !strings.Contains(string(calls), "bootstrap system "+plist) || !strings.Contains(string(calls), "bootout system "+plist) {
		t.Fatalf("launchctl calls = %q, %v", calls, err)
	}
}

func TestBSDRCServiceLifecycleInIsolatedContainer(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("BSD service files are tested only in the isolated Linux container")
	}
	if _, err := os.Stat("/.dockerenv"); err != nil {
		t.Skip("system service paths are modified only in an ephemeral Docker test container")
	}
	rcPath := "/usr/local/etc/rc.d/anime"
	binary := GetBinaryPath()
	for _, path := range []string{rcPath, binary} {
		if _, err := os.Lstat(path); err == nil {
			t.Skipf("refusing to alter pre-existing service path %s", path)
		}
	}
	parent := filepath.Dir(rcPath)
	_, parentErr := os.Stat(parent)
	if err := os.MkdirAll(parent, 0755); err != nil {
		t.Fatal(err)
	}
	commandLog := installMockServiceCommands(t, "sysrc", "service")
	t.Cleanup(func() {
		_ = os.Remove(rcPath)
		_ = os.Remove(binary)
		if os.IsNotExist(parentErr) {
			_ = os.Remove(parent)
			_ = os.Remove(filepath.Dir(parent))
		}
	})
	if err := installBSDRC(); err != nil {
		t.Fatalf("installBSDRC(): %v", err)
	}
	contents, err := os.ReadFile(rcPath)
	if err != nil || !strings.Contains(string(contents), "command_args=\"-P ${pidfile} -r -f /usr/local/bin/anime\"") || !strings.Contains(string(contents), "anime_prestart()") {
		t.Fatalf("BSD rc.d script = %q, %v", contents, err)
	}
	if err := uninstallBSDRC(); err != nil {
		t.Fatalf("uninstallBSDRC(): %v", err)
	}
	calls, err := os.ReadFile(commandLog)
	if err != nil || !strings.Contains(string(calls), "anime_enable=YES") || !strings.Contains(string(calls), "anime_enable=NO") || !strings.Contains(string(calls), "anime start") || !strings.Contains(string(calls), "anime stop") {
		t.Fatalf("BSD rc.d commands = %q, %v", calls, err)
	}
}

func TestWindowsServiceCommandsWithMocksInIsolatedContainer(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Windows service command generation is checked in the isolated Linux container")
	}
	if _, err := os.Stat("/.dockerenv"); err != nil {
		t.Skip("service command paths are mocked only in an ephemeral Docker test container")
	}
	binary := GetBinaryPath()
	if _, err := os.Lstat(binary); err == nil {
		t.Skipf("refusing to alter pre-existing service binary %s", binary)
	}
	commandLog := installMockServiceCommands(t, "sc.exe", "icacls.exe")
	dataRoot := t.TempDir()
	t.Setenv("ProgramData", dataRoot)
	t.Cleanup(func() { _ = os.Remove(binary) })
	if err := installWindows(); err != nil {
		t.Fatalf("installWindows(): %v", err)
	}
	if _, err := os.Stat(binary); err != nil {
		t.Fatalf("Windows service binary was not installed: %v", err)
	}
	if err := uninstallWindows(); err != nil {
		t.Fatalf("uninstallWindows(): %v", err)
	}
	calls, err := os.ReadFile(commandLog)
	if err != nil {
		t.Fatal(err)
	}
	for _, expected := range []string{"sc.exe create anime", "NT SERVICE\\anime", "sc.exe start anime", "sc.exe stop anime", "sc.exe delete anime"} {
		if !strings.Contains(string(calls), expected) {
			t.Errorf("Windows service command log %q lacks %q", calls, expected)
		}
	}
}
