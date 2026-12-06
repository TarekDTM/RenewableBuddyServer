package health

import (
	"math"
	"strings"
	"testing"
	"time"
)

var cairo = func() *time.Location {
	l, err := time.LoadLocation("Africa/Cairo")
	if err != nil {
		panic(err)
	}
	return l
}()

// scene builds days of 5-minute buckets for a 4 kWp array of two equal
// strings, with clear-sky sunlight from 06:30 to 17:00 local.
type scene struct {
	days       int
	kwp        float64
	health     func(day int) float64 // share of rated output the array delivers
	stringI    func(day, hour, idx int) float64
	stringV    func(idx int) float64
	sensor     float64 // sensor reading as a share of the real sunlight
	noSensor   bool
	noStrings  bool
	panelTemp  float64 // at full sun; 0 = 25 °C (no heat loss)
	inverter   float64 // AC/DC efficiency
	cloudyDays map[int]float64
}

func (s scene) build() Input {
	if s.kwp == 0 {
		s.kwp = 4
	}
	if s.health == nil {
		s.health = func(int) float64 { return 0.92 }
	}
	if s.inverter == 0 {
		s.inverter = 0.96
	}
	if s.sensor == 0 {
		s.sensor = 1
	}
	start := time.Date(2026, 6, 1, 0, 0, 0, 0, cairo)
	var bs []Bucket
	for t := start; t.Before(start.AddDate(0, 0, s.days)); t = t.Add(5 * time.Minute) {
		day := int(t.Sub(start).Hours() / 24)
		h := float64(t.Hour()) + float64(t.Minute())/60
		g := 0.0
		if h > 6.5 && h < 17 {
			g = 1000 * math.Pow(math.Sin(math.Pi*(h-6.5)/10.5), 1.2)
		}
		if f, ok := s.cloudyDays[day]; ok {
			g *= f
		}
		temp := 25.0
		if s.panelTemp > 0 {
			temp = 25 + (s.panelTemp-25)*g/1000
		}
		cell := temp + 3*g/1000
		dcW := s.kwp * 1000 * g / 1000 * (1 + TempCoeff*(cell-25)) * s.health(day)
		b := Bucket{Time: t}
		if !s.noSensor {
			gs := g * s.sensor
			b.IrradianceWM2 = &gs
		}
		tc := temp
		b.PanelTempC = &tc
		ac := dcW * s.inverter
		b.ACWatts = &ac
		if !s.noStrings {
			b.Strings = map[StringKey]StringSample{}
			for idx := 1; idx <= 2; idx++ {
				v := 400.0
				if s.stringV != nil {
					v = s.stringV(idx)
				}
				share := 1.0
				if s.stringI != nil {
					share = s.stringI(day, t.Hour(), idx)
				}
				// Half the DC power each, scaled by the string's share.
				b.Strings[StringKey{1, idx}] = StringSample{VoltageV: v, CurrentA: dcW / 2 / 400 * share}
			}
		}
		bs = append(bs, b)
	}
	typical := [12]float64{4, 4.5, 5.2, 5.6, 5.8, 5.9, 5.9, 5.8, 5.5, 5, 4.3, 4}
	return Input{SystemKWp: s.kwp, Buckets: bs, BucketLength: 5 * time.Minute, Location: cairo,
		From: start, To: start.AddDate(0, 0, s.days), TypicalDaily: &typical, DeviceNames: map[int64]string{1: "Inverter"}}
}

func codes(r Report) string {
	var cs []string
	for _, f := range r.Findings {
		cs = append(cs, f.Code)
	}
	return strings.Join(cs, ",")
}

func has(r Report, code string) bool { return strings.Contains(","+codes(r)+",", ","+code+",") }

func TestHealthyArray(t *testing.T) {
	r := Check(scene{days: 5}.build())
	if r.Status != Good {
		t.Fatalf("status %s, findings %s", r.Status, codes(r))
	}
	if r.Performance == nil || r.Performance.Basis != "irradiance_sensor" || r.Performance.Measured != "dc" {
		t.Fatalf("performance %+v", r.Performance)
	}
	if math.Abs(r.Performance.Ratio-0.92) > 0.01 {
		t.Errorf("ratio %.3f, want 0.92", r.Performance.Ratio)
	}
	if r.Inverter == nil || math.Abs(r.Inverter.Efficiency-0.96) > 0.005 {
		t.Errorf("inverter %+v", r.Inverter)
	}
	if len(r.Strings) != 2 || r.Strings[0].Status != "ok" || r.Strings[1].Status != "ok" {
		t.Errorf("strings %+v", r.Strings)
	}
	if len(r.Days) != 5 || r.Days[0].Ratio == nil {
		t.Errorf("days %+v", r.Days)
	}
}

func TestCloudyWeatherIsNotAFault(t *testing.T) {
	r := Check(scene{days: 5, cloudyDays: map[int]float64{1: 0.3, 2: 0.5, 3: 0.35}}.build())
	if r.Status != Good {
		t.Fatalf("cloudy days flagged: status %s, findings %s", r.Status, codes(r))
	}
}

func TestDirtyPanels(t *testing.T) {
	r := Check(scene{days: 3, health: func(int) float64 { return 0.80 }}.build())
	if r.Status != Watch || !has(r, "slightly_low_performance") {
		t.Fatalf("status %s, findings %s", r.Status, codes(r))
	}
	r = Check(scene{days: 3, health: func(int) float64 { return 0.6 }}.build())
	if r.Status != Problem || !has(r, "low_performance") {
		t.Fatalf("status %s, findings %s", r.Status, codes(r))
	}
}

