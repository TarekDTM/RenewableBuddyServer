package main

import (
	"errors"
	"fmt"
	"net/http"

	"github.com/TarekDTM/EnergyOptimizer/internal/data"
	"github.com/TarekDTM/EnergyOptimizer/internal/validator"
	"github.com/shopspring/decimal"
)

func (app *application) listTariffSchemesHandler(w http.ResponseWriter, r *http.Request) {
	schemes, err := app.models.TariffSchemes.GetAll()
	if err != nil {
		app.serverErrorResponse(w, r, err)
		return
	}
	err = app.writeJSON(w, http.StatusOK, envelope{"data": schemes}, nil)
	if err != nil {
		app.serverErrorResponse(w, r, err)
	}
}

func (app *application) getTariffSchemeOr404(w http.ResponseWriter, r *http.Request) (*data.TariffScheme, bool) {
	id, err := app.readIDParam(r)
	if err != nil {
		app.notFoundResponse(w, r)
		return nil, false
	}
	scheme, err := app.models.TariffSchemes.Get(id)
	if err != nil {
		switch {
		case errors.Is(err, data.ErrRecordNotFound):
			app.notFoundResponse(w, r)
		default:
			app.serverErrorResponse(w, r, err)
		}
		return nil, false
	}
	return scheme, true
}

func (app *application) showTariffSchemeHandler(w http.ResponseWriter, r *http.Request) {
	scheme, ok := app.getTariffSchemeOr404(w, r)
	if !ok {
		return
	}
	err := app.writeJSON(w, http.StatusOK, envelope{"data": scheme}, nil)
	if err != nil {
		app.serverErrorResponse(w, r, err)
	}
}

// createTariffSchemeHandler creates a scheme, optionally with its tiers.
func (app *application) createTariffSchemeHandler(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Title         string             `json:"title"`
		Currency      string             `json:"currency"`
		EffectiveFrom string             `json:"effective_from"`
		Source        string             `json:"source"`
		StampPerKWh   decimal.Decimal    `json:"stamp_per_kwh"`
		ZeroMonthFee  *decimal.Decimal   `json:"zero_month_fee"`
		Tiers         []data.TariffTier  `json:"tiers"`
		Groups        []data.TariffGroup `json:"groups"`
	}
	if err := app.readJSON(w, r, &input); err != nil {
		app.badRequestResponse(w, r, err)
		return
	}

	scheme := &data.TariffScheme{
		Title:         input.Title,
		Currency:      input.Currency,
		EffectiveFrom: input.EffectiveFrom,
		Source:        input.Source,
		StampPerKWh:   input.StampPerKWh,
		ZeroMonthFee:  input.ZeroMonthFee,
		Tiers:         input.Tiers,
		Groups:        input.Groups,
	}
	if scheme.Currency == "" {
		scheme.Currency = "EGP"
	}

	v := validator.New()
	data.ValidateTariffScheme(v, scheme)
	if input.Tiers != nil {
		data.ValidateTariffTiers(v, input.Tiers)
	}
	if input.Groups != nil {
		data.ValidateTariffGroups(v, input.Groups)
	}
	if !v.Valid() {
		app.failedValidationResponse(w, r, v.Errors)
		return
	}

	if err := app.models.TariffSchemes.Insert(scheme); err != nil {
		app.serverErrorResponse(w, r, err)
		return
	}

	headers := make(http.Header)
	headers.Set("Location", fmt.Sprintf("/v1/tariff-schemes/%d", scheme.ID))
	err := app.writeJSON(w, http.StatusCreated, envelope{"data": scheme}, headers)
	if err != nil {
		app.serverErrorResponse(w, r, err)
	}
}

func (app *application) updateTariffSchemeHandler(w http.ResponseWriter, r *http.Request) {
	scheme, ok := app.getTariffSchemeOr404(w, r)
	if !ok {
		return
	}

	var input struct {
		Title         *string          `json:"title"`
		Currency      *string          `json:"currency"`
		EffectiveFrom *string          `json:"effective_from"`
		Source        *string          `json:"source"`
		StampPerKWh   *decimal.Decimal `json:"stamp_per_kwh"`
		ZeroMonthFee  nullableDecimal  `json:"zero_month_fee"` // null clears it
		Version       *int             `json:"version"`
	}
	if err := app.readJSON(w, r, &input); err != nil {
		app.badRequestResponse(w, r, err)
		return
	}
	if input.Version != nil && *input.Version != scheme.Version {
		app.errEditConflictResponse(w, r)
		return
	}
	if input.Title != nil {
		scheme.Title = *input.Title
	}
	if input.Currency != nil {
		scheme.Currency = *input.Currency
	}
	if input.EffectiveFrom != nil {
		scheme.EffectiveFrom = *input.EffectiveFrom
	}
	if input.Source != nil {
		scheme.Source = *input.Source
	}
	if input.StampPerKWh != nil {
		scheme.StampPerKWh = *input.StampPerKWh
	}
	if input.ZeroMonthFee.set {
		scheme.ZeroMonthFee = input.ZeroMonthFee.value
	}

	v := validator.New()
	if data.ValidateTariffScheme(v, scheme); !v.Valid() {
		app.failedValidationResponse(w, r, v.Errors)
		return
	}

	err := app.models.TariffSchemes.Update(scheme)
	if err != nil {
		switch {
		case errors.Is(err, data.ErrEditConflict):
			app.errEditConflictResponse(w, r)
		default:
			app.serverErrorResponse(w, r, err)
		}
		return
	}
	err = app.writeJSON(w, http.StatusOK, envelope{"data": scheme}, nil)
	if err != nil {
		app.serverErrorResponse(w, r, err)
	}
}

