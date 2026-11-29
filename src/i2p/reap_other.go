//go:build !linux

package i2p

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
)

func reapStaleI2PD(pidPath, configPath string) error {
	contents, err := os.ReadFile(pidPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read i2pd pid file: %w", err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(contents)))
	if err != nil || pid < 1 {
		return removeI2PPID(pidPath)
	}
	commandLine, alive, err := platformCommandLine(pid)
	if err != nil {
		return fmt.Errorf("verify prior i2pd process ownership: %w", err)
	}
	if !alive {
		return removeI2PPID(pidPath)
	}
	if !ownedI2PDCommand(commandLine, configPath) {
		return fmt.Errorf("i2pd pid file %s points to a process not owned by this instance", pidPath)
	}
	if err := terminateI2PD(pid); err != nil {
		_, alive, checkErr := platformCommandLine(pid)
		if checkErr != nil {
			return fmt.Errorf("stop prior app-owned i2pd process %d: %w (recheck failed: %v)", pid, err, checkErr)
		}
		if !alive {
			return removeI2PPID(pidPath)
		}
		return fmt.Errorf("stop prior app-owned i2pd process %d: %w", pid, err)
	}
	stopped, err := waitForI2PStop(pid, configPath, 10*time.Second)
	if err != nil {
		return fmt.Errorf("wait for prior app-owned i2pd process %d: %w", pid, err)
	}
	if stopped {
		return removeI2PPID(pidPath)
	}
	if err := forceStopI2PD(pid); err != nil {
		_, alive, checkErr := platformCommandLine(pid)
		if checkErr != nil || alive {
			return fmt.Errorf("force stop prior app-owned i2pd process %d: %w", pid, err)
		}
		return removeI2PPID(pidPath)
	}
	stopped, err = waitForI2PStop(pid, configPath, 5*time.Second)
	if err != nil {
		return fmt.Errorf("verify forced stop of prior i2pd process %d: %w", pid, err)
	}
	if !stopped {
		return fmt.Errorf("prior app-owned i2pd process %d did not exit after force stop", pid)
	}
	return removeI2PPID(pidPath)
}

func waitForI2PStop(pid int, configPath string, timeout time.Duration) (bool, error) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		commandLine, alive, err := platformCommandLine(pid)
		if err != nil {
			return false, err
		}
		if !alive || !ownedI2PDCommand(commandLine, configPath) {
			return true, nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	commandLine, alive, err := platformCommandLine(pid)
	if err != nil {
		return false, err
	}
	return !alive || !ownedI2PDCommand(commandLine, configPath), nil
}

func removeI2PPID(path string) error {
	err := os.Remove(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func platformCommandLine(pid int) (string, bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if runtime.GOOS == "windows" {
		command := fmt.Sprintf("$p=Get-CimInstance Win32_Process -Filter 'ProcessId=%d'; if ($null -ne $p) { $p.CommandLine }", pid)
		output, err := exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-Command", command).Output()
		if err != nil {
			return "", false, err
		}
		line := strings.TrimSpace(string(output))
		return line, line != "", nil
	}
	output, err := exec.CommandContext(ctx, "ps", "-ww", "-p", strconv.Itoa(pid), "-o", "command=").Output()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 && len(strings.TrimSpace(string(output))) == 0 {
			return "", false, nil
		}
		return "", false, err
	}
	line := strings.TrimSpace(string(output))
	return line, line != "", nil
}

func ownedI2PDCommand(commandLine, configPath string) bool {
	command := firstCommandArgument(commandLine)
	if command == "" {
		return false
	}
	name := strings.ToLower(filepath.Base(strings.Trim(command, `"`)))
	if name != "i2pd" && name != "i2pd.exe" {
		return false
	}
	path, err := filepath.Abs(configPath)
	if err != nil {
		return false
	}
	path = filepath.Clean(path)
	quoted := `"` + regexp.QuoteMeta(path) + `"`
	unquoted := regexp.QuoteMeta(path)
	pattern := `(^|[[:space:]])--conf([[:space:]]+|=)(` + quoted + `|` + unquoted + `)([[:space:]]|$)`
	if runtime.GOOS == "windows" {
		pattern = `(?i)` + pattern
	}
	matched, err := regexp.MatchString(pattern, commandLine)
	return err == nil && matched
}

func firstCommandArgument(commandLine string) string {
	line := strings.TrimSpace(commandLine)
	if line == "" {
		return ""
	}
	if line[0] != '"' {
		if i := strings.IndexAny(line, " \t"); i >= 0 {
			return line[:i]
		}
		return line
	}
	line = line[1:]
	if i := strings.IndexByte(line, '"'); i >= 0 {
		return line[:i]
	}
	return ""
}

func terminateI2PD(pid int) error {
	if runtime.GOOS == "windows" {
		return exec.Command("taskkill.exe", "/PID", strconv.Itoa(pid)).Run()
	}
	return exec.Command("kill", "-TERM", strconv.Itoa(pid)).Run()
}

func forceStopI2PD(pid int) error {
	if runtime.GOOS == "windows" {
		return exec.Command("taskkill.exe", "/PID", strconv.Itoa(pid), "/F").Run()
	}
	return exec.Command("kill", "-KILL", strconv.Itoa(pid)).Run()
}
