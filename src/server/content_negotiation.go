package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"html"
	"mime"
	"net/http"
	"sort"
	"strings"

	htmltoken "golang.org/x/net/html"
)

func contentNegotiationMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isMCPRoute(r.URL.Path) || isFixedDiscoveryRoute(r.URL.Path) {
			next.ServeHTTP(w, r)
			return
		}
		accept := r.Header.Get("Accept")
		if acceptsMediaType(accept, "application/json") ||
			(!strings.HasPrefix(r.URL.Path, "/api/") && acceptsMediaType(accept, "text/html")) {
			next.ServeHTTP(w, r)
			return
		}
		plainText := acceptsMediaType(accept, "text/plain")
		if !plainText {
			userAgent := strings.ToLower(r.UserAgent())
			plainText = isHTTPTool(userAgent) || (strings.HasPrefix(r.URL.Path, "/api/") && isDocsTextBrowser(r))
		}
		if !plainText {
			next.ServeHTTP(w, r)
			return
		}

		recorder := newResponseRecorder()
		next.ServeHTTP(recorder, r)
		for key, values := range recorder.header {
			for _, value := range values {
				w.Header().Add(key, value)
			}
		}
		w.Header().Add("Vary", "Accept")
		body := recorder.body.Bytes()
		contentType := recorder.header.Get("Content-Type")
		if contentType == "" && len(body) > 0 {
			contentType = http.DetectContentType(body)
		}
		switch {
		case strings.Contains(contentType, "application/json"):
			body = jsonAsText(body)
		case strings.Contains(contentType, "text/html"):
			body = htmlAsText(body)
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(recorder.status)
		_, _ = w.Write(body)
	})
}

func isHTTPTool(userAgent string) bool {
	for _, marker := range []string{"curl/", "wget/", "httpie/", "httpie ", "fetch/"} {
		if strings.Contains(userAgent, marker) {
			return true
		}
	}
	return false
}

func isFixedDiscoveryRoute(path string) bool {
	return path == "/robots.txt" || path == "/sitemap.xml" || strings.HasPrefix(path, "/sitemap-") || path == "/feed.xml" || path == "/rss.xml" || path == "/.well-known/security.txt" || path == "/.well-known/llms.txt" || path == "/llms.txt" || strings.HasPrefix(path, "/locales/")
}

func isMCPRoute(path string) bool {
	return path == "/mcp" || path == "/api/mcp" || path == "/api/v1/server/mcp"
}

type responseRecorder struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func newResponseRecorder() *responseRecorder {
	return &responseRecorder{header: make(http.Header), status: http.StatusOK}
}

func (r *responseRecorder) Header() http.Header { return r.header }
func (r *responseRecorder) WriteHeader(status int) {
	if r.status == http.StatusOK {
		r.status = status
	}
}
func (r *responseRecorder) Write(body []byte) (int, error) { return r.body.Write(body) }

func prefersPlainText(header string) bool {
	return acceptsMediaType(header, "text/plain") &&
		!acceptsMediaType(header, "application/json") &&
		!acceptsMediaType(header, "text/html")
}

func acceptsMediaType(header, expected string) bool {
	for _, part := range strings.Split(header, ",") {
		mediaType, params, err := mime.ParseMediaType(strings.TrimSpace(part))
		if err != nil || mediaType != expected {
			continue
		}
		if value, ok := params["q"]; ok {
			var quality float64
			if _, err := fmt.Sscanf(value, "%f", &quality); err != nil || quality <= 0 || quality > 1 {
				continue
			}
		}
		return true
	}
	return false
}

func jsonAsText(body []byte) []byte {
	var value interface{}
	if err := json.Unmarshal(body, &value); err != nil {
		return bytes.TrimSpace(body)
	}
	if envelope, ok := value.(map[string]interface{}); ok {
		if valid, exists := envelope["ok"].(bool); exists && !valid {
			code, _ := envelope["error"].(string)
			message, _ := envelope["message"].(string)
			return []byte(fmt.Sprintf("ERROR: %s: %s\n", code, message))
		}
		if valid, exists := envelope["ok"].(bool); exists && valid {
			message, _ := envelope["message"].(string)
			if message == "" {
				message = "Retrieved successfully"
			}
			if data, exists := envelope["data"]; exists {
				value = data
			}
			var output strings.Builder
			fmt.Fprintf(&output, "OK: %s\n", message)
			appendPlainValue(&output, value, 0, "")
			return []byte(strings.TrimSpace(output.String()))
		}
	}
	var output strings.Builder
	appendPlainValue(&output, value, 0, "")
	return []byte(strings.TrimSpace(output.String()))
}

func appendPlainValue(output *strings.Builder, value interface{}, depth int, prefix string) {
	indent := strings.Repeat("  ", depth)
	switch typed := value.(type) {
	case map[string]interface{}:
		keys := make([]string, 0, len(typed))
		for key := range typed {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			appendPlainValue(output, typed[key], depth+1, indent+key+": ")
		}
	case []interface{}:
		if len(typed) == 0 {
			_, _ = fmt.Fprintln(output, prefix+"[]")
			return
		}
		for _, item := range typed {
			appendPlainValue(output, item, depth+1, indent+"- ")
		}
	default:
		_, _ = fmt.Fprint(output, prefix, typed)
		output.WriteByte('\n')
	}
}

func htmlAsText(body []byte) []byte {
	tokenizer := htmltoken.NewTokenizer(bytes.NewReader(body))
	var output strings.Builder
	skip := 0
	for {
		tokenType := tokenizer.Next()
		if tokenType == htmltoken.ErrorToken {
			break
		}
		token := tokenizer.Token()
		switch tokenType {
		case htmltoken.StartTagToken, htmltoken.SelfClosingTagToken:
			name := strings.ToLower(token.Data)
			if name == "script" || name == "style" {
				skip++
			}
			if skip == 0 && isBlockTag(name) {
				output.WriteByte('\n')
			}
		case htmltoken.EndTagToken:
			name := strings.ToLower(token.Data)
			if (name == "script" || name == "style") && skip > 0 {
				skip--
			}
			if skip == 0 && isBlockTag(name) {
				output.WriteByte('\n')
			}
		case htmltoken.TextToken:
			if skip == 0 {
				output.WriteString(html.UnescapeString(string(token.Data)))
			}
		}
	}
	lines := strings.Split(output.String(), "\n")
	clean := make([]string, 0, len(lines))
	for _, line := range lines {
		line = strings.Join(strings.Fields(line), " ")
		if line != "" {
			clean = append(clean, line)
		}
	}
	return []byte(strings.Join(clean, "\n") + "\n")
}

func isBlockTag(name string) bool {
	switch name {
	case "address", "article", "aside", "blockquote", "br", "dd", "div", "dl", "dt", "fieldset", "figcaption", "figure", "footer", "form", "h1", "h2", "h3", "h4", "h5", "h6", "header", "hr", "li", "main", "nav", "ol", "p", "pre", "section", "table", "tr", "ul":
		return true
	default:
		return false
	}
}
