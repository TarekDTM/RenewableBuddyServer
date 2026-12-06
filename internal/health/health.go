// Package health checks how well a site's solar panels are performing,
// from the readings of the monitoring board on the inverter: sunlight on
// the panels (irradiance), panel temperature, each string's DC voltage and
// current, and the inverter's AC output.
//
// The central measure is the temperature-corrected performance ratio:
// energy the panels delivered / energy their rating says they should have
// delivered in the sunlight the sensor measured, at the temperature the
// panels were at. Because the sensor measures the actual sunlight, a
// cloudy day doesn't look like a fault.
//
// Strings are compared with each other at the same moment, which tells a
// dead string, a dirty or damaged one, one shaded at certain hours, and one
// with failed bypass diodes apart. This assumes the strings have the same
// panels and face the same way.
//
// Without an irradiance sensor the check falls back to comparing each
// day's output with the PVGIS typical day for the month. Weather then
// can't be told apart from a fault, so that comparison only ever says
// "watch".
package health

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"
)

// Thresholds. Rules of thumb for crystalline silicon panels, measured
// against a reference-cell irradiance sensor in the plane of the panels.
const (
	// TempCoeff is the panels' power change per °C of cell temperature
	// above 25 °C (typical crystalline silicon: -0.35 to -0.45 %/°C).
	TempCoeff = -0.0037
	// Cells run hotter than the back of the panel: about 3 °C at 1000 W/m².
	cellOverBackC = 3.0

	// Buckets with at least this much sunlight count for the performance
	// ratio; in weak light the ratio is unreliable.
	BrightWM2 = 200.0
	// Strings are compared only in good light, when differences show.
	CompareWM2 = 300.0
	// Minimum hours of bright readings before judging performance.
	MinBrightHours = 2.0

	// DC performance ratio (strings' DC power vs rating): a healthy array
	// typically measures 0.88–0.97.
	DCGood  = 0.85
	DCWatch = 0.75
	// AC performance ratio (inverter output vs rating), used when the
	// board doesn't measure the strings; includes inverter losses.
	ACGood  = 0.80
	ACWatch = 0.70
	// Above this the irradiance sensor must be reading low.
	SensorReadsLow = 1.10

	// A string producing less than this share of the others' current is
	// dead; less than StringWeak is weak.
	StringDead = 0.10
	StringWeak = 0.85
	// A string with less than this share of the others' voltage has lost
	// part of its panels (bypass diodes conducting, damaged panels).
	StringLowVoltage = 0.93

	// Inverter efficiency (AC out / DC in) in good light: 0.94–0.98 is normal.
	InverterLow = 0.92
	// AC above DC by more than this means the readings disagree.
	InverterImpossible = 1.03

	// Panels this hot lose noticeable output; worth a look at ventilation.
	HotPanelC = 75.0

	// Typical-year fallback: a full day below this share of the PVGIS
	// typical day, on average over the window, is worth watching.
	TypicalWatch = 0.75
	minFullDays  = 3
)

// StringKey names one string: devices number their strings from 1.
type StringKey struct {
	DeviceID int64
	Index    int
}

// StringSample is a string's average voltage and current over a bucket.
type StringSample struct{ VoltageV, CurrentA float64 }

// Bucket holds a project's readings averaged over one time bucket. Power is
// summed across devices; sensors are averaged.
type Bucket struct {
	Time          time.Time
	IrradianceWM2 *float64
	PanelTempC    *float64
	ACWatts       *float64
	Strings       map[StringKey]StringSample
}

// Input is everything the check needs.
type Input struct {
	SystemKWp    float64 // installed panels; 0 = unknown
	Buckets      []Bucket
	BucketLength time.Duration
	Location     *time.Location // for days and hours of the day
	From, To     time.Time
	// TypicalDaily is PVGIS's typical kWh per kWp per day for each month
	// (index 0 = January), for the fallback; nil when unavailable.
	TypicalDaily *[12]float64
	DeviceNames  map[int64]string
}

// Severity of a finding, and the overall status.
const (
	Good          = "good"
	Watch         = "watch"
	Problem       = "problem"
	Info          = "info"
	NotEnoughData = "not_enough_data"
)

