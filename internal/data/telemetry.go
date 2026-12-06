package data

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/TarekDTM/RenewableBuddyServer/internal/health"
	"github.com/TarekDTM/RenewableBuddyServer/internal/validator"
	"github.com/lib/pq"
)

const (
	// MaxReadingsPerUpload caps one telemetry upload.
	MaxReadingsPerUpload = 500
	// MaxReadingAge is the oldest reading accepted. The hourly aggregate
	// only re-materializes the last 7 days, so older readings would never
	// reach the charts.
	MaxReadingAge = 7 * 24 * time.Hour
	// MaxClockSkew allows a device clock to run slightly ahead.
	MaxClockSkew = 5 * time.Minute
	// MaxStrings is the most panel strings one device may report.
	MaxStrings = 24
	// MaxBatteryKWh is the largest battery capacity a device may report,
	// well above any home, farm or small commercial bank.
	MaxBatteryKWh = 2000
)

// StringReading is the DC side of one panel string, measured by the
// monitoring board. Strings are numbered from 1 on each device.
type StringReading struct {
	Index    int      `json:"index"`
	VoltageV *float32 `json:"voltage_v"`
	CurrentA *float32 `json:"current_a"`
}

// Reading is one telemetry sample sent by a device. Every measurement is
// optional because not every installation has every sensor.
type Reading struct {
	RecordedAt      time.Time `json:"recorded_at"`
	PVPowerWatts    *float32  `json:"pv_power_watts"`
	BatterySOCPct   *float32  `json:"battery_soc_pct"`
	BatteryVoltageV *float32  `json:"battery_voltage_v"`
	// The battery's usable capacity as the inverter reports it. Not stored
	// with the reading: the newest value is kept on the device.
	BatteryCapacityKWh *float32 `json:"battery_capacity_kwh,omitempty"`
	LoadPowerWatts     *float32 `json:"load_power_watts"`
	GridPowerWatts     *float32 `json:"grid_power_watts"` // + importing, - exporting
	// From the monitoring board, for the panel health check.
	PanelTempC    *float32        `json:"panel_temp_c"`   // back-of-panel temperature
	IrradianceWM2 *float32        `json:"irradiance_wm2"` // sunlight on the panel plane
	Strings       []StringReading `json:"strings,omitempty"`
}

func finite(f *float32) bool {
	return f == nil || (!math.IsNaN(float64(*f)) && !math.IsInf(float64(*f), 0))
}

