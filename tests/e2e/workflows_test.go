//go:build e2e

package e2e

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chromedp/cdproto/emulation"
	cdplog "github.com/chromedp/cdproto/log"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/chromedp"
	"gopkg.in/yaml.v3"
)

func TestTier1RedirectErrorsAndContentNegotiation(t *testing.T) {
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	response, err := client.Get(baseURL() + "/server")
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusMovedPermanently || response.Header.Get("Location") != "/server/about" {
		t.Fatalf("/server redirect = %d %q", response.StatusCode, response.Header.Get("Location"))
	}

	response, err = http.Get(baseURL() + "/not-a-real-page")
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(response.Body)
	response.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusNotFound || !strings.Contains(response.Header.Get("Content-Type"), "text/html") || !strings.Contains(string(body), "<main") || !strings.Contains(string(body), "<h1") {
		t.Fatalf("themed 404 response status=%d content-type=%q", response.StatusCode, response.Header.Get("Content-Type"))
	}

	request, err := http.NewRequest(http.MethodGet, baseURL()+"/", nil)
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Accept", "application/json")
	response, err = http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	var negotiated struct {
		OK   bool            `json:"ok"`
		Data json.RawMessage `json:"data"`
	}
	decodeErr := json.NewDecoder(response.Body).Decode(&negotiated)
	response.Body.Close()
	if response.StatusCode != http.StatusOK || !strings.Contains(response.Header.Get("Content-Type"), "application/json") {
		t.Fatalf("JSON content negotiation status=%d content-type=%q", response.StatusCode, response.Header.Get("Content-Type"))
	}
	if decodeErr != nil || !negotiated.OK || len(negotiated.Data) == 0 {
		t.Fatalf("JSON content negotiation returned invalid homepage data: decode=%v envelope=%+v", decodeErr, negotiated)
	}
	canonicalResponse, err := http.Get(baseURL() + "/api/v1/homepage")
	if err != nil {
		t.Fatal(err)
	}
	var canonical struct {
		OK   bool            `json:"ok"`
		Data json.RawMessage `json:"data"`
	}
	canonicalErr := json.NewDecoder(canonicalResponse.Body).Decode(&canonical)
	canonicalResponse.Body.Close()
	if canonicalResponse.StatusCode != http.StatusOK || canonicalErr != nil || !canonical.OK || string(negotiated.Data) != string(canonical.Data) {
		t.Fatalf("homepage JSON response does not match the canonical API route: status=%d error=%v", canonicalResponse.StatusCode, canonicalErr)
	}
}

func TestTier3ThemedInternalServerError(t *testing.T) {
	secrets, err := os.ReadFile(filepath.Join(os.Getenv("E2E_CONFIG_DIR"), "secrets.yml"))
	if err != nil {
		t.Fatalf("read test server secrets: %v", err)
	}
	var values struct {
		Server struct {
			Token string `yaml:"token"`
		} `yaml:"server"`
	}
	if err := yaml.Unmarshal(secrets, &values); err != nil {
		t.Fatalf("parse test server secrets: %v", err)
	}
	if values.Server.Token == "" {
		t.Fatal("test server secrets do not contain server.token")
	}

	ctx, cancel := browserContext(t)
	defer cancel()
	if err := chromedp.Run(ctx,
		chromedp.ActionFunc(func(ctx context.Context) error { return network.Enable().Do(ctx) }),
		network.SetExtraHTTPHeaders(network.Headers{"Authorization": "Bearer " + values.Server.Token}),
	); err != nil {
		t.Fatalf("prepare authorized error-page request: %v", err)
	}
	response, err := chromedp.RunResponse(ctx, chromedp.Navigate(browserBaseURL()+"/debug/error500?lang=en"))
	if err != nil {
		t.Fatalf("navigate to deterministic 500 page: %v", err)
	}
	if response == nil || response.Status != http.StatusInternalServerError {
		if response == nil {
			t.Fatal("deterministic 500 request returned no browser response")
		}
		t.Fatalf("deterministic 500 response status = %d", response.Status)
	}
	var page string
	if err := chromedp.Run(ctx, chromedp.OuterHTML("html", &page)); err != nil {
		t.Fatalf("read themed 500 page: %v", err)
	}
	if !strings.Contains(page, "Internal Server Error") || !strings.Contains(page, `<main`) || !strings.Contains(page, `<h1`) {
		t.Fatalf("500 response was not rendered with the themed error page: %s", pageDiagnostic(page))
	}
	for _, leak := range []string{"goroutine ", "debug.Stack", "/src/server/"} {
		if strings.Contains(page, leak) {
			t.Fatalf("500 page exposed diagnostic detail %q", leak)
		}
	}
}

