package main

import (
	"fmt"
	"strings"
	"time"
)

// Demo mode fills one account with realistic projects for trying the web
// app by hand: every page and state has something to show. Re-running it
// replaces the account's projects.

const (
	demoEmail    = "demo@renewablebuddy.test"
	demoPassword = "Demo-solar-2026"
)

type demoProject struct {
	title    string
	body     map[string]any // project fields besides title
	site     *site          // nil: no device
	weather  []string
	history  time.Duration
	step     time.Duration
	note     string
	liveName string // device name
	live     bool   // keep streaming this device after the history
}

// liveDevice is a demo device to keep streaming.
type liveDevice struct {
	key string
	sim *sim
}

// demoOptions are the -demo-admin and -demo-read-only flags.
type demoOptions struct {
	admin    bool // grant admin rights (local development)
	readOnly bool // lock the account after setting it up (public demo)
}

func demoMode(c *client, db *devDB, tz *time.Location, seed int64, web, mailpit, email, password string, months int, opt demoOptions) ([]liveDevice, error) {
	if opt.readOnly && db == nil {
		return nil, fmt.Errorf("-demo-read-only needs the database (-db)")
	}
	fmt.Printf("Signing in as %s\n", email)
	if err := c.signIn(email, password, mailpit); err != nil {
		return nil, err
	}
	// Unlock the account while the example projects are rebuilt.
	if db != nil {
		if err := db.setReadOnly(email, false); err != nil {
			return nil, fmt.Errorf("unlocking %s: %w", email, err)
		}
	}
	// Locally the demo account is also the admin, so the admin dashboard
	// works straight after -demo. A public demo is an admin only while it
	// seeds the official tariffs; the rights are taken back at the end.
	adminCodes := []string{"tariffs:write", "admin:access", "edocs:read", "edocs:write", "metrics:read"}
	if db != nil {
		for _, code := range adminCodes {
			if err := db.grant(email, code); err != nil {
				fmt.Printf("Could not grant %s (%v).\n", code, err)
			}
		}
	}

	old, err := c.projects()
	if err != nil {
		return nil, err
	}
	for _, p := range old {
		if err := c.deleteProject(p.ID); err != nil {
			return nil, fmt.Errorf("removing old project %d: %w", p.ID, err)
		}
	}

	// A tiered tariff, if the account may create one.
	var schemeID *int64
	band := func(no int, from, to, rate string) map[string]any {
		t := map[string]any{"tier_no": no, "from_kwh": from, "rate_per_kwh": rate, "to_kwh": nil}
		if to != "" {
			t["to_kwh"] = to
		}
		return t
	}
	e := &env{c: c}
	// Prefer the official residential tariff, seeded through the admin API.
	if err := c.must(200, "POST", "/admin/seed/tariffs", map[string]any{}, nil); err == nil {
		if schemes, err := c.tariffSchemes(); err == nil {
			for _, s := range schemes {
				if s.Title == "Residential (EgyptERA, April 2026)" {
					id := s.ID
					schemeID = &id
				}
			}
		}
	} else {
		fmt.Printf("Could not seed the official tariffs (%v).\n", err)
	}
	if schemeID != nil {
		fmt.Println("Using the official residential tariff (EgyptERA, April 2026).")
	} else if s, err := e.findOrCreateScheme("Example tiered tariff (not official rates)", []map[string]any{
		band(1, "0", "50", "0.68"), band(2, "50", "100", "0.78"), band(3, "100", "200", "0.95"),
		band(4, "200", "350", "1.55"), band(5, "350", "650", "1.95"), band(6, "650", "", "2.10"),
	}); err == nil {
		schemeID = &s.ID
	} else {
		fmt.Printf("No tiered tariff (%v); using flat rates only.\n", err)
	}

	home := site{KWp: 4, BatteryKWh: 10, Sensors: allSensors}
	farm := site{KWp: 12, LoadScale: 4, Sensors: allSensors}
	dusty := site{KWp: 5, Health: 0.7, BatteryKWh: 5, Sensors: allSensors}
	// Monitoring board, three strings: a little dust, and the third string
	// shaded in the mid-afternoon (a water tank on the neighbour's roof).
	maadi := site{KWp: 6, Health: 0.88, BatteryKWh: 10, Sensors: allSensors, Board: &board{Strings: 3,
		Faults: []stringFault{{Index: 3, ShadeShare: 0.45, FromHour: 14, ToHour: 16}}}}
	// Monitoring board, two strings, one dead (blown string fuse).
	clinic := site{KWp: 8, LoadScale: 1.5, Sensors: allSensors, Board: &board{Strings: 2,
		Faults: []stringFault{{Index: 2, Dead: true}}}}

	homeBody := map[string]any{"site_type": "residential", "monthly_bill": "1100", "latitude": 30.06,
		"longitude": 31.33, "daily_load_kwh": "11.8", "system_kwp": "4"}
	if schemeID != nil {
		homeBody["tariff_scheme_id"] = *schemeID
	} else {
		homeBody["flat_electricity_rate"] = "1.55"
	}

	projects := []demoProject{
		{title: "Home – Nasr City", body: homeBody, site: &home,
			weather: []string{"sunny", "sunny", "cloudy", "sunny", "overcast", "sunny", "sunny"},
			history: 7*24*time.Hour - 10*time.Minute, step: 5 * time.Minute, liveName: "Roof inverter", live: true,
			note: "tiered tariff, battery, months of history, no board (health uses the typical year); streams live"},
		{title: "Monitored roof – Maadi", body: map[string]any{"site_type": "residential", "monthly_bill": "1400",
			"flat_electricity_rate": "1.55", "latitude": 29.96, "longitude": 31.26, "system_kwp": "6",
			"daily_load_kwh": "16"},
			site: &maadi, weather: []string{"sunny", "sunny", "cloudy", "sunny", "sunny", "sunny", "sunny"},
			history: 7*24*time.Hour - 10*time.Minute, step: 5 * time.Minute, liveName: "Inverter + board", live: true,
			note: "monitoring board, 3 strings: panel health finds dust and afternoon shade on string 3; streams live"},
		{title: "Clinic – Heliopolis", body: map[string]any{"site_type": "residential", "monthly_bill": "3200",
			"flat_electricity_rate": "2.10", "latitude": 30.09, "longitude": 31.32, "system_kwp": "8"},
			site: &clinic, weather: []string{"sunny"}, history: 3 * 24 * time.Hour, step: 5 * time.Minute,
			liveName: "Inverter + board",
			note:     "monitoring board, 2 strings: panel health reports string 2 dead"},
		{title: "Farm – Fayoum", body: map[string]any{"site_type": "farm", "monthly_bill": "9500",
			"flat_electricity_rate": "2.10", "latitude": 29.31, "longitude": 30.84, "system_kwp": "12"},
			site: &farm, weather: []string{"sunny"}, history: 3 * 24 * time.Hour, step: 5 * time.Minute,
			liveName: "Pump inverter", note: "farm, flat rate, big load, no battery"},
		{title: "Dusty roof – Giza", body: map[string]any{"site_type": "residential", "monthly_bill": "800",
			"flat_electricity_rate": "1.55", "latitude": 30.01, "longitude": 31.21, "system_kwp": "5"},
			site: &dusty, weather: []string{"sunny"}, history: 7*24*time.Hour - 10*time.Minute, step: 5 * time.Minute,
			liveName: "Inverter", note: "panels at 70%: savings shows the under-performance warning"},
		{title: "Planned home – Alexandria", body: map[string]any{"site_type": "residential",
			"monthly_bill": "650", "flat_electricity_rate": "1.35", "latitude": 31.20, "longitude": 29.92,
			"daily_load_kwh": "7.5"},
			note: "no panels or devices yet: plan card with PVGIS chart, empty charts"},
		{title: "No location yet", body: map[string]any{"site_type": "residential", "monthly_bill": "500",
			"flat_electricity_rate": "1.35"},
			note: "no location: plan card falls back to the rule of thumb"},
	}

	var live []liveDevice
	var lines []string
	for i, dp := range projects {
		body := map[string]any{"title": dp.title}
		for k, v := range dp.body {
			body[k] = v
		}
		var out struct {
			Data project `json:"data"`
		}
		if err := c.must(201, "POST", "/projects", body, &out); err != nil {
			return nil, fmt.Errorf("creating %q: %w", dp.title, err)
		}
		p := out.Data
		url := fmt.Sprintf("%s/projects/%d", strings.TrimRight(web, "/"), p.ID)
		lines = append(lines, fmt.Sprintf("  %-26s %s\n  %-26s %s", dp.title, url, "", dp.note))
		if dp.site == nil {
			continue
		}
		uid := fmt.Sprintf("DEMO-%d-%d", p.ID, time.Now().Unix())
		dev, key, err := c.createDevice(p.ID, uid, dp.liveName)
		if err != nil {
			return nil, err
		}
		lat, lon := dp.body["latitude"].(float64), dp.body["longitude"].(float64)
		yield := apiYield(c, lat, lon)
		now := time.Now()

		// The months before the recent readings, so the savings chart and
		// totals cover real months. The API refuses readings over 7 days
		// old, so these go straight into the dev database, every 15 min,
		// with weather drawn from each month's share of cloudy days.
		older := 0
		if db != nil && months > 0 {
			start := time.Date(now.In(tz).Year(), now.In(tz).Month(), 1, 0, 0, 0, 0, tz).AddDate(0, -months, 0)
			end := now.Add(-dp.history).Add(-15 * time.Minute)
			if end.After(start) {
				hs := *dp.site
				hs.Weather = egyptWeather(now.Year(), tz, int(seed)+i)
				hsim := newSim(hs, yield, tz, seed+int64(i))
				hsim.lat, hsim.lon = lat, lon
				past := hsim.series(end, end.Sub(start), 15*time.Minute, nil)
				if err := db.insertReadings(dev.ID, past); err != nil {
					return nil, fmt.Errorf("history for %q: %w", dp.title, err)
				}
				older = len(past)
			}
		}

		s := *dp.site
		s.Weather = dp.weather
		sm := newSim(s, yield, tz, seed+int64(i))
		sm.lat, sm.lon = lat, lon
		rs := sm.series(now, dp.history, dp.step, nil)
		for j := 0; j < len(rs); j += 500 {
			status, _, _, raw, err := c.upload(key, map[string]any{"readings": rs[j:min(j+500, len(rs))]})
			if err != nil || status != 200 {
				return nil, fmt.Errorf("uploading to %q: status %d %v %s", dp.title, status, err, trimmed(raw))
			}
		}
		fmt.Printf("%-26s %d readings this week, %d before\n", dp.title, len(rs), older)
		if dp.live {
			live = append(live, liveDevice{key: key, sim: sm})
		}
		if db != nil {
			from := rs[0].RecordedAt
			if older > 0 {
				from = time.Date(now.In(tz).Year(), now.In(tz).Month(), 1, 0, 0, 0, 0, tz).AddDate(0, -months, 0)
			}
			if err := db.refresh(from); err != nil {
				fmt.Printf("Aggregate refresh failed (%v); history appears within the hour.\n", err)
			}
		}
	}

	if db != nil && !opt.admin {
		for _, code := range adminCodes {
			if code == "edocs:read" { // every account has it
				continue
			}
			if err := db.revoke(email, code); err != nil {
				return nil, fmt.Errorf("taking back %s: %w", code, err)
			}
		}
	}
	if opt.readOnly {
		if err := db.setReadOnly(email, true); err != nil {
			return nil, fmt.Errorf("locking %s: %w", email, err)
		}
		fmt.Println("The account is read-only: visitors can look around but not change anything.")
	}
	fmt.Printf("\nDemo account ready: %s / %s\n\n%s\n", email, password, strings.Join(lines, "\n"))
	return live, nil
}
