package data

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
	"unicode/utf8"

	"github.com/TarekDTM/RenewableBuddyServer/internal/validator"
	"github.com/lib/pq"
	"github.com/shopspring/decimal"
)

const dateLayout = "2006-01-02"

// Column limits from migration 000006, both exclusive.
var (
	// MaxAmount bounds NUMERIC(10,2) columns: kWh band limits and money.
	MaxAmount = decimal.New(1, 8)
	// MaxRate bounds NUMERIC(10,4) columns: prices per kWh.
	MaxRate = decimal.New(1, 6)
)

// TariffTier is one consumption band of a tiered tariff. Bands are
// progressive: each kWh is charged at the rate of the band it falls in.
type TariffTier struct {
	TierNo     int16            `json:"tier_no"`
	FromKWh    decimal.Decimal  `json:"from_kwh"`
	ToKWh      *decimal.Decimal `json:"to_kwh"` // nil = no upper bound
	RatePerKWh decimal.Decimal  `json:"rate_per_kwh"`
}

type TariffScheme struct {
	ID            int64     `json:"id"`
	Title         string    `json:"title"`
	Currency      string    `json:"currency"`
	EffectiveFrom string    `json:"effective_from"` // YYYY-MM-DD
	CreatedAt     time.Time `json:"created_at"`
	Version       int       `json:"version"`
	Source        string    `json:"source"` // where the rates come from
	// StampPerKWh is a duty added to every kWh on top of the energy rate.
	StampPerKWh decimal.Decimal `json:"stamp_per_kwh"`
	// ZeroMonthFee, when set, is what a month with no consumption costs,
	// instead of the first group's fee.
	ZeroMonthFee *decimal.Decimal `json:"zero_month_fee"`
	// Tiers are progressive bands for every month. Used when Groups is empty.
	Tiers []TariffTier `json:"tiers"`
	// Groups, when present, price each month by the group its total
	// consumption falls in (see TariffGroup).
	Groups []TariffGroup `json:"groups"`
}

// TariffGroup is one consumption group of a grouped tariff, as Egypt's
// official tariffs use: a month whose total consumption is above FromKWh
// (or zero, for the first group) and at most ToKWh is priced entirely with
// this group's progressive Tiers, which start again at 0 kWh, plus
// MonthlyFee. So a household that uses more loses the cheaper bands.
type TariffGroup struct {
	GroupNo    int16            `json:"group_no"`
	FromKWh    decimal.Decimal  `json:"from_kwh"`
	ToKWh      *decimal.Decimal `json:"to_kwh"` // nil = no upper bound
	MonthlyFee decimal.Decimal  `json:"monthly_fee"`
	Tiers      []TariffTier     `json:"tiers"`
}

// HasRates reports whether the scheme can price consumption.
func (s *TariffScheme) HasRates() bool {
	return len(s.Groups) > 0 || len(s.Tiers) > 0
}

// Cost is what a month's total consumption costs under the scheme:
// the energy charge, the group's monthly fee and the stamp on every kWh.
// A month with no consumption costs ZeroMonthFee when the scheme has one.
func (s *TariffScheme) Cost(kwh decimal.Decimal) decimal.Decimal {
	return s.Quote(kwh).Cost
}

// MonthQuote is a month's bill and how it was worked out.
type MonthQuote struct {
	KWh  decimal.Decimal `json:"kwh"`
	Cost decimal.Decimal `json:"cost"`
	// Group is the consumption group that priced the month (grouped
	// schemes only).
	Group *int16 `json:"group"`
	// ZeroFee is true when the month cost the zero-consumption fee.
	ZeroFee bool `json:"zero_fee"`
}

