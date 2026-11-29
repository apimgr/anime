//go:build linux

package service

import (
	"os"
	"path/filepath"
	"strings"
)

func findS6ScanDirectory() string {
	entries, err := os.ReadDir("/proc")
	if err == nil {
		for _, entry := range entries {
			if !entry.IsDir() {
				continue
			}
			contents, readErr := os.ReadFile(filepath.Join("/proc", entry.Name(), "cmdline"))
			if readErr != nil {
				continue
			}
			parts := strings.Split(string(contents), "\x00")
			if len(parts) < 2 || filepath.Base(parts[0]) != "s6-svscan" {
				continue
			}
			directory := strings.TrimSpace(parts[1])
			if directory != "" {
				return directory
			}
		}
	}
	return "/run/service"
}
