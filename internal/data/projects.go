package data

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"time"
	"unicode/utf8"

	"github.com/TarekDTM/RenewableBuddyServer/internal/validator"
	"github.com/shopspring/decimal"
)

var SiteTypes = []string{"residential", "farm"}

// Column limits from migration 000006.
var (
	maxMonthlyBill  = decimal.New(1, 10) // NUMERIC(12,2): below 10^10
	maxDailyLoadKWh = decimal.New(1, 7)  // NUMERIC(10,3): below 10^7
	maxSystemKWp    = decimal.New(1, 5)  // NUMERIC(8,3): below 10^5
)

// ErrUnknownTariffScheme is returned when a project points at a tariff
// scheme that does not exist.
var ErrUnknownTariffScheme = errors.New("unknown tariff scheme")

type Project struct {
	ID                  int64            `json:"id"`
	UserID              int64            `json:"user_id"`
	Title               string           `json:"title"`
	SiteType            string           `json:"site_type"`
	MonthlyBill         decimal.Decimal  `json:"monthly_bill"`
	TariffSchemeID      *int64           `json:"tariff_scheme_id"`
	FlatElectricityRate *decimal.Decimal `json:"flat_electricity_rate"`
	Latitude            *float64         `json:"latitude"`
	Longitude           *float64         `json:"longitude"`
	DailyLoadKWh        *decimal.Decimal `json:"daily_load_kwh"`
	SystemKWp           *decimal.Decimal `json:"system_kwp"` // installed solar, if any
	CreatedAt           time.Time        `json:"created_at"`
	UpdatedAt           time.Time        `json:"updated_at"`
	Version             int              `json:"version"`
}

type ProjectsModel struct {
	DB *sql.DB
}

func ValidateProject(v *validator.Validator, p *Project) {
	v.Check(p.Title != "", "title", "must be provided")
	v.Check(utf8.RuneCountInString(p.Title) <= 255, "title", "must not be more than 255 characters long")
	v.Check(validator.In(p.SiteType, SiteTypes...), "site_type", "must be one of: residential, farm")

	v.Check(!p.MonthlyBill.IsNegative(), "monthly_bill", "must not be negative")
	v.Check(p.MonthlyBill.LessThan(maxMonthlyBill), "monthly_bill", "must be below 10000000000")

	v.Check(p.TariffSchemeID != nil || p.FlatElectricityRate != nil,
		"tariff_scheme_id", "either a tariff scheme or a flat electricity rate must be provided")
	if p.TariffSchemeID != nil {
		v.Check(*p.TariffSchemeID > 0, "tariff_scheme_id", "must be a positive integer")
	}
	if p.FlatElectricityRate != nil {
		v.Check(p.FlatElectricityRate.GreaterThan(decimal.Zero), "flat_electricity_rate", "must be greater than zero")
		v.Check(p.FlatElectricityRate.LessThan(MaxRate), "flat_electricity_rate", "must be below 1000000")
	}

	v.Check((p.Latitude == nil) == (p.Longitude == nil), "location", "latitude and longitude must be given together")
	if p.Latitude != nil {
		v.Check(!math.IsNaN(*p.Latitude) && *p.Latitude >= -90 && *p.Latitude <= 90, "latitude", "must be between -90 and 90")
	}
	if p.Longitude != nil {
		v.Check(!math.IsNaN(*p.Longitude) && *p.Longitude >= -180 && *p.Longitude <= 180, "longitude", "must be between -180 and 180")
	}

	if p.DailyLoadKWh != nil {
		v.Check(!p.DailyLoadKWh.IsNegative(), "daily_load_kwh", "must not be negative")
		v.Check(p.DailyLoadKWh.LessThan(maxDailyLoadKWh), "daily_load_kwh", "must be below 10000000")
	}

	if p.SystemKWp != nil {
		v.Check(p.SystemKWp.IsPositive(), "system_kwp", "must be greater than zero")
		v.Check(p.SystemKWp.LessThan(maxSystemKWp), "system_kwp", "must be below 100000")
	}
}

const projectColumns = `id, user_id, title, site_type, monthly_bill, tariff_scheme_id,
	flat_electricity_rate, latitude, longitude, daily_load_kwh, system_kwp, created_at, updated_at, version`

