package main

import (
	"expvar"
	"net/http"

	"github.com/TarekDTM/RenewableBuddyServer/internal/apidocs"
	"github.com/julienschmidt/httprouter"
)

func (app *application) routes() http.Handler {
	router := httprouter.New()

	router.NotFound = http.HandlerFunc(app.notFoundResponse)
	router.MethodNotAllowed = http.HandlerFunc(app.methodNotAllowedResponse)

	// Who may call a route. Every route below uses one of these, or none
	// when anyone may (sign-up, sign-in, device uploads with their own key).
	signedIn := app.requireAuthenticatedUser
	activated := app.requireActivatedUser
	permitted := func(code string) func(http.HandlerFunc) http.HandlerFunc {
		return func(h http.HandlerFunc) http.HandlerFunc { return app.requirePermission(code, h) }
	}
	admin := permitted(adminPermission)
	tariffWriter := permitted("tariffs:write")

	// Health check and API docs: the OpenAPI spec and a Swagger UI page that renders it
	router.GET("/v1/healthcheck", app.healthCheckHandler)
	router.HandlerFunc(http.MethodGet, "/v1/openapi.yaml", apidocs.Spec)
	router.HandlerFunc(http.MethodGet, "/docs", apidocs.UI("/v1/openapi.yaml"))
	router.HandlerFunc(http.MethodGet, "/docs/:file", apidocs.Assets("/v1/openapi.yaml"))

	// Users and tokens
	router.HandlerFunc(http.MethodPost, "/v1/users", app.registerUserHandler)
	router.HandlerFunc(http.MethodPut, "/v1/users/activated", app.activateUserHandler)
	router.HandlerFunc(http.MethodPut, "/v1/users/password", app.updateUserPasswordHandler)
	router.HandlerFunc(http.MethodGet, "/v1/users/me", signedIn(app.showCurrentUserHandler))
	router.HandlerFunc(http.MethodPost, "/v1/tokens/authentication", app.createAuthenticationTokenHandler)
	router.HandlerFunc(http.MethodDelete, "/v1/tokens/authentication", signedIn(app.deleteAuthenticationTokenHandler))
	router.HandlerFunc(http.MethodPost, "/v1/tokens/activation", app.createActivationTokenHandler)
	router.HandlerFunc(http.MethodPost, "/v1/tokens/password-reset", app.createPasswordResetTokenHandler)

	// Projects: every handler only sees the signed-in user's own projects.
	router.HandlerFunc(http.MethodGet, "/v1/projects", activated(app.listProjectsHandler))
	router.HandlerFunc(http.MethodPost, "/v1/projects", activated(app.createProjectHandler))
	router.HandlerFunc(http.MethodGet, "/v1/projects/:id", activated(app.showProjectHandler))
	router.HandlerFunc(http.MethodPatch, "/v1/projects/:id", activated(app.updateProjectHandler))
	router.HandlerFunc(http.MethodDelete, "/v1/projects/:id", activated(app.deleteProjectHandler))

	// A project's devices
	router.HandlerFunc(http.MethodGet, "/v1/projects/:id/devices", activated(app.listDevicesHandler))
	router.HandlerFunc(http.MethodPost, "/v1/projects/:id/devices", activated(app.createDeviceHandler))
	router.HandlerFunc(http.MethodPatch, "/v1/projects/:id/devices/:device_id", activated(app.updateDeviceHandler))
	router.HandlerFunc(http.MethodDelete, "/v1/projects/:id/devices/:device_id", activated(app.deleteDeviceHandler))
	router.HandlerFunc(http.MethodPost, "/v1/projects/:id/devices/:device_id/key", activated(app.rotateDeviceKeyHandler))

	// Telemetry: devices upload with X-Device-Key; users read their charts,
	// savings and panel health.
	router.HandlerFunc(http.MethodPost, "/v1/telemetry", app.ingestTelemetryHandler)
	router.HandlerFunc(http.MethodGet, "/v1/projects/:id/telemetry", activated(app.projectTelemetryHandler))
	router.HandlerFunc(http.MethodGet, "/v1/projects/:id/telemetry/latest", activated(app.latestTelemetryHandler))
	router.HandlerFunc(http.MethodGet, "/v1/projects/:id/savings", activated(app.projectSavingsHandler))
	router.HandlerFunc(http.MethodGet, "/v1/projects/:id/health", activated(app.projectHealthHandler))

	// Expected solar output for a location (PVGIS, cached per location)
	router.HandlerFunc(http.MethodGet, "/v1/solar-estimate", activated(app.solarEstimateHandler))

	// Tariffs: any activated user can read and price them; editing is an admin task.
	router.HandlerFunc(http.MethodGet, "/v1/tariff-schemes", activated(app.listTariffSchemesHandler))
	router.HandlerFunc(http.MethodGet, "/v1/tariff-schemes/:id", activated(app.showTariffSchemeHandler))
	router.HandlerFunc(http.MethodPost, "/v1/tariff-quote", activated(app.quoteTariffHandler))
	router.HandlerFunc(http.MethodPost, "/v1/tariff-schemes", tariffWriter(app.createTariffSchemeHandler))
	router.HandlerFunc(http.MethodPatch, "/v1/tariff-schemes/:id", tariffWriter(app.updateTariffSchemeHandler))
	router.HandlerFunc(http.MethodDelete, "/v1/tariff-schemes/:id", tariffWriter(app.deleteTariffSchemeHandler))
	router.HandlerFunc(http.MethodPut, "/v1/tariff-schemes/:id/rates", tariffWriter(app.replaceTariffRatesHandler))
	// The older one-list forms of PUT /rates.
	router.HandlerFunc(http.MethodPut, "/v1/tariff-schemes/:id/tiers", tariffWriter(app.replaceTariffRatesHandler))
	router.HandlerFunc(http.MethodPut, "/v1/tariff-schemes/:id/groups", tariffWriter(app.replaceTariffRatesHandler))

	// Energy documents: a shared library; reading and writing need permissions.
	router.HandlerFunc(http.MethodGet, "/v1/energy-documents", permitted("edocs:read")(app.listEnergyDocumentsHandler))
	router.HandlerFunc(http.MethodPost, "/v1/energy-documents", permitted("edocs:write")(app.createEnergyDocumentHandler))
	router.HandlerFunc(http.MethodGet, "/v1/energy-documents/:id", permitted("edocs:read")(app.showEnergyDocumentHandler))
	router.HandlerFunc(http.MethodPatch, "/v1/energy-documents/:id", permitted("edocs:write")(app.updateEnergyDocumentHandler))
	router.HandlerFunc(http.MethodDelete, "/v1/energy-documents/:id", permitted("edocs:write")(app.deleteEnergyDocumentHandler))

	// Admin API (admin dashboard): needs admin:access
	router.HandlerFunc(http.MethodGet, "/v1/admin/stats", admin(app.adminStatsHandler))
	router.HandlerFunc(http.MethodGet, "/v1/admin/users", admin(app.adminListUsersHandler))
	router.HandlerFunc(http.MethodGet, "/v1/admin/users/:id", admin(app.adminShowUserHandler))
	router.HandlerFunc(http.MethodPatch, "/v1/admin/users/:id", admin(app.adminUpdateUserHandler))
	router.HandlerFunc(http.MethodDelete, "/v1/admin/users/:id", admin(app.adminDeleteUserHandler))
	router.HandlerFunc(http.MethodPut, "/v1/admin/users/:id/permissions", admin(app.adminSetPermissionsHandler))
	router.HandlerFunc(http.MethodGet, "/v1/admin/permissions", admin(app.adminListPermissionsHandler))
	router.HandlerFunc(http.MethodGet, "/v1/admin/projects", admin(app.adminListProjectsHandler))
	router.HandlerFunc(http.MethodDelete, "/v1/admin/projects/:id", admin(app.adminDeleteProjectHandler))
	router.HandlerFunc(http.MethodPost, "/v1/admin/seed/tariffs", admin(app.adminSeedTariffsHandler))

	// Server metrics are for operators only.
	router.HandlerFunc(http.MethodGet, "/debug/vars", permitted("metrics:read")(expvar.Handler().ServeHTTP))

	// Middleware, outermost first: each wraps everything listed after it.
	middleware := []func(http.Handler) http.Handler{
		app.metrics,
		app.recoverPanic,
		app.securityHeaders,
		app.enableCORS,
		app.rateLimit,
		app.authenticate,
		app.blockReadOnly,
	}
	var handler http.Handler = router
	for i := len(middleware) - 1; i >= 0; i-- {
		handler = middleware[i](handler)
	}
	return handler
}
