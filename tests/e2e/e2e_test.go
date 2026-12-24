//go:build e2e

package e2e

import (
	"context"
	"io"
	"net/http"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
)

func TestSSRCorePages(t *testing.T) {
	paths := []string{
		"/", "/quotes", "/server/about", "/server/help", "/server/help/mcp",
		"/server/healthz", "/server/preferences", "/server/preferences/tokens",
		"/server/preferences/sync", "/server/contact", "/server/security",
		"/server/security/policy", "/server/security/thanks", "/server/privacy",
		"/server/terms", "/server/dpo", "/server/docs/swagger", "/server/docs/graphql",
	}
	for _, path := range paths {
		t.Run(path, func(t *testing.T) {
			response, err := http.Get(baseURL() + path)
			if err != nil {
				t.Fatal(err)
			}
			defer response.Body.Close()
			if response.StatusCode != http.StatusOK {
				t.Fatalf("status = %d", response.StatusCode)
			}
			if !strings.Contains(response.Header.Get("Content-Type"), "text/html") {
				t.Fatalf("unexpected content type %q", response.Header.Get("Content-Type"))
			}
			body, readErr := io.ReadAll(response.Body)
			if readErr != nil {
				t.Fatal(readErr)
			}
			content := strings.ToLower(string(body))
			for _, marker := range []string{"<html lang=", "<meta charset=", "<meta name=\"viewport\"", "<title>"} {
				if !strings.Contains(content, marker) {
					t.Fatalf("SSR page is missing required document metadata %q", marker)
				}
			}
			if path == "/" || path == "/quotes" {
				if path == "/" && (!strings.Contains(content, "discover anime quotes") || !strings.Contains(content, `id="homepage-section-explore"`)) {
					t.Fatal("homepage SSR response did not contain the configured title and feature section")
				}
				if path == "/quotes" && !strings.Contains(content, `id="quote-`) {
					t.Fatal("quote listing SSR response did not contain quote records")
				}
			}
		})
	}
}

