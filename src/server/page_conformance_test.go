package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/apimgr/anime/src/common/i18n"
	"github.com/apimgr/anime/src/config"
	"github.com/gorilla/mux"
	"golang.org/x/net/html"
)

func TestServerRenderedPageConformance(t *testing.T) {
	s := newTestServer(t)
	s.cfg.Server.Pages.Contact.Enabled = true
	s.cfg.Server.Pages.Contact.Captcha = "simple"
	paths := []string{
		"/", "/quotes", "/server/about", "/server/help", "/server/help/mcp",
		"/server/healthz", "/server/preferences", "/server/preferences/tokens",
		"/server/preferences/sync", "/server/contact?type=abuse", "/server/privacy",
		"/server/terms", "/server/dpo", "/server/security", "/server/security/policy",
		"/server/security/thanks", "/server/docs/swagger", "/server/docs/graphql",
		"/server/security/report/missing?token=invalid", "/missing-page",
	}
	trackingID, statusToken, _, err := s.saveSecurityReport(httptest.NewRequest(http.MethodPost, "/server/contact", nil), map[string]string{
		"security_id": "test-security-id", "severity": "low", "component": "api",
		"email": "researcher@example.test", "researcher_gpg": "", "credit_preference": "anonymous",
	})
	if err != nil {
		t.Fatalf("create test security report: %v", err)
	}
	paths = append(paths, "/server/security/report/"+trackingID+"?token="+url.QueryEscape(statusToken))
	languageRequestID := 0
	for _, path := range paths {
		t.Run(path, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodGet, path, nil)
			response := httptest.NewRecorder()
			s.router.ServeHTTP(response, request)
			if !strings.Contains(response.Header().Get("Content-Type"), "text/html") {
				t.Fatalf("content type = %q, want HTML", response.Header().Get("Content-Type"))
			}
			root, err := html.Parse(strings.NewReader(response.Body.String()))
			if err != nil {
				t.Fatalf("parse page: %v", err)
			}
			assertPageMarkup(t, s, root, path)
			for _, language := range i18n.RequiredLanguages() {
				parsed, err := url.Parse(path)
				if err != nil {
					t.Fatalf("parse path %q: %v", path, err)
				}
				query := parsed.Query()
				query.Set("lang", language)
				parsed.RawQuery = query.Encode()
				localizedRequest := httptest.NewRequest(http.MethodGet, parsed.RequestURI(), nil)
				languageRequestID++
				localizedRequest.RemoteAddr = "198.51.100." + strconv.Itoa(languageRequestID) + ":1234"
				localizedResponse := httptest.NewRecorder()
				s.router.ServeHTTP(localizedResponse, localizedRequest)
				localizedRoot, err := html.Parse(strings.NewReader(localizedResponse.Body.String()))
				if err != nil {
					t.Errorf("parse %s version of %s: %v", language, path, err)
					continue
				}
				assertPageLanguage(t, localizedRoot, path, language)
			}
		})
	}
	errorStatuses := []int{http.StatusBadRequest, http.StatusForbidden, http.StatusNotFound, http.StatusMethodNotAllowed, http.StatusConflict, http.StatusTooManyRequests, http.StatusInternalServerError, http.StatusServiceUnavailable}
	for _, status := range errorStatuses {
		requestPath := "/error/" + strconv.Itoa(status)
		request := httptest.NewRequest(http.MethodGet, requestPath, nil)
		response := httptest.NewRecorder()
		s.renderStatusError(response, request, status)
		if response.Code != status {
			t.Errorf("error page %d returned status %d", status, response.Code)
		}
		root, err := html.Parse(strings.NewReader(response.Body.String()))
		if err != nil {
			t.Fatalf("parse error page %d: %v", status, err)
		}
		assertPageMarkup(t, s, root, requestPath)
	}
	for _, page := range serverPageLinks {
		request := httptest.NewRequest(http.MethodGet, page.Path, nil)
		response := httptest.NewRecorder()
		s.router.ServeHTTP(response, request)
		if response.Code != http.StatusOK || !strings.Contains(response.Header().Get("Content-Type"), "text/html") {
			t.Errorf("registered page %s returned status=%d content-type=%q", page.Path, response.Code, response.Header().Get("Content-Type"))
		}
		hubRequest := httptest.NewRecorder()
		s.router.ServeHTTP(hubRequest, httptest.NewRequest(http.MethodGet, "/server/"+page.Hub, nil))
		if strings.Count(hubRequest.Body.String(), `href="`+page.Path+`"`) != 1 {
			t.Errorf("%s does not appear exactly once on its %s hub", page.Path, page.Hub)
		}
	}
	assertRegisteredHelpPagesInJSON(t, s)
	assertPreferenceAndHelpRoutesRegistered(t, s)
	assertBrandingFragmentsConformance(t, s, paths, errorStatuses)
}