// Quote prices a month's total consumption: see Cost.
func (s *TariffScheme) Quote(kwh decimal.Decimal) MonthQuote {
	q := MonthQuote{KWh: kwh}
	if !kwh.IsPositive() && s.ZeroMonthFee != nil {
		q.Cost, q.ZeroFee = *s.ZeroMonthFee, true
		return q
	}
	stamp := decimal.Zero
	if kwh.IsPositive() {
		stamp = s.StampPerKWh.Mul(kwh)
	}
	if len(s.Groups) == 0 {
		q.Cost = TieredCost(s.Tiers, kwh).Add(stamp)
		return q
	}
	g := s.groupFor(kwh)
	no := g.GroupNo
	q.Group = &no
	q.Cost = TieredCost(g.Tiers, kwh).Add(g.MonthlyFee).Add(stamp)
	return q
}

// KWhForBill is the month's consumption that costs bill, to 0.01 kWh, or
// false when no consumption up to 10^8 kWh costs that much. Above 0 kWh the
// cost never falls as use rises, so a binary search finds it; the
// zero-consumption fee only prices exactly 0 kWh and is left out. A bill
// below the cheapest month gives 0.
func (s *TariffScheme) KWhForBill(bill decimal.Decimal) (decimal.Decimal, bool) {
	if !bill.IsPositive() || !s.HasRates() {
		return decimal.Zero, bill.IsZero()
	}
	low, high := decimal.Zero, decimal.NewFromInt(1000)
	for s.Cost(high).LessThan(bill) {
		high = high.Mul(decimal.NewFromInt(2))
		if high.GreaterThan(MaxAmount) {
			return decimal.Zero, false
		}
	}
	step := decimal.New(1, -3)
	two := decimal.NewFromInt(2)
	for high.Sub(low).GreaterThan(step) {
		mid := low.Add(high).Div(two)
		if s.Cost(mid).LessThan(bill) {
			low = mid
		} else {
			high = mid
		}
	}
	return high.Round(2), true
}

func (s *TariffScheme) groupFor(kwh decimal.Decimal) *TariffGroup {
	for i := range s.Groups {
		g := &s.Groups[i]
		if g.ToKWh == nil || kwh.LessThanOrEqual(*g.ToKWh) {
			return g
		}
	}
	return &s.Groups[len(s.Groups)-1]
}

type TariffSchemesModel struct {
	DB *sql.DB
}

func ValidateTariffScheme(v *validator.Validator, s *TariffScheme) {
	v.Check(s.Title != "", "title", "must be provided")
	v.Check(utf8.RuneCountInString(s.Title) <= 100, "title", "must not be more than 100 characters long")
	v.Check(s.Currency != "", "currency", "must be provided")
	v.Check(utf8.RuneCountInString(s.Currency) <= 10, "currency", "must not be more than 10 characters long")
	_, err := time.Parse(dateLayout, s.EffectiveFrom)
	v.Check(err == nil, "effective_from", "must be a date in YYYY-MM-DD format")
	v.Check(utf8.RuneCountInString(s.Source) <= 500, "source", "must not be more than 500 characters long")
	v.Check(!s.StampPerKWh.IsNegative() && s.StampPerKWh.LessThan(MaxRate), "stamp_per_kwh", "must be between 0 and 999999.9999")
	if s.ZeroMonthFee != nil {
		v.Check(!s.ZeroMonthFee.IsNegative() && s.ZeroMonthFee.LessThan(MaxAmount), "zero_month_fee", "must be between 0 and 99999999.99")
	}
}

