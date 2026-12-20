package backup

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/apimgr/anime/src/paths"
)

// RestoreLimits bounds work performed while reading an archive supplied by an
// operator. Zero fields use the documented conservative defaults.
type RestoreLimits struct {
	MaxArchiveSize  int64
	MaxExpandedSize int64
	MaxFiles        int
	MaxFileSize     int64
	MaxRatio        int64
}

// Restore extracts a legacy tar.gz backup into the configured config and data
// directories. It stages and validates the complete archive before changing
// either destination.
func Restore(archivePath, configDir, dataDir string, limits RestoreLimits) error {
	return RestoreWithPassword(archivePath, configDir, dataDir, "", limits)
}

// RestoreWithPassword verifies and restores either a legacy plaintext archive
// or a manifest-backed encrypted archive.
func RestoreWithPassword(archivePath, configDir, dataDir, password string, limits RestoreLimits) error {
	limits = defaultLimits(limits)
	archiveInfo, archiveStatErr := os.Stat(archivePath)
	if archiveStatErr != nil {
		return fmt.Errorf("stat backup: %w", archiveStatErr)
	}
	if !archiveInfo.Mode().IsRegular() || archiveInfo.Size() <= 0 || archiveInfo.Size() > limits.MaxArchiveSize {
		return errors.New("backup archive is empty, not a regular file, or exceeds the size limit")
	}
	manifest, manifestErr := readManifest(archivePath, password)
	if manifestErr == nil && manifest.Type == "incremental" {
		if filepath.Base(manifest.BaseBackup) != manifest.BaseBackup || manifest.BaseBackup == "." || manifest.BaseBackup == ".." {
			return errors.New("incremental base backup path is invalid")
		}
		basePath := filepath.Join(filepath.Dir(archivePath), manifest.BaseBackup)
		if err := verifyIncrementalBase(basePath, password, manifest); err != nil {
			return err
		}
		limits = defaultLimits(limits)
		tempRoot := filepath.Join(os.TempDir(), paths.OrgName)
		if err := os.MkdirAll(tempRoot, 0755); err != nil {
			return fmt.Errorf("create incremental restore temp namespace: %w", err)
		}
		stage, err := os.MkdirTemp(tempRoot, paths.InternalName+"-")
		if err != nil {
			return fmt.Errorf("create incremental restore staging directory: %w", err)
		}
		defer func() { _ = os.RemoveAll(stage) }()
		if err := os.Chmod(stage, 0700); err != nil {
			return err
		}
		stagedConfig, stagedData := filepath.Join(stage, "config"), filepath.Join(stage, "data")
		if err := os.Mkdir(stagedConfig, 0700); err != nil {
			return err
		}
		if err := os.Mkdir(stagedData, 0700); err != nil {
			return err
		}
		if err := restoreArchive(basePath, stagedConfig, stagedData, password, limits, false, true); err != nil {
			return fmt.Errorf("restore incremental base: %w", err)
		}
		if err := restoreArchive(archivePath, stagedConfig, stagedData, password, limits, true, true); err != nil {
			return fmt.Errorf("apply incremental archive: %w", err)
		}
		if err := removeDeletedFiles(stagedConfig, stagedData, manifest.Deleted); err != nil {
			return err
		}
		if err := verifyCombinedStage(stagedConfig, stagedData, limits); err != nil {
			return err
		}
		if err := restoreExternalTLS(stagedConfig, configDir); err != nil {
			return err
		}
		return replaceRestorePair(stagedConfig, stagedData, configDir, dataDir)
	}
	return restoreArchive(archivePath, configDir, dataDir, password, limits)
}

