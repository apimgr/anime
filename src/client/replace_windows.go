//go:build windows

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
	defer os.Remove(stagedPath)
	source, err := os.Open(verifiedPath)
	if err != nil {
		staged.Close()
		return cliError(language, "operation_failed", map[string]string{"operation": "open verified update", "error": err.Error()})
	}
	_, copyErr := io.Copy(staged, source)
	closeSourceErr := source.Close()
	if copyErr != nil {
		staged.Close()
		return cliError(language, "operation_failed", map[string]string{"operation": "stage verified update", "error": copyErr.Error()})
	}
	if closeSourceErr != nil {
		staged.Close()
		return cliError(language, "operation_failed", map[string]string{"operation": "close verified update", "error": closeSourceErr.Error()})
	}
	if err := staged.Chmod(info.Mode().Perm()); err != nil {
		staged.Close()
		return cliError(language, "operation_failed", map[string]string{"operation": "set update permissions", "error": err.Error()})
	}
	if err := staged.Sync(); err != nil {
		staged.Close()
		return cliError(language, "operation_failed", map[string]string{"operation": "sync staged update", "error": err.Error()})
	}
	if err := staged.Close(); err != nil {
		return cliError(language, "operation_failed", map[string]string{"operation": "close staged update", "error": err.Error()})
	}
	backupPath := currentPath + ".update-old"
	if _, err := os.Stat(backupPath); err == nil {
		return cliError(language, "update_backup_exists", map[string]string{"path": backupPath})
	} else if !os.IsNotExist(err) {
		return cliError(language, "operation_failed", map[string]string{"operation": "inspect previous update backup", "error": err.Error()})
	}
	if err := os.Rename(currentPath, backupPath); err != nil {
		return cliError(language, "operation_failed", map[string]string{"operation": "move current executable aside", "error": err.Error()})
	}
	if err := os.Rename(stagedPath, currentPath); err != nil {
		if rollbackErr := os.Rename(backupPath, currentPath); rollbackErr != nil {
			return cliError(language, "update_install_rollback_failed", map[string]string{"error": err.Error(), "rollback_error": rollbackErr.Error()})
		}
		return cliError(language, "update_replace_failed", map[string]string{"path": currentPath, "error": err.Error()})
	}
	if err := os.Remove(backupPath); err != nil {
		return cliError(language, "operation_failed", map[string]string{"operation": "remove previous executable backup", "error": err.Error()})
	}
	return nil
}
