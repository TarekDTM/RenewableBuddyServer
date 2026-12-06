package main

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// History mode fills an account with months of hypothetical history for
// two sites, a family home and a farm, so the savings, monthly charts and
// estimates can be judged over the seasons rather than a week.
//
// The API only accepts readings up to 7 days old (devices upload what they
// buffered), so the history goes straight into the development database
// and the aggregates are built from it at once. The raw rows then age out
// after 30 days like real ones; the hourly aggregate the charts and
// savings read keeps them.

const (
	historyEmail    = "history@renewablebuddy.test"
	historyPassword = "History-solar-2026"
)

// cloudChance is the share of cloudy days per month in the Nile valley;
// a third of those are overcast.
var cloudChance = [13]float64{0, 0.3, 0.25, 0.2, 0.12, 0.06, 0.03, 0.02, 0.02, 0.04, 0.1, 0.18, 0.28}

// egyptWeather returns a weather pattern indexed by day of the year.
func egyptWeather(year int, tz *time.Location, salt int) []string {
	out := make([]string, 367)
	for d := 0; d < len(out); d++ {
		day := time.Date(year, 1, 1, 12, 0, 0, 0, tz).AddDate(0, 0, d-1)
		r, p := dayChance(day, salt), cloudChance[day.Month()]
		switch {
		case r < p/3:
			out[d] = "overcast"
		case r < p:
			out[d] = "cloudy"
		default:
			out[d] = "sunny"
		}
	}
	return out
}

func historyMode(c *client, db *devDB, tz *time.Location, seed int64, web, mailpit, email, password string, months int) error {
	if db == nil {
		return fmt.Errorf("history mode writes to the development database: give -db (or SIM_DB_DSN)")
	}
	if months < 1 || months > 12 {
		return fmt.Errorf("-months must be between 1 and 12")
	}
	fmt.Printf("Signing in as %s\n", email)
	if err := c.signIn(email, password, mailpit); err != nil {
		return err
	}
	// The official tariffs, seeded if missing (needs admin:access).
	if err := db.grant(email, "admin:access"); err != nil {
		return err
	}
	if err := c.must(200, "POST", "/admin/seed/tariffs", map[string]any{}, nil); err != nil {
		return fmt.Errorf("seeding the official tariffs: %w", err)
	}
	schemes, err := c.tariffSchemes()
	if err != nil {
		return err
	}
	schemeID := func(title string) (int64, error) {
		for _, s := range schemes {
			if s.Title == title {
				return s.ID, nil
			}
		}
		return 0, fmt.Errorf("tariff %q not found", title)
	}
	residential, err := schemeID("Residential (EgyptERA, April 2026)")
	if err != nil {
		return err
	}
	irrigation, err := schemeID("Agricultural irrigation, low voltage (EgyptERA, April 2026)")
	if err != nil {
		return err
	}

	old, err := c.projects()
	if err != nil {
		return err
	}
	for _, p := range old {
		if err := c.deleteProject(p.ID); err != nil {
			return fmt.Errorf("removing old project %d: %w", p.ID, err)
		}
	}

	type plan struct {
		title, device string
		body          map[string]any
		site          site
		lat, lon      float64
	}
	plans := []plan{
		{
			title: "Family home – New Cairo", device: "Hybrid inverter", lat: 30.03, lon: 31.47,
			// 5 kWp on the roof, a 10 kWh battery, summer air conditioning.
			site: site{KWp: 5, BatteryKWh: 10, Sensors: allSensors, Profile: "home-seasonal"},
			body: map[string]any{"site_type": "residential", "monthly_bill": "1800", "daily_load_kwh": "30",
				"system_kwp": "5", "tariff_scheme_id": residential},
		},
		{
			title: "Olive farm – Minya", device: "Pump inverter", lat: 28.10, lon: 30.75,
			// 12 kWp ground mount feeding a 5.5 kW irrigation pump, no battery.
			site: site{KWp: 12, Sensors: allSensors, Profile: "pump"},
			body: map[string]any{"site_type": "farm", "monthly_bill": "3200", "daily_load_kwh": "40",
				"system_kwp": "12", "tariff_scheme_id": irrigation},
		},
	}

	now := time.Now().In(tz)
	start := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, tz).AddDate(0, -months, 0)
	const step = 15 * time.Minute
	var lines []string
	for i, pl := range plans {
		body := map[string]any{"title": pl.title, "latitude": pl.lat, "longitude": pl.lon}
		for k, v := range pl.body {
			body[k] = v
		}
		var out struct {
			Data project `json:"data"`
		}
		if err := c.must(201, "POST", "/projects", body, &out); err != nil {
			return fmt.Errorf("creating %q: %w", pl.title, err)
		}
		p := out.Data
		dev, _, err := c.createDevice(p.ID, fmt.Sprintf("HIST-%d-%d", p.ID, time.Now().Unix()), pl.device)
		if err != nil {
			return err
		}

		s := pl.site
		// Indexed by day of the year, so one year's pattern also covers
		// the months of the previous year.
		s.Weather = egyptWeather(now.Year(), tz, int(seed)+i)
		sm := newSim(s, apiYield(c, pl.lat, pl.lon), tz, seed+int64(i))
		sm.lat, sm.lon = pl.lat, pl.lon
		rs := sm.series(now, now.Sub(start), step, nil)
		if err := db.insertReadings(dev.ID, rs); err != nil {
			return fmt.Errorf("inserting %q: %w", pl.title, err)
		}
		if err := db.refresh(start); err != nil {
			return err
		}
		fmt.Printf("%-24s %d readings from %s\n", pl.title, len(rs), start.Format("2 Jan 2006"))
		lines = append(lines, fmt.Sprintf("%s/projects/%d", strings.TrimRight(web, "/"), p.ID))

		var rep struct {
			Data savingsReport `json:"data"`
		}
		path := fmt.Sprintf("/projects/%d/savings?from=%s&to=%s", p.ID, start.Format("2006-01"), now.Format("2006-01"))
		if err := c.must(200, "GET", path, nil, &rep); err != nil {
			return err
		}
		printSavings(pl.title, rep.Data)
	}
	fmt.Printf("\nSign in at %s as %s / %s\n  %s\n", strings.TrimRight(web, "/"), email, password, strings.Join(lines, "\n  "))
	return nil
}