type Finding struct {
	Severity string `json:"severity"` // problem, watch or info
	Code     string `json:"code"`
	Title    string `json:"title"`
	Detail   string `json:"detail"`
	// Params are the finding's figures, so a client can word it in another
	// language from Code. Ratios are fractions (0.8 = 80%).
	Params map[string]any `json:"params"`
}

type Performance struct {
	// Basis: "irradiance_sensor" or "typical_year".
	Basis string `json:"basis"`
	// Ratio of delivered to expected energy (1 = exactly the rating).
	Ratio float64 `json:"ratio"`
	// Measured: "dc" (from the strings) or "ac" (inverter output).
	Measured    string  `json:"measured"`
	ActualKWh   float64 `json:"actual_kwh"`
	ExpectedKWh float64 `json:"expected_kwh"`
	// Hours of bright readings (irradiance basis) or full days (typical year).
	BrightHours float64 `json:"bright_hours,omitempty"`
	FullDays    int     `json:"full_days,omitempty"`
	// Thresholds the ratio is judged against.
	GoodFrom  float64 `json:"good_from"`
	WatchFrom float64 `json:"watch_from"`
}

type Temperature struct {
	MaxC float64 `json:"max_c"`
	// Share of the rated output lost to heat in the bright hours.
	HeatLossPct float64 `json:"heat_loss_pct"`
}

type Inverter struct {
	Efficiency float64 `json:"efficiency"`
}

type StringReport struct {
	DeviceID        int64   `json:"device_id"`
	DeviceName      string  `json:"device_name,omitempty"`
	Index           int     `json:"index"`
	VoltageV        float64 `json:"voltage_v"` // average in good light
	CurrentA        float64 `json:"current_a"`
	RelativeVoltage float64 `json:"relative_voltage"` // vs the other strings at the same moments
	RelativeCurrent float64 `json:"relative_current"`
	Status          string  `json:"status"` // ok, weak, shaded, low_voltage or dead
	WeakHours       []int   `json:"weak_hours,omitempty"`
}

type Day struct {
	Date           string   `json:"date"` // YYYY-MM-DD, local
	Ratio          *float64 `json:"ratio"`
	EnergyKWh      *float64 `json:"energy_kwh"`
	IrradiationKWh *float64 `json:"irradiation_kwh_m2"`
}

type Report struct {
	Status      string         `json:"status"`
	From        time.Time      `json:"from"`
	To          time.Time      `json:"to"`
	Timezone    string         `json:"timezone"`
	SystemKWp   *float64       `json:"system_kwp"`
	Performance *Performance   `json:"performance"`
	Temperature *Temperature   `json:"temperature"`
	Inverter    *Inverter      `json:"inverter"`
	Strings     []StringReport `json:"strings"`
	Days        []Day          `json:"days"`
	Findings    []Finding      `json:"findings"`
}

// add records a finding. kv are its params as key, value pairs.
func (r *Report) add(severity, code, title, detail string, kv ...any) {
	params := map[string]any{}
	for i := 0; i+1 < len(kv); i += 2 {
		params[kv[i].(string)] = kv[i+1]
	}
	r.Findings = append(r.Findings, Finding{severity, code, title, detail, params})
}

func pct(x float64) string { return fmt.Sprintf("%.0f%%", x*100) }

