package main

import (
	"fmt"
	"math"
	"strings"
	"time"
)

func init() {
	scenarios = append(scenarios,
		scenario{"board-healthy", "Monitoring board on a healthy array: health is good, from the sunlight sensor and DC strings", boardHealthy},
		scenario{"board-cloudy", "Cloudy days with the board: low output in low sunlight is not a fault", boardCloudy},
		scenario{"board-faults", "Dead, shaded, weak and bypassed strings, dust, a dirty sensor and a struggling inverter are each found", boardFaults},
		scenario{"board-uploads", "The board's extra fields: accepted, stored, shown in the latest reading, and validated", boardUploads},
	)
}

type healthFinding struct {
	Severity, Code, Title, Detail string
}

type healthReport struct {
	Status      string `json:"status"`
	Performance *struct {
		Basis       string  `json:"basis"`
		Ratio       float64 `json:"ratio"`
		Measured    string  `json:"measured"`
		BrightHours float64 `json:"bright_hours"`
	} `json:"performance"`
	Inverter *struct {
		Efficiency float64 `json:"efficiency"`
	} `json:"inverter"`
	Temperature *struct {
		MaxC float64 `json:"max_c"`
	} `json:"temperature"`
	Strings []struct {
		Index           int     `json:"index"`
		Status          string  `json:"status"`
		RelativeCurrent float64 `json:"relative_current"`
		RelativeVoltage float64 `json:"relative_voltage"`
		WeakHours       []int   `json:"weak_hours"`
	} `json:"strings"`
	Findings []healthFinding `json:"findings"`
}

func (h healthReport) has(code string) bool {
	for _, f := range h.Findings {
		if f.Code == code {
			return true
		}
	}
	return false
}

func (h healthReport) codes() string {
	var cs []string
	for _, f := range h.Findings {
		cs = append(cs, f.Severity+":"+f.Code)
	}
	return strings.Join(cs, ", ")
}

func (c *client) health(projectID int64, days int, tz *time.Location) (healthReport, error) {
	var out struct {
		Data healthReport `json:"data"`
	}
	err := c.must(200, "GET", fmt.Sprintf("/projects/%d/health?days=%d&tz=%s", projectID, days, tz.String()), nil, &out)
	return out.Data, err
}

// boardSite is a 4 kWp array of two equal strings with a board on the inverter.
func boardSite(b board, weather ...string) site {
	if len(weather) == 0 {
		weather = []string{"sunny"}
	}
	if b.Strings == 0 {
		b.Strings = 2
	}
	return site{KWp: 4, Weather: weather, BatteryKWh: 10, Sensors: allSensors, Board: &b}
}

// boardProject uploads yesterday and today (local) from a board site and
// returns the health report for those two days.
func (e *env) boardProject(r *run, label string, s site) (healthReport, error) {
	p, err := e.c.createProject("Sim: "+r.name+": "+label, projectOptions{flatRate: f(1.5), systemKWp: s.KWp})
	if err != nil {
		return healthReport{}, err
	}
	r.info("%s: project %d: %s/projects/%d", label, p.ID, strings.TrimRight(e.web, "/"), p.ID)
	_, key, err := e.device(p, "inverter")
	if err != nil {
		return healthReport{}, err
	}
	// Exactly one whole day, yesterday. Including today up to now would make
	// the results depend on the time the scenario runs: before 14:00 the
	// shaded-afternoon string would look shaded for too small a share of
	// the day to be reported.
	now := time.Now().In(e.tz)
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, e.tz)
	rs := newSim(s, e.yield, e.tz, e.seed).series(today, today.Sub(today.AddDate(0, 0, -1)), 5*time.Minute, nil)
	st := store{}
	if !e.uploadAll(r, key, st, label, rs) {
		return healthReport{}, fmt.Errorf("upload failed")
	}
	return e.c.health(p.ID, 2, e.tz)
}

