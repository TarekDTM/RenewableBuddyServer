// Package apidocs serves the API's OpenAPI description and a Swagger UI page
// that renders it. The spec is embedded in the binary, so the docs always
// match the build that serves them.
package apidocs

import (
	"embed"
	"net/http"
	"path"
	"strconv"
)

//go:embed openapi.yaml
var spec []byte

// Spec serves openapi.yaml.
func Spec(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/yaml; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = w.Write(spec)
}

// Swagger UI 5.36.0 (Apache-2.0, see swaggerui/LICENSE) is embedded too,
// so the docs page needs nothing from other sites. To upgrade, replace the
// files in swaggerui/ with the same files from a newer swagger-ui-dist.
//
//go:embed swaggerui/swagger-ui.css swaggerui/swagger-ui-bundle.js
var assets embed.FS

// assetTypes maps the files served under /docs/ to their content types.
var assetTypes = map[string]string{
	"swagger-ui.css":       "text/css; charset=utf-8",
	"swagger-ui-bundle.js": "text/javascript; charset=utf-8",
}

// UI serves the Swagger UI page for the spec at specURL (GET /docs).
func UI(specURL string) http.HandlerFunc {
	page := []byte(`<!DOCTYPE html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>Renewable Buddy API docs</title>
  <link rel="stylesheet" href="/docs/swagger-ui.css">
</head>
<body>
  <div id="swagger-ui"></div>
  <script src="/docs/swagger-ui-bundle.js"></script>
  <script src="/docs/init.js"></script>
</body>
</html>`)
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		_, _ = w.Write(page)
	}
}

// Assets serves Swagger UI's files and the script that starts it
// (GET /docs/:file). It is a separate file rather than an inline script, so
// the page's Content-Security-Policy can refuse inline scripts.
func Assets(specURL string) http.HandlerFunc {
	initJS := []byte(`window.ui = SwaggerUIBundle({
  url: ` + strconv.Quote(specURL) + `,
  dom_id: "#swagger-ui",
  deepLinking: true,
  persistAuthorization: true,
  tryItOutEnabled: true,
});
`)
	return func(w http.ResponseWriter, r *http.Request) {
		name := path.Base(r.URL.Path)
		if name == "init.js" {
			w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
			w.Header().Set("Cache-Control", "no-cache")
			_, _ = w.Write(initJS)
			return
		}
		ct, ok := assetTypes[name]
		if !ok {
			http.NotFound(w, r)
			return
		}
		b, err := assets.ReadFile("swaggerui/" + name)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", ct)
		w.Header().Set("Cache-Control", "public, max-age=86400")
		_, _ = w.Write(b)
	}
}
