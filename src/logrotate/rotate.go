package logrotate

import (
	"compress/gzip"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Policy configures rotation and retention for one application log.
type Policy struct {
	Filename string
	Rotate   string
	Keep     string
	Compress bool
	Enabled  bool
}

// Rotate applies configured age or size policies to regular files in directory.
func Rotate(directory string, policies map[string]Policy, now time.Time) error {
	if now.IsZero() {
		now = time.Now()
	}
	var failures []string
	for name, policy := range policies {
		if !policy.Enabled {
			continue
		}
		filename := policy.Filename
		if filename == "" {
			filename = name + ".log"
		}
		if filepath.Base(filename) != filename || strings.ContainsAny(filename, "\\/\x00") {
			failures = append(failures, name+": invalid filename")
			continue
		}
		path := filepath.Join(directory, filename)
		info, err := os.Lstat(path)
		if err != nil && !os.IsNotExist(err) {
			failures = append(failures, name+": "+err.Error())
			continue
		}
		if err == nil && !info.Mode().IsRegular() {
			failures = append(failures, name+": log is not a regular file")
			continue
		}
		if err == nil && info.Size() > 0 && rotationDue(policy.Rotate, info, now) {
			if err := rotateOne(path, policy, now); err != nil {
				failures = append(failures, name+": "+err.Error())
				continue
			}
		}
		if err := prune(path, policy.Keep, now); err != nil {
			failures = append(failures, name+": "+err.Error())
		}
	}
	if len(failures) > 0 {
		sort.Strings(failures)
		return fmt.Errorf("log rotation failures: %s", strings.Join(failures, "; "))
	}
	return nil
}

func rotationDue(policy string, info os.FileInfo, now time.Time) bool {
	for _, rule := range strings.Split(policy, ",") {
		rule = strings.TrimSpace(rule)
		if rule == "" || rule == "never" {
			continue
		}
		if size, err := parseSize(rule); err == nil {
			if info.Size() >= size {
				return true
			}
			continue
		}
		modified := info.ModTime().In(now.Location())
		switch rule {
		case "daily":
			if modified.YearDay() != now.YearDay() || modified.Year() != now.Year() {
				return true
			}
		case "weekly":
			oldYear, oldWeek := modified.ISOWeek()
			year, week := now.ISOWeek()
			if oldYear != year || oldWeek != week {
				return true
			}
		case "monthly":
			if modified.Year() != now.Year() || modified.Month() != now.Month() {
				return true
			}
		case "yearly":
			if modified.Year() != now.Year() {
				return true
			}
		}
	}
	return false
}

func parseSize(value string) (int64, error) {
	upper := strings.ToUpper(strings.TrimSpace(value))
	multiplier := int64(1)
	number := upper
	for _, unit := range []struct {
		suffix     string
		multiplier int64
	}{{"GB", 1 << 30}, {"MB", 1 << 20}, {"KB", 1 << 10}, {"B", 1}} {
		if strings.HasSuffix(upper, unit.suffix) {
			multiplier = unit.multiplier
			number = strings.TrimSuffix(upper, unit.suffix)
			break
		}
	}
	n, err := strconv.ParseInt(number, 10, 64)
	if err != nil || n < 1 || n > (1<<62)/multiplier {
		return 0, fmt.Errorf("invalid size")
	}
	return n * multiplier, nil
}

func rotateOne(path string, policy Policy, now time.Time) error {
	rotated := path + "." + now.UTC().Format("20060102T150405.000000000")
	if err := os.Rename(path, rotated); err != nil {
		return err
	}
	active, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	if err := active.Close(); err != nil {
		return err
	}
	if policy.Compress {
		input, err := os.Open(rotated)
		if err != nil {
			return err
		}
		output, err := os.OpenFile(rotated+".gz", os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			_ = input.Close()
			return err
		}
		writer := gzip.NewWriter(output)
		_, copyErr := io.Copy(writer, input)
		closeInErr := input.Close()
		closeZipErr := writer.Close()
		closeOutErr := output.Close()
		if copyErr != nil {
			return copyErr
		}
		if closeInErr != nil {
			return closeInErr
		}
		if closeZipErr != nil {
			return closeZipErr
		}
		if closeOutErr != nil {
			return closeOutErr
		}
		if err := os.Remove(rotated); err != nil {
			return err
		}
		rotated += ".gz"
	}
	if err := os.Chtimes(rotated, now, now); err != nil {
		return err
	}
	if policy.Keep == "" || policy.Keep == "none" {
		return os.Remove(rotated)
	}
	return nil
}

func prune(path, keep string, now time.Time) error {
	if keep == "" || keep == "none" {
		return nil
	}
	if keep == "forever" {
		return nil
	}
	entries, err := filepath.Glob(path + ".*")
	if err != nil {
		return err
	}
	var candidates []os.FileInfo
	for _, entry := range entries {
		info, err := os.Stat(entry)
		if err == nil && info.Mode().IsRegular() {
			candidates = append(candidates, info)
		}
	}
	sort.Slice(candidates, func(i, j int) bool { return candidates[i].ModTime().After(candidates[j].ModTime()) })
	if count, err := strconv.Atoi(keep); err == nil {
		for i := count; i < len(candidates); i++ {
			if err := os.Remove(filepath.Join(filepath.Dir(path), candidates[i].Name())); err != nil {
				return err
			}
		}
		return nil
	}
	if duration, err := parseRetention(keep); err == nil {
		for _, info := range candidates {
			if now.Sub(info.ModTime()) > duration {
				if err := os.Remove(filepath.Join(filepath.Dir(path), info.Name())); err != nil {
					return err
				}
			}
		}
		return nil
	}
	return fmt.Errorf("invalid retention policy %q", keep)
}

func parseRetention(value string) (time.Duration, error) {
	if strings.HasSuffix(value, "d") {
		n, e := strconv.Atoi(strings.TrimSuffix(value, "d"))
		if e != nil || n < 0 {
			return 0, fmt.Errorf("invalid retention")
		}
		return time.Duration(n) * 24 * time.Hour, nil
	}
	if strings.HasSuffix(value, "w") {
		n, e := strconv.Atoi(strings.TrimSuffix(value, "w"))
		if e != nil || n < 0 {
			return 0, fmt.Errorf("invalid retention")
		}
		return time.Duration(n) * 7 * 24 * time.Hour, nil
	}
	if strings.HasSuffix(value, "m") {
		n, e := strconv.Atoi(strings.TrimSuffix(value, "m"))
		if e != nil || n < 0 {
			return 0, fmt.Errorf("invalid retention")
		}
		return time.Duration(n) * 30 * 24 * time.Hour, nil
	}
	return 0, fmt.Errorf("invalid retention")
}