// ValidateTariffGroups checks that the groups cover every monthly total
// once: the first starts at 0 kWh, each starts where the previous one ends,
// only the last is open-ended, and each has a valid set of bands.
func ValidateTariffGroups(v *validator.Validator, groups []TariffGroup) {
	if len(groups) == 0 {
		v.AddError("groups", "must contain at least one group")
		return
	}
	if len(groups) > 20 {
		v.AddError("groups", "must not contain more than 20 groups")
		return
	}
	for i, g := range groups {
		switch {
		case int(g.GroupNo) != i+1:
			v.AddError("groups", "group_no must run 1, 2, 3... in order")
		case i == 0 && !g.FromKWh.IsZero():
			v.AddError("groups", "the first group must start at 0 kWh")
		case i > 0 && (groups[i-1].ToKWh == nil || !g.FromKWh.Equal(*groups[i-1].ToKWh)):
			v.AddError("groups", "each group must start where the previous one ends")
		case g.ToKWh == nil && i != len(groups)-1:
			v.AddError("groups", "only the last group may have no upper bound (to_kwh null)")
		case g.ToKWh != nil && i == len(groups)-1:
			v.AddError("groups", "the last group must have no upper bound (to_kwh null)")
		case g.ToKWh != nil && (!g.ToKWh.GreaterThan(g.FromKWh) || g.ToKWh.GreaterThanOrEqual(MaxAmount)):
			v.AddError("groups", "to_kwh must be greater than from_kwh and below 100000000")
		case g.MonthlyFee.IsNegative() || g.MonthlyFee.GreaterThanOrEqual(MaxAmount):
			v.AddError("groups", "monthly_fee must be between 0 and 99999999.99")
		}
		if !v.Valid() {
			return
		}
		tv := validator.New()
		ValidateTariffTiers(tv, g.Tiers)
		for _, msg := range tv.Errors {
			v.AddError("groups", fmt.Sprintf("group %d: %s", g.GroupNo, msg))
			return
		}
	}
}

// ValidateTariffTiers checks that the tiers form one contiguous, ordered
// set of bands starting at 0 kWh, with only the last band left open.
func ValidateTariffTiers(v *validator.Validator, tiers []TariffTier) {
	if len(tiers) == 0 {
		v.AddError("tiers", "must contain at least one tier")
		return
	}
	if len(tiers) > 20 {
		v.AddError("tiers", "must not contain more than 20 tiers")
		return
	}
	for i, t := range tiers {
		switch {
		case int(t.TierNo) != i+1:
			v.AddError("tiers", "tier_no must run 1, 2, 3... in order")
		case i == 0 && !t.FromKWh.IsZero():
			v.AddError("tiers", "the first tier must start at 0 kWh")
		case i > 0 && (tiers[i-1].ToKWh == nil || !t.FromKWh.Equal(*tiers[i-1].ToKWh)):
			v.AddError("tiers", "each tier must start where the previous one ends")
		case t.FromKWh.IsNegative() || t.FromKWh.GreaterThanOrEqual(MaxAmount):
			v.AddError("tiers", "from_kwh must be between 0 and 99999999.99")
		case t.ToKWh == nil && i != len(tiers)-1:
			v.AddError("tiers", "only the last tier may have no upper bound (to_kwh null)")
		case t.ToKWh != nil && i == len(tiers)-1:
			v.AddError("tiers", "the last tier must have no upper bound (to_kwh null)")
		case t.ToKWh != nil && (!t.ToKWh.GreaterThan(t.FromKWh) || t.ToKWh.GreaterThanOrEqual(MaxAmount)):
			v.AddError("tiers", "to_kwh must be greater than from_kwh and below 100000000")
		case t.RatePerKWh.IsNegative() || t.RatePerKWh.GreaterThanOrEqual(MaxRate):
			v.AddError("tiers", "rate_per_kwh must be between 0 and 999999.9999")
		}
		if !v.Valid() {
			return
		}
	}
}

// Insert creates the scheme and its tiers (s.Tiers, may be empty) in one
// transaction.
func (m TariffSchemesModel) Insert(ctx context.Context, s *TariffScheme) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	tx, err := m.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	err = tx.QueryRowContext(ctx, `INSERT INTO tariff_schemes (title, currency, effective_from, source, stamp_per_kwh, zero_month_fee)
	VALUES ($1, $2, $3, $4, $5, $6)
	RETURNING id, created_at, version`, s.Title, s.Currency, s.EffectiveFrom, s.Source, s.StampPerKWh, s.ZeroMonthFee).
		Scan(&s.ID, &s.CreatedAt, &s.Version)
	if err != nil {
		return err
	}
	if s.Tiers == nil {
		s.Tiers = []TariffTier{}
	}
	if s.Groups == nil {
		s.Groups = []TariffGroup{}
	}
	if err := insertTiers(ctx, tx, s.ID, s.Tiers); err != nil {
		return err
	}
	if err := insertGroups(ctx, tx, s.ID, s.Groups); err != nil {
		return err
	}
	return tx.Commit()
}

