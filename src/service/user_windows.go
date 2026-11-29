//go:build windows

package service

import (
	"fmt"
	"os/exec"
)

func installUserService() error {
	return fmt.Errorf("installing a Windows service requires administrator access")
}

func disableUserService() error {
	return exec.Command("sc.exe", "config", appName, "start=", "disabled").Run()
}

func statusUserService() error {
	return exec.Command("sc.exe", "query", appName).Run()
}

func startUserService() error {
	return exec.Command("sc.exe", "start", appName).Run()
}

func stopUserService() error {
	return exec.Command("sc.exe", "stop", appName).Run()
}

func restartUserService() error {
	if err := stopUserService(); err != nil {
		return err
	}
	return startUserService()
}

func uninstallUserService() error {
	return exec.Command("sc.exe", "delete", appName).Run()
}