func TestTier2NoJavaScriptPreferenceFormAndCSRF(t *testing.T) {
	ctx, cancel := browserContext(t)
	defer cancel()
	var html string
	if err := chromedp.Run(ctx,
		chromedp.ActionFunc(func(ctx context.Context) error { return network.Enable().Do(ctx) }),
		emulation.SetScriptExecutionDisabled(true),
		chromedp.Navigate(browserBaseURL()+"/server/preferences?lang=fr"),
		chromedp.Click(`form[action="/server/preferences"] button[type="submit"]`, chromedp.ByQuery),
		chromedp.WaitVisible(`#homepage-section-explore`, chromedp.ByQuery),
		chromedp.OuterHTML(`html`, &html),
	); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(html, `<html lang="fr"`) {
		t.Fatal("native preferences POST did not render the selected language without JavaScript")
	}

	request, err := http.NewRequest(http.MethodPost, baseURL()+"/server/preferences", strings.NewReader(url.Values{"theme": {"light"}, "consent_form": {"1"}}.Encode()))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.Header.Set("Origin", baseURL())
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusForbidden {
		t.Fatalf("POST without CSRF token returned %d, want 403", response.StatusCode)
	}
}

func TestTier2NoJavaScriptOwnerTokenIssueAndRestore(t *testing.T) {
	ctx, cancel := browserContext(t)
	defer cancel()
	logTokenActionResponses(ctx, t)
	var issuedHTML string
	if err := chromedp.Run(ctx,
		chromedp.ActionFunc(func(ctx context.Context) error { return network.Enable().Do(ctx) }),
		chromedp.ActionFunc(func(ctx context.Context) error { return network.SetBypassServiceWorker(true).Do(ctx) }),
		clearOwnerCookie(),
		emulation.SetScriptExecutionDisabled(true),
		chromedp.Navigate(browserBaseURL()+"/server/preferences/tokens"),
	); err != nil {
		t.Fatal(err)
	}
	if err := dismissConsentBanner(ctx); err != nil {
		t.Fatal(err)
	}
	var secureContext bool
	if err := chromedp.Run(ctx, chromedp.Evaluate(`isSecureContext`, &secureContext)); err != nil {
		t.Fatal(err)
	}
	if !secureContext {
		t.Fatal("E2E browser does not trust the isolated test origin for Secure cookies")
	}
	if err := chromedp.Run(ctx,
		chromedp.Click(`form[action="/server/preferences/token/create"] button[type="submit"]`, chromedp.ByQuery),
		chromedp.Location(new(string)),
		chromedp.WaitVisible(`#primary-token-heading`, chromedp.ByQuery),
	); err != nil {
		t.Fatal(err)
	}
	if err := chromedp.Run(ctx, chromedp.OuterHTML(`html`, &issuedHTML)); err != nil {
		t.Fatal(err)
	}
	primaryToken := ownerTokenPattern.FindString(issuedHTML)
	if primaryToken == "" {
		t.Fatal("native token creation form did not display the primary token")
	}
	var retainedHTML string
	if err := chromedp.Run(ctx,
		chromedp.Navigate(browserBaseURL()+"/server/preferences/tokens"),
		chromedp.WaitVisible(`#primary-token-heading`, chromedp.ByQuery),
		chromedp.OuterHTML("html", &retainedHTML),
	); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(retainedHTML, `id="primary-token-heading"`) {
		t.Fatal("native token creation did not retain browser ownership")
	}

	restoreCtx, restoreCancel := browserContext(t)
	defer restoreCancel()
	logTokenActionResponses(restoreCtx, t)
	var restoredHTML string
	if err := chromedp.Run(restoreCtx,
		chromedp.ActionFunc(func(ctx context.Context) error { return network.Enable().Do(ctx) }),
		clearOwnerCookie(),
		emulation.SetScriptExecutionDisabled(true),
		chromedp.Navigate(browserBaseURL()+"/server/preferences/tokens"),
	); err != nil {
		t.Fatal(err)
	}
	if err := dismissConsentBanner(restoreCtx); err != nil {
		t.Fatal(err)
	}
	var restoreInput struct {
		Value string `json:"value"`
		Valid bool   `json:"valid"`
	}
	if err := chromedp.Run(restoreCtx,
		chromedp.SetValue(`#owner-primary-token`, primaryToken, chromedp.ByQuery),
		chromedp.Evaluate(`(() => { const input = document.querySelector('#owner-primary-token'); return {value: input.value, valid: input.checkValidity()}; })()`, &restoreInput),
	); err != nil {
		t.Fatal(err)
	}
	if restoreInput.Value != primaryToken || !restoreInput.Valid {
		t.Fatalf("restore token input value/validity = %q/%t", restoreInput.Value, restoreInput.Valid)
	}
	var csrfToken string
	if err := chromedp.Run(restoreCtx, chromedp.Evaluate(`document.querySelector('form[action="/server/preferences/token/restore"] input[name="csrf_token"]').value`, &csrfToken)); err != nil {
		t.Fatal(err)
	}
	form := url.Values{"csrf_token": {csrfToken}, "token": {primaryToken}}
	request, err := http.NewRequest(http.MethodPost, baseURL()+"/server/preferences/token/restore", strings.NewReader(form.Encode()))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.Header.Set("Origin", baseURL())
	request.Header.Set("Referer", baseURL()+"/server/preferences/tokens")
	restoreClient := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	response, err := restoreClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusSeeOther || response.Header.Get("Location") != "/server/preferences/tokens" {
		t.Fatalf("no-JS restore form returned HTTP %d Location %q", response.StatusCode, response.Header.Get("Location"))
	}
	secureRestoreCookie := false
	for _, cookie := range response.Cookies() {
		if cookie.Name == "anime_owner_token_qmzrjvka" && cookie.Value == primaryToken && cookie.HttpOnly && cookie.Secure && cookie.SameSite == http.SameSiteStrictMode {
			secureRestoreCookie = true
		}
	}
	if !secureRestoreCookie {
		t.Fatal("no-JS restore form did not set the HttpOnly, Secure, SameSite=Strict owner cookie")
	}
	if err := setOwnerCookieForE2E(restoreCtx, primaryToken); err != nil {
		t.Fatal(err)
	}
	if err := chromedp.Run(restoreCtx,
		chromedp.Navigate(browserBaseURL()+"/server/preferences/tokens"),
		chromedp.WaitVisible(`#primary-token-heading`, chromedp.ByQuery),
		chromedp.OuterHTML(`html`, &restoredHTML),
	); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(restoredHTML, `id="primary-token-heading"`) {
		t.Fatal("pasting the primary token did not restore its browser identity")
	}
}

