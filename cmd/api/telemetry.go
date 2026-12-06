package main

import (
	"errors"
	"net/http"
	"time"

	"github.com/TarekDTM/RenewableBuddyServer/internal/data"
	"github.com/TarekDTM/RenewableBuddyServer/internal/validator"
	"github.com/shopspring/decimal"
)

// ingestTelemetryHandler stores readings from a device. Devices
// authenticate with the X-Device-Key header, not a user token.
func (app *application) ingestTelemetryHandler(w http.ResponseWriter, r *http.Request) {
	key := r.Header.Get("X-Device-Key")
	if key == "" {
		app.invalidDeviceKeyResponse(w, r)
		return
	}
	device, err := app.models.Devices.GetActiveByKey(r.Context(), key)
	if err != nil {
		switch {
		case errors.Is(err, data.ErrRecordNotFound):
			app.invalidDeviceKeyResponse(w, r)
		default:
			app.serverErrorResponse(w, r, err)
		}
		return
	}

	var input struct {
		Readings []data.Reading `json:"readings"`
	}
	if err := app.readJSON(w, r, &input); err != nil {
		app.badRequestResponse(w, r, err)
		return
	}

	v := validator.New()
	if data.ValidateReadings(v, input.Readings, time.Now()); !v.Valid() {
		app.failedValidationResponse(w, r, v.Errors)
		return
	}

	stored, err := app.models.Telemetry.Insert(r.Context(), device.ID, input.Readings)
	if err != nil {
		app.serverErrorResponse(w, r, err)
		return
	}
	// Keep the newest battery capacity the inverter reported.
	var capacity *data.Reading
	for i := range input.Readings {
		rd := &input.Readings[i]
		if rd.BatteryCapacityKWh != nil && (capacity == nil || rd.RecordedAt.After(capacity.RecordedAt)) {
			capacity = rd
		}
	}
	if capacity != nil {
		err := app.models.Devices.SetBatteryCapacity(r.Context(), device.ID, *capacity.BatteryCapacityKWh, capacity.RecordedAt)
		if err != nil {
			app.serverErrorResponse(w, r, err)
			return
		}
	}
	if err := app.models.Devices.TouchLastSeen(r.Context(), device.ID); err != nil {
		app.serverErrorResponse(w, r, err)
		return
	}

	err = app.writeJSON(w, http.StatusOK, envelope{
		"stored":  stored,
		"skipped": int64(len(input.Readings)) - stored, // already-sent timestamps
	}, nil)
	if err != nil {
		app.serverErrorResponse(w, r, err)
	}
}

// readTimeRange reads optional RFC 3339 "from" and "to" query parameters.
func (app *application) readTimeRange(r *http.Request, v *validator.Validator, defaultSpan time.Duration) (time.Time, time.Time) {
	qs := r.URL.Query()
	to := time.Now().UTC()
	if s := qs.Get("to"); s != "" {
		t, err := time.Parse(time.RFC3339, s)
		if err != nil {
			v.AddError("to", "must be an RFC 3339 time, e.g. 2026-12-05T00:00:00Z")
		}
		to = t
	}
	from := to.Add(-defaultSpan)
	if s := qs.Get("from"); s != "" {
		t, err := time.Parse(time.RFC3339, s)
		if err != nil {
			v.AddError("from", "must be an RFC 3339 time, e.g. 2026-12-04T00:00:00Z")
		}
		from = t
	}
	return from, to
}