func printSavings(title string, r savingsReport) {
	f := func(p *float64) string {
		if p == nil {
			return "-"
		}
		return fmt.Sprintf("%.0f", *p)
	}
	m := func(p *money) string {
		if p == nil {
			return "-"
		}
		return fmt.Sprintf("%.0f", float64(*p))
	}
	fmt.Printf("\n%s (%s)\n%-16s %7s %7s %7s %7s %10s %10s %9s\n", title, r.Currency,
		"month", "pv kWh", "load", "import", "export", "without", "with", "saved")
	for _, row := range append(r.Months, r.Total) {
		fmt.Printf("%-16s %7s %7s %7s %7s %10s %10s %9s\n", row.Month, f(row.PV), f(row.Load),
			f(row.Import), f(row.Export), m(row.CostWithout), m(row.CostWith), m(row.Savings))
	}
	if r.Warning != "" {
		fmt.Println("warning:", r.Warning)
	}
}

// insertReadings writes readings for a device directly, in batches.
func (d *devDB) insertReadings(deviceID int64, rs []reading) error {
	const batch = 1000
	for i := 0; i < len(rs); i += batch {
		part := rs[i:min(i+batch, len(rs))]
		var sb strings.Builder
		sb.WriteString(`INSERT INTO telemetry_logs (device_id, recorded_at, pv_power_watts, battery_soc_pct,
			battery_voltage_v, load_power_watts, grid_power_watts) VALUES `)
		args := make([]any, 0, len(part)*7)
		for j, r := range part {
			if j > 0 {
				sb.WriteString(",")
			}
			n := len(args)
			fmt.Fprintf(&sb, "($%d,$%d,$%d,$%d,$%d,$%d,$%d)", n+1, n+2, n+3, n+4, n+5, n+6, n+7)
			args = append(args, deviceID, r.RecordedAt, r.PV, r.SOC, r.Volt, r.Load, r.Grid)
		}
		sb.WriteString(" ON CONFLICT DO NOTHING")
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		_, err := d.db.ExecContext(ctx, sb.String(), args...)
		cancel()
		if err != nil {
			return err
		}
	}
	// As the API does on upload: the device keeps the newest capacity reported.
	for i := len(rs) - 1; i >= 0; i-- {
		if rs[i].Capacity != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			_, err := d.db.ExecContext(ctx, `UPDATE devices SET battery_capacity_kwh = $2,
				battery_capacity_reported_at = $3 WHERE id = $1`, deviceID, *rs[i].Capacity, rs[i].RecordedAt)
			cancel()
			return err
		}
	}
	return nil
}