func restoreArchive(archivePath, configDir, dataDir, password string, limits RestoreLimits, modes ...bool) error {
	limits = defaultLimits(limits)
	info, err := os.Stat(archivePath)
	if err != nil {
		return fmt.Errorf("stat backup: %w", err)
	}
	if !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > limits.MaxArchiveSize {
		return errors.New("backup archive is empty, not a regular file, or exceeds the size limit")
	}
	archive, err := os.ReadFile(archivePath)
	if err != nil {
		return fmt.Errorf("read backup: %w", err)
	}
	encrypted := strings.HasPrefix(string(archive), encryptedMagic)
	if encrypted {
		archive, err = decryptArchive(archive, password)
		if err != nil {
			return err
		}
		if int64(len(archive)) > limits.MaxArchiveSize {
			return errors.New("decrypted backup exceeds the archive size limit")
		}
	} else if strings.HasSuffix(strings.ToLower(archivePath), ".enc") {
		return errors.New("invalid encrypted backup format")
	}
	tempRoot := filepath.Join(os.TempDir(), paths.OrgName)
	if err := os.MkdirAll(tempRoot, 0755); err != nil {
		return fmt.Errorf("create restore temp namespace: %w", err)
	}
	stage, err := os.MkdirTemp(tempRoot, paths.InternalName+"-")
	if err != nil {
		return fmt.Errorf("create restore staging directory: %w", err)
	}
	defer func() { _ = os.RemoveAll(stage) }()
	if err := os.Chmod(stage, 0700); err != nil {
		return fmt.Errorf("secure restore staging directory: %w", err)
	}
	configStage := filepath.Join(stage, "config")
	dataStage := filepath.Join(stage, "data")
	if err := os.Mkdir(configStage, 0700); err != nil {
		return err
	}
	if err := os.Mkdir(dataStage, 0700); err != nil {
		return err
	}
	manifest, err := extractLegacy(bytes.NewReader(archive), filepath.Base(filepath.Clean(configDir)), filepath.Base(filepath.Clean(dataDir)), configStage, dataStage, int64(len(archive)), limits)
	if err != nil {
		return err
	}
	if manifest != nil {
		if manifest.Encrypted != encrypted {
			return errors.New("backup manifest encryption state does not match archive")
		}
		stagedFiles, err := collectStageFiles(configStage, dataStage)
		if err != nil {
			return err
		}
		if checksumFiles(stagedFiles) != manifest.Checksum {
			return errors.New("backup checksum does not match manifest")
		}
		if len(manifest.Files) != len(stagedFiles) {
			return errors.New("backup manifest file list does not match archive")
		}
		for name, expected := range manifest.Files {
			contents, ok := stagedFiles[name]
			if !ok {
				return fmt.Errorf("backup manifest file %q is missing", name)
			}
			digest := sha256.Sum256(contents)
			if hex.EncodeToString(digest[:]) != expected {
				return fmt.Errorf("backup file %q checksum mismatch", name)
			}
		}
	}
	if manifest != nil && manifest.Type == "incremental" {
		if err := removeDeletedFiles(configStage, dataStage, manifest.Deleted); err != nil {
			return err
		}
	}
	if err := verifySQLiteDatabase(dataStage); err != nil {
		return fmt.Errorf("verify restored database: %w", err)
	}
	if len(modes) > 0 && modes[0] {
		if err := mergeTree(configStage, configDir); err != nil {
			return fmt.Errorf("restore configuration overlay: %w", err)
		}
		if err := mergeTree(dataStage, dataDir); err != nil {
			return fmt.Errorf("restore data overlay: %w", err)
		}
		return nil
	}
	if len(modes) < 2 || !modes[1] {
		if err := restoreExternalTLS(configStage, configDir); err != nil {
			return err
		}
	}
	return replaceRestorePair(configStage, dataStage, configDir, dataDir)
}

func replaceRestorePair(configStage, dataStage, configDir, dataDir string) error {
	return replaceRestorePairUsing(configStage, dataStage, configDir, dataDir, os.Rename)
}

