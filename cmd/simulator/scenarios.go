package main

import (
	"fmt"
	"math/rand"
	"strconv"
	"strings"
	"time"
)

type scenario struct {
	name, about string
	run         func(e *env, r *run) error
}

var scenarios = []scenario{
	{"sunny-day", "Clear day: 24 h of 1-minute readings with a 10 kWh battery; exports at midday", sunnyDay},
	{"cloudy-day", "Passing clouds: solar output jumps around all day", cloudyDay},
	{"no-sun", "Overcast or broken panels: no solar at all, so savings must be exactly zero", noSun},
	{"export-heavy", "Big array, small load, no battery: most solar is exported and isn't credited", exportHeavy},
	{"no-battery", "Site without a battery: battery fields stay empty everywhere", noBattery},
	{"no-grid-sensor", "Device without a grid meter: import and savings must be null, never 0", noGridSensor},
	{"multi-device", "Inverter (solar + battery) and a separate meter (load + grid) on one site", multiDevice},
	{"sparse-readings", "Readings every 15 min with a third missing: hours are extrapolated", sparseReadings},
	{"week-history", "7 days of 5-minute history; splits correctly across a month boundary", weekHistory},
	{"offline-backfill", "Device offline for 6 h, then uploads its buffer late; the gap fills in", offlineBackfill},
	{"live-stream", "Real-time readings one at a time; latest reading and last-seen update", liveStream},
	{"duplicate-retry", "Device retries uploads: repeats are skipped, the first value wins", duplicateRetry},
	{"invalid-readings", "Every kind of bad upload is rejected whole; edge values are accepted", invalidReadings},
	{"device-auth", "Missing, wrong, disabled, rotated and deleted device keys", deviceAuth},
	{"tiered-tariff", "Progressive tiered tariff with heavy load crossing several bands", tieredTariff},
	{"tierless-tariff", "Tariff scheme without tiers: kWh reported, costs null, warning shown", tierlessTariff},
}

// standard runs the common flow: one device, generated readings, then
// checks on the 5-minute chart, the latest reading and savings.
type standard struct {
	site       site
	span, step time.Duration
	drop       func(time.Time) bool
	flatRate   float64
}

func (e *env) runStandard(r *run, s standard) (project, store, savingsReport, error) {
	if s.flatRate == 0 {
		s.flatRate = 1.5
	}
	st := store{}
	p, err := e.project(r, projectOptions{flatRate: f(s.flatRate), systemKWp: s.site.KWp})
	if err != nil {
		return p, st, savingsReport{}, err
	}
	d, key, err := e.device(p, "inverter")
	if err != nil {
		return p, st, savingsReport{}, err
	}
	rs := newSim(s.site, e.yield, e.tz, e.seed).series(time.Now(), s.span, s.step, s.drop)
	if !e.uploadAll(r, key, st, "inverter", rs) {
		return p, st, savingsReport{}, fmt.Errorf("upload failed")
	}
	e.settle(r, st)
	if s.span <= 7*24*time.Hour-10*time.Minute {
		e.verifySeries(r, "5-minute chart matches the readings", p, st, "5min", st.earliest())
	}
	e.verifyLatest(r, p, st, map[int64]string{d.ID: "inverter"})
	rep := e.verifySavings(r, p, st, flatPrice(s.flatRate))
	return p, st, rep, nil
}

var batterySite = site{KWp: 4, Weather: []string{"sunny"}, BatteryKWh: 10, Sensors: allSensors}

func sunnyDay(e *env, r *run) error {
	p, _, rep, err := e.runStandard(r, standard{site: batterySite, span: 24 * time.Hour, step: time.Minute})
	if err != nil {
		return err
	}
	if err := e.checkCapacity(r, p, batterySite.BatteryKWh); err != nil {
		return err
	}
	t := rep.Total
	r.check("solar produced energy", value(t.PV) > 1, "solar %.2f kWh", value(t.PV))
	r.check("savings are positive", value(t.Savings.ptr()) > 0, "savings %.2f", value(t.Savings.ptr()))
	r.info("24 h: solar %.1f kWh, load %.1f kWh, import %.1f kWh, export %.1f kWh, saved %.2f %s",
		value(t.PV), value(t.Load), value(t.Import), value(t.Export), value(t.Savings.ptr()), rep.Currency)
	return nil
}

