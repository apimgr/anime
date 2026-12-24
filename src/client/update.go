package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/apimgr/anime/src/updater"
)

const maxCLIUpdateSize = 512 << 20

type cliUpdate struct {
	Version string `json:"version"`
	SHA256  string `json:"sha256"`
	Forced  bool   `json:"-"`
	Minimum string `json:"-"`
}

type cliDiscovery struct {
	Name          string               `json:"name"`
	CLIVersions   map[string]cliUpdate `json:"cli_versions"`
	CLIMinVersion string               `json:"cli_min_version"`
}

func checkCLIUpdate(serverURL, timeout, lang string) (*cliUpdate, error) {
	requestURL, err := endpointURL(serverURL, "/api/autodiscover", lang)
	if err != nil {
		return nil, err
	}
	duration, err := time.ParseDuration(timeout)
	if err != nil || duration <= 0 {
		return nil, cliError(lang, "positive_duration", map[string]string{"field": "server.timeout"})
	}
	request, err := http.NewRequest(http.MethodGet, requestURL, nil)
	if err != nil {
		return nil, cliError(lang, "operation_failed", map[string]string{"operation": "create update discovery request", "error": err.Error()})
	}
	request.Header.Set("Accept", "application/json")
	request.Header.Set("Accept-Language", lang)
	request.Header.Set("User-Agent", projectName+"-cli/"+Version)
	response, err := (&http.Client{Timeout: duration}).Do(request)
	if err != nil {
		return nil, cliError(lang, "operation_failed", map[string]string{"operation": "discover CLI updates", "error": err.Error()})
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		return nil, cliError(lang, "http_status", map[string]string{"status": strconv.Itoa(response.StatusCode)})
	}
	var envelope struct {
		OK   bool            `json:"ok"`
		Data json.RawMessage `json:"data"`
		Name string          `json:"name"`
	}
	limited := io.LimitReader(response.Body, 1<<20)
	body, err := io.ReadAll(limited)
	if err != nil {
		return nil, cliError(lang, "operation_failed", map[string]string{"operation": "read update discovery", "error": err.Error()})
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		return nil, cliError(lang, "operation_failed", map[string]string{"operation": "decode update discovery", "error": err.Error()})
	}
	data := body
	if len(envelope.Data) != 0 && string(envelope.Data) != "null" {
		if !envelope.OK {
			return nil, cliError(lang, "update_discovery_failed", nil)
		}
		data = envelope.Data
	}
	var discovery cliDiscovery
	if err := json.Unmarshal(data, &discovery); err != nil {
		return nil, cliError(lang, "operation_failed", map[string]string{"operation": "decode update metadata", "error": err.Error()})
	}
	if envelope.OK && discovery.Name != projectName {
		return nil, cliError(lang, "server_url", map[string]string{"url": serverURL})
	}
	if !envelope.OK && envelope.Name != projectName && discovery.Name != projectName {
		return nil, cliError(lang, "server_url", map[string]string{"url": serverURL})
	}
	platform := runtime.GOOS + "-" + runtime.GOARCH
	update, available := discovery.CLIVersions[platform]
	forced := discovery.CLIMinVersion != "" && compareCLIVersions(Version, discovery.CLIMinVersion) < 0
	if forced {
		if !available || compareCLIVersions(update.Version, discovery.CLIMinVersion) < 0 {
			return nil, forcedCLIUpdateError(discovery.CLIMinVersion, lang)
		}
	}
	if !available || update.Version == "" || update.SHA256 == "" || compareCLIVersions(Version, update.Version) >= 0 {
		if forced {
			return nil, forcedCLIUpdateError(discovery.CLIMinVersion, lang)
		}
		return nil, nil
	}
	if len(update.SHA256) != sha256.Size*2 {
		return nil, cliError(lang, "update_checksum_metadata", nil)
	}
	if _, err := hex.DecodeString(update.SHA256); err != nil {
		return nil, cliError(lang, "update_checksum_metadata", nil)
	}
	update.Forced = forced
	update.Minimum = discovery.CLIMinVersion
	return &update, nil
}

