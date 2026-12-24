package server

import (
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/gorilla/mux"
)

var apiMethodPattern = regexp.MustCompile(`^(GET|POST|PUT|PATCH|DELETE)(\s*[,/]\s*(GET|POST|PUT|PATCH|DELETE))*$`)
var apiOperationMethodPattern = regexp.MustCompile(`^(GET|POST|PUT|PATCH|DELETE|HEAD|OPTIONS)$`)
var apiMethodSeparatorPattern = regexp.MustCompile(`\s*[,/]\s*`)
var apiPathAlternatives = regexp.MustCompile(`\{([^{}]*,[^{}]*)\}`)
var apiPathPattern = regexp.MustCompile("`([^`]+)`")

func TestAPIRouteContractDrift(t *testing.T) {
	server := newTestServer(t)
	registered := make(map[string]map[string]bool)
	err := server.router.Walk(func(route *mux.Route, _ *mux.Router, _ []*mux.Route) error {
		path, err := route.GetPathTemplate()
		if err != nil || !isContractAPIRoute(path) {
			return nil
		}
		methods, err := route.GetMethods()
		if err != nil {
			return nil
		}
		for _, method := range methods {
			addContractMethod(registered, path, method)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk API router: %v", err)
	}

	documented, ok := openAPIDocument()["paths"].(map[string]interface{})
	if !ok {
		t.Fatal("OpenAPI document has no paths map")
	}
	openAPI := make(map[string]map[string]bool)
	conditional := make(map[string]bool)
	for path, rawOperations := range documented {
		if !isContractAPIRoute(path) {
			continue
		}
		operations, ok := rawOperations.(map[string]interface{})
		if !ok {
			t.Errorf("OpenAPI path %s has invalid operations", path)
			continue
		}
		for method := range operations {
			if apiOperationMethodPattern.MatchString(strings.ToUpper(method)) {
				addContractMethod(openAPI, path, strings.ToUpper(method))
				if operation, ok := operations[method].(map[string]interface{}); ok {
					if _, ok := operation["x-mounted-when"]; ok {
						conditional[path+" "+strings.ToUpper(method)] = true
					}
				}
			}
		}
	}

	for path, methods := range registered {
		for method := range methods {
			if !openAPI[path][method] {
				t.Errorf("registered route %s %s is missing from OpenAPI", method, path)
			}
		}
	}
	for path, methods := range openAPI {
		for method := range methods {
			if !registered[path][method] && !conditional[path+" "+method] {
				t.Errorf("OpenAPI route %s %s is not registered", method, path)
			}
		}
	}

	idea, err := os.ReadFile("../../IDEA.md")
	if err != nil {
		t.Fatalf("read IDEA.md API inventory: %v", err)
	}
	want := parseIDEAAPIRoutes(string(idea))
	if len(want) == 0 {
		t.Fatal("IDEA.md has no parseable ### API routes inventory")
	}
	for route := range want {
		path, method := splitContractRoute(route)
		if !registered[path][method] {
			t.Errorf("IDEA.md route %s is not registered", route)
		}
		if !openAPI[path][method] {
			t.Errorf("IDEA.md route %s is missing from OpenAPI", route)
		}
	}

	ai, err := os.ReadFile("../../AI.md")
	if err != nil {
		t.Fatalf("read AI.md template routes: %v", err)
	}
	templateRoutes := parseAITemplateRoutes(string(ai))
	if len(templateRoutes) == 0 {
		t.Fatal("AI.md has no parseable template route inventory")
	}
	contract := make(map[string]bool, len(want)+len(templateRoutes))
	for route := range want {
		contract[route] = true
	}
	for route := range templateRoutes {
		contract[route] = true
		path, method := splitContractRoute(route)
		if !contractRoutesContain(registered, path, method) && !contractDocumentOperationIsConditional(conditional, path, method) {
			t.Errorf("AI.md template route %s is not registered and has no mounted condition", route)
		}
		if !contractDocumentContains(openAPI, path, method) {
			t.Errorf("AI.md template route %s is missing from OpenAPI", route)
		}
	}
	for path, methods := range registered {
		for method := range methods {
			if !contractInventoryContains(contract, path, method) {
				t.Errorf("registered route %s %s is missing from AI.md and IDEA.md", method, path)
			}
		}
	}
	for path, methods := range openAPI {
		for method := range methods {
			if !contractInventoryContains(contract, path, method) {
				t.Errorf("OpenAPI route %s %s is missing from AI.md and IDEA.md", method, path)
			}
		}
	}
}

func isContractAPIRoute(path string) bool {
	return strings.HasPrefix(path, "/api/") || path == "/api/v1" ||
		strings.HasPrefix(path, "/cli/binaries/") || path == "/mcp"
}

func addContractMethod(routes map[string]map[string]bool, path, method string) {
	if routes[path] == nil {
		routes[path] = make(map[string]bool)
	}
	routes[path][method] = true
}

func parseIDEAAPIRoutes(idea string) map[string]bool {
	routes := make(map[string]bool)
	inInventory := false
	for _, line := range strings.Split(idea, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "### ") {
			inInventory = trimmed == "### API routes"
			continue
		}
		if !inInventory || !strings.HasPrefix(trimmed, "|") {
			continue
		}
		cells := strings.Split(trimmed, "|")
		if len(cells) < 4 {
			continue
		}
		methods := strings.TrimSpace(cells[1])
		pathCell := strings.TrimSpace(cells[2])
		if !apiMethodPattern.MatchString(methods) {
			continue
		}
		for _, pathMatch := range apiPathPattern.FindAllStringSubmatch(pathCell, -1) {
			for _, candidate := range expandContractPath(pathMatch[1]) {
				for _, method := range strings.Split(methods, ",") {
					routes[strings.TrimSpace(method)+" "+candidate] = true
				}
			}
		}
	}
	return routes
}

func parseAITemplateRoutes(ai string) map[string]bool {
	routes := make(map[string]bool)
	for _, line := range strings.Split(ai, "\n") {
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, "|") {
			continue
		}
		cells := strings.Split(trimmed, "|")
		if len(cells) < 4 {
			continue
		}
		methods := strings.TrimSpace(cells[2])
		if !apiMethodPattern.MatchString(methods) {
			continue
		}
		for _, pathMatch := range apiPathPattern.FindAllStringSubmatch(strings.TrimSpace(cells[1]), -1) {
			path := pathMatch[1]
			if !strings.HasPrefix(path, "/") {
				continue
			}
			for _, candidate := range expandContractPath(path) {
				for _, expanded := range expandOptionalContractPath(candidate) {
					if isContractAPIRoute(expanded) {
						for _, method := range apiMethodSeparatorPattern.Split(methods, -1) {
							routes[strings.TrimSpace(method)+" "+expanded] = true
						}
					}
				}
			}
		}
	}
	return routes
}