func TestResponsiveLayoutViewportMatrix(t *testing.T) {
	paths := []string{
		"/", "/quotes", "/server/about", "/server/help", "/server/help/mcp",
		"/server/healthz", "/server/preferences", "/server/preferences/tokens",
		"/server/preferences/sync", "/server/contact", "/server/security",
		"/server/security/policy", "/server/security/thanks", "/server/privacy",
		"/server/terms", "/server/dpo", "/server/docs/swagger", "/server/docs/graphql",
		"/server/security/report/missing?token=invalid", "/missing-page",
	}
	viewports := []struct {
		width  int
		height int
	}{
		{320, 640}, {768, 1024}, {1280, 800},
	}
	allocator, cancelAllocator := chromedp.NewRemoteAllocator(context.Background(), chromeURL())
	ctx, cancelContext := chromedp.NewContext(allocator, chromedp.WithNewBrowserContext())
	ctx, cancelTimeout := context.WithTimeout(ctx, 5*time.Minute)
	defer func() {
		cancelTimeout()
		cancelContext()
		cancelAllocator()
	}()
	if err := chromedp.Run(ctx, chromedp.Navigate(browserBaseURL()+"/")); err != nil {
		t.Fatal(err)
	}
	if err := dismissConsentBanner(ctx); err != nil {
		t.Fatal(err)
	}
	for _, path := range paths {
		for _, language := range []string{"en", "ar"} {
			separator := "?"
			if strings.Contains(path, "?") {
				separator = "&"
			}
			pageURL := browserBaseURL() + path + separator + "lang=" + language
			if err := chromedp.Run(ctx, chromedp.Navigate(pageURL)); err != nil {
				t.Fatalf("navigate to %s: %v", pageURL, err)
			}
			if path == "/server/docs/graphql" {
				if err := chromedp.Run(ctx, chromedp.WaitVisible(".graphiql-container .graphiql-editor", chromedp.ByQuery)); err != nil {
					t.Fatalf("wait for GraphiQL on %s: %v", pageURL, err)
				}
			}
			if err := chromedp.Run(ctx, chromedp.Evaluate(`(() => {
			  const fixture = document.createElement('section');
			  fixture.className = 'section-card';
			  fixture.setAttribute('aria-label', 'Responsive layout stress content');
			  for (const value of [
			    'duckduckgogg42xjoc72x3sjasowoarfbgcmvfimaftt6twagswzczad.onion',
			    'own_0123456789abcdef0123456789abcdef0123456789abcdef0123456789ab',
			    'A very long realistic character, series, or operator display name beyond sixty-four characters',
			    'رسالة اختبار طويلة لاختبار التفاف النصوص المترجمة واتجاه العرض على الشاشات الصغيرة'
			  ]) {
			    const text = document.createElement('p');
			    text.className = 'long-string';
			    text.textContent = value;
			    fixture.append(text);
			  }
			  for (const count of [0, 1, 25]) {
			    const list = document.createElement('ul');
			    list.className = 'hub-list';
			    list.setAttribute('aria-label', count + ' item layout case');
			    for (let index = 0; index < count; index++) {
			      const item = document.createElement('li');
			      item.className = 'hub-link';
			      item.textContent = 'Long list value ' + (index + 1);
			      list.append(item);
			    }
			    fixture.append(list);
			  }
			  const form = document.createElement('form');
			  const inputLabel = document.createElement('label');
			  inputLabel.className = 'form-label';
			  inputLabel.htmlFor = 'layout-stress-input';
			  inputLabel.textContent = 'Stress test input';
			  const input = document.createElement('input');
			  input.className = 'input';
			  input.id = 'layout-stress-input';
			  input.type = 'text';
			  const selectLabel = document.createElement('label');
			  selectLabel.className = 'form-label';
			  selectLabel.htmlFor = 'layout-stress-select';
			  selectLabel.textContent = 'Stress test selection';
			  const select = document.createElement('select');
			  select.className = 'input';
			  select.id = 'layout-stress-select';
			  const option = document.createElement('option');
			  option.selected = true;
			  option.textContent = 'Default option';
			  select.append(option);
			  const disabled = document.createElement('button');
			  disabled.className = 'btn btn-secondary';
			  disabled.type = 'button';
			  disabled.disabled = true;
			  disabled.textContent = 'Disabled stress button';
			  form.append(inputLabel, input, selectLabel, select, disabled);
			  fixture.append(form);
			  const states = document.createElement('div');
			  for (const [role, content] of [['status', 'Loading state'], ['alert', 'Error state'], ['status', 'Success state'], ['', 'Empty state']]) {
			    const state = document.createElement('p');
			    if (role) state.setAttribute('role', role);
			    state.textContent = content;
			    states.append(state);
			  }
			  fixture.append(states);
			  document.body.append(fixture);
			})()`, nil)); err != nil {
				t.Fatalf("prepare responsive stress cases on %s: %v", path, err)
			}
			for _, viewport := range viewports {
				if err := chromedp.Run(ctx,
					emulation.SetDeviceMetricsOverride(int64(viewport.width), int64(viewport.height), 1, true).
						WithScreenWidth(int64(viewport.width)).WithScreenHeight(int64(viewport.height)),
				); err != nil {
					t.Fatalf("set %dx%d viewport on %s: %v", viewport.width, viewport.height, path, err)
				}
				var results []struct {
					Theme            string   `json:"theme"`
					Zoom             string   `json:"zoom"`
					Direction        string   `json:"direction"`
					Viewport         int      `json:"viewport"`
					LayoutViewport   int      `json:"layoutViewport"`
					Document         int      `json:"document"`
					OutOfBounds      []string `json:"outOfBounds"`
					Unlabeled        []string `json:"unlabeled"`
					UnlabeledButtons []string `json:"unlabeledButtons"`
					EmptySelect      []string `json:"emptySelect"`
					SmallTarget      []string `json:"smallTarget"`
				}
				if err := chromedp.Run(ctx, chromedp.Evaluate(`(() => {
				  const root = document.documentElement;
				  document.documentElement.style.setProperty('overflow-x', 'visible', 'important');
				  document.body.style.setProperty('overflow-x', 'visible', 'important');
				  const results = [];
				  const originalFontSize = root.style.fontSize;
				  for (const zoom of ['100%', '200%']) {
				    root.style.fontSize = zoom;
		    window.dispatchEvent(new Event('resize'));
				    for (const theme of ['dark', 'light', 'auto']) {
					      root.className = 'theme-' + theme;
					      root.dataset.theme = theme;
			      window.dispatchEvent(new Event('resize'));
				    const visible = (element) => {
				      const style = getComputedStyle(element);
			      return style.display !== 'none' && style.visibility !== 'hidden' && Number(style.opacity) !== 0 && element.getClientRects().length > 0 && !element.closest('[aria-hidden="true"]');
				    };
				    const outOfBounds = [...document.body.querySelectorAll('*')].filter((element) => {
				      if (!visible(element) || element.closest('.graphiql-container')) return false;
				      const box = element.getBoundingClientRect();
				      return box.width > 0 && (box.left < -1 || box.right > root.clientWidth + 1);
					}).slice(0, 8).map((element) => { const box = element.getBoundingClientRect(); return element.tagName.toLowerCase() + (element.id ? '#' + element.id : '') + '[' + Math.round(box.left) + ',' + Math.round(box.right) + ';scroll=' + element.scrollWidth + ']'; });
				    const unlabeled = [...document.querySelectorAll('input:not([type=hidden]):not([type=checkbox]):not([type=radio]),select,textarea')]
				      .filter((element) => visible(element) && !element.labels?.length && !element.getAttribute('aria-label') && !element.getAttribute('aria-labelledby'))
				      .map((element) => element.tagName.toLowerCase() + (element.name ? '[' + element.name + ']' : ''));
				    const unlabeledButtons = [...document.querySelectorAll('button')]
					  .filter((element) => visible(element) && !element.textContent.trim() && !element.getAttribute('aria-label') && !element.getAttribute('aria-labelledby') && !element.getAttribute('title'))
				      .map((element) => element.id || 'button');
				    const emptySelect = [...document.querySelectorAll('select')]
				      .filter((element) => visible(element) && (!element.options.length || element.selectedIndex < 0))
				      .map((element) => element.name || element.id || 'select');
				    const smallTarget = [...document.querySelectorAll('button,select,textarea,input:not([type=hidden]):not([type=checkbox]):not([type=radio]),input[type=checkbox],input[type=radio],.graphiql-container .graphiql-editor')]
				      .filter((element) => visible(element))
				      .filter((element) => !(element.matches('textarea') && element.closest('.graphiql-container')))
				      .filter((element) => !element.closest('.graphiql-plugin'))
			      .filter((element) => element.id !== 'nav-toggle')
				      .filter((element) => { const target = element.matches('[type=checkbox],[type=radio]') ? element.closest('label') || element : element.matches('textarea') ? element.closest('.graphiql-editor') || element : element; const box = target.getBoundingClientRect(); return box.width < 44 || box.height < 44; })
			      .map((element) => { const target = element.matches('[type=checkbox],[type=radio]') ? element.closest('label') || element : element; const box = target.getBoundingClientRect(); return element.tagName.toLowerCase() + (element.id ? '#' + element.id : '') + '[w=' + Math.round(box.width) + ',h=' + Math.round(box.height) + ',class=' + element.className + ']'; });
				      results.push({theme, zoom, direction: root.dir, viewport: root.clientWidth, layoutViewport: innerWidth, document: root.scrollWidth, outOfBounds, unlabeled, unlabeledButtons, emptySelect, smallTarget});
				    }
			  }
				  root.style.fontSize = originalFontSize;
			  return results;
			})()`, &results)); err != nil {
					t.Fatalf("inspect %s at %dx%d: %v", path, viewport.width, viewport.height, err)
				}
				for _, result := range results {
					wantDirection := "ltr"
					if language == "ar" {
						wantDirection = "rtl"
					}
					if result.Direction != wantDirection {
						t.Errorf("%s lang=%s rendered direction=%s, want %s", path, language, result.Direction, wantDirection)
					}
					if result.Viewport != viewport.width || result.Document > result.Viewport || len(result.OutOfBounds) != 0 {
						t.Errorf("%s lang=%s theme=%s zoom=%s dir=%s at %dx%d overflows: viewport=%d layout-viewport=%d document=%d elements=%v", path, language, result.Theme, result.Zoom, result.Direction, viewport.width, viewport.height, result.Viewport, result.LayoutViewport, result.Document, result.OutOfBounds)
					}
					if len(result.Unlabeled) != 0 || len(result.UnlabeledButtons) != 0 || len(result.EmptySelect) != 0 || len(result.SmallTarget) != 0 {
						t.Errorf("%s lang=%s theme=%s zoom=%s at %dx%d has unlabeled=%v unlabeled-buttons=%v empty-select=%v small-target=%v", path, language, result.Theme, result.Zoom, viewport.width, viewport.height, result.Unlabeled, result.UnlabeledButtons, result.EmptySelect, result.SmallTarget)
					}
				}
			}
		}
	}
	if err := chromedp.Run(ctx,
		emulation.SetDeviceMetricsOverride(320, 640, 1, true).WithScreenWidth(320).WithScreenHeight(640),
		chromedp.Navigate(browserBaseURL()+"/server/about?lang=en"),
		chromedp.Evaluate(`document.getElementById('nav-toggle').checked = true`, nil),
	); err != nil {
		t.Fatalf("open mobile navigation drawer: %v", err)
	}
	var drawer struct {
		Height       float64  `json:"height"`
		Viewport     int      `json:"viewport"`
		DrawerLinks  int      `json:"drawerLinks"`
		DesktopLinks int      `json:"desktopLinks"`
		DrawerHrefs  []string `json:"drawerHrefs"`
		DesktopHrefs []string `json:"desktopHrefs"`
	}
	if err := chromedp.Run(ctx, chromedp.Evaluate(`(() => ({
	  height: document.getElementById('nav-panel').getBoundingClientRect().height,
	  viewport: innerHeight,
	  drawerLinks: document.querySelectorAll('#nav-panel a').length,
	  desktopLinks: document.querySelectorAll('.site-header .nav-links a').length,
	  drawerHrefs: [...document.querySelectorAll('#nav-panel a')].map((link) => link.getAttribute('href')),
	  desktopHrefs: [...document.querySelectorAll('.site-header .nav-links a')].map((link) => link.getAttribute('href'))
	}))()`, &drawer)); err != nil {
		t.Fatal(err)
	}
	if drawer.Height != float64(drawer.Viewport) || drawer.DrawerLinks == 0 || drawer.DrawerLinks != drawer.DesktopLinks || strings.Join(drawer.DrawerHrefs, "\x00") != strings.Join(drawer.DesktopHrefs, "\x00") {
		t.Fatalf("mobile drawer height=%g viewport=%d drawer links=%d desktop links=%d", drawer.Height, drawer.Viewport, drawer.DrawerLinks, drawer.DesktopLinks)
	}
	var drawerOpen bool
	if err := chromedp.Run(ctx,
		chromedp.Evaluate(`document.elementFromPoint(1, innerHeight / 2).click()`, nil),
		chromedp.Evaluate(`document.getElementById('nav-toggle').checked`, &drawerOpen),
	); err != nil {
		t.Fatalf("close drawer with its scrim: %v", err)
	}
	if drawerOpen {
		t.Fatal("tapping the mobile navigation scrim did not close the drawer")
	}
	if err := chromedp.Run(ctx,
		chromedp.Click(`.nav-toggle`, chromedp.ByQuery),
		chromedp.KeyEvent(kb.Escape),
		chromedp.Evaluate(`document.getElementById('nav-toggle').checked`, &drawerOpen),
	); err != nil {
		t.Fatalf("close drawer with Escape: %v", err)
	}
	if drawerOpen {
		t.Fatal("Escape did not close the mobile navigation drawer")
	}
}

