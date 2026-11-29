package instance

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// CheckPIDFile reports whether pidPath refers to a running process with the
// expected executable. Corrupt, stale, or reused PID files are removed.
func CheckPIDFile(pidPath, expectedExecutable string) (bool, int, error) {
	data, err := os.ReadFile(pidPath)
	if errors.Is(err, os.ErrNotExist) {
		return false, 0, nil
	}
	if err != nil {
		return false, 0, fmt.Errorf("read PID file: %w", err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || pid <= 0 {
		if removeErr := removePIDFileIfUnchanged(pidPath, data); removeErr != nil {
			return false, 0, fmt.Errorf("remove invalid PID file: %w", removeErr)
		}
		return false, 0, nil
	}
	if !isProcessRunning(pid) || !isOurProcess(pid, expectedExecutable) {
		if removeErr := removePIDFileIfUnchanged(pidPath, data); removeErr != nil {
			return false, 0, fmt.Errorf("remove stale PID file: %w", removeErr)
		}
		return false, 0, nil
	}
	return true, pid, nil
}

// WritePIDFile creates a PID file without replacing an existing file.
func WritePIDFile(path string, pid int) error {
	if pid <= 0 {
		return fmt.Errorf("PID must be positive")
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
	if err != nil {
		return fmt.Errorf("create PID file: %w", err)
	}
	_, writeErr := file.WriteString(strconv.Itoa(pid))
	closeErr := file.Close()
	if writeErr != nil || closeErr != nil {
		_ = os.Remove(path)
		return errors.Join(writeErr, closeErr)
	}
	return nil
}

// RemovePIDFile removes path only when it still contains pid.
func RemovePIDFile(path string, pid int) error {
	if pid <= 0 {
		return fmt.Errorf("PID must be positive")
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read PID file before removal: %w", err)
	}
	if strings.TrimSpace(string(data)) != strconv.Itoa(pid) {
		return nil
	}
	return removePIDFileIfUnchanged(path, data)
}

func removePIDFileIfUnchanged(path string, expected []byte) error {
	current, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if string(current) != string(expected) {
		return nil
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func expectedExecutableName(path string) string {
	return filepath.Base(strings.TrimSpace(path))
}
