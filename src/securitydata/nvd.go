package securitydata

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const maxNVDFeedBytes = 2 << 30

type nvdRecord struct {
	CVE json.RawMessage `json:"cve"`
}

type nvdMeta struct {
	SHA256 string `json:"sha256"`
}

// NVDFailure carries the source outcome used by health reporting.
type NVDFailure struct {
	Class string
	Err   error
}

func (e *NVDFailure) Error() string { return e.Err.Error() }

func (e *NVDFailure) Unwrap() error { return e.Err }

func nvdFailure(class, message string, args ...any) error {
	return &NVDFailure{Class: class, Err: fmt.Errorf(message, args...)}
}

// UpdateNVD downloads and validates the NVD JSON 2.0 data feeds.
func UpdateNVD(ctx context.Context, directory, endpoint string, client *http.Client, now time.Time) error {
	if client == nil {
		client = &http.Client{Timeout: 5 * time.Minute, CheckRedirect: func(request *http.Request, previous []*http.Request) error {
			if len(previous) >= 5 || request.URL.Scheme != "https" || request.URL.User != nil {
				return errors.New("unsafe NVD feed redirect")
			}
			return nil
		}}
	}
	base, err := url.Parse(strings.TrimRight(endpoint, "/"))
	if err != nil || base.Scheme != "https" || base.Hostname() == "" || base.User != nil || base.RawQuery != "" || base.Fragment != "" {
		return errors.New("NVD feed source must use HTTPS")
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	now = now.UTC().Truncate(time.Second)
	feedDir := filepath.Join(directory, "feeds")
	if err := os.MkdirAll(feedDir, 0700); err != nil {
		return fmt.Errorf("create NVD feed directory %q: %w", feedDir, err)
	}

	last, _ := readTimestamp(filepath.Join(directory, ".last_updated"))
	names := make([]string, 0, now.Year()-2000)
	for year := 2002; year <= now.Year(); year++ {
		names = append(names, fmt.Sprint(year))
	}
	names = append(names, "modified")
	changed := false
	fullRebuild := last.IsZero() || now.Sub(last) > 7*24*time.Hour
	if _, err := os.Stat(filepath.Join(directory, "nvd.json")); err != nil {
		if !os.IsNotExist(err) {
			return fmt.Errorf("inspect existing NVD database: %w", err)
		}
		fullRebuild = true
	}
	for _, name := range names {
		if name != "modified" && !last.IsZero() && now.Sub(last) <= 7*24*time.Hour {
			continue
		}
		if name == "modified" && !last.IsZero() && now.Sub(last) <= 7*24*time.Hour {
			meta, metaErr := getNVDMeta(ctx, client, base, name)
			if metaErr != nil {
				return metaErr
			}
			applied, readErr := os.ReadFile(filepath.Join(feedDir, name+".sha256"))
			if readErr == nil && strings.TrimSpace(string(applied)) == meta.SHA256 {
				continue
			}
			if err := downloadNVDFeed(ctx, client, base, feedDir, name, meta); err != nil {
				return err
			}
			changed = true
			continue
		}
		meta, metaErr := getNVDMeta(ctx, client, base, name)
		if metaErr != nil {
			return metaErr
		}
		applied, readErr := os.ReadFile(filepath.Join(feedDir, name+".sha256"))
		feedPath := filepath.Join(feedDir, "nvdcve-2.0-"+name+".json")
		_, feedErr := os.Stat(feedPath)
		if readErr == nil && feedErr == nil && strings.TrimSpace(string(applied)) == meta.SHA256 {
			continue
		}
		if err := downloadNVDFeed(ctx, client, base, feedDir, name, meta); err != nil {
			return err
		}
		changed = true
		if name != "modified" {
			fullRebuild = true
		}
	}
	if !changed && !fullRebuild && !last.IsZero() && now.Sub(last) <= 7*24*time.Hour {
		if err := atomicCopyFile(filepath.Join(directory, "nvd.json")); err != nil {
			return err
		}
		return atomicDataFiles(directory, map[string][]byte{".last_updated": []byte(now.Format(time.RFC3339) + "\n")})
	}

	modifiedRecords := make(map[string]json.RawMessage)
	invalidCount := 0
	firstInvalid := ""
	modifiedPath := filepath.Join(feedDir, "nvdcve-2.0-modified.json")
	modifiedCount, invalid, first, err := readNVDFeed(modifiedPath, func(id string, raw json.RawMessage) error {
		modifiedRecords[id] = append(json.RawMessage(nil), raw...)
		return nil
	})
	if err != nil {
		return err
	}
	invalidCount += invalid
	if firstInvalid == "" {
		firstInvalid = first
	}
	if modifiedCount == 0 {
		return nvdFailure("TRANSIENT", "NVD feed %q contains no valid records", "modified")
	}

	mergedPath := filepath.Join(directory, "nvd.json")
	temp, err := os.CreateTemp(directory, ".nvd.json-*.tmp")
	if err != nil {
		return fmt.Errorf("stage merged NVD database: %w", err)
	}
	tempPath := temp.Name()
	defer func() { _ = os.Remove(tempPath) }()
	if err := temp.Chmod(0600); err != nil {
		_ = temp.Close()
		return err
	}
	array, err := newJSONArrayWriter(temp)
	if err != nil {
		_ = temp.Close()
		return fmt.Errorf("start merged NVD database: %w", err)
	}
	count := 0
	if fullRebuild {
		seen := make(map[string]struct{})
		for _, name := range names[:len(names)-1] {
			path := filepath.Join(feedDir, "nvdcve-2.0-"+name+".json")
			valid, invalid, first, err := readNVDFeed(path, func(id string, raw json.RawMessage) error {
				if _, exists := modifiedRecords[id]; exists {
					return nil
				}
				if _, exists := seen[id]; exists {
					return nil
				}
				seen[id] = struct{}{}
				if err := array.Write(raw); err != nil {
					return err
				}
				count++
				return nil
			})
			if err != nil {
				return err
			}
			invalidCount += invalid
			if firstInvalid == "" {
				firstInvalid = first
			}
			if valid == 0 {
				return nvdFailure("TRANSIENT", "NVD feed %q contains no valid records", name)
			}
		}
	} else {
		if err := streamNVDArray(mergedPath, func(raw json.RawMessage) error {
			id := recordID(raw)
			if _, replaced := modifiedRecords[id]; replaced {
				return nil
			}
			if err := array.Write(raw); err != nil {
				return err
			}
			count++
			return nil
		}); err != nil {
			return nvdFailure("TRANSIENT", "read existing NVD database: %v", err)
		}
	}
	for _, raw := range modifiedRecords {
		if err := array.Write(raw); err != nil {
			return fmt.Errorf("write merged NVD record: %w", err)
		}
		count++
	}
	if err := array.Close(); err != nil {
		return fmt.Errorf("finish merged NVD database: %w", err)
	}
	if count == 0 {
		return nvdFailure("TRANSIENT", "NVD update produced no valid CVE records")
	}
	if err := temp.Sync(); err != nil {
		_ = temp.Close()
		return fmt.Errorf("sync merged NVD database: %w", err)
	}
	if err := temp.Close(); err != nil {
		return fmt.Errorf("close merged NVD database: %w", err)
	}
	if err := os.Rename(tempPath, mergedPath); err != nil {
		return fmt.Errorf("replace NVD database: %w", err)
	}
	if invalidCount > 0 {
		log.Printf("WARN skipped %d invalid NVD CVE records; first CVE id %q", invalidCount, firstInvalid)
	}
	if err := atomicDataFiles(directory, map[string][]byte{".last_updated": []byte(now.Format(time.RFC3339) + "\n")}); err != nil {
		return err
	}
	return nil
}

type jsonArrayWriter struct {
	writer io.Writer
	first  bool
}

func newJSONArrayWriter(writer io.Writer) (*jsonArrayWriter, error) {
	if _, err := io.WriteString(writer, "["); err != nil {
		return nil, err
	}
	return &jsonArrayWriter{writer: writer, first: true}, nil
}

func (w *jsonArrayWriter) Write(raw []byte) error {
	if !w.first {
		if _, err := io.WriteString(w.writer, ","); err != nil {
			return err
		}
	}
	if _, err := w.writer.Write(raw); err != nil {
		return err
	}
	w.first = false
	return nil
}

func (w *jsonArrayWriter) Close() error {
	_, err := io.WriteString(w.writer, "]\n")
	return err
}

func readNVDFeed(path string, visit func(string, json.RawMessage) error) (valid int, invalid int, firstInvalid string, resultErr error) {
	file, err := os.Open(path)
	if err != nil {
		return 0, 0, "", fmt.Errorf("open verified NVD feed %q: %w", path, err)
	}
	defer func() {
		if closeErr := file.Close(); closeErr != nil && resultErr == nil {
			resultErr = fmt.Errorf("close verified NVD feed %q: %w", path, closeErr)
		}
	}()
	decoder := json.NewDecoder(file)
	token, err := decoder.Token()
	if err != nil || token != json.Delim('{') {
		return 0, 0, "", nvdFailure("TRANSIENT", "parse verified NVD feed %q: invalid object", path)
	}
	valid, invalid = 0, 0
	firstInvalid = ""
	found := false
	for decoder.More() {
		keyToken, err := decoder.Token()
		if err != nil {
			return valid, invalid, firstInvalid, nvdFailure("TRANSIENT", "parse verified NVD feed %q: %v", path, err)
		}
		key, ok := keyToken.(string)
		if !ok {
			return valid, invalid, firstInvalid, nvdFailure("TRANSIENT", "parse verified NVD feed %q: invalid key", path)
		}
		if key != "vulnerabilities" {
			var ignored json.RawMessage
			if err := decoder.Decode(&ignored); err != nil {
				return valid, invalid, firstInvalid, nvdFailure("TRANSIENT", "parse verified NVD feed %q: %v", path, err)
			}
			continue
		}
		found = true
		token, err = decoder.Token()
		if err != nil || token != json.Delim('[') {
			return valid, invalid, firstInvalid, nvdFailure("TRANSIENT", "parse verified NVD feed %q: vulnerabilities is not an array", path)
		}
		for decoder.More() {
			var item nvdRecord
			if err := decoder.Decode(&item); err != nil {
				return valid, invalid, firstInvalid, nvdFailure("TRANSIENT", "parse verified NVD feed %q: %v", path, err)
			}
			id, ok := validateNVDRecord(item.CVE)
			if !ok {
				invalid++
				if firstInvalid == "" {
					firstInvalid = recordID(item.CVE)
				}
				continue
			}
			valid++
			if err := visit(id, item.CVE); err != nil {
				return valid, invalid, firstInvalid, err
			}
		}
		if _, err := decoder.Token(); err != nil {
			return valid, invalid, firstInvalid, nvdFailure("TRANSIENT", "parse verified NVD feed %q: %v", path, err)
		}
	}
	if token, err := decoder.Token(); err != nil || token != json.Delim('}') || !found {
		return valid, invalid, firstInvalid, nvdFailure("TRANSIENT", "parse verified NVD feed %q: missing vulnerabilities array", path)
	}
	var trailing json.RawMessage
	if err := decoder.Decode(&trailing); err != io.EOF {
		return valid, invalid, firstInvalid, nvdFailure("TRANSIENT", "parse verified NVD feed %q: trailing data", path)
	}
	return valid, invalid, firstInvalid, nil
}

func streamNVDArray(path string, visit func(json.RawMessage) error) (resultErr error) {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := file.Close(); closeErr != nil && resultErr == nil {
			resultErr = fmt.Errorf("close NVD database: %w", closeErr)
		}
	}()
	decoder := json.NewDecoder(file)
	token, err := decoder.Token()
	if err != nil || token != json.Delim('[') {
		return errors.New("NVD database is not a JSON array")
	}
	for decoder.More() {
		var raw json.RawMessage
		if err := decoder.Decode(&raw); err != nil {
			return err
		}
		if err := visit(raw); err != nil {
			return err
		}
	}
	token, err = decoder.Token()
	if err != nil {
		return err
	}
	if token != json.Delim(']') {
		return errors.New("NVD database is missing its closing array")
	}
	var trailing json.RawMessage
	if err := decoder.Decode(&trailing); err != io.EOF {
		return errors.New("NVD database contains trailing data")
	}
	return nil
}