func TestConsentBannerResponsiveViewport(t *testing.T) {
	ctx, cancel := browserContext(t)
	defer cancel()
	if err := chromedp.Run(ctx,
		chromedp.ActionFunc(func(ctx context.Context) error { return network.Enable().Do(ctx) }),
		chromedp.ActionFunc(func(ctx context.Context) error {
			return network.DeleteCookies("cookie_consent").WithURL(browserBaseURL()).Do(ctx)
		}),
		emulation.SetDeviceMetricsOverride(320, 640, 1, true).WithScreenWidth(320).WithScreenHeight(640),
		chromedp.Navigate(browserBaseURL()+"/"),
	); err != nil {
		t.Fatal(err)
	}
	var measurements []struct {
		Zoom     string `json:"zoom"`
		Viewport int    `json:"viewport"`
		Document int    `json:"document"`
		Left     int    `json:"left"`
		Right    int    `json:"right"`
	}
	if err := chromedp.Run(ctx, chromedp.Evaluate(`(() => {
		const root = document.documentElement;
		const original = root.style.fontSize;
		const measurements = [];
		for (const zoom of ['100%', '200%']) {
			root.style.fontSize = zoom;
			const box = document.querySelector('.cookie-banner').getBoundingClientRect();
			measurements.push({zoom, viewport: root.clientWidth, document: root.scrollWidth, left: Math.round(box.left), right: Math.round(box.right)});
		}
		root.style.fontSize = original;
		return measurements;
	})()`, &measurements)); err != nil {
		t.Fatal(err)
	}
	for _, measurement := range measurements {
		if measurement.Viewport != 320 || measurement.Document > measurement.Viewport || measurement.Left < 0 || measurement.Right > measurement.Viewport {
			t.Errorf("consent banner overflows at %s: viewport=%d document=%d banner=[%d,%d]", measurement.Zoom, measurement.Viewport, measurement.Document, measurement.Left, measurement.Right)
		}
	}
}

