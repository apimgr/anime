package securitydata

import (
	"fmt"
	"os"
	"path/filepath"
	"time"
)

func atomicDataFiles(directory string, files map[string][]byte) error {
	if err := os.MkdirAll(directory, 0700); err != nil {
		return err
	}
	for name, data := range files {
		if filepath.Base(name) != name {
			return fmt.Errorf("invalid data filename %q", name)
		}
		temp, err := os.CreateTemp(directory, ".security-data-*.tmp")
		if err != nil {
			return err
		}
		if err := temp.Chmod(0600); err != nil {
			_ = temp.Close()
			_ = os.Remove(temp.Name())
			return err
		}
		if _, err := temp.Write(data); err != nil {
			_ = temp.Close()
			_ = os.Remove(temp.Name())
			return err
		}
		if err := temp.Sync(); err != nil {
			_ = temp.Close()
			_ = os.Remove(temp.Name())
			return err
		}
		if err := temp.Close(); err != nil {
			_ = os.Remove(temp.Name())
			return err
		}
		if err := os.Rename(temp.Name(), filepath.Join(directory, name)); err != nil {
			_ = os.Remove(temp.Name())
			return err
		}
	}
	return nil
}

func atomicDataDirectory(directory string, files map[string][]byte, updated time.Time) error {
	parent := filepath.Dir(directory)
	if err := os.MkdirAll(parent, 0700); err != nil {
		return err
	}
	temp, err := os.MkdirTemp(parent, ".security-data-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(temp) }()
	for name, data := range files {
		if filepath.Base(name) != name {
			return fmt.Errorf("invalid data filename %q", name)
		}
		if err := os.WriteFile(filepath.Join(temp, name), data, 0600); err != nil {
			return err
		}
	}
	if err := os.WriteFile(filepath.Join(temp, ".last_updated"), []byte(updated.UTC().Format(time.RFC3339)+"\n"), 0600); err != nil {
		return err
	}
	old := directory + ".old-" + updated.UTC().Format("20060102T150405.000000000")
	if err := os.Rename(directory, old); err != nil && !os.IsNotExist(err) {
		return err
	}
	if err := os.Rename(temp, directory); err != nil {
		if restoreErr := os.Rename(old, directory); restoreErr != nil {
			return fmt.Errorf("replace security data: %v (restore previous directory: %w)", err, restoreErr)
		}
		return err
	}
	return os.RemoveAll(old)
}
