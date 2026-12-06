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
	for _, want := range []string{`url: "/v1/openapi.yaml"`, "SwaggerUIBundle", "swagger-ui.css"} {
		if !strings.Contains(body, want) {
			t.Errorf("page is missing %q", want)
		}
	}
}