func cloudyDay(e *env, r *run) error {
	s := batterySite
	s.Weather = []string{"cloudy"}
	_, _, rep, err := e.runStandard(r, standard{site: s, span: 24 * time.Hour, step: time.Minute})
	if err != nil {
		return err
	}
	r.info("24 h cloudy: solar %.1f kWh, saved %.2f %s", value(rep.Total.PV), value(rep.Total.Savings.ptr()), rep.Currency)
	return nil
}

func noSun(e *env, r *run) error {
	s := site{KWp: 4, Weather: []string{"overcast"}, Sensors: allSensors}
	_, _, rep, err := e.runStandard(r, standard{site: s, span: 12 * time.Hour, step: time.Minute})
	if err != nil {
		return err
	}
	t := rep.Total
	r.check("no solar energy", near(value(t.PV), 0, 0.001), "solar %.3f kWh", value(t.PV))
	r.check("everything is imported", near(value(t.Import), value(t.Load), 0.01), "import %.3f, load %.3f", value(t.Import), value(t.Load))
	r.check("savings are exactly zero", t.Savings != nil && near(value(t.Savings.ptr()), 0, 0.001), "savings %s", fmtPtr(t.Savings.ptr()))
	return nil
}

func exportHeavy(e *env, r *run) error {
	s := site{KWp: 6, Weather: []string{"sunny"}, LoadScale: 0.25, Sensors: allSensors}
	_, _, rep, err := e.runStandard(r, standard{site: s, span: 24 * time.Hour, step: time.Minute})
	if err != nil {
		return err
	}
	t := rep.Total
	r.check("site exports more than it imports", value(t.Export) > value(t.Import), "export %.2f, import %.2f", value(t.Export), value(t.Import))
	r.check("savings never exceed the bill without solar (export isn't credited)",
		value(t.Savings.ptr()) <= value(t.CostWithout.ptr())+0.001, "savings %.2f > cost without solar %.2f",
		value(t.Savings.ptr()), value(t.CostWithout.ptr()))
	return nil
}

func noBattery(e *env, r *run) error {
	s := site{KWp: 4, Weather: []string{"sunny"}, Sensors: allSensors}
	p, _, _, err := e.runStandard(r, standard{site: s, span: 24 * time.Hour, step: time.Minute})
	if err != nil {
		return err
	}
	pts, err := e.c.series(p.ID, "5min", time.Now().Add(-24*time.Hour), time.Now().Add(time.Minute))
	if err != nil {
		return err
	}
	withSOC := 0
	for _, pt := range pts {
		if pt.SOC != nil {
			withSOC++
		}
	}
	r.check("no battery values in the chart", len(pts) > 0 && withSOC == 0, "%d of %d buckets have a battery value", withSOC, len(pts))
	return e.checkCapacity(r, p, 0)
}

// checkCapacity checks the battery capacity the inverter reported reached
// the device, and that the latest reading turns the charge into kWh with
// it. want 0 means no battery: both stay null.
func (e *env) checkCapacity(r *run, p project, want float64) error {
	devs, err := e.c.devices(p.ID)
	if err != nil {
		return err
	}
	latest, err := e.c.latest(p.ID)
	if err != nil {
		return err
	}
	if len(devs) == 0 || len(latest) == 0 {
		r.check("device and latest reading exist", false, "%d devices, %d latest readings", len(devs), len(latest))
		return nil
	}
	d, l := devs[0], latest[0]
	if want == 0 {
		r.check("no battery capacity on the device", d.Capacity == nil, "capacity %s", fmtPtr(d.Capacity))
		r.check("no stored energy in the latest reading", l.Stored == nil, "stored %s", fmtPtr(l.Stored))
		return nil
	}
	r.check("device keeps the capacity the inverter reported", d.Capacity != nil && near(*d.Capacity, want, 0.01),
		"capacity %s kWh, want %.1f", fmtPtr(d.Capacity), want)
	ok := l.Stored != nil && l.SOC != nil && near(*l.Stored, *l.SOC*want/100, 0.02)
	r.check("latest reading gives the energy stored", ok, "stored %s kWh at %s%%", fmtPtr(l.Stored), fmtPtr(l.SOC))
	return nil
}