func insertGroups(ctx context.Context, tx *sql.Tx, schemeID int64, groups []TariffGroup) error {
	for _, g := range groups {
		_, err := tx.ExecContext(ctx,
			`INSERT INTO tariff_groups (scheme_id, group_no, from_kwh, to_kwh, monthly_fee)
			VALUES ($1, $2, $3, $4, $5)`,
			schemeID, g.GroupNo, g.FromKWh, g.ToKWh, g.MonthlyFee)
		if err != nil {
			return err
		}
		for _, t := range g.Tiers {
			_, err := tx.ExecContext(ctx,
				`INSERT INTO tariff_group_tiers (scheme_id, group_no, tier_no, from_kwh, to_kwh, rate_per_kwh)
				VALUES ($1, $2, $3, $4, $5, $6)`,
				schemeID, g.GroupNo, t.TierNo, t.FromKWh, t.ToKWh, t.RatePerKWh)
			if err != nil {
				return err
			}
		}
	}
	return nil
}

func insertTiers(ctx context.Context, tx *sql.Tx, schemeID int64, tiers []TariffTier) error {
	for _, t := range tiers {
		_, err := tx.ExecContext(ctx,
			`INSERT INTO tariff_tiers (scheme_id, tier_no, from_kwh, to_kwh, rate_per_kwh)
			VALUES ($1, $2, $3, $4, $5)`,
			schemeID, t.TierNo, t.FromKWh, t.ToKWh, t.RatePerKWh)
		if err != nil {
			return err
		}
	}
	return nil
}

func (m TariffSchemesModel) Get(ctx context.Context, id int64) (*TariffScheme, error) {
	if id < 1 {
		return nil, ErrRecordNotFound
	}
	query := `SELECT id, title, currency, effective_from, created_at, version, source, stamp_per_kwh, zero_month_fee
	FROM tariff_schemes
	WHERE id = $1`

	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	var s TariffScheme
	var effective time.Time
	err := m.DB.QueryRowContext(ctx, query, id).Scan(
		&s.ID, &s.Title, &s.Currency, &effective, &s.CreatedAt, &s.Version, &s.Source, &s.StampPerKWh, &s.ZeroMonthFee)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrRecordNotFound
		}
		return nil, err
	}
	s.EffectiveFrom = effective.Format(dateLayout)

	tiers, err := m.tiersFor(ctx, []int64{s.ID})
	if err != nil {
		return nil, err
	}
	s.Tiers = tiers[s.ID]
	if s.Tiers == nil {
		s.Tiers = []TariffTier{}
	}
	groups, err := m.groupsFor(ctx, []int64{s.ID})
	if err != nil {
		return nil, err
	}
	s.Groups = groups[s.ID]
	if s.Groups == nil {
		s.Groups = []TariffGroup{}
	}
	return &s, nil
}