func boardHealthy(e *env, r *run) error {
	h, err := e.boardProject(r, "healthy", boardSite(board{}))
	if err != nil {
		return err
	}
	r.info("status %s; findings: %s", h.Status, h.codes())
	r.check("status is good", h.Status == "good", "status %s, findings %s", h.Status, h.codes())
	if !r.check("performance measured from the sunlight sensor and DC strings", h.Performance != nil &&
		h.Performance.Basis == "irradiance_sensor" && h.Performance.Measured == "dc", "%+v", h.Performance) {
		return nil
	}
	r.info("performance ratio %.3f over %.1f bright hours", h.Performance.Ratio, h.Performance.BrightHours)
	// The simulated array is 95% of rating after wiring and mismatch.
	r.check("performance ratio is the simulated 95% (±2%)", math.Abs(h.Performance.Ratio-0.95) <= 0.02,
		"ratio %.3f", h.Performance.Ratio)
	r.check("inverter efficiency is the simulated 96.5% (±1%)", h.Inverter != nil &&
		math.Abs(h.Inverter.Efficiency-0.965) <= 0.01, "%+v", h.Inverter)
	okStrings := len(h.Strings) == 2
	for _, s := range h.Strings {
		okStrings = okStrings && s.Status == "ok"
	}
	r.check("both strings ok", okStrings, "%+v", h.Strings)
	r.check("panel temperature reported", h.Temperature != nil && h.Temperature.MaxC > 20, "%+v", h.Temperature)
	return nil
}

func boardCloudy(e *env, r *run) error {
	h, err := e.boardProject(r, "cloudy", boardSite(board{}, "cloudy", "overcast"))
	if err != nil {
		return err
	}
	r.info("status %s; findings: %s", h.Status, h.codes())
	if h.Performance == nil {
		r.check("cloudy days aren't judged as a fault", h.Status == "good" || h.Status == "not_enough_data",
			"status %s, findings %s", h.Status, h.codes())
		r.info("not enough bright sunlight to rate performance, as expected under clouds")
		return nil
	}
	r.check("cloudy days aren't judged as a fault", h.Status == "good", "status %s, findings %s", h.Status, h.codes())
	return nil
}

func boardFaults(e *env, r *run) error {
	cases := []struct {
		label   string
		b       board
		health  float64
		code    string
		status  string
		strings func(h healthReport) string // extra check; "" = fine
	}{
		{label: "dead string", b: board{Strings: 3, Faults: []stringFault{{Index: 2, Dead: true}}},
			code: "string_dead", status: "problem", strings: stringStatus(2, "dead")},
		{label: "shaded afternoon", b: board{Faults: []stringFault{{Index: 1, ShadeShare: 0.4, FromHour: 14, ToHour: 16}}},
			code: "string_shaded", status: "watch", strings: func(h healthReport) string {
				if d := stringStatus(1, "shaded")(h); d != "" {
					return d
				}
				for _, s := range h.Strings {
					if s.Index == 1 && fmt.Sprint(s.WeakHours) != "[14 15]" {
						return fmt.Sprintf("weak hours %v, want [14 15]", s.WeakHours)
					}
				}
				return ""
			}},
		{label: "weak string", b: board{Faults: []stringFault{{Index: 2, CurrentShare: 0.6}}},
			code: "string_weak", status: "problem", strings: stringStatus(2, "weak")},
		{label: "bypassed panels", b: board{Faults: []stringFault{{Index: 1, BypassedPanels: 2}}},
			code: "string_low_voltage", status: "problem", strings: stringStatus(1, "low_voltage")},
		{label: "dusty panels", b: board{}, health: 0.85, code: "slightly_low_performance", status: "watch"},
		{label: "very dirty panels", b: board{}, health: 0.7, code: "low_performance", status: "problem"},
		{label: "dirty sensor", b: board{SensorGain: 0.75}, code: "irradiance_sensor_low", status: "watch"},
		{label: "struggling inverter", b: board{InverterEff: 0.86}, code: "inverter_low_efficiency", status: "watch"},
	}
	for _, c := range cases {
		s := boardSite(c.b)
		if c.health > 0 {
			s.Health = c.health
		}
		h, err := e.boardProject(r, c.label, s)
		if err != nil {
			return err
		}
		r.check(fmt.Sprintf("%s: found (%s), status %s", c.label, c.code, c.status),
			h.has(c.code) && h.Status == c.status, "status %s, findings %s", h.Status, h.codes())
		if c.strings != nil {
			d := c.strings(h)
			r.check(c.label+": the right string is named", d == "", "%s", d)
		}
	}
	return nil
}

func stringStatus(index int, status string) func(h healthReport) string {
	return func(h healthReport) string {
		for _, s := range h.Strings {
			if s.Index == index {
				if s.Status != status {
					return fmt.Sprintf("string %d is %s, want %s (all: %+v)", index, s.Status, status, h.Strings)
				}
			} else if s.Status != "ok" {
				return fmt.Sprintf("string %d is %s, want ok", s.Index, s.Status)
			}
		}
		return ""
	}
}