// projectTelemetryHandler returns chart data for a project.
// resolution=5min (default span 24h, max 7 days) or hour (default 7 days,
// max 366 days).
func (app *application) projectTelemetryHandler(w http.ResponseWriter, r *http.Request) {
	project, ok := app.loadProject(w, r)
	if !ok {
		return
	}

	v := validator.New()
	resolution := app.readString(r.URL.Query(), "resolution", "5min")
	var view string
	var defaultSpan, maxSpan time.Duration
	switch resolution {
	case "5min":
		view, defaultSpan, maxSpan = "telemetry_5min", 24*time.Hour, 7*24*time.Hour
	case "hour":
		view, defaultSpan, maxSpan = "telemetry_hourly", 7*24*time.Hour, 366*24*time.Hour
	default:
		v.AddError("resolution", "must be 5min or hour")
	}
	from, to := app.readTimeRange(r, v, defaultSpan)
	if v.Valid() {
		v.Check(from.Before(to), "from", "must be before to")
		v.Check(to.Sub(from) <= maxSpan, "from", "the range is too long for this resolution")
	}
	if !v.Valid() {
		app.failedValidationResponse(w, r, v.Errors)
		return
	}

	points, err := app.models.Telemetry.Series(r.Context(), project.ID, view, from, to)
	if err != nil {
		app.serverErrorResponse(w, r, err)
		return
	}
	err = app.writeJSON(w, http.StatusOK, envelope{
		"data":       points,
		"resolution": resolution,
		"from":       from,
		"to":         to,
	}, nil)
	if err != nil {
		app.serverErrorResponse(w, r, err)
	}
}

func (app *application) latestTelemetryHandler(w http.ResponseWriter, r *http.Request) {
	project, ok := app.loadProject(w, r)
	if !ok {
		return
	}
	readings, err := app.models.Telemetry.Latest(r.Context(), project.ID)
	if err != nil {
		app.serverErrorResponse(w, r, err)
		return
	}
	err = app.writeJSON(w, http.StatusOK, envelope{"data": readings}, nil)
	if err != nil {
		app.serverErrorResponse(w, r, err)
	}
}

type monthlySavings struct {
	Month            string           `json:"month"` // YYYY-MM
	HoursWithData    int64            `json:"hours_with_data"`
	PVKWh            *float64         `json:"pv_kwh"`
	LoadKWh          *float64         `json:"load_kwh"`
	GridImportKWh    *float64         `json:"grid_import_kwh"`
	GridExportKWh    *float64         `json:"grid_export_kwh"`
	CostWithoutSolar *decimal.Decimal `json:"cost_without_solar"`
	CostWithSolar    *decimal.Decimal `json:"cost_with_solar"`
	Savings          *decimal.Decimal `json:"savings"`
}