// GetAll returns every scheme, newest first, with its tiers.
func (m TariffSchemesModel) GetAll(ctx context.Context) ([]*TariffScheme, error) {
	query := `SELECT id, title, currency, effective_from, created_at, version, source, stamp_per_kwh, zero_month_fee
	FROM tariff_schemes
	ORDER BY effective_from DESC, id DESC`

	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	rows, err := m.DB.QueryContext(ctx, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	schemes := []*TariffScheme{}
	ids := []int64{}
	for rows.Next() {
		var s TariffScheme
		var effective time.Time
		if err := rows.Scan(&s.ID, &s.Title, &s.Currency, &effective, &s.CreatedAt, &s.Version, &s.Source, &s.StampPerKWh, &s.ZeroMonthFee); err != nil {
			return nil, err
		}
		s.EffectiveFrom = effective.Format(dateLayout)
		schemes = append(schemes, &s)
		ids = append(ids, s.ID)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	tiers, err := m.tiersFor(ctx, ids)
	if err != nil {
		return nil, err
	}
	groups, err := m.groupsFor(ctx, ids)
	if err != nil {
		return nil, err
	}
	for _, s := range schemes {
		s.Tiers = tiers[s.ID]
		if s.Tiers == nil {
			s.Tiers = []TariffTier{}
		}
		s.Groups = groups[s.ID]
		if s.Groups == nil {
			s.Groups = []TariffGroup{}
		}
	}
	return schemes, nil
}

func (m TariffSchemesModel) groupsFor(ctx context.Context, schemeIDs []int64) (map[int64][]TariffGroup, error) {
	result := map[int64][]TariffGroup{}
	if len(schemeIDs) == 0 {
		return result, nil
	}
	rows, err := m.DB.QueryContext(ctx, `SELECT scheme_id, group_no, from_kwh, to_kwh, monthly_fee
	FROM tariff_groups
	WHERE scheme_id = ANY($1)
	ORDER BY scheme_id, group_no`, pq.Array(schemeIDs))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var schemeID int64
		g := TariffGroup{Tiers: []TariffTier{}}
		if err := rows.Scan(&schemeID, &g.GroupNo, &g.FromKWh, &g.ToKWh, &g.MonthlyFee); err != nil {
			return nil, err
		}
		result[schemeID] = append(result[schemeID], g)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	trows, err := m.DB.QueryContext(ctx, `SELECT scheme_id, group_no, tier_no, from_kwh, to_kwh, rate_per_kwh
	FROM tariff_group_tiers
	WHERE scheme_id = ANY($1)
	ORDER BY scheme_id, group_no, tier_no`, pq.Array(schemeIDs))
	if err != nil {
		return nil, err
	}
	defer trows.Close()
	for trows.Next() {
		var schemeID int64
		var groupNo int16
		var t TariffTier
		if err := trows.Scan(&schemeID, &groupNo, &t.TierNo, &t.FromKWh, &t.ToKWh, &t.RatePerKWh); err != nil {
			return nil, err
		}
		gs := result[schemeID]
		for i := range gs {
			if gs[i].GroupNo == groupNo {
				gs[i].Tiers = append(gs[i].Tiers, t)
			}
		}
	}
	return result, trows.Err()
}

func (m TariffSchemesModel) tiersFor(ctx context.Context, schemeIDs []int64) (map[int64][]TariffTier, error) {
	result := map[int64][]TariffTier{}
	if len(schemeIDs) == 0 {
		return result, nil
	}
	query := `SELECT scheme_id, tier_no, from_kwh, to_kwh, rate_per_kwh
	FROM tariff_tiers
	WHERE scheme_id = ANY($1)
	ORDER BY scheme_id, tier_no`

	rows, err := m.DB.QueryContext(ctx, query, pq.Array(schemeIDs))
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	for rows.Next() {
		var schemeID int64
		var t TariffTier
		if err := rows.Scan(&schemeID, &t.TierNo, &t.FromKWh, &t.ToKWh, &t.RatePerKWh); err != nil {
			return nil, err
		}
		result[schemeID] = append(result[schemeID], t)
	}
	return result, rows.Err()
}

// Update saves the scheme's details (not its rates) if its version still
// matches; otherwise it returns ErrEditConflict.
func (m TariffSchemesModel) Update(ctx context.Context, s *TariffScheme) error {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	return updateScheme(ctx, m.DB, s)
}

// execQuerier is what *sql.DB and *sql.Tx have in common.
type execQuerier interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func updateScheme(ctx context.Context, db execQuerier, s *TariffScheme) error {
	query := `UPDATE tariff_schemes
	SET title = $1, currency = $2, effective_from = $3, source = $4, stamp_per_kwh = $5, zero_month_fee = $6, version = version + 1
	WHERE id = $7 AND version = $8
	RETURNING version`
	err := db.QueryRowContext(ctx, query, s.Title, s.Currency, s.EffectiveFrom, s.Source, s.StampPerKWh, s.ZeroMonthFee, s.ID, s.Version).
		Scan(&s.Version)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrEditConflict
	}
	return err
}

// ReplaceTiers swaps the whole tier set of a scheme in one transaction.
func (m TariffSchemesModel) ReplaceTiers(ctx context.Context, schemeID int64, tiers []TariffTier) error {
	return m.ReplaceRates(ctx, schemeID, &tiers, nil)
}

// ReplaceGroups swaps the whole group set of a scheme in one transaction.
// An empty set turns the scheme back into a plain progressive one.
func (m TariffSchemesModel) ReplaceGroups(ctx context.Context, schemeID int64, groups []TariffGroup) error {
	return m.ReplaceRates(ctx, schemeID, nil, &groups)
}

// ReplaceRates swaps a scheme's tiers, groups or both in one transaction;
// a nil argument leaves that set as it is. It returns ErrRecordNotFound
// when the scheme doesn't exist.
func (m TariffSchemesModel) ReplaceRates(ctx context.Context, schemeID int64, tiers *[]TariffTier, groups *[]TariffGroup) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	tx, err := m.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	// Bumping the version first also locks the row and tells us it exists.
	var version int
	err = tx.QueryRowContext(ctx, `UPDATE tariff_schemes SET version = version + 1 WHERE id = $1 RETURNING version`, schemeID).
		Scan(&version)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrRecordNotFound
		}
		return err
	}
	if err := replaceRatesTx(ctx, tx, schemeID, tiers, groups); err != nil {
		return err
	}
	return tx.Commit()
}

