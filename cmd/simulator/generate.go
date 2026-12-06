package main

import (
	"math"
	"math/rand"
	"time"
)

// reading is one telemetry sample as a device sends it. A nil field is a
// sensor the device doesn't have, so it is left out of the JSON.
type reading struct {
	RecordedAt time.Time `json:"recorded_at"`
	PV         *float64  `json:"pv_power_watts,omitempty"`
	SOC        *float64  `json:"battery_soc_pct,omitempty"`
	Volt       *float64  `json:"battery_voltage_v,omitempty"`
	Capacity   *float64  `json:"battery_capacity_kwh,omitempty"`
	Load       *float64  `json:"load_power_watts,omitempty"`
	Grid       *float64  `json:"grid_power_watts,omitempty"`
	// From the monitoring board.
	PanelTemp  *float64        `json:"panel_temp_c,omitempty"`
	Irradiance *float64        `json:"irradiance_wm2,omitempty"`
	Strings    []stringReading `json:"strings,omitempty"`
}

type stringReading struct {
	Index    int     `json:"index"`
	VoltageV float64 `json:"voltage_v"`
	CurrentA float64 `json:"current_a"`
}

// board is the monitoring board on the inverter: a sunlight sensor in the
// plane of the panels, a panel temperature sensor, and DC voltage and
// current sensors on each string. Faults make it report what a real fault
// looks like.
type board struct {
	Strings int // equal strings of panelsPerString panels each
	// SensorGain scales the sunlight sensor's reading (1 = accurate,
	// below 1 = dirty sensor); 0 means 1.
	SensorGain float64
	// InverterEff is AC out / DC in; 0 means 0.965.
	InverterEff float64
	Faults      []stringFault
}

// stringFault describes one string's problem.
type stringFault struct {
	Index int
	// CurrentShare scales the string's current all day (dirt, damage);
	// 0 with Dead true is a dead string.
	CurrentShare float64
	Dead         bool
	// Shade: current falls to ShadeShare between FromHour and ToHour (local).
	ShadeShare       float64
	FromHour, ToHour int
	// BypassedPanels are panels whose bypass diodes conduct: their voltage
	// (and power) is lost.
	BypassedPanels int
}

const (
	panelsPerString = 10
	panelVmp        = 34.0    // V at maximum power, 25 °C
	voltTempCoeff   = -0.0029 // per °C
	powerTempCoeff  = -0.0037 // per °C, as in the health check
	dcSystemShare   = 0.95    // wiring, mismatch and light-angle losses of a healthy array
	pvgisLossShare  = 0.86    // PVGIS output is after 14% system losses
)

// val rounds to 0.1 like a real meter and returns a pointer.
func val(v float64) *float64 {
	r := math.Round(v*10) / 10
	if r == 0 {
		r = 0 // no "-0" in the JSON
	}
	return &r
}

// sensors says which measurements a device reports.
type sensors struct{ PV, Battery, Load, Grid bool }

var allSensors = sensors{PV: true, Battery: true, Load: true, Grid: true}

// site describes the installation being simulated.
type site struct {
	KWp        float64  // installed panels, kWp (0 = no panels)
	Health     float64  // share of the expected output the panels deliver; 0 means 1 (healthy)
	Weather    []string // per local day, cycled: "sunny", "cloudy" or "overcast"
	LoadScale  float64  // multiplies the household load curve
	BatteryKWh float64  // 0 = no battery
	Sensors    sensors
	Board      *board // nil: no monitoring board
	// Profile picks the load curve: "" is the household curve the
	// scenarios use; "home-seasonal" adds summer air conditioning and a
	// winter water heater; "pump" is a farm's irrigation pump.
	Profile string
}

// sim generates a physically consistent stream of readings for a site.
// Solar output runs from the site's real sunrise to sunset. On a sunny day
// it adds up to the PVGIS typical day for the month: daily kWh per kWp x
// kWp x health. The battery charges from surplus and discharges into the
// load, and the grid covers the rest (positive = importing, negative =
// exporting).
type sim struct {
	site
	yield    *solarYield
	lat, lon float64 // for sunrise and sunset
	zone     *time.Location
	rng      *rand.Rand
	soc      float64
	cloud    float64
}

func newSim(s site, yield *solarYield, zone *time.Location, seed int64) *sim {
	if s.LoadScale == 0 {
		s.LoadScale = 1
	}
	if s.Health == 0 {
		s.Health = 1
	}
	return &sim{site: s, yield: yield, lat: siteLat, lon: siteLon, zone: zone, rng: rand.New(rand.NewSource(seed)), soc: 55, cloud: 0.5}
}

