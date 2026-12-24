//go:build e2e

package e2e

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/chromedp"
)

func TestInteractiveAPIDocumentationAndTextBrowserFallbacks(t *testing.T) {
	ctx, cancel := browserContext(t)
	defer cancel()
	for _, page := range []struct {
		path     string
		selector string
	}{
		{"/server/docs/swagger", ".swagger-ui .opblock-tag"},
		{"/server/docs/graphql", ".graphiql-container .graphiql-editor"},
	} {
		err := chromedp.Run(ctx,
			chromedp.Navigate(browserBaseURL()+page.path),
			chromedp.WaitVisible(page.selector, chromedp.ByQuery),
		)
		if err != nil {
			var diagnostic struct {
				Location  string   `json:"location"`
				Title     string   `json:"title"`
				Ready     string   `json:"ready"`
				Scripts   []string `json:"scripts"`
				BodyText  string   `json:"bodyText"`
				React     bool     `json:"react"`
				ReactDOM  bool     `json:"reactDOM"`
				Render    bool     `json:"render"`
				GraphiQL  bool     `json:"graphiql"`
				SwaggerUI bool     `json:"swaggerUI"`
				MountText string   `json:"mountText"`
				Resources []string `json:"resources"`
			}
			diagnosticCtx, cancelDiagnostic := browserContext(t)
			diagnosticErr := chromedp.Run(diagnosticCtx,
				chromedp.Navigate(browserBaseURL()+page.path),
				chromedp.Sleep(2*time.Second),
				chromedp.Evaluate(`({location: location.href, title: document.title, ready: document.readyState, scripts: [...document.scripts].map(script => script.src), bodyText: (document.body?.innerText || '').slice(0, 160), react: !!window.React, reactDOM: !!window.ReactDOM, render: !!window.ReactDOM?.render, graphiql: !!window.GraphiQL, swaggerUI: !!window.SwaggerUIBundle, mountText: (document.getElementById('graphiql')?.textContent || '').slice(0, 160), resources: performance.getEntriesByType('resource').filter(resource => /main\.js|swagger|graphiql|react/i.test(resource.name)).map(resource => resource.name + ' ' + Math.round(resource.duration) + 'ms')})`, &diagnostic),
			)
			cancelDiagnostic()
			t.Fatalf("interactive documentation %s did not initialize: %v; diagnostic-error=%v state=%+v", page.path, err, diagnosticErr, diagnostic)
		}
	}

	for _, page := range []struct {
		path  string
		label string
	}{
		{path: "/server/docs/swagger", label: "Interactive documentation needs JavaScript"},
		{path: "/server/docs/graphql", label: "Interactive GraphQL needs JavaScript"},
	} {
		noScriptCtx, cancelNoScript := browserContext(t)
		var noScriptHTML string
		if err := chromedp.Run(noScriptCtx,
			emulation.SetScriptExecutionDisabled(true),
			chromedp.Navigate(browserBaseURL()+page.path),
			chromedp.OuterHTML("html", &noScriptHTML),
		); err != nil {
			cancelNoScript()
			t.Fatalf("no-script page %s failed: %v", page.path, err)
		}
		cancelNoScript()
		if !strings.Contains(noScriptHTML, page.label) || !strings.Contains(strings.ToLower(noScriptHTML), "javascript") {
			t.Fatalf("no-script response for %s lacks its explanatory card", page.path)
		}
	}

	fallback := fetchTextBrowserHTML(t, "/server/docs/graphql")
	if !strings.Contains(fallback, `action="/api/v1/server/graphql"`) || !strings.Contains(fallback, `name="query"`) || strings.Contains(fallback, "docs-graphql.js") {
		t.Fatalf("GraphQL text-browser response lacks its native canonical GET form")
	}

	swaggerFallback := fetchTextBrowserHTML(t, "/server/docs/swagger")
	if !strings.Contains(swaggerFallback, "GET") || !strings.Contains(swaggerFallback, "/api/v1/random") || strings.Contains(swaggerFallback, "docs-swagger.js") {
		t.Fatalf("Swagger text-browser response lacks the server-rendered operation list")
	}
}

func fetchTextBrowserHTML(t *testing.T, path string) string {
	t.Helper()
	request, err := http.NewRequest(http.MethodGet, baseURL()+path, nil)
	if err != nil {
		t.Fatalf("create text-browser request for %s: %v", path, err)
	}
	request.Header.Set("User-Agent", "Lynx/2.9.0")
	client := &http.Client{Timeout: 10 * time.Second}
	response, err := client.Do(request)
	if err != nil {
		t.Fatalf("fetch text-browser page %s: %v", path, err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("text-browser page %s returned %d", path, response.StatusCode)
	}
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatalf("read text-browser page %s: %v", path, err)
	}
	return string(body)
}