func replaceRestorePairUsing(configStage, dataStage, configDir, dataDir string, renamePath func(string, string) error) error {
	type target struct {
		source, destination string
		staged, backup      string
		existed, installed  bool
	}
	targets := []*target{{source: configStage, destination: configDir}, {source: dataStage, destination: dataDir}}
	defer func() {
		for _, item := range targets {
			if item.staged != "" {
				_ = os.RemoveAll(item.staged)
			}
		}
	}()
	configAbs, err := filepath.Abs(configDir)
	if err != nil {
		return err
	}
	dataAbs, err := filepath.Abs(dataDir)
	if err != nil {
		return err
	}
	if within(configAbs, dataAbs) || within(dataAbs, configAbs) {
		return errors.New("configuration and data restore directories must not contain one another")
	}
	for _, item := range targets {
		parent := filepath.Dir(item.destination)
		if err := ensureNoSymlinkParents(filepath.VolumeName(parent)+string(os.PathSeparator), parent); err != nil {
			return err
		}
		if err := os.MkdirAll(parent, 0700); err != nil {
			return fmt.Errorf("create restore destination parent: %w", err)
		}
		item.staged, err = os.MkdirTemp(parent, ".anime-restore-stage-")
		if err != nil {
			return fmt.Errorf("create restore destination staging directory: %w", err)
		}
		if err := copyRestoreTree(item.source, item.staged); err != nil {
			return err
		}
		if _, err := os.Lstat(item.destination); err == nil {
			info, statErr := os.Lstat(item.destination)
			if statErr != nil {
				return statErr
			}
			if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
				return fmt.Errorf("restore destination %q is not a directory", item.destination)
			}
			item.existed = true
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	rollback := func(cause error) error {
		var rollbackErrors []string
		for index := len(targets) - 1; index >= 0; index-- {
			item := targets[index]
			if item.installed {
				if err := os.RemoveAll(item.destination); err != nil {
					rollbackErrors = append(rollbackErrors, err.Error())
				}
			}
			if item.existed && item.backup != "" {
				if err := renamePath(item.backup, item.destination); err != nil {
					rollbackErrors = append(rollbackErrors, err.Error())
				} else {
					item.backup = ""
				}
			}
		}
		if len(rollbackErrors) > 0 {
			return fmt.Errorf("%w; restore rollback failed: %s", cause, strings.Join(rollbackErrors, "; "))
		}
		return cause
	}
	for _, item := range targets {
		if !item.existed {
			continue
		}
		item.backup, err = unusedSiblingPath(item.destination, ".anime-restore-backup-")
		if err != nil {
			return rollback(err)
		}
		if err := renamePath(item.destination, item.backup); err != nil {
			item.backup = ""
			return rollback(fmt.Errorf("stage existing restore destination: %w", err))
		}
	}
	for _, item := range targets {
		if err := renamePath(item.staged, item.destination); err != nil {
			return rollback(fmt.Errorf("publish restored directory %q: %w", item.destination, err))
		}
		item.staged = ""
		item.installed = true
	}
	for _, item := range targets {
		if item.backup != "" {
			if err := os.RemoveAll(item.backup); err != nil {
				return fmt.Errorf("restore succeeded but could not remove backup directory %q: %w", item.backup, err)
			}
			item.backup = ""
		}
	}
	return nil
}

func unusedSiblingPath(destination, pattern string) (string, error) {
	path, err := os.MkdirTemp(filepath.Dir(destination), pattern)
	if err != nil {
		return "", err
	}
	if err := os.Remove(path); err != nil {
		return "", err
	}
	return path, nil
}

func copyRestoreTree(source, destination string) error {
	return filepath.WalkDir(source, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(source, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		target := filepath.Join(destination, rel)
		if !within(destination, target) {
			return errors.New("staged restore path escaped destination")
		}
		if entry.IsDir() {
			return os.MkdirAll(target, 0700)
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("staged restore path %q is not a regular file", path)
		}
		if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
			return err
		}
		input, err := os.Open(path)
		if err != nil {
			return err
		}
		output, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, info.Mode().Perm()&0600)
		if err != nil {
			_ = input.Close()
			return err
		}
		_, copyErr := io.Copy(output, input)
		inputErr, outputErr := input.Close(), output.Close()
		if copyErr != nil {
			return copyErr
		}
		if inputErr != nil {
			return inputErr
		}
		return outputErr
	})
}

