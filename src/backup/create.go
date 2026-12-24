package backup

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/user"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"time"

	"github.com/apimgr/anime/src/config"
	"github.com/apimgr/anime/src/database"
	"github.com/apimgr/anime/src/paths"
	"golang.org/x/crypto/argon2"
	"gopkg.in/yaml.v3"
)

const encryptedMagic = "ANIMEENC1"

// Manifest describes the verified contents of a backup archive.
type Manifest struct {
	Version          string                  `json:"version"`
	Type             string                  `json:"type"`
	CreatedAt        time.Time               `json:"created_at"`
	SnapshotAt       time.Time               `json:"snapshot_at"`
	CreatedBy        string                  `json:"created_by"`
	AppVersion       string                  `json:"app_version"`
	Contents         []string                `json:"contents"`
	Encrypted        bool                    `json:"encrypted"`
	EncryptionMethod string                  `json:"encryption_method,omitempty"`
	Checksum         string                  `json:"checksum"`
	Files            map[string]string       `json:"files,omitempty"`
	FileMetadata     map[string]FileMetadata `json:"file_metadata,omitempty"`
	BaseBackup       string                  `json:"base_backup,omitempty"`
	BaseSHA256       string                  `json:"base_sha256,omitempty"`
	Deleted          []string                `json:"deleted,omitempty"`
}

// FileMetadata contains file attributes used to compare backup snapshots.
type FileMetadata struct {
	Size    int64     `json:"size"`
	ModTime time.Time `json:"mtime"`
	SHA256  string    `json:"sha256"`
}

// CreateOptions configures one full backup.
type CreateOptions struct {
	ConfigDir   string
	DataDir     string
	CacheDir    string
	OutputPath  string
	AppVersion  string
	Password    string
	Compliance  bool
	IncludeData bool
	IncludeSSL  bool
	SnapshotAt  time.Time
}

// Create builds a portable, checksummed tar.gz archive and optionally encrypts
// it with AES-256-GCM using an Argon2id-derived key.
func Create(options CreateOptions) (Manifest, error) {
	return CreateContext(context.Background(), options)
}

// CreateContext builds a backup and uses ctx for the database snapshot.
func CreateContext(ctx context.Context, options CreateOptions) (Manifest, error) {
	if ctx == nil {
		return Manifest{}, errors.New("backup context is required")
	}
	if err := ctx.Err(); err != nil {
		return Manifest{}, err
	}
	if options.OutputPath == "" {
		return Manifest{}, errors.New("backup output path is required")
	}
	if options.Compliance && options.Password == "" {
		return Manifest{}, errors.New("backup refused: set server.backup.encryption_password in secrets.yml")
	}
	tempDir, err := backupTempDirectory(options.CacheDir, options.OutputPath)
	if err != nil {
		return Manifest{}, err
	}
	files, err := collectFiles(ctx, options.ConfigDir, options.DataDir, tempDir, options.IncludeData, options.IncludeSSL)
	if err != nil {
		return Manifest{}, err
	}
	snapshotAt := options.SnapshotAt.UTC()
	if options.SnapshotAt.IsZero() {
		snapshotAt = time.Now().UTC()
	}
	fileTimes, err := sourceModTimes(options.ConfigDir, options.DataDir, options.IncludeData, options.IncludeSSL)
	if err != nil {
		return Manifest{}, err
	}
	contents := make([]string, 0, len(files))
	fileChecksums := make(map[string]string, len(files))
	fileMetadata := make(map[string]FileMetadata, len(files))
	for name, value := range files {
		contents = append(contents, name)
		digest := sha256.Sum256(value)
		hexdigest := hex.EncodeToString(digest[:])
		fileChecksums[name] = hexdigest
		fileMetadata[name] = FileMetadata{Size: int64(len(value)), ModTime: fileTimes[name], SHA256: hexdigest}
	}
	sort.Strings(contents)
	manifest := Manifest{
		Version: "1.0.0", Type: "full", CreatedAt: snapshotAt, SnapshotAt: snapshotAt, CreatedBy: "operator", AppVersion: options.AppVersion,
		Contents: contents, Encrypted: options.Password != "", Files: fileChecksums, FileMetadata: fileMetadata,
	}
	if manifest.Encrypted {
		manifest.EncryptionMethod = "AES-256-GCM"
	}
	manifest.Checksum = checksumFiles(files)
	manifestBytes, err := json.Marshal(manifest)
	if err != nil {
		return Manifest{}, fmt.Errorf("encode backup manifest: %w", err)
	}
	archiveFiles, err := tarGzip(files, manifestBytes)
	if err != nil {
		return Manifest{}, err
	}
	if manifest.Encrypted {
		archiveFiles, err = encryptArchive(archiveFiles, options.Password)
		if err != nil {
			return Manifest{}, err
		}
	}
	output := options.OutputPath
	if manifest.Encrypted && !strings.HasSuffix(output, ".enc") {
		output += ".enc"
	}
	if !manifest.Encrypted && strings.HasSuffix(output, ".enc") {
		return Manifest{}, errors.New("encrypted backup extension requires a configured password")
	}
	if err := stageAndWriteArchive(tempDir, output, archiveFiles); err != nil {
		return Manifest{}, err
	}
	if err := Verify(output, options.Password, RestoreLimits{}); err != nil {
		_ = os.Remove(output)
		return Manifest{}, fmt.Errorf("verify new backup: %w", err)
	}
	return manifest, nil
}