// Check runs every check the data allows.
func Check(in Input) Report {
	rep := Report{From: in.From, To: in.To, Timezone: in.Location.String(), Strings: []StringReport{}, Days: []Day{},
		Findings: []Finding{}}
	if in.SystemKWp > 0 {
		kwp := in.SystemKWp
		rep.SystemKWp = &kwp
	}
	hours := in.BucketLength.Hours()

	// The strings each bucket must have for its DC total to count: all the
	// strings seen in the window.
	allStrings := map[StringKey]bool{}
	hasIrradiance := false
	for _, b := range in.Buckets {
		for k := range b.Strings {
			allStrings[k] = true
		}
		if b.IrradianceWM2 != nil {
			hasIrradiance = true
		}
	}
	dc := func(b Bucket) (float64, bool) {
		if len(allStrings) == 0 || len(b.Strings) < len(allStrings) {
			return 0, false
		}
		sum := 0.0
		for _, s := range b.Strings {
			sum += s.VoltageV * s.CurrentA
		}
		return sum, true
	}

	checkedSomething := false
	if in.SystemKWp <= 0 {
		rep.add(Info, "needs_system_size", "Enter the installed system size",
			"The performance check compares output with the panels' rating, so it needs the installed size (kWp) "+
				"in the project settings. The string comparison below works without it.")
	} else if hasIrradiance {
		checkedSomething = irradianceChecks(in, &rep, dc, hours) || checkedSomething
	} else {
		rep.add(Info, "no_irradiance_sensor", "No irradiance sensor readings",
			"Without a sunlight sensor the check compares output with a typical day for the month, so a cloudy "+
				"spell can look like a fault. Readings from the board's irradiance sensor make the check exact.")
		checkedSomething = typicalYearChecks(in, &rep, hours) || checkedSomething
	}

	checkedSomething = stringChecks(in, &rep, dc) || checkedSomething
	inverterCheck(in, &rep, dc)

	rep.Status = Good
	if !checkedSomething {
		rep.Status = NotEnoughData
	}
	for _, f := range rep.Findings {
		switch {
		case f.Severity == Problem:
			rep.Status = Problem
		case f.Severity == Watch && rep.Status != Problem:
			rep.Status = Watch
		}
	}
	return rep
}

// expectedWatts is what the panels' rating gives in this sunlight at this
// temperature, and at 25 °C.
func expectedWatts(kwp, g float64, backTemp *float64) (atTemp, at25 float64) {
	at25 = kwp * 1000 * g / 1000
	if backTemp == nil {
		return at25, at25
	}
	cell := *backTemp + cellOverBackC*g/1000
	return at25 * (1 + TempCoeff*(cell-25)), at25
}

