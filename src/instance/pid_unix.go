//go:build !windows

package instance

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

func isProcessRunning(pid int) bool {
	process, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	err = process.Signal(syscall.Signal(0))
	return err == nil || errors.Is(err, syscall.EPERM)
}

func isOurProcess(pid int, expectedExecutable string) bool {
	expected := expectedExecutableName(expectedExecutable)
	if expected == "" {
		return false
	}
	executablePath, err := os.Readlink(fmt.Sprintf("/proc/%d/exe", pid))
	if err == nil {
		return filepath.Base(executablePath) == expected
	}
	command := exec.Command("ps", "-p", strconv.Itoa(pid), "-o", "comm=")
	output, err := command.Output()
	if err != nil {
		return false
	}
	return filepath.Base(strings.TrimSpace(string(output))) == expected
}