// CreateIncremental writes a cumulative differential archive against one full
// backup. It includes changed files only and records removals in the manifest.
func CreateIncremental(options CreateOptions, basePath string) (Manifest, error) {
	return CreateIncrementalContext(context.Background(), options, basePath)
}

// CreateIncrementalContext builds a differential backup and uses ctx for its database snapshot.
func CreateIncrementalContext(ctx context.Context, options CreateOptions, basePath string) (Manifest, error) {
	if ctx == nil {
		return Manifest{}, errors.New("backup context is required")
	}
	if err := ctx.Err(); err != nil {
		return Manifest{}, err
	}
	if options.OutputPath == "" || basePath == "" {
		return Manifest{}, errors.New("incremental output and base backup paths are required")
	}
	if options.Compliance && options.Password == "" {
		return Manifest{}, errors.New("backup refused: set server.backup.encryption_password in secrets.yml")
	}
	tempDir, err := backupTempDirectory(options.CacheDir, options.OutputPath)
	if err != nil {
		return Manifest{}, err
	}
	baseManifest, err := readManifest(basePath, options.Password)
	if err != nil {
		return Manifest{}, fmt.Errorf("read full backup manifest: %w", err)
	}
	if baseManifest.Type != "" && baseManifest.Type != "full" {
		return Manifest{}, errors.New("incremental base must be a full backup")
	}
	if len(baseManifest.Files) == 0 {
		return Manifest{}, errors.New("incremental base has no per-file checksums")
	}
	baseBytes, err := os.ReadFile(basePath)
	if err != nil {
		return Manifest{}, fmt.Errorf("read incremental base archive: %w", err)
	}
	baseDigest := sha256.Sum256(baseBytes)
	files, err := collectFiles(ctx, options.ConfigDir, options.DataDir, tempDir, options.IncludeData, options.IncludeSSL)
	if err != nil {
		return Manifest{}, err
	}
	fileTimes, err := sourceModTimes(options.ConfigDir, options.DataDir, options.IncludeData, options.IncludeSSL)
	if err != nil {
		return Manifest{}, err
	}
	snapshotAt := options.SnapshotAt.UTC()
	if options.SnapshotAt.IsZero() {
		snapshotAt = time.Now().UTC()
	}
	changed := make(map[string][]byte)
	checksums := make(map[string]string)
	metadata := make(map[string]FileMetadata)
	contents := make([]string, 0)
	for name, content := range files {
		digest := sha256.Sum256(content)
		hexdigest := hex.EncodeToString(digest[:])
		current := FileMetadata{Size: int64(len(content)), ModTime: fileTimes[name], SHA256: hexdigest}
		previous := baseManifest.FileMetadata[name]
		previousHash := baseManifest.Files[name]
		if previous.SHA256 == "" {
			previous.SHA256 = previousHash
		}
		if previous.Size == current.Size && previous.ModTime.Equal(current.ModTime) && previous.SHA256 == current.SHA256 {
			continue
		}
		changed[name] = content
		checksums[name] = hexdigest
		metadata[name] = current
		contents = append(contents, name)
	}
	deleted := make([]string, 0)
	for name := range baseManifest.Files {
		if _, exists := files[name]; !exists {
			deleted = append(deleted, name)
		}
	}
	sort.Strings(contents)
	sort.Strings(deleted)
	manifest := Manifest{Version: "1.0.0", Type: "incremental", CreatedAt: snapshotAt, SnapshotAt: snapshotAt, CreatedBy: "operator", AppVersion: options.AppVersion, Contents: contents, Encrypted: options.Password != "", Files: checksums, FileMetadata: metadata, BaseBackup: filepath.Base(basePath), BaseSHA256: hex.EncodeToString(baseDigest[:]), Deleted: deleted, Checksum: checksumFiles(changed)}
	if manifest.Encrypted {
		manifest.EncryptionMethod = "AES-256-GCM"
	}
	manifestBytes, err := json.Marshal(manifest)
	if err != nil {
		return Manifest{}, fmt.Errorf("encode incremental manifest: %w", err)
	}
	archiveBytes, err := tarGzip(changed, manifestBytes)
	if err != nil {
		return Manifest{}, err
	}
	if manifest.Encrypted {
		archiveBytes, err = encryptArchive(archiveBytes, options.Password)
		if err != nil {
			return Manifest{}, err
		}
	}
	output := options.OutputPath
	if manifest.Encrypted && !strings.HasSuffix(output, ".enc") {
		output += ".enc"
	}
	if !manifest.Encrypted && strings.HasSuffix(output, ".enc") {
		return Manifest{}, errors.New("encrypted backup extension requires a configured password")
	}
	if err := stageAndWriteArchive(tempDir, output, archiveBytes); err != nil {
		return Manifest{}, err
	}
	if err := Verify(output, options.Password, RestoreLimits{}); err != nil {
		_ = os.Remove(output)
		return Manifest{}, fmt.Errorf("verify new incremental backup: %w", err)
	}
	if err := verifyIncrementalBase(basePath, options.Password, manifest); err != nil {
		_ = os.Remove(output)
		return Manifest{}, err
	}
	return manifest, nil
}