func contractDocumentContains(document map[string]map[string]bool, path, method string) bool {
	for candidate, methods := range document {
		if contractPathMatches(candidate, path) && methods[method] {
			return true
		}
	}
	return false
}

func contractDocumentOperationIsConditional(conditional map[string]bool, path, method string) bool {
	for route := range conditional {
		separator := strings.LastIndexByte(route, ' ')
		if separator < 0 || route[separator+1:] != method {
			continue
		}
		if contractPathMatches(route[:separator], path) {
			return true
		}
	}
	return false
}

func contractRoutesContain(routes map[string]map[string]bool, path, method string) bool {
	for candidate, methods := range routes {
		if contractPathMatches(candidate, path) && methods[method] {
			return true
		}
	}
	return false
}

func contractInventoryContains(inventory map[string]bool, path, method string) bool {
	for route := range inventory {
		candidate, candidateMethod := splitContractRoute(route)
		if candidateMethod == method && contractPathMatches(candidate, path) {
			return true
		}
	}
	return false
}

func contractPathMatches(pattern, candidate string) bool {
	patternParts := strings.Split(strings.Trim(pattern, "/"), "/")
	candidateParts := strings.Split(strings.Trim(candidate, "/"), "/")
	if len(patternParts) != len(candidateParts) {
		return false
	}
	for index, part := range patternParts {
		other := candidateParts[index]
		if isContractParameter(part) || isContractParameter(other) {
			continue
		}
		if part != other {
			return false
		}
	}
	return true
}

func expandOptionalContractPath(path string) []string {
	start := strings.IndexByte(path, '[')
	if start < 0 {
		return []string{path}
	}
	end := strings.IndexByte(path[start+1:], ']')
	if end < 0 {
		return []string{path}
	}
	end += start + 1
	optional := path[start+1 : end]
	without := path[:start] + path[end+1:]
	with := path[:start] + optional + path[end+1:]
	return append(expandOptionalContractPath(without), expandOptionalContractPath(with)...)
}

func isContractParameter(segment string) bool {
	return strings.HasPrefix(segment, "{") && strings.HasSuffix(segment, "}")
}

func expandContractPath(path string) []string {
	location := apiPathAlternatives.FindStringSubmatchIndex(path)
	if location == nil {
		return []string{path}
	}
	var expanded []string
	for _, choice := range strings.Split(path[location[2]:location[3]], ",") {
		candidate := path[:location[0]] + strings.TrimSpace(choice) + path[location[1]:]
		expanded = append(expanded, expandContractPath(candidate)...)
	}
	return expanded
}

func splitContractRoute(route string) (string, string) {
	parts := strings.SplitN(route, " ", 2)
	return parts[1], parts[0]
}