func irradianceChecks(in Input, rep *Report, dc func(Bucket) (float64, bool), hours float64) bool {
	// Measure DC from the strings when every bucket has them, else AC.
	useDC := true
	brightBuckets := 0
	for _, b := range in.Buckets {
		if b.IrradianceWM2 != nil && *b.IrradianceWM2 >= BrightWM2 {
			brightBuckets++
			if _, ok := dc(b); !ok {
				useDC = false
			}
		}
	}
	measured := func(b Bucket) (float64, bool) {
		if useDC {
			return dc(b)
		}
		if b.ACWatts == nil {
			return 0, false
		}
		return *b.ACWatts, true
	}

	type dayAcc struct{ actual, expected, energy, irradiation float64 }
	days := map[string]*dayAcc{}
	var order []string
	var actual, expected, expected25, maxTemp float64
	var bright float64
	tempSeen := false
	blocked := 0.0 // hours producing well while the sensor reads dark
	for _, b := range in.Buckets {
		date := b.Time.In(in.Location).Format("2006-01-02")
		d := days[date]
		if d == nil {
			d = &dayAcc{}
			days[date] = d
			order = append(order, date)
		}
		if b.ACWatts != nil {
			d.energy += *b.ACWatts * hours / 1000
		}
		if b.PanelTempC != nil {
			if !tempSeen || *b.PanelTempC > maxTemp {
				maxTemp = *b.PanelTempC
			}
			tempSeen = true
		}
		if b.IrradianceWM2 == nil {
			continue
		}
		g := *b.IrradianceWM2
		d.irradiation += g * hours / 1000
		p, ok := measured(b)
		if ok && g < 50 && p > 0.3*in.SystemKWp*1000 {
			blocked += hours
		}
		if g < BrightWM2 || !ok {
			continue
		}
		exp, exp25 := expectedWatts(in.SystemKWp, g, b.PanelTempC)
		actual += p * hours / 1000
		expected += exp * hours / 1000
		expected25 += exp25 * hours / 1000
		d.actual += p * hours / 1000
		d.expected += exp * hours / 1000
		bright += hours
	}

	for _, date := range order {
		d := days[date]
		day := Day{Date: date}
		if d.expected > 0 && d.expected >= 1*in.SystemKWp*0.2 { // at least ~1 h of bright light
			r := d.actual / d.expected
			day.Ratio = &r
		}
		e, irr := d.energy, d.irradiation
		day.EnergyKWh, day.IrradiationKWh = &e, &irr
		rep.Days = append(rep.Days, day)
	}

	if tempSeen {
		rep.Temperature = &Temperature{MaxC: maxTemp}
		if expected25 > 0 {
			rep.Temperature.HeatLossPct = (1 - expected/expected25) * 100
		}
		if maxTemp >= HotPanelC {
			rep.add(Info, "panels_hot", fmt.Sprintf("Panels reached %.0f °C", maxTemp),
				fmt.Sprintf("Hot panels produce less (about %.1f%% of the rated output was lost to heat in this "+
					"period). This is normal on hot days; make sure air can flow behind the panels.",
					rep.Temperature.HeatLossPct), "max_c", maxTemp, "heat_loss_pct", rep.Temperature.HeatLossPct)
		}
	}
	if blocked >= 0.5 {
		rep.add(Watch, "irradiance_sensor_blocked", "The sunlight sensor reads dark while the panels produce",
			fmt.Sprintf("For about %.1f hours the panels produced well while the sensor read almost no sunlight. "+
				"Check that the sensor isn't covered, shaded or disconnected.", blocked), "hours", blocked)
	}

	if bright < MinBrightHours {
		rep.add(Info, "not_enough_sunlight", "Not enough sunlit readings yet",
			fmt.Sprintf("The performance check needs at least %.0f hours of readings in good sunlight (%.0f W/m² or "+
				"more); there are %.1f.", MinBrightHours, BrightWM2, bright),
			"min_hours", MinBrightHours, "bright_wm2", BrightWM2, "hours", bright)
		return false
	}

	good, watch, what := DCGood, DCWatch, "dc"
	if !useDC {
		good, watch, what = ACGood, ACWatch, "ac"
	}
	ratio := actual / expected
	rep.Performance = &Performance{Basis: "irradiance_sensor", Ratio: ratio, Measured: what, ActualKWh: actual,
		ExpectedKWh: expected, BrightHours: bright, GoodFrom: good, WatchFrom: watch}

	switch {
	case ratio > SensorReadsLow:
		rep.add(Watch, "irradiance_sensor_low", "The sunlight sensor reads lower than the panels receive",
			fmt.Sprintf("The panels delivered %s of what the measured sunlight allows, which isn't possible. The sensor "+
				"is probably dirty, shaded or tilted differently from the panels. Clean it and check it faces the "+
				"same way as the panels; until then the performance figure can't be trusted.", pct(ratio)), "ratio", ratio)
	case ratio < watch:
		rep.add(Problem, "low_performance", fmt.Sprintf("Panels are delivering %s of what they should", pct(ratio)),
			fmt.Sprintf("In the sunlight measured, the panels should have delivered %.1f kWh in the bright hours, "+
				"but delivered %.1f. Heavy dirt, shading or a fault is likely; see the string results below, and "+
				"have an installer check the system if cleaning doesn't help.", expected, actual),
			"ratio", ratio, "expected_kwh", expected, "actual_kwh", actual)
	case ratio < good:
		rep.add(Watch, "slightly_low_performance", fmt.Sprintf("Panels are delivering %s of what they should", pct(ratio)),
			fmt.Sprintf("A healthy system delivers %s or more. Dust is the most common cause: cleaning the panels "+
				"usually brings it back.", pct(good)), "ratio", ratio, "good_from", good)
	}
	trendChecks(rep, good)
	return true
}

