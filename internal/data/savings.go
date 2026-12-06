package data

import "github.com/shopspring/decimal"

// TieredCost prices a month's consumption progressively: each kWh is
// charged at the rate of the band it falls in, so the first band's kWh
// always cost the first band's rate.
func TieredCost(tiers []TariffTier, kwh decimal.Decimal) decimal.Decimal {
	total := decimal.Zero
	if !kwh.IsPositive() {
		return total
	}
	for _, t := range tiers {
		if kwh.LessThanOrEqual(t.FromKWh) {
			continue
		}
		upper := kwh
		if t.ToKWh != nil && t.ToKWh.LessThan(kwh) {
			upper = *t.ToKWh
		}
		total = total.Add(upper.Sub(t.FromKWh).Mul(t.RatePerKWh))
	}
	return total
}

// FlatCost prices consumption at a single rate.
func FlatCost(rate, kwh decimal.Decimal) decimal.Decimal {
	if !kwh.IsPositive() {
		return decimal.Zero
	}
	return kwh.Mul(rate)
}
