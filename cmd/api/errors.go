package main

import (
	"errors"
	"fmt"
	"net/http"

	"github.com/TarekDTM/RenewableBuddyServer/internal/data"

	"github.com/TarekDTM/RenewableBuddyServer/internal/validator"
)

func (app *application) logError(r *http.Request, err error) {
	app.logger.PrintError(err, map[string]string{
		"request_method": r.Method,
		"request_url":    r.URL.String(),
	})
}

// errorResponse sends {"error": message, "code": code}. message is the
// English text (or, for validation failures, a map of field messages);
// code is a stable identifier clients can word in their own language.
func (app *application) errorResponse(w http.ResponseWriter, r *http.Request, status int, code string, message any) {
	app.writeJSON(w, status, envelope{"error": message, "code": code}, nil)
}

func (app *application) serverErrorResponse(w http.ResponseWriter, r *http.Request, err error) {
	app.logError(r, err)
	message := "the server encountered a problem and could not process your request"
	app.errorResponse(w, r, http.StatusInternalServerError, "server_error", message)
}

func (app *application) notFoundResponse(w http.ResponseWriter, r *http.Request) {
	message := "the requested resource could not be found"
	app.errorResponse(w, r, http.StatusNotFound, "not_found", message)
}

// lookupFailedResponse answers a failed read of one record: 404 when it
// doesn't exist (data.ErrRecordNotFound), otherwise a server error.
func (app *application) lookupFailedResponse(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, data.ErrRecordNotFound) {
		app.notFoundResponse(w, r)
		return
	}
	app.serverErrorResponse(w, r, err)
}
func (app *application) invalidCredentialResponse(w http.ResponseWriter, r *http.Request) {
	message := "invalid authentication credentials"
	app.errorResponse(w, r, http.StatusUnauthorized, "invalid_credentials", message)
}
func (app *application) invalidAuthenticationTokenResponse(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("WWW-Authenticate", "Bearer")
	message := "invalid or missing authentication token"
	app.errorResponse(w, r, http.StatusUnauthorized, "invalid_token", message)
}
func (app *application) authenticationRequiredResponse(w http.ResponseWriter, r *http.Request) {
	message := "you must be authenticated to access this resource"
	app.errorResponse(w, r, http.StatusUnauthorized, "authentication_required", message)
}
func (app *application) inactiveAccountResponse(w http.ResponseWriter, r *http.Request) {
	message := "your user account must be activated to access this resource"
	app.errorResponse(w, r, http.StatusForbidden, "inactive_account", message)
}
func (app *application) methodNotAllowedResponse(w http.ResponseWriter, r *http.Request) {
	message := fmt.Sprintf("this %s method is not supported for this resource", r.Method)
	app.errorResponse(w, r, http.StatusMethodNotAllowed, "method_not_allowed", message)

}
func (app *application) badRequestResponse(w http.ResponseWriter, r *http.Request, err error) {
	app.errorResponse(w, r, http.StatusBadRequest, "bad_request", err.Error())
}

// failedValidationResponse sends the field messages under "error" and, under
// "fields", each one's code and figures (see validator.Describe).
func (app *application) failedValidationResponse(w http.ResponseWriter, r *http.Request, fieldErrors map[string]string) {
	env := envelope{"error": fieldErrors, "code": "validation_failed", "fields": validator.Details(fieldErrors)}
	app.writeJSON(w, http.StatusUnprocessableEntity, env, nil)
}

func (app *application) errEditConflictResponse(w http.ResponseWriter, r *http.Request) {
	message := "unable to update the record due to an edit conflict, please try again"
	app.errorResponse(w, r, http.StatusConflict, "edit_conflict", message)
}
func (app *application) rateLimitExceededResponse(w http.ResponseWriter, r *http.Request) {
	message := "rate limit exceeded"
	// The bucket refills within a second; clients may retry after that.
	w.Header().Set("Retry-After", "1")
	app.errorResponse(w, r, http.StatusTooManyRequests, "rate_limited", message)
}
func (app *application) notPermittedResponse(w http.ResponseWriter, r *http.Request) {
	message := "Your user account doesn't have the necessary permissions to access this resource"
	app.errorResponse(w, r, http.StatusForbidden, "not_permitted", message)
}

func (app *application) readOnlyAccountResponse(w http.ResponseWriter, r *http.Request) {
	message := "this is a read-only demo account: you can look around, but changes are turned off"
	app.errorResponse(w, r, http.StatusForbidden, "read_only_account", message)
}

func (app *application) conflictResponse(w http.ResponseWriter, r *http.Request, code, message string) {
	app.errorResponse(w, r, http.StatusConflict, code, message)
}

func (app *application) invalidDeviceKeyResponse(w http.ResponseWriter, r *http.Request) {
	message := "invalid, inactive or missing device key (X-Device-Key header)"
	app.errorResponse(w, r, http.StatusUnauthorized, "invalid_device_key", message)
}