// trendChecks looks at the daily ratios: a slow decline is typical of dust
// building up, a sudden lasting drop of a fault or new shade.
func trendChecks(rep *Report, good float64) {
	var ratios []float64
	var dates []string
	for _, d := range rep.Days {
		if d.Ratio != nil {
			ratios = append(ratios, *d.Ratio)
			dates = append(dates, d.Date)
		}
	}
	if len(ratios) < 4 {
		return
	}
	// Sudden: the last two days both well below the earlier median.
	n := len(ratios)
	before := median(ratios[:n-2])
	if ratios[n-1] < before-0.15 && ratios[n-2] < before-0.15 {
		rep.add(Problem, "sudden_drop", "Output dropped suddenly on "+dates[n-2],
			fmt.Sprintf("Performance fell from about %s to %s and has stayed down. A sudden drop usually means a "+
				"fault (a string or panel stopped working, a tripped breaker) or something new casting shade.",
				pct(before), pct(ratios[n-1])), "date", dates[n-2], "before", before, "after", ratios[n-1])
		return
	}
	// Gradual: the second half of the window clearly below the first.
	half := n / 2
	first, second := mean(ratios[:half]), mean(ratios[n-half:])
	if first-second >= 0.05 && second < good+0.05 {
		rep.add(Watch, "declining_performance", "Output is slowly declining",
			fmt.Sprintf("Performance went from about %s to %s over the period, in the same sunlight. Dust building up "+
				"on the panels is the usual cause; cleaning them should bring it back.", pct(first), pct(second)),
			"first", first, "second", second)
	}
}

func typicalYearChecks(in Input, rep *Report, hours float64) bool {
	if in.TypicalDaily == nil {
		return false
	}
	perDay := 24 / hours
	type dayAcc struct {
		energy  float64
		buckets int
		month   time.Month
	}
	days := map[string]*dayAcc{}
	var order []string
	for _, b := range in.Buckets {
		if b.ACWatts == nil {
			continue
		}
		local := b.Time.In(in.Location)
		date := local.Format("2006-01-02")
		d := days[date]
		if d == nil {
			d = &dayAcc{month: local.Month()}
			days[date] = d
			order = append(order, date)
		}
		d.energy += *b.ACWatts * hours / 1000
		d.buckets++
	}
	var actual, expected float64
	full := 0
	for _, date := range order {
		d := days[date]
		e := d.energy
		day := Day{Date: date, EnergyKWh: &e}
		if float64(d.buckets) >= 0.9*perDay {
			exp := in.TypicalDaily[d.month-1] * in.SystemKWp
			r := d.energy / exp
			day.Ratio = &r
			actual += d.energy
			expected += exp
			full++
		}
		rep.Days = append(rep.Days, day)
	}
	if full < minFullDays {
		rep.add(Info, "not_enough_days", "Not enough full days of readings yet",
			fmt.Sprintf("Without a sunlight sensor the check needs at least %d full days of readings; there are %d.",
				minFullDays, full), "min_days", minFullDays, "days", full)
		return false
	}
	ratio := actual / expected
	rep.Performance = &Performance{Basis: "typical_year", Ratio: ratio, Measured: "ac", ActualKWh: actual,
		ExpectedKWh: expected, FullDays: full, GoodFrom: TypicalWatch, WatchFrom: TypicalWatch}
	if ratio < TypicalWatch {
		rep.add(Watch, "below_typical", fmt.Sprintf("Output is %s of a typical day here", pct(ratio)),
			"This can be cloudy or dusty weather as well as dirty or faulty panels; without a sunlight sensor the "+
				"check can't tell which. If it continues on clear days, clean the panels and have them checked.",
			"ratio", ratio)
	}
	return true
}

