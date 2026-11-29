//go:build linux

package i2p

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func reapStaleI2PD(pidPath, configPath string) error {
	b, err := os.ReadFile(pidPath)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read i2pd pid file: %w", err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil || pid < 1 {
		return removeI2PPID(pidPath)
	}
	owned, err := ownedI2PDProcess(pid, configPath)
	if err != nil {
		return fmt.Errorf("verify prior i2pd process ownership: %w", err)
	}
	if !owned {
		if state, stateErr := linuxProcessState(pid); errors.Is(stateErr, os.ErrNotExist) || (stateErr == nil && state == 'Z') {
			return removeI2PPID(pidPath)
		} else if stateErr != nil {
			return fmt.Errorf("verify prior i2pd process state: %w", stateErr)
		}
		return fmt.Errorf("i2pd pid file %s points to a process not owned by this instance", pidPath)
	}
	process, err := os.FindProcess(pid)
	if err != nil {
		return err
	}
	if err = process.Signal(syscall.SIGTERM); err != nil && !os.IsNotExist(err) {
		return err
	}
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		owned, err = ownedI2PDProcess(pid, configPath)
		if err != nil {
			return fmt.Errorf("verify prior i2pd process shutdown: %w", err)
		}
		if !owned {
			return removeI2PPID(pidPath)
		}
		time.Sleep(100 * time.Millisecond)
	}
	if err = process.Kill(); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("kill prior app-owned i2pd process %d: %w", pid, err)
	}
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		owned, err = ownedI2PDProcess(pid, configPath)
		if err != nil {
			return fmt.Errorf("verify killed i2pd process %d: %w", pid, err)
		}
		if !owned {
			return removeI2PPID(pidPath)
		}
		time.Sleep(100 * time.Millisecond)
	}
	return fmt.Errorf("prior app-owned i2pd process %d did not exit after SIGKILL", pid)
}

func ownedI2PDProcess(pid int, configPath string) (bool, error) {
	state, err := linuxProcessState(pid)
	if errors.Is(err, os.ErrNotExist) || (err == nil && state == 'Z') {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	cmdline, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "cmdline"))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	args := strings.Split(string(cmdline), "\x00")
	for i, arg := range args {
		if arg == "--conf" && i+1 < len(args) && filepath.Clean(args[i+1]) == filepath.Clean(configPath) {
			return true, nil
		}
	}
	return false, nil
}

func linuxProcessState(pid int) (byte, error) {
	contents, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat"))
	if err != nil {
		return 0, err
	}
	closeParen := strings.LastIndexByte(string(contents), ')')
	if closeParen < 0 {
		return 0, fmt.Errorf("malformed process stat for PID %d", pid)
	}
	fields := strings.Fields(string(contents)[closeParen+1:])
	if len(fields) == 0 || len(fields[0]) != 1 {
		return 0, fmt.Errorf("malformed process state for PID %d", pid)
	}
	return fields[0][0], nil
}

func removeI2PPID(path string) error {
	err := os.Remove(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}