// projectSavingsHandler estimates, per calendar month, what the site would
// have paid for its whole load from the grid versus what it paid for the
// energy it actually imported. Exported energy is reported but not
// credited. Query: from, to (YYYY-MM, inclusive; default this month) and
// tz (IANA zone for month boundaries; default UTC).
func (app *application) projectSavingsHandler(w http.ResponseWriter, r *http.Request) {
	project, ok := app.loadProject(w, r)
	if !ok {
		return
	}

	qs := r.URL.Query()
	v := validator.New()

	loc, err := time.LoadLocation(app.readString(qs, "tz", "UTC"))
	if err != nil {
		v.AddError("tz", "must be an IANA time zone such as Africa/Cairo")
		loc = time.UTC
	}
	now := time.Now().In(loc)
	thisMonth := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, loc)

	parseMonth := func(key string) time.Time {
		s := qs.Get(key)
		if s == "" {
			return thisMonth
		}
		t, err := time.ParseInLocation("2006-01", s, loc)
		if err != nil {
			v.AddError(key, "must be a month in YYYY-MM format")
			return thisMonth
		}
		return t
	}
	fromMonth := parseMonth("from")
	toMonth := parseMonth("to")
	v.Check(!fromMonth.After(toMonth), "from", "must not be after to")
	end := toMonth.AddDate(0, 1, 0)
	v.Check(!fromMonth.Before(toMonth.AddDate(0, -23, 0)), "from", "the range must not exceed 24 months")
	if !v.Valid() {
		app.failedValidationResponse(w, r, v.Errors)
		return
	}

	// Work out how to price a kWh for this project: a tiered scheme when
	// it has one, otherwise the flat rate.
	var price func(decimal.Decimal) decimal.Decimal
	currency := "EGP"
	tariff := envelope{}
	var warning string
	if project.TariffSchemeID != nil {
		scheme, err := app.models.TariffSchemes.Get(r.Context(), *project.TariffSchemeID)
		if err != nil {
			app.serverErrorResponse(w, r, err)
			return
		}
		currency = scheme.Currency
		tariff = envelope{"type": "tiered", "scheme_id": scheme.ID, "title": scheme.Title}
		if len(scheme.Groups) > 0 {
			tariff["type"] = "grouped"
		}
		if scheme.HasRates() {
			price = scheme.Cost
		} else {
			warning = "the project's tariff scheme has no rates yet, so costs cannot be calculated"
		}
	} else if project.FlatElectricityRate != nil {
		rate := *project.FlatElectricityRate
		tariff = envelope{"type": "flat", "rate": rate}
		price = func(kwh decimal.Decimal) decimal.Decimal { return data.FlatCost(rate, kwh) }
	}

	energy, err := app.models.Telemetry.MonthlyEnergy(r.Context(), project.ID, fromMonth, end, loc)
	if err != nil {
		app.serverErrorResponse(w, r, err)
		return
	}
	byMonth := map[string]data.MonthlyEnergy{}
	for _, e := range energy {
		byMonth[e.Month.Format("2006-01")] = e
	}

	months := []monthlySavings{}
	var total monthlySavings
	total.Month = fromMonth.Format("2006-01") + ".." + toMonth.Format("2006-01")
	addF := func(sum **float64, x *float64) {
		if x == nil {
			return
		}
		if *sum == nil {
			*sum = new(float64)
		}
		**sum += *x
	}
	addD := func(sum **decimal.Decimal, x *decimal.Decimal) {
		if x == nil {
			return
		}
		if *sum == nil {
			*sum = &decimal.Decimal{}
		}
		**sum = (**sum).Add(*x)
	}
	cost := func(kwh *float64) *decimal.Decimal {
		if price == nil || kwh == nil {
			return nil
		}
		c := price(decimal.NewFromFloat(*kwh)).Round(2)
		return &c
	}

	for m := fromMonth; m.Before(end); m = m.AddDate(0, 1, 0) {
		key := m.Format("2006-01")
		e := byMonth[key]
		ms := monthlySavings{
			Month:         key,
			HoursWithData: e.Hours,
			PVKWh:         e.PVKWh,
			LoadKWh:       e.LoadKWh,
			GridImportKWh: e.GridImportKWh,
			GridExportKWh: e.GridExportKWh,
		}
		ms.CostWithoutSolar = cost(e.LoadKWh)
		ms.CostWithSolar = cost(e.GridImportKWh)
		if ms.CostWithoutSolar != nil && ms.CostWithSolar != nil {
			s := ms.CostWithoutSolar.Sub(*ms.CostWithSolar)
			ms.Savings = &s
		}
		months = append(months, ms)

		total.HoursWithData += ms.HoursWithData
		addF(&total.PVKWh, ms.PVKWh)
		addF(&total.LoadKWh, ms.LoadKWh)
		addF(&total.GridImportKWh, ms.GridImportKWh)
		addF(&total.GridExportKWh, ms.GridExportKWh)
		addD(&total.CostWithoutSolar, ms.CostWithoutSolar)
		addD(&total.CostWithSolar, ms.CostWithSolar)
		addD(&total.Savings, ms.Savings)
	}

	result := envelope{
		"currency": currency,
		"tariff":   tariff,
		"timezone": loc.String(),
		"months":   months,
		"total":    total,
	}
	if warning != "" {
		result["warning"] = warning
	}
	err = app.writeJSON(w, http.StatusOK, envelope{"data": result}, nil)
	if err != nil {
		app.serverErrorResponse(w, r, err)
	}
}