func readManifest(archivePath, password string) (Manifest, error) {
	var manifest Manifest
	archive, err := os.ReadFile(archivePath)
	if err != nil {
		return manifest, err
	}
	if strings.HasPrefix(string(archive), encryptedMagic) {
		archive, err = decryptArchive(archive, password)
		if err != nil {
			return manifest, err
		}
	}
	gz, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		return manifest, err
	}
	defer func() { _ = gz.Close() }()
	reader := tar.NewReader(gz)
	for {
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return manifest, err
		}
		if header.Name != "manifest.json" {
			continue
		}
		if header.Typeflag != tar.TypeReg || header.Size <= 0 || header.Size > 1<<20 {
			return manifest, errors.New("backup manifest is invalid")
		}
		contents, err := io.ReadAll(io.LimitReader(reader, header.Size+1))
		if err != nil || int64(len(contents)) != header.Size {
			return manifest, errors.New("backup manifest is unreadable")
		}
		if err := json.Unmarshal(contents, &manifest); err != nil {
			return manifest, err
		}
		return manifest, nil
	}
	return manifest, errors.New("backup manifest is missing")
}

// NewestFull returns the most recent valid full archive in a backup directory.
func NewestFull(directory, password string) (string, Manifest, error) {
	entries, err := os.ReadDir(directory)
	if err != nil {
		return "", Manifest{}, err
	}
	var newestPath string
	var newest Manifest
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasPrefix(entry.Name(), "anime_backup_") {
			continue
		}
		path := filepath.Join(directory, entry.Name())
		manifest, err := readManifest(path, password)
		if err != nil || (manifest.Type != "" && manifest.Type != "full") {
			continue
		}
		if err := Verify(path, password, RestoreLimits{}); err != nil {
			continue
		}
		if newestPath == "" || manifest.SnapshotAt.After(newest.SnapshotAt) || (manifest.SnapshotAt.IsZero() && manifest.CreatedAt.After(newest.CreatedAt)) {
			newestPath, newest = path, manifest
		}
	}
	if newestPath == "" {
		return "", Manifest{}, os.ErrNotExist
	}
	return newestPath, newest, nil
}

