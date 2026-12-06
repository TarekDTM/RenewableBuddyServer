package data

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"time"
)

// SolarEstimateMaxAge is how long a cached PVGIS estimate is reused.
const SolarEstimateMaxAge = 365 * 24 * time.Hour

// SolarLocationKey rounds a coordinate to 0.01 degrees (about 1 km), the
// precision estimates are fetched and cached at.
func SolarLocationKey(v float64) float64 {
	return math.Round(v*100) / 100
}

// SolarEstimatesModel caches PVGIS estimates per rounded location. The
// estimate is stored as the JSON the API returns.
type SolarEstimatesModel struct {
	DB *sql.DB
}

// Get returns the cached estimate for the location if it is younger than
// SolarEstimateMaxAge, or ErrRecordNotFound.
func (m SolarEstimatesModel) Get(ctx context.Context, lat, lon float64) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	var estimate []byte
	err := m.DB.QueryRowContext(ctx, `SELECT estimate FROM solar_estimates
		WHERE latitude = $1 AND longitude = $2 AND fetched_at > $3`,
		lat, lon, time.Now().Add(-SolarEstimateMaxAge)).Scan(&estimate)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrRecordNotFound
	}
	return estimate, err
}

// Put stores (or replaces) the estimate for the location.
func (m SolarEstimatesModel) Put(ctx context.Context, lat, lon float64, estimate []byte) error {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	_, err := m.DB.ExecContext(ctx, `INSERT INTO solar_estimates (latitude, longitude, estimate)
		VALUES ($1, $2, $3)
		ON CONFLICT (latitude, longitude) DO UPDATE SET estimate = EXCLUDED.estimate, fetched_at = now()`,
		lat, lon, estimate)
	return err
}