// replaceTariffTiersHandler replaces the scheme's whole tier set.
func (app *application) replaceTariffTiersHandler(w http.ResponseWriter, r *http.Request) {
	id, err := app.readIDParam(r)
	if err != nil {
		app.notFoundResponse(w, r)
		return
	}

	var input struct {
		Tiers []data.TariffTier `json:"tiers"`
	}
	if err := app.readJSON(w, r, &input); err != nil {
		app.badRequestResponse(w, r, err)
		return
	}

	v := validator.New()
	if data.ValidateTariffTiers(v, input.Tiers); !v.Valid() {
		app.failedValidationResponse(w, r, v.Errors)
		return
	}

	err = app.models.TariffSchemes.ReplaceTiers(id, input.Tiers)
	if err != nil {
		switch {
		case errors.Is(err, data.ErrRecordNotFound):
			app.notFoundResponse(w, r)
		default:
			app.serverErrorResponse(w, r, err)
		}
		return
	}

	scheme, err := app.models.TariffSchemes.Get(id)
	if err != nil {
		app.serverErrorResponse(w, r, err)
		return
	}
	err = app.writeJSON(w, http.StatusOK, envelope{"data": scheme}, nil)
	if err != nil {
		app.serverErrorResponse(w, r, err)
	}
}

// replaceTariffGroupsHandler replaces the scheme's consumption groups. An
// empty list makes the scheme a plain progressive one again.
func (app *application) replaceTariffGroupsHandler(w http.ResponseWriter, r *http.Request) {
	id, err := app.readIDParam(r)
	if err != nil {
		app.notFoundResponse(w, r)
		return
	}

	var input struct {
		Groups *[]data.TariffGroup `json:"groups"`
	}
	if err := app.readJSON(w, r, &input); err != nil {
		app.badRequestResponse(w, r, err)
		return
	}

	v := validator.New()
	if input.Groups == nil {
		v.AddError("groups", "must be provided (an empty list removes the groups)")
	} else if len(*input.Groups) > 0 {
		data.ValidateTariffGroups(v, *input.Groups)
	}
	if !v.Valid() {
		app.failedValidationResponse(w, r, v.Errors)
		return
	}

	err = app.models.TariffSchemes.ReplaceGroups(id, *input.Groups)
	if err != nil {
		switch {
		case errors.Is(err, data.ErrRecordNotFound):
			app.notFoundResponse(w, r)
		default:
			app.serverErrorResponse(w, r, err)
		}
		return
	}

	scheme, err := app.models.TariffSchemes.Get(id)
	if err != nil {
		app.serverErrorResponse(w, r, err)
		return
	}
	err = app.writeJSON(w, http.StatusOK, envelope{"data": scheme}, nil)
	if err != nil {
		app.serverErrorResponse(w, r, err)
	}
}

func (app *application) deleteTariffSchemeHandler(w http.ResponseWriter, r *http.Request) {
	id, err := app.readIDParam(r)
	if err != nil {
		app.notFoundResponse(w, r)
		return
	}
	err = app.models.TariffSchemes.Delete(id)
	if err != nil {
		switch {
		case errors.Is(err, data.ErrRecordNotFound):
			app.notFoundResponse(w, r)
		case errors.Is(err, data.ErrInUse):
			app.conflictResponse(w, r, "this tariff scheme is used by one or more projects")
		default:
			app.serverErrorResponse(w, r, err)
		}
		return
	}
	err = app.writeJSON(w, http.StatusOK, envelope{"message": "tariff scheme deleted successfully"}, nil)
	if err != nil {
		app.serverErrorResponse(w, r, err)
	}
}

// nullableDecimal is an optional JSON field that can also be set to null:
// set tells whether the field was sent, value is nil when it was null.
type nullableDecimal struct {
	set   bool
	value *decimal.Decimal
}

func (n *nullableDecimal) UnmarshalJSON(b []byte) error {
	n.set = true
	if string(b) == "null" {
		n.value = nil
		return nil
	}
	var d decimal.Decimal
	if err := d.UnmarshalJSON(b); err != nil {
		return err
	}
	n.value = &d
	return nil
}
