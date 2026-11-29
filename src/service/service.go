package service

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/apimgr/anime/src/privilege"
)

const (
	appName = "anime"
	orgName = "apimgr"
)

// ServiceType represents the type of service manager
type ServiceType int

const (
	ServiceUnknown ServiceType = iota
	ServiceSystemd
	ServiceOpenRC
	ServiceSysV
	ServiceRunit
	ServiceS6
	ServiceLaunchd
	ServiceWindows
	ServiceBSDRC
)

// DetectServiceManager detects the system's service manager
func DetectServiceManager() ServiceType {
	switch runtime.GOOS {
	case "linux":
		if _, err := os.Stat("/run/systemd/system"); err == nil {
			return ServiceSystemd
		}
		if _, err := os.Stat("/sbin/openrc-run"); err == nil {
			if _, runningErr := os.Stat("/run/openrc"); runningErr == nil {
				return ServiceOpenRC
			}
		}
		if _, err := os.Stat("/etc/runit"); err == nil {
			return ServiceRunit
		}
		if _, err := exec.LookPath("sv"); err == nil {
			return ServiceRunit
		}
		if _, err := exec.LookPath("s6-svc"); err == nil {
			if _, scanErr := os.Stat(findS6ScanDirectory()); scanErr == nil {
				return ServiceS6
			}
		}
		if _, err := os.Stat("/etc/init.d"); err == nil {
			if _, updateErr := exec.LookPath("update-rc.d"); updateErr == nil {
				return ServiceSysV
			}
			if _, chkErr := exec.LookPath("chkconfig"); chkErr == nil {
				return ServiceSysV
			}
		}
		return ServiceUnknown

	case "darwin":
		return ServiceLaunchd

	case "windows":
		return ServiceWindows

	case "freebsd", "openbsd", "netbsd":
		return ServiceBSDRC

	default:
		return ServiceUnknown
	}
}

// Install installs the service for the detected service manager
func Install() error {
	if err := prepareSystemServiceAccount(); err != nil {
		return fmt.Errorf("prepare service account and runtime paths: %w", err)
	}
	if runtime.GOOS == "windows" && !isElevatedInstall() {
		if privilege.CanEscalate() {
			return privilege.Elevate(os.Args[1:])
		}
		return fmt.Errorf("windows service installation requires administrator access")
	}
	if !isElevatedInstall() {
		return installUserService()
	}
	serviceType := DetectServiceManager()

	switch serviceType {
	case ServiceSystemd:
		return installSystemd()
	case ServiceOpenRC:
		return installOpenRC()
	case ServiceSysV:
		return installSysV()
	case ServiceRunit:
		return installRunit()
	case ServiceS6:
		return installS6()
	case ServiceLaunchd:
		return installLaunchd()
	case ServiceWindows:
		return installWindows()
	case ServiceBSDRC:
		return installBSDRC()
	default:
		return fmt.Errorf("unsupported service manager")
	}
}

// Disable stops the service and removes only its auto-start registration.
func Disable() error {
	if !isElevatedInstall() {
		return disableUserService()
	}
	if err := Stop(); err != nil {
		return err
	}
	switch DetectServiceManager() {
	case ServiceSystemd:
		return exec.Command("systemctl", "disable", appName).Run()
	case ServiceOpenRC:
		return exec.Command("rc-update", "del", appName, "default").Run()
	case ServiceSysV:
		if _, err := exec.LookPath("update-rc.d"); err == nil {
			return exec.Command("update-rc.d", "-f", appName, "remove").Run()
		}
		return exec.Command("chkconfig", "--del", appName).Run()
	case ServiceRunit:
		if err := os.Remove("/var/service/" + appName); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	case ServiceS6:
		scandir := findS6ScanDirectory()
		link := filepath.Join(scandir, appName)
		if err := exec.Command("s6-svc", "-d", link).Run(); err != nil {
			return err
		}
		if err := os.Remove(link); err != nil && !os.IsNotExist(err) {
			return err
		}
		return exec.Command("s6-svscanctl", "-a", scandir).Run()
	case ServiceLaunchd:
		return exec.Command("launchctl", "bootout", "system", "/Library/LaunchDaemons/io.github.apimgr.anime.plist").Run()
	case ServiceWindows:
		return exec.Command("sc.exe", "config", appName, "start=", "disabled").Run()
	case ServiceBSDRC:
		return exec.Command("sysrc", appName+"_enable=NO").Run()
	default:
		return fmt.Errorf("unsupported service manager")
	}
}

