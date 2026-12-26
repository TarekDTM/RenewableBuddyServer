// Command simulator plays the part of on-site devices (inverters, meters)
// against a running Renewable Buddy API.
//
// Test mode (default) runs scenarios end to end: it signs in (creating and
// activating its own account through Mailpit if needed), creates a project
// per scenario, uploads generated readings, and checks the API's charts,
// latest readings and savings against values it computes independently.
//
//	go run ./cmd/simulator                       # every scenario
//	go run ./cmd/simulator -scenario sunny-day,device-auth
//	go run ./cmd/simulator -list
//
// Device mode streams readings to one existing device, for watching the
// web app update:
//
//	go run ./cmd/simulator -key rbd_... -backfill 24h -interval 10s
//
// Demo mode fills a demo account with example projects for trying the web
// app by hand:
//
//	go run ./cmd/simulator -demo
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"time"

	"github.com/TarekDTM/RenewableBuddyServer/internal/pvgis"
)

const devDSN = "postgres://renewablebuddy:renewablebuddy@localhost:5433/renewablebuddy?sslmode=disable"

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func main() {
	api := flag.String("api", envOr("SIM_API_URL", "http://localhost:4000/v1"), "API base URL")
	web := flag.String("web", envOr("SIM_WEB_URL", "http://localhost:3000"), "web app URL (for links to the projects)")
	mailpit := flag.String("mailpit", envOr("SIM_MAILPIT_URL", "http://localhost:8025"), `Mailpit URL, to activate a new account; "none" activates it in the database (-db)`)
	dsn := flag.String("db", envOr("SIM_DB_DSN", devDSN), `DEVELOPMENT database DSN, used to refresh aggregates and grant tariffs:write; "none" to disable`)
	email := flag.String("email", envOr("SIM_EMAIL", "sim@renewablebuddy.test"), "account the simulator signs in with")
	password := flag.String("password", envOr("SIM_PASSWORD", "Sim-runner-2026"), "that account's password")
	only := flag.String("scenario", "all", "comma-separated scenarios to run, or all")
	list := flag.Bool("list", false, "list the scenarios and exit")
	tzName := flag.String("tz", "Africa/Cairo", "site time zone: drives the sun and the savings months")
	seed := flag.Int64("seed", 1, "random seed; the same seed gives the same readings")
	wait := flag.Duration("wait", 65*time.Minute,
		"without -db, how long a check may wait for the refresh policies (5-minute view: 5 min, hourly view: 1 h)")
	keep := flag.Bool("keep", true, "keep the scenario projects to look at in the web app (they are replaced on the next run)")
	liveCount := flag.Int("live-count", 4, "live-stream scenario: number of readings")
	liveEvery := flag.Duration("live-every", 2*time.Second, "live-stream scenario: time between readings")

	demo := flag.Bool("demo", false, "fill the demo account with example projects and history, then stream one device live")
	history := flag.Bool("history", false, "fill the history account with months of hypothetical history for a family home and a farm (writes to the dev database)")
	historyMonths := flag.Int("months", 6, "history and demo modes: full months of history before the current month (which is included so far)")
	demoAdmin := flag.Bool("demo-admin", envOr("SIM_DEMO_ADMIN", "true") == "true", "demo mode: make the demo account an admin (local development; false for a public demo)")
	demoReadOnly := flag.Bool("demo-read-only", envOr("SIM_DEMO_READ_ONLY", "false") == "true", "demo mode: make the demo account read-only once it is set up (public demo; needs -db)")
	demoLive := flag.Bool("demo-live", true, "demo mode: keep streaming the first project's inverter afterwards (Ctrl-C to stop)")
	key := flag.String("key", "", "device mode: stream readings to the device with this key")
	backfill := flag.Duration("backfill", 0, "device mode: first upload this much history (at most 7 days)")
	step := flag.Duration("step", time.Minute, "device mode: spacing of backfilled readings")
	interval := flag.Duration("interval", 10*time.Second, "device mode: time between live readings")
	count := flag.Int("count", 0, "device mode: stop after this many live readings (0 = until Ctrl-C)")
	weather := flag.String("weather", "sunny", "device mode: sunny, cloudy or overcast")
	kwp := flag.Float64("kwp", 4, "device mode: installed panels, kWp")
	health := flag.Float64("health", 1, "device mode: share of the expected output the panels deliver (0.7 = dusty or faulty)")
	boardStrings := flag.Int("board-strings", 0, "device mode: also send monitoring-board readings for this many strings (0 = no board)")
	deadString := flag.Int("dead-string", 0, "device mode with a board: this string produces nothing")
	lat := flag.Float64("lat", siteLat, "device mode: site latitude, for the PVGIS output and sunrise/sunset")
	lon := flag.Float64("lon", siteLon, "device mode: site longitude")
	pvgisURL := flag.String("pvgis-url", envOr("PVGIS_URL", pvgis.DefaultBaseURL), "device mode: PVGIS API")
	battery := flag.Float64("battery", 10, "device mode: battery size in kWh (0 = none)")
	loadScale := flag.Float64("load-scale", 1, "device mode: multiplies the household load")
	flag.Parse()

	if *list {
		for _, s := range scenarios {
			fmt.Printf("  %-18s %s\n", s.name, s.about)
		}
		return
	}

	tz, err := time.LoadLocation(*tzName)
	if err != nil {
		fail("unknown -tz %q: %v", *tzName, err)
	}

	c := newClient(*api)
	if *history {
		e, p := *email, *password
		if e == "sim@renewablebuddy.test" {
			e, p = historyEmail, historyPassword
		}
		var db *devDB
		if *dsn != "" && *dsn != "none" {
			if db, err = openDevDB(*dsn); err != nil {
				fail("dev database unreachable: %v", err)
			}
		}
		if err := historyMode(c, db, tz, *seed, *web, *mailpit, e, p, *historyMonths); err != nil {
			fail("%v", err)
		}
		return
	}
	if *demo {
		e, p := *email, *password
		if e == "sim@renewablebuddy.test" {
			e, p = demoEmail, demoPassword
		}
		var db *devDB
		if *dsn != "" && *dsn != "none" {
			if db, err = openDevDB(*dsn); err != nil {
				fmt.Printf("Dev database unreachable (%v): history may take up to an hour to appear.\n", err)
				db = nil
			}
		}
		if db != nil {
			c.activateInDB = db.activate
		}
		live, err := demoMode(c, db, tz, *seed, *web, *mailpit, e, p, *historyMonths, demoOptions{admin: *demoAdmin, readOnly: *demoReadOnly})
		if err != nil {
			fail("%v", err)
		}
		if *demoLive && len(live) > 0 {
			fmt.Printf("\nStreaming %d devices live every 10s (Ctrl-C to stop).\n", len(live))
			errs := make(chan error, len(live))
			for _, d := range live {
				go func(d liveDevice) {
					// Each device has its own client, which paces its own requests.
					errs <- deviceMode(newClient(*api), d.key, d.sim, 0, time.Minute, 10*time.Second, 0)
				}(d)
			}
			if err := <-errs; err != nil {
				fail("%v", err)
			}
		}
		return
	}
	if *key != "" {
		if *health <= 0 || *health > 1.5 || *kwp < 0 {
			fail("-health must be between 0 and 1.5 and -kwp at least 0")
		}
		s := site{KWp: *kwp, Health: *health, Weather: []string{*weather}, BatteryKWh: *battery, LoadScale: *loadScale,
			Sensors: allSensors}
		if *boardStrings > 0 {
			if *boardStrings > 24 || *deadString > *boardStrings || *deadString < 0 {
				fail("-board-strings must be 1-24 and -dead-string one of them")
			}
			s.Board = &board{Strings: *boardStrings}
			if *deadString > 0 {
				s.Board.Faults = []stringFault{{Index: *deadString, Dead: true}}
			}
		}
		y := directYield(*pvgisURL, *lat, *lon)
		fmt.Printf("Solar: %s\n", y.source)
		sm := newSim(s, y, tz, *seed)
		sm.lat, sm.lon = *lat, *lon
		if err := deviceMode(c, *key, sm, *backfill, *step, *interval, *count); err != nil {
			fail("%v", err)
		}
		return
	}

	selected, err := pick(*only)
	if err != nil {
		fail("%v", err)
	}
	if *liveEvery < time.Second {
		*liveEvery = time.Second // readings are stored to the second
	}

	fmt.Printf("API %s, signing in as %s\n", *api, *email)
	if err := c.signIn(*email, *password, *mailpit); err != nil {
		fail("%v", err)
	}

	yield := apiYield(c, siteLat, siteLon)
	fmt.Printf("Solar: %s, 1 kWp = %.2f kWh/day this month\n", yield.source, yield.forMonth(time.Now().In(tz)))
	e := &env{c: c, tz: tz, yield: yield, seed: *seed, wait: *wait, web: *web, email: *email,
		liveCount: *liveCount, liveEvery: *liveEvery, tag: fmt.Sprint(time.Now().Unix())}
	if *dsn != "" && *dsn != "none" {
		if e.db, err = openDevDB(*dsn); err != nil {
			fmt.Printf("Dev database unreachable (%v).\n", err)
			e.db = nil
		}
	}
	if e.db != nil {
		fmt.Println("Dev database connected: aggregates are refreshed right after uploads.")
	} else {
		fmt.Printf("No dev database: checks on backfilled readings wait for the refresh policies (up to %s;\n"+
			"the hourly view refreshes once an hour), and the tariff scenarios are skipped unless the\n"+
			"account already has tariffs:write.\n", *wait)
	}

	// Replace the projects of earlier runs so they don't pile up.
	if old, err := c.projects(); err == nil {
		for _, p := range old {
			if strings.HasPrefix(p.Title, "Sim: ") {
				_ = c.deleteProject(p.ID)
			}
		}
	}

	start := time.Now()
	var runs []*run
	for _, s := range selected {
		fmt.Printf("\n== %s: %s\n", s.name, s.about)
		r := &run{name: s.name}
		if err := s.run(e, r); err != nil {
			r.add("FAIL", "scenario stopped", err.Error())
		}
		runs = append(runs, r)
	}

	if !*keep {
		if ps, err := c.projects(); err == nil {
			for _, p := range ps {
				if strings.HasPrefix(p.Title, "Sim: ") {
					_ = c.deleteProject(p.ID)
				}
			}
		}
	}

	fmt.Printf("\n%-18s %5s %5s %5s\n", "scenario", "pass", "fail", "skip")
	failed := 0
	for _, r := range runs {
		fmt.Printf("%-18s %5d %5d %5d\n", r.name, r.count("PASS"), r.count("FAIL"), r.count("SKIP"))
		failed += r.count("FAIL")
	}
	fmt.Printf("\n%d check(s) failed, %s\n", failed, time.Since(start).Round(time.Second))
	if *keep {
		fmt.Printf("Sign in at %s as %s / %s to see the scenario projects.\n", *web, *email, *password)
	}
	if failed > 0 {
		os.Exit(1)
	}
}

