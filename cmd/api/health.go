package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/TarekDTM/RenewableBuddyServer/internal/data"
	"github.com/TarekDTM/RenewableBuddyServer/internal/health"
	"github.com/TarekDTM/RenewableBuddyServer/internal/pvgis"
	"github.com/TarekDTM/RenewableBuddyServer/internal/validator"
)

// maxHealthDays keeps the check inside the raw-data retention (30 days)
// with room to spare, and the query quick.
const maxHealthDays = 14

// projectHealthHandler checks how the project's panels are performing over
// the last ?days= whole local days, today included (1–14, default 7), with
// days split in ?tz= (IANA zone; default UTC). See package health.
func (app *application) projectHealthHandler(w http.ResponseWriter, r *http.Request) {
	project, ok := app.loadProject(w, r)
	if !ok {
		return
	}
	qs := r.URL.Query()
	v := validator.New()
	days := app.readInt(qs, "days", 7, v)
	v.Check(days >= 1 && days <= maxHealthDays, "days", "must be between 1 and 14")
	loc, err := time.LoadLocation(app.readString(qs, "tz", "UTC"))
	if err != nil {
		v.AddError("tz", "must be an IANA time zone such as Africa/Cairo")
	}
	if !v.Valid() {
		app.failedValidationResponse(w, r, v.Errors)
		return
	}

	now := time.Now().In(loc)
	to := now
	from := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc).AddDate(0, 0, -(days - 1))

	buckets, err := app.models.Telemetry.HealthBuckets(r.Context(), project.ID, from, to)
	if err != nil {
		app.serverErrorResponse(w, r, err)
		return
	}
	devices, err := app.models.Devices.GetAllForProject(r.Context(), project.ID)
	if err != nil {
		app.serverErrorResponse(w, r, err)
		return
	}
	names := map[int64]string{}
	for _, d := range devices {
		if d.Name != nil {
			names[d.ID] = *d.Name
		} else {
			names[d.ID] = d.DeviceUID
		}
	}

	in := health.Input{Buckets: buckets, BucketLength: data.HealthBucketLength, Location: loc, From: from, To: to,
		DeviceNames: names}
	if project.SystemKWp != nil {
		in.SystemKWp = project.SystemKWp.InexactFloat64()
	}

	// The typical-year fallback needs PVGIS, only when there is no
	// irradiance sensor; a failure there just leaves it out.
	needTypical := true
	for _, b := range buckets {
		if b.IrradianceWM2 != nil {
			needTypical = false
			break
		}
	}
	if needTypical && project.Latitude != nil && project.Longitude != nil && in.SystemKWp > 0 && len(buckets) > 0 {
		raw, err := app.solarEstimate(r.Context(), data.SolarLocationKey(*project.Latitude),
			data.SolarLocationKey(*project.Longitude))
		var est pvgis.Estimate
		switch {
		case err == nil && json.Unmarshal(raw, &est) == nil && len(est.Months) == 12:
			var typical [12]float64
			for _, m := range est.Months {
				if m.Month >= 1 && m.Month <= 12 {
					typical[m.Month-1] = m.DailyKWhPerKWp
				}
			}
			in.TypicalDaily = &typical
		case err != nil && !errors.Is(err, pvgis.ErrUnavailable):
			var le *pvgis.LocationError
			if !errors.As(err, &le) {
				app.logError(r, err)
			}
		}
	}

	report := health.Check(in)
	if err := app.writeJSON(w, http.StatusOK, envelope{"data": report}, nil); err != nil {
		app.serverErrorResponse(w, r, err)
	}
}