func TestGradualSoiling(t *testing.T) {
	r := Check(scene{days: 8, health: func(d int) float64 { return 0.95 - 0.02*float64(d) }}.build())
	if !has(r, "declining_performance") {
		t.Fatalf("findings %s", codes(r))
	}
}

func TestSuddenDrop(t *testing.T) {
	r := Check(scene{days: 6, health: func(d int) float64 {
		if d >= 4 {
			return 0.6
		}
		return 0.93
	}}.build())
	if r.Status != Problem || !has(r, "sudden_drop") {
		t.Fatalf("status %s, findings %s", r.Status, codes(r))
	}
}

func TestDeadString(t *testing.T) {
	r := Check(scene{days: 2, stringI: func(_, _, idx int) float64 {
		if idx == 2 {
			return 0
		}
		return 1
	}}.build())
	if r.Status != Problem || !has(r, "string_dead") || r.Strings[1].Status != "dead" {
		t.Fatalf("status %s, findings %s, strings %+v", r.Status, codes(r), r.Strings)
	}
}

func TestShadedString(t *testing.T) {
	r := Check(scene{days: 3, stringI: func(_, hour, idx int) float64 {
		if idx == 1 && hour >= 14 && hour < 16 {
			return 0.4
		}
		return 1
	}}.build())
	if !has(r, "string_shaded") || r.Strings[0].Status != "shaded" {
		t.Fatalf("findings %s, strings %+v", codes(r), r.Strings)
	}
	if got := r.Strings[0].WeakHours; len(got) != 2 || got[0] != 14 || got[1] != 15 {
		t.Errorf("weak hours %v, want [14 15]", got)
	}
	if !strings.Contains(r.Findings[len(r.Findings)-1].Title+r.findingTitle("string_shaded"), "14:00–16:00") {
		t.Errorf("title %q", r.findingTitle("string_shaded"))
	}
}

func (r Report) findingTitle(code string) string {
	for _, f := range r.Findings {
		if f.Code == code {
			return f.Title
		}
	}
	return ""
}

func TestWeakStringAllDay(t *testing.T) {
	r := Check(scene{days: 2, stringI: func(_, _, idx int) float64 {
		if idx == 2 {
			return 0.75
		}
		return 1
	}}.build())
	if !has(r, "string_weak") || r.Strings[1].Status != "weak" {
		t.Fatalf("findings %s, strings %+v", codes(r), r.Strings)
	}
}

func TestBypassedPanels(t *testing.T) {
	r := Check(scene{days: 2, stringV: func(idx int) float64 {
		if idx == 1 {
			return 360 // one of ten panels bypassed
		}
		return 400
	}}.build())
	if !has(r, "string_low_voltage") || r.Strings[0].Status != "low_voltage" {
		t.Fatalf("findings %s, strings %+v", codes(r), r.Strings)
	}
}

func TestInverterIssues(t *testing.T) {
	r := Check(scene{days: 2, inverter: 0.85}.build())
	if !has(r, "inverter_low_efficiency") {
		t.Fatalf("findings %s", codes(r))
	}
	r = Check(scene{days: 2, inverter: 1.1}.build())
	if !has(r, "readings_inconsistent") {
		t.Fatalf("findings %s", codes(r))
	}
}

func TestSensorProblems(t *testing.T) {
	r := Check(scene{days: 2, sensor: 0.7}.build())
	if !has(r, "irradiance_sensor_low") || has(r, "low_performance") {
		t.Fatalf("findings %s", codes(r))
	}
	r = Check(scene{days: 2, sensor: 0.01}.build())
	if !has(r, "irradiance_sensor_blocked") {
		t.Fatalf("findings %s", codes(r))
	}
}

func TestHotPanels(t *testing.T) {
	r := Check(scene{days: 2, panelTemp: 78}.build())
	if !has(r, "panels_hot") || r.Temperature == nil || r.Temperature.HeatLossPct < 5 {
		t.Fatalf("findings %s, temperature %+v", codes(r), r.Temperature)
	}
	// Heat losses are corrected for, so hot healthy panels aren't "low".
	if has(r, "low_performance") || has(r, "slightly_low_performance") {
		t.Fatalf("hot panels judged low: %s (ratio %.3f)", codes(r), r.Performance.Ratio)
	}
}

func TestWithoutStringsUsesAC(t *testing.T) {
	r := Check(scene{days: 2, noStrings: true}.build())
	if r.Performance == nil || r.Performance.Measured != "ac" || r.Status != Good {
		t.Fatalf("status %s, performance %+v, findings %s", r.Status, r.Performance, codes(r))
	}
}

func TestTypicalYearFallback(t *testing.T) {
	in := scene{days: 4, noSensor: true}.build()
	r := Check(in)
	if r.Performance == nil || r.Performance.Basis != "typical_year" || !has(r, "no_irradiance_sensor") {
		t.Fatalf("performance %+v, findings %s", r.Performance, codes(r))
	}
	// Without a sensor, even a very low output is only "watch".
	r = Check(scene{days: 4, noSensor: true, health: func(int) float64 { return 0.3 }}.build())
	if r.Status != Watch || !has(r, "below_typical") {
		t.Fatalf("status %s, findings %s", r.Status, codes(r))
	}
}

func TestNotEnoughData(t *testing.T) {
	in := scene{days: 1}.build()
	in.Buckets = in.Buckets[:90] // until 07:30
	r := Check(in)
	if r.Status != NotEnoughData {
		t.Fatalf("status %s, findings %s", r.Status, codes(r))
	}
}

func TestNoSystemSize(t *testing.T) {
	in := scene{days: 2}.build()
	in.SystemKWp = 0
	r := Check(in)
	if r.Performance != nil || !has(r, "needs_system_size") || len(r.Strings) != 2 {
		t.Fatalf("performance %+v, findings %s", r.Performance, codes(r))
	}
}