// Status reports the active service manager's status.
func Status() error {
	if !isElevatedInstall() {
		return statusUserService()
	}
	switch DetectServiceManager() {
	case ServiceSystemd:
		return exec.Command("systemctl", "status", appName).Run()
	case ServiceOpenRC:
		return exec.Command("rc-service", appName, "status").Run()
	case ServiceSysV:
		return exec.Command("service", appName, "status").Run()
	case ServiceRunit:
		return exec.Command("sv", "status", appName).Run()
	case ServiceS6:
		return exec.Command("s6-svstat", filepath.Join(findS6ScanDirectory(), appName)).Run()
	case ServiceLaunchd:
		return exec.Command("launchctl", "list", "io.github.apimgr.anime").Run()
	case ServiceWindows:
		return exec.Command("sc.exe", "query", appName).Run()
	case ServiceBSDRC:
		return exec.Command("service", appName, "status").Run()
	default:
		return fmt.Errorf("unsupported service manager")
	}
}

// IsRunning reports whether the detected service manager currently has the
// application process active, without writing status output to the terminal.
func IsRunning() (bool, error) {
	commands := map[ServiceType][]string{
		ServiceSystemd: {"systemctl", "is-active", "--quiet", appName},
		ServiceOpenRC:  {"rc-service", appName, "status"},
		ServiceSysV:    {"service", appName, "status"},
		ServiceRunit:   {"sv", "status", appName},
		ServiceS6:      {"s6-svstat", filepath.Join(findS6ScanDirectory(), appName)},
		ServiceLaunchd: {"launchctl", "list", "io.github.apimgr.anime"},
		ServiceWindows: {"sc.exe", "query", appName},
		ServiceBSDRC:   {"service", appName, "status"},
	}
	if !isElevatedInstall() {
		if runtime.GOOS == "linux" {
			commands[ServiceSystemd] = []string{"systemctl", "--user", "is-active", "--quiet", appName}
		}
		if runtime.GOOS == "darwin" {
			commands[ServiceLaunchd] = []string{"launchctl", "list", "gui/" + fmt.Sprint(os.Getuid()) + "/io.github.apimgr.anime"}
		}
	}
	serviceType := DetectServiceManager()
	if serviceType == ServiceUnknown {
		return false, nil
	}
	command, ok := commands[serviceType]
	if !ok {
		return false, fmt.Errorf("unsupported service manager")
	}
	output, err := exec.Command(command[0], command[1:]...).CombinedOutput()
	if err != nil {
		return false, nil
	}
	if serviceType == ServiceS6 {
		return strings.Contains(string(output), "up"), nil
	}
	if serviceType == ServiceLaunchd {
		return len(strings.Fields(string(output))) > 0, nil
	}
	if serviceType == ServiceWindows {
		return strings.Contains(string(output), "RUNNING"), nil
	}
	return true, nil
}

// Uninstall removes the service
func Uninstall() error {
	if !isElevatedInstall() {
		return uninstallUserService()
	}
	serviceType := DetectServiceManager()

	switch serviceType {
	case ServiceSystemd:
		return uninstallSystemd()
	case ServiceOpenRC:
		return uninstallOpenRC()
	case ServiceSysV:
		return uninstallSysV()
	case ServiceRunit:
		return uninstallRunit()
	case ServiceS6:
		return uninstallS6()
	case ServiceLaunchd:
		return uninstallLaunchd()
	case ServiceWindows:
		return uninstallWindows()
	case ServiceBSDRC:
		return uninstallBSDRC()
	default:
		return fmt.Errorf("unsupported service manager")
	}
}

