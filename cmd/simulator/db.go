package main

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	_ "github.com/lib/pq"
)

// devDB is an optional direct connection to a development database. The
// simulator uses it for two things the API deliberately can't do:
//
//   - refresh the continuous aggregates right after an upload, so checks
//     don't have to wait for the 5-minute and hourly refresh policies to
//     pick up backfilled readings;
//   - grant the simulator's account tariffs:write for the tariff scenarios.
//
// Never point it at production.
type devDB struct {
	db *sql.DB
}

func openDevDB(dsn string) (*devDB, error) {
	db, err := sql.Open("postgres", dsn)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := db.PingContext(ctx); err != nil {
		db.Close()
		return nil, err
	}
	return &devDB{db: db}, nil
}

// refresh materializes both aggregates from `from` up to where the refresh
// policies would stop (their end_offset), leaving the most recent buckets
// to real-time aggregation exactly as in normal operation.
func (d *devDB) refresh(from time.Time) error {
	now := time.Now().UTC()
	views := []struct {
		name      string
		size, end time.Duration
	}{
		{"telemetry_5min", 5 * time.Minute, 5 * time.Minute},
		{"telemetry_hourly", time.Hour, time.Hour},
	}
	for _, v := range views {
		start := from.Truncate(v.size)
		end := now.Add(-v.end).Truncate(v.size)
		if !start.Before(end) {
			continue
		}
		// refresh_continuous_aggregate can't run in a transaction, so it is
		// sent as a plain statement (simple protocol, no parameters). The
		// times are generated here, not user input.
		stmt := fmt.Sprintf("CALL refresh_continuous_aggregate('%s', '%s', '%s')",
			v.name, start.Format(time.RFC3339), end.Format(time.RFC3339))
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		_, err := d.db.ExecContext(ctx, stmt)
		cancel()
		if err != nil {
			return fmt.Errorf("refreshing %s: %w", v.name, err)
		}
	}
	return nil
}

// grant gives the user a permission such as tariffs:write.
// activate marks an account activated, for -mailpit none.
func (d *devDB) activate(email string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err := d.db.ExecContext(ctx, `UPDATE users SET activated = true WHERE email = $1`, email)
	return err
}

// revoke takes a permission away from an account.
func (d *devDB) revoke(email, code string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err := d.db.ExecContext(ctx, `DELETE FROM user_permissions up
		USING users u, permissions p
		WHERE up.user_id = u.id AND up.permission_id = p.id AND u.email = $1 AND p.code = $2`, email, code)
	return err
}

// setReadOnly locks or unlocks an account (users.read_only).
func (d *devDB) setReadOnly(email string, readOnly bool) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err := d.db.ExecContext(ctx, `UPDATE users SET read_only = $2 WHERE email = $1`, email, readOnly)
	return err
}

func (d *devDB) grant(email, code string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	res, err := d.db.ExecContext(ctx, `INSERT INTO user_permissions (user_id, permission_id)
		SELECT u.id, p.id FROM users u CROSS JOIN permissions p
		WHERE u.email = $1 AND p.code = $2
		ON CONFLICT DO NOTHING`, email, code)
	if err != nil {
		return err
	}
	_, err = res.RowsAffected()
	return err
}
