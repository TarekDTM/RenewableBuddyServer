package data

import "github.com/shopspring/decimal"

// officialSource is where the seeded rates come from. EgyptERA gives the
// month ("Starting From April 2026") but not the day, so effective_from is
// the 1st. Re-check the page whenever the tariff changes.
const officialSource = "EgyptERA, Electricity Tariff Starting From April 2026: https://egyptera.org/en/TarrifApril2026.aspx (customer service fees from January 2024)"

// OfficialTariffs returns Egypt's official low-voltage tariffs as grouped
// schemes, in EGP (the regulator publishes piasters; 100 pt = 1 EGP).
//
// How the groups read: a household that uses 0-50 kWh in a month pays
// 0.68 for each; 51-100 kWh pays 0.68 for the first 50 and 0.78 after;
// 101-650 kWh loses those two bands and pays 0.95 / 1.55 / 1.95 from 0;
// 651-1000 kWh pays 2.10 on everything; above 1000 kWh pays 2.58 on
// everything. The page shows the 101-650 bands under one heading but lists
// separate service fees for 101-200, 201-350 and 351-650, so those are
// three groups with the same bands and different fees.
//
// Also on the page: a consumption stamp of 3 pt/kWh for "all consumers
// except residential and industrialists", described as for commercial and
// lighting purposes, so it is on the commercial scheme; the page does not
// say whether irrigation pays it, so irrigation is left without. And a
// 9 EGP "zero and closed" fee, listed for residential and commercial only,
// which is what a month with no consumption costs.
func OfficialTariffs() []TariffScheme {
	zeroFee := decimal.RequireFromString("9")
	residentialMid := []TariffTier{
		tier(1, "0", "200", "0.95"),
		tier(2, "200", "350", "1.55"),
		tier(3, "350", "", "1.95"),
	}
	commercialMid := []TariffTier{
		tier(1, "0", "600", "2.64"),
		tier(2, "600", "", "2.74"),
	}
	return []TariffScheme{
		{
			Title:         "Residential (EgyptERA, April 2026)",
			Currency:      "EGP",
			EffectiveFrom: "2026-04-01",
			Source:        officialSource,
			ZeroMonthFee:  &zeroFee,
			Groups: []TariffGroup{
				group(1, "0", "50", "1", tier(1, "0", "", "0.68")),
				group(2, "50", "100", "2", tier(1, "0", "50", "0.68"), tier(2, "50", "", "0.78")),
				group(3, "100", "200", "6", residentialMid...),
				group(4, "200", "350", "11", residentialMid...),
				group(5, "350", "650", "15", residentialMid...),
				group(6, "650", "1000", "25", tier(1, "0", "", "2.10")),
				group(7, "1000", "", "40", tier(1, "0", "", "2.58")),
			},
		},
		{
			Title:         "Commercial (EgyptERA, April 2026)",
			Currency:      "EGP",
			EffectiveFrom: "2026-04-01",
			Source:        officialSource,
			StampPerKWh:   decimal.RequireFromString("0.03"),
			ZeroMonthFee:  &zeroFee,
			Groups: []TariffGroup{
				group(1, "0", "100", "5", tier(1, "0", "", "1.62")),
				group(2, "100", "250", "15", tier(1, "0", "", "2.16")),
				group(3, "250", "600", "20", commercialMid...),
				group(4, "600", "1000", "25", commercialMid...),
				group(5, "1000", "", "40", tier(1, "0", "", "2.79")),
			},
		},
		{
			Title:         "Agricultural irrigation, low voltage (EgyptERA, April 2026)",
			Currency:      "EGP",
			EffectiveFrom: "2026-04-01",
			Source:        officialSource,
			Groups: []TariffGroup{
				group(1, "0", "", "4", tier(1, "0", "", "2.65")),
			},
		},
	}
}

func tier(no int16, from, to, rate string) TariffTier {
	t := TariffTier{TierNo: no, FromKWh: decimal.RequireFromString(from), RatePerKWh: decimal.RequireFromString(rate)}
	if to != "" {
		v := decimal.RequireFromString(to)
		t.ToKWh = &v
	}
	return t
}

func group(no int16, from, to, fee string, tiers ...TariffTier) TariffGroup {
	g := TariffGroup{GroupNo: no, FromKWh: decimal.RequireFromString(from), MonthlyFee: decimal.RequireFromString(fee)}
	g.Tiers = append([]TariffTier(nil), tiers...)
	if to != "" {
		v := decimal.RequireFromString(to)
		g.ToKWh = &v
	}
	return g
}