// UpdateWithRates saves the scheme's details (if its version matches, like
// Update) together with its whole tier and group sets, in one transaction.
func (m TariffSchemesModel) UpdateWithRates(ctx context.Context, s *TariffScheme) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	tx, err := m.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if err := updateScheme(ctx, tx, s); err != nil {
		return err
	}
	if err := replaceRatesTx(ctx, tx, s.ID, &s.Tiers, &s.Groups); err != nil {
		return err
	}
	return tx.Commit()
}

func replaceRatesTx(ctx context.Context, tx *sql.Tx, schemeID int64, tiers *[]TariffTier, groups *[]TariffGroup) error {
	if tiers != nil {
		if _, err := tx.ExecContext(ctx, `DELETE FROM tariff_tiers WHERE scheme_id = $1`, schemeID); err != nil {
			return err
		}
		if err := insertTiers(ctx, tx, schemeID, *tiers); err != nil {
			return err
		}
	}
	if groups != nil {
		// tariff_group_tiers rows go with their group (ON DELETE CASCADE).
		if _, err := tx.ExecContext(ctx, `DELETE FROM tariff_groups WHERE scheme_id = $1`, schemeID); err != nil {
			return err
		}
		if err := insertGroups(ctx, tx, schemeID, *groups); err != nil {
			return err
		}
	}
	return nil
}

// GetByTitle returns the scheme with this exact title.
func (m TariffSchemesModel) GetByTitle(ctx context.Context, title string) (*TariffScheme, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	var id int64
	err := m.DB.QueryRowContext(ctx, `SELECT id FROM tariff_schemes WHERE title = $1 ORDER BY id LIMIT 1`, title).Scan(&id)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrRecordNotFound
		}
		return nil, err
	}
	return m.Get(ctx, id)
}

// Delete removes a scheme. It returns ErrInUse while a project uses it.
func (m TariffSchemesModel) Delete(ctx context.Context, id int64) error {
	if id < 1 {
		return ErrRecordNotFound
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	result, err := m.DB.ExecContext(ctx, `DELETE FROM tariff_schemes WHERE id = $1`, id)
	if err != nil {
		if pgErrorCode(err) == pgForeignKeyViolation {
			return ErrInUse
		}
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrRecordNotFound
	}
	return nil
}