func stripCLIUpdateYes(args []string) []string {
	filtered := make([]string, 0, len(args))
	for index := 0; index < len(args); index++ {
		arg := args[index]
		if arg == "--update" || arg == "-update" {
			if index+1 < len(args) && args[index+1] == "yes" {
				index++
				continue
			}
		}
		if arg == "--update=yes" || arg == "-update=yes" {
			continue
		}
		filtered = append(filtered, arg)
	}
	return filtered
}

func forcedCLIUpdateError(minVersion string, languages ...string) error {
	language := cliLanguageOrDefault(languages)
	return cliError(language, "update_too_old", map[string]string{"version": minVersion, "command": projectName + "-cli --update yes"})
}

func installCLIUpdate(serverURL, timeout, lang, token string, update cliUpdate) error {
	base, err := url.Parse(serverURL)
	if err != nil || base.Scheme != "https" || base.Host == "" || base.User != nil || base.Fragment != "" {
		return cliError(lang, "update_https_required", nil)
	}
	assetName := fmt.Sprintf("%s-cli-%s-%s", projectName, runtime.GOOS, runtime.GOARCH)
	if runtime.GOOS == "windows" {
		assetName += ".exe"
	}
	requestURL, err := endpointURL(serverURL, "/api/v1/cli/binaries/"+assetName, lang)
	if err != nil {
		return err
	}
	duration, err := time.ParseDuration(timeout)
	if err != nil || duration <= 0 {
		return cliError(lang, "positive_duration", map[string]string{"field": "server.timeout"})
	}
	ctx, cancel := context.WithTimeout(context.Background(), duration)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, requestURL, nil)
	if err != nil {
		return cliError(lang, "operation_failed", map[string]string{"operation": "create CLI update download request", "error": err.Error()})
	}
	request.Header.Set("Accept-Language", lang)
	request.Header.Set("User-Agent", projectName+"-cli/"+Version)
	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	response, err := (&http.Client{Timeout: duration}).Do(request)
	if err != nil {
		return cliError(lang, "operation_failed", map[string]string{"operation": "download CLI update", "error": err.Error()})
	}
	defer func() { _ = response.Body.Close() }()
	if response.Request == nil || response.Request.URL.Scheme != "https" {
		return cliError(lang, "update_https_redirect", nil)
	}
	if response.StatusCode != http.StatusOK {
		return cliError(lang, "http_status", map[string]string{"status": strconv.Itoa(response.StatusCode)})
	}
	tempRoot := filepath.Join(os.TempDir(), "apimgr", "anime")
	if err := os.MkdirAll(tempRoot, 0700); err != nil {
		return cliError(lang, "operation_failed", map[string]string{"operation": "create CLI update temporary directory", "error": err.Error()})
	}
	if err := os.Chmod(tempRoot, 0700); err != nil {
		return cliError(lang, "operation_failed", map[string]string{"operation": "secure CLI update temporary directory", "error": err.Error()})
	}
	tempDir, err := os.MkdirTemp(tempRoot, "anime-")
	if err != nil {
		return cliError(lang, "operation_failed", map[string]string{"operation": "create CLI update temporary directory", "error": err.Error()})
	}
	defer func() { _ = os.RemoveAll(tempDir) }()
	tempPath := filepath.Join(tempDir, "cli.update.tmp")
	file, err := os.OpenFile(tempPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return cliError(lang, "operation_failed", map[string]string{"operation": "create CLI update file", "error": err.Error()})
	}
	_, copyErr := io.Copy(file, io.LimitReader(response.Body, maxCLIUpdateSize+1))
	closeErr := file.Close()
	if copyErr != nil {
		return cliError(lang, "operation_failed", map[string]string{"operation": "write CLI update file", "error": copyErr.Error()})
	}
	if closeErr != nil {
		return cliError(lang, "operation_failed", map[string]string{"operation": "close CLI update file", "error": closeErr.Error()})
	}
	info, err := os.Stat(tempPath)
	if err != nil {
		return cliError(lang, "operation_failed", map[string]string{"operation": "inspect CLI update file", "error": err.Error()})
	}
	if info.Size() > maxCLIUpdateSize {
		return cliError(lang, "update_size_limit", nil)
	}
	if err := updater.VerifyChecksum(tempPath, update.SHA256); err != nil {
		return cliError(lang, "update_checksum_invalid", map[string]string{"version": update.Version, "platform": runtime.GOOS + "-" + runtime.GOARCH})
	}
	executable, err := os.Executable()
	if err != nil {
		return cliError(lang, "operation_failed", map[string]string{"operation": "locate CLI executable", "error": err.Error()})
	}
	executable, err = filepath.EvalSymlinks(executable)
	if err != nil {
		return cliError(lang, "operation_failed", map[string]string{"operation": "resolve CLI executable", "error": err.Error()})
	}
	if err := replaceCLIExecutable(executable, tempPath, lang); err != nil {
		return cliError(lang, "update_replace_failed", map[string]string{"path": executable, "error": err.Error()})
	}
	return nil
}

