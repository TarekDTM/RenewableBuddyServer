package main

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/TarekDTM/EnergyOptimizer/internal/data"
	"github.com/TarekDTM/EnergyOptimizer/internal/validator"
)

func (app *application) createAuthenticationTokenHandler(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Email             string `json:"email"`
		PasswordPlainText string `json:"password"`
	}
	err := app.readJSON(w, r, &input)
	if err != nil {
		app.badRequestResponse(w, r, err)
		return
	}
	v := validator.New()
	data.ValidateEmail(v, input.Email)
	data.ValidatePasswordPlaintext(v, input.PasswordPlainText)
	if !v.Valid() {
		app.failedValidationResponse(w, r, v.Errors)
		return
	}

	user, err := app.models.Users.GetByEmail(input.Email)
	if err != nil {
		switch {
		case errors.Is(err, data.ErrRecordNotFound):
			app.invalidCredentialResponse(w, r)
		default:
			app.serverErrorResponse(w, r, err)
		}
		return
	}
	match, err := user.Password.Matches(input.PasswordPlainText)
	if err != nil {
		app.serverErrorResponse(w, r, err)
		return
	}
	if !match {
		app.invalidCredentialResponse(w, r)
		return
	}

	token, err := app.models.Tokens.New(user.ID, 24*time.Hour, data.ScopeAuthentication)
	if err != nil {
		app.serverErrorResponse(w, r, err)
		return
	}

	err = app.writeJSON(w, http.StatusCreated, envelope{"data": token}, nil)
	if err != nil {
		app.serverErrorResponse(w, r, err)
	}
}

// deleteAuthenticationTokenHandler signs out: it deletes the token the
// request was made with.
func (app *application) deleteAuthenticationTokenHandler(w http.ResponseWriter, r *http.Request) {
	// requireAuthenticatedUser has already checked this header.
	token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	if err := app.models.Tokens.DeleteByPlaintext(data.ScopeAuthentication, token); err != nil {
		app.serverErrorResponse(w, r, err)
		return
	}
	err := app.writeJSON(w, http.StatusOK, envelope{"message": "signed out"}, nil)
	if err != nil {
		app.serverErrorResponse(w, r, err)
	}
}

// createActivationTokenHandler re-sends the activation email. It answers
// the same way whether or not the email is registered, so it cannot be
// used to find out who has an account.
func (app *application) createActivationTokenHandler(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Email string `json:"email"`
	}
	if err := app.readJSON(w, r, &input); err != nil {
		app.badRequestResponse(w, r, err)
		return
	}
	v := validator.New()
	if data.ValidateEmail(v, input.Email); !v.Valid() {
		app.failedValidationResponse(w, r, v.Errors)
		return
	}

	user, err := app.models.Users.GetByEmail(input.Email)
	switch {
	case errors.Is(err, data.ErrRecordNotFound):
		// Fall through to the generic answer.
	case err != nil:
		app.serverErrorResponse(w, r, err)
		return
	case !user.Activated:
		token, err := app.models.Tokens.New(user.ID, 3*24*time.Hour, data.ScopeActivation)
		if err != nil {
			app.serverErrorResponse(w, r, err)
			return
		}
		app.background(func() {
			data := map[string]any{
				"activationToken": token.Plaintext,
				"activationURL":   app.frontendLink("/activate", token.Plaintext),
			}
			if err := app.mailer.Send(user.Email, "token_activation.tmpl", data); err != nil {
				app.logger.PrintError(err, nil)
			}
		})
	}

	env := envelope{"message": "if that address belongs to an account that is not yet activated, an email with activation instructions is on its way"}
	if err := app.writeJSON(w, http.StatusAccepted, env, nil); err != nil {
		app.serverErrorResponse(w, r, err)
	}
}

// createPasswordResetTokenHandler emails a password reset link. Like the
// activation endpoint, its answer does not reveal whether the email exists.
func (app *application) createPasswordResetTokenHandler(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Email string `json:"email"`
	}
	if err := app.readJSON(w, r, &input); err != nil {
		app.badRequestResponse(w, r, err)
		return
	}
	v := validator.New()
	if data.ValidateEmail(v, input.Email); !v.Valid() {
		app.failedValidationResponse(w, r, v.Errors)
		return
	}

	user, err := app.models.Users.GetByEmail(input.Email)
	switch {
	case errors.Is(err, data.ErrRecordNotFound):
		// Fall through to the generic answer.
	case err != nil:
		app.serverErrorResponse(w, r, err)
		return
	default:
		token, err := app.models.Tokens.New(user.ID, 45*time.Minute, data.ScopePasswordReset)
		if err != nil {
			app.serverErrorResponse(w, r, err)
			return
		}
		app.background(func() {
			data := map[string]any{
				"passwordResetToken": token.Plaintext,
				"passwordResetURL":   app.frontendLink("/reset-password", token.Plaintext),
			}
			if err := app.mailer.Send(user.Email, "token_password_reset.tmpl", data); err != nil {
				app.logger.PrintError(err, nil)
			}
		})
	}

	env := envelope{"message": "if that address belongs to an account, an email with password reset instructions is on its way"}
	if err := app.writeJSON(w, http.StatusAccepted, env, nil); err != nil {
		app.serverErrorResponse(w, r, err)
	}
}