func atomicCopyFile(path string) (resultErr error) {
	source, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("read existing NVD database: %w", err)
	}
	defer func() {
		if closeErr := source.Close(); closeErr != nil && resultErr == nil {
			resultErr = fmt.Errorf("close existing NVD database: %w", closeErr)
		}
	}()
	temp, err := os.CreateTemp(filepath.Dir(path), ".nvd.json-*.tmp")
	if err != nil {
		return fmt.Errorf("stage existing NVD database: %w", err)
	}
	defer func() { _ = os.Remove(temp.Name()) }()
	if err := temp.Chmod(0600); err != nil {
		_ = temp.Close()
		return err
	}
	if _, err := io.Copy(temp, source); err != nil {
		_ = temp.Close()
		return err
	}
	if err := temp.Sync(); err != nil {
		_ = temp.Close()
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	if err := os.Rename(temp.Name(), path); err != nil {
		return fmt.Errorf("replace NVD database: %w", err)
	}
	return nil
}

func getNVDMeta(ctx context.Context, client *http.Client, base *url.URL, name string) (nvdMeta, error) {
	data, err := nvdRequest(ctx, client, base, "nvdcve-2.0-"+name+".meta", 1<<20)
	if err != nil {
		return nvdMeta{}, err
	}
	var meta nvdMeta
	if err := json.Unmarshal(data, &meta); err == nil && len(meta.SHA256) == 64 {
		return meta, nil
	}
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.SplitN(strings.TrimSpace(line), ":", 2)
		if len(fields) == 2 && strings.EqualFold(strings.TrimSpace(fields[0]), "sha256") {
			meta.SHA256 = strings.TrimSpace(fields[1])
		}
	}
	if len(meta.SHA256) != 64 {
		return nvdMeta{}, nvdFailure("TRANSIENT", "NVD metadata for %q has no valid sha256", name)
	}
	if _, err := hex.DecodeString(meta.SHA256); err != nil {
		return nvdMeta{}, nvdFailure("TRANSIENT", "NVD metadata for %q has invalid sha256", name)
	}
	meta.SHA256 = strings.ToLower(meta.SHA256)
	return meta, nil
}