func verifyIncrementalBase(basePath, password string, manifest Manifest) error {
	if filepath.Base(manifest.BaseBackup) != manifest.BaseBackup || manifest.BaseBackup == "." || manifest.BaseBackup == ".." {
		return errors.New("incremental base backup path is invalid")
	}
	if filepath.Base(basePath) != manifest.BaseBackup {
		return errors.New("incremental base backup path does not match manifest")
	}
	info, statErr := os.Stat(basePath)
	if statErr != nil {
		return fmt.Errorf("ERR_BASE_MISSING: %w", statErr)
	}
	if !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > defaultLimits(RestoreLimits{}).MaxArchiveSize {
		return errors.New("ERR_BASE_CORRUPT: base archive is invalid or oversized")
	}
	contents, err := os.ReadFile(basePath)
	if err != nil {
		return fmt.Errorf("ERR_BASE_MISSING: %w", err)
	}
	digest := sha256.Sum256(contents)
	if hex.EncodeToString(digest[:]) != manifest.BaseSHA256 {
		return errors.New("ERR_BASE_CORRUPT: incremental base checksum mismatch")
	}
	if err := Verify(basePath, password, RestoreLimits{}); err != nil {
		return fmt.Errorf("ERR_BASE_CORRUPT: %w", err)
	}
	return nil
}

// Verify extracts an archive to a private temporary directory and validates
// its manifest, checksums, expansion limits, and SQLite integrity without
// modifying the configured live directories.
func Verify(archivePath, password string, limits RestoreLimits) error {
	tempRoot := filepath.Join(os.TempDir(), paths.OrgName)
	if err := os.MkdirAll(tempRoot, 0755); err != nil {
		return fmt.Errorf("create backup verification temp namespace: %w", err)
	}
	verificationDir, err := os.MkdirTemp(tempRoot, paths.InternalName+"-")
	if err != nil {
		return fmt.Errorf("create backup verification directory: %w", err)
	}
	defer func() { _ = os.RemoveAll(verificationDir) }()
	if err := os.Chmod(verificationDir, 0700); err != nil {
		return err
	}
	return RestoreWithPassword(archivePath, filepath.Join(verificationDir, "config"), filepath.Join(verificationDir, "data"), password, limits)
}

func verifySQLiteDatabase(dataDir string) error {
	databasePath := filepath.Join(dataDir, "db", "server.db")
	if _, err := os.Stat(databasePath); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	db, err := database.OpenReadOnly(config.DatabaseConfig{Driver: "sqlite"}, filepath.Join(dataDir, "db"))
	if err != nil {
		return err
	}
	defer func() { _ = db.SQL.Close() }()
	var result string
	if err := db.SQL.QueryRow("PRAGMA integrity_check").Scan(&result); err != nil {
		return err
	}
	if result != "ok" {
		return fmt.Errorf("SQLite integrity check returned %q", result)
	}
	return nil
}

