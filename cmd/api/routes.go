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

	// Health check
	router.GET("/v1/healthcheck", app.healthCheckHandler)

	// API docs: the OpenAPI spec and a Swagger UI page that renders it
	router.HandlerFunc(http.MethodGet, "/v1/openapi.yaml", apidocs.Spec)
	router.HandlerFunc(http.MethodGet, "/docs", apidocs.UI("/v1/openapi.yaml"))
	router.HandlerFunc(http.MethodGet, "/docs/:file", apidocs.Assets("/v1/openapi.yaml"))

	// Energy documents: a shared library; reading and writing need permissions.
	router.HandlerFunc(http.MethodGet, "/v1/energy-documents", app.requirePermission("edocs:read", app.listEnergyDocuments))
	router.HandlerFunc(http.MethodPost, "/v1/energy-documents", app.requirePermission("edocs:write", app.createEnergyDocumentHandler))
	router.HandlerFunc(http.MethodGet, "/v1/energy-documents/:id", app.requirePermission("edocs:read", app.showEnergyDocumentHandler))
	router.HandlerFunc(http.MethodPatch, "/v1/energy-documents/:id", app.requirePermission("edocs:write", app.updateEnergyDocument))
	router.HandlerFunc(http.MethodDelete, "/v1/energy-documents/:id", app.requirePermission("edocs:write", app.deleteEnergyDocument))

	// Tariff schemes: any activated user can read them; editing is an admin task.
	router.HandlerFunc(http.MethodGet, "/v1/tariff-schemes", app.requireActivatedUser(app.listTariffSchemesHandler))
	router.HandlerFunc(http.MethodPost, "/v1/tariff-schemes", app.requirePermission("tariffs:write", app.createTariffSchemeHandler))
	router.HandlerFunc(http.MethodGet, "/v1/tariff-schemes/:id", app.requireActivatedUser(app.showTariffSchemeHandler))
	router.HandlerFunc(http.MethodPost, "/v1/tariff-quote", app.requireActivatedUser(app.quoteTariffHandler))
	router.HandlerFunc(http.MethodPatch, "/v1/tariff-schemes/:id", app.requirePermission("tariffs:write", app.updateTariffSchemeHandler))
	router.HandlerFunc(http.MethodDelete, "/v1/tariff-schemes/:id", app.requirePermission("tariffs:write", app.deleteTariffSchemeHandler))
	router.HandlerFunc(http.MethodPut, "/v1/tariff-schemes/:id/tiers", app.requirePermission("tariffs:write", app.replaceTariffTiersHandler))
	router.HandlerFunc(http.MethodPut, "/v1/tariff-schemes/:id/groups", app.requirePermission("tariffs:write", app.replaceTariffGroupsHandler))

	// Projects: every handler only sees the signed-in user's own projects.
	router.HandlerFunc(http.MethodGet, "/v1/projects", app.requireActivatedUser(app.listProjectsHandler))
	router.HandlerFunc(http.MethodPost, "/v1/projects", app.requireActivatedUser(app.createProjectHandler))
	router.HandlerFunc(http.MethodGet, "/v1/projects/:id", app.requireActivatedUser(app.showProjectHandler))
	router.HandlerFunc(http.MethodPatch, "/v1/projects/:id", app.requireActivatedUser(app.updateProjectHandler))
	router.HandlerFunc(http.MethodDelete, "/v1/projects/:id", app.requireActivatedUser(app.deleteProjectHandler))

	// Devices of a project
	router.HandlerFunc(http.MethodGet, "/v1/projects/:id/devices", app.requireActivatedUser(app.listDevicesHandler))
	router.HandlerFunc(http.MethodPost, "/v1/projects/:id/devices", app.requireActivatedUser(app.createDeviceHandler))
	router.HandlerFunc(http.MethodPatch, "/v1/projects/:id/devices/:device_id", app.requireActivatedUser(app.updateDeviceHandler))
	router.HandlerFunc(http.MethodDelete, "/v1/projects/:id/devices/:device_id", app.requireActivatedUser(app.deleteDeviceHandler))
	router.HandlerFunc(http.MethodPost, "/v1/projects/:id/devices/:device_id/key", app.requireActivatedUser(app.rotateDeviceKeyHandler))

	// Telemetry: devices upload with X-Device-Key; users read their charts.
	router.HandlerFunc(http.MethodPost, "/v1/telemetry", app.ingestTelemetryHandler)
	router.HandlerFunc(http.MethodGet, "/v1/projects/:id/telemetry", app.requireActivatedUser(app.projectTelemetryHandler))
	router.HandlerFunc(http.MethodGet, "/v1/projects/:id/telemetry/latest", app.requireActivatedUser(app.latestTelemetryHandler))
	router.HandlerFunc(http.MethodGet, "/v1/projects/:id/savings", app.requireActivatedUser(app.projectSavingsHandler))
	router.HandlerFunc(http.MethodGet, "/v1/projects/:id/health", app.requireActivatedUser(app.projectHealthHandler))

	// Expected solar output for a location (PVGIS, cached per location)
	router.HandlerFunc(http.MethodGet, "/v1/solar-estimate", app.requireActivatedUser(app.solarEstimateHandler))

	// Admin API (admin dashboard): needs admin:access
	admin := func(h http.HandlerFunc) http.HandlerFunc { return app.requirePermission(adminPermission, h) }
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

	// Users
	router.HandlerFunc(http.MethodPost, "/v1/users", app.registerUserHandler)
	router.HandlerFunc(http.MethodPut, "/v1/users/activated", app.activateUserHandler)
	router.HandlerFunc(http.MethodPut, "/v1/users/password", app.updateUserPasswordHandler)
	router.HandlerFunc(http.MethodGet, "/v1/users/me", app.requireAuthenticatedUser(app.showCurrentUserHandler))

	// Tokens
	router.HandlerFunc(http.MethodPost, "/v1/tokens/authentication", app.createAuthenticationTokenHandler)
	router.HandlerFunc(http.MethodDelete, "/v1/tokens/authentication", app.requireAuthenticatedUser(app.deleteAuthenticationTokenHandler))
	router.HandlerFunc(http.MethodPost, "/v1/tokens/activation", app.createActivationTokenHandler)
	router.HandlerFunc(http.MethodPost, "/v1/tokens/password-reset", app.createPasswordResetTokenHandler)

	// Server metrics are for operators only.
	router.HandlerFunc(http.MethodGet, "/debug/vars", app.requirePermission("metrics:read", expvar.Handler().ServeHTTP))

	return app.metrics(app.recoverPanic(app.securityHeaders(app.enableCORS(app.cancelRequest(app.rateLimit(app.authenticate(app.blockReadOnly(router))))))))
}