func noGridSensor(e *env, r *run) error {
	s := batterySite
	s.Sensors = sensors{PV: true, Battery: true, Load: true}
	_, _, rep, err := e.runStandard(r, standard{site: s, span: 24 * time.Hour, step: time.Minute})
	if err != nil {
		return err
	}
	t := rep.Total
	r.check("cost without solar still priced", t.CostWithout != nil, "cost_without_solar is null")
	r.check("import, cost with solar and savings are null (not 0)",
		t.Import == nil && t.CostWith == nil && t.Savings == nil,
		"import %s, cost_with_solar %s, savings %s", fmtPtr(t.Import), fmtPtr(t.CostWith.ptr()), fmtPtr(t.Savings.ptr()))
	return nil
}

func multiDevice(e *env, r *run) error {
	p, err := e.project(r, projectOptions{flatRate: f(1.5)})
	if err != nil {
		return err
	}
	inv, invKey, err := e.device(p, "inverter")
	if err != nil {
		return err
	}
	meter, meterKey, err := e.device(p, "meter")
	if err != nil {
		return err
	}
	// One site, two devices: each reports only what it measures.
	full := newSim(batterySite, e.yield, e.tz, e.seed).series(time.Now(), 24*time.Hour, time.Minute, nil)
	var invRs, meterRs []reading
	for i, rd := range full {
		invRs = append(invRs, reading{RecordedAt: rd.RecordedAt, PV: rd.PV, SOC: rd.SOC, Volt: rd.Volt})
		// The meter's clock is offset by 20 s, as real devices' clocks are.
		if i%2 == 0 {
			meterRs = append(meterRs, reading{RecordedAt: rd.RecordedAt.Add(20 * time.Second), Load: rd.Load, Grid: rd.Grid})
		}
	}
	st := store{}
	if !e.uploadAll(r, invKey, st, "inverter", invRs) || !e.uploadAll(r, meterKey, st, "meter", meterRs) {
		return fmt.Errorf("upload failed")
	}
	e.settle(r, st)
	e.verifySeries(r, "5-minute chart combines both devices", p, st, "5min", st.earliest())
	e.verifySeries(r, "hourly chart combines both devices", p, st, "hour", st.earliest())
	e.verifyLatest(r, p, st, map[int64]string{inv.ID: "inverter", meter.ID: "meter"})
	e.verifySavings(r, p, st, flatPrice(1.5))
	return nil
}

func sparseReadings(e *env, r *run) error {
	rng := rand.New(rand.NewSource(e.seed + 7))
	drop := func(time.Time) bool { return rng.Float64() < 0.35 }
	_, _, _, err := e.runStandard(r, standard{site: batterySite, span: 24 * time.Hour, step: 15 * time.Minute, drop: drop})
	return err
}

func weekHistory(e *env, r *run) error {
	s := batterySite
	s.Weather = []string{"sunny", "cloudy", "sunny", "sunny", "overcast", "cloudy", "sunny"}
	p, st, rep, err := e.runStandard(r, standard{site: s, span: 7*24*time.Hour - 15*time.Minute, step: 5 * time.Minute})
	if err != nil {
		return err
	}
	e.verifySeries(r, "hourly chart matches the readings", p, st, "hour", st.earliest())
	withData := 0
	for _, m := range rep.Months {
		if m.Hours > 0 {
			withData++
		}
	}
	if withData > 1 {
		r.info("the week spans %d calendar months in %s; each month was checked separately", withData, e.tz)
	} else {
		r.info("the week falls in one calendar month; run in the first 6 days of a month to also cover the month split")
	}
	return nil
}

func offlineBackfill(e *env, r *run) error {
	p, err := e.project(r, projectOptions{flatRate: f(1.5)})
	if err != nil {
		return err
	}
	_, key, err := e.device(p, "inverter")
	if err != nil {
		return err
	}
	now := time.Now()
	gapFrom, gapTo := now.Add(-8*time.Hour), now.Add(-2*time.Hour)
	offline := func(t time.Time) bool { return !t.Before(gapFrom) && t.Before(gapTo) }

	all := newSim(batterySite, e.yield, e.tz, e.seed).series(now, 24*time.Hour, time.Minute, nil)
	var online, buffered []reading
	for _, rd := range all {
		if offline(rd.RecordedAt) {
			buffered = append(buffered, rd)
		} else {
			online = append(online, rd)
		}
	}
	st := store{}
	if !e.uploadAll(r, key, st, "inverter", online) {
		return fmt.Errorf("upload failed")
	}
	e.settle(r, st)
	e.verifySeries(r, "chart shows the 6-hour gap while offline", p, st, "5min", st.earliest())

	r.info("device reconnects and uploads %d buffered readings", len(buffered))
	if !e.uploadAll(r, key, st, "inverter", buffered) {
		return fmt.Errorf("upload failed")
	}
	e.settle(r, st)
	e.verifySeries(r, "gap fills in after the late upload", p, st, "5min", st.earliest())
	e.verifySeries(r, "hourly chart includes the late readings", p, st, "hour", st.earliest())
	e.verifySavings(r, p, st, flatPrice(1.5))
	return nil
}