func removeDeletedFiles(configDir, dataDir string, names []string) error {
	for _, name := range names {
		clean := filepath.Clean(filepath.FromSlash(name))
		if filepath.IsAbs(clean) || clean == "." || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
			return fmt.Errorf("incremental manifest contains unsafe deleted path %q", name)
		}
		parts := strings.Split(filepath.ToSlash(clean), "/")
		if len(parts) < 2 {
			return fmt.Errorf("incremental manifest contains invalid deleted path %q", name)
		}
		var root string
		switch parts[0] {
		case "config":
			root = configDir
		case "data":
			root = dataDir
		default:
			return fmt.Errorf("incremental manifest contains invalid deleted path %q", name)
		}
		target := filepath.Join(root, filepath.Join(parts[1:]...))
		if !within(root, target) {
			return fmt.Errorf("incremental manifest contains unsafe deleted path %q", name)
		}
		if err := os.Remove(target); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("remove deleted backup path %q: %w", name, err)
		}
	}
	return nil
}

func verifyCombinedStage(configDir, dataDir string, limits RestoreLimits) error {
	var expanded int64
	for _, root := range []string{configDir, dataDir} {
		err := filepath.WalkDir(root, func(path string, entry os.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if entry.IsDir() {
				return nil
			}
			info, err := entry.Info()
			if err != nil {
				return err
			}
			expanded += info.Size()
			if expanded > limits.MaxExpandedSize {
				return errors.New("combined backup expansion exceeds the configured limit")
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	return verifySQLiteDatabase(dataDir)
}

func collectStageFiles(configStage, dataStage string) (map[string][]byte, error) {
	files := make(map[string][]byte)
	for _, root := range []struct{ prefix, path string }{{"config", configStage}, {"data", dataStage}} {
		err := filepath.WalkDir(root.path, func(path string, entry os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if entry.IsDir() {
				return nil
			}
			info, err := entry.Info()
			if err != nil {
				return err
			}
			if !info.Mode().IsRegular() {
				return fmt.Errorf("staged file %q is not regular", path)
			}
			rel, err := filepath.Rel(root.path, path)
			if err != nil {
				return err
			}
			content, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			files[filepath.ToSlash(filepath.Join(root.prefix, rel))] = content
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return files, nil
}

func defaultLimits(limits RestoreLimits) RestoreLimits {
	if limits.MaxArchiveSize <= 0 {
		limits.MaxArchiveSize = 1 << 30
	}
	if limits.MaxExpandedSize <= 0 {
		limits.MaxExpandedSize = 4 << 30
	}
	if limits.MaxFiles <= 0 {
		limits.MaxFiles = 10000
	}
	if limits.MaxFileSize <= 0 {
		limits.MaxFileSize = 512 << 20
	}
	if limits.MaxRatio <= 0 {
		limits.MaxRatio = 100
	}
	return limits
}

// ParseSize converts a byte count such as 1048576, 512M, or 1G to bytes.
func ParseSize(value string) (int64, error) {
	value = strings.TrimSpace(strings.ToUpper(value))
	if value == "" {
		return 0, errors.New("size is empty")
	}
	multiplier := int64(1)
	if len(value) > 0 {
		switch value[len(value)-1] {
		case 'K':
			multiplier = 1 << 10
			value = value[:len(value)-1]
		case 'M':
			multiplier = 1 << 20
			value = value[:len(value)-1]
		case 'G':
			multiplier = 1 << 30
			value = value[:len(value)-1]
		case 'T':
			multiplier = 1 << 40
			value = value[:len(value)-1]
		case 'B':
			value = value[:len(value)-1]
		}
	}
	number, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64)
	if err != nil || number <= 0 || number > int64(^uint64(0)>>1)/multiplier {
		return 0, fmt.Errorf("invalid size %q", value)
	}
	return number * multiplier, nil
}

func extractLegacy(source io.Reader, configName, dataName, configStage, dataStage string, archiveSize int64, limits RestoreLimits) (*Manifest, error) {
	gz, err := gzip.NewReader(source)
	if err != nil {
		return nil, fmt.Errorf("open gzip backup: %w", err)
	}
	defer func() { _ = gz.Close() }()
	reader := tar.NewReader(gz)
	var expanded int64
	files := 0
	var manifest *Manifest
	for {
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("read backup entry: %w", err)
		}
		files++
		if files > limits.MaxFiles {
			return nil, errors.New("backup exceeds the file count limit")
		}
		name := filepath.ToSlash(header.Name)
		if name == "manifest.json" {
			if header.Typeflag != tar.TypeReg || header.Size < 0 || header.Size > 1<<20 {
				return nil, errors.New("backup manifest is invalid")
			}
			manifestBytes, err := io.ReadAll(io.LimitReader(reader, header.Size+1))
			if err != nil || int64(len(manifestBytes)) != header.Size {
				return nil, errors.New("backup manifest is unreadable")
			}
			var parsed Manifest
			if err := json.Unmarshal(manifestBytes, &parsed); err != nil {
				return nil, fmt.Errorf("parse backup manifest: %w", err)
			}
			manifest = &parsed
			continue
		}
		if name == "" || strings.HasPrefix(name, "/") || filepath.IsAbs(header.Name) || hasWindowsVolume(name) {
			return nil, fmt.Errorf("backup contains an absolute or empty path: %q", header.Name)
		}
		clean := filepath.Clean(filepath.FromSlash(name))
		if clean == "." || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
			return nil, fmt.Errorf("backup contains an unsafe path: %q", header.Name)
		}
		parts := strings.Split(filepath.ToSlash(clean), "/")
		if len(parts) == 0 {
			return nil, fmt.Errorf("backup contains an invalid path: %q", header.Name)
		}
		var targetRoot string
		relative := ""
		switch {
		case parts[0] == "config" && len(parts) > 1:
			targetRoot, relative = configStage, filepath.Join(parts[1:]...)
		case parts[0] == "data" && len(parts) > 1:
			targetRoot, relative = dataStage, filepath.Join(parts[1:]...)
		case parts[0] == configName && parts[0] != dataName:
			targetRoot, relative = configStage, filepath.Join(parts[1:]...)
		case parts[0] == dataName && parts[0] != configName:
			targetRoot, relative = dataStage, filepath.Join(parts[1:]...)
		case parts[0] == configName && parts[0] == dataName:
			if len(parts) < 2 {
				continue
			}
			if isConfigEntry(parts[1:]) {
				targetRoot, relative = configStage, filepath.Join(parts[1:]...)
			} else {
				targetRoot, relative = dataStage, filepath.Join(parts[1:]...)
			}
		default:
			return nil, fmt.Errorf("backup contains an unexpected top-level path: %q", header.Name)
		}
		if relative == "." {
			relative = ""
		}
		if relative != "" {
			relative = filepath.Clean(relative)
			if relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
				return nil, fmt.Errorf("backup contains an unsafe path: %q", header.Name)
			}
		}
		destination := targetRoot
		if relative != "" {
			destination = filepath.Join(targetRoot, relative)
		}
		if !within(targetRoot, destination) {
			return nil, fmt.Errorf("backup contains an unsafe path: %q", header.Name)
		}
		switch header.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(destination, 0700); err != nil {
				return nil, err
			}
		case tar.TypeReg, 0:
			if header.Size < 0 || header.Size > limits.MaxFileSize {
				return nil, fmt.Errorf("backup file %q exceeds the file size limit", header.Name)
			}
			expanded += header.Size
			if expanded > limits.MaxExpandedSize || expanded > archiveSize*limits.MaxRatio {
				return nil, errors.New("backup exceeds expanded size or compression ratio limits")
			}
			if err := os.MkdirAll(filepath.Dir(destination), 0700); err != nil {
				return nil, err
			}
			out, err := os.OpenFile(destination, os.O_CREATE|os.O_EXCL|os.O_WRONLY, os.FileMode(header.Mode)&0600)
			if err != nil {
				return nil, fmt.Errorf("stage backup file %q: %w", header.Name, err)
			}
			_, copyErr := io.CopyN(out, reader, header.Size)
			closeErr := out.Close()
			if copyErr != nil {
				return nil, fmt.Errorf("stage backup file %q: %w", header.Name, copyErr)
			}
			if closeErr != nil {
				return nil, closeErr
			}
		default:
			return nil, fmt.Errorf("backup contains unsupported file type for %q", header.Name)
		}
	}
	return manifest, nil
}

func hasWindowsVolume(path string) bool {
	if len(path) < 2 || path[1] != ':' {
		return false
	}
	letter := path[0]
	return (letter >= 'a' && letter <= 'z') || (letter >= 'A' && letter <= 'Z')
}

func isConfigEntry(parts []string) bool {
	if len(parts) == 0 {
		return false
	}
	if parts[0] == "security" && len(parts) > 1 && parts[1] == "geoip" {
		return false
	}
	switch parts[0] {
	case "server.yml", "server.d", "yaml.d", "secrets.yml", "assets", "template", "ssl", "security":
		return true
	default:
		return false
	}
}

func within(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func mergeTree(source, destination string) error {
	return filepath.WalkDir(source, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(source, path)
		if err != nil {
			return err
		}
		if rel == "." {
			if err := ensureNoSymlinkParents(destination, destination); err != nil {
				return err
			}
			return os.MkdirAll(destination, 0700)
		}
		target := filepath.Join(destination, rel)
		if !within(destination, target) {
			return errors.New("staged path escaped restore destination")
		}
		if entry.IsDir() {
			if err := ensureNoSymlinkParents(destination, filepath.Dir(target)); err != nil {
				return err
			}
			if existing, err := os.Lstat(target); err == nil && (existing.Mode()&os.ModeSymlink != 0 || !existing.IsDir()) {
				return fmt.Errorf("restore destination %q is not a directory", target)
			} else if err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
			return os.MkdirAll(target, 0700)
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("staged path %q is not a regular file", rel)
		}
		if err := ensureNoSymlinkParents(destination, filepath.Dir(target)); err != nil {
			return err
		}
		if existing, err := os.Lstat(target); err == nil && !existing.Mode().IsRegular() {
			return fmt.Errorf("restore destination %q is not a regular file", target)
		} else if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		in, err := os.Open(path)
		if err != nil {
			return err
		}
		temp, err := os.CreateTemp(filepath.Dir(target), ".anime-restore-*")
		if err != nil {
			_ = in.Close()
			return err
		}
		if err := temp.Chmod(info.Mode().Perm() & 0600); err != nil {
			_ = temp.Close()
			_ = in.Close()
			_ = os.Remove(temp.Name())
			return err
		}
		_, copyErr := io.Copy(temp, in)
		inCloseErr := in.Close()
		tempCloseErr := temp.Close()
		if copyErr != nil {
			_ = os.Remove(temp.Name())
			return copyErr
		}
		if inCloseErr != nil {
			_ = os.Remove(temp.Name())
			return inCloseErr
		}
		if tempCloseErr != nil {
			_ = os.Remove(temp.Name())
			return tempCloseErr
		}
		if err := os.Rename(temp.Name(), target); err != nil {
			_ = os.Remove(temp.Name())
			return err
		}
		return nil
	})
}

func ensureNoSymlinkParents(root, path string) error {
	rel, err := filepath.Rel(root, path)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return errors.New("restore destination escaped configured directory")
	}
	current := root
	if info, err := os.Lstat(current); err == nil && info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("restore destination %q is a symlink", current)
	}
	for _, part := range strings.Split(rel, string(filepath.Separator)) {
		if part == "." || part == "" {
			continue
		}
		current = filepath.Join(current, part)
		info, err := os.Lstat(current)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("restore destination %q is a symlink", current)
		}
		if !info.IsDir() {
			return fmt.Errorf("restore destination parent %q is not a directory", current)
		}
	}
	return nil
}
