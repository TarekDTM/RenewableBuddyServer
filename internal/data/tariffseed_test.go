package data

import (
	"testing"

	"github.com/TarekDTM/RenewableBuddyServer/internal/validator"
)

func TestOfficialTariffsAreValid(t *testing.T) {
	for _, s := range OfficialTariffs() {
		v := validator.New()
		ValidateTariffScheme(v, &s)
		ValidateTariffGroups(v, s.Groups)
		if !v.Valid() {
			t.Errorf("%s: %v", s.Title, v.Errors)
		}
	}
}

// Monthly bills worked out by hand from the EgyptERA April 2026 table.
func TestResidentialGroupedCost(t *testing.T) {
	res := OfficialTariffs()[0]
	cases := []struct{ kwh, want string }{
		{"0", "9"},             // zero and closed fee
		{"40", "28.2"},         // 40 x 0.68 + 1
		{"50", "35"},           // 50 x 0.68 + 1
		{"80", "59.4"},         // 34 + 30 x 0.78 + 2
		{"100", "75"},          // 34 + 39 + 2
		{"150", "148.5"},       // 150 x 0.95 + 6 (cheap bands lost)
		{"300", "356"},         // 200 x 0.95 + 100 x 1.55 + 11
		{"500", "730"},         // 190 + 150 x 1.55 + 150 x 1.95 + 15
		{"700", "1495"},        // 700 x 2.10 + 25
		{"1200", "3136"},       // 1200 x 2.58 + 40
		{"100.01", "101.0095"}, // just over 100 kWh: group 3
	}
	for _, c := range cases {
		got := res.Cost(d(c.kwh))
		if !got.Equal(d(c.want)) {
			t.Errorf("Cost(%s kWh) = %s, want %s", c.kwh, got, c.want)
		}
	}
}

func TestCommercialGroupedCost(t *testing.T) {
	com := OfficialTariffs()[1]
	cases := []struct{ kwh, want string }{
		{"0", "9"},       // zero and closed fee
		{"100", "170"},   // 100 x 1.62 + 5 + 100 x 0.03 stamp
		{"200", "453"},   // 200 x 2.16 + 15 + 6
		{"800", "2181"},  // 600 x 2.64 + 200 x 2.74 + 25 + 24 = 1584 + 548 + 25 + 24
		{"2000", "5680"}, // 2000 x 2.79 + 40 + 60
	}
	for _, c := range cases {
		if got := com.Cost(d(c.kwh)); !got.Equal(d(c.want)) {
			t.Errorf("Cost(%s kWh) = %s, want %s", c.kwh, got, c.want)
		}
	}
}

func TestIrrigationHasNoZeroFeeOrStamp(t *testing.T) {
	irr := OfficialTariffs()[2]
	if got := irr.Cost(d("0")); !got.Equal(d("4")) {
		t.Errorf("Cost(0) = %s, want 4 (the monthly fee)", got)
	}
	if got := irr.Cost(d("100")); !got.Equal(d("269")) {
		t.Errorf("Cost(100) = %s, want 269", got)
	}
}

func TestStampAndZeroFeeOnProgressiveScheme(t *testing.T) {
	fee := d("5")
	s := TariffScheme{Tiers: testTiers, StampPerKWh: d("0.1"), ZeroMonthFee: &fee}
	if got := s.Cost(d("0")); !got.Equal(d("5")) {
		t.Errorf("Cost(0) = %s, want 5", got)
	}
	if got := s.Cost(d("250")); !got.Equal(d("413")) {
		t.Errorf("Cost(250) = %s, want 413", got)
	}
}

func TestSchemeWithoutGroupsIsProgressive(t *testing.T) {
	s := TariffScheme{Tiers: testTiers}
	if got := s.Cost(d("250")); !got.Equal(d("388")) {
		t.Errorf("Cost = %s, want 388", got)
	}
}

func TestValidateTariffGroups(t *testing.T) {
	good := OfficialTariffs()[0].Groups
	bad := map[string][]TariffGroup{
		"empty":        {},
		"gap":          {good[0], good[2]},
		"open middle":  {group(1, "0", "", "1", tier(1, "0", "", "1")), group(2, "50", "", "1", tier(1, "0", "", "1"))},
		"closed last":  {group(1, "0", "50", "1", tier(1, "0", "", "1"))},
		"bad tiers":    {group(1, "0", "", "1", tier(1, "5", "", "1"))},
		"negative fee": {group(1, "0", "", "-1", tier(1, "0", "", "1"))},
		"numbering":    {group(2, "0", "", "1", tier(1, "0", "", "1"))},
	}
	for name, groups := range bad {
		v := validator.New()
		ValidateTariffGroups(v, groups)
		if v.Valid() {
			t.Errorf("%s: expected an error", name)
		}
	}
}

func TestKWhForBillRoundTrips(t *testing.T) {
	for _, s := range OfficialTariffs() {
		for _, kwh := range []string{"40", "100", "300", "777", "1500"} {
			bill := s.Cost(d(kwh))
			got, ok := s.KWhForBill(bill)
			if !ok || got.Sub(d(kwh)).Abs().GreaterThan(d("0.02")) {
				t.Errorf("%s: KWhForBill(%s) = %s, %v; want about %s", s.Title, bill, got, ok, kwh)
			}
		}
	}
	res := OfficialTariffs()[0]
	if got, ok := res.KWhForBill(d("0")); !ok || !got.IsZero() {
		t.Errorf("KWhForBill(0) = %s, %v", got, ok)
	}
	if got, _ := res.KWhForBill(d("0.5")); !got.LessThan(d("1")) {
		t.Errorf("a bill below the first group's fee should give about 0 kWh, got %s", got)
	}
}

func TestQuoteReportsGroupAndZeroFee(t *testing.T) {
	res := OfficialTariffs()[0]
	if q := res.Quote(d("300")); q.Group == nil || *q.Group != 4 || q.ZeroFee {
		t.Errorf("Quote(300) = %+v", q)
	}
	if q := res.Quote(d("0")); !q.ZeroFee || !q.Cost.Equal(d("9")) {
		t.Errorf("Quote(0) = %+v", q)
	}
}
