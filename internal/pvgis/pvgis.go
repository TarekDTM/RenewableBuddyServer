// Package pvgis fetches expected solar output from PVGIS, the European
// Commission Joint Research Centre's free photovoltaic calculator
// (https://re.jrc.ec.europa.eu/pvg_tools/). It uses satellite irradiance
// (PVGIS-SARAH3, which covers Europe, Africa and most of Asia) and reports
// what a fixed, optimally tilted 1 kWp system would produce at a location,
// month by month, after system losses.
package pvgis

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// DefaultBaseURL is the PVGIS 5.3 API.
const DefaultBaseURL = "https://re.jrc.ec.europa.eu/api/v5_3"

// SystemLossPct is PVGIS's recommended default for cabling, inverter, dust
// and ageing losses on a crystalline-silicon system.
const SystemLossPct = 14.0

// ErrUnavailable means PVGIS couldn't be reached or answered unexpectedly.
var ErrUnavailable = errors.New("solar data service unavailable")

// LocationError is PVGIS refusing a location, e.g. one over the sea.
type LocationError struct{ Message string }

func (e *LocationError) Error() string { return e.Message }

// Month is the expected output of 1 kWp in one calendar month of a typical
// year (averaged over the years in Source).
type Month struct {
	Month               int     `json:"month"` // 1 = January
	DailyKWhPerKWp      float64 `json:"daily_kwh_per_kwp"`
	MonthlyKWhPerKWp    float64 `json:"monthly_kwh_per_kwp"`
	IrradiationKWhM2Day float64 `json:"irradiation_kwh_m2_day"` // on the tilted panels = peak sun hours
	YearToYearStdDevKWh float64 `json:"year_to_year_std_dev_kwh"`
}

// Estimate is the expected output of a 1 kWp system at a location. Scale
// the kWh figures by the system size in kWp.
type Estimate struct {
	Latitude        float64 `json:"latitude"`
	Longitude       float64 `json:"longitude"`
	Source          string  `json:"source"`
	SlopeDeg        float64 `json:"slope_deg"`   // panel tilt from horizontal
	AzimuthDeg      float64 `json:"azimuth_deg"` // PVGIS aspect: 0 = south, 90 = west, -90 = east
	SystemLossPct   float64 `json:"system_loss_pct"`
	AnnualKWhPerKWp float64 `json:"annual_kwh_per_kwp"`
	DailyKWhPerKWp  float64 `json:"daily_kwh_per_kwp"` // average over the year
	PeakSunHours    float64 `json:"peak_sun_hours"`    // average daily irradiation on the panels, kWh/m²
	Months          []Month `json:"months"`
}

type Client struct {
	BaseURL string
	HTTP    *http.Client
}

func New(baseURL string) *Client {
	if baseURL == "" {
		baseURL = DefaultBaseURL
	}
	return &Client{BaseURL: strings.TrimRight(baseURL, "/"), HTTP: &http.Client{Timeout: 25 * time.Second}}
}

// response is the part of PVGIS's PVcalc JSON that we use.
type response struct {
	Inputs struct {
		Location struct {
			Latitude  float64 `json:"latitude"`
			Longitude float64 `json:"longitude"`
		} `json:"location"`
		MeteoData struct {
			RadiationDB string `json:"radiation_db"`
			YearMin     int    `json:"year_min"`
			YearMax     int    `json:"year_max"`
		} `json:"meteo_data"`
		MountingSystem struct {
			Fixed struct {
				Slope   struct{ Value float64 } `json:"slope"`
				Azimuth struct{ Value float64 } `json:"azimuth"`
			} `json:"fixed"`
		} `json:"mounting_system"`
		PVModule struct {
			SystemLoss float64 `json:"system_loss"`
		} `json:"pv_module"`
	} `json:"inputs"`
	Outputs struct {
		Monthly struct {
			Fixed []struct {
				Month int     `json:"month"`
				Ed    float64 `json:"E_d"`
				Em    float64 `json:"E_m"`
				Hid   float64 `json:"H(i)_d"`
				SDm   float64 `json:"SD_m"`
			} `json:"fixed"`
		} `json:"monthly"`
		Totals struct {
			Fixed struct {
				Ed  float64 `json:"E_d"`
				Ey  float64 `json:"E_y"`
				Hid float64 `json:"H(i)_d"`
			} `json:"fixed"`
		} `json:"totals"`
	} `json:"outputs"`
}

// Fetch asks PVGIS for the output of an optimally tilted 1 kWp system at
// the location.
func (c *Client) Fetch(ctx context.Context, lat, lon float64) (*Estimate, error) {
	q := url.Values{}
	q.Set("lat", strconv.FormatFloat(lat, 'f', -1, 64))
	q.Set("lon", strconv.FormatFloat(lon, 'f', -1, 64))
	q.Set("peakpower", "1")
	q.Set("loss", strconv.FormatFloat(SystemLossPct, 'f', -1, 64))
	q.Set("optimalangles", "1")
	q.Set("outputformat", "json")

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.BaseURL+"/PVcalc?"+q.Encode(), nil)
	if err != nil {
		return nil, err
	}
	res, err := c.HTTP.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}

	if res.StatusCode == http.StatusBadRequest {
		// PVGIS explains refused inputs, e.g. "Location over the sea."
		var e struct {
			Message string `json:"message"`
		}
		if json.Unmarshal(body, &e) == nil && e.Message != "" {
			return nil, &LocationError{Message: e.Message}
		}
	}
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%w: status %d", ErrUnavailable, res.StatusCode)
	}
	return parse(body)
}

func parse(body []byte) (*Estimate, error) {
	var r response
	if err := json.Unmarshal(body, &r); err != nil {
		return nil, fmt.Errorf("%w: unreadable response: %v", ErrUnavailable, err)
	}
	if len(r.Outputs.Monthly.Fixed) != 12 || r.Outputs.Totals.Fixed.Ey <= 0 {
		return nil, fmt.Errorf("%w: incomplete response (%d months)", ErrUnavailable, len(r.Outputs.Monthly.Fixed))
	}

	meteo := r.Inputs.MeteoData
	e := &Estimate{
		Latitude:        r.Inputs.Location.Latitude,
		Longitude:       r.Inputs.Location.Longitude,
		Source:          fmt.Sprintf("PVGIS 5.3, %s satellite data %d–%d", meteo.RadiationDB, meteo.YearMin, meteo.YearMax),
		SlopeDeg:        r.Inputs.MountingSystem.Fixed.Slope.Value,
		AzimuthDeg:      r.Inputs.MountingSystem.Fixed.Azimuth.Value,
		SystemLossPct:   r.Inputs.PVModule.SystemLoss,
		AnnualKWhPerKWp: r.Outputs.Totals.Fixed.Ey,
		DailyKWhPerKWp:  r.Outputs.Totals.Fixed.Ed,
		PeakSunHours:    r.Outputs.Totals.Fixed.Hid,
	}
	for _, m := range r.Outputs.Monthly.Fixed {
		if m.Month < 1 || m.Month > 12 || math.IsNaN(m.Ed) || m.Ed < 0 {
			return nil, fmt.Errorf("%w: bad month %d", ErrUnavailable, m.Month)
		}
		e.Months = append(e.Months, Month{
			Month:               m.Month,
			DailyKWhPerKWp:      m.Ed,
			MonthlyKWhPerKWp:    m.Em,
			IrradiationKWhM2Day: m.Hid,
			YearToYearStdDevKWh: m.SDm,
		})
	}
	return e, nil
}