// GetBinaryPath returns the path where the binary should be installed
func GetBinaryPath() string {
	switch runtime.GOOS {
	case "windows":
		return fmt.Sprintf(`C:\Program Files\%s\%s\%s.exe`, orgName, appName, appName)
	default:
		return fmt.Sprintf("/usr/local/bin/%s", appName)
	}
}

// installSystemd creates systemd service file
func installSystemd() error {
	binaryPath := GetBinaryPath()

	serviceContent := fmt.Sprintf(`[Unit]
Description=Anime API Server
Documentation=https://anime.apimgr.us
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
ExecStart=%s
ExecReload=/bin/kill -HUP $MAINPID
Restart=on-failure
RestartSec=5
StandardOutput=journal
StandardError=journal
ProtectSystem=true
ProtectHome=yes
PrivateTmp=yes
ExecStartPre=+/usr/bin/install -d -m 0755 /etc/%s/%s /var/lib/%s/%s /var/cache/%s/%s /var/log/%s/%s /var/run/%s/%s
ReadWritePaths=-/etc/%s/%s
ReadWritePaths=-/var/lib/%s/%s
ReadWritePaths=-/var/cache/%s/%s
ReadWritePaths=-/var/log/%s/%s
ReadWritePaths=-/var/run/%s/%s
ReadWritePaths=-/mnt/Backups/%s/%s
ReadWritePaths=-/usr/local/bin

[Install]
WantedBy=multi-user.target
`, binaryPath, orgName, appName, orgName, appName, orgName, appName, orgName, appName, orgName, appName, orgName, appName, orgName, appName, orgName, appName, orgName, appName, orgName, appName, orgName, appName)

	servicePath := fmt.Sprintf("/etc/systemd/system/%s.service", appName)

	// Create directories
	dirs := []string{
		fmt.Sprintf("/var/lib/%s/%s", orgName, appName),
		fmt.Sprintf("/var/log/%s/%s", orgName, appName),
		fmt.Sprintf("/etc/%s/%s", orgName, appName),
	}
	for _, dir := range dirs {
		if err := os.MkdirAll(dir, 0755); err != nil {
			return fmt.Errorf("failed to create directory %s: %w", dir, err)
		}
	}

	// Write service file
	if err := os.WriteFile(servicePath, []byte(serviceContent), 0644); err != nil {
		return fmt.Errorf("failed to write service file: %w", err)
	}

	// Copy binary if not already in place
	if exePath, err := os.Executable(); err == nil && exePath != binaryPath {
		if err := copyBinary(exePath, binaryPath); err != nil {
			return fmt.Errorf("failed to copy binary: %w", err)
		}
	}

	// Reload systemd
	if err := exec.Command("systemctl", "daemon-reload").Run(); err != nil {
		return fmt.Errorf("failed to reload systemd: %w", err)
	}

	// Enable service
	if err := exec.Command("systemctl", "enable", appName).Run(); err != nil {
		return fmt.Errorf("failed to enable service: %w", err)
	}

	fmt.Printf("✅ Service installed at: %s\n", servicePath)
	fmt.Printf("✅ Binary installed at: %s\n", binaryPath)
	fmt.Println()
	fmt.Println("To start the service:")
	fmt.Printf("  sudo systemctl start %s\n", appName)
	fmt.Println()
	fmt.Println("To check status:")
	fmt.Printf("  sudo systemctl status %s\n", appName)
	if err := exec.Command("systemctl", "start", appName).Run(); err != nil {
		return fmt.Errorf("start service: %w", err)
	}
	return nil
}

// uninstallSystemd removes systemd service
func uninstallSystemd() error {
	servicePath := fmt.Sprintf("/etc/systemd/system/%s.service", appName)

	// Stop service if running
	if err := exec.Command("systemctl", "stop", appName).Run(); err != nil {
		return fmt.Errorf("stop service: %w", err)
	}

	// Disable service
	if err := exec.Command("systemctl", "disable", appName).Run(); err != nil {
		return fmt.Errorf("disable service: %w", err)
	}

	// Remove service file
	if err := os.Remove(servicePath); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("failed to remove service file: %w", err)
	}

	// Reload systemd
	if err := exec.Command("systemctl", "daemon-reload").Run(); err != nil {
		return fmt.Errorf("failed to reload systemd configuration: %w", err)
	}

	fmt.Printf("✅ Service uninstalled: %s\n", servicePath)
	return nil
}

