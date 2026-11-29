package securitydata

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

const maxNVDResponse = 32 << 20

type nvdPage struct {
	TotalResults    int         `json:"totalResults"`
	Vulnerabilities []nvdRecord `json:"vulnerabilities"`
}
type nvdRecord struct {
	CVE json.RawMessage `json:"cve"`
}

func (r nvdRecord) id() string {
	var value struct {
		ID string `json:"id"`
	}
	if json.Unmarshal(r.CVE, &value) != nil {
		return ""
	}
	return value.ID
}

// UpdateNVD atomically refreshes the local NVD record set and respects API rate limits.
func UpdateNVD(ctx context.Context, directory, endpoint, apiKey string, client *http.Client, now time.Time) error {
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	}
	parsed, err := url.Parse(endpoint)
	if err != nil || parsed.Scheme != "https" || parsed.Hostname() == "" || parsed.User != nil {
		return errors.New("NVD endpoint must use HTTPS")
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	now = now.UTC().Truncate(time.Second)
	records := make(map[string]json.RawMessage)
	rateState := &nvdRateState{}
	last, _ := readTimestamp(filepath.Join(directory, ".last_updated"))
	if !last.IsZero() {
		previous, readErr := os.ReadFile(filepath.Join(directory, "nvd.json"))
		if readErr != nil {
			return fmt.Errorf("read existing NVD database: %w", readErr)
		}
		var old []json.RawMessage
		if err := json.Unmarshal(previous, &old); err != nil {
			return fmt.Errorf("parse existing NVD database: %w", err)
		}
		for _, raw := range old {
			if id := recordID(raw); id != "" {
				records[id] = raw
			}
		}
	}
	if last.IsZero() {
		if err := fetchNVDPageWindows(ctx, client, parsed, apiKey, time.Time{}, now, records, rateState); err != nil {
			return err
		}
	} else {
		for start := last; start.Before(now); {
			end := start.Add(120 * 24 * time.Hour)
			if end.After(now) {
				end = now
			}
			if err := fetchNVDPageWindows(ctx, client, parsed, apiKey, start, end, records, rateState); err != nil {
				return err
			}
			start = end
		}
	}
	if len(records) == 0 {
		return errors.New("NVD update produced no valid CVE records")
	}
	ids := make([]string, 0, len(records))
	for id := range records {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	output := make([]json.RawMessage, 0, len(ids))
	for _, id := range ids {
		output = append(output, records[id])
	}
	data, err := json.Marshal(output)
	if err != nil {
		return err
	}
	return atomicDataDirectory(directory, map[string][]byte{"nvd.json": append(data, '\n')}, now)
}

type nvdRateState struct{ lastRequest time.Time }

func fetchNVDPageWindows(ctx context.Context, client *http.Client, endpoint *url.URL, apiKey string, from, to time.Time, records map[string]json.RawMessage, rateState *nvdRateState) error {
	interval := 6100 * time.Millisecond
	if strings.TrimSpace(apiKey) != "" {
		interval = 610 * time.Millisecond
	}
	for startIndex := 0; ; {
		if !rateState.lastRequest.IsZero() {
			wait := time.Until(rateState.lastRequest.Add(interval))
			if wait > 0 {
				timer := time.NewTimer(wait)
				select {
				case <-ctx.Done():
					timer.Stop()
					return ctx.Err()
				case <-timer.C:
				}
			}
		}
		address := *endpoint
		query := address.Query()
		query.Set("resultsPerPage", "2000")
		query.Set("startIndex", strconv.Itoa(startIndex))
		if !from.IsZero() {
			query.Set("lastModStartDate", from.Format("2006-01-02T15:04:05.000"))
			query.Set("lastModEndDate", to.Format("2006-01-02T15:04:05.000"))
		}
		address.RawQuery = query.Encode()
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, address.String(), nil)
		if err != nil {
			return err
		}
		request.Header.Set("Accept", "application/json")
		request.Header.Set("User-Agent", "anime-cve-updater")
		if apiKey != "" {
			request.Header.Set("apiKey", apiKey)
		}
		rateState.lastRequest = time.Now()
		response, err := client.Do(request)
		if err != nil {
			return err
		}
		if response.StatusCode == http.StatusForbidden || response.StatusCode == http.StatusTooManyRequests {
			_ = response.Body.Close()
			return fmt.Errorf("NVD rate limited with HTTP %d; retry on the next scheduled run", response.StatusCode)
		}
		if response.StatusCode != http.StatusOK {
			_ = response.Body.Close()
			return fmt.Errorf("NVD returned HTTP %d", response.StatusCode)
		}
		body, readErr := io.ReadAll(io.LimitReader(response.Body, maxNVDResponse+1))
		closeErr := response.Body.Close()
		if readErr != nil {
			return readErr
		}
		if closeErr != nil {
			return closeErr
		}
		if len(body) > maxNVDResponse {
			return errors.New("NVD response exceeds size limit")
		}
		var page nvdPage
		if err := json.Unmarshal(body, &page); err != nil {
			return err
		}
		for _, item := range page.Vulnerabilities {
			if id := item.id(); id != "" && json.Valid(item.CVE) {
				records[id] = append(json.RawMessage(nil), item.CVE...)
			}
		}
		startIndex += len(page.Vulnerabilities)
		if startIndex >= page.TotalResults || len(page.Vulnerabilities) == 0 {
			break
		}
	}
	return nil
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