func confirmCLIUpdate(out io.Writer, version, lang string) (bool, error) {
	if _, err := fmt.Fprint(out, cliTextFormat(lang, "update_prompt", map[string]string{"version": version})); err != nil {
		return false, err
	}
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil && len(line) == 0 {
		return false, err
	}
	answer := strings.ToLower(strings.TrimSpace(line))
	if answer == cliText(lang, "update_yes") || answer == cliText(lang, "update_yes_long") {
		return true, nil
	}
	return false, nil
}

func compareCLIVersions(left, right string) int {
	left = strings.TrimPrefix(strings.TrimSpace(left), "v")
	right = strings.TrimPrefix(strings.TrimSpace(right), "v")
	leftCore, leftPre, leftHasPre := strings.Cut(left, "-")
	rightCore, rightPre, rightHasPre := strings.Cut(right, "-")
	leftParts, rightParts := strings.Split(leftCore, "."), strings.Split(rightCore, ".")
	if _, err := strconv.ParseUint(leftParts[0], 10, 64); err != nil {
		if _, rightErr := strconv.ParseUint(rightParts[0], 10, 64); rightErr == nil {
			return -1
		}
	}
	if _, err := strconv.ParseUint(rightParts[0], 10, 64); err != nil {
		if _, leftErr := strconv.ParseUint(leftParts[0], 10, 64); leftErr == nil {
			return 1
		}
	}
	for index := 0; index < len(leftParts) || index < len(rightParts); index++ {
		leftPart, rightPart := "0", "0"
		if index < len(leftParts) {
			leftPart = leftParts[index]
		}
		if index < len(rightParts) {
			rightPart = rightParts[index]
		}
		leftValue, leftErr := strconv.ParseUint(leftPart, 10, 64)
		rightValue, rightErr := strconv.ParseUint(rightPart, 10, 64)
		if leftErr != nil || rightErr != nil {
			if comparison := strings.Compare(leftPart, rightPart); comparison != 0 {
				return comparison
			}
			continue
		}
		if leftValue < rightValue {
			return -1
		}
		if leftValue > rightValue {
			return 1
		}
	}
	if leftHasPre != rightHasPre {
		if leftHasPre {
			return -1
		}
		return 1
	}
	leftIDs, rightIDs := strings.Split(leftPre, "."), strings.Split(rightPre, ".")
	for index := 0; index < len(leftIDs) || index < len(rightIDs); index++ {
		if index >= len(leftIDs) {
			return -1
		}
		if index >= len(rightIDs) {
			return 1
		}
		leftID, rightID := leftIDs[index], rightIDs[index]
		leftValue, leftErr := strconv.ParseUint(leftID, 10, 64)
		rightValue, rightErr := strconv.ParseUint(rightID, 10, 64)
		if leftErr == nil && rightErr == nil {
			if leftValue < rightValue {
				return -1
			}
			if leftValue > rightValue {
				return 1
			}
			continue
		}
		if leftErr == nil {
			return -1
		}
		if rightErr == nil {
			return 1
		}
		if comparison := strings.Compare(leftID, rightID); comparison != 0 {
			return comparison
		}
	}
	return 0
}

func endpointURL(serverURL, path string, languages ...string) (string, error) {
	language := cliLanguageOrDefault(languages)
	base, err := url.Parse(serverURL)
	if err != nil || (base.Scheme != "https" && base.Scheme != "http") || base.Host == "" || base.User != nil || base.Fragment != "" {
		return "", cliError(language, "server_url", nil)
	}
	base.Path = strings.TrimRight(base.Path, "/") + path
	base.RawQuery = ""
	return base.String(), nil
}