// expectedDayKWh is the solar energy of a sunny local day starting at day.
func (s *sim) expectedDayKWh(day time.Time) float64 {
	return s.yield.forMonth(day.In(s.zone)) * s.KWp * s.Health
}

// solarWatts is the clear-sky output at local time: the sun shape between
// sunrise and sunset, scaled so the day adds up to expectedDayKWh.
func (s *sim) solarWatts(local time.Time, h float64) float64 {
	rise, set := sunWindow(s.lat, s.lon, local)
	if h <= rise || h >= set {
		return 0
	}
	peak := s.expectedDayKWh(local) * 1000 / ((set - rise) * shapeArea)
	return peak * sunShape((h-rise)/(set-rise))
}

func gauss(x, mu, sigma float64) float64 {
	d := (x - mu) / sigma
	return math.Exp(-d * d / 2)
}

func (s *sim) weather(local time.Time) string {
	if len(s.Weather) == 0 {
		return "sunny"
	}
	return s.Weather[local.YearDay()%len(s.Weather)]
}

// next returns the reading at t; dt is the time since the previous one.
func (s *sim) next(t time.Time, dt time.Duration) reading {
	local := t.In(s.zone)
	h := float64(local.Hour()) + float64(local.Minute())/60 + float64(local.Second())/3600

	factor := 0.0
	switch s.weather(local) {
	case "sunny":
		// Meter noise around the typical day, averaging exactly 1.
		factor = 0.97 + 0.06*s.rng.Float64()
	case "cloudy":
		s.cloud = math.Min(0.85, math.Max(0.15, s.cloud+(s.rng.Float64()-0.5)*0.16))
		factor = s.cloud
	}
	pv := s.solarWatts(local, h) * factor
	var boardOut *boardReading
	if s.Board != nil {
		boardOut = s.boardReading(local, h, factor)
		pv = boardOut.ac
	}

	load := s.loadWatts(local, h)

	batt := 0.0 // + charging, - discharging, W
	if s.BatteryKWh > 0 {
		capWh := s.BatteryKWh * 1000
		hours := dt.Hours()
		if hours <= 0 {
			hours = 1.0 / 60
		}
		if surplus := pv - load; surplus > 0 {
			batt = math.Min(math.Min(surplus, 3000), (100-s.soc)/100*capWh/hours)
		} else {
			batt = -math.Min(math.Min(-surplus, 3000), math.Max(0, s.soc-15)/100*capWh/hours)
		}
		s.soc = math.Min(100, math.Max(0, s.soc+batt*hours/capWh*100))
	}
	grid := load - pv + batt

	r := reading{RecordedAt: t.UTC().Truncate(time.Second)}
	if s.Sensors.PV {
		r.PV = val(pv)
	}
	if s.Sensors.Load {
		r.Load = val(load)
	}
	if s.Sensors.Grid {
		r.Grid = val(grid)
	}
	if s.Sensors.Battery && s.BatteryKWh > 0 {
		r.SOC = val(s.soc)
		r.Volt = val(48 + 6*s.soc/100)
		// A hybrid inverter reports its battery bank's usable capacity.
		r.Capacity = val(s.BatteryKWh)
	}
	if boardOut != nil {
		r.Irradiance = val(boardOut.g)
		r.PanelTemp = val(boardOut.temp)
		r.Strings = boardOut.strings
	}
	return r
}

type boardReading struct {
	g, temp, ac float64
	strings     []stringReading
}

