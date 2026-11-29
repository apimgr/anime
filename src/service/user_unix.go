//go:build !windows

package service

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
)

func installUserService() error {
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	switch runtime.GOOS {
	case "linux":
		base := os.Getenv("XDG_CONFIG_HOME")
		if base == "" {
			base = filepath.Join(os.Getenv("HOME"), ".config")
		}
		dir := filepath.Join(base, "systemd", "user")
		if err := os.MkdirAll(dir, 0700); err != nil {
			return err
		}
		unit := fmt.Sprintf("[Unit]\nDescription=Anime Quotes API\nAfter=network-online.target\n\n[Service]\nType=simple\nExecStart=%s\nRestart=on-failure\nRestartSec=5\n\n[Install]\nWantedBy=default.target\n", executable)
		if err := os.WriteFile(filepath.Join(dir, appName+".service"), []byte(unit), 0600); err != nil {
			return err
		}
		if err := exec.Command("systemctl", "--user", "daemon-reload").Run(); err != nil {
			return err
		}
		return exec.Command("systemctl", "--user", "enable", "--now", appName).Run()
	case "darwin":
		dir := filepath.Join(os.Getenv("HOME"), "Library", "LaunchAgents")
		if err := os.MkdirAll(dir, 0700); err != nil {
			return err
		}
		path := filepath.Join(dir, "io.github.apimgr.anime.plist")
		plist := fmt.Sprintf("<?xml version=\"1.0\" encoding=\"UTF-8\"?><plist version=\"1.0\"><dict><key>Label</key><string>io.github.apimgr.anime</string><key>ProgramArguments</key><array><string>%s</string></array><key>RunAtLoad</key><true/><key>KeepAlive</key><true/></dict></plist>", executable)
		if err := os.WriteFile(path, []byte(plist), 0600); err != nil {
			return err
		}
		return exec.Command("launchctl", "bootstrap", "gui/"+fmt.Sprint(os.Getuid()), path).Run()
	default:
		return fmt.Errorf("user service installation is unsupported on %s", runtime.GOOS)
	}
}

func disableUserService() error {
	switch runtime.GOOS {
	case "linux":
		return exec.Command("systemctl", "--user", "disable", "--now", appName).Run()
	case "darwin":
		return exec.Command("launchctl", "bootout", "gui/"+fmt.Sprint(os.Getuid()), filepath.Join(os.Getenv("HOME"), "Library", "LaunchAgents", "io.github.apimgr.anime.plist")).Run()
	default:
		return fmt.Errorf("user service management is unsupported on %s", runtime.GOOS)
	}
}

func statusUserService() error {
	switch runtime.GOOS {
	case "linux":
		return exec.Command("systemctl", "--user", "status", appName).Run()
	case "darwin":
		return exec.Command("launchctl", "list", "io.github.apimgr.anime").Run()
	default:
		return fmt.Errorf("user service status is unsupported on %s", runtime.GOOS)
	}
}

func startUserService() error {
	switch runtime.GOOS {
	case "linux":
		return exec.Command("systemctl", "--user", "start", appName).Run()
	case "darwin":
		return exec.Command("launchctl", "kickstart", "gui/"+fmt.Sprint(os.Getuid())+"/io.github.apimgr.anime").Run()
	default:
		return fmt.Errorf("user service control is unsupported on %s", runtime.GOOS)
	}
}
func stopUserService() error {
	switch runtime.GOOS {
	case "linux":
		return exec.Command("systemctl", "--user", "stop", appName).Run()
	case "darwin":
		return exec.Command("launchctl", "kill", "SIGTERM", "gui/"+fmt.Sprint(os.Getuid())+"/io.github.apimgr.anime").Run()
	default:
		return fmt.Errorf("user service control is unsupported on %s", runtime.GOOS)
	}
}
func restartUserService() error {
	switch runtime.GOOS {
	case "linux":
		return exec.Command("systemctl", "--user", "restart", appName).Run()
	case "darwin":
		if err := stopUserService(); err != nil {
			return err
		}
		return startUserService()
	default:
		return fmt.Errorf("user service control is unsupported on %s", runtime.GOOS)
	}
}
func uninstallUserService() error {
	if err := disableUserService(); err != nil {
		return err
	}
	switch runtime.GOOS {
	case "linux":
		base := os.Getenv("XDG_CONFIG_HOME")
		if base == "" {
			base = filepath.Join(os.Getenv("HOME"), ".config")
		}
		path := filepath.Join(base, "systemd", "user", appName+".service")
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return err
		}
		return exec.Command("systemctl", "--user", "daemon-reload").Run()
	case "darwin":
		path := filepath.Join(os.Getenv("HOME"), "Library", "LaunchAgents", "io.github.apimgr.anime.plist")
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	default:
		return fmt.Errorf("user service uninstall is unsupported on %s", runtime.GOOS)
	}
}