func pick(names string) ([]scenario, error) {
	if names == "all" || names == "" {
		return scenarios, nil
	}
	var out []scenario
	for _, name := range strings.Split(names, ",") {
		name = strings.TrimSpace(name)
		found := false
		for _, s := range scenarios {
			if s.name == name {
				out = append(out, s)
				found = true
			}
		}
		if !found {
			return nil, fmt.Errorf("unknown scenario %q (see -list)", name)
		}
	}
	return out, nil
}

// deviceMode behaves like one real device: optional history first, then a
// reading every interval until stopped.
func deviceMode(c *client, key string, s *sim, backfill, step, interval time.Duration, count int) error {
	if interval < time.Second {
		return fmt.Errorf("-interval must be at least 1s")
	}
	if backfill > 7*24*time.Hour-5*time.Minute {
		backfill = 7*24*time.Hour - 5*time.Minute
	}
	send := func(rs []reading) (int64, error) {
		status, stored, _, raw, err := c.upload(key, map[string]any{"readings": rs})
		if err != nil {
			return 0, err
		}
		if status != 200 {
			return 0, fmt.Errorf("upload rejected with %d: %s", status, strings.TrimSpace(raw))
		}
		return stored, nil
	}

	last := time.Now()
	if backfill > 0 {
		rs := s.series(last, backfill, step, nil)
		var stored int64
		for i := 0; i < len(rs); i += 500 {
			n, err := send(rs[i:min(i+500, len(rs))])
			if err != nil {
				return err
			}
			stored += n
		}
		fmt.Printf("Backfilled %d readings (%d new) covering %s.\n", len(rs), stored, backfill)
		fmt.Println("Charts show them within 5 minutes (7-day chart and savings within an hour).")
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	fmt.Printf("Streaming a reading every %s. Ctrl-C to stop.\n", interval)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for sent := 0; count == 0 || sent < count; sent++ {
		if sent > 0 {
			select {
			case <-ctx.Done():
				return nil
			case <-ticker.C:
			}
		}
		now := time.Now()
		rd := s.next(now, now.Sub(last))
		last = now
		if _, err := send([]reading{rd}); err != nil {
			return err
		}
		soc := "-"
		if rd.SOC != nil {
			soc = fmt.Sprintf("%.0f%%", *rd.SOC)
		}
		fmt.Printf("%s  solar %6.2f kW  load %5.2f kW  grid %6.2f kW  battery %s\n",
			now.Format("15:04:05"), value(rd.PV)/1000, value(rd.Load)/1000, value(rd.Grid)/1000, soc)
	}
	return nil
}

func fail(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "simulator: "+format+"\n", args...)
	os.Exit(2)
}