// installRunit creates runit service
func installRunit() error {
	svDir := fmt.Sprintf("/etc/sv/%s", appName)
	binaryPath := GetBinaryPath()

	// Create service directory
	if err := os.MkdirAll(svDir, 0755); err != nil {
		return fmt.Errorf("failed to create service directory: %w", err)
	}

	runScript := fmt.Sprintf(`#!/bin/sh
exec %s 2>&1
`, binaryPath)

	runPath := filepath.Join(svDir, "run")
	if err := os.WriteFile(runPath, []byte(runScript), 0755); err != nil {
		return fmt.Errorf("failed to write run script: %w", err)
	}

	// Create log directory
	logDir := filepath.Join(svDir, "log")
	if err := os.MkdirAll(logDir, 0755); err != nil {
		return fmt.Errorf("failed to create log directory: %w", err)
	}

	logRunScript := `#!/bin/sh
exec svlogd -tt /var/log/apimgr/anime
`
	logRunPath := filepath.Join(logDir, "run")
	if err := os.WriteFile(logRunPath, []byte(logRunScript), 0755); err != nil {
		return fmt.Errorf("failed to write log run script: %w", err)
	}

	// Link to service directory
	linkPath := fmt.Sprintf("/var/service/%s", appName)
	if err := os.Symlink(svDir, linkPath); err != nil && !os.IsExist(err) {
		return fmt.Errorf("failed to link runit service: %w", err)
	}

	fmt.Printf("✅ Runit service installed at: %s\n", svDir)
	return exec.Command("sv", "start", appName).Run()
}

func installOpenRC() error {
	path := "/etc/init.d/" + appName
	content := `#!/sbin/openrc-run
name="anime"
description="Anime Quotes API"
command="/usr/local/bin/anime"
pidfile="/var/run/apimgr-anime.pid"
command_background=true
retry="SIGTERM/60/SIGKILL/5"
output_log="/var/log/apimgr/anime/server.log"
error_log="/var/log/apimgr/anime/error.log"

depend() {
    need net
    after firewall
    use dns logger
}

start_pre() {
    checkpath -d -m 0755 /var/run/apimgr
    checkpath -d -m 0755 /var/log/apimgr
    checkpath -d -m 0755 -o anime:anime /var/run/apimgr/anime
    checkpath -d -m 0755 -o anime:anime /var/log/apimgr/anime
}
`
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	if err := os.WriteFile(path, []byte(content), 0755); err != nil {
		return fmt.Errorf("write OpenRC service: %w", err)
	}
	if err := copyInstalledBinary(); err != nil {
		return err
	}
	if err := exec.Command("rc-update", "add", appName, "default").Run(); err != nil {
		return fmt.Errorf("enable OpenRC service: %w", err)
	}
	return exec.Command("rc-service", appName, "start").Run()
}