func ValidateReadings(v *validator.Validator, readings []Reading, now time.Time) {
	if len(readings) == 0 {
		v.AddError("readings", "must contain at least one reading")
		return
	}
	if len(readings) > MaxReadingsPerUpload {
		v.AddError("readings", fmt.Sprintf("must not contain more than %d readings", MaxReadingsPerUpload))
		return
	}
	for i, r := range readings {
		key := fmt.Sprintf("readings[%d]", i)
		switch {
		case r.RecordedAt.IsZero():
			v.AddError(key, "recorded_at must be provided")
		case r.RecordedAt.Before(now.Add(-MaxReadingAge)):
			v.AddError(key, "recorded_at must not be more than 7 days old")
		case r.RecordedAt.After(now.Add(MaxClockSkew)):
			v.AddError(key, "recorded_at must not be in the future")
		case !finite(r.PVPowerWatts) || !finite(r.BatterySOCPct) || !finite(r.BatteryVoltageV) ||
			!finite(r.BatteryCapacityKWh) || !finite(r.LoadPowerWatts) || !finite(r.GridPowerWatts) || !finite(r.PanelTempC) || !finite(r.IrradianceWM2):
			v.AddError(key, "measurements must be finite numbers")
		case r.PVPowerWatts != nil && *r.PVPowerWatts < 0:
			v.AddError(key, "pv_power_watts must not be negative")
		case r.LoadPowerWatts != nil && *r.LoadPowerWatts < 0:
			v.AddError(key, "load_power_watts must not be negative")
		case r.BatterySOCPct != nil && (*r.BatterySOCPct < 0 || *r.BatterySOCPct > 100):
			v.AddError(key, "battery_soc_pct must be between 0 and 100")
		case r.BatteryCapacityKWh != nil && (*r.BatteryCapacityKWh <= 0 || *r.BatteryCapacityKWh > MaxBatteryKWh):
			v.AddError(key, fmt.Sprintf("battery_capacity_kwh must be between 0 and %d", MaxBatteryKWh))
		case r.PanelTempC != nil && (*r.PanelTempC < -40 || *r.PanelTempC > 120):
			v.AddError(key, "panel_temp_c must be between -40 and 120")
		case r.IrradianceWM2 != nil && (*r.IrradianceWM2 < 0 || *r.IrradianceWM2 > 1800):
			v.AddError(key, "irradiance_wm2 must be between 0 and 1800")
		case r.PVPowerWatts == nil && r.BatterySOCPct == nil && r.BatteryVoltageV == nil && r.BatteryCapacityKWh == nil &&
			r.LoadPowerWatts == nil && r.GridPowerWatts == nil && r.PanelTempC == nil &&
			r.IrradianceWM2 == nil && len(r.Strings) == 0:
			v.AddError(key, "must contain at least one measurement")
		default:
			if msg := stringsProblem(r.Strings); msg != "" {
				v.AddError(key, msg)
			}
		}
	}
}

func stringsProblem(ss []StringReading) string {
	if len(ss) > MaxStrings {
		return fmt.Sprintf("strings must not contain more than %d entries", MaxStrings)
	}
	seen := map[int]bool{}
	for _, s := range ss {
		switch {
		case s.Index < 1 || s.Index > MaxStrings:
			return fmt.Sprintf("strings: index must be between 1 and %d", MaxStrings)
		case seen[s.Index]:
			return fmt.Sprintf("strings: index %d appears twice", s.Index)
		case s.VoltageV == nil || s.CurrentA == nil:
			return fmt.Sprintf("strings: string %d needs both voltage_v and current_a", s.Index)
		case !finite(s.VoltageV) || !finite(s.CurrentA):
			return "strings: values must be finite numbers"
		case *s.VoltageV < 0 || *s.VoltageV > 1500:
			return fmt.Sprintf("strings: string %d voltage_v must be between 0 and 1500", s.Index)
		case *s.CurrentA < 0 || *s.CurrentA > 50:
			return fmt.Sprintf("strings: string %d current_a must be between 0 and 50", s.Index)
		}
		seen[s.Index] = true
	}
	return ""
}

// TelemetryPoint is one bucket of a project's chart: power summed across
// the project's devices, battery figures averaged across them.
type TelemetryPoint struct {
	Bucket           time.Time `json:"bucket"`
	PVWatts          *float64  `json:"pv_watts"`
	MaxPVWatts       *float64  `json:"max_pv_watts"`
	LoadWatts        *float64  `json:"load_watts"`
	GridWatts        *float64  `json:"grid_watts"`
	BatterySOCPct    *float64  `json:"battery_soc_pct"`
	MinBatterySOCPct *float64  `json:"min_battery_soc_pct"`
	Samples          int64     `json:"samples"`
}

// LatestReading is the newest raw reading of one device.
type LatestReading struct {
	DeviceID   int64   `json:"device_id"`
	DeviceName *string `json:"device_name"`
	Reading
	// The energy left in the battery: its charge times the capacity the
	// inverter reported. Null when either is unknown.
	BatteryStoredKWh *float64 `json:"battery_stored_kwh"`
}

// MonthlyEnergy is a project's energy for one calendar month, in kWh.
type MonthlyEnergy struct {
	Month         time.Time
	PVKWh         *float64
	LoadKWh       *float64
	GridImportKWh *float64
	GridExportKWh *float64
	Hours         int64
}

