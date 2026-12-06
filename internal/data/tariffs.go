package data

import (
	"context"
	"database/sql"
	"errors"
	"time"
	"unicode/utf8"

	"github.com/TarekDTM/EnergyOptimizer/internal/validator"
	"github.com/lib/pq"
	"github.com/shopspring/decimal"
)

const dateLayout = "2006-01-02"

// Column limits from migration 000006.
var (
	maxKWhBound = decimal.New(1, 8) // NUMERIC(10,2): below 10^8
	maxRate     = decimal.New(1, 6) // NUMERIC(10,4): below 10^6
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
	ID            int64        `json:"id"`
	Title         string       `json:"title"`
	Currency      string       `json:"currency"`
	EffectiveFrom string       `json:"effective_from"` // YYYY-MM-DD
	CreatedAt     time.Time    `json:"created_at"`
	Version       int          `json:"version"`
	Tiers         []TariffTier `json:"tiers"`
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
		case t.FromKWh.IsNegative() || t.FromKWh.GreaterThanOrEqual(maxKWhBound):
			v.AddError("tiers", "from_kwh must be between 0 and 99999999.99")
		case t.ToKWh == nil && i != len(tiers)-1:
			v.AddError("tiers", "only the last tier may have no upper bound (to_kwh null)")
		case t.ToKWh != nil && i == len(tiers)-1:
			v.AddError("tiers", "the last tier must have no upper bound (to_kwh null)")
		case t.ToKWh != nil && (!t.ToKWh.GreaterThan(t.FromKWh) || t.ToKWh.GreaterThanOrEqual(maxKWhBound)):
			v.AddError("tiers", "to_kwh must be greater than from_kwh and below 100000000")
		case t.RatePerKWh.IsNegative() || t.RatePerKWh.GreaterThanOrEqual(maxRate):
			v.AddError("tiers", "rate_per_kwh must be between 0 and 999999.9999")
		}
		if !v.Valid() {
			return
		}
	}
}

// Insert creates the scheme and its tiers (s.Tiers, may be empty) in one
// transaction.
func (m TariffSchemesModel) Insert(s *TariffScheme) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	tx, err := m.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	err = tx.QueryRowContext(ctx, `INSERT INTO tariff_schemes (title, currency, effective_from)
	VALUES ($1, $2, $3)
	RETURNING id, created_at, version`, s.Title, s.Currency, s.EffectiveFrom).
		Scan(&s.ID, &s.CreatedAt, &s.Version)
	if err != nil {
		return err
	}
	if s.Tiers == nil {
		s.Tiers = []TariffTier{}
	}
	if err := insertTiers(ctx, tx, s.ID, s.Tiers); err != nil {
		return err
	}
	return tx.Commit()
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

func (m TariffSchemesModel) Get(id int64) (*TariffScheme, error) {
	if id < 1 {
		return nil, ErrRecordNotFound
	}
	query := `SELECT id, title, currency, effective_from, created_at, version
	FROM tariff_schemes
	WHERE id = $1`

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	var s TariffScheme
	var effective time.Time
	err := m.DB.QueryRowContext(ctx, query, id).Scan(
		&s.ID, &s.Title, &s.Currency, &effective, &s.CreatedAt, &s.Version)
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
	return &s, nil
}

// GetAll returns every scheme, newest first, with its tiers.
func (m TariffSchemesModel) GetAll() ([]*TariffScheme, error) {
	query := `SELECT id, title, currency, effective_from, created_at, version
	FROM tariff_schemes
	ORDER BY effective_from DESC, id DESC`

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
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
		if err := rows.Scan(&s.ID, &s.Title, &s.Currency, &effective, &s.CreatedAt, &s.Version); err != nil {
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
	for _, s := range schemes {
		s.Tiers = tiers[s.ID]
		if s.Tiers == nil {
			s.Tiers = []TariffTier{}
		}
	}
	return schemes, nil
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

func (m TariffSchemesModel) Update(s *TariffScheme) error {
	query := `UPDATE tariff_schemes
	SET title = $1, currency = $2, effective_from = $3, version = version + 1
	WHERE id = $4 AND version = $5
	RETURNING version`

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	err := m.DB.QueryRowContext(ctx, query, s.Title, s.Currency, s.EffectiveFrom, s.ID, s.Version).Scan(&s.Version)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrEditConflict
		}
		return err
	}
	return nil
}

// ReplaceTiers swaps the whole tier set of a scheme in one transaction.
func (m TariffSchemesModel) ReplaceTiers(schemeID int64, tiers []TariffTier) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	tx, err := m.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var id int64
	err = tx.QueryRowContext(ctx, `SELECT id FROM tariff_schemes WHERE id = $1 FOR UPDATE`, schemeID).Scan(&id)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrRecordNotFound
		}
		return err
	}

	if _, err := tx.ExecContext(ctx, `DELETE FROM tariff_tiers WHERE scheme_id = $1`, schemeID); err != nil {
		return err
	}
	if err := insertTiers(ctx, tx, schemeID, tiers); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE tariff_schemes SET version = version + 1 WHERE id = $1`, schemeID); err != nil {
		return err
	}
	return tx.Commit()
}

// Delete removes a scheme. It returns ErrInUse while a project uses it.
func (m TariffSchemesModel) Delete(id int64) error {
	if id < 1 {
		return ErrRecordNotFound
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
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

// Exists reports whether a scheme with this id exists.
func (m TariffSchemesModel) Exists(id int64) (bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	var exists bool
	err := m.DB.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM tariff_schemes WHERE id = $1)`, id).Scan(&exists)
	return exists, err
}
