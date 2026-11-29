package server

import (
	"encoding/json"
	"io"
	"log"
	"net/http"
	"sort"
	"strings"

	"github.com/apimgr/anime/src/common/i18n"
	graphqlapi "github.com/apimgr/anime/src/graphql"
	"github.com/apimgr/anime/src/swagger"
)

type graphQLRequest struct {
	Query string `json:"query"`
}

func openAPIDocument(languages ...string) map[string]interface{} {
	return swagger.Document(languages...)
}

// handleOpenAPI serves the machine-readable contract for the public API.
func (s *Server) handleOpenAPI(w http.ResponseWriter, r *http.Request) {
	if err := swagger.WriteDocument(w, s.resolvedLanguage(r)); err != nil {
		log.Printf("Error writing OpenAPI document: %v", err)
	}
}

func apiRouteIndex() []string {
	paths, _ := openAPIDocument()["paths"].(map[string]interface{})
	routes := make([]string, 0, len(paths))
	for path := range paths {
		if strings.HasPrefix(path, "/api/v1/") && !strings.Contains(path, "/server/metrics") {
			routes = append(routes, path)
		}
	}
	sort.Strings(routes)
	return routes
}

// handleSwaggerUI provides API documentation without a third-party runtime dependency.
func (s *Server) handleSwaggerUI(w http.ResponseWriter, r *http.Request) {
	language := s.resolvedLanguage(r)
	data := map[string]interface{}{
		"Title": i18n.Translate(language, "info.swagger.title"), "Description": i18n.Translate(language, "info.swagger.description"),
		"ContentTemplate": "swagger-content", "Page": "api", "Version": Version,
	}
	if err := s.renderPage(w, r, data); err != nil {
		log.Printf("Error rendering API documentation page: %v", err)
	}
}

// handleGraphQLUI exposes a small, self-hosted query explorer.
func (s *Server) handleGraphQLUI(w http.ResponseWriter, r *http.Request) {
	language := s.resolvedLanguage(r)
	data := map[string]interface{}{
		"Title": i18n.Translate(language, "info.graphql.title"), "Description": i18n.Translate(language, "info.graphql.description"),
		"ContentTemplate": "graphql-content", "Page": "graphql", "Version": Version,
	}
	if err := s.renderPage(w, r, data); err != nil {
		log.Printf("Error rendering GraphQL page: %v", err)
	}
}

// handleGraphQL executes read-only queries against the embedded quote collection.
func (s *Server) handleGraphQL(w http.ResponseWriter, r *http.Request) {
	language := s.resolvedLanguage(r)
	translate := func(key string) string { return i18n.Translate(language, key) }
	problem := func(w http.ResponseWriter, status int, key string) { writeProblem(w, status, translate(key)) }
	var input graphQLRequest
	switch r.Method {
	case http.MethodGet:
		input.Query = r.URL.Query().Get("query")
	case http.MethodPost:
		if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
			problem(w, http.StatusUnsupportedMediaType, "errors.graphql_content_type")
			return
		}
		decoder := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&input); err != nil {
			problem(w, http.StatusBadRequest, "errors.graphql_invalid_request")
			return
		}
	default:
		w.Header().Set("Allow", "GET, POST")
		problem(w, http.StatusMethodNotAllowed, "errors.method_not_allowed")
		return
	}
	if strings.TrimSpace(input.Query) == "" {
		problem(w, http.StatusBadRequest, "errors.graphql_query_required")
		return
	}
	schema, err := graphqlapi.NewSchema(s.animeService, translate)
	if err != nil {
		problem(w, http.StatusInternalServerError, "errors.graphql_schema_unavailable")
		return
	}
	result := graphqlapi.Execute(schema, input.Query, r.Context())
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	if err := json.NewEncoder(w).Encode(result); err != nil {
		return
	}
}