type TelemetryModel struct {
	DB *sql.DB
}

// Insert stores readings for one device. Readings whose timestamp the
// device already sent are skipped; it returns how many rows were stored.
func (m TelemetryModel) Insert(ctx context.Context, deviceID int64, readings []Reading) (int64, error) {
	const cols = 9
	var sb strings.Builder
	sb.WriteString(`INSERT INTO telemetry_logs (device_id, recorded_at, pv_power_watts, battery_soc_pct,
		battery_voltage_v, load_power_watts, grid_power_watts, panel_temp_c, irradiance_wm2) VALUES `)
	args := make([]any, 0, len(readings)*cols)
	// String readings go in with one statement of parallel arrays.
	var times []string
	var indexes []int64
	var volts, amps []float64
	for i, r := range readings {
		if i > 0 {
			sb.WriteString(", ")
		}
		sb.WriteString("(")
		for c := 1; c <= cols; c++ {
			if c > 1 {
				sb.WriteString(", ")
			}
			fmt.Fprintf(&sb, "$%d", i*cols+c)
		}
		sb.WriteString(")")
		args = append(args, deviceID, r.RecordedAt, r.PVPowerWatts, r.BatterySOCPct,
			r.BatteryVoltageV, r.LoadPowerWatts, r.GridPowerWatts, r.PanelTempC, r.IrradianceWM2)
		for _, s := range r.Strings {
			times = append(times, r.RecordedAt.UTC().Format(time.RFC3339Nano))
			indexes = append(indexes, int64(s.Index))
			volts = append(volts, float64(*s.VoltageV))
			amps = append(amps, float64(*s.CurrentA))
		}
	}
	sb.WriteString(" ON CONFLICT (device_id, recorded_at) DO NOTHING")

	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	tx, err := m.DB.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()

	result, err := tx.ExecContext(ctx, sb.String(), args...)
	if err != nil {
		return 0, err
	}
	stored, err := result.RowsAffected()
	if err != nil {
		return 0, err
	}
	if len(times) > 0 {
		// Like the readings themselves, a repeated string reading keeps
		// the first value.
		_, err = tx.ExecContext(ctx, `INSERT INTO string_readings
			(device_id, recorded_at, string_index, voltage_v, current_a)
			SELECT $1, t, i, v, a
			FROM unnest($2::timestamptz[], $3::smallint[], $4::real[], $5::real[]) AS x(t, i, v, a)
			ON CONFLICT (device_id, recorded_at, string_index) DO NOTHING`,
			deviceID, pq.Array(times), pq.Array(indexes), pq.Array(volts), pq.Array(amps))
		if err != nil {
			return 0, err
		}
	}
	return stored, tx.Commit()
}