func checksumFiles(files map[string][]byte) string {
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	sort.Strings(names)
	hasher := sha256.New()
	for _, name := range names {
		_, _ = io.WriteString(hasher, name)
		_, _ = hasher.Write([]byte{0})
		_, _ = hasher.Write(files[name])
		_, _ = hasher.Write([]byte{0})
	}
	return "sha256:" + hex.EncodeToString(hasher.Sum(nil))
}

func collectFiles(ctx context.Context, configDir, dataDir, tempDir string, includeData, includeSSL bool) (map[string][]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	files := make(map[string][]byte)
	dropinDir := ""
	if configDir != "" {
		dropinDir = filepath.Base(config.DropinDirectory(configDir))
	}
	databaseSnapshot, hasDatabase, err := snapshotSQLite(ctx, dataDir, tempDir)
	if err != nil {
		return nil, err
	}
	if err := walkBackupSelection(configDir, "config", []string{"server.yml", "secrets.yml", dropinDir, "template"}, includeSSL, func(path, name string) error {
		contents, err := os.ReadFile(path)
		if err != nil {
			return backupReadError(path, name, err)
		}
		if name == "config/secrets.yml" || name == "config/server.yml" {
			contents, err = removeBackupPassword(contents)
			if err != nil {
				return fmt.Errorf("sanitize secrets in backup: %w", err)
			}
		}
		files[name] = contents
		return nil
	}); err != nil {
		return nil, fmt.Errorf("collect config backup files: %w", err)
	}
	if err := walkBackupSelection(dataDir, "data", []string{"assets", "db/server.db"}, includeData, func(path, name string) error {
		if name == "data/db/server.db" && hasDatabase {
			files[name] = databaseSnapshot
			return nil
		}
		contents, err := os.ReadFile(path)
		if err != nil {
			return backupReadError(path, name, err)
		}
		files[name] = contents
		return nil
	}); err != nil {
		return nil, fmt.Errorf("collect data backup files: %w", err)
	}
	externalTLS, err := externalTLSFiles(configDir)
	if err != nil {
		return nil, err
	}
	for archivePath, sourcePath := range externalTLS {
		contents, err := os.ReadFile(sourcePath)
		if err != nil {
			return nil, fmt.Errorf("read external TLS backup source %q: %w", archivePath, err)
		}
		files[archivePath] = contents
	}
	referencedTLS, err := referencedTLSFiles(configDir)
	if err != nil {
		return nil, err
	}
	for archivePath, sourcePath := range referencedTLS {
		contents, err := os.ReadFile(sourcePath)
		if err != nil {
			return nil, fmt.Errorf("read referenced TLS backup source %q: %w", archivePath, err)
		}
		files[archivePath] = contents
	}
	if len(files) == 0 {
		return nil, errors.New("backup has no files")
	}
	return files, nil
}

func sourceModTimes(configDir, dataDir string, includeData, includeSSL bool) (map[string]time.Time, error) {
	result := make(map[string]time.Time)
	dropinDir := ""
	if configDir != "" {
		dropinDir = filepath.Base(config.DropinDirectory(configDir))
	}
	if err := walkBackupSelection(configDir, "config", []string{"server.yml", "secrets.yml", dropinDir, "template"}, includeSSL, func(path, name string) error {
		info, err := os.Stat(path)
		if err != nil {
			return backupReadError(path, name, err)
		}
		result[name] = info.ModTime().UTC()
		return nil
	}); err != nil {
		return nil, fmt.Errorf("inspect config backup timestamps: %w", err)
	}
	if err := walkBackupSelection(dataDir, "data", []string{"assets", "db/server.db"}, includeData, func(path, name string) error {
		info, err := os.Stat(path)
		if err != nil {
			return backupReadError(path, name, err)
		}
		result[name] = info.ModTime().UTC()
		return nil
	}); err != nil {
		return nil, fmt.Errorf("inspect data backup timestamps: %w", err)
	}
	externalTLS, err := externalTLSFiles(configDir)
	if err != nil {
		return nil, err
	}
	for archivePath, sourcePath := range externalTLS {
		info, err := os.Stat(sourcePath)
		if err != nil {
			return nil, fmt.Errorf("inspect external TLS backup source %q: %w", archivePath, err)
		}
		result[archivePath] = info.ModTime().UTC()
	}
	referencedTLS, err := referencedTLSFiles(configDir)
	if err != nil {
		return nil, err
	}
	for archivePath, sourcePath := range referencedTLS {
		info, err := os.Stat(sourcePath)
		if err != nil {
			return nil, fmt.Errorf("inspect referenced TLS backup source %q: %w", archivePath, err)
		}
		result[archivePath] = info.ModTime().UTC()
	}
	return result, nil
}

