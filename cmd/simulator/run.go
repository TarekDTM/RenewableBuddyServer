package main

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// env is what every scenario runs against.
type env struct {
	c         *client
	db        *devDB // nil: no forced aggregate refresh
	tz        *time.Location
	yield     *solarYield // typical output per kWp at the site, from PVGIS
	seed      int64
	wait      time.Duration // how long to wait for aggregates without -db
	web       string
	email     string
	liveCount int
	liveEvery time.Duration
	tag       string // makes device IDs unique per run
}

type result struct {
	status, name, detail string
}

// run collects one scenario's checks and prints them as they happen.
type run struct {
	name    string
	results []result
}

func (r *run) add(status, name, detail string) {
	r.results = append(r.results, result{status, name, detail})
	line := fmt.Sprintf("   %-4s %s", status, name)
	if detail != "" && status != "PASS" {
		line += "\n          " + strings.ReplaceAll(detail, "\n", "\n          ")
	}
	fmt.Println(line)
}

func (r *run) check(name string, ok bool, detail string, args ...any) bool {
	if ok {
		r.add("PASS", name, "")
	} else {
		r.add("FAIL", name, fmt.Sprintf(detail, args...))
	}
	return ok
}

func (r *run) skip(name, why string) { r.add("SKIP", name, why) }

func (r *run) info(format string, args ...any) {
	fmt.Printf("   %-4s %s\n", "INFO", fmt.Sprintf(format, args...))
}

func (r *run) count(status string) int {
	n := 0
	for _, x := range r.results {
		if x.status == status {
			n++
		}
	}
	return n
}

// ---------------------------------------------------------------- set-up

func (e *env) project(r *run, opt projectOptions) (project, error) {
	p, err := e.c.createProject("Sim: "+r.name, opt)
	if err != nil {
		return p, fmt.Errorf("creating the project: %w", err)
	}
	r.info("project %d: %s/projects/%d", p.ID, strings.TrimRight(e.web, "/"), p.ID)
	return p, nil
}

func (e *env) device(p project, name string) (device, string, error) {
	uid := fmt.Sprintf("SIM-%d-%s-%s", p.ID, name, e.tag)
	d, key, err := e.c.createDevice(p.ID, uid, name)
	if err != nil {
		return d, "", fmt.Errorf("registering device %s: %w", name, err)
	}
	return d, key, nil
}

// uploadAll sends readings in batches of up to 500, as a device would, and
// checks that the server stored exactly the readings it hadn't seen.
func (e *env) uploadAll(r *run, key string, st store, deviceName string, rs []reading) bool {
	var stored, fresh int64
	batches := 0
	for i := 0; i < len(rs); i += 500 {
		batch := rs[i:min(i+500, len(rs))]
		status, n, _, raw, err := e.c.upload(key, map[string]any{"readings": batch})
		batches++
		if err != nil || status != 200 {
			r.check(fmt.Sprintf("upload batch %d from %s", batches, deviceName), false,
				"status %d %v: %s", status, err, strings.TrimSpace(raw))
			return false
		}
		stored += n
		fresh += st.add(deviceName, batch)
	}
	return r.check(fmt.Sprintf("%s uploads %d readings in %d batch(es)", deviceName, len(rs), batches),
		stored == fresh, "server stored %d, expected %d new", stored, fresh)
}

// settle makes backfilled readings visible to the aggregates. With -db the
// refresh is forced; otherwise the checks wait for the refresh policies.
func (e *env) settle(r *run, st store) {
	if e.db == nil || st.count() == 0 {
		return
	}
	if err := e.db.refresh(st.earliest()); err != nil {
		r.info("forcing the aggregate refresh failed (%v); waiting for the policies instead", err)
	}
}

// eventually retries fn until it reports no difference or time runs out.
func (e *env) eventually(fn func() string) string {
	wait, every := 10*time.Second, 2*time.Second
	if e.db == nil {
		wait, every = e.wait, 15*time.Second
	}
	deadline := time.Now().Add(wait)
	announced := false
	for {
		msg := fn()
		if msg == "" || !time.Now().Before(deadline) {
			return msg
		}
		if !announced && e.db == nil {
			fmt.Printf("          waiting up to %s for the aggregate refresh (%s)\n", wait, msg)
			announced = true
		}
		time.Sleep(every)
	}
}

// ---------------------------------------------------------------- verifying

func (e *env) seriesDiff(p project, st store, resolution string, from time.Time) string {
	size := 5 * time.Minute
	if resolution == "hour" {
		size = time.Hour
	}
	from = from.Truncate(size)
	pts, err := e.c.series(p.ID, resolution, from, time.Now().Add(time.Minute))
	if err != nil {
		return err.Error()
	}
	want := st.buckets(size, from)
	got := map[time.Time]point{}
	for _, pt := range pts {
		got[pt.Bucket.UTC()] = pt
	}
	if len(pts) != len(want) {
		missing := ""
		for at := range want {
			if _, ok := got[at]; !ok && (missing == "" || at.Format(time.RFC3339) < missing) {
				missing = at.Format(time.RFC3339)
			}
		}
		if missing != "" {
			missing = ", first missing " + missing
		}
		return fmt.Sprintf("%d buckets, want %d%s", len(pts), len(want), missing)
	}
	for _, pt := range pts {
		w, ok := want[pt.Bucket.UTC()]
		if !ok {
			return fmt.Sprintf("unexpected bucket %s", pt.Bucket.UTC().Format(time.RFC3339))
		}
		if pt.Samples != w.samples {
			return fmt.Sprintf("bucket %s: %d samples, want %d", pt.Bucket.UTC().Format(time.RFC3339), pt.Samples, w.samples)
		}
		if d := firstDiff(diffPtr("solar W", pt.PV, w.pv, 0.1), diffPtr("load W", pt.Load, w.load, 0.1),
			diffPtr("grid W", pt.Grid, w.grid, 0.1), diffPtr("battery %", pt.SOC, w.soc, 0.05)); d != "" {
			return fmt.Sprintf("bucket %s: %s", pt.Bucket.UTC().Format(time.RFC3339), d)
		}
	}
	return ""
}

