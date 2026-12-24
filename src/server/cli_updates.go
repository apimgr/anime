package server

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/apimgr/anime/src/logging"

	"github.com/apimgr/anime/src/paths"
)

type cliVersion struct {
	Version string `json:"version"`
	SHA256  string `json:"sha256"`
}

type autodiscoverResponse struct {
	Name  string `json:"name"`
	Onion string `json:"onion,omitempty"`
	I2P   string `json:"i2p,omitempty"`
	API   struct {
		CurrentVersion string `json:"current_version"`
	} `json:"api"`
	Server struct {
		Version    string `json:"version"`
		APIVersion string `json:"api_version"`
	} `json:"server"`
	CLIVersions   map[string]cliVersion `json:"cli_versions"`
	CLIMinVersion string                `json:"cli_min_version,omitempty"`
}

type cliUpdateCache struct {
	mu          sync.Mutex
	expires     time.Time
	fingerprint string
	versions    map[string]cliVersion
}

var cliPlatforms = [][2]string{
	{"linux", "amd64"}, {"linux", "arm64"}, {"darwin", "amd64"}, {"darwin", "arm64"},
	{"windows", "amd64"}, {"windows", "arm64"}, {"freebsd", "amd64"}, {"freebsd", "arm64"},
}

func (s *Server) handleAutodiscover(w http.ResponseWriter, r *http.Request) {
	versions, err := s.getCLIVersions()
	if err != nil {
		writeProblem(w, http.StatusServiceUnavailable, "client update metadata is temporarily unavailable")
		return
	}
	response := autodiscoverResponse{Name: "anime", CLIVersions: versions}
	response.API.CurrentVersion = "v1"
	response.Server.Version = Version
	response.Server.APIVersion = "v1"
	if s.cfg != nil {
		response.CLIMinVersion = strings.TrimSpace(s.cfg.Server.Update.CLIMinVersion)
		if s.cfg.Server.Tor.Expose && s.torManager != nil {
			response.Onion = s.torManager.OnionAddress()
		}
		if s.cfg.Server.I2P.Expose && s.i2pManager != nil {
			response.I2P = s.i2pManager.Status().Hostname
		}
	}
	w.Header().Set("Cache-Control", "public, max-age=300")
	respondJSON(w, http.StatusOK, response)
}

func (s *Server) handleCLIBinary(w http.ResponseWriter, r *http.Request) {
	if s.cfg != nil && s.cfg.CLI.BinaryDownload.RequireAuth {
		if _, ok := s.mcpOwnerIdentity(r); !ok {
			_ = logging.RecordAudit(logging.AuditRecord{Event: "cli.binary_authentication_failed", Category: "authentication", Severity: "warn", Actor: logging.AuditActor{Type: "anonymous", IP: resolvedClientIP(r)}, Details: map[string]any{"artifact": filepath.Base(r.URL.Path)}, Result: "failure", UserAgent: r.UserAgent()})
			w.Header().Set("WWW-Authenticate", `Bearer realm="anime"`)
			writeProblem(w, http.StatusUnauthorized, "a valid Bearer token is required")
			return
		}
	}
	assetName := strings.TrimPrefix(r.URL.Path, "/api/v1/cli/binaries/")
	if _, _, ok := parseCLIBinaryName(assetName); !ok {
		s.renderStatusError(w, r, http.StatusNotFound)
		return
	}
	directory := s.cliBinaryDirectory()
	path := filepath.Join(directory, assetName)
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		s.renderStatusError(w, r, http.StatusNotFound)
		return
	}
	versions, err := s.getCLIVersions()
	if err != nil {
		s.renderStatusError(w, r, http.StatusServiceUnavailable)
		return
	}
	platform := strings.TrimPrefix(strings.TrimSuffix(assetName, ".exe"), "anime-cli-")
	if _, ok := versions[platform]; !ok {
		s.renderStatusError(w, r, http.StatusNotFound)
		return
	}
	w.Header().Set("Cache-Control", "public, max-age=300")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", assetName))
	http.ServeFile(w, r, path)
}

func (s *Server) getCLIVersions() (map[string]cliVersion, error) {
	cache := s.cliUpdates
	if cache == nil {
		cache = &cliUpdateCache{}
		s.cliUpdates = cache
	}
	cache.mu.Lock()
	defer cache.mu.Unlock()
	directory := s.cliBinaryDirectory()
	fingerprint, err := cliDirectoryFingerprint(directory)
	if err != nil {
		return nil, err
	}
	if time.Now().Before(cache.expires) && cache.versions != nil && cache.fingerprint == fingerprint {
		return cache.versions, nil
	}
	versions, err := s.readCLIVersions(directory)
	if err != nil {
		return nil, err
	}
	cache.versions = versions
	cache.fingerprint = fingerprint
	cache.expires = time.Now().Add(5 * time.Minute)
	return versions, nil
}