func stringChecks(in Input, rep *Report, dc func(Bucket) (float64, bool)) bool {
	keys := map[StringKey]bool{}
	for _, b := range in.Buckets {
		for k := range b.Strings {
			keys[k] = true
		}
	}
	if len(keys) < 2 {
		if len(keys) == 1 {
			rep.add(Info, "single_string", "Only one string is measured",
				"Strings are checked by comparing them with each other, so this needs two or more.")
		}
		return false
	}
	sorted := make([]StringKey, 0, len(keys))
	for k := range keys {
		sorted = append(sorted, k)
	}
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].DeviceID != sorted[j].DeviceID {
			return sorted[i].DeviceID < sorted[j].DeviceID
		}
		return sorted[i].Index < sorted[j].Index
	})

	// Good-light buckets: by the sensor when there is one, else the
	// brightest part of the period by DC output.
	maxDC := 0.0
	for _, b := range in.Buckets {
		if p, ok := dc(b); ok && p > maxDC {
			maxDC = p
		}
	}
	goodLight := func(b Bucket) bool {
		if len(b.Strings) < len(keys) {
			return false
		}
		if b.IrradianceWM2 != nil {
			return *b.IrradianceWM2 >= CompareWM2
		}
		p, ok := dc(b)
		return ok && maxDC > 0 && p >= 0.4*maxDC
	}

	type acc struct {
		v, i, relV, relI float64
		refI             float64 // the others' current, for the message
		n, weak          int
		hourWeak         map[int]int
		hourAll          map[int]int
	}
	accs := map[StringKey]*acc{}
	for _, k := range sorted {
		accs[k] = &acc{hourWeak: map[int]int{}, hourAll: map[int]int{}}
	}
	for _, b := range in.Buckets {
		if !goodLight(b) {
			continue
		}
		hour := b.Time.In(in.Location).Hour()
		for _, k := range sorted {
			s := b.Strings[k]
			var otherV, otherI []float64
			for _, o := range sorted {
				if o != k {
					otherV = append(otherV, b.Strings[o].VoltageV)
					otherI = append(otherI, b.Strings[o].CurrentA)
				}
			}
			refV, refI := median(otherV), median(otherI)
			// Against dead strings this one can't look weak.
			relV, relI := 1.0, 1.0
			if refV > 0 {
				relV = s.VoltageV / refV
			}
			if refI > 0 {
				relI = s.CurrentA / refI
			}
			a := accs[k]
			a.v += s.VoltageV
			a.i += s.CurrentA
			a.refI += refI
			a.relV += relV
			a.relI += relI
			a.n++
			a.hourAll[hour]++
			if relI < StringWeak {
				a.weak++
				a.hourWeak[hour]++
			}
		}
	}

	compared := false
	for _, k := range sorted {
		a := accs[k]
		if a.n < 6 { // half an hour of 5-minute buckets
			continue
		}
		compared = true
		n := float64(a.n)
		sr := StringReport{DeviceID: k.DeviceID, DeviceName: in.DeviceNames[k.DeviceID], Index: k.Index,
			VoltageV: a.v / n, CurrentA: a.i / n, RelativeVoltage: a.relV / n, RelativeCurrent: a.relI / n, Status: "ok"}
		name := fmt.Sprintf("String %d", k.Index)
		device := ""
		if len(in.DeviceNames) > 1 && sr.DeviceName != "" {
			name = fmt.Sprintf("String %d on %s", k.Index, sr.DeviceName)
			device = sr.DeviceName
		}
		weakShare := float64(a.weak) / n
		for h, all := range a.hourAll {
			if all >= 2 && float64(a.hourWeak[h])/float64(all) >= 0.5 {
				sr.WeakHours = append(sr.WeakHours, h)
			}
		}
		sort.Ints(sr.WeakHours)

		switch {
		case sr.RelativeCurrent < StringDead:
			sr.Status = "dead"
			sr.WeakHours = nil // weak all the time, not at certain hours
			rep.add(Problem, "string_dead", name+" is producing nothing",
				fmt.Sprintf("It carries %.1f A while the others carry about %.1f A. Typical causes: a blown string fuse, "+
					"a loose or burnt connector, or an isolator switched off. Have an installer check it; don't "+
					"unplug DC connectors under load.", sr.CurrentA, a.refI/n),
				"string", k.Index, "device", device, "current_a", sr.CurrentA, "others_a", a.refI/n)
		case weakShare >= 0.8 && sr.RelativeCurrent < StringWeak:
			sr.Status = "weak"
			sev := Watch
			if sr.RelativeCurrent < 0.7 {
				sev = Problem
			}
			rep.add(sev, "string_weak", fmt.Sprintf("%s produces %s of the others' current all day", name,
				pct(sr.RelativeCurrent)),
				"Weak all day, not just at certain hours, points to dirt on these panels (bird droppings, dust) or a "+
					"damaged or degraded panel. Clean them first; if it stays weak, have the panels tested.",
				"string", k.Index, "device", device, "relative_current", sr.RelativeCurrent)
		case weakShare >= 0.15 && len(sr.WeakHours) > 0:
			sr.Status = "shaded"
			rep.add(Watch, "string_shaded", fmt.Sprintf("%s is weak around %s", name, hourRange(sr.WeakHours)),
				fmt.Sprintf("It drops to about %s of the others' current only at those times of day, which is what "+
					"shade looks like: a tree, wall, water tank or dish between the sun and part of the panels at "+
					"that hour. Removing it, or moving the panels, recovers the output.",
					pct(minRel(a.relI/n, weakShare))),
				"string", k.Index, "device", device, "hours", sr.WeakHours, "dip", minRel(a.relI/n, weakShare))
		}
		if sr.RelativeVoltage < StringLowVoltage && sr.Status != "dead" {
			if sr.Status == "ok" {
				sr.Status = "low_voltage"
			}
			sev := Watch
			if sr.RelativeVoltage < 0.85 {
				sev = Problem
			}
			rep.add(sev, "string_low_voltage", fmt.Sprintf("%s is missing %s of its voltage", name,
				pct(1-sr.RelativeVoltage)),
				"Part of the string is being bypassed: failed bypass diodes or a damaged panel (cracked cells, "+
					"burnt junction box). In a string of 10 panels each panel is about 10% of the voltage. Have "+
					"the panels in this string tested.",
				"string", k.Index, "device", device, "missing", 1-sr.RelativeVoltage)
		}
		rep.Strings = append(rep.Strings, sr)
	}
	if !compared {
		rep.add(Info, "strings_need_light", "Strings not compared yet",
			"Strings are compared in good sunlight; there aren't enough such readings yet.")
	}
	return compared
}