func scanProject(row interface{ Scan(...any) error }, p *Project, extra ...any) error {
	dest := append(extra, &p.ID, &p.UserID, &p.Title, &p.SiteType, &p.MonthlyBill, &p.TariffSchemeID,
		&p.FlatElectricityRate, &p.Latitude, &p.Longitude, &p.DailyLoadKWh, &p.SystemKWp, &p.CreatedAt, &p.UpdatedAt, &p.Version)
	return row.Scan(dest...)
}

func mapProjectWriteError(err error) error {
	if pgErrorCode(err) == pgForeignKeyViolation && pgConstraint(err) == "projects_tariff_scheme_id_fkey" {
		return ErrUnknownTariffScheme
	}
	return err
}

func (m ProjectsModel) Insert(ctx context.Context, p *Project) error {
	query := `INSERT INTO projects (user_id, title, site_type, monthly_bill, tariff_scheme_id,
		flat_electricity_rate, latitude, longitude, daily_load_kwh, system_kwp)
	VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
	RETURNING id, created_at, updated_at, version`
	args := []any{p.UserID, p.Title, p.SiteType, p.MonthlyBill, p.TariffSchemeID,
		p.FlatElectricityRate, p.Latitude, p.Longitude, p.DailyLoadKWh, p.SystemKWp}

	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	err := m.DB.QueryRowContext(ctx, query, args...).Scan(&p.ID, &p.CreatedAt, &p.UpdatedAt, &p.Version)
	return mapProjectWriteError(err)
}

// Get returns the project only if it belongs to userID; a project owned by
// someone else is reported as not found.
func (m ProjectsModel) Get(ctx context.Context, id, userID int64) (*Project, error) {
	if id < 1 {
		return nil, ErrRecordNotFound
	}
	query := `SELECT ` + projectColumns + `
	FROM projects
	WHERE id = $1 AND user_id = $2`

	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	var p Project
	err := scanProject(m.DB.QueryRowContext(ctx, query, id, userID), &p)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrRecordNotFound
		}
		return nil, err
	}
	return &p, nil
}

// GetAllForUser lists the user's projects, optionally filtered by title.
func (m ProjectsModel) GetAllForUser(ctx context.Context, userID int64, title string, filters Filters) ([]*Project, Metadata, error) {
	query := fmt.Sprintf(`SELECT count(*) OVER(), `+projectColumns+`
	FROM projects
	WHERE user_id = $1
	AND (to_tsvector('simple', title) @@ plainto_tsquery('simple', $2) OR $2 = '')
	ORDER BY %s %s, id ASC
	LIMIT $3 OFFSET $4`, filters.sortColumn(), filters.sortDirection())

	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	rows, err := m.DB.QueryContext(ctx, query, userID, title, filters.limit(), filters.offset())
	if err != nil {
		return nil, Metadata{}, err
	}
	defer rows.Close()

	totalRecords := 0
	projects := []*Project{}
	for rows.Next() {
		var p Project
		if err := scanProject(rows, &p, &totalRecords); err != nil {
			return nil, Metadata{}, err
		}
		projects = append(projects, &p)
	}
	if err := rows.Err(); err != nil {
		return nil, Metadata{}, err
	}
	return projects, calculateMetadata(totalRecords, filters.Page, filters.PageSize), nil
}

// Update saves the project if nobody changed it since it was read
// (optimistic locking on version); otherwise it returns ErrEditConflict.
func (m ProjectsModel) Update(ctx context.Context, p *Project) error {
	query := `UPDATE projects
	SET title = $1, site_type = $2, monthly_bill = $3, tariff_scheme_id = $4,
		flat_electricity_rate = $5, latitude = $6, longitude = $7, daily_load_kwh = $8,
		system_kwp = $9, version = version + 1
	WHERE id = $10 AND user_id = $11 AND version = $12
	RETURNING updated_at, version`
	args := []any{p.Title, p.SiteType, p.MonthlyBill, p.TariffSchemeID, p.FlatElectricityRate,
		p.Latitude, p.Longitude, p.DailyLoadKWh, p.SystemKWp, p.ID, p.UserID, p.Version}

	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	err := m.DB.QueryRowContext(ctx, query, args...).Scan(&p.UpdatedAt, &p.Version)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrEditConflict
		}
		return mapProjectWriteError(err)
	}
	return nil
}

// Delete removes the project if it belongs to userID.
func (m ProjectsModel) Delete(ctx context.Context, id, userID int64) error {
	if id < 1 {
		return ErrRecordNotFound
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	result, err := m.DB.ExecContext(ctx, `DELETE FROM projects WHERE id = $1 AND user_id = $2`, id, userID)
	if err != nil {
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
