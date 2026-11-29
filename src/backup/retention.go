package backup

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/apimgr/anime/src/config"
	"github.com/shirou/gopsutil/v3/disk"
)

type backupFile struct {
	path    string
	name    string
	date    time.Time
	modTime time.Time
	size    int64
	keep    bool
}

// ApplyRetention prunes application backup archives after a verified backup.
// Count limits are applied before the hard size cap, which may override them.
func ApplyRetention(directory string, retention config.BackupRetentionConfig, passwords ...string) error {
	password := ""
	if len(passwords) > 0 {
		password = passwords[0]
	}
	entries, err := os.ReadDir(directory)
	if err != nil {
		return fmt.Errorf("read backup directory: %w", err)
	}
	files := make([]backupFile, 0)
	protectedBases := make(map[string]bool)
	baseReferences := make(map[string]int)
	for _, entry := range entries {
		if entry.IsDir() || !isApplicationBackup(entry.Name()) {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			return fmt.Errorf("inspect backup %q: %w", entry.Name(), err)
		}
		if !info.Mode().IsRegular() {
			continue
		}
		files = append(files, backupFile{path: filepath.Join(directory, entry.Name()), name: entry.Name(), date: backupDate(entry.Name(), info.ModTime()), modTime: info.ModTime(), size: info.Size()})
		if isIncremental(entry.Name()) {
			if manifest, manifestErr := readManifest(filepath.Join(directory, entry.Name()), password); manifestErr == nil && filepath.Base(manifest.BaseBackup) == manifest.BaseBackup && manifest.BaseBackup != "" {
				protectedBases[manifest.BaseBackup] = true
				baseReferences[manifest.BaseBackup]++
			}
		}
	}
	sort.Slice(files, func(i, j int) bool { return files[i].date.After(files[j].date) })
	keepClass := func(match func(time.Time) bool, limit int) {
		if limit <= 0 {
			return
		}
		count := 0
		for index := range files {
			if files[index].keep || isIncremental(files[index].name) || !match(files[index].date) {
				continue
			}
			if count < limit {
				files[index].keep = true
				count++
			}
		}
	}
	keepClass(func(date time.Time) bool { return date.Month() == time.January && date.Day() == 1 }, retention.KeepYearly)
	keepClass(func(date time.Time) bool { return date.Day() == 1 }, retention.KeepMonthly)
	keepClass(func(date time.Time) bool { return date.Weekday() == time.Sunday }, retention.KeepWeekly)
	keepClass(func(time.Time) bool { return true }, retention.MaxBackups)
	for index := range files {
		if files[index].keep || isIncremental(files[index].name) || protectedBases[files[index].name] {
			continue
		}
		if err := os.Remove(files[index].path); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("remove expired backup %q: %w", files[index].name, err)
		}
	}
	capBytes, err := retentionSizeCap(retention.MaxTotalSize, directory)
	if err != nil {
		return err
	}
	if capBytes <= 0 {
		return nil
	}
	remaining := make([]backupFile, 0, len(files))
	var total int64
	for _, file := range files {
		if _, err := os.Stat(file.path); err == nil {
			remaining = append(remaining, file)
			total += file.size
		}
	}
	sort.Slice(remaining, func(i, j int) bool {
		iIncremental, jIncremental := isIncremental(remaining[i].name), isIncremental(remaining[j].name)
		if iIncremental != jIncremental {
			return iIncremental
		}
		if protectedBases[remaining[i].name] != protectedBases[remaining[j].name] {
			return !protectedBases[remaining[i].name]
		}
		return remaining[i].date.Before(remaining[j].date)
	})
	for _, file := range remaining {
		if total <= capBytes {
			break
		}
		if protectedBases[file.name] {
			continue
		}
		if err := os.Remove(file.path); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("remove backup over size cap %q: %w", file.name, err)
		}
		total -= file.size
		if isIncremental(file.name) {
			if manifest, manifestErr := readManifest(file.path, password); manifestErr == nil && baseReferences[manifest.BaseBackup] > 0 {
				baseReferences[manifest.BaseBackup]--
				if baseReferences[manifest.BaseBackup] == 0 {
					delete(baseReferences, manifest.BaseBackup)
					delete(protectedBases, manifest.BaseBackup)
				}
			}
		}
	}
	return nil
}

func isApplicationBackup(name string) bool {
	return strings.HasPrefix(name, "anime_backup_") || strings.HasPrefix(name, "anime-backup-") || (strings.HasPrefix(name, "anime-") && strings.Contains(name, ".tar.gz"))
}

func isIncremental(name string) bool {
	return strings.HasPrefix(name, "anime-") && strings.Contains(name, ".tar.gz")
}

func backupDate(name string, fallback time.Time) time.Time {
	name = strings.TrimSuffix(strings.TrimSuffix(name, ".enc"), ".tar.gz")
	for _, layout := range []string{"2006-01-02_150405", "2006-01-02", "20060102-150405", "20060102"} {
		candidate := strings.TrimPrefix(name, "anime_backup_")
		candidate = strings.TrimPrefix(candidate, "anime-backup-")
		if parsed, err := time.ParseInLocation(layout, candidate, time.UTC); err == nil {
			return parsed
		}
	}
	return fallback.UTC()
}

func retentionSizeCap(value, directory string) (int64, error) {
	value = strings.TrimSpace(strings.ToUpper(value))
	if value == "" || value == "0" || value == "OFF" || value == "DISABLED" {
		return 0, nil
	}
	if strings.HasSuffix(value, "%") {
		percentage, err := strconv.ParseFloat(strings.TrimSuffix(value, "%"), 64)
		if err != nil || percentage <= 0 || percentage > 100 {
			return 0, fmt.Errorf("invalid server.backup.retention.max_total_size %q", value)
		}
		usage, err := disk.Usage(directory)
		if err != nil {
			return 0, fmt.Errorf("get backup volume capacity: %w", err)
		}
		return int64(float64(usage.Total) * percentage / 100), nil
	}
	return ParseSize(value)
}