func walkBackupSelection(root, prefix string, selected []string, includeAll bool, visit func(string, string) error) error {
	if root == "" {
		return nil
	}
	items := append([]string(nil), selected...)
	if includeAll && prefix == "data" {
		items = append(items, ".")
	}
	if prefix == "config" && includeAll {
		items = append(items, "ssl")
	}
	seen := make(map[string]struct{})
	for _, item := range items {
		if item == "" {
			continue
		}
		path := root
		if item != "." {
			path = filepath.Join(root, item)
		}
		if _, err := os.Lstat(path); os.IsNotExist(err) {
			continue
		} else if err != nil {
			return fmt.Errorf("inspect selected backup path %q: %w", path, err)
		}
		err := filepath.WalkDir(path, func(candidate string, entry os.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if entry.IsDir() {
				return nil
			}
			if entry.Type()&os.ModeSymlink != 0 {
				if includeAll && prefix == "data" {
					return nil
				}
				return fmt.Errorf("selected backup source %q is a symlink", candidate)
			}
			info, err := entry.Info()
			if err != nil {
				return err
			}
			if !info.Mode().IsRegular() {
				return fmt.Errorf("selected backup source %q is not a regular file", candidate)
			}
			rel, err := filepath.Rel(root, candidate)
			if err != nil {
				return err
			}
			name := filepath.ToSlash(filepath.Join(prefix, rel))
			if name == "data/db/server.db" && includeAll || name == "data/db/server.db-wal" || name == "data/db/server.db-shm" || name == "data/db/server.db-journal" {
				return nil
			}
			if _, ok := seen[name]; ok {
				return nil
			}
			seen[name] = struct{}{}
			return visit(candidate, name)
		})
		if err != nil {
			return err
		}
	}
	return nil
}

func backupReadError(path, name string, err error) error {
	owner := "unknown"
	mode := "unknown"
	if info, statErr := os.Stat(path); statErr == nil {
		mode = info.Mode().String()
		value := reflect.ValueOf(info.Sys())
		if value.IsValid() && value.Kind() == reflect.Pointer && !value.IsNil() {
			field := value.Elem().FieldByName("Uid")
			if field.IsValid() && field.CanUint() {
				owner = fmt.Sprint(field.Uint())
			}
		}
	}
	runningAs := "unknown"
	if current, currentErr := user.Current(); currentErr == nil {
		runningAs = current.Uid
	}
	return fmt.Errorf("read backup source %q: open %s: %v (owner %s, mode %s, running as %s)", name, path, err, owner, mode, runningAs)
}

func removeBackupPassword(contents []byte) ([]byte, error) {
	values := make(map[string]interface{})
	if err := yaml.Unmarshal(contents, &values); err != nil {
		return nil, err
	}
	server, ok := values["server"].(map[string]interface{})
	if !ok {
		return contents, nil
	}
	backupSettings, ok := server["backup"].(map[string]interface{})
	if !ok {
		return contents, nil
	}
	if _, exists := backupSettings["encryption_password"]; !exists {
		return contents, nil
	}
	delete(backupSettings, "encryption_password")
	if len(backupSettings) == 0 {
		delete(server, "backup")
	}
	if len(server) == 0 {
		delete(values, "server")
	}
	return yaml.Marshal(values)
}