func liveStream(e *env, r *run) error {
	p, err := e.project(r, projectOptions{flatRate: f(1.5)})
	if err != nil {
		return err
	}
	d, key, err := e.device(p, "inverter")
	if err != nil {
		return err
	}
	s := newSim(batterySite, e.yield, e.tz, e.seed)
	st := store{}
	prev := time.Now().Add(-e.liveEvery)
	for i := 0; i < e.liveCount; i++ {
		if i > 0 {
			time.Sleep(e.liveEvery)
		}
		now := time.Now()
		rd := s.next(now, now.Sub(prev))
		prev = now
		status, stored, _, raw, err := e.c.upload(key, map[string]any{"readings": []reading{rd}})
		if err != nil || status != 200 || stored != 1 {
			r.check(fmt.Sprintf("live reading %d accepted", i+1), false, "status %d, stored %d %v: %s", status, stored, err, raw)
			continue
		}
		st.add("inverter", []reading{rd})
		e.verifyLatest(r, p, st, map[int64]string{d.ID: "inverter"})
	}
	devs, err := e.c.devices(p.ID)
	if err != nil {
		return err
	}
	seen := len(devs) == 1 && devs[0].LastSeenAt != nil && time.Since(*devs[0].LastSeenAt) < 2*time.Minute
	r.check("device shows as recently seen", seen, "last_seen_at not updated")
	e.verifySeries(r, "live readings appear in the chart immediately", p, st, "5min", st.earliest())
	return nil
}

func duplicateRetry(e *env, r *run) error {
	p, err := e.project(r, projectOptions{flatRate: f(1.5)})
	if err != nil {
		return err
	}
	d, key, err := e.device(p, "inverter")
	if err != nil {
		return err
	}
	now := time.Now()
	all := newSim(batterySite, e.yield, e.tz, e.seed).series(now, 3*time.Hour, time.Minute, nil)
	first, overlap := all[:120], all[60:180] // 60 already sent + 60 new
	st := store{}

	send := func(label string, rs []reading, wantStored, wantSkipped int64) {
		status, stored, skipped, raw, err := e.c.upload(key, map[string]any{"readings": rs})
		ok := err == nil && status == 200 && stored == wantStored && skipped == wantSkipped
		r.check(label, ok, "status %d, stored %d, skipped %d (want %d/%d) %v %s",
			status, stored, skipped, wantStored, wantSkipped, err, raw)
		if status == 200 {
			st.add("inverter", rs)
		}
	}
	send("first upload stores everything", first, 120, 0)
	send("identical retry stores nothing", first, 0, 120)
	send("overlapping batch stores only the new readings", overlap, 60, 60)

	// A retry with different values for an existing timestamp is ignored.
	newest, _ := st.newest("inverter")
	changed := newest
	changed.PV = f(value(newest.PV) + 999)
	send("changed values for a sent timestamp are skipped", []reading{changed}, 0, 1)

	e.settle(r, st)
	e.verifyLatest(r, p, st, map[int64]string{d.ID: "inverter"})
	e.verifySeries(r, "chart counts every reading once", p, st, "5min", st.earliest())
	return nil
}