func downloadNVDFeed(ctx context.Context, client *http.Client, base *url.URL, directory, name string, meta nvdMeta) error {
	compressed, err := nvdRequest(ctx, client, base, "nvdcve-2.0-"+name+".json.gz", maxNVDFeedBytes)
	if err != nil {
		return err
	}
	reader, err := gzip.NewReader(bytes.NewReader(compressed))
	if err != nil {
		return nvdFailure("TRANSIENT", "open NVD feed %q: %v", name, err)
	}
	data, readErr := io.ReadAll(io.LimitReader(reader, maxNVDFeedBytes+1))
	closeErr := reader.Close()
	if readErr != nil {
		return nvdFailure("TRANSIENT", "read NVD feed %q: %v", name, readErr)
	}
	if closeErr != nil {
		return nvdFailure("TRANSIENT", "close NVD feed %q: %v", name, closeErr)
	}
	if len(data) == 0 || int64(len(data)) > maxNVDFeedBytes {
		return nvdFailure("TRANSIENT", "NVD feed %q is empty or exceeds size limit", name)
	}
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != strings.ToLower(meta.SHA256) {
		return nvdFailure("TRANSIENT", "NVD feed %q checksum mismatch", name)
	}
	if !json.Valid(data) {
		return nvdFailure("TRANSIENT", "NVD feed %q contains invalid JSON", name)
	}
	feedPath := filepath.Join(directory, "nvdcve-2.0-"+name+".json")
	if err := atomicDataFiles(directory, map[string][]byte{filepath.Base(feedPath): data}); err != nil {
		return fmt.Errorf("store verified NVD feed %q: %w", name, err)
	}
	if err := atomicDataFiles(directory, map[string][]byte{name + ".sha256": []byte(meta.SHA256 + "\n")}); err != nil {
		return fmt.Errorf("store verified NVD feed %q: %w", name, err)
	}
	return nil
}

