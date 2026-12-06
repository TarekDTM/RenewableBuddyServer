package data

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base32"
	"encoding/hex"
	"errors"
	"time"
	"unicode/utf8"

	"github.com/TarekDTM/RenewableBuddyServer/internal/validator"
)

// ErrDuplicateDeviceUID is returned when another device already uses the UID.
var ErrDuplicateDeviceUID = errors.New("duplicate device uid")

type Device struct {
	ID         int64      `json:"id"`
	ProjectID  int64      `json:"project_id"`
	DeviceUID  string     `json:"device_uid"`
	Name       *string    `json:"name"`
	IsActive   bool       `json:"is_active"`
	LastSeenAt *time.Time `json:"last_seen_at"`
	CreatedAt  time.Time  `json:"created_at"`
	// The battery's usable capacity, as the inverter last reported it in
	// its readings; null until it does.
	BatteryCapacityKWh        *float32   `json:"battery_capacity_kwh"`
	BatteryCapacityReportedAt *time.Time `json:"battery_capacity_reported_at"`
}

type DevicesModel struct {
	DB *sql.DB
}

func ValidateDevice(v *validator.Validator, d *Device) {
	v.Check(d.DeviceUID != "", "device_uid", "must be provided")
	v.Check(utf8.RuneCountInString(d.DeviceUID) <= 100, "device_uid", "must not be more than 100 characters long")
	if d.Name != nil {
		v.Check(utf8.RuneCountInString(*d.Name) <= 100, "name", "must not be more than 100 characters long")
	}
}

// NewDeviceKey returns a random device API key and the hash to store.
// The key is shown to the user once and never stored in plain text.
func NewDeviceKey() (plaintext string, hash string, err error) {
	b := make([]byte, 20)
	if _, err := rand.Read(b); err != nil {
		return "", "", err
	}
	plaintext = "rbd_" + base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b)
	return plaintext, HashDeviceKey(plaintext), nil
}

func HashDeviceKey(plaintext string) string {
	sum := sha256.Sum256([]byte(plaintext))
	return hex.EncodeToString(sum[:])
}

const deviceColumns = `d.id, d.project_id, d.device_uid, d.name, d.is_active, d.last_seen_at, d.created_at,
	d.battery_capacity_kwh, d.battery_capacity_reported_at`

func scanDevice(row interface{ Scan(...any) error }, d *Device) error {
	return row.Scan(&d.ID, &d.ProjectID, &d.DeviceUID, &d.Name, &d.IsActive, &d.LastSeenAt, &d.CreatedAt,
		&d.BatteryCapacityKWh, &d.BatteryCapacityReportedAt)
}

func (m DevicesModel) Insert(ctx context.Context, d *Device, keyHash string) error {
	query := `INSERT INTO devices (project_id, device_uid, name, api_key_hash)
	VALUES ($1, $2, $3, $4)
	RETURNING id, is_active, created_at`

	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	err := m.DB.QueryRowContext(ctx, query, d.ProjectID, d.DeviceUID, d.Name, keyHash).
		Scan(&d.ID, &d.IsActive, &d.CreatedAt)
	if pgErrorCode(err) == pgUniqueViolation && pgConstraint(err) == "devices_device_uid_key" {
		return ErrDuplicateDeviceUID
	}
	return err
}

// GetAllForProject lists the devices of one project, oldest first.
func (m DevicesModel) GetAllForProject(ctx context.Context, projectID int64) ([]*Device, error) {
	query := `SELECT ` + deviceColumns + `
	FROM devices d
	WHERE d.project_id = $1
	ORDER BY d.id`

	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	rows, err := m.DB.QueryContext(ctx, query, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	devices := []*Device{}
	for rows.Next() {
		var d Device
		if err := scanDevice(rows, &d); err != nil {
			return nil, err
		}
		devices = append(devices, &d)
	}
	return devices, rows.Err()
}

// Get returns a device of the given project.
func (m DevicesModel) Get(ctx context.Context, id, projectID int64) (*Device, error) {
	if id < 1 {
		return nil, ErrRecordNotFound
	}
	query := `SELECT ` + deviceColumns + `
	FROM devices d
	WHERE d.id = $1 AND d.project_id = $2`

	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	var d Device
	if err := scanDevice(m.DB.QueryRowContext(ctx, query, id, projectID), &d); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrRecordNotFound
		}
		return nil, err
	}
	return &d, nil
}

// GetActiveByKey finds the active device that owns this API key.
func (m DevicesModel) GetActiveByKey(ctx context.Context, plaintextKey string) (*Device, error) {
	query := `SELECT ` + deviceColumns + `
	FROM devices d
	WHERE d.api_key_hash = $1 AND d.is_active`

	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	var d Device
	if err := scanDevice(m.DB.QueryRowContext(ctx, query, HashDeviceKey(plaintextKey)), &d); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrRecordNotFound
		}
		return nil, err
	}
	return &d, nil
}

func (m DevicesModel) Update(ctx context.Context, d *Device) error {
	query := `UPDATE devices SET name = $1, is_active = $2
	WHERE id = $3 AND project_id = $4`

	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	result, err := m.DB.ExecContext(ctx, query, d.Name, d.IsActive, d.ID, d.ProjectID)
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

// RotateKey replaces the device's API key; the old key stops working.
func (m DevicesModel) RotateKey(ctx context.Context, id, projectID int64, keyHash string) error {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	result, err := m.DB.ExecContext(ctx,
		`UPDATE devices SET api_key_hash = $1 WHERE id = $2 AND project_id = $3`, keyHash, id, projectID)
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

func (m DevicesModel) Delete(ctx context.Context, id, projectID int64) error {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	result, err := m.DB.ExecContext(ctx, `DELETE FROM devices WHERE id = $1 AND project_id = $2`, id, projectID)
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

// SetBatteryCapacity records the capacity the inverter reported in a reading
// taken at `at`. An older reading (a backfill) doesn't replace a newer value.
func (m DevicesModel) SetBatteryCapacity(ctx context.Context, id int64, kwh float32, at time.Time) error {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	_, err := m.DB.ExecContext(ctx, `UPDATE devices
	SET battery_capacity_kwh = $2, battery_capacity_reported_at = $3
	WHERE id = $1 AND (battery_capacity_reported_at IS NULL OR battery_capacity_reported_at < $3)`, id, kwh, at)
	return err
}

// TouchLastSeen records that the device reported in. It writes at most
// once a minute per device to keep write load low.
func (m DevicesModel) TouchLastSeen(ctx context.Context, id int64) error {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	_, err := m.DB.ExecContext(ctx, `UPDATE devices SET last_seen_at = now()
	WHERE id = $1 AND (last_seen_at IS NULL OR last_seen_at < now() - INTERVAL '1 minute')`, id)
	return err
}