func invalidReadings(e *env, r *run) error {
	p, err := e.project(r, projectOptions{flatRate: f(1.5)})
	if err != nil {
		return err
	}
	d, key, err := e.device(p, "inverter")
	if err != nil {
		return err
	}
	at := func(offset time.Duration) string {
		return time.Now().Add(offset).UTC().Truncate(time.Second).Format(time.RFC3339)
	}
	good := func(offset time.Duration) map[string]any {
		return map[string]any{"recorded_at": at(offset), "pv_power_watts": 1200, "load_power_watts": 800, "grid_power_watts": -400}
	}
	with := func(m map[string]any, k string, v any) map[string]any { m[k] = v; return m }
	batch := func(rs ...any) map[string]any { return map[string]any{"readings": rs} }

	many := make([]any, 501)
	for i := range many {
		many[i] = good(-time.Duration(i+1) * time.Minute)
	}

	rejected := []struct {
		name   string
		body   any
		status int
		field  string
	}{
		{"empty batch", batch(), 422, "readings"},
		{"more than 500 readings", map[string]any{"readings": many}, 422, "readings"},
		{"missing recorded_at", batch(map[string]any{"pv_power_watts": 100}), 422, "readings[0]"},
		{"older than 7 days", batch(good(-7*24*time.Hour - time.Hour)), 422, "readings[0]"},
		{"10 minutes in the future", batch(good(10 * time.Minute)), 422, "readings[0]"},
		{"battery above 100%", batch(with(good(-time.Minute), "battery_soc_pct", 101)), 422, "readings[0]"},
		{"battery below 0%", batch(with(good(-time.Minute), "battery_soc_pct", -1)), 422, "readings[0]"},
		{"zero battery capacity", batch(with(good(-time.Minute), "battery_capacity_kwh", 0)), 422, "readings[0]"},
		{"battery capacity over 2000 kWh", batch(with(good(-time.Minute), "battery_capacity_kwh", 2001)), 422, "readings[0]"},
		{"negative solar", batch(with(good(-time.Minute), "pv_power_watts", -5)), 422, "readings[0]"},
		{"negative load", batch(with(good(-time.Minute), "load_power_watts", -1)), 422, "readings[0]"},
		{"no measurements", batch(map[string]any{"recorded_at": at(-time.Minute)}), 422, "readings[0]"},
		{"one bad reading rejects the whole batch",
			batch(good(-3*time.Minute), good(-2*time.Minute), with(good(-time.Minute), "battery_soc_pct", 150)), 422, "readings[2]"},
		{"malformed JSON", []byte(`{"readings": [`), 400, ""},
		{"unknown field", map[string]any{"readings": []any{good(-time.Minute)}, "site": "x"}, 400, ""},
		{"text where a number belongs", batch(with(good(-time.Minute), "pv_power_watts", "lots")), 400, ""},
		{"readings is not a list", map[string]any{"readings": map[string]any{}}, 400, ""},
		{"bad timestamp", batch(with(good(-time.Minute), "recorded_at", "yesterday")), 400, ""},
	}
	for _, c := range rejected {
		status, _, _, raw, err := e.c.upload(key, c.body)
		ok := err == nil && status == c.status
		if ok && c.field != "" {
			_, ok = apiErrorFields(raw)[c.field]
		}
		r.check("rejects "+c.name, ok, "status %d (want %d, error on %q) %v: %s", status, c.status, c.field, err, strings.TrimSpace(raw))
	}
	got, err := e.c.latest(p.ID)
	if err != nil {
		return err
	}
	r.check("nothing stored from rejected uploads", len(got) == 0, "%d device(s) have readings", len(got))

	accepted := []struct {
		name string
		rs   []any
	}{
		{"clock 4 minutes ahead (within the 5-minute allowance)", []any{good(4 * time.Minute)}},
		{"reading 6 days 23 hours old", []any{good(-7*24*time.Hour + time.Hour)}},
		{"battery at exactly 0% and 100%", []any{
			with(good(-10*time.Minute), "battery_soc_pct", 0), with(good(-9*time.Minute), "battery_soc_pct", 100)}},
		{"exporting (negative grid)", []any{with(good(-8*time.Minute), "grid_power_watts", -2500)}},
		{"battery-only device", []any{map[string]any{"recorded_at": at(-7 * time.Minute), "battery_soc_pct": 64}}},
		{"zero solar at night", []any{with(good(-6*time.Minute), "pv_power_watts", 0)}},
	}
	for _, c := range accepted {
		status, stored, _, raw, err := e.c.upload(key, map[string]any{"readings": c.rs})
		r.check("accepts "+c.name, err == nil && status == 200 && stored == int64(len(c.rs)),
			"status %d, stored %d of %d %v: %s", status, stored, len(c.rs), err, strings.TrimSpace(raw))
	}
	got, err = e.c.latest(p.ID)
	if err != nil {
		return err
	}
	ahead, _ := time.Parse(time.RFC3339, accepted[0].rs[0].(map[string]any)["recorded_at"].(string))
	r.check("latest reading is the newest timestamp, even slightly in the future",
		len(got) == 1 && got[0].DeviceID == d.ID && got[0].RecordedAt.Equal(ahead), "got %+v", got)
	return nil
}

