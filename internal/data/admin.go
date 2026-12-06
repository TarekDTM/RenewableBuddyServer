package data

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/lib/pq"
)

// ErrUnknownPermission means a permission code that doesn't exist.
var ErrUnknownPermission = errors.New("unknown permission")

// AdminModel holds the cross-user queries behind the admin API. Every
// method here ignores ownership, so only admin handlers may call it.
type AdminModel struct {
	DB *sql.DB
}

// Stats is an overview of the whole platform.
type Stats struct {
	Users             int64 `json:"users"`
	ActivatedUsers    int64 `json:"activated_users"`
	Admins            int64 `json:"admins"`
	Projects          int64 `json:"projects"`
	Devices           int64 `json:"devices"`
	DevicesOnline     int64 `json:"devices_online"` // seen in the last 15 minutes
	ReadingsLast24h   int64 `json:"readings_last_24h"`
	TariffSchemes     int64 `json:"tariff_schemes"`
	SignupsLast7Days  int64 `json:"signups_last_7_days"`
	ProjectsWithBoard int64 `json:"projects_with_board"` // sent string readings in the last 30 days
}

func (m AdminModel) Stats(ctx context.Context) (*Stats, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var s Stats
	err := m.DB.QueryRowContext(ctx, `SELECT
		(SELECT count(*) FROM users),
		(SELECT count(*) FROM users WHERE activated),
		(SELECT count(DISTINCT up.user_id) FROM user_permissions up JOIN permissions p ON p.id = up.permission_id WHERE p.code = 'admin:access'),
		(SELECT count(*) FROM projects),
		(SELECT count(*) FROM devices),
		(SELECT count(*) FROM devices WHERE is_active AND last_seen_at > now() - interval '15 minutes'),
		(SELECT count(*) FROM telemetry_logs WHERE recorded_at > now() - interval '24 hours'),
		(SELECT count(*) FROM tariff_schemes),
		(SELECT count(*) FROM users WHERE created_at > now() - interval '7 days'),
		(SELECT count(DISTINCT d.project_id) FROM string_readings s JOIN devices d ON d.id = s.device_id WHERE s.recorded_at > now() - interval '30 days')
	`).Scan(&s.Users, &s.ActivatedUsers, &s.Admins, &s.Projects, &s.Devices, &s.DevicesOnline,
		&s.ReadingsLast24h, &s.TariffSchemes, &s.SignupsLast7Days, &s.ProjectsWithBoard)
	if err != nil {
		return nil, err
	}
	return &s, nil
}

// AdminUser is a user as the admin dashboard sees them.
type AdminUser struct {
	ID           int64     `json:"id"`
	CreatedAt    time.Time `json:"created_at"`
	Name         string    `json:"name"`
	Email        string    `json:"email"`
	Activated    bool      `json:"activated"`
	Version      int       `json:"version"`
	Permissions  []string  `json:"permissions"`
	ProjectCount int64     `json:"project_count"`
}

const adminUserColumns = `u.id, u.created_at, u.name, u.email, u.activated, u.version,
	COALESCE((SELECT array_agg(p.code ORDER BY p.code) FROM user_permissions up JOIN permissions p ON p.id = up.permission_id WHERE up.user_id = u.id), '{}'),
	(SELECT count(*) FROM projects pr WHERE pr.user_id = u.id)`

func scanAdminUser(row interface{ Scan(...any) error }, u *AdminUser, extra ...any) error {
	dst := append(extra, &u.ID, &u.CreatedAt, &u.Name, &u.Email, &u.Activated, &u.Version,
		pq.Array(&u.Permissions), &u.ProjectCount)
	if err := row.Scan(dst...); err != nil {
		return err
	}
	if u.Permissions == nil {
		u.Permissions = []string{}
	}
	return nil
}

// ListUsers lists users whose name or email contains search.
func (m AdminModel) ListUsers(ctx context.Context, search string, filters Filters) ([]*AdminUser, Metadata, error) {
	query := fmt.Sprintf(`SELECT count(*) OVER(), %s
	FROM users u
	WHERE ($1 = '' OR u.email ILIKE '%%' || $1 || '%%' OR u.name ILIKE '%%' || $1 || '%%')
	ORDER BY u.%s %s, u.id ASC
	LIMIT $2 OFFSET $3`, adminUserColumns, filters.sortColumn(), filters.sortDirection())

	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	rows, err := m.DB.QueryContext(ctx, query, search, filters.limit(), filters.offset())
	if err != nil {
		return nil, Metadata{}, err
	}
	defer rows.Close()

	total := 0
	users := []*AdminUser{}
	for rows.Next() {
		var u AdminUser
		if err := scanAdminUser(rows, &u, &total); err != nil {
			return nil, Metadata{}, err
		}
		users = append(users, &u)
	}
	if err := rows.Err(); err != nil {
		return nil, Metadata{}, err
	}
	return users, calculateMetadata(total, filters.Page, filters.PageSize), nil
}