func uninstallOpenRC() error {
	if err := exec.Command("rc-service", appName, "stop").Run(); err != nil {
		return fmt.Errorf("stop OpenRC service: %w", err)
	}
	if err := exec.Command("rc-update", "del", appName, "default").Run(); err != nil {
		return fmt.Errorf("disable OpenRC service: %w", err)
	}
	if err := os.Remove("/etc/init.d/" + appName); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

func installSysV() error {
	path := "/etc/init.d/" + appName
	content := `#!/bin/sh
### BEGIN INIT INFO
# Provides: anime
# Required-Start: $network $remote_fs $syslog
# Required-Stop: $network $remote_fs $syslog
# Default-Start: 2 3 4 5
# Default-Stop: 0 1 6
# Short-Description: Anime Quotes API
### END INIT INFO
NAME=anime
DAEMON=/usr/local/bin/anime
DAEMON_USER=anime
PIDFILE=/var/run/apimgr-anime.pid
LOGFILE=/var/log/apimgr/anime/server.log
case "$1" in
 start)
  mkdir -p /var/run/apimgr /var/log/apimgr/anime
  chown -R "$DAEMON_USER:$DAEMON_USER" /var/run/apimgr /var/log/apimgr/anime
  start-stop-daemon --start --quiet --background --make-pidfile --pidfile "$PIDFILE" --exec "$DAEMON" --no-close >>"$LOGFILE" 2>&1
  ;;
 stop)
  start-stop-daemon --stop --quiet --pidfile "$PIDFILE" --retry 30
  rm -f "$PIDFILE"
  ;;
 restart) "$0" stop; sleep 1; "$0" start ;;
 status) start-stop-daemon --status --pidfile "$PIDFILE" ;;
 *) echo "Usage: $0 {start|stop|restart|status}" >&2; exit 2 ;;
esac
exit 0
`
	if err := os.WriteFile(path, []byte(content), 0755); err != nil {
		return fmt.Errorf("write SysV service: %w", err)
	}
	if err := copyInstalledBinary(); err != nil {
		return err
	}
	if _, err := exec.LookPath("update-rc.d"); err == nil {
		if err := exec.Command("update-rc.d", appName, "defaults").Run(); err != nil {
			return err
		}
	} else if err := exec.Command("chkconfig", "--add", appName).Run(); err != nil {
		return err
	}
	return exec.Command("service", appName, "start").Run()
}

func uninstallSysV() error {
	if err := exec.Command("service", appName, "stop").Run(); err != nil {
		return fmt.Errorf("stop SysV service: %w", err)
	}
	if _, err := exec.LookPath("update-rc.d"); err == nil {
		if err := exec.Command("update-rc.d", "-f", appName, "remove").Run(); err != nil {
			return fmt.Errorf("disable SysV service: %w", err)
		}
	} else if err := exec.Command("chkconfig", "--del", appName).Run(); err != nil {
		return fmt.Errorf("disable SysV service: %w", err)
	}
	if err := os.Remove("/etc/init.d/" + appName); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

func installS6() error {
	svDir := "/etc/s6/sv/" + appName
	if err := os.MkdirAll(filepath.Join(svDir, "log"), 0755); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(svDir, "run"), []byte("#!/bin/sh\nexec /usr/local/bin/anime 2>&1\n"), 0755); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(svDir, "log", "run"), []byte("#!/bin/sh\nexec s6-log n10 s1000000 /var/log/apimgr/anime\n"), 0755); err != nil {
		return err
	}
	if err := copyInstalledBinary(); err != nil {
		return err
	}
	scandir := findS6ScanDirectory()
	link := filepath.Join(scandir, appName)
	if err := os.Symlink(svDir, link); err != nil && !os.IsExist(err) {
		return fmt.Errorf("enable s6 service: %w", err)
	}
	if err := exec.Command("s6-svscanctl", "-a", scandir).Run(); err != nil {
		return fmt.Errorf("rescan s6 services: %w", err)
	}
	return nil
}

func uninstallS6() error {
	scandir := findS6ScanDirectory()
	link := filepath.Join(scandir, appName)
	if err := exec.Command("s6-svc", "-d", link).Run(); err != nil {
		return fmt.Errorf("stop s6 service: %w", err)
	}
	if err := os.Remove(link); err != nil && !os.IsNotExist(err) {
		return err
	}
	if err := exec.Command("s6-svscanctl", "-a", scandir).Run(); err != nil {
		return fmt.Errorf("rescan s6 services: %w", err)
	}
	return os.RemoveAll("/etc/s6/sv/" + appName)
}

func copyInstalledBinary() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if filepath.Clean(exe) == filepath.Clean(GetBinaryPath()) {
		return nil
	}
	return copyBinary(exe, GetBinaryPath())
}