func TestNoJavaScriptQuoteSearch(t *testing.T) {
	ctx, cancel := browserContext(t)
	defer cancel()
	var html string
	if err := chromedp.Run(ctx,
		emulation.SetScriptExecutionDisabled(true),
		chromedp.Navigate(browserBaseURL()+"/quotes?q=naruto"),
		chromedp.OuterHTML("html", &html),
	); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.ToLower(html), "naruto") || !strings.Contains(strings.ToLower(html), "naruto uzumaki") {
		t.Fatal("search page did not render results without JavaScript")
	}
}

func TestQuoteSearchMatchesPublicAPI(t *testing.T) {
	response, err := http.Get(baseURL() + "/api/v1/quotes?q=Naruto")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	apiBody, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusOK || !strings.Contains(strings.ToLower(string(apiBody)), "naruto uzumaki") {
		t.Fatalf("quote API response did not contain the expected result: status=%d", response.StatusCode)
	}

	page, err := http.Get(baseURL() + "/quotes?q=Naruto")
	if err != nil {
		t.Fatal(err)
	}
	defer page.Body.Close()
	pageBody, err := io.ReadAll(page.Body)
	if err != nil {
		t.Fatal(err)
	}
	if page.StatusCode != http.StatusOK || !strings.Contains(strings.ToLower(string(pageBody)), "naruto uzumaki") {
		t.Fatalf("server-rendered quote search did not contain the API result: status=%d", page.StatusCode)
	}
}