func (m AdminModel) GetUser(ctx context.Context, id int64) (*AdminUser, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	var u AdminUser
	err := scanAdminUser(m.DB.QueryRowContext(ctx, `SELECT `+adminUserColumns+` FROM users u WHERE u.id = $1`, id), &u)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrRecordNotFound
		}
		return nil, err
	}
	return &u, nil
}

// UpdateUser saves the name and activation state if the version matches.
func (m AdminModel) UpdateUser(ctx context.Context, u *AdminUser) error {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	err := m.DB.QueryRowContext(ctx, `UPDATE users
	SET name = $1, activated = $2, version = version + 1
	WHERE id = $3 AND version = $4
	RETURNING version`, u.Name, u.Activated, u.ID, u.Version).Scan(&u.Version)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrEditConflict
	}
	return err
}

// DeleteUser removes the user with their tokens, permissions, projects,
// devices and telemetry.
func (m AdminModel) DeleteUser(ctx context.Context, id int64) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	res, err := m.DB.ExecContext(ctx, `DELETE FROM users WHERE id = $1`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrRecordNotFound
	}
	return nil
}

// AllPermissions lists every permission code.
func (m AdminModel) AllPermissions(ctx context.Context) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	rows, err := m.DB.QueryContext(ctx, `SELECT code FROM permissions ORDER BY code`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	codes := []string{}
	for rows.Next() {
		var c string
		if err := rows.Scan(&c); err != nil {
			return nil, err
		}
		codes = append(codes, c)
	}
	return codes, rows.Err()
}

// SetPermissions replaces the user's permissions with codes. It returns
// ErrUnknownPermission if any code doesn't exist.
func (m AdminModel) SetPermissions(ctx context.Context, userID int64, codes []string) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	tx, err := m.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var known int
	if err := tx.QueryRowContext(ctx, `SELECT count(DISTINCT code) FROM permissions WHERE code = ANY($1)`, pq.Array(codes)).Scan(&known); err != nil {
		return err
	}
	distinct := map[string]bool{}
	for _, c := range codes {
		distinct[c] = true
	}
	if known != len(distinct) {
		return ErrUnknownPermission
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM user_permissions WHERE user_id = $1`, userID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO user_permissions (user_id, permission_id)
		SELECT $1, id FROM permissions WHERE code = ANY($2)`, userID, pq.Array(codes)); err != nil {
		return err
	}
	return tx.Commit()
}

// AdminProject is a project with its owner and device activity.
type AdminProject struct {
	ID           int64      `json:"id"`
	Title        string     `json:"title"`
	SiteType     string     `json:"site_type"`
	CreatedAt    time.Time  `json:"created_at"`
	SystemKWp    *float64   `json:"system_kwp"`
	OwnerID      int64      `json:"owner_id"`
	OwnerName    string     `json:"owner_name"`
	OwnerEmail   string     `json:"owner_email"`
	TariffScheme *string    `json:"tariff_scheme"`
	DeviceCount  int64      `json:"device_count"`
	LastSeenAt   *time.Time `json:"last_seen_at"`
}

// ListProjects lists every project, optionally filtered by title or owner
// email, and by owner.
func (m AdminModel) ListProjects(ctx context.Context, search string, ownerID int64, filters Filters) ([]*AdminProject, Metadata, error) {
	query := fmt.Sprintf(`SELECT count(*) OVER(), p.id, p.title, p.site_type, p.created_at, p.system_kwp::float8,
		u.id, u.name, u.email, t.title,
		(SELECT count(*) FROM devices d WHERE d.project_id = p.id),
		(SELECT max(d.last_seen_at) FROM devices d WHERE d.project_id = p.id)
	FROM projects p
	JOIN users u ON u.id = p.user_id
	LEFT JOIN tariff_schemes t ON t.id = p.tariff_scheme_id
	WHERE ($1 = '' OR p.title ILIKE '%%' || $1 || '%%' OR u.email ILIKE '%%' || $1 || '%%')
	AND ($2 = 0 OR p.user_id = $2)
	ORDER BY p.%s %s, p.id ASC
	LIMIT $3 OFFSET $4`, filters.sortColumn(), filters.sortDirection())

	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	rows, err := m.DB.QueryContext(ctx, query, search, ownerID, filters.limit(), filters.offset())
	if err != nil {
		return nil, Metadata{}, err
	}
	defer rows.Close()

	total := 0
	projects := []*AdminProject{}
	for rows.Next() {
		var p AdminProject
		err := rows.Scan(&total, &p.ID, &p.Title, &p.SiteType, &p.CreatedAt, &p.SystemKWp,
			&p.OwnerID, &p.OwnerName, &p.OwnerEmail, &p.TariffScheme, &p.DeviceCount, &p.LastSeenAt)
		if err != nil {
			return nil, Metadata{}, err
		}
		projects = append(projects, &p)
	}
	if err := rows.Err(); err != nil {
		return nil, Metadata{}, err
	}
	return projects, calculateMetadata(total, filters.Page, filters.PageSize), nil
}

// DeleteProject removes any user's project with its devices and telemetry.
func (m AdminModel) DeleteProject(ctx context.Context, id int64) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	res, err := m.DB.ExecContext(ctx, `DELETE FROM projects WHERE id = $1`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrRecordNotFound
	}
	return nil
}
