# Monitoring board: what it must measure and send

This is the contract between the monitoring board fitted to the inverter and the Renewable Buddy
API. The panel health check (`GET /v1/projects/:id/health`) is only as good as these readings.
`go run ./cmd/simulator -scenario board-uploads,board-healthy,board-faults` tests the server side
of this contract.

## Measurements

| Field | Unit | Sensor and placement | Accuracy needed |
| ----- | ---- | -------------------- | --------------- |
| `irradiance_wm2` | W/m² | Reference cell (a small calibrated silicon cell) mounted **in the plane of the panels**: same tilt, same direction, unshaded, at the edge of the array | ±3%. The health check compares output with this reading, so its error goes straight into the result. A thermopile pyranometer also works. |
| `panel_temp_c` | °C | Thermistor or PT1000 bonded to the **back of a panel**, in the middle of the cell area (not the frame or junction box), on a panel that isn't at the array's edge | ±1 °C |
| `strings[].voltage_v` | V | DC voltage of each string, at the inverter's input (or the combiner) | ±0.5% |
| `strings[].current_a` | A | DC current of each string: Hall-effect sensor around the string's positive lead | ±1% at mid-range |
| `pv_power_watts` | W | Inverter AC output, read from the inverter (usually RS485/Modbus) | as the inverter reports |

The existing fields (`battery_soc_pct`, `battery_voltage_v`, `battery_capacity_kwh`,
`load_power_watts`, `grid_power_watts`) are unchanged and optional. `battery_capacity_kwh` is the
battery bank's usable capacity, read from the inverter's or BMS's registers; the API keeps the
newest value on the device and uses it to turn the charge into kWh. Send only the sensors the board has; leave the
others out.

Strings are numbered from 1 on each board, and the numbering must stay the same for the life of the
installation. The string comparison assumes all strings on a board have the same panels, facing the
same way. Tell the installer to label the strings with these numbers.

## Sampling

- Sample every sensor at least once a second, and send the **average over each minute**, stamped
  with the minute's start (`recorded_at`, RFC 3339 in UTC, e.g. `2026-12-05T10:41:00Z`). Averages
  filter out the flicker of passing clouds, which instant values don't.
- Clamp small negative readings from sensor offset to 0. Irradiance, string voltage and string
  current must not be negative.
- At night keep sending readings: zero irradiance and zero string current are data too.

## Uploading

```http
POST /v1/telemetry
X-Device-Key: rbd_...
Content-Type: application/json

{"readings": [
  {"recorded_at": "2026-12-05T10:41:00Z",
   "pv_power_watts": 2510, "irradiance_wm2": 820.5, "panel_temp_c": 51.2,
   "strings": [
     {"index": 1, "voltage_v": 335.1, "current_a": 3.92},
     {"index": 2, "voltage_v": 334.8, "current_a": 3.87}
   ]}
]}
```

- The device key is shown once when the device is added in the web app. Store it in the board's
  flash; if it's lost, generate a new key in the web app (Devices → New key).
- Up to 500 readings per upload. Send every minute, or batch them up (every 5 minutes is fine).
- Answers: `200 {"stored": n, "skipped": m}` on success (skipped = timestamps already received,
  so resending is safe); `422` with a per-field message for invalid data, which must not be
  retried as-is; `401` for a wrong or disabled key; `429` (rate limited) and `5xx`, which should
  be retried after the `Retry-After` header or with backoff.
- **Buffering:** if the connection is down, keep the readings in flash and send them in order once
  it's back. Readings older than 7 days are refused, so a week of minute readings
  (10,080) is the most worth keeping.
- **Clock:** sync time with NTP at boot and daily. Readings more than 5 minutes in the future are
  refused.

## Limits the API enforces

| Field | Accepted |
| ----- | -------- |
| `irradiance_wm2` | 0 – 1800 |
| `panel_temp_c` | −40 – 120 |
| `strings` | at most 24 entries, `index` 1–24 and unique, each with both `voltage_v` (0–1500) and `current_a` (0–50) |
| everything | finite numbers; unknown fields are refused |

A reading needs `recorded_at` and at least one measurement.

## What the health check does with it

Over the chosen period, in buckets of 5 minutes:

- **Performance:** in good light (200 W/m² or more), the energy the strings delivered compared
  with the panels' rating × the measured sunlight, corrected for panel temperature (−0.37 %/°C).
  Healthy arrays score 0.88–0.97. Below 0.85 suggests cleaning, and below 0.75 is a problem.
  Because the sensor measures the actual sunlight, cloudy days don't count against the panels.
- **Trend:** a slow decline over the days points to dust building up. A sudden drop that lasts
  points to a fault or new shade.
- **Strings**, compared with each other at 300 W/m² or more:
  - a string with almost no current is **dead** (blown fuse, loose connector, isolator off);
  - one weak all day is **dirty or damaged**;
  - one weak only at certain hours is **shaded** (the report gives the hours);
  - one with low voltage has **bypassed panels** (failed bypass diodes or damaged panels).
- **Inverter:** AC out / DC in at good power. Normal is 94–98%, and below 92% is worth checking.
  More than 103% means the board's sensors disagree with the inverter and need calibrating.
- **Sensors:** output above 110% of what the sunlight allows means the irradiance sensor reads
  low (dirty or mis-angled). Good output while it reads dark means it's covered or disconnected.

The installed size (`system_kwp`) must be set on the project for the performance figures. The
string comparison works without it.