func TestFullBrowserNavigation(t *testing.T) {
	ctx, cancel := browserContext(t)
	defer cancel()
	var title, html string
	if err := chromedp.Run(ctx,
		chromedp.Navigate(browserBaseURL()+"/"),
		chromedp.Title(&title),
		chromedp.Click(`a[href="/quotes"]`, chromedp.ByQuery),
		chromedp.WaitVisible(`#quotes-search-heading`, chromedp.ByQuery),
		chromedp.OuterHTML("html", &html),
	); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.ToLower(title), "anime") || !strings.Contains(strings.ToLower(html), "matching quotes") {
		t.Fatal("browser navigation did not render the quote listing")
	}
}

func TestMobileLayoutThemeAndKeyboardAccess(t *testing.T) {
	ctx, cancel := browserContext(t)
	defer cancel()
	var dimensions struct {
		Viewport int `json:"viewport"`
		Document int `json:"document"`
	}
	var lightBackground, darkBackground string
	var firstFocus string
	if err := chromedp.Run(ctx,
		emulation.SetDeviceMetricsOverride(375, 812, 1, true).WithScreenWidth(375).WithScreenHeight(812),
		chromedp.ActionFunc(func(ctx context.Context) error {
			return network.SetCookie("theme", "light").WithURL(browserBaseURL()).Do(ctx)
		}),
		chromedp.Navigate(browserBaseURL()+"/quotes"),
		chromedp.Evaluate(`({viewport: window.innerWidth, document: document.documentElement.scrollWidth})`, &dimensions),
		chromedp.Evaluate(`getComputedStyle(document.body).backgroundColor`, &lightBackground),
		chromedp.KeyEvent(kb.Tab),
		chromedp.Evaluate(`document.activeElement.getAttribute("href")`, &firstFocus),
		chromedp.ActionFunc(func(ctx context.Context) error {
			return network.SetCookie("theme", "dark").WithURL(browserBaseURL()).Do(ctx)
		}),
		chromedp.Navigate(browserBaseURL()+"/quotes"),
		chromedp.Evaluate(`getComputedStyle(document.body).backgroundColor`, &darkBackground),
	); err != nil {
		t.Fatal(err)
	}
	if dimensions.Viewport != 375 || dimensions.Document > dimensions.Viewport {
		t.Fatalf("mobile layout overflow: viewport=%d document=%d", dimensions.Viewport, dimensions.Document)
	}
	if firstFocus != "#main-content" && firstFocus != "#navigation" {
		t.Fatalf("first keyboard focus target = %q, want a skip link", firstFocus)
	}
	if lightBackground == "" || darkBackground == "" || lightBackground == darkBackground {
		t.Fatalf("theme did not change the rendered background: light=%q dark=%q", lightBackground, darkBackground)
	}
}

