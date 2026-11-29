//go:build !windows

package main

import (
	"io"
	"os"
	"path/filepath"
)

func replaceCLIExecutable(currentPath, verifiedPath string, languages ...string) error {
	language := cliLanguageOrDefault(languages)
	info, err := os.Stat(currentPath)
	if err != nil {
		return cliError(language, "operation_failed", map[string]string{"operation": "inspect current executable", "error": err.Error()})
	}
	staged, err := os.CreateTemp(filepath.Dir(currentPath), "."+filepath.Base(currentPath)+".update-*")
	if err != nil {
		return cliError(language, "operation_failed", map[string]string{"operation": "stage update beside executable", "error": err.Error()})
	}
	stagedPath := staged.Name()
	defer func() { _ = os.Remove(stagedPath) }()
	source, err := os.Open(verifiedPath)
	if err != nil {
		_ = staged.Close()
		return cliError(language, "operation_failed", map[string]string{"operation": "open verified update", "error": err.Error()})
	}
	_, copyErr := io.Copy(staged, source)
	closeSourceErr := source.Close()
	if copyErr != nil {
		_ = staged.Close()
		return cliError(language, "operation_failed", map[string]string{"operation": "stage verified update", "error": copyErr.Error()})
	}
	if closeSourceErr != nil {
		_ = staged.Close()
		return cliError(language, "operation_failed", map[string]string{"operation": "close verified update", "error": closeSourceErr.Error()})
	}
	if err := staged.Chmod(info.Mode().Perm()); err != nil {
		_ = staged.Close()
		return cliError(language, "operation_failed", map[string]string{"operation": "set update permissions", "error": err.Error()})
	}
	if err := staged.Sync(); err != nil {
		_ = staged.Close()
		return cliError(language, "operation_failed", map[string]string{"operation": "sync staged update", "error": err.Error()})
	}
	if err := staged.Close(); err != nil {
		return cliError(language, "operation_failed", map[string]string{"operation": "close staged update", "error": err.Error()})
	}
	if err := os.Rename(stagedPath, currentPath); err != nil {
		return cliError(language, "operation_failed", map[string]string{"operation": "replace executable", "error": err.Error()})
	}
	return nil
}
