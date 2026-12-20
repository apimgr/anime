package server

import (
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/apimgr/anime/src/common/i18n"
)

type homepageData struct {
	Title         string            `json:"title"`
	Description   string            `json:"description"`
	Badge         *homepageBadge    `json:"badge"`
	LeadComponent *string           `json:"lead_component"`
	Actions       []homepageAction  `json:"actions"`
	Stats         []homepageStat    `json:"stats"`
	Sections      []homepageSection `json:"sections"`
}

type homepageBadge struct {
	Label  string `json:"label"`
	Status string `json:"status"`
}

type homepageAction struct {
	ID      string `json:"id"`
	Label   string `json:"label"`
	URL     string `json:"url"`
	Primary bool   `json:"primary"`
}

type homepageStat struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Value string `json:"value"`
}

type homepageSection struct {
	ID          string            `json:"id"`
	Title       string            `json:"title"`
	Description string            `json:"description"`
	Items       []homepageItem    `json:"items,omitempty"`
	Commands    []homepageCommand `json:"commands,omitempty"`
	Component   string            `json:"component,omitempty"`
}

type homepageItem struct {
	ID          string  `json:"id"`
	Label       string  `json:"label"`
	URL         *string `json:"url"`
	Description string  `json:"description"`
}

type homepageCommand struct {
	ID      string `json:"id"`
	Lang    string `json:"lang"`
	Command string `json:"command"`
}

var homepageSlug = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*$`)

func homepageBaseURL(r *http.Request, basePath string) string {
	if trustedProxyRequest(r) {
		for _, name := range []string{"X-Forwarded-Prefix", "X-Forwarded-Path", "X-Script-Name"} {
			candidate := strings.TrimSpace(strings.Split(r.Header.Get(name), ",")[0])
			if validHomepageBasePath(candidate) {
				basePath = candidate
				break
			}
		}
	}
	basePath = strings.TrimRight(strings.TrimSpace(basePath), "/")
	if basePath == "" || basePath == "/" || !validHomepageBasePath(basePath) {
		return requestOrigin(r)
	}
	return requestOrigin(r) + basePath
}

func validHomepageBasePath(value string) bool {
	if value == "" || value == "/" {
		return true
	}
	if !strings.HasPrefix(value, "/") || strings.HasPrefix(value, "//") || strings.ContainsAny(value, `\?#`) {
		return false
	}
	parsed, err := url.Parse(value)
	return err == nil && !parsed.IsAbs() && parsed.Host == ""
}

func validateHomepageURL(value string) (*string, error) {
	parsed, err := url.Parse(value)
	if err != nil {
		return nil, fmt.Errorf("invalid homepage URL %q", value)
	}
	if parsed.IsAbs() {
		if strings.EqualFold(parsed.Scheme, "https") && parsed.Host != "" && parsed.User == nil {
			return &value, nil
		}
		return nil, fmt.Errorf("invalid homepage URL %q", value)
	}
	if !strings.HasPrefix(value, "/") || strings.HasPrefix(value, "//") || strings.Contains(value, `\`) || parsed.Host != "" {
		return nil, fmt.Errorf("invalid homepage URL %q", value)
	}
	return &value, nil
}

func buildHomepage(language string, totalQuotes int, baseURL string) (homepageData, error) {
	translate := func(key string) string { return i18n.Translate(language, key) }
	parsedBaseURL, err := url.Parse(baseURL)
	if err != nil || parsedBaseURL.Host == "" {
		return homepageData{}, fmt.Errorf("invalid homepage base URL")
	}
	basePath := strings.TrimRight(parsedBaseURL.Path, "/")
	prefixLocalURL := func(value string) string {
		if strings.HasPrefix(value, "/") && !strings.HasPrefix(value, "//") {
			return basePath + value
		}
		return value
	}
	item := func(id, labelKey, descriptionKey, target string) (homepageItem, error) {
		if !homepageSlug.MatchString(id) {
			return homepageItem{}, fmt.Errorf("invalid homepage item id %q", id)
		}
		var href *string
		var err error
		if target != "" {
			href, err = validateHomepageURL(target)
			if err == nil {
				*href = prefixLocalURL(*href)
			}
		}
		return homepageItem{ID: id, Label: translate(labelKey), URL: href, Description: translate(descriptionKey)}, err
	}
	items := make([]homepageItem, 0, 3)
	for _, definition := range []struct{ id, label, description, target string }{
		{"random", "random", "random_description", "/api/v1/random"},
		{"collection", "collection", "collection_description", "/quotes"},
		{"api", "api", "api_description", "/server/docs/swagger"},
	} {
		value, err := item(definition.id, "homepage.sections.explore.items."+definition.id+".label", "homepage.sections.explore.items."+definition.id+".description", definition.target)
		if err != nil {
			return homepageData{}, err
		}
		items = append(items, value)
	}
	sectionIDs := make(map[string]struct{}, 2)
	for _, definition := range []struct{ id, title, description string }{
		{"explore", "homepage.sections.explore.title", "homepage.sections.explore.description"},
		{"quick-start", "homepage.sections.quick-start.title", "homepage.sections.quick-start.description"},
	} {
		if !homepageSlug.MatchString(definition.id) {
			return homepageData{}, fmt.Errorf("invalid homepage section id %q", definition.id)
		}
		if _, exists := sectionIDs[definition.id]; exists {
			return homepageData{}, fmt.Errorf("duplicate homepage section id %q", definition.id)
		}
		sectionIDs[definition.id] = struct{}{}
	}
	actions := []homepageAction{
		{ID: "quotes", Label: translate("homepage.actions.quotes.label"), URL: prefixLocalURL("/quotes"), Primary: true},
		{ID: "api-docs", Label: translate("homepage.actions.api-docs.label"), URL: prefixLocalURL("/server/docs/swagger")},
	}
	for _, action := range actions {
		if !homepageSlug.MatchString(action.ID) {
			return homepageData{}, fmt.Errorf("invalid homepage action id %q", action.ID)
		}
		if _, err := validateHomepageURL(action.URL); err != nil {
			return homepageData{}, err
		}
	}
	baseURL = strings.TrimRight(baseURL, "/")
	return homepageData{
		Title:       translate("homepage.title"),
		Description: translate("homepage.description"),
		Actions:     actions,
		Stats:       []homepageStat{{ID: "quotes", Label: translate("homepage.stats.quotes.label"), Value: i18n.TranslateFormat(language, "homepage.stats.quotes.value", map[string]string{"count": fmt.Sprint(totalQuotes)})}},
		Sections: []homepageSection{
			{ID: "explore", Title: translate("homepage.sections.explore.title"), Description: translate("homepage.sections.explore.description"), Items: items},
			{ID: "quick-start", Title: translate("homepage.sections.quick-start.title"), Description: translate("homepage.sections.quick-start.description"), Commands: []homepageCommand{{ID: "random", Lang: "bash", Command: "curl " + baseURL + "/api/v1/random"}, {ID: "quotes", Lang: "bash", Command: "curl " + baseURL + "/api/v1/quotes"}}},
		},
	}, nil
}
