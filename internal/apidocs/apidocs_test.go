package apidocs

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSpec(t *testing.T) {
	rec := httptest.NewRecorder()
	Spec(rec, httptest.NewRequest("GET", "/v1/openapi.yaml", nil))

	if rec.Code != 200 {
		t.Fatalf("status %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/yaml") {
		t.Errorf("Content-Type %q", ct)
	}
	if !strings.HasPrefix(rec.Body.String(), "openapi: 3.") {
		t.Errorf("body does not start with an OpenAPI version")
	}
}

func TestUI(t *testing.T) {
	rec := httptest.NewRecorder()
	UI("/v1/openapi.yaml")(rec, httptest.NewRequest("GET", "/docs", nil))

	if rec.Code != 200 {
		t.Fatalf("status %d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{"/docs/swagger-ui.css", "/docs/swagger-ui-bundle.js", "/docs/init.js"} {
		if !strings.Contains(body, want) {
			t.Errorf("page is missing %q", want)
		}
	}
	if strings.Contains(body, "https://") {
		t.Errorf("page loads something from another site")
	}
}

func TestAssets(t *testing.T) {
	h := Assets("/v1/openapi.yaml")
	for file, want := range map[string]string{
		"swagger-ui.css":       "text/css",
		"swagger-ui-bundle.js": "text/javascript",
		"init.js":              "text/javascript",
	} {
		rec := httptest.NewRecorder()
		h(rec, httptest.NewRequest("GET", "/docs/"+file, nil))
		if rec.Code != 200 || !strings.HasPrefix(rec.Header().Get("Content-Type"), want) || rec.Body.Len() == 0 {
			t.Errorf("%s: status %d, type %q, %d bytes", file, rec.Code, rec.Header().Get("Content-Type"), rec.Body.Len())
		}
	}
	rec := httptest.NewRecorder()
	h(rec, httptest.NewRequest("GET", "/docs/init.js", nil))
	if !strings.Contains(rec.Body.String(), `url: "/v1/openapi.yaml"`) {
		t.Errorf("init.js does not point at the spec")
	}
	for _, bad := range []string{"LICENSE", "..%2Fapidocs.go", "nope.js"} {
		rec := httptest.NewRecorder()
		h(rec, httptest.NewRequest("GET", "/docs/"+bad, nil))
		if rec.Code != 404 {
			t.Errorf("/docs/%s: status %d, want 404", bad, rec.Code)
		}
	}
}