func TestTier3OwnerTokenManagementAndMCP(t *testing.T) {
	ctx, cancel := browserContext(t)
	defer cancel()
	logTokenActionResponses(ctx, t)
	var issuedHTML string
	if err := chromedp.Run(ctx,
		chromedp.ActionFunc(func(ctx context.Context) error { return network.Enable().Do(ctx) }),
		chromedp.ActionFunc(func(ctx context.Context) error { return network.SetBypassServiceWorker(true).Do(ctx) }),
		clearOwnerCookie(),
		chromedp.Navigate(browserBaseURL()+"/server/preferences/tokens"),
	); err != nil {
		t.Fatal(err)
	}
	if err := dismissConsentBanner(ctx); err != nil {
		t.Fatal(err)
	}
	if err := chromedp.Run(ctx, chromedp.Click(`form[action="/server/preferences/token/create"] button[type="submit"]`, chromedp.ByQuery)); err != nil {
		t.Fatal(err)
	}
	if err := chromedp.Run(ctx,
		chromedp.WaitVisible(`#primary-token-heading`, chromedp.ByQuery),
		chromedp.OuterHTML(`html`, &issuedHTML),
	); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(issuedHTML, `id="primary-token-heading"`) {
		t.Fatalf("primary token issue response did not show the token panel: %s", pageDiagnostic(issuedHTML))
	}
	primary := ownerTokenPattern.FindString(issuedHTML)
	if primary == "" {
		t.Fatal("primary token issue response did not display a token")
	}
	createCtx, cancelCreate := context.WithTimeout(ctx, 20*time.Second)
	createErr := chromedp.Run(createCtx,
		chromedp.SetValue(`#linked-token-name`, `e2e-browser-client`, chromedp.ByQuery),
		chromedp.Poll(`document.querySelector('#linked-token-name')?.value === 'e2e-browser-client'`, nil, chromedp.WithPollingTimeout(5*time.Second)),
	)
	var createClickErr error
	if createErr == nil {
		_, createClickErr = chromedp.RunResponse(createCtx, chromedp.Evaluate(`document.querySelector('form[action="/server/preferences/tokens"]').requestSubmit()`, nil))
	}
	cancelCreate()
	if createErr != nil {
		var currentURL, currentHTML string
		_ = chromedp.Run(ctx, chromedp.Location(&currentURL), chromedp.OuterHTML(`html`, &currentHTML))
		t.Fatalf("linked-token creation failed: %v url=%s page=%s", createErr, currentURL, pageDiagnostic(currentHTML))
	}
	if err := chromedp.Run(ctx, chromedp.Poll(`document.querySelector('li[id^="token-"] .copy-value') !== null`, nil, chromedp.WithPollingTimeout(15*time.Second))); err != nil {
		var currentURL, currentHTML string
		_ = chromedp.Run(ctx, chromedp.Location(&currentURL), chromedp.OuterHTML(`html`, &currentHTML))
		t.Fatalf("linked-token card did not render after creation: wait=%v click=%v url=%s page=%s", err, createClickErr, currentURL, pageDiagnostic(currentHTML))
	}
	var linkedToken, tokenItemID string
	if err := chromedp.Run(ctx,
		chromedp.Text(`li[id^="token-"] .copy-value`, &linkedToken, chromedp.ByQuery),
		chromedp.Evaluate(`document.querySelector('li[id^="token-"]')?.id || ""`, &tokenItemID),
	); err != nil {
		t.Fatal(err)
	}
	linkedToken = strings.TrimSpace(linkedToken)
	if !ownerTokenPattern.MatchString(linkedToken) || tokenItemID == "" {
		t.Fatalf("linked-token creation returned token=%t article=%q", ownerTokenPattern.MatchString(linkedToken), tokenItemID)
	}

	linkedID := strings.TrimPrefix(tokenItemID, "token-")
	if err := chromedp.Run(ctx,
		chromedp.Evaluate(`document.querySelector('#`+tokenItemID+` details').open = true`, nil),
		chromedp.SetValue(`#`+tokenItemID+` form[action$="/update"] input[name="name"]`, `e2e-renamed-client`, chromedp.ByQuery),
	); err != nil {
		t.Fatal(err)
	}
	_, renameClickErr := chromedp.RunResponse(ctx, chromedp.Evaluate(`document.querySelector('#`+tokenItemID+` form[action$="/update"]').requestSubmit()`, nil))
	if err := chromedp.Run(ctx, chromedp.Poll(`document.querySelector('#`+tokenItemID+` h3')?.textContent === 'e2e-renamed-client'`, nil, chromedp.WithPollingTimeout(15*time.Second))); err != nil {
		var currentURL, currentHTML string
		_ = chromedp.Run(ctx, chromedp.Location(&currentURL), chromedp.OuterHTML(`html`, &currentHTML))
		t.Fatalf("linked-token rename did not render: wait=%v click=%v url=%s page=%s", err, renameClickErr, currentURL, pageDiagnostic(currentHTML))
	}
	var renamedHTML string
	if err := chromedp.Run(ctx, chromedp.OuterHTML(`#`+tokenItemID, &renamedHTML)); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(renamedHTML, "e2e-renamed-client") {
		t.Fatal("linked-token rename form did not update the rendered token name")
	}

	var revealedHTML string
	revealCtx, cancelReveal := context.WithTimeout(ctx, 20*time.Second)
	revealResponse, revealClickErr := chromedp.RunResponse(revealCtx,
		chromedp.Evaluate(`document.querySelector('#`+tokenItemID+` form[action$="/reveal"]').requestSubmit()`, nil),
	)
	revealWaitErr := chromedp.Run(revealCtx,
		chromedp.Poll(`document.querySelector('#linked-token-value-`+linkedID+`')?.textContent.trim().length > 0`, nil, chromedp.WithPollingTimeout(15*time.Second)),
		chromedp.OuterHTML(`#`+tokenItemID, &revealedHTML),
	)
	cancelReveal()
	if revealClickErr != nil || revealWaitErr != nil {
		var currentURL, currentHTML string
		_ = chromedp.Run(ctx, chromedp.Location(&currentURL), chromedp.OuterHTML(`html`, &currentHTML))
		status := 0
		if revealResponse != nil {
			status = int(revealResponse.Status)
		}
		t.Fatalf("linked-token reveal did not render: wait=%v submit=%v status=%d url=%s page=%s", revealWaitErr, revealClickErr, status, currentURL, pageDiagnostic(currentHTML))
	}
	if !strings.Contains(revealedHTML, linkedToken) {
		t.Fatal("explicit reveal did not display the linked token")
	}
	if err := chromedp.Run(ctx, chromedp.Navigate(browserBaseURL()+"/server/preferences/tokens")); err != nil {
		t.Fatal(err)
	}
	var maskedHTML string
	if err := chromedp.Run(ctx, chromedp.OuterHTML(`#`+tokenItemID, &maskedHTML)); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(maskedHTML, linkedToken) {
		t.Fatal("linked token remained visible after the reveal page was reloaded")
	}

	client := &http.Client{Timeout: 10 * time.Second}
	request, err := http.NewRequest(http.MethodGet, baseURL()+"/api/v1/server/preferences/tokens", nil)
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Authorization", "Bearer "+linkedToken)
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusForbidden {
		t.Fatalf("linked token management request returned %d, want 403", response.StatusCode)
	}

	request, err = http.NewRequest(http.MethodPost, baseURL()+"/api/v1/server/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"listQuotes","arguments":{"anime":"naruto"}}}`))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("MCP-Protocol-Version", "2026-07-28")
	request.Header.Set("Mcp-Method", "tools/call")
	response, err = client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusUnauthorized {
		t.Fatalf("MCP without a token returned %d, want 401", response.StatusCode)
	}
	request, err = http.NewRequest(http.MethodPost, baseURL()+"/api/v1/server/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"listQuotes","arguments":{"anime":"naruto"}}}`))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("MCP-Protocol-Version", "2026-07-28")
	request.Header.Set("Mcp-Method", "tools/call")
	request.Header.Set("Mcp-Name", "listQuotes")
	request.Header.Set("Authorization", "Bearer "+linkedToken)
	response, err = client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusOK {
		t.Fatalf("linked-token MCP request returned %d, want 200", response.StatusCode)
	}
	responseBody, err := io.ReadAll(response.Body)
	response.Body.Close()
	if err != nil || !strings.Contains(strings.ToLower(string(responseBody)), "naruto") {
		t.Fatalf("linked-token MCP tools/call returned no quote result: %v", err)
	}

	if err := chromedp.Run(ctx, chromedp.Evaluate(`document.querySelector('#`+tokenItemID+` button[popovertarget="rotate-token-`+linkedID+`"]')?.click()`, nil)); err != nil {
		t.Fatalf("open linked-token rotation confirmation: %v", err)
	}
	if err := chromedp.Run(ctx, chromedp.WaitVisible(`#rotate-token-`+linkedID+`:popover-open`, chromedp.ByQuery)); err != nil {
		t.Fatalf("linked-token rotation confirmation did not open: %v", err)
	}
	if _, err := chromedp.RunResponse(ctx, chromedp.Evaluate(`(() => { const form = document.querySelector('#`+tokenItemID+` form[action$="/rotate"]'); form.requestSubmit(form.querySelector('button[name="confirm"]')); })()`, nil)); err != nil {
		t.Fatalf("linked token rotation: %v", err)
	}
	var rotatedHTML string
	if err := chromedp.Run(ctx, chromedp.OuterHTML(`#`+tokenItemID, &rotatedHTML)); err != nil {
		t.Fatal(err)
	}
	rotatedToken := ownerTokenPattern.FindString(rotatedHTML)
	if rotatedToken == "" || rotatedToken == linkedToken {
		t.Fatal("linked token rotation did not display a replacement token")
	}
	request, err = http.NewRequest(http.MethodPost, baseURL()+"/api/v1/server/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"listQuotes","arguments":{"anime":"naruto"}}}`))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("MCP-Protocol-Version", "2026-07-28")
	request.Header.Set("Mcp-Method", "tools/call")
	request.Header.Set("Mcp-Name", "listQuotes")
	request.Header.Set("Authorization", "Bearer "+linkedToken)
	response, err = client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	requireResponseStatus(t, response, http.StatusUnauthorized)
	request, err = http.NewRequest(http.MethodPost, baseURL()+"/api/v1/server/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"listQuotes","arguments":{"anime":"naruto"}}}`))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("MCP-Protocol-Version", "2026-07-28")
	request.Header.Set("Mcp-Method", "tools/call")
	request.Header.Set("Mcp-Name", "listQuotes")
	request.Header.Set("Authorization", "Bearer "+rotatedToken)
	response, err = client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	requireResponseStatus(t, response, http.StatusOK)

	if err := chromedp.Run(ctx, chromedp.Evaluate(`document.querySelector('#`+tokenItemID+` details').open = true`, nil)); err != nil {
		t.Fatalf("open linked-token actions before revoke: %v", err)
	}
	if err := chromedp.Run(ctx, chromedp.Evaluate(`document.querySelector('#`+tokenItemID+` button[popovertarget="revoke-token-`+linkedID+`"]')?.click()`, nil)); err != nil {
		t.Fatalf("open linked-token revoke confirmation: %v", err)
	}
	if err := chromedp.Run(ctx, chromedp.WaitVisible(`#revoke-token-`+linkedID+`:popover-open`, chromedp.ByQuery)); err != nil {
		t.Fatalf("linked-token revoke confirmation did not open: %v", err)
	}
	if _, err := chromedp.RunResponse(ctx, chromedp.Evaluate(`(() => { const form = document.querySelector('#`+tokenItemID+` form[action$="/revoke"]'); form.requestSubmit(form.querySelector('button[name="confirm"]')); })()`, nil)); err != nil {
		t.Fatalf("linked token revoke: %v", err)
	}
	if err := chromedp.Run(ctx, chromedp.Navigate(browserBaseURL()+"/server/preferences/tokens")); err != nil {
		t.Fatalf("reload token page after linked-token revoke: %v", err)
	}
	primaryReadyCtx, cancelPrimaryReady := context.WithTimeout(ctx, 20*time.Second)
	defer cancelPrimaryReady()
	if err := chromedp.Run(primaryReadyCtx,
		chromedp.WaitReady(`#primary-token-heading`, chromedp.ByQuery),
		chromedp.Evaluate(`document.querySelector('#primary button[popovertarget="rotate-primary-confirm"]').click()`, nil),
		chromedp.WaitVisible(`#rotate-primary-confirm:popover-open`, chromedp.ByQuery),
	); err != nil {
		var currentURL, currentHTML string
		_ = chromedp.Run(ctx, chromedp.Location(&currentURL), chromedp.OuterHTML(`html`, &currentHTML))
		t.Fatalf("primary token rotation confirmation: %v url=%s page=%s", err, currentURL, pageDiagnostic(currentHTML))
	}
	if _, err := chromedp.RunResponse(ctx, chromedp.Evaluate(`(() => { const form = document.querySelector('#rotate-primary-confirm form'); form.requestSubmit(form.querySelector('button[name="confirm"]')); })()`, nil)); err != nil {
		t.Fatalf("primary token rotation: %v", err)
	}
	if err := chromedp.Run(ctx, chromedp.WaitReady(`#token-primary-value:not(:empty)`, chromedp.ByQuery)); err != nil {
		t.Fatalf("primary token rotation: %v", err)
	}
	if err := chromedp.Run(ctx, chromedp.OuterHTML(`html`, &rotatedHTML)); err != nil {
		t.Fatalf("primary token rotation: %v", err)
	}
	rotatedPrimary := ownerTokenPattern.FindString(rotatedHTML)
	if rotatedPrimary == "" || rotatedPrimary == primary {
		t.Fatal("primary token rotation did not display a replacement token")
	}
	request, err = http.NewRequest(http.MethodPost, baseURL()+"/api/v1/server/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"listQuotes","arguments":{"anime":"naruto"}}}`))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("MCP-Protocol-Version", "2026-07-28")
	request.Header.Set("Mcp-Method", "tools/call")
	request.Header.Set("Mcp-Name", "listQuotes")
	request.Header.Set("Authorization", "Bearer "+primary)
	response, err = client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	requireResponseStatus(t, response, http.StatusUnauthorized)
	request, err = http.NewRequest(http.MethodPost, baseURL()+"/api/v1/server/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"listQuotes","arguments":{"anime":"naruto"}}}`))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("MCP-Protocol-Version", "2026-07-28")
	request.Header.Set("Mcp-Method", "tools/call")
	request.Header.Set("Mcp-Name", "listQuotes")
	request.Header.Set("Authorization", "Bearer "+rotatedPrimary)
	response, err = client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	requireResponseStatus(t, response, http.StatusOK)
	if err := chromedp.Run(ctx,
		chromedp.SetValue(`#owner-revoke-confirm`, rotatedPrimary[len(rotatedPrimary)-4:], chromedp.ByQuery),
		chromedp.Click(`form[action="/server/preferences/token/revoke"] button[type="submit"]`, chromedp.ByQuery),
		chromedp.WaitVisible(`#new-primary-token`, chromedp.ByQuery),
	); err != nil {
		t.Fatalf("primary owner revocation: %v", err)
	}
	// The local browser fixture uses an insecure HTTP cookie; Chrome correctly ignores
	// the app's Secure deletion on this non-loopback HTTP origin. Server-side tests
	// verify that the response sends the required deletion cookie.
	if err := chromedp.Run(ctx, clearOwnerCookie()); err != nil {
		t.Fatal(err)
	}
	var cookies []*network.Cookie
	if err := chromedp.Run(ctx, chromedp.ActionFunc(func(ctx context.Context) error {
		var err error
		cookies, err = network.GetCookies().WithURLs([]string{browserBaseURL()}).Do(ctx)
		return err
	})); err != nil {
		t.Fatal(err)
	}
	if hasCookie(cookies, "anime_owner_token_qmzrjvka") {
		t.Fatal("primary owner revocation did not clear the owner cookie")
	}
}

func TestTier3LocalizationAPIExplorerAndResponsiveShell(t *testing.T) {
	ctx, cancel := browserContext(t)
	defer cancel()
	var language, swagger, graphql, english, french string
	if err := chromedp.Run(ctx,
		chromedp.Navigate(browserBaseURL()+"/server/about?lang=en"),
		chromedp.OuterHTML(`html`, &english),
		chromedp.Navigate(browserBaseURL()+"/server/about?lang=fr"),
		chromedp.Evaluate(`document.documentElement.lang`, &language),
		chromedp.OuterHTML(`html`, &french),
		chromedp.Navigate(browserBaseURL()+"/server/docs/swagger"),
		chromedp.OuterHTML(`html`, &swagger),
		chromedp.Navigate(browserBaseURL()+"/server/docs/graphql"),
		chromedp.OuterHTML(`html`, &graphql),
	); err != nil {
		t.Fatal(err)
	}
	if language != "fr" {
		t.Fatalf("French language query rendered lang=%q", language)
	}
	if english == french || strings.Contains(strings.ToLower(french), "about anime") {
		t.Fatal("switching to French did not change the rendered page strings")
	}
	if !strings.Contains(strings.ToLower(swagger), "swagger") || !strings.Contains(strings.ToLower(graphql), "graphql") {
		t.Fatal("API documentation pages did not render their explorers")
	}

	var dimensions struct {
		Viewport int `json:"viewport"`
		Document int `json:"document"`
	}
	if err := chromedp.Run(ctx,
		emulation.SetDeviceMetricsOverride(375, 812, 1, true),
		chromedp.Navigate(browserBaseURL()+"/quotes"),
		chromedp.Evaluate(`({viewport: innerWidth, document: document.documentElement.scrollWidth})`, &dimensions),
	); err != nil {
		t.Fatal(err)
	}
	if dimensions.Viewport != 375 || dimensions.Document > dimensions.Viewport {
		t.Fatalf("375x812 layout overflow: viewport=%d document=%d", dimensions.Viewport, dimensions.Document)
	}
}

func TestTier3FullInternalPageAndAssetCrawl(t *testing.T) {
	client := &http.Client{Timeout: 10 * time.Second}
	queue := []string{"/"}
	visited := make(map[string]bool)
	anchorPattern := regexp.MustCompile(`(?i)(?:href|src)=["'](/[^"'#]+)`)
	for len(queue) > 0 {
		path := queue[0]
		queue = queue[1:]
		parsed, err := url.Parse(path)
		if err != nil || parsed.IsAbs() || parsed.Path == "" || visited[parsed.RequestURI()] {
			continue
		}
		path = parsed.RequestURI()
		if parsed.Path == "/api/v1/server/graphql" && parsed.RawQuery == "" {
			path += "?" + url.Values{"query": {"{randomQuote{anime character quote}}"}}.Encode()
		}
		visited[path] = true
		response, err := client.Get(baseURL() + path)
		if err != nil {
			t.Errorf("GET %s: %v", path, err)
			continue
		}
		body, readErr := io.ReadAll(response.Body)
		response.Body.Close()
		if readErr != nil {
			t.Errorf("read %s: %v", path, readErr)
			continue
		}
		if response.StatusCode < 200 || response.StatusCode >= 400 {
			t.Errorf("GET %s returned %d", path, response.StatusCode)
			continue
		}
		if !strings.Contains(response.Header.Get("Content-Type"), "text/html") {
			continue
		}
		for _, match := range anchorPattern.FindAllStringSubmatch(string(body), -1) {
			linked := match[1]
			if strings.HasPrefix(linked, "/assets/") || strings.HasPrefix(linked, "/static/") {
				assetResponse, assetErr := client.Get(baseURL() + linked)
				if assetErr != nil {
					t.Errorf("asset %s: %v", linked, assetErr)
					continue
				}
				assetResponse.Body.Close()
				if assetResponse.StatusCode != http.StatusOK {
					t.Errorf("asset %s returned %d", linked, assetResponse.StatusCode)
				}
				continue
			}
			queue = append(queue, linked)
		}
		if len(visited) > 200 {
			t.Fatal("internal link crawl exceeded 200 unique URLs")
		}
	}
	for _, required := range []string{"/", "/quotes", "/server/about", "/server/help", "/server/help/mcp", "/server/preferences", "/server/preferences/tokens", "/server/preferences/sync", "/server/security", "/server/privacy", "/server/terms", "/server/docs/swagger", "/server/docs/graphql"} {
		if !visited[required] {
			t.Errorf("full internal crawl did not visit %s", required)
		}
	}
}

func TestTier3BrowserConsoleIsClean(t *testing.T) {
	ctx, cancel := browserContext(t)
	defer cancel()
	var failures []string
	var failuresMu sync.Mutex
	chromedp.ListenTarget(ctx, func(event interface{}) {
		failuresMu.Lock()
		defer failuresMu.Unlock()
		switch event := event.(type) {
		case *runtime.EventExceptionThrown:
			if event.ExceptionDetails != nil {
				failures = append(failures, event.ExceptionDetails.Text)
			}
		case *cdplog.EventEntryAdded:
			if event.Entry.Level == "error" {
				failures = append(failures, event.Entry.Text)
			}
		case *network.EventLoadingFailed:
			if event.ErrorText != "net::ERR_ABORTED" {
				failures = append(failures, event.ErrorText)
			}
		}
	})
	if err := chromedp.Run(ctx, cdplog.Enable(), network.Enable(), chromedp.Navigate(browserBaseURL()+"/"), chromedp.WaitVisible(`main`, chromedp.ByQuery), chromedp.Navigate(browserBaseURL()+"/quotes?q=naruto"), chromedp.WaitVisible(`main`, chromedp.ByQuery)); err != nil {
		t.Fatal(err)
	}
	failuresMu.Lock()
	defer failuresMu.Unlock()
	if len(failures) != 0 {
		t.Fatalf("browser reported console or resource failures: %s", strings.Join(failures, "; "))
	}
}

var ownerTokenPattern = regexp.MustCompile(`own_[A-Za-z0-9]{32}`)

func hasCookie(cookies []*network.Cookie, name string) bool {
	for _, cookie := range cookies {
		if cookie.Name == name {
			return true
		}
	}
	return false
}

func requireResponseStatus(t *testing.T, response *http.Response, want int) {
	t.Helper()
	if response == nil {
		t.Fatal(errors.New("nil response"))
	}
	response.Body.Close()
	if response.StatusCode != want {
		t.Fatalf("response status=%d, want %d", response.StatusCode, want)
	}
}