func boardUploads(e *env, r *run) error {
	p, err := e.project(r, projectOptions{flatRate: f(1.5)})
	if err != nil {
		return err
	}
	_, key, err := e.device(p, "board")
	if err != nil {
		return err
	}
	at := time.Now().Add(-time.Minute).UTC().Truncate(time.Second)
	good := map[string]any{"recorded_at": at, "pv_power_watts": 2500, "irradiance_wm2": 820.5, "panel_temp_c": 51.2,
		"strings": []map[string]any{{"index": 1, "voltage_v": 335.1, "current_a": 3.9}, {"index": 2, "voltage_v": 334.8, "current_a": 3.85}}}
	status, n, _, raw, err := e.c.upload(key, map[string]any{"readings": []any{good}})
	r.check("a full board reading is accepted", err == nil && status == 200 && n == 1, "status %d: %s", status, trimmed(raw))

	only := map[string]any{"recorded_at": at.Add(10 * time.Second), "strings": []map[string]any{{"index": 1, "voltage_v": 0, "current_a": 0}}}
	status, _, _, raw, _ = e.c.upload(key, map[string]any{"readings": []any{only}})
	r.check("strings alone count as a measurement", status == 200, "status %d: %s", status, trimmed(raw))

	latest, err := e.c.latest(p.ID)
	if err == nil && len(latest) == 1 {
		l := latest[0]
		r.check("latest reading includes the board's values", l.RecordedAt.Equal(at.Add(10*time.Second)) &&
			len(l.Strings) == 1 && l.Strings[0].Index == 1, "%+v", l)
	} else {
		r.check("latest reading includes the board's values", false, "%v %+v", err, latest)
	}
	// The full reading, checked through the health endpoint's string list is
	// covered by the other scenarios; here check the earlier one directly.
	status, raw2, _ := e.c.do("GET", fmt.Sprintf("/projects/%d/telemetry/latest", p.ID), nil, nil, nil)
	r.check("latest reading is JSON with strings", status == 200 && strings.Contains(raw2, `"strings"`), "status %d: %s", status, trimmed(raw2))

	bad := []struct {
		name string
		mut  func(m map[string]any)
		want string
	}{
		{"irradiance above 1800", func(m map[string]any) { m["irradiance_wm2"] = 2000 }, "irradiance_wm2"},
		{"negative irradiance", func(m map[string]any) { m["irradiance_wm2"] = -5 }, "irradiance_wm2"},
		{"panel at 150 °C", func(m map[string]any) { m["panel_temp_c"] = 150 }, "panel_temp_c"},
		{"string index 0", func(m map[string]any) {
			m["strings"] = []map[string]any{{"index": 0, "voltage_v": 300, "current_a": 3}}
		}, "index"},
		{"string listed twice", func(m map[string]any) {
			m["strings"] = []map[string]any{{"index": 1, "voltage_v": 300, "current_a": 3}, {"index": 1, "voltage_v": 300, "current_a": 3}}
		}, "twice"},
		{"string without current", func(m map[string]any) {
			m["strings"] = []map[string]any{{"index": 1, "voltage_v": 300}}
		}, "current_a"},
		{"string at 2000 V", func(m map[string]any) {
			m["strings"] = []map[string]any{{"index": 1, "voltage_v": 2000, "current_a": 3}}
		}, "voltage_v"},
		{"negative string current", func(m map[string]any) {
			m["strings"] = []map[string]any{{"index": 1, "voltage_v": 300, "current_a": -1}}
		}, "current_a"},
		{"25 strings", func(m map[string]any) {
			var ss []map[string]any
			for i := 1; i <= 25; i++ {
				ss = append(ss, map[string]any{"index": i, "voltage_v": 300, "current_a": 3})
			}
			m["strings"] = ss
		}, "24"},
		{"unknown field", func(m map[string]any) { m["string_power"] = 5 }, "unknown"},
	}
	for i, b := range bad {
		m := map[string]any{"recorded_at": at.Add(time.Duration(20+i) * time.Second), "pv_power_watts": 100}
		b.mut(m)
		status, _, _, raw, _ := e.c.upload(key, map[string]any{"readings": []any{m}})
		r.check("rejects "+b.name, (status == 422 || status == 400) && strings.Contains(raw, b.want),
			"status %d: %s", status, trimmed(raw))
	}
	return nil
}
