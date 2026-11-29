package main

import (
	"bufio"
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

func testServerConnection(serverURL, lang string) error {
	requestURL, err := endpointURL(serverURL, "/api/v1/server/healthz", lang)
	if err != nil {
		return err
	}
	request, err := http.NewRequest(http.MethodGet, requestURL, nil)
	if err != nil {
		return cliError(lang, "operation_failed", map[string]string{"operation": "create connection test", "error": err.Error()})
	}
	request.Header.Set("Accept-Language", lang)
	request.Header.Set("User-Agent", projectName+"-cli/"+Version)
	response, err := (&http.Client{Timeout: 10 * time.Second}).Do(request)
	if err != nil {
		return err
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		return cliError(lang, "http_status", map[string]string{"status": strconv.Itoa(response.StatusCode)})
	}
	return nil
}
