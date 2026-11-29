//go:build !windows

package service

import (
	"os"
	"path/filepath"
	"runtime"

	"github.com/apimgr/anime/src/privilege"
)

func prepareSystemServiceAccount() error {
	if os.Geteuid() != 0 {
		return nil
	}
	dataBase, backupBase := "/var/lib", "/mnt/Backups"
	if runtime.GOOS == "darwin" {
		dataBase = "/Library/Application Support"
		backupBase = "/Library/Backups"
	}
	if runtime.GOOS == "freebsd" || runtime.GOOS == "openbsd" || runtime.GOOS == "netbsd" {
		dataBase = "/var/db"
		backupBase = "/var/backups"
	}
	dataDir := filepath.Join(dataBase, orgName, appName)
	uid, gid, err := privilege.EnsureServiceAccount(dataDir)
	if err != nil {
		return err
	}
	configDir := filepath.Join("/etc", orgName, appName)
	cacheDir := filepath.Join("/var/cache", orgName, appName)
	logDir := filepath.Join("/var/log", orgName, appName)
	runDir := filepath.Join("/var/run", orgName, appName)
	if runtime.GOOS == "darwin" {
		configDir = dataDir
		cacheDir = filepath.Join("/Library/Caches", orgName, appName)
		logDir = filepath.Join("/Library/Logs", orgName, appName)
		runDir = filepath.Join("/var/run", orgName, appName)
	}
	if runtime.GOOS == "freebsd" || runtime.GOOS == "openbsd" || runtime.GOOS == "netbsd" {
		configDir = filepath.Join("/usr/local/etc", orgName, appName)
		cacheDir = filepath.Join(dataDir, "cache")
		logDir = filepath.Join("/var/log", orgName, appName)
		runDir = filepath.Join("/var/run", orgName, appName)
	}
	for _, path := range []string{configDir, dataDir, cacheDir, logDir, runDir, filepath.Join(backupBase, orgName, appName)} {
		if err := os.MkdirAll(path, 0755); err != nil {
			return err
		}
		if err := privilege.ChownTree(path, uid, gid); err != nil {
			return err
		}
	}
	return nil
}
