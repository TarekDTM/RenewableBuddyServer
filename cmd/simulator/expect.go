package main

import (
	"fmt"
	"math"
	"sort"
	"time"
)

// store mirrors what the API should hold: per device, each accepted
// reading by timestamp. The first write for a timestamp wins, like the
// server's ON CONFLICT DO NOTHING.
type store map[string]map[time.Time]reading

// add records readings the server accepted and returns how many were new.
func (st store) add(device string, rs []reading) int64 {
	m := st[device]
	if m == nil {
		m = map[time.Time]reading{}
		st[device] = m
	}
	var n int64
	for _, r := range rs {
		if _, ok := m[r.RecordedAt]; !ok {
			m[r.RecordedAt] = r
			n++
		}
	}
	return n
}

func (st store) count() int {
	n := 0
	for _, m := range st {
		n += len(m)
	}
	return n
}

func (st store) earliest() time.Time {
	var first time.Time
	for _, m := range st {
		for t := range m {
			if first.IsZero() || t.Before(first) {
				first = t
			}
		}
	}
	return first
}

// newest returns a device's most recent reading.
func (st store) newest(device string) (reading, bool) {
	var best reading
	found := false
	for t, r := range st[device] {
		if !found || t.After(best.RecordedAt) {
			best, found = r, true
		}
	}
	return best, found
}

type mean struct {
	sum float64
	n   int
}

func (m *mean) add(v *float64) {
	if v != nil {
		m.sum += *v
		m.n++
	}
}

func (m mean) value() *float64 {
	if m.n == 0 {
		return nil
	}
	v := m.sum / float64(m.n)
	return &v
}

// addTo adds v to *dst, treating nil as "no data" the way SQL sum() does.
func addTo(dst **float64, v *float64) {
	if v == nil {
		return
	}
	if *dst == nil {
		*dst = new(float64)
	}
	**dst += *v
}

// bucket is the expected chart point: power summed across devices,
// battery charge averaged across them.
type bucket struct {
	pv, load, grid, soc *float64
	samples             int64
}

// buckets reproduces the continuous aggregates and the API's series query:
// per device and bucket the mean of each field, then combined across the
// project's devices. Only buckets starting at or after from are returned.
func (st store) buckets(size time.Duration, from time.Time) map[time.Time]bucket {
	type key struct {
		device string
		at     time.Time
	}
	type fields struct {
		pv, load, grid, soc mean
		n                   int64
	}
	per := map[key]*fields{}
	for device, m := range st {
		for t, r := range m {
			k := key{device, t.Truncate(size)}
			if k.at.Before(from) {
				continue
			}
			f := per[k]
			if f == nil {
				f = &fields{}
				per[k] = f
			}
			f.pv.add(r.PV)
			f.load.add(r.Load)
			f.grid.add(r.Grid)
			f.soc.add(r.SOC)
			f.n++
		}
	}
	out := map[time.Time]bucket{}
	soc := map[time.Time]*mean{}
	for k, f := range per {
		b := out[k.at]
		addTo(&b.pv, f.pv.value())
		addTo(&b.load, f.load.value())
		addTo(&b.grid, f.grid.value())
		b.samples += f.n
		out[k.at] = b
		if soc[k.at] == nil {
			soc[k.at] = &mean{}
		}
		soc[k.at].add(f.soc.value())
	}
	for at, m := range soc {
		b := out[at]
		b.soc = m.value()
		out[at] = b
	}
	return out
}

// monthEnergy is the expected savings input for one calendar month.
type monthEnergy struct {
	hours              int64
	pv, load, imp, exp *float64
}

// months reproduces MonthlyEnergy: hourly project totals, grid split into
// import and export per hour, summed per calendar month in loc, in kWh.
func (st store) months(loc *time.Location) map[string]monthEnergy {
	out := map[string]monthEnergy{}
	for at, b := range st.buckets(time.Hour, time.Time{}) {
		key := at.In(loc).Format("2006-01")
		m := out[key]
		m.hours++
		addTo(&m.pv, b.pv)
		addTo(&m.load, b.load)
		if b.grid != nil {
			imp, exp := math.Max(*b.grid, 0), math.Max(-*b.grid, 0)
			addTo(&m.imp, &imp)
			addTo(&m.exp, &exp)
		}
		out[key] = m
	}
	for key, m := range out {
		for _, p := range []*float64{m.pv, m.load, m.imp, m.exp} {
			if p != nil {
				*p /= 1000
			}
		}
		out[key] = m
	}
	return out
}

// pricer turns a month's kWh into money.
type pricer func(kwh float64) float64

func flatPrice(rate float64) pricer {
	return func(kwh float64) float64 {
		if kwh <= 0 {
			return 0
		}
		return kwh * rate
	}
}

type tier struct {
	from float64
	to   *float64 // nil = open-ended
	rate float64
}

// tieredPrice charges each kWh at the rate of the band it falls in.
func tieredPrice(tiers []tier) pricer {
	return func(kwh float64) float64 {
		total := 0.0
		for _, t := range tiers {
			if kwh <= t.from {
				continue
			}
			upper := kwh
			if t.to != nil && *t.to < kwh {
				upper = *t.to
			}
			total += (upper - t.from) * t.rate
		}
		return total
	}
}

func round2(x float64) float64 { return math.Round(x*100) / 100 }

// ---------------------------------------------------------------- comparing

func near(got, want, tol float64) bool {
	return math.Abs(got-want) <= tol+1e-6*math.Abs(want)
}

func fmtPtr(p *float64) string {
	if p == nil {
		return "null"
	}
	return fmt.Sprintf("%.3f", *p)
}

// diffPtr compares an API value with the expected one; nil must match nil.
func diffPtr(field string, got, want *float64, tol float64) string {
	switch {
	case got == nil && want == nil:
		return ""
	case got == nil || want == nil || !near(*got, *want, tol):
		return fmt.Sprintf("%s: got %s, want %s", field, fmtPtr(got), fmtPtr(want))
	}
	return ""
}

func firstDiff(diffs ...string) string {
	for _, d := range diffs {
		if d != "" {
			return d
		}
	}
	return ""
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