// uninstallRunit removes runit service
func uninstallRunit() error {
	svDir := fmt.Sprintf("/etc/sv/%s", appName)
	linkPath := fmt.Sprintf("/var/service/%s", appName)

	// Stop service
	if err := exec.Command("sv", "stop", appName).Run(); err != nil {
		return fmt.Errorf("stop runit service: %w", err)
	}

	// Remove link
	if err := os.Remove(linkPath); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("failed to remove runit service link: %w", err)
	}

	// Remove service directory
	if err := os.RemoveAll(svDir); err != nil {
		return fmt.Errorf("failed to remove runit service directory: %w", err)
	}

	fmt.Printf("✅ Runit service uninstalled\n")
	return nil
}

// installLaunchd creates macOS launchd plist
func installLaunchd() error {
	binaryPath := GetBinaryPath()
	plistPath := "/Library/LaunchDaemons/io.github.apimgr.anime.plist"

	plistContent := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
    <key>Label</key>
    <string>io.github.apimgr.anime</string>
    <key>ProgramArguments</key>
    <array>
        <string>%s</string>
    </array>
    <key>RunAtLoad</key>
    <true/>
    <key>KeepAlive</key>
    <true/>
    <key>StandardErrorPath</key>
    <string>/Library/Logs/%s/%s/error.log</string>
    <key>StandardOutPath</key>
    <string>/Library/Logs/%s/%s/output.log</string>
</dict>
</plist>
`, binaryPath, orgName, appName, orgName, appName)

	// Create directories
	dirs := []string{
		fmt.Sprintf("/Library/Application Support/%s/%s", orgName, appName),
		fmt.Sprintf("/Library/Logs/%s/%s", orgName, appName),
	}
	for _, dir := range dirs {
		if err := os.MkdirAll(dir, 0755); err != nil {
			return fmt.Errorf("failed to create directory %s: %w", dir, err)
		}
	}

	// Write plist file
	if err := os.WriteFile(plistPath, []byte(plistContent), 0644); err != nil {
		return fmt.Errorf("failed to write plist file: %w", err)
	}

	// Copy binary
	if exePath, err := os.Executable(); err == nil && exePath != binaryPath {
		if err := copyBinary(exePath, binaryPath); err != nil {
			return fmt.Errorf("failed to copy binary: %w", err)
		}
	}

	fmt.Printf("✅ LaunchDaemon installed at: %s\n", plistPath)
	fmt.Println()
	fmt.Println("To load the service:")
	fmt.Printf("  sudo launchctl bootstrap system %s\n", plistPath)
	return exec.Command("launchctl", "bootstrap", "system", plistPath).Run()
}

// uninstallLaunchd removes macOS launchd plist
func uninstallLaunchd() error {
	plistPath := "/Library/LaunchDaemons/io.github.apimgr.anime.plist"

	// Unload if running
	if err := exec.Command("launchctl", "bootout", "system", plistPath).Run(); err != nil {
		return fmt.Errorf("stop launchd service: %w", err)
	}

	// Remove plist
	if err := os.Remove(plistPath); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("failed to remove plist file: %w", err)
	}

	fmt.Printf("✅ LaunchDaemon uninstalled\n")
	return nil
}

// installWindows creates Windows service
func installWindows() error {
	binaryPath := GetBinaryPath()

	// Copy binary
	binDir := filepath.Dir(binaryPath)
	if err := os.MkdirAll(binDir, 0755); err != nil {
		return fmt.Errorf("failed to create directory: %w", err)
	}

	if exePath, err := os.Executable(); err == nil && exePath != binaryPath {
		if err := copyBinary(exePath, binaryPath); err != nil {
			return fmt.Errorf("failed to copy binary: %w", err)
		}
	}

	// Create service using sc.exe
	displayName := strings.ToUpper(appName[:1]) + appName[1:] + " API"
	cmd := exec.Command("sc.exe", "create", appName,
		"binPath=", binaryPath,
		"DisplayName=", displayName,
		"start=", "auto")

	if err := cmd.Run(); err != nil {
		return fmt.Errorf("failed to create Windows service: %w", err)
	}
	if err := exec.Command("sc.exe", "config", appName, "obj=", "NT SERVICE\\"+appName).Run(); err != nil {
		return fmt.Errorf("configure Windows virtual service account: %w", err)
	}
	for _, dir := range []string{filepath.Join(os.Getenv("ProgramData"), orgName, appName), filepath.Join(os.Getenv("ProgramData"), orgName, appName, "data"), filepath.Join(os.Getenv("ProgramData"), orgName, appName, "logs")} {
		if err := os.MkdirAll(dir, 0750); err != nil {
			return fmt.Errorf("create Windows service data directory: %w", err)
		}
		if err := exec.Command("icacls.exe", dir, "/grant", "NT SERVICE\\"+appName+":(OI)(CI)F", "/T").Run(); err != nil {
			return fmt.Errorf("grant Windows service data access: %w", err)
		}
	}

	fmt.Printf("✅ Windows service '%s' installed\n", appName)
	fmt.Println()
	fmt.Println("To start the service:")
	fmt.Printf("  sc.exe start %s\n", appName)
	return exec.Command("sc.exe", "start", appName).Run()
}

// uninstallWindows removes Windows service
func uninstallWindows() error {
	// Stop service
	_ = exec.Command("sc.exe", "stop", appName).Run()

	// Delete service
	if err := exec.Command("sc.exe", "delete", appName).Run(); err != nil {
		return fmt.Errorf("failed to delete Windows service: %w", err)
	}

	fmt.Printf("✅ Windows service '%s' uninstalled\n", appName)
	return nil
}

// installBSDRC creates BSD rc.d script
func installBSDRC() error {
	binaryPath := GetBinaryPath()
	rcPath := fmt.Sprintf("/usr/local/etc/rc.d/%s", appName)

	rcContent := fmt.Sprintf(`#!/bin/sh

# PROVIDE: %s
# REQUIRE: NETWORKING
# KEYWORD: shutdown

. /etc/rc.subr

name="%s"
rcvar="%s_enable"
pidfile="/var/run/%s-%s.pid"
command="/usr/sbin/daemon"
command_args="-P ${pidfile} -r -f %s"
start_precmd="%s_prestart"

%s_prestart() {
    install -d -m 0755 /var/run/%s/%s /var/log/%s/%s
}

load_rc_config $name
: ${%s_enable:="NO"}

run_rc_command "$1"
`, appName, appName, appName, orgName, appName, binaryPath, appName, appName, orgName, appName, orgName, appName, appName)

	if err := os.WriteFile(rcPath, []byte(rcContent), 0755); err != nil {
		return fmt.Errorf("failed to write rc.d script: %w", err)
	}

	if err := copyInstalledBinary(); err != nil {
		return err
	}

	fmt.Printf("✅ BSD rc.d script installed at: %s\n", rcPath)
	fmt.Println()
	if err := exec.Command("sysrc", appName+"_enable=YES").Run(); err != nil {
		return fmt.Errorf("enable rc.d service: %w", err)
	}
	return exec.Command("service", appName, "start").Run()
}

// uninstallBSDRC removes BSD rc.d script
func uninstallBSDRC() error {
	rcPath := fmt.Sprintf("/usr/local/etc/rc.d/%s", appName)

	if err := exec.Command("service", appName, "stop").Run(); err != nil {
		return fmt.Errorf("stop rc.d service: %w", err)
	}
	if err := exec.Command("sysrc", appName+"_enable=NO").Run(); err != nil {
		return fmt.Errorf("disable rc.d service: %w", err)
	}

	// Remove script
	if err := os.Remove(rcPath); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("failed to remove rc.d script: %w", err)
	}

	fmt.Printf("✅ BSD rc.d script uninstalled\n")
	return nil
}

// copyBinary copies the binary to the destination
func copyBinary(src, dst string) error {
	// Create destination directory if needed
	if err := os.MkdirAll(filepath.Dir(dst), 0755); err != nil {
		return err
	}

	// Read source
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}

	// Write to destination
	if err := os.WriteFile(dst, data, 0755); err != nil {
		return err
	}

	return nil
}

// Start starts the service
func Start() error {
	if !isElevatedInstall() {
		return startUserService()
	}
	serviceType := DetectServiceManager()

	switch serviceType {
	case ServiceSystemd:
		return exec.Command("systemctl", "start", appName).Run()
	case ServiceOpenRC:
		return exec.Command("rc-service", appName, "start").Run()
	case ServiceSysV:
		return exec.Command("service", appName, "start").Run()
	case ServiceRunit:
		return exec.Command("sv", "start", appName).Run()
	case ServiceS6:
		return exec.Command("s6-svc", "-u", filepath.Join(findS6ScanDirectory(), appName)).Run()
	case ServiceLaunchd:
		plistPath := "/Library/LaunchDaemons/io.github.apimgr.anime.plist"
		return exec.Command("launchctl", "bootstrap", "system", plistPath).Run()
	case ServiceWindows:
		return exec.Command("sc.exe", "start", appName).Run()
	case ServiceBSDRC:
		return exec.Command("service", appName, "start").Run()
	default:
		return fmt.Errorf("unsupported service manager")
	}
}

// Stop stops the service
func Stop() error {
	if !isElevatedInstall() {
		return stopUserService()
	}
	serviceType := DetectServiceManager()

	switch serviceType {
	case ServiceSystemd:
		return exec.Command("systemctl", "stop", appName).Run()
	case ServiceOpenRC:
		return exec.Command("rc-service", appName, "stop").Run()
	case ServiceSysV:
		return exec.Command("service", appName, "stop").Run()
	case ServiceRunit:
		return exec.Command("sv", "stop", appName).Run()
	case ServiceS6:
		return exec.Command("s6-svc", "-d", filepath.Join(findS6ScanDirectory(), appName)).Run()
	case ServiceLaunchd:
		plistPath := "/Library/LaunchDaemons/io.github.apimgr.anime.plist"
		return exec.Command("launchctl", "bootout", "system", plistPath).Run()
	case ServiceWindows:
		return exec.Command("sc.exe", "stop", appName).Run()
	case ServiceBSDRC:
		return exec.Command("service", appName, "stop").Run()
	default:
		return fmt.Errorf("unsupported service manager")
	}
}

// Restart restarts the service
func Restart() error {
	if !isElevatedInstall() {
		return restartUserService()
	}
	serviceType := DetectServiceManager()

	switch serviceType {
	case ServiceSystemd:
		return exec.Command("systemctl", "restart", appName).Run()
	case ServiceOpenRC:
		return exec.Command("rc-service", appName, "restart").Run()
	case ServiceSysV:
		return exec.Command("service", appName, "restart").Run()
	case ServiceRunit:
		return exec.Command("sv", "restart", appName).Run()
	case ServiceS6:
		return exec.Command("s6-svc", "-r", filepath.Join(findS6ScanDirectory(), appName)).Run()
	case ServiceLaunchd:
		if err := Stop(); err != nil {
			return err
		}
		return Start()
	case ServiceWindows:
		_ = exec.Command("sc.exe", "stop", appName).Run()
		return exec.Command("sc.exe", "start", appName).Run()
	case ServiceBSDRC:
		return exec.Command("service", appName, "restart").Run()
	default:
		return fmt.Errorf("unsupported service manager")
	}
}

// Reload sends reload signal to the service
func Reload() error {
	if !isElevatedInstall() {
		return restartUserService()
	}
	serviceType := DetectServiceManager()

	switch serviceType {
	case ServiceSystemd:
		return exec.Command("systemctl", "reload", appName).Run()
	case ServiceOpenRC:
		return exec.Command("rc-service", appName, "reload").Run()
	case ServiceSysV:
		return exec.Command("service", appName, "reload").Run()
	case ServiceRunit:
		return exec.Command("sv", "hup", appName).Run()
	case ServiceS6:
		return exec.Command("s6-svc", "-h", filepath.Join(findS6ScanDirectory(), appName)).Run()
	default:
		// For others, restart is the fallback
		return Restart()
	}
}