func assertPageLanguage(t *testing.T, root *html.Node, path, language string) {
	t.Helper()
	htmlElements := elements(root, "html")
	if len(htmlElements) != 1 {
		t.Errorf("%s %s page has %d html elements", language, path, len(htmlElements))
		return
	}
	if got := attr(htmlElements[0], "lang"); got != language {
		t.Errorf("%s page %s declares lang=%q", language, path, got)
	}
	if got, want := attr(htmlElements[0], "dir"), i18n.Direction(language); got != want {
		t.Errorf("%s page %s declares dir=%q, want %q", language, path, got, want)
	}
}

func assertRegisteredHelpPagesInJSON(t *testing.T, s *Server) {
	t.Helper()
	request := httptest.NewRequest(http.MethodGet, "/api/v1/server/help", nil)
	response := httptest.NewRecorder()
	s.router.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("help JSON returned status %d", response.Code)
	}
	var body struct {
		Data struct {
			Pages []struct {
				Path string `json:"path"`
			} `json:"pages"`
		} `json:"data"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode help JSON: %v", err)
	}
	actual := make(map[string]int, len(body.Data.Pages))
	for _, page := range body.Data.Pages {
		actual[page.Path]++
	}
	for _, page := range serverPageLinks {
		if page.Hub == "help" && actual[page.Path] != 1 {
			t.Errorf("help JSON lists %s %d times; want once", page.Path, actual[page.Path])
		}
	}
}

func assertPreferenceAndHelpRoutesRegistered(t *testing.T, s *Server) {
	t.Helper()
	registered := map[string]bool{"/server/preferences": true, "/server/help": true}
	for _, page := range serverPageLinks {
		registered[page.Path] = true
	}
	getActions := map[string]bool{"/server/preferences/sync/import": true}
	err := s.router.Walk(func(route *mux.Route, _ *mux.Router, _ []*mux.Route) error {
		path, err := route.GetPathTemplate()
		if err != nil || (!strings.HasPrefix(path, "/server/preferences/") && !strings.HasPrefix(path, "/server/help/")) {
			return nil
		}
		if registered[path] || getActions[path] {
			return nil
		}
		methods, err := route.GetMethods()
		if err != nil || len(methods) == 0 {
			t.Errorf("unclassified preference/help route %s has no declared method", path)
			return nil
		}
		for _, method := range methods {
			if method == http.MethodGet || method == http.MethodHead {
				t.Errorf("%s %s is neither a registered page nor an action route", method, path)
				break
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk server routes: %v", err)
	}
}

func assertBrandingFragmentsConformance(t *testing.T, s *Server, paths []string, errorStatuses []int) {
	t.Helper()
	baseResponse := httptest.NewRecorder()
	s.router.ServeHTTP(baseResponse, httptest.NewRequest(http.MethodGet, "/", nil))
	baseRoot, err := html.Parse(strings.NewReader(baseResponse.Body.String()))
	if err != nil {
		t.Fatalf("parse base page: %v", err)
	}
	baseHeader := findHeader(baseRoot)
	baseChildren := directElementSignature(baseHeader)
	s.cfg.Server.Branding.Content = map[string]config.BrandingPageContent{
		"header": {Format: "html", Body: config.LocalizedContentBody{"en": `<span id="configured-header">Operator notice</span>`}},
		"footer": {Format: "html", Body: config.LocalizedContentBody{"en": `<p id="configured-footer">Operator footer</p>`}},
	}
	checkPage := func(path string, response *httptest.ResponseRecorder) {
		customRoot, err := html.Parse(strings.NewReader(response.Body.String()))
		if err != nil {
			t.Errorf("parse branded page %s: %v", path, err)
			return
		}
		customHeader := findHeader(customRoot)
		if customHeader == nil {
			t.Errorf("%s has no main header", path)
			return
		}
		children := directElementSignature(customHeader)
		if len(children) != len(baseChildren)+1 || strings.Join(children[:min(len(children), len(baseChildren))], ",") != strings.Join(baseChildren, ",") || children[len(children)-1] != "div.branding-header-content" {
			t.Errorf("%s configured header children = %v; want unchanged header followed by branding content", path, children)
		}
		fragments := elementsWithClass(customHeader, "branding-header-content")
		if len(fragments) != 1 || !strings.Contains(textContent(fragments[0]), "Operator notice") {
			t.Errorf("%s configured header fragment missing or misplaced", path)
		}
		footer := elements(customRoot, "div")
		foundFooter := false
		for _, candidate := range footer {
			if attr(candidate, "class") == "branding-footer-content" && strings.Contains(textContent(candidate), "Operator footer") {
				foundFooter = true
				break
			}
		}
		if !foundFooter {
			t.Errorf("%s configured footer fragment missing", path)
		}
	}
	for _, path := range paths {
		customResponse := httptest.NewRecorder()
		s.router.ServeHTTP(customResponse, httptest.NewRequest(http.MethodGet, path, nil))
		checkPage(path, customResponse)
	}
	for _, status := range errorStatuses {
		path := "/error/" + strconv.Itoa(status)
		customResponse := httptest.NewRecorder()
		s.renderStatusError(customResponse, httptest.NewRequest(http.MethodGet, path, nil), status)
		checkPage(path, customResponse)
	}
}

func findHeader(root *html.Node) *html.Node {
	for _, header := range elements(root, "header") {
		if attr(header, "id") == "main-header" {
			return header
		}
	}
	return nil
}

func directElementSignature(root *html.Node) []string {
	if root == nil {
		return nil
	}
	var children []string
	for child := root.FirstChild; child != nil; child = child.NextSibling {
		if child.Type == html.ElementNode {
			children = append(children, child.Data+"."+attr(child, "class"))
		}
	}
	return children
}

func assertPageMarkup(t *testing.T, s *Server, root *html.Node, requestPath string) {
	t.Helper()
	counts := map[string]int{"main": 0, "h1": 0}
	var body, header, document *html.Node
	var walk func(*html.Node)
	walk = func(node *html.Node) {
		if node.Type == html.ElementNode {
			counts[node.Data]++
			if node.Data == "body" {
				body = node
			}
			if node.Data == "html" {
				document = node
			}
			if node.Data == "header" && attr(node, "id") == "main-header" {
				header = node
			}
			for _, attribute := range node.Attr {
				name := strings.ToLower(attribute.Key)
				if name == "style" || strings.HasPrefix(name, "on") {
					t.Errorf("%s contains forbidden %s attribute", requestPath, name)
				}
			}
			switch node.Data {
			case "style":
				t.Errorf("%s contains inline style element", requestPath)
			case "script":
				if attr(node, "type") != "application/ld+json" && attr(node, "src") == "" && strings.TrimSpace(textContent(node)) != "" {
					t.Errorf("%s contains executable inline script", requestPath)
				}
			case "img":
				if _, ok := attrOK(node, "alt"); !ok {
					t.Errorf("%s contains image without alt", requestPath)
				}
			case "select":
				if len(elements(node, "option")) == 0 {
					t.Errorf("%s contains select without options", requestPath)
				}
			case "button":
				if strings.TrimSpace(textContent(node)) == "" && (attr(node, "aria-label") == "" || attr(node, "title") == "") {
					t.Errorf("%s contains icon-only button without both aria-label and title", requestPath)
				}
			case "table":
				if firstElement(node, "thead") == nil || !hasAncestorClass(node, "table-wrapper") {
					t.Errorf("%s contains table without thead or .table-wrapper", requestPath)
				}
			case "a":
				assertInternalLink(t, s, requestPath, attr(node, "href"))
			}
		}
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
	}
	walk(root)
	if counts["main"] != 1 || counts["h1"] != 1 {
		t.Errorf("%s has %d main elements and %d h1 elements; want exactly one each", requestPath, counts["main"], counts["h1"])
	}
	if titles := elements(root, "h1"); len(titles) == 1 && !hasClass(titles[0], "page-title") {
		t.Errorf("%s page title is missing the page-title class", requestPath)
	}
	for _, heading := range elements(root, "h2") {
		inPopover := false
		for parent := heading.Parent; parent != nil; parent = parent.Parent {
			if _, ok := attrOK(parent, "popover"); ok {
				inPopover = true
				break
			}
		}
		if !hasAncestorClass(heading, "section-card") && !inPopover {
			t.Errorf("%s has an h2 outside a section card: %q", requestPath, textContent(heading))
		}
	}
	if document != nil {
		themeClass := attr(document, "class")
		if themeClass != "theme-dark" && themeClass != "theme-light" && themeClass != "theme-auto" {
			t.Errorf("%s html has theme class %q, want exactly one theme class", requestPath, themeClass)
		}
	}
	if titles := elements(root, "h1"); len(titles) == 1 {
		pageTitle := strings.ToLower(strings.Join(strings.Fields(textContent(titles[0])), " "))
		for _, level := range []string{"h2", "h3", "h4", "h5", "h6"} {
			for _, heading := range elements(root, level) {
				if headingText := strings.ToLower(strings.Join(strings.Fields(textContent(heading)), " ")); headingText == pageTitle {
					t.Errorf("%s repeats its page title at a lower heading level: %q", requestPath, textContent(heading))
				}
			}
		}
	}
	for _, card := range elementsWithClass(root, "section-card") {
		if hasAncestorClass(card, "section-card") {
			t.Errorf("%s has a section card nested inside another card", requestPath)
		}
		count := 0
		for _, heading := range elements(card, "h2") {
			nested := false
			for parent := heading.Parent; parent != nil && parent != card; parent = parent.Parent {
				if hasClass(parent, "section-card") {
					nested = true
					break
				}
			}
			if !nested {
				count++
			}
		}
		if count != 1 {
			t.Errorf("%s section card has %d h2 headings; want exactly one", requestPath, count)
		}
		if count == 1 {
			var heading *html.Node
			for _, candidate := range elements(card, "h2") {
				nested := false
				for parent := candidate.Parent; parent != nil && parent != card; parent = parent.Parent {
					if hasClass(parent, "section-card") {
						nested = true
						break
					}
				}
				if !nested {
					heading = candidate
					break
				}
			}
			if heading != nil && (attr(card, "aria-labelledby") != attr(heading, "id") || attr(heading, "id") == "") {
				t.Errorf("%s section card heading id %q does not match aria-labelledby %q", requestPath, attr(heading, "id"), attr(card, "aria-labelledby"))
			}
		}
	}
	if body != nil {
		var first []string
		for child := body.FirstChild; child != nil && len(first) < 2; child = child.NextSibling {
			if child.Type == html.ElementNode {
				first = append(first, child.Data+"."+attr(child, "class"))
			}
		}
		if strings.Join(first, ",") != "a.skip-link,a.skip-link" {
			t.Errorf("%s starts with %v, want the two skip links", requestPath, first)
		}
	}
	if header != nil {
		var direct []string
		for child := header.FirstChild; child != nil; child = child.NextSibling {
			if child.Type == html.ElementNode {
				direct = append(direct, child.Data+"."+attr(child, "class"))
			}
		}
		want := "a.site-brand,nav.nav-links,label.nav-toggle,div.site-header-actions"
		if strings.Join(direct, ",") != want {
			t.Errorf("%s header children = %v, want %s", requestPath, direct, want)
		}
	}
	for _, form := range elements(root, "form") {
		if strings.EqualFold(attr(form, "method"), http.MethodPost) && !formHasInput(form, "csrf_token") {
			t.Errorf("%s contains POST form without csrf_token", requestPath)
		}
		labels := make(map[string]string)
		for _, control := range formControls(form) {
			if strings.EqualFold(attr(control, "type"), "hidden") || control.Data == "button" {
				continue
			}
			label := controlLabel(form, control)
			if label == "" {
				t.Errorf("%s contains unlabeled %s control %q", requestPath, control.Data, attr(control, "name"))
				continue
			}
			key := strings.ToLower(strings.Join(strings.Fields(label), " "))
			if previous := labels[key]; previous != "" {
				t.Errorf("%s form repeats label %q on controls %q and %q", requestPath, label, previous, attr(control, "name"))
			} else {
				labels[key] = attr(control, "name")
			}
		}
	}
	if isHubPath(requestPath) && breadcrumbCount(root) != 0 {
		t.Errorf("%s is a hub and must not have a breadcrumb", requestPath)
	}
	if hub := pageHub(requestPath); hub != "" && breadcrumbCount(root) != 1 {
		t.Errorf("%s has %d breadcrumbs; want exactly one", requestPath, breadcrumbCount(root))
	} else if hub != "" && breadcrumbTarget(root) != hub {
		t.Errorf("%s breadcrumb targets %q, want %s", requestPath, breadcrumbTarget(root), hub)
	}
}

func assertInternalLink(t *testing.T, s *Server, from, href string) {
	t.Helper()
	if href == "" || strings.HasPrefix(href, "#") || strings.HasPrefix(href, "//") {
		return
	}
	parsed, err := url.Parse(href)
	if err != nil || parsed.IsAbs() || !strings.HasPrefix(parsed.Path, "/") {
		return
	}
	request := httptest.NewRequest(http.MethodGet, parsed.RequestURI(), nil)
	if !s.router.Match(request, &mux.RouteMatch{}) {
		t.Errorf("%s has unresolved internal link %q", from, href)
	}
}

func attr(node *html.Node, key string) string {
	value, _ := attrOK(node, key)
	return value
}

func attrOK(node *html.Node, key string) (string, bool) {
	for _, attribute := range node.Attr {
		if strings.EqualFold(attribute.Key, key) {
			return attribute.Val, true
		}
	}
	return "", false
}

func textContent(node *html.Node) string {
	var output strings.Builder
	var walk func(*html.Node)
	walk = func(current *html.Node) {
		if current.Type == html.TextNode {
			output.WriteString(current.Data)
		}
		for child := current.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
	}
	walk(node)
	return output.String()
}

func firstElement(node *html.Node, name string) *html.Node {
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		if child.Type == html.ElementNode && child.Data == name {
			return child
		}
	}
	return nil
}

func hasAncestorClass(node *html.Node, class string) bool {
	for parent := node.Parent; parent != nil; parent = parent.Parent {
		for _, value := range strings.Fields(attr(parent, "class")) {
			if value == class {
				return true
			}
		}
	}
	return false
}

func elements(root *html.Node, name string) []*html.Node {
	var found []*html.Node
	var walk func(*html.Node)
	walk = func(node *html.Node) {
		if node.Type == html.ElementNode && node.Data == name {
			found = append(found, node)
		}
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
	}
	walk(root)
	return found
}

func elementsWithClass(root *html.Node, class string) []*html.Node {
	var found []*html.Node
	var walk func(*html.Node)
	walk = func(node *html.Node) {
		if node.Type == html.ElementNode && hasClass(node, class) {
			found = append(found, node)
		}
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
	}
	walk(root)
	return found
}

func hasClass(node *html.Node, class string) bool {
	for _, candidate := range strings.Fields(attr(node, "class")) {
		if candidate == class {
			return true
		}
	}
	return false
}

func formControls(form *html.Node) []*html.Node {
	var found []*html.Node
	for _, name := range []string{"input", "textarea", "select", "button"} {
		found = append(found, elements(form, name)...)
	}
	return found
}

func formHasInput(form *html.Node, name string) bool {
	for _, input := range elements(form, "input") {
		if attr(input, "name") == name {
			return true
		}
	}
	return false
}

func controlLabel(form, control *html.Node) string {
	if id := attr(control, "id"); id != "" {
		for _, label := range elements(form, "label") {
			if attr(label, "for") == id {
				return strings.TrimSpace(textContent(label))
			}
		}
	}
	for parent := control.Parent; parent != nil && parent != form; parent = parent.Parent {
		if parent.Type == html.ElementNode && parent.Data == "label" {
			return strings.TrimSpace(textContent(parent))
		}
	}
	return ""
}

func breadcrumbCount(root *html.Node) int {
	count := 0
	for _, nav := range elements(root, "nav") {
		if strings.EqualFold(attr(nav, "aria-label"), "Breadcrumb") {
			count++
		}
	}
	return count
}

func breadcrumbTarget(root *html.Node) string {
	for _, nav := range elements(root, "nav") {
		if strings.EqualFold(attr(nav, "aria-label"), "Breadcrumb") {
			if link := firstElement(nav, "a"); link != nil {
				return attr(link, "href")
			}
		}
	}
	return ""
}

func pageHub(path string) string {
	if strings.HasPrefix(path, "/server/preferences/") {
		return "/server/preferences"
	}
	if strings.HasPrefix(path, "/server/help/") {
		return "/server/help"
	}
	if strings.HasPrefix(path, "/server/security/") {
		return "/server/security"
	}
	return ""
}

func isHubPath(path string) bool {
	return path == "/server/preferences" || path == "/server/help" || path == "/server/security"
}