func backupTempDirectory(cacheDir, outputPath string) (string, error) {
	if cacheDir == "" {
		cacheDir = filepath.Dir(outputPath)
		tempDir := filepath.Join(cacheDir, "tmp")
		if err := os.MkdirAll(tempDir, 0700); err != nil {
			return "", fmt.Errorf("create backup temporary directory %q: %w", tempDir, err)
		}
		return tempDir, nil
	}
	tempDir := filepath.Join(cacheDir, "tmp")
	info, err := os.Stat(tempDir)
	if err != nil {
		return "", fmt.Errorf("backup temporary directory %q is unavailable: %w", tempDir, err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("backup temporary path %q is not a directory", tempDir)
	}
	return tempDir, nil
}

func snapshotSQLite(ctx context.Context, dataDir, tempDir string) ([]byte, bool, error) {
	databasePath := filepath.Join(dataDir, "db", "server.db")
	info, err := os.Lstat(databasePath)
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("inspect SQLite database: %w", err)
	}
	if !info.Mode().IsRegular() {
		return nil, false, errors.New("SQLite database is not a regular file")
	}
	placeholder, err := os.CreateTemp(tempDir, ".anime-snapshot-*.db")
	if err != nil {
		return nil, false, fmt.Errorf("create SQLite snapshot in %q: %w", tempDir, err)
	}
	snapshotPath := placeholder.Name()
	if err := placeholder.Close(); err != nil {
		_ = os.Remove(snapshotPath)
		return nil, false, fmt.Errorf("close SQLite snapshot staging file: %w", err)
	}
	if err := os.Remove(snapshotPath); err != nil {
		return nil, false, fmt.Errorf("prepare SQLite snapshot staging file: %w", err)
	}
	defer func() { _ = os.Remove(snapshotPath) }()
	db, err := sql.Open("sqlite", databasePath)
	if err != nil {
		return nil, false, fmt.Errorf("open SQLite database for snapshot: %w", err)
	}
	db.SetMaxOpenConns(1)
	snapshotContext, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	if err := db.PingContext(snapshotContext); err != nil {
		_ = db.Close()
		return nil, false, fmt.Errorf("connect to SQLite database for snapshot: %w", err)
	}
	if _, err := db.ExecContext(snapshotContext, "VACUUM INTO ?", snapshotPath); err != nil {
		_ = db.Close()
		return nil, false, fmt.Errorf("create consistent SQLite snapshot: %w", err)
	}
	if err := db.Close(); err != nil {
		return nil, false, fmt.Errorf("close SQLite snapshot connection: %w", err)
	}
	contents, err := os.ReadFile(snapshotPath)
	if err != nil {
		return nil, false, fmt.Errorf("read SQLite snapshot: %w", err)
	}
	return contents, true, nil
}

func stageAndWriteArchive(tempDir, outputPath string, archive []byte) error {
	staged, err := os.CreateTemp(tempDir, ".anime-archive-*.tmp")
	if err != nil {
		return fmt.Errorf("stage backup archive in %q: %w", tempDir, err)
	}
	stagedPath := staged.Name()
	defer func() { _ = os.Remove(stagedPath) }()
	if err := staged.Chmod(0600); err != nil {
		_ = staged.Close()
		return fmt.Errorf("protect staged backup archive: %w", err)
	}
	if _, err := staged.Write(archive); err != nil {
		_ = staged.Close()
		return fmt.Errorf("write staged backup archive: %w", err)
	}
	if err := staged.Sync(); err != nil {
		_ = staged.Close()
		return fmt.Errorf("sync staged backup archive: %w", err)
	}
	if err := staged.Close(); err != nil {
		return fmt.Errorf("close staged backup archive: %w", err)
	}
	contents, err := os.ReadFile(stagedPath)
	if err != nil {
		return fmt.Errorf("read staged backup archive: %w", err)
	}
	return writeAtomic(outputPath, contents)
}

