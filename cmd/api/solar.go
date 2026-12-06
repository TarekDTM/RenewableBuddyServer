package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"time"

	"github.com/TarekDTM/RenewableBuddyServer/internal/data"
	"github.com/TarekDTM/RenewableBuddyServer/internal/pvgis"
	"github.com/TarekDTM/RenewableBuddyServer/internal/validator"
)

// solarEstimateHandler returns the expected output of a 1 kWp system at
// ?latitude=&longitude=, from PVGIS. Locations are rounded to 0.01 degrees
// and cached, so PVGIS is asked once per place.
func (app *application) solarEstimateHandler(w http.ResponseWriter, r *http.Request) {
	qs := r.URL.Query()
	v := validator.New()
	readCoord := func(key string, limit float64) float64 {
		f, err := strconv.ParseFloat(qs.Get(key), 64)
		if err != nil || math.IsNaN(f) || math.Abs(f) > limit {
			v.AddError(key, "must be a number between -"+strconv.Itoa(int(limit))+" and "+strconv.Itoa(int(limit)))
		}
		return data.SolarLocationKey(f)
	}
	lat := readCoord("latitude", 90)
	lon := readCoord("longitude", 180)
	if !v.Valid() {
		app.failedValidationResponse(w, r, v.Errors)
		return
	}

	encoded, err := app.solarEstimate(r.Context(), lat, lon)
	if err != nil {
		var le *pvgis.LocationError
		switch {
		case errors.As(err, &le):
			v.AddError("location", le.Message)
			app.failedValidationResponse(w, r, v.Errors)
		case errors.Is(err, pvgis.ErrUnavailable):
			app.logError(r, err)
			app.errorResponse(w, r, http.StatusServiceUnavailable, "solar_unavailable",
				"the solar data service (PVGIS) is unavailable; please try again later")
		default:
			app.serverErrorResponse(w, r, err)
		}
		return
	}
	app.writeSolarEstimate(w, r, encoded)
}

// solarEstimate returns the PVGIS estimate for a location (already rounded
// with data.SolarLocationKey) as JSON, from the cache or PVGIS. Errors are
// a *pvgis.LocationError, pvgis.ErrUnavailable or a database error.
func (app *application) solarEstimate(ctx context.Context, lat, lon float64) ([]byte, error) {
	cached, err := app.models.SolarEstimates.Get(ctx, lat, lon)
	switch {
	case err == nil:
		return cached, nil
	case !errors.Is(err, data.ErrRecordNotFound):
		return nil, err
	}

	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	estimate, err := app.pvgis.Fetch(ctx, lat, lon)
	if err != nil {
		var le *pvgis.LocationError
		if errors.As(err, &le) {
			return nil, err
		}
		return nil, fmt.Errorf("%w: %v", pvgis.ErrUnavailable, err)
	}
	encoded, err := json.Marshal(estimate)
	if err != nil {
		return nil, err
	}
	// A failed cache write only costs a repeat fetch next time.
	if err := app.models.SolarEstimates.Put(ctx, lat, lon, encoded); err != nil {
		app.logger.PrintError(err, map[string]string{"cache": "solar_estimates"})
	}
	return encoded, nil
}

func (app *application) writeSolarEstimate(w http.ResponseWriter, r *http.Request, estimate []byte) {
	err := app.writeJSON(w, http.StatusOK, envelope{"data": json.RawMessage(estimate)}, nil)
	if err != nil {
		app.serverErrorResponse(w, r, err)
	}
}
