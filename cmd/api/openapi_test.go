package main

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// TestOpenAPICoversRoutes fails when a route in routes.go has no matching
// path and method in internal/apidocs/openapi.yaml, so the Swagger docs
// can't silently fall behind the API.
func TestOpenAPICoversRoutes(t *testing.T) {
	routes, err := os.ReadFile("routes.go")
	if err != nil {
		t.Fatal(err)
	}
	spec, err := os.ReadFile("../../internal/apidocs/openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}

	// path -> the spec text under that path, up to the next path
	paths := map[string]string{}
	pathRX := regexp.MustCompile(`(?m)^  (/\S*):\s*$`)
	locs := pathRX.FindAllSubmatchIndex(spec, -1)
	for i, loc := range locs {
		end := len(spec)
		if i+1 < len(locs) {
			end = locs[i+1][0]
		}
		paths[string(spec[loc[2]:loc[3]])] = string(spec[loc[1]:end])
	}

	routeRX := regexp.MustCompile(`(?:router\.HandlerFunc\(http\.Method(\w+)|router\.(GET|POST|PUT|PATCH|DELETE)\(), "([^"]+)"`)
	paramRX := regexp.MustCompile(`:(\w+)`)
	skip := map[string]bool{"/docs": true, "/docs/:file": true, "/v1/openapi.yaml": true}

	matches := routeRX.FindAllStringSubmatch(string(routes), -1)
	if len(matches) == 0 {
		t.Fatal("found no routes in routes.go")
	}
	for _, m := range matches {
		method := strings.ToLower(m[1] + m[2])
		path := m[3]
		if skip[path] {
			continue
		}
		specPath := paramRX.ReplaceAllString(path, "{$1}")
		body, ok := paths[specPath]
		if !ok {
			t.Errorf("%s %s is not in openapi.yaml", strings.ToUpper(method), specPath)
			continue
		}
		if !regexp.MustCompile(`(?m)^    ` + method + `:`).MatchString(body) {
			t.Errorf("%s %s has no %s operation in openapi.yaml", strings.ToUpper(method), specPath, method)
		}
	}
}