func nvdRequest(ctx context.Context, client *http.Client, base *url.URL, name string, limit int64) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	address := *base
	address.Path = strings.TrimRight(address.Path, "/") + "/" + name
	var lastErr error
	for attempt := 0; attempt < 4; attempt++ {
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, address.String(), nil)
		if err != nil {
			return nil, err
		}
		request.Header.Set("Accept", "application/json, application/gzip, */*")
		response, err := client.Do(request)
		if err != nil {
			lastErr = fmt.Errorf("NVD TRANSIENT request %q: %w", name, err)
			if attempt < 3 {
				if err := waitNVDRetry(ctx, 0); err != nil {
					return nil, err
				}
				continue
			}
			break
		}
		if response.StatusCode == http.StatusNotFound || response.StatusCode == http.StatusGone {
			_ = response.Body.Close()
			return nil, nvdFailure("GONE", "NVD GONE %q: HTTP %d", name, response.StatusCode)
		}
		if response.StatusCode == http.StatusUnauthorized || response.StatusCode == http.StatusForbidden || response.StatusCode == http.StatusMethodNotAllowed {
			_ = response.Body.Close()
			return nil, nvdFailure("CONFIGURATION", "NVD CONFIGURATION %q: HTTP %d", name, response.StatusCode)
		}
		if response.StatusCode != http.StatusOK {
			lastErr = fmt.Errorf("NVD TRANSIENT %q: HTTP %d", name, response.StatusCode)
			wait := nvdRetryAfter(response.Header.Get("Retry-After"))
			retryable := response.StatusCode == http.StatusRequestTimeout || response.StatusCode == http.StatusTooManyRequests || response.StatusCode == http.StatusBadGateway || response.StatusCode == http.StatusServiceUnavailable || response.StatusCode == http.StatusGatewayTimeout
			_ = response.Body.Close()
			if retryable && attempt < 3 {
				if err := waitNVDRetry(ctx, wait); err != nil {
					return nil, err
				}
				continue
			}
			break
		}
		data, readErr := io.ReadAll(io.LimitReader(response.Body, limit+1))
		closeErr := response.Body.Close()
		if readErr != nil {
			lastErr = fmt.Errorf("NVD TRANSIENT response %q: %w", name, readErr)
		} else if closeErr != nil {
			lastErr = fmt.Errorf("NVD TRANSIENT response %q: %w", name, closeErr)
		} else if int64(len(data)) > limit {
			lastErr = fmt.Errorf("NVD TRANSIENT response %q exceeds size limit", name)
		} else if len(data) == 0 {
			lastErr = fmt.Errorf("NVD TRANSIENT response %q is empty", name)
		} else {
			return data, nil
		}
		if attempt < 3 {
			if err := waitNVDRetry(ctx, 0); err != nil {
				return nil, err
			}
		}
	}
	return nil, &NVDFailure{Class: "TRANSIENT", Err: lastErr}
}