func deviceAuth(e *env, r *run) error {
	p, err := e.project(r, projectOptions{flatRate: f(1.5)})
	if err != nil {
		return err
	}
	d, key, err := e.device(p, "inverter")
	if err != nil {
		return err
	}
	n := 0
	try := func(label, key string, want int) {
		n++
		body := map[string]any{"readings": []any{map[string]any{
			"recorded_at":    time.Now().Add(-time.Duration(n) * time.Minute).UTC().Truncate(time.Second).Format(time.RFC3339),
			"pv_power_watts": 500,
		}}}
		status, _, _, raw, err := e.c.upload(key, body)
		r.check(label, err == nil && status == want, "status %d, want %d %v: %s", status, want, err, strings.TrimSpace(raw))
	}
	devPath := fmt.Sprintf("/projects/%d/devices/%d", p.ID, d.ID)

	try("missing key is rejected (401)", "", 401)
	try("wrong key is rejected (401)", "rbd_NOTAREALKEY0000000000000000000", 401)
	try("valid key is accepted", key, 200)

	if err := e.c.must(200, "PATCH", devPath, map[string]any{"is_active": false}, nil); err != nil {
		return err
	}
	try("disabled device is rejected (401)", key, 401)
	if err := e.c.must(200, "PATCH", devPath, map[string]any{"is_active": true}, nil); err != nil {
		return err
	}
	try("re-enabled device is accepted", key, 200)

	var rotated struct {
		APIKey string `json:"api_key"`
	}
	if err := e.c.must(200, "POST", devPath+"/key", nil, &rotated); err != nil {
		return err
	}
	try("old key stops working after rotation (401)", key, 401)
	try("new key works after rotation", rotated.APIKey, 200)

	if err := e.c.must(200, "DELETE", devPath, nil, nil); err != nil {
		return err
	}
	try("deleted device's key is rejected (401)", rotated.APIKey, 401)
	return nil
}

// ---------------------------------------------------------------- tariffs

// canWriteTariffs makes sure the simulator's account may manage tariffs.
func (e *env) canWriteTariffs(r *run) bool {
	if e.db != nil {
		if err := e.db.grant(e.email, "tariffs:write"); err != nil {
			r.info("granting tariffs:write failed: %v", err)
		}
	}
	status, _, err := e.c.do("PATCH", "/tariff-schemes/0", nil, map[string]any{}, nil)
	if err == nil && status == 403 {
		r.skip("tariff scenario", "the account lacks tariffs:write; run with -db (dev database) or grant it by hand")
		return false
	}
	return true
}

func (e *env) findOrCreateScheme(title string, tiers []map[string]any) (tariffScheme, error) {
	schemes, err := e.c.tariffSchemes()
	if err != nil {
		return tariffScheme{}, err
	}
	for _, s := range schemes {
		if s.Title == title {
			return s, nil
		}
	}
	body := map[string]any{"title": title, "currency": "EGP", "effective_from": "2026-01-01"}
	if tiers != nil {
		body["tiers"] = tiers
	}
	var out struct {
		Data tariffScheme `json:"data"`
	}
	err = e.c.must(201, "POST", "/tariff-schemes", body, &out)
	return out.Data, err
}

func parseTiers(raw []map[string]any) ([]tier, error) {
	num := func(v any) (float64, error) {
		switch x := v.(type) {
		case string:
			return strconv.ParseFloat(x, 64)
		case float64:
			return x, nil
		}
		return 0, fmt.Errorf("unexpected tier value %v", v)
	}
	var out []tier
	for _, t := range raw {
		from, err := num(t["from_kwh"])
		if err != nil {
			return nil, err
		}
		rate, err := num(t["rate_per_kwh"])
		if err != nil {
			return nil, err
		}
		tt := tier{from: from, rate: rate}
		if t["to_kwh"] != nil {
			to, err := num(t["to_kwh"])
			if err != nil {
				return nil, err
			}
			tt.to = &to
		}
		out = append(out, tt)
	}
	return out, nil
}

