//go:build !windows

package daemonize

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
)

const childMarker = "_DAEMON_CHILD"

// Start returns child=true in the re-executed process. The parent receives
// child=false and the detached child's PID, then exits successfully.
func Start(args []string) (child bool, childPID int, err error) {
	if os.Getenv(childMarker) == "1" {
		return true, os.Getpid(), nil
	}
	executable, err := os.Executable()
	if err != nil {
		return false, 0, fmt.Errorf("find executable for daemon: %w", err)
	}
	command := exec.Command(executable, filterDaemonFlag(args)...)
	command.Env = daemonEnvironment(os.Environ())
	command.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := command.Start(); err != nil {
		return false, 0, fmt.Errorf("start daemon process: %w", err)
	}
	if err := command.Process.Release(); err != nil {
		return false, 0, fmt.Errorf("release daemon process: %w", err)
	}
	return false, command.Process.Pid, nil
}

func filterDaemonFlag(args []string) []string {
	filtered := make([]string, 0, len(args))
	for _, arg := range args {
		if arg == "--daemon" || arg == "-d" || arg == "--daemon=true" {
			continue
		}
		filtered = append(filtered, arg)
	}
	return filtered
}

func daemonEnvironment(environment []string) []string {
	result := make([]string, 0, len(environment)+1)
	for _, value := range environment {
		if strings.HasPrefix(value, childMarker+"=") {
			continue
		}
		result = append(result, value)
	}
	return append(result, childMarker+"=1")
}