// Series returns a project's chart buckets in [from, to). view must be
// "telemetry_5min" or "telemetry_hourly"; callers never pass user input.
func (m TelemetryModel) Series(ctx context.Context, projectID int64, view string, from, to time.Time) ([]TelemetryPoint, error) {
	if view != "telemetry_5min" && view != "telemetry_hourly" {
		return nil, fmt.Errorf("unknown telemetry view %q", view)
	}
	query := `SELECT t.bucket,
		sum(t.avg_pv_watts), sum(t.max_pv_watts), sum(t.avg_load_watts), sum(t.avg_grid_watts),
		avg(t.avg_battery_soc_pct), min(t.min_battery_soc_pct), sum(t.samples)::bigint
	FROM ` + view + ` t
	JOIN devices d ON d.id = t.device_id
	WHERE d.project_id = $1 AND t.bucket >= $2 AND t.bucket < $3
	GROUP BY t.bucket
	ORDER BY t.bucket`

	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	rows, err := m.DB.QueryContext(ctx, query, projectID, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	points := []TelemetryPoint{}
	for rows.Next() {
		var p TelemetryPoint
		if err := rows.Scan(&p.Bucket, &p.PVWatts, &p.MaxPVWatts, &p.LoadWatts, &p.GridWatts,
			&p.BatterySOCPct, &p.MinBatterySOCPct, &p.Samples); err != nil {
			return nil, err
		}
		points = append(points, p)
	}
	return points, rows.Err()
}

// Latest returns the newest raw reading of each device in the project that
// reported within the raw-data retention window.
func (m TelemetryModel) Latest(ctx context.Context, projectID int64) ([]LatestReading, error) {
	query := `SELECT d.id, d.name, l.recorded_at, l.pv_power_watts, l.battery_soc_pct,
		l.battery_voltage_v, d.battery_capacity_kwh, l.load_power_watts, l.grid_power_watts, l.panel_temp_c, l.irradiance_wm2
	FROM devices d
	CROSS JOIN LATERAL (
		SELECT * FROM telemetry_logs t
		WHERE t.device_id = d.id AND t.recorded_at > now() - INTERVAL '30 days'
		ORDER BY t.recorded_at DESC
		LIMIT 1
	) l
	WHERE d.project_id = $1
	ORDER BY d.id`

	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	rows, err := m.DB.QueryContext(ctx, query, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	readings := []LatestReading{}
	for rows.Next() {
		var r LatestReading
		if err := rows.Scan(&r.DeviceID, &r.DeviceName, &r.RecordedAt, &r.PVPowerWatts, &r.BatterySOCPct,
			&r.BatteryVoltageV, &r.BatteryCapacityKWh, &r.LoadPowerWatts, &r.GridPowerWatts, &r.PanelTempC,
			&r.IrradianceWM2); err != nil {
			return nil, err
		}
		if r.BatterySOCPct != nil && r.BatteryCapacityKWh != nil {
			kwh := math.Round(float64(*r.BatterySOCPct)*float64(*r.BatteryCapacityKWh)) / 100
			r.BatteryStoredKWh = &kwh
		}
		readings = append(readings, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()

	// The string readings sent with each newest reading.
	for i := range readings {
		r := &readings[i]
		srows, err := m.DB.QueryContext(ctx, `SELECT string_index, voltage_v, current_a FROM string_readings
			WHERE device_id = $1 AND recorded_at = $2 ORDER BY string_index`, r.DeviceID, r.RecordedAt)
		if err != nil {
			return nil, err
		}
		for srows.Next() {
			var s StringReading
			if err := srows.Scan(&s.Index, &s.VoltageV, &s.CurrentA); err != nil {
				srows.Close()
				return nil, err
			}
			r.Strings = append(r.Strings, s)
		}
		srows.Close()
		if err := srows.Err(); err != nil {
			return nil, err
		}
	}
	return readings, nil
}

// MonthlyEnergy totals a project's energy per calendar month (in loc) for
// [from, to), from the hourly aggregate. Each hour's energy is its average
// power x 1 hour, so an hour with only partial readings is extrapolated
// from the readings it has. Grid import and export are split per hour.
func (m TelemetryModel) MonthlyEnergy(ctx context.Context, projectID int64, from, to time.Time, loc *time.Location) ([]MonthlyEnergy, error) {
	query := `WITH hours AS (
		SELECT t.bucket,
			sum(t.avg_pv_watts)   AS pv,
			sum(t.avg_load_watts) AS load,
			sum(t.avg_grid_watts) AS grid
		FROM telemetry_hourly t
		JOIN devices d ON d.id = t.device_id
		WHERE d.project_id = $1 AND t.bucket >= $2 AND t.bucket < $3
		GROUP BY t.bucket
	)
	SELECT date_trunc('month', bucket AT TIME ZONE $4) AS month,
		sum(pv) / 1000,
		sum(load) / 1000,
		-- greatest() ignores NULLs, so keep "no grid sensor" NULL explicitly.
		sum(CASE WHEN grid IS NULL THEN NULL ELSE greatest(grid, 0) END) / 1000,
		sum(CASE WHEN grid IS NULL THEN NULL ELSE greatest(-grid, 0) END) / 1000,
		count(*)
	FROM hours
	GROUP BY month
	ORDER BY month`

	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	rows, err := m.DB.QueryContext(ctx, query, projectID, from, to, loc.String())
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	months := []MonthlyEnergy{}
	for rows.Next() {
		var e MonthlyEnergy
		var month time.Time
		if err := rows.Scan(&month, &e.PVKWh, &e.LoadKWh, &e.GridImportKWh, &e.GridExportKWh, &e.Hours); err != nil {
			return nil, err
		}
		// date_trunc on a timestamp without time zone comes back as a wall
		// clock time; read it as a date in loc.
		e.Month = time.Date(month.Year(), month.Month(), 1, 0, 0, 0, 0, loc)
		months = append(months, e)
	}
	return months, rows.Err()
}

// HealthBucketLength is the bucket size the panel health check works on.
const HealthBucketLength = 5 * time.Minute

// HealthBuckets returns a project's readings in [from, to) averaged into
// 5-minute buckets for the panel health check: inverter output summed over
// devices, sunlight and panel temperature averaged, and each string's
// voltage and current. It reads the raw tables, so from must be within
// the 30-day raw retention.
func (m TelemetryModel) HealthBuckets(ctx context.Context, projectID int64, from, to time.Time) ([]health.Bucket, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	rows, err := m.DB.QueryContext(ctx, `WITH per_device AS (
		SELECT time_bucket('5 minutes', l.recorded_at) AS b, l.device_id,
			avg(l.pv_power_watts) AS pv, avg(l.irradiance_wm2) AS g, avg(l.panel_temp_c) AS temp
		FROM telemetry_logs l
		JOIN devices d ON d.id = l.device_id
		WHERE d.project_id = $1 AND l.recorded_at >= $2 AND l.recorded_at < $3
		GROUP BY 1, 2
	)
	SELECT b, sum(pv), avg(g), avg(temp) FROM per_device GROUP BY b ORDER BY b`, projectID, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	buckets := []health.Bucket{}
	index := map[time.Time]int{}
	for rows.Next() {
		var b health.Bucket
		if err := rows.Scan(&b.Time, &b.ACWatts, &b.IrradianceWM2, &b.PanelTempC); err != nil {
			return nil, err
		}
		index[b.Time.UTC()] = len(buckets)
		buckets = append(buckets, b)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	srows, err := m.DB.QueryContext(ctx, `SELECT time_bucket('5 minutes', s.recorded_at) AS b, s.device_id,
			s.string_index, avg(s.voltage_v), avg(s.current_a)
		FROM string_readings s
		JOIN devices d ON d.id = s.device_id
		WHERE d.project_id = $1 AND s.recorded_at >= $2 AND s.recorded_at < $3
		GROUP BY 1, 2, 3`, projectID, from, to)
	if err != nil {
		return nil, err
	}
	defer srows.Close()
	for srows.Next() {
		var t time.Time
		var k health.StringKey
		var smp health.StringSample
		if err := srows.Scan(&t, &k.DeviceID, &k.Index, &smp.VoltageV, &smp.CurrentA); err != nil {
			return nil, err
		}
		i, ok := index[t.UTC()]
		if !ok {
			// String readings sent without a main reading at that time.
			index[t.UTC()] = len(buckets)
			i = len(buckets)
			buckets = append(buckets, health.Bucket{Time: t})
		}
		if buckets[i].Strings == nil {
			buckets[i].Strings = map[health.StringKey]health.StringSample{}
		}
		buckets[i].Strings[k] = smp
	}
	if err := srows.Err(); err != nil {
		return nil, err
	}
	sort.Slice(buckets, func(i, j int) bool { return buckets[i].Time.Before(buckets[j].Time) })
	return buckets, nil
}