func (e *env) verifySeries(r *run, label string, p project, st store, resolution string, from time.Time) bool {
	diff := e.eventually(func() string { return e.seriesDiff(p, st, resolution, from) })
	return r.check(label, diff == "", "%s", diff)
}

// verifyLatest checks that each device's newest reading is the one served.
func (e *env) verifyLatest(r *run, p project, st store, names map[int64]string) bool {
	got, err := e.c.latest(p.ID)
	if err != nil {
		return r.check("latest reading per device", false, "%v", err)
	}
	if len(got) != len(names) {
		return r.check("latest reading per device", false, "%d devices reported, want %d", len(got), len(names))
	}
	for _, g := range got {
		want, ok := st.newest(names[g.DeviceID])
		if !ok {
			return r.check("latest reading per device", false, "unexpected device %d", g.DeviceID)
		}
		if !g.RecordedAt.Equal(want.RecordedAt) {
			return r.check("latest reading per device", false, "device %d: recorded_at %s, want %s",
				g.DeviceID, g.RecordedAt.UTC().Format(time.RFC3339), want.RecordedAt.Format(time.RFC3339))
		}
		if d := firstDiff(diffPtr("solar", g.PV, want.PV, 0.05), diffPtr("load", g.Load, want.Load, 0.05),
			diffPtr("grid", g.Grid, want.Grid, 0.05), diffPtr("battery", g.SOC, want.SOC, 0.05),
			diffPtr("voltage", g.Volt, want.Volt, 0.05)); d != "" {
			return r.check("latest reading per device", false, "device %d: %s", g.DeviceID, d)
		}
	}
	return r.check("latest reading per device", true, "")
}

func monthOf(t time.Time, loc *time.Location) string { return t.In(loc).Format("2006-01") }

func (e *env) savingsDiff(p project, st store, price pricer) (savingsReport, string) {
	from := monthOf(time.Now(), e.tz)
	if first := st.earliest(); !first.IsZero() {
		from = monthOf(first, e.tz)
	}
	rep, err := e.c.savings(p.ID, from, monthOf(time.Now(), e.tz), e.tz)
	if err != nil {
		return rep, err.Error()
	}
	want := st.months(e.tz)
	cost := func(kwh *float64) *float64 {
		if price == nil || kwh == nil {
			return nil
		}
		c := round2(price(*kwh))
		return &c
	}
	seen := map[string]bool{}
	for _, m := range rep.Months {
		seen[m.Month] = true
		w := want[m.Month]
		if m.Hours != w.hours {
			return rep, fmt.Sprintf("%s: %d hours with data, want %d", m.Month, m.Hours, w.hours)
		}
		wantWithout, wantWith := cost(w.load), cost(w.imp)
		var wantSavings *float64
		if wantWithout != nil && wantWith != nil {
			s := *wantWithout - *wantWith
			wantSavings = &s
		}
		if d := firstDiff(
			diffPtr("solar kWh", m.PV, w.pv, 0.005), diffPtr("load kWh", m.Load, w.load, 0.005),
			diffPtr("import kWh", m.Import, w.imp, 0.005), diffPtr("export kWh", m.Export, w.exp, 0.005),
			diffPtr("cost without solar", m.CostWithout.ptr(), wantWithout, 0.021),
			diffPtr("cost with solar", m.CostWith.ptr(), wantWith, 0.021),
			diffPtr("savings", m.Savings.ptr(), wantSavings, 0.031),
		); d != "" {
			return rep, m.Month + ": " + d
		}
	}
	for _, month := range sortedKeys(want) {
		if !seen[month] {
			return rep, "month " + month + " missing from the report"
		}
	}
	return rep, ""
}

func (e *env) verifySavings(r *run, p project, st store, price pricer) savingsReport {
	var rep savingsReport
	diff := e.eventually(func() string {
		var d string
		rep, d = e.savingsDiff(p, st, price)
		return d
	})
	r.check(fmt.Sprintf("savings match the tariff (%d month(s))", len(rep.Months)), diff == "", "%s", diff)
	return rep
}

// ---------------------------------------------------------------- helpers

func apiErrorFields(raw string) map[string]string {
	var body struct {
		Error json.RawMessage `json:"error"`
	}
	fields := map[string]string{}
	if json.Unmarshal([]byte(raw), &body) != nil {
		return fields
	}
	if json.Unmarshal(body.Error, &fields) != nil {
		var msg string
		if json.Unmarshal(body.Error, &msg) == nil {
			fields[""] = msg
		}
	}
	return fields
}

func f(v float64) *float64 { return &v }

func value(p *float64) float64 {
	if p == nil {
		return 0
	}
	return *p
}
