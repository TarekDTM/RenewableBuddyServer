package main

import (
	"fmt"
	"math"
	"strings"
	"time"
)

func init() {
	scenarios = append(scenarios,
		scenario{"solar-estimate", "The PVGIS estimate endpoint: shape, sane values, caching and refused locations", solarEstimateScenario},
		scenario{"expected-output", "A full sunny day from healthy panels produces what PVGIS expects (±3%)", expectedOutput},
		scenario{"degraded-panels", "Panels at 70% of expected: the shortfall shows and falls below the web app's 80% warning", degradedPanels},
	)
}

func solarEstimateScenario(e *env, r *run) error {
	est, status, raw, err := e.c.solarEstimate(siteLat, siteLon)
	if err != nil {
		return err
	}
	if status == 503 {
		r.skip("estimate for the site", "PVGIS is unavailable: "+trimmed(raw))
		return nil
	}
	if !r.check("estimate for the site", status == 200, "status %d: %s", status, trimmed(raw)) {
		return nil
	}
	if !r.check("12 months", len(est.Months) == 12, "%d months", len(est.Months)) {
		return nil
	}
	sum, sane := 0.0, true
	for _, m := range est.Months {
		sum += m.MonthlyKWhPerKWp
		sane = sane && m.DailyKWhPerKWp > 0.5 && m.DailyKWhPerKWp < 9
	}
	r.check("daily yields are physically plausible (0.5–9 kWh per kWp)", sane, "%+v", est.Months)
	r.check("the months add up to the annual figure", near(sum, est.AnnualKWhPerKWp, est.AnnualKWhPerKWp*0.01),
		"months %.1f, annual %.1f", sum, est.AnnualKWhPerKWp)
	r.check("the daily average is the annual figure / 365", near(est.DailyKWhPerKWp, est.AnnualKWhPerKWp/365, 0.02),
		"daily %.3f, annual/365 %.3f", est.DailyKWhPerKWp, est.AnnualKWhPerKWp/365)
	r.check("source is named", strings.Contains(est.Source, "PVGIS"), "source %q", est.Source)
	r.info("%s: %.2f kWh per kWp per day, %.0f a year; panels tilted %.0f°", est.Source, est.DailyKWhPerKWp,
		est.AnnualKWhPerKWp, est.SlopeDeg)

	// Points within the same 0.01° share one cached answer, so this is quick.
	start := time.Now()
	again, status, _, err := e.c.solarEstimate(siteLat+0.001, siteLon-0.001)
	took := time.Since(start)
	r.check("a nearby point gets the same cached estimate", err == nil && status == 200 &&
		again.AnnualKWhPerKWp == est.AnnualKWhPerKWp, "status %d, annual %.1f vs %.1f, %v", status,
		again.AnnualKWhPerKWp, est.AnnualKWhPerKWp, err)
	r.info("cached answer in %s", took.Round(time.Millisecond))

	for _, bad := range []struct{ q string }{{"latitude=95&longitude=31"}, {"latitude=abc&longitude=31"}, {"latitude=30"}} {
		status, raw, err := e.c.do("GET", "/solar-estimate?"+bad.q, nil, nil, nil)
		r.check("rejects "+bad.q, err == nil && status == 422, "status %d: %s", status, trimmed(raw))
	}
	// The middle of the Mediterranean: PVGIS has no land data there.
	status, raw, err = e.c.do("GET", "/solar-estimate?latitude=34&longitude=18", nil, nil, nil)
	if status == 503 {
		r.skip("a location at sea is refused with PVGIS's reason", "PVGIS is unavailable")
	} else {
		r.check("a location at sea is refused with PVGIS's reason", err == nil && status == 422 &&
			strings.Contains(raw, "location"), "status %d: %s", status, trimmed(raw))
	}
	return nil
}

func expectedOutput(e *env, r *run) error { return e.outputVsExpected(r, 1) }

func degradedPanels(e *env, r *run) error { return e.outputVsExpected(r, 0.7) }

// outputVsExpected uploads yesterday (a whole local day, sunny) from panels
// at the given health, then compares the solar energy the API reports for
// that day with the PVGIS expectation for a healthy system, the way the web
// app's savings section does.
func (e *env) outputVsExpected(r *run, health float64) error {
	s := site{KWp: 4, Health: health, Weather: []string{"sunny"}, BatteryKWh: 10, Sensors: allSensors}
	p, err := e.project(r, projectOptions{flatRate: f(1.5), systemKWp: s.KWp})
	if err != nil {
		return err
	}
	_, key, err := e.device(p, "inverter")
	if err != nil {
		return err
	}
	now := time.Now().In(e.tz)
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, e.tz)
	yesterday := today.AddDate(0, 0, -1)
	sm := newSim(s, e.yield, e.tz, e.seed)
	rise, set := sunWindow(siteLat, siteLon, yesterday.Add(12*time.Hour))
	r.info("yesterday: sunrise %s, sunset %s (local)", clock(rise), clock(set))

	st := store{}
	if !e.uploadAll(r, key, st, "inverter", sm.series(today, today.Sub(yesterday), time.Minute, nil)) {
		return fmt.Errorf("upload failed")
	}
	e.settle(r, st)

	// What a healthy system should make, from PVGIS via the yield.
	expected := e.yield.forMonth(yesterday) * s.KWp
	var actual float64
	var hours int
	msg := e.eventually(func() string {
		pts, err := e.c.series(p.ID, "hour", yesterday, today.Add(-time.Second))
		if err != nil {
			return err.Error()
		}
		actual, hours = 0, 0
		for _, pt := range pts {
			if pt.Bucket.Before(yesterday) || !pt.Bucket.Before(today) {
				continue
			}
			hours++
			if pt.PV != nil {
				actual += *pt.PV / 1000 // average W over one hour = Wh
			}
		}
		if hours != int(today.Sub(yesterday).Hours()) {
			return fmt.Sprintf("%d hourly buckets for yesterday, want %d", hours, int(today.Sub(yesterday).Hours()))
		}
		return ""
	})
	if !r.check("every hour of yesterday is in the hourly chart", msg == "", "%s", msg) {
		return nil
	}

	ratio := actual / expected
	r.info("yesterday: %.2f kWh from %.0f kWp; PVGIS expects %.2f (%.2f kWh per kWp in %s) -> %.0f%%",
		actual, s.KWp, expected, e.yield.forMonth(yesterday), yesterday.Month(), ratio*100)
	if !e.yield.pvgis {
		r.skip("output matches PVGIS", "PVGIS was unavailable, so the simulator used its fallback figure")
		return nil
	}
	r.check(fmt.Sprintf("output is %.0f%% of PVGIS's expectation (±3%%)", health*100), math.Abs(ratio-health) <= 0.03,
		"got %.1f%%", ratio*100)
	if health < 0.8 {
		r.check("below the 80% the web app warns at", ratio < 0.8, "got %.1f%%", ratio*100)
	} else {
		r.check("no under-performance warning (80% or more)", ratio >= 0.8, "got %.1f%%", ratio*100)
	}
	return nil
}

func clock(h float64) string {
	m := int(math.Round(h * 60))
	return fmt.Sprintf("%02d:%02d", m/60, m%60)
}
