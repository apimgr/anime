package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

func promptForServerURL(input io.Reader, out io.Writer, lang string) (string, error) {
	reader := bufio.NewReader(input)
	for {
		if _, err := fmt.Fprint(out, cliText(lang, "setup_prompt")); err != nil {
			return "", err
		}
		line, err := reader.ReadString('\n')
		if err != nil && len(line) == 0 {
			return "", err
		}
		candidate := strings.TrimSpace(line)
		if strings.EqualFold(candidate, "q") || strings.EqualFold(candidate, "quit") {
			return "", cliError(lang, "setup_cancelled", nil)
		}
		parsed, parseErr := url.Parse(candidate)
		if parseErr != nil || parsed.Host == "" || (parsed.Scheme != "https" && parsed.Scheme != "http") || parsed.User != nil || parsed.Fragment != "" {
			if _, err := fmt.Fprintln(out, cliText(lang, "setup_invalid_url")); err != nil {
				return "", err
			}
			continue
		}
		if err := testServerConnection(candidate, lang); err != nil {
			if _, writeErr := fmt.Fprintln(out, cliTextFormat(lang, "setup_connection_failed", map[string]string{"error": err.Error()})); writeErr != nil {
				return "", writeErr
			}
			continue
		}
		return strings.TrimRight(candidate, "/"), nil
	}
}

func domainServerURL(domain, port string) string {
	domain = strings.TrimSpace(strings.SplitN(domain, ",", 2)[0])
	parsed, err := url.Parse(domain)
	if err == nil && (parsed.Scheme == "http" || parsed.Scheme == "https") {
		return strings.TrimRight(domain, "/")
	}
	if port != "" {
		if port == "80" {
			return "http://" + domain + ":" + port
		}
		return "https://" + domain + ":" + port
	}
	return "https://" + domain
}

func safeServerAddress(serverURL string) string {
	parsed, err := url.Parse(serverURL)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return "configured server"
	}
	return parsed.Scheme + "://" + parsed.Host
}

func serverResolutionError(serverURL string, err error) error {
	return fmt.Errorf("%s: %w", safeServerAddress(serverURL), err)
}

func testServerConnection(serverURL, lang string) error {
	requestURL, err := endpointURL(serverURL, "/api/autodiscover", lang)
	if err != nil {
		return err
	}
	request, err := http.NewRequest(http.MethodGet, requestURL, nil)
	if err != nil {
		return cliError(lang, "operation_failed", map[string]string{"operation": "create connection test", "error": err.Error()})
	}
	request.Header.Set("Accept-Language", lang)
	request.Header.Set("Accept", "application/json")
	request.Header.Set("User-Agent", projectName+"-cli/"+Version)
	response, err := (&http.Client{Timeout: 10 * time.Second}).Do(request)
	if err != nil {
		return err
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		return cliError(lang, "http_status", map[string]string{"status": strconv.Itoa(response.StatusCode)})
	}
	var discovery struct {
		OK   bool `json:"ok"`
		Data struct {
			Name string `json:"name"`
		} `json:"data"`
		Name string `json:"name"`
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&discovery); err != nil {
		return cliError(lang, "server_url", nil)
	}
	name := discovery.Name
	if discovery.OK {
		name = discovery.Data.Name
	} else if discovery.Data.Name != "" {
		return cliError(lang, "server_url", nil)
	}
	if name != projectName {
		return cliError(lang, "server_url", nil)
	}
	return nil
}