func browserContext(t *testing.T) (context.Context, context.CancelFunc) {
	t.Helper()
	allocator, cancelAllocator := chromedp.NewRemoteAllocator(context.Background(), chromeURL())
	ctx, cancelContext := chromedp.NewContext(allocator)
	ctx, cancelTimeout := context.WithTimeout(ctx, 2*time.Minute)
	return ctx, func() { cancelTimeout(); cancelContext(); cancelAllocator() }
}

// setOwnerCookieForE2E installs the same Secure owner cookie the server sets.
func setOwnerCookieForE2E(ctx context.Context, token string) error {
	return chromedp.Run(ctx, network.SetCookie("anime_owner_token_qmzrjvka", token).
		WithURL(browserBaseURL()).
		WithHTTPOnly(true).
		WithSecure(true).
		WithSameSite(network.CookieSameSiteStrict))
}

func clearOwnerCookie() chromedp.Action {
	return network.DeleteCookies("anime_owner_token_qmzrjvka").WithURL(browserBaseURL())
}

func pageDiagnostic(html string) string {
	compact := strings.Join(strings.Fields(html), " ")
	compact = regexp.MustCompile(`(?i)(<input[^>]+type="hidden"[^>]+value=")[^"]*(")`).ReplaceAllString(compact, `${1}xxxxx${2}`)
	compact = regexp.MustCompile(`(?i)(token=)[^&"' ]+`).ReplaceAllString(compact, `${1}xxxxx`)
	compact = regexp.MustCompile(`own_[A-Za-z0-9]{32}`).ReplaceAllString(compact, `own_xxxxx`)
	runes := []rune(compact)
	if len(runes) > 500 {
		return string(runes[:500]) + "…"
	}
	return compact
}

func logTokenActionResponses(ctx context.Context, t *testing.T) {
	t.Helper()
	chromedp.ListenTarget(ctx, func(event any) {
		response, ok := event.(*network.EventResponseReceived)
		if ok && (strings.Contains(response.Response.URL, "/server/preferences/token/") || strings.Contains(response.Response.URL, "/server/preferences/tokens/")) {
			t.Logf("token action response: status=%d url=%s", response.Response.Status, response.Response.URL)
		}
	})
}

func dismissConsentBanner(ctx context.Context) error {
	var visible bool
	if err := chromedp.Run(ctx, chromedp.Evaluate(`Boolean(document.querySelector('.cookie-banner'))`, &visible)); err != nil {
		return err
	}
	if !visible {
		return nil
	}
	return chromedp.Run(ctx,
		chromedp.Evaluate(`document.querySelector('form[action="/server/consent"] input[name="choice"][value="accept"]')?.form.requestSubmit()`, nil),
		chromedp.WaitNotPresent(`.cookie-banner`, chromedp.ByQuery),
	)
}

func baseURL() string {
	if value := strings.TrimRight(os.Getenv("E2E_BASE_URL"), "/"); value != "" {
		return value
	}
	return "http://127.0.0.1:64580"
}

func browserBaseURL() string {
	if value := strings.TrimRight(os.Getenv("E2E_BROWSER_URL"), "/"); value != "" {
		return value
	}
	return baseURL()
}

func chromeURL() string {
	if value := os.Getenv("E2E_CHROME_URL"); value != "" {
		return value
	}
	return "ws://127.0.0.1:9222"
}