// boardReading derives what the board measures. Sunlight follows the same
// clear-sky day as the PVGIS-scaled output (before panel health), so a
// healthy array's AC output stays close to the PVGIS typical day.
func (s *sim) boardReading(local time.Time, h, weather float64) *boardReading {
	b := s.Board
	healthy := s.solarWatts(local, h) / s.Health // clear-sky AC of healthy panels
	g := 0.0
	if s.KWp > 0 {
		g = healthy / (s.KWp * pvgisLossShare) * weather
	}
	// Panels warm about 28 °C above the air in full sun; the air is
	// cooler at night and in winter.
	month := float64(local.Month())
	air := 22 + 7*math.Cos((month-7)/6*math.Pi) + 5*math.Sin(math.Pi*(h-9)/12)
	temp := air + 28*g/1000
	cell := temp + 3*g/1000

	n := b.Strings
	if n < 1 {
		n = 1
	}
	perString := s.KWp * g * (1 + powerTempCoeff*(cell-25)) * dcSystemShare * s.Health / float64(n)
	vNominal := panelsPerString * panelVmp * (1 + voltTempCoeff*(cell-25))
	out := &boardReading{g: g * gainOr1(b.SensorGain), temp: temp}
	dcTotal := 0.0
	for idx := 1; idx <= n; idx++ {
		v, p := vNominal, perString
		for _, f := range b.Faults {
			if f.Index != idx {
				continue
			}
			if f.BypassedPanels > 0 {
				keep := float64(panelsPerString-f.BypassedPanels) / panelsPerString
				v *= keep
				p *= keep
			}
			if f.Dead {
				p = 0
			}
			if f.CurrentShare > 0 {
				p *= f.CurrentShare
			}
			hour := local.Hour()
			if f.ShadeShare > 0 && hour >= f.FromHour && hour < f.ToHour {
				p *= f.ShadeShare
			}
		}
		if g <= 0 {
			v, p = 0, 0
		}
		i := 0.0
		if v > 0 {
			i = p / v
		}
		dcTotal += v * i
		out.strings = append(out.strings, stringReading{Index: idx, VoltageV: round1(v), CurrentA: round2(i)})
	}
	eff := b.InverterEff
	if eff == 0 {
		eff = 0.965
	}
	out.ac = dcTotal * eff
	return out
}

func gainOr1(g float64) float64 {
	if g == 0 {
		return 1
	}
	return g
}

func round1(v float64) float64 { return math.Round(v*10) / 10 }

// series returns readings every step from just after now-span up to now.
// drop (optional) leaves readings out, e.g. while the device is offline;
// the site keeps running, so the battery state still moves on.
func (s *sim) series(now time.Time, span, step time.Duration, drop func(time.Time) bool) []reading {
	var out []reading
	for t := now.Add(-span).Truncate(step).Add(step); !t.After(now); t = t.Add(step) {
		r := s.next(t, step)
		if drop == nil || !drop(t) {
			out = append(out, r)
		}
	}
	return out
}

// loadWatts is the site's consumption at local time h (hours).
func (s *sim) loadWatts(local time.Time, h float64) float64 {
	noise := 0.95 + 0.1*s.rng.Float64()
	household := 350 + 600*gauss(h, 8, 0.7) + 700*gauss(h, 14, 2.5) + 1400*gauss(h, 20.5, 1.5)
	switch s.Profile {
	case "home-seasonal":
		// Air conditioning through the hot afternoon and evening, by
		// month; an electric water heater on winter mornings.
		ac := [13]float64{0, 0, 0, 0, 0.1, 0.4, 0.8, 1, 1, 0.75, 0.3, 0, 0}[local.Month()]
		heater := [13]float64{0, 1, 1, 0.6, 0.2, 0, 0, 0, 0, 0, 0.2, 0.7, 1}[local.Month()]
		w := household + 1800*ac*(gauss(h, 15.5, 2.8)+0.8*gauss(h, 22, 2.2)) + 900*heater*gauss(h, 7, 1)
		return w * s.LoadScale * noise
	case "pump":
		// A 5.5 kW (7.5 hp) borehole pump that irrigates on watering days,
		// starting at 07:00; summer needs more days and longer runs. The
		// guard house and lights draw a little all the time.
		m := local.Month()
		share := [13]float64{0, 0.4, 0.45, 0.55, 0.65, 0.75, 0.85, 0.9, 0.9, 0.8, 0.65, 0.5, 0.4}[m]
		hours := [13]float64{0, 4, 4.5, 5.5, 6.5, 7.5, 8.5, 9, 9, 8, 6.5, 5, 4}[m]
		w := 180 + 250*gauss(h, 20, 2)
		if dayChance(local, 11) < share && h >= 7 && h < 7+hours {
			w += 5500
		}
		return w * s.LoadScale * noise
	}
	return household * s.LoadScale * noise
}

// dayChance is a number in [0, 1) fixed for the local day, so a whole day
// shares one decision (a watering day, a cloudy day).
func dayChance(local time.Time, salt int) float64 {
	x := uint64(local.Year()*1000+local.YearDay())*2654435761 + uint64(salt)*40503
	x ^= x >> 13
	x *= 0x5bd1e995
	x ^= x >> 15
	return float64(x%10000) / 10000
}