func nvdRetryAfter(value string) time.Duration {
	value = strings.TrimSpace(value)
	if seconds, err := time.ParseDuration(value + "s"); err == nil && seconds >= 0 {
		if seconds > 5*time.Minute {
			return 5 * time.Minute
		}
		return seconds
	}
	if date, err := http.ParseTime(value); err == nil {
		wait := time.Until(date)
		if wait < 0 {
			return 0
		}
		if wait > 5*time.Minute {
			return 5 * time.Minute
		}
		return wait
	}
	return 0
}

func waitNVDRetry(ctx context.Context, wait time.Duration) error {
	if wait <= 0 {
		return nil
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func validateNVDRecord(raw []byte) (string, bool) {
	var cve struct {
		ID           string `json:"id"`
		Published    string `json:"published"`
		LastModified string `json:"lastModified"`
	}
	if !json.Valid(raw) || json.Unmarshal(raw, &cve) != nil || cve.ID == "" {
		return cve.ID, false
	}
	if _, err := parseNVDTime(cve.Published); err != nil {
		return cve.ID, false
	}
	if _, err := parseNVDTime(cve.LastModified); err != nil {
		return cve.ID, false
	}
	return cve.ID, true
}

func parseNVDTime(value string) (time.Time, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return time.Time{}, errors.New("empty NVD timestamp")
	}
	if parsed, err := time.Parse(time.RFC3339Nano, value); err == nil {
		return parsed, nil
	}
	for _, layout := range []string{"2006-01-02T15:04:05.999999999", "2006-01-02T15:04:05"} {
		if parsed, err := time.ParseInLocation(layout, value, time.UTC); err == nil {
			return parsed, nil
		}
	}
	return time.Time{}, errors.New("invalid NVD timestamp")
}

func recordID(raw []byte) string {
	var value struct {
		ID string `json:"id"`
	}
	if json.Unmarshal(raw, &value) != nil {
		return ""
	}
	return value.ID
}

func readTimestamp(path string) (time.Time, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return time.Time{}, err
	}
	return time.Parse(time.RFC3339, strings.TrimSpace(string(data)))
}
