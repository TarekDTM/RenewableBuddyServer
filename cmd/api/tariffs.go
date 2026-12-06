package main

import (
	"errors"
	"fmt"
	"net/http"

	"github.com/TarekDTM/RenewableBuddyServer/internal/data"
	"github.com/TarekDTM/RenewableBuddyServer/internal/validator"
	"github.com/shopspring/decimal"
)

func (app *application) listTariffSchemesHandler(w http.ResponseWriter, r *http.Request) {
	schemes, err := app.models.TariffSchemes.GetAll(r.Context())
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
	scheme, err := app.models.TariffSchemes.Get(r.Context(), id)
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

	if err := app.models.TariffSchemes.Insert(r.Context(), scheme); err != nil {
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

	err := app.models.TariffSchemes.Update(r.Context(), scheme)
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

	err = app.models.TariffSchemes.ReplaceTiers(r.Context(), id, input.Tiers)
	if err != nil {
		switch {
		case errors.Is(err, data.ErrRecordNotFound):
			app.notFoundResponse(w, r)
		default:
			app.serverErrorResponse(w, r, err)
		}
		return
	}

	scheme, err := app.models.TariffSchemes.Get(r.Context(), id)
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

	err = app.models.TariffSchemes.ReplaceGroups(r.Context(), id, *input.Groups)
	if err != nil {
		switch {
		case errors.Is(err, data.ErrRecordNotFound):
			app.notFoundResponse(w, r)
		default:
			app.serverErrorResponse(w, r, err)
		}
		return
	}

	scheme, err := app.models.TariffSchemes.Get(r.Context(), id)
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
	err = app.models.TariffSchemes.Delete(r.Context(), id)
	if err != nil {
		switch {
		case errors.Is(err, data.ErrRecordNotFound):
			app.notFoundResponse(w, r)
		case errors.Is(err, data.ErrInUse):
			app.conflictResponse(w, r, "tariff_in_use", "this tariff scheme is used by one or more projects")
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

// quoteTariffHandler prices months with a tariff, so clients don't repeat
// the pricing rules: "kwh" lists monthly totals to price, "bills" lists
// monthly bills to turn back into kWh. The tariff is a saved scheme
// (scheme_id), unsaved rates (scheme, as the admin dashboard previews them)
// or a flat rate per kWh (flat_rate).
func (app *application) quoteTariffHandler(w http.ResponseWriter, r *http.Request) {
	var input struct {
		SchemeID *int64 `json:"scheme_id"`
		Scheme   *struct {
			Currency     string             `json:"currency"`
			StampPerKWh  decimal.Decimal    `json:"stamp_per_kwh"`
			ZeroMonthFee *decimal.Decimal   `json:"zero_month_fee"`
			Tiers        []data.TariffTier  `json:"tiers"`
			Groups       []data.TariffGroup `json:"groups"`
		} `json:"scheme"`
		FlatRate *decimal.Decimal  `json:"flat_rate"`
		KWh      []decimal.Decimal `json:"kwh"`
		Bills    []decimal.Decimal `json:"bills"`
	}
	if err := app.readJSON(w, r, &input); err != nil {
		app.badRequestResponse(w, r, err)
		return
	}

	v := validator.New()
	given := 0
	for _, set := range []bool{input.SchemeID != nil, input.Scheme != nil, input.FlatRate != nil} {
		if set {
			given++
		}
	}
	v.Check(given == 1, "tariff", "must be one of: scheme_id, scheme, flat_rate")
	v.Check(len(input.KWh)+len(input.Bills) > 0, "kwh", "must contain at least one value")
	v.Check(len(input.KWh) <= 50, "kwh", "must not contain more than 50 values")
	v.Check(len(input.Bills) <= 50, "bills", "must not contain more than 50 values")
	limit := decimal.New(1, 8)
	for _, list := range []struct {
		key    string
		values []decimal.Decimal
	}{{"kwh", input.KWh}, {"bills", input.Bills}} {
		for _, x := range list.values {
			v.Check(!x.IsNegative() && x.LessThan(limit), list.key, "must be between 0 and 99999999.99")
		}
	}
	if input.FlatRate != nil {
		v.Check(input.FlatRate.IsPositive() && input.FlatRate.LessThan(decimal.New(1, 6)), "flat_rate", "must be between 0 and 999999.9999")
	}

	scheme := &data.TariffScheme{Currency: "EGP"}
	switch {
	case input.Scheme != nil:
		scheme.StampPerKWh = input.Scheme.StampPerKWh
		scheme.ZeroMonthFee = input.Scheme.ZeroMonthFee
		scheme.Tiers, scheme.Groups = input.Scheme.Tiers, input.Scheme.Groups
		if input.Scheme.Currency != "" {
			scheme.Currency = input.Scheme.Currency
		}
		if len(scheme.Groups) > 0 {
			data.ValidateTariffGroups(v, scheme.Groups)
		} else {
			data.ValidateTariffTiers(v, scheme.Tiers)
		}
		v.Check(!scheme.StampPerKWh.IsNegative(), "stamp_per_kwh", "must not be negative")
		v.Check(scheme.ZeroMonthFee == nil || !scheme.ZeroMonthFee.IsNegative(), "zero_month_fee", "must not be negative")
	case input.FlatRate != nil:
		// A flat rate is one open band.
		scheme.Tiers = []data.TariffTier{{TierNo: 1, RatePerKWh: *input.FlatRate}}
	}
	if !v.Valid() {
		app.failedValidationResponse(w, r, v.Errors)
		return
	}
	if input.SchemeID != nil {
		s, err := app.models.TariffSchemes.Get(r.Context(), *input.SchemeID)
		if err != nil {
			if errors.Is(err, data.ErrRecordNotFound) {
				v.AddError("scheme_id", "does not exist")
				app.failedValidationResponse(w, r, v.Errors)
				return
			}
			app.serverErrorResponse(w, r, err)
			return
		}
		if !s.HasRates() {
			v.AddError("scheme_id", "must be a scheme with rates")
			app.failedValidationResponse(w, r, v.Errors)
			return
		}
		scheme = s
	}

	type billQuote struct {
		Bill decimal.Decimal  `json:"bill"`
		KWh  *decimal.Decimal `json:"kwh"` // null: no consumption costs that much
	}
	quotes := make([]data.MonthQuote, 0, len(input.KWh))
	for _, kwh := range input.KWh {
		quotes = append(quotes, scheme.Quote(kwh))
	}
	bills := make([]billQuote, 0, len(input.Bills))
	for _, bill := range input.Bills {
		b := billQuote{Bill: bill}
		if kwh, ok := scheme.KWhForBill(bill); ok {
			b.KWh = &kwh
		}
		bills = append(bills, b)
	}
	err := app.writeJSON(w, http.StatusOK, envelope{"data": envelope{
		"currency": scheme.Currency, "quotes": quotes, "bills": bills,
	}}, nil)
	if err != nil {
		app.serverErrorResponse(w, r, err)
	}
}