// minRel estimates how far down a string dips while weak.
func minRel(avg, weakShare float64) float64 {
	if weakShare <= 0 {
		return avg
	}
	// avg = weakShare*dip + (1-weakShare)*1  =>  dip = (avg - 1 + weakShare) / weakShare
	return math.Max(0, (avg-1+weakShare)/weakShare)
}

func inverterCheck(in Input, rep *Report, dc func(Bucket) (float64, bool)) {
	var ac, dcSum float64
	threshold := 0.2 * in.SystemKWp * 1000
	if in.SystemKWp <= 0 {
		for _, b := range in.Buckets {
			if p, ok := dc(b); ok && p*0.2 > threshold {
				threshold = p * 0.2
			}
		}
	}
	for _, b := range in.Buckets {
		p, ok := dc(b)
		if !ok || b.ACWatts == nil || p < threshold || p <= 0 {
			continue
		}
		ac += *b.ACWatts
		dcSum += p
	}
	if dcSum == 0 {
		return
	}
	eff := ac / dcSum
	rep.Inverter = &Inverter{Efficiency: eff}
	switch {
	case eff > InverterImpossible:
		rep.add(Watch, "readings_inconsistent", "AC output is higher than the panels' DC input",
			fmt.Sprintf("The inverter reports %s of the DC power measured on the strings, which isn't possible. The "+
				"board's current or voltage sensors probably need calibrating, or a string isn't wired to the board.",
				pct(eff)), "efficiency", eff)
	case eff < InverterLow:
		rep.add(Watch, "inverter_low_efficiency", fmt.Sprintf("The inverter converts only %s of the panels' power", pct(eff)),
			"Normal is 94–98%. An inverter that runs hot (blocked vents, direct sun), or one that is failing, "+
				"converts less. Check its ventilation and ask the installer to look at it.", "efficiency", eff)
	}
}

func hourRange(hs []int) string {
	if len(hs) == 0 {
		return ""
	}
	var parts []string
	start := hs[0]
	prev := hs[0]
	flush := func(end int) {
		parts = append(parts, fmt.Sprintf("%02d:00–%02d:00", start, end+1))
	}
	for _, h := range hs[1:] {
		if h != prev+1 {
			flush(prev)
			start = h
		}
		prev = h
	}
	flush(prev)
	return strings.Join(parts, " and ")
}

func median(xs []float64) float64 {
	if len(xs) == 0 {
		return 0
	}
	s := append([]float64(nil), xs...)
	sort.Float64s(s)
	m := len(s) / 2
	if len(s)%2 == 1 {
		return s[m]
	}
	return (s[m-1] + s[m]) / 2
}

func mean(xs []float64) float64 {
	if len(xs) == 0 {
		return 0
	}
	sum := 0.0
	for _, x := range xs {
		sum += x
	}
	return sum / float64(len(xs))
}