func (s *Server) cliBinaryDirectory() string {
	dataDir := ""
	if s.cfg != nil {
		dataDir = strings.TrimSpace(s.cfg.DataDir)
		configured := strings.TrimSpace(s.cfg.CLI.BinaryDownload.Dir)
		if configured != "" {
			if dataDir == "" {
				dataDir = paths.ResolveDefaultDirectories("anime").Data
			}
			return strings.ReplaceAll(configured, "{data_dir}", dataDir)
		}
	}
	if dataDir == "" {
		dataDir = paths.ResolveDefaultDirectories("anime").Data
	}
	return filepath.Join(dataDir, "cli")
}

func (s *Server) readCLIVersions(directory string) (map[string]cliVersion, error) {
	versions := make(map[string]cliVersion)
	versionData, err := os.ReadFile(filepath.Join(directory, "version.txt"))
	if os.IsNotExist(err) {
		return versions, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read CLI version metadata: %w", err)
	}
	version := strings.TrimSpace(string(versionData))
	if version == "" {
		return versions, nil
	}
	checksumData, err := os.ReadFile(filepath.Join(directory, "sha256.txt"))
	if os.IsNotExist(err) {
		return versions, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read CLI checksum metadata: %w", err)
	}
	checksums := parseCLIChecksums(string(checksumData))
	for _, platform := range cliPlatforms {
		name := cliBinaryName(platform[0], platform[1])
		path := filepath.Join(directory, name)
		info, err := os.Lstat(path)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		file, err := os.Open(path)
		if err != nil {
			continue
		}
		hasher := sha256.New()
		_, copyErr := io.Copy(hasher, file)
		closeErr := file.Close()
		if copyErr != nil || closeErr != nil {
			log.Printf("WARN: unable to verify CLI binary %s", name)
			continue
		}
		actual := hex.EncodeToString(hasher.Sum(nil))
		if expected := checksums[name]; expected != "" && strings.EqualFold(actual, expected) {
			versions[platform[0]+"-"+platform[1]] = cliVersion{Version: version, SHA256: actual}
		} else {
			log.Printf("WARN: CLI binary %s is missing a matching SHA-256 entry", name)
		}
	}
	return versions, nil
}

func cliDirectoryFingerprint(directory string) (string, error) {
	entries, err := os.ReadDir(directory)
	if os.IsNotExist(err) {
		return "missing", nil
	}
	if err != nil {
		return "", fmt.Errorf("read CLI binary directory: %w", err)
	}
	var fingerprint strings.Builder
	for _, entry := range entries {
		name := entry.Name()
		if name != "version.txt" && name != "sha256.txt" {
			if _, _, ok := parseCLIBinaryName(name); !ok {
				continue
			}
		}
		info, err := entry.Info()
		if err != nil {
			return "", fmt.Errorf("inspect CLI metadata %s: %w", name, err)
		}
		fmt.Fprintf(&fingerprint, "%s:%d:%d:%d", name, info.Size(), info.ModTime().UnixNano(), info.Mode())
		if name == "version.txt" || name == "sha256.txt" {
			contents, err := os.ReadFile(filepath.Join(directory, name))
			if err != nil {
				return "", fmt.Errorf("read CLI metadata %s: %w", name, err)
			}
			digest := sha256.Sum256(contents)
			fmt.Fprintf(&fingerprint, ":%x", digest)
		}
		fingerprint.WriteByte('\n')
	}
	return fingerprint.String(), nil
}

func parseCLIChecksums(contents string) map[string]string {
	checksums := make(map[string]string)
	for _, line := range strings.Split(contents, "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 || len(fields[0]) != sha256.Size*2 {
			continue
		}
		if _, err := hex.DecodeString(fields[0]); err != nil {
			continue
		}
		checksums[filepath.Base(fields[1])] = strings.ToLower(fields[0])
	}
	return checksums
}

func cliBinaryName(goos, goarch string) string {
	name := fmt.Sprintf("anime-cli-%s-%s", goos, goarch)
	if goos == "windows" {
		name += ".exe"
	}
	return name
}

func parseCLIBinaryName(name string) (string, string, bool) {
	for _, platform := range cliPlatforms {
		if cliBinaryName(platform[0], platform[1]) == name {
			return platform[0], platform[1], true
		}
	}
	return "", "", false
}