func tarGzip(files map[string][]byte, manifest []byte) ([]byte, error) {
	var buffer bytes.Buffer
	gz := gzip.NewWriter(&buffer)
	tarWriter := tar.NewWriter(gz)
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		body := files[name]
		header := &tar.Header{Name: name, Mode: 0600, Size: int64(len(body)), Typeflag: tar.TypeReg, ModTime: time.Now().UTC()}
		if err := tarWriter.WriteHeader(header); err != nil {
			return nil, err
		}
		if _, err := tarWriter.Write(body); err != nil {
			return nil, err
		}
	}
	if manifest != nil {
		header := &tar.Header{Name: "manifest.json", Mode: 0600, Size: int64(len(manifest)), Typeflag: tar.TypeReg, ModTime: time.Now().UTC()}
		if err := tarWriter.WriteHeader(header); err != nil {
			return nil, err
		}
		if _, err := tarWriter.Write(manifest); err != nil {
			return nil, err
		}
	}
	if err := tarWriter.Close(); err != nil {
		return nil, err
	}
	if err := gz.Close(); err != nil {
		return nil, err
	}
	return buffer.Bytes(), nil
}

func encryptArchive(archive []byte, password string) ([]byte, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return nil, fmt.Errorf("generate backup salt: %w", err)
	}
	key := argon2.IDKey([]byte(password), salt, 3, 64*1024, 4, 32)
	defer wipe(key)
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, fmt.Errorf("generate backup nonce: %w", err)
	}
	header := []byte(encryptedMagic)
	sealed := aead.Seal(nil, nonce, archive, append(append([]byte(nil), header...), salt...))
	result := make([]byte, 0, len(header)+len(salt)+len(nonce)+len(sealed))
	result = append(result, header...)
	result = append(result, salt...)
	result = append(result, nonce...)
	result = append(result, sealed...)
	return result, nil
}

func decryptArchive(encrypted []byte, password string) ([]byte, error) {
	headerSize, saltSize, nonceSize := len(encryptedMagic), 16, 12
	if len(encrypted) < headerSize+saltSize+nonceSize || string(encrypted[:headerSize]) != encryptedMagic {
		return nil, errors.New("invalid encrypted backup format")
	}
	if password == "" {
		return nil, errors.New("backup password is required")
	}
	salt := encrypted[headerSize : headerSize+saltSize]
	nonce := encrypted[headerSize+saltSize : headerSize+saltSize+nonceSize]
	ciphertext := encrypted[headerSize+saltSize+nonceSize:]
	key := argon2.IDKey([]byte(password), salt, 3, 64*1024, 4, 32)
	defer wipe(key)
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	plain, err := aead.Open(nil, nonce, ciphertext, append(append([]byte(nil), []byte(encryptedMagic)...), salt...))
	if err != nil {
		return nil, errors.New("backup password is invalid or archive is corrupted")
	}
	return plain, nil
}

func wipe(value []byte) {
	for index := range value {
		value[index] = 0
	}
}

func writeAtomic(path string, contents []byte) error {
	directory := filepath.Dir(path)
	if err := os.MkdirAll(directory, 0700); err != nil {
		return fmt.Errorf("create backup directory: %w", err)
	}
	temp, err := os.CreateTemp(directory, ".anime-backup-*")
	if err != nil {
		return fmt.Errorf("create backup staging file: %w", err)
	}
	tempPath := temp.Name()
	defer func() { _ = os.Remove(tempPath) }()
	if err := temp.Chmod(0600); err != nil {
		_ = temp.Close()
		return err
	}
	if _, err := io.Copy(temp, bytes.NewReader(contents)); err != nil {
		_ = temp.Close()
		return fmt.Errorf("write backup: %w", err)
	}
	if err := temp.Sync(); err != nil {
		_ = temp.Close()
		return fmt.Errorf("sync backup: %w", err)
	}
	if err := temp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tempPath, path); err != nil {
		return fmt.Errorf("publish backup: %w", err)
	}
	return nil
}
