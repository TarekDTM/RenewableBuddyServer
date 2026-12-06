package data

import (
	"testing"
	"time"

	"github.com/TarekDTM/RenewableBuddyServer/internal/validator"
	"github.com/shopspring/decimal"
)

func d(s string) decimal.Decimal { return decimal.RequireFromString(s) }
func dp(s string) *decimal.Decimal {
	v := d(s)
	return &v
}

var testTiers = []TariffTier{
	{TierNo: 1, FromKWh: d("0"), ToKWh: dp("50"), RatePerKWh: d("0.68")},
	{TierNo: 2, FromKWh: d("50"), ToKWh: dp("100"), RatePerKWh: d("0.78")},
	{TierNo: 3, FromKWh: d("100"), ToKWh: nil, RatePerKWh: d("2.10")},
}

func TestTieredCost(t *testing.T) {
	cases := []struct {
		kwh  string
		want string
	}{
		{"0", "0"},
		{"-5", "0"},
		{"30", "20.4"},       // 30 x 0.68
		{"50", "34"},         // whole first band
		{"75", "53.5"},       // 34 + 25 x 0.78
		{"100", "73"},        // 34 + 39
		{"250", "388"},       // 73 + 150 x 2.10
		{"100.5", "74.05"},   // 73 + 0.5 x 2.10
		{"12.345", "8.3946"}, // fractional kWh
	}
	for _, c := range cases {
		got := TieredCost(testTiers, d(c.kwh))
		if !got.Equal(d(c.want)) {
			t.Errorf("TieredCost(%s) = %s, want %s", c.kwh, got, c.want)
		}
	}
}

func TestFlatCost(t *testing.T) {
	if got := FlatCost(d("1.5"), d("200")); !got.Equal(d("300")) {
		t.Errorf("FlatCost = %s, want 300", got)
	}
	if got := FlatCost(d("1.5"), d("-1")); !got.IsZero() {
		t.Errorf("FlatCost of negative kWh = %s, want 0", got)
	}
}

func TestValidateTariffTiers(t *testing.T) {
	valid := func(tiers []TariffTier) bool {
		v := validator.New()
		ValidateTariffTiers(v, tiers)
		return v.Valid()
	}
	if !valid(testTiers) {
		t.Fatal("contiguous tiers rejected")
	}
	bad := map[string][]TariffTier{
		"empty":           {},
		"not from zero":   {{TierNo: 1, FromKWh: d("10"), RatePerKWh: d("1")}},
		"gap":             {{TierNo: 1, FromKWh: d("0"), ToKWh: dp("50"), RatePerKWh: d("1")}, {TierNo: 2, FromKWh: d("60"), RatePerKWh: d("2")}},
		"open middle":     {{TierNo: 1, FromKWh: d("0"), RatePerKWh: d("1")}, {TierNo: 2, FromKWh: d("50"), RatePerKWh: d("2")}},
		"closed last":     {{TierNo: 1, FromKWh: d("0"), ToKWh: dp("50"), RatePerKWh: d("1")}},
		"wrong numbering": {{TierNo: 2, FromKWh: d("0"), RatePerKWh: d("1")}},
		"negative rate":   {{TierNo: 1, FromKWh: d("0"), RatePerKWh: d("-1")}},
		"to before from":  {{TierNo: 1, FromKWh: d("0"), ToKWh: dp("0"), RatePerKWh: d("1")}, {TierNo: 2, FromKWh: d("0"), RatePerKWh: d("1")}},
	}
	for name, tiers := range bad {
		if valid(tiers) {
			t.Errorf("%s: invalid tiers accepted", name)
		}
	}
}

func TestValidateReadings(t *testing.T) {
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	f := func(x float32) *float32 { return &x }
	ok := func(rs []Reading) bool {
		v := validator.New()
		ValidateReadings(v, rs, now)
		return v.Valid()
	}
	if !ok([]Reading{{RecordedAt: now.Add(-time.Hour), PVPowerWatts: f(1200), GridPowerWatts: f(-300)}}) {
		t.Fatal("valid reading rejected")
	}
	bad := map[string]Reading{
		"no time":        {PVPowerWatts: f(1)},
		"too old":        {RecordedAt: now.Add(-8 * 24 * time.Hour), PVPowerWatts: f(1)},
		"future":         {RecordedAt: now.Add(time.Hour), PVPowerWatts: f(1)},
		"soc over 100":   {RecordedAt: now, BatterySOCPct: f(101)},
		"negative pv":    {RecordedAt: now, PVPowerWatts: f(-1)},
		"no measurement": {RecordedAt: now},
	}
	for name, r := range bad {
		if ok([]Reading{r}) {
			t.Errorf("%s: invalid reading accepted", name)
		}
	}
	if ok(nil) {
		t.Error("empty upload accepted")
	}
	if ok(make([]Reading, MaxReadingsPerUpload+1)) {
		t.Error("oversized upload accepted")
	}
}