func tieredTariff(e *env, r *run) error {
	if !e.canWriteTariffs(r) {
		return nil
	}
	band := func(no int, from, to string, rate string) map[string]any {
		t := map[string]any{"tier_no": no, "from_kwh": from, "rate_per_kwh": rate, "to_kwh": nil}
		if to != "" {
			t["to_kwh"] = to
		}
		return t
	}
	scheme, err := e.findOrCreateScheme("Sim: tiered tariff", []map[string]any{
		band(1, "0", "50", "0.68"), band(2, "50", "100", "0.78"), band(3, "100", "200", "0.95"),
		band(4, "200", "350", "1.55"), band(5, "350", "650", "1.95"), band(6, "650", "", "2.10"),
	})
	if err != nil {
		return fmt.Errorf("creating the tariff scheme: %w", err)
	}
	tiers, err := parseTiers(scheme.Tiers)
	if err != nil || len(tiers) == 0 {
		return fmt.Errorf("reading the scheme's tiers: %v", err)
	}
	p, err := e.project(r, projectOptions{schemeID: &scheme.ID})
	if err != nil {
		return err
	}
	_, key, err := e.device(p, "inverter")
	if err != nil {
		return err
	}
	s := batterySite
	s.LoadScale = 4 // a farm with pumps and cold storage
	rs := newSim(s, e.yield, e.tz, e.seed).series(time.Now(), 48*time.Hour, 2*time.Minute, nil)
	st := store{}
	if !e.uploadAll(r, key, st, "inverter", rs) {
		return fmt.Errorf("upload failed")
	}
	e.settle(r, st)
	rep := e.verifySavings(r, p, st, tieredPrice(tiers))
	r.check("report uses the scheme's currency", rep.Currency == "EGP", "currency %q", rep.Currency)
	for _, m := range rep.Months {
		if m.Load == nil {
			continue
		}
		reached := 0
		for i, t := range tiers {
			if *m.Load > t.from {
				reached = i + 1
			}
		}
		r.info("%s: load %.1f kWh reaches tier %d of %d", m.Month, *m.Load, reached, len(tiers))
	}
	return nil
}

func tierlessTariff(e *env, r *run) error {
	if !e.canWriteTariffs(r) {
		return nil
	}
	scheme, err := e.findOrCreateScheme("Sim: tier-less tariff", nil)
	if err != nil {
		return fmt.Errorf("creating the tariff scheme: %w", err)
	}
	p, err := e.project(r, projectOptions{schemeID: &scheme.ID})
	if err != nil {
		return err
	}
	_, key, err := e.device(p, "inverter")
	if err != nil {
		return err
	}
	st := store{}
	if !e.uploadAll(r, key, st, "inverter", newSim(batterySite, e.yield, e.tz, e.seed).series(time.Now(), 3*time.Hour, time.Minute, nil)) {
		return fmt.Errorf("upload failed")
	}
	e.settle(r, st)
	rep := e.verifySavings(r, p, st, nil)
	t := rep.Total
	r.check("report warns that the tariff has no tiers", rep.Warning != "", "no warning")
	r.check("energy is reported but every cost is null",
		t.Load != nil && t.CostWithout == nil && t.CostWith == nil && t.Savings == nil,
		"load %s, costs %s / %s / %s", fmtPtr(t.Load), fmtPtr(t.CostWithout.ptr()), fmtPtr(t.CostWith.ptr()), fmtPtr(t.Savings.ptr()))

	schemePath := fmt.Sprintf("/tariff-schemes/%d", scheme.ID)
	status, _, err := e.c.do("DELETE", schemePath, nil, nil, nil)
	r.check("a scheme in use can't be deleted (409)", err == nil && status == 409, "status %d %v", status, err)
	if err := e.c.deleteProject(p.ID); err != nil {
		return err
	}
	status, _, err = e.c.do("DELETE", schemePath, nil, nil, nil)
	r.check("the scheme deletes once no project uses it", err == nil && status == 200, "status %d %v", status, err)
	r.info("project %d and the tier-less scheme were removed again", p.ID)
	return nil
}
