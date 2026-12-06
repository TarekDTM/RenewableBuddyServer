package main

import (
	"fmt"
	"time"
)

func init() {
	scenarios = append(scenarios,
		scenario{"grouped-tariff", "Egypt-style grouped tariff: each month is priced by the group its total falls in, plus the monthly fee", groupedTariff},
	)
}

// residentialGroup mirrors one group of the official residential tariff.
// The simulator keeps its own copy of the rates so it checks the API's
// pricing independently.
type residentialGroup struct {
	upTo  float64 // inclusive upper bound of the month's total; 0 = open-ended
	fee   float64
	tiers []tier
}

func officialResidential() []residentialGroup {
	f := func(x float64) *float64 { return &x }
	mid := []tier{{0, f(200), 0.95}, {200, f(350), 1.55}, {350, nil, 1.95}}
	return []residentialGroup{
		{50, 1, []tier{{0, nil, 0.68}}},
		{100, 2, []tier{{0, f(50), 0.68}, {50, nil, 0.78}}},
		{200, 6, mid},
		{350, 11, mid},
		{650, 15, mid},
		{1000, 25, []tier{{0, nil, 2.10}}},
		{0, 40, []tier{{0, nil, 2.58}}},
	}
}

func groupedPrice(groups []residentialGroup) pricer {
	return func(kwh float64) float64 {
		for _, g := range groups {
			if g.upTo == 0 || kwh <= g.upTo {
				return tieredPrice(g.tiers)(kwh) + g.fee
			}
		}
		return 0
	}
}

func groupedTariff(e *env, r *run) error {
	if !e.canWriteTariffs(r) {
		return nil
	}
	groups := officialResidential()
	body := []map[string]any{}
	from := 0.0
	for i, g := range groups {
		ts := []map[string]any{}
		for j, t := range g.tiers {
			m := map[string]any{"tier_no": j + 1, "from_kwh": fmt.Sprint(t.from), "rate_per_kwh": fmt.Sprint(t.rate), "to_kwh": nil}
			if t.to != nil {
				m["to_kwh"] = fmt.Sprint(*t.to)
			}
			ts = append(ts, m)
		}
		gm := map[string]any{"group_no": i + 1, "from_kwh": fmt.Sprint(from), "monthly_fee": fmt.Sprint(g.fee), "tiers": ts, "to_kwh": nil}
		if g.upTo != 0 {
			gm["to_kwh"] = fmt.Sprint(g.upTo)
			from = g.upTo
		}
		body = append(body, gm)
	}

	const title = "Sim: grouped tariff"
	var scheme tariffScheme
	schemes, err := e.c.tariffSchemes()
	if err != nil {
		return err
	}
	for _, s := range schemes {
		if s.Title == title {
			scheme = s
		}
	}
	if scheme.ID == 0 {
		var out struct {
			Data tariffScheme `json:"data"`
		}
		err := e.c.must(201, "POST", "/tariff-schemes", map[string]any{
			"title": title, "currency": "EGP", "effective_from": "2026-04-01", "groups": body}, &out)
		if err != nil {
			return fmt.Errorf("creating the grouped scheme: %w", err)
		}
		scheme = out.Data
	} else if err := e.c.must(200, "PUT", fmt.Sprintf("/tariff-schemes/%d/groups", scheme.ID), map[string]any{"groups": body}, nil); err != nil {
		return fmt.Errorf("replacing the groups: %w", err)
	}

	p, err := e.project(r, projectOptions{schemeID: &scheme.ID})
	if err != nil {
		return err
	}
	_, key, err := e.device(p, "inverter")
	if err != nil {
		return err
	}
	// A large household over two days: its grid imports and its whole load
	// usually fall in different groups, which is what this checks.
	s := batterySite
	s.LoadScale = 5
	rs := newSim(s, e.yield, e.tz, e.seed).series(time.Now(), 48*time.Hour, 2*time.Minute, nil)
	st := store{}
	if !e.uploadAll(r, key, st, "inverter", rs) {
		return fmt.Errorf("upload failed")
	}
	e.settle(r, st)
	rep := e.verifySavings(r, p, st, groupedPrice(groups))
	r.check("report names the tariff as grouped", rep.Tariff["type"] == "grouped", "tariff %v", rep.Tariff)
	for _, m := range rep.Months {
		if m.Load != nil {
			r.info("%s: load %.1f kWh", m.Month, *m.Load)
		}
	}
	return nil
}
