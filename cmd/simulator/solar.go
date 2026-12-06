package main

import (
	"context"
	"fmt"
	"math"
	"net/url"
	"time"

	"github.com/TarekDTM/RenewableBuddyServer/internal/pvgis"
)

// The simulated site: central Cairo. Every scenario project is created here.
const (
	siteLat = 30.04
	siteLon = 31.24
)

// fallbackDailyKWhPerKWp is used only when PVGIS can't be reached.
const fallbackDailyKWhPerKWp = 5.0

// solarYield is what 1 kWp of panels makes at the site on a typical day of
// each month, after system losses.
type solarYield struct {
	daily  [12]float64 // kWh per kWp per day; index 0 = January
	source string
	pvgis  bool // false: the fallback figure, not location data
}

// forMonth returns the typical daily kWh per kWp for t's month.
func (y *solarYield) forMonth(t time.Time) float64 { return y.daily[t.Month()-1] }

func yieldFromEstimate(est *pvgis.Estimate) (*solarYield, error) {
	if len(est.Months) != 12 {
		return nil, fmt.Errorf("PVGIS estimate has %d months, want 12", len(est.Months))
	}
	y := &solarYield{source: est.Source, pvgis: true}
	for _, m := range est.Months {
		if m.Month < 1 || m.Month > 12 || m.DailyKWhPerKWp <= 0 {
			return nil, fmt.Errorf("PVGIS estimate has a bad month: %+v", m)
		}
		y.daily[m.Month-1] = m.DailyKWhPerKWp
	}
	return y, nil
}

func fallbackYield() *solarYield {
	y := &solarYield{source: fmt.Sprintf("fallback: %.1f kWh per kWp per day all year", fallbackDailyKWhPerKWp)}
	for i := range y.daily {
		y.daily[i] = fallbackDailyKWhPerKWp
	}
	return y
}

// solarEstimate fetches the site's estimate through the API, which caches it.
func (c *client) solarEstimate(lat, lon float64) (*pvgis.Estimate, int, string, error) {
	var out struct {
		Data pvgis.Estimate `json:"data"`
	}
	path := fmt.Sprintf("/solar-estimate?latitude=%s&longitude=%s",
		url.QueryEscape(fmt.Sprint(lat)), url.QueryEscape(fmt.Sprint(lon)))
	status, raw, err := c.do("GET", path, nil, nil, &out)
	return &out.Data, status, raw, err
}

// apiYield gets the yield for the scenario site through the API, falling
// back (and saying so) when PVGIS is unavailable.
func apiYield(c *client, lat, lon float64) *solarYield {
	est, status, raw, err := c.solarEstimate(lat, lon)
	if err == nil && status == 200 {
		if y, err := yieldFromEstimate(est); err == nil {
			return y
		}
	}
	y := fallbackYield()
	fmt.Printf("Solar estimate unavailable (status %d, %v %s); using the %s.\n", status, err, trimmed(raw), y.source)
	return y
}

// directYield asks PVGIS itself, for device mode, which has no account.
func directYield(baseURL string, lat, lon float64) *solarYield {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	est, err := pvgis.New(baseURL).Fetch(ctx, lat, lon)
	if err == nil {
		if y, err := yieldFromEstimate(est); err == nil {
			return y
		}
	}
	y := fallbackYield()
	fmt.Printf("PVGIS unavailable (%v); using the %s.\n", err, y.source)
	return y
}

func trimmed(s string) string {
	if len(s) > 200 {
		return s[:200] + "…"
	}
	return s
}

// sunWindow returns local sunrise and sunset, in hours since local midnight,
// for the date of local at the given latitude and longitude. Standard
// solar geometry: declination, hour angle and the equation of time.
func sunWindow(lat, lon float64, local time.Time) (rise, set float64) {
	doy := float64(local.YearDay())
	b := 2 * math.Pi * (doy - 81) / 364
	eotMin := 9.87*math.Sin(2*b) - 7.53*math.Cos(b) - 1.5*math.Sin(b)
	decl := 23.44 * math.Pi / 180 * math.Sin(2*math.Pi*(284+doy)/365)
	_, offset := local.Zone()
	noon := 12 + (float64(offset)/3600*15-lon)/15 - eotMin/60
	cosW := -math.Tan(lat*math.Pi/180) * math.Tan(decl)
	cosW = math.Max(-1, math.Min(1, cosW))
	half := math.Acos(cosW) * 180 / math.Pi / 15
	return noon - half, noon + half
}

// sunShape is the share of the day's peak output at fraction x (0..1) of the
// way from sunrise to sunset; shapeArea is its integral over the day.
func sunShape(x float64) float64 { return math.Pow(math.Sin(math.Pi*x), 1.3) }

var shapeArea = func() float64 {
	const n = 100000
	sum := 0.0
	for i := 0; i < n; i++ {
		sum += sunShape((float64(i) + 0.5) / n)
	}
	return sum / n
}()
