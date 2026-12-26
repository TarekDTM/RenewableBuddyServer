# Renewable Buddy API

Go API behind the Renewable Buddy web app. It handles accounts, solar projects, electricity
tariffs, on-site devices and their telemetry, and monthly savings. Data lives in PostgreSQL with
the TimescaleDB extension.

## Quick start (Docker)

```sh
docker compose up --build
```

| Service  | URL                                    |
| -------- | -------------------------------------- |
| API      | http://localhost:4000/v1/healthcheck   |
| API docs | http://localhost:4000/docs (Swagger UI) |
| Emails   | http://localhost:8025 (Mailpit catches every email the API sends) |
| Database | `postgres://renewablebuddy:renewablebuddy@localhost:5433/renewablebuddy` |

The `migrate` service applies `migrations/` before the API starts. The database is on host port
5433 so it does not clash with a local PostgreSQL. `docker compose down -v` wipes it.

## Running without Docker

Requirements: Go 1.25+, PostgreSQL with TimescaleDB, and
[golang-migrate](https://github.com/golang-migrate/migrate).

```sh
make db/migrations/up   # uses RENEWABLE_BUDDY_DB_DSN from prod.envrc
make run/api
make test
```

`make test` runs the unit tests. The handler tests in `cmd/api/handlers_test.go` drive the real
router against a migrated database and are skipped unless `TEST_DB_DSN` is set; with the Docker
stack running:

```sh
TEST_DB_DSN='postgres://renewablebuddy:renewablebuddy@localhost:5433/renewablebuddy?sslmode=disable' go test ./cmd/api
```

They cover sign-in by token and by cookie, the cookie's origin check, error codes, project
ownership, tariff quotes and the admin permission. Each test makes its own users and deletes them.

### Make targets

| Target | What it does |
| ------ | ------------ |
| `make docker/up`, `make docker/down` | Start or stop the Docker stack (`docker compose down -v` also wipes the database) |
| `make run/api` | Run the API with Go |
| `make test` | Unit tests |
| `make sim`, `make sim/list` | Simulator scenarios (see [Device simulator](#device-simulator)) |
| `make admin email=…` | Give an account admin access (`admin:access`, `tariffs:write`, `edocs:*`, `metrics:read`) and activate it, in the Docker database; `make admin/local` does the same against `RENEWABLE_BUDDY_DB_DSN` |
| `make db/psql` | Open `psql` on the database |
| `make db/migrations/new name=…` | Create a migration pair |
| `make db/migrations/up`, `make db/migrations/down` | Apply all migrations, or revert the last one |
| `make db/migrations/force version=…` | Mark the database as being at a version, after fixing a failed migration by hand |
| `make audit` | Tidy and vendor modules, then `go fmt`, `go vet`, `staticcheck` and the tests with `-race` |
| `make build/api` | Build `bin/api` and `bin/linux_amd64/api`, with the Git version and build time embedded |

## Code layout

| Path | Contents |
| ---- | -------- |
| `cmd/api/` | HTTP handlers (including `admin.go`), routes, middleware (auth, CORS, rate limit, security headers, metrics), browser sessions (`session.go`), client-IP handling and the server |
| `cmd/simulator/` | The device simulator, its test scenarios, the demo account and the six-month history (`history.go`) |
| `internal/data/` | Database models: users, tokens, permissions, projects, tariffs (pricing, quotes and the official tariff seed), devices, telemetry, savings, solar estimates, admin queries. Every method takes the request's context, so a cancelled request stops its query |
| `scripts/grant-admin.sql` | Used by `make admin` |
| `internal/health/` | Panel-health analysis |
| `internal/pvgis/` | PVGIS client |
| `internal/apidocs/` | The OpenAPI spec and the Swagger UI page at `/docs` |
| `internal/mailer/` | SMTP mailer and the email templates |
| `internal/validator/` | Input validation and the error codes behind each message (`codes.go`) |
| `internal/jsonlogger/` | Structured logging |
| `migrations/` | SQL migrations (golang-migrate) |
| `docs/monitoring-board.md` | The monitoring-board contract |
| `vendor/` | Vendored dependencies |

## Configuration

Every setting is a flag with an environment-variable default; a flag wins over the variable.

| Flag                     | Environment variable     | Default                     |
| ------------------------ | ------------------------ | --------------------------- |
| `-port`                  | `PORT`                   | `4000`                      |
| `-env`                   | `APP_ENV`                | `development`               |
| `-db-dsn`                | `RENEWABLE_BUDDY_DB_DSN` | (required)                  |
| `-smtp-host`             | `SMTP_HOST`              | `smtp.mailtrap.io`          |
| `-smtp-port`             | `SMTP_PORT`              | `25`                        |
| `-smtp-username`         | `SMTP_USER_NAME`         |                             |
| `-smtp-password`         | `SMTP_PASSWORD`          |                             |
| `-smtp-sender`           | `SMTP_SENDER`            | `Renewable Buddy <no-reply@renewablebuddy.local>` |
| `-frontend-url`          | `FRONTEND_URL`           | `http://localhost:3000` (links in emails) |
| `-cors-trusted-origins`  | `TRUSTED_CORS_ORIGINS`   | none (space separated)      |
| `-pvgis-url`             | `PVGIS_URL`              | `https://re.jrc.ec.europa.eu/api/v5_3` |
| `-cookie-secure`         | `COOKIE_SECURE`          | on unless `APP_ENV` is `development`; `COOKIE_SECURE=false` turns it off (HTTPS-only session cookie) |
| `-limiter-rps`, `-limiter-burst`, `-limiter-enabled` | | `10`, `40`, `true` (per client IP; a project page makes about 10 requests at once) |
| `-trusted-proxies`       | `TRUSTED_PROXIES`        | none (IPs or CIDR ranges, space or comma separated) |
| `-db-max-open-conns`, `-db-max-idle-conns`, `-db-max-idle-time` | | `25`, `25`, `15m` |
| `-version`               |                          | Prints the version and exits |

**Client IP and proxies.** The rate limiter counts requests per client IP. By default that is the
connection's address and `X-Forwarded-For` is ignored, so a client can't dodge the limit by sending
the header. Behind a reverse proxy or load balancer, list its address in `TRUSTED_PROXIES` (for
example `10.0.0.0/8`): the API then reads `X-Forwarded-For` from the right and takes the first
address that isn't a trusted proxy. Without it, every request would appear to come from the proxy.

**Security headers.** Every response carries `X-Content-Type-Options: nosniff`,
`X-Frame-Options: DENY`, `Referrer-Policy: no-referrer` and a `Content-Security-Policy` of
`default-src 'none'` (the API only serves JSON). `/docs` gets a policy that allows Swagger UI's own
scripts and styles, which the API serves itself. With `-env production`, `Strict-Transport-Security` is added too.

## Public demo

`deploy/` runs a permanent public demo on one server: the API, database, web app, admin
dashboard, a read-only demo account with devices streaming live, and HTTPS. See
[deploy/README.md](deploy/README.md).

## API

**Interactive docs:** with the API running, open http://localhost:4000/docs for Swagger UI. You
can sign in with **Authorize** and try every endpoint there. The OpenAPI 3 spec it renders is at
`/v1/openapi.yaml`, and you can import it into Postman or a client generator. The spec lives in
`internal/apidocs/openapi.yaml` and is embedded in the binary. Swagger UI 5.36.0 is embedded as well
(`internal/apidocs/swaggerui/`), so the page works offline. `TestOpenAPICoversRoutes` fails if a route in
`routes.go` has no entry in the spec, so add a new endpoint to both.

**Errors** carry an English message and a stable code:

```json
{"error": "invalid authentication credentials", "code": "invalid_credentials"}
```

Validation failures (422) map each field to its message under `error`, and to its code and the
figures in the message under `fields`, so clients can word them in their own language (the web
app does this in Arabic):

```json
{"error": {"title": "must not be more than 100 characters long"}, "code": "validation_failed",
 "fields": {"title": {"code": "too_long", "params": {"max": 100, "unit": "characters"}}}}
```

The codes are listed in `internal/validator/codes.go`. `TestEveryMessageHasACode` reads every
`Check`/`AddError` message in the code and fails if one has no code, so add a rule there with a new
message. Decimal values (money, rates) are JSON strings so no precision is lost.

**Signing in.** Authenticated routes take `Authorization: Bearer <token>`, or the browser session
cookie:
- Browsers (the web app and the admin dashboard) sign in with `"session": "cookie"`. The API then
  keeps the token in the httpOnly `rb_session` cookie, which page scripts can't read, and returns
  only its expiry. The cookie is `SameSite=Strict`, so the web app and the API must be on the same
  site (`localhost:3000` and `localhost:4000` are; so are `app.example.com` and `api.example.com`),
  and `Secure` outside development.
- Requests that change data with the cookie must come from an origin in `TRUSTED_CORS_ORIGINS`;
  others get 403.
- A cookie the API doesn't know (expired, signed out elsewhere) is cleared and treated as signed
  out, so it never blocks signing in. Signing out deletes the token and clears the cookie.
- The web app and the dashboard share the cookie: signing in or out of one does the same in the
  other in the same browser.

### Accounts

| Method | Path | Notes |
| ------ | ---- | ----- |
| POST | `/v1/users` | Sign up; emails an activation link to `FRONTEND_URL/activate?token=…` |
| PUT | `/v1/users/activated` | `{"token"}` activates the account |
| GET | `/v1/users/me` | The signed-in user, activated or not |
| PUT | `/v1/users/password` | `{"token","password"}` from a reset email; signs out every session |
| POST | `/v1/tokens/authentication` | `{"email","password"}` → 24-hour token; with `"session": "cookie"` the token goes in the session cookie instead |
| DELETE | `/v1/tokens/authentication` | Sign out (deletes the token used, clears the cookie) |
| POST | `/v1/tokens/activation` | `{"email"}` re-sends the activation email |
| POST | `/v1/tokens/password-reset` | `{"email"}` emails a reset link (45 minutes) |

The activation and reset endpoints answer the same way whether or not the email exists.

### Projects (activated users; each user sees only their own)

| Method | Path |
| ------ | ---- |
| GET, POST | `/v1/projects` |
| GET, PATCH, DELETE | `/v1/projects/:id` |

Fields: `title`, `site_type` (`residential`/`farm`), `monthly_bill`, `tariff_scheme_id` and/or
`flat_electricity_rate` (at least one), `latitude` + `longitude` (together), `daily_load_kwh`,
`system_kwp` (installed solar capacity, if any).
In a PATCH, `null` clears a field and a missing key leaves it unchanged. Send `version` to make
the update fail with 409 if someone else changed the project first.

### Tariff schemes

| Method | Path | Who |
| ------ | ---- | --- |
| GET | `/v1/tariff-schemes`, `/v1/tariff-schemes/:id` | activated users |
| POST, PATCH, DELETE | `/v1/tariff-schemes[/:id]` | `tariffs:write` |
| PUT | `/v1/tariff-schemes/:id/tiers` | `tariffs:write` |
| PUT | `/v1/tariff-schemes/:id/groups` | `tariffs:write`; `{"groups": []}` removes the groups |
| POST | `/v1/tariff-quote` | activated users: price months and turn bills back into kWh (below) |

A scheme prices a month in one of two ways:
- **Progressive tiers** (`tiers`): each band of the month's use is charged at its own rate. Tier 1
  starts at 0 kWh, each tier starts where the previous one ends, and only the last has
  `"to_kwh": null`.
- **Consumption groups** (`groups`), as Egypt's tariffs work since 2024: the month's total kWh
  picks a group, and the whole month is priced with that group's own tiers (starting from 0) plus
  its `monthly_fee`. Groups follow the same 0-to-open-ended rules as tiers. When a scheme has
  groups they take precedence over its tiers, and the savings report's tariff `type` is
  `grouped`.

Two optional charges apply on top of either way:
- `stamp_per_kwh`: a duty added to every kWh (EgyptERA's consumption stamp). Default 0.
- `zero_month_fee`: what a month with no consumption costs, instead of the first group's fee
  (EgyptERA's "zero and closed" fee). `null` for none; `PATCH` with `null` removes it.

A scheme without tiers or groups has no rates: projects can't be priced with it, and savings come back
with a warning instead of costs. `source` records where the rates come from. A scheme that a
project uses cannot be deleted (409).

**Official rates.** `POST /v1/admin/seed/tariffs` (or the admin dashboard's button) adds EgyptERA's
tariffs from https://egyptera.org/en/TarrifApril2026.aspx (`internal/data/tariffseed.go`):
residential (seven consumption groups, fees 1–40 EGP), commercial (five groups, fees 5–40 EGP)
and low-voltage irrigation (2.65 EGP/kWh, fee 4 EGP). The page gives no day, so
`effective_from` is 2026-04-01. Commercial pays the 3 pt/kWh consumption stamp (the page applies
it to "all consumers except residential and industrialists", for commercial and lighting
purposes); irrigation is left without it, because the page doesn't say whether it applies.
Residential and commercial have the 9 EGP fee for a month with zero consumption; the page lists
it for those two only. Not modelled: the 3 EGP yearly import stamp. Existing schemes with the same
title are skipped unless the body is `{"replace": true}`, which also resets the stamp and fee. Check the rates against the regulator
before relying on them.

### Devices and telemetry

| Method | Path | Notes |
| ------ | ---- | ----- |
| GET, POST | `/v1/projects/:id/devices` | POST `{"device_uid","name"}` returns `api_key` once |
| PATCH, DELETE | `/v1/projects/:id/devices/:device_id` | PATCH `{"name","is_active"}` |
| POST | `/v1/projects/:id/devices/:device_id/key` | New key; the old one stops working |
| POST | `/v1/telemetry` | Device upload, header `X-Device-Key` |
| GET | `/v1/projects/:id/telemetry?resolution=5min\|hour&from&to` | Chart buckets (RFC 3339 times) |
| GET | `/v1/projects/:id/telemetry/latest` | Newest reading per device |
| GET | `/v1/projects/:id/savings?from=YYYY-MM&to=YYYY-MM&tz=Africa/Cairo` | Monthly savings |
| GET | `/v1/projects/:id/health?days=7&tz=Africa/Cairo` | Panel health over the last 1–14 days |

A device uploads up to 500 readings at once. Each needs `recorded_at` (no more than 7 days old)
and at least one of `pv_power_watts`, `battery_soc_pct`, `battery_voltage_v`, `load_power_watts`
and `grid_power_watts` (positive when importing, negative when exporting). Re-sending a reading
with the same timestamp is ignored, so a device can safely retry.

**Battery capacity.** A hybrid inverter that knows its battery bank sends `battery_capacity_kwh`
(the usable capacity, above 0 and up to 2000) in its readings; most can read it from the battery's
BMS or from their own settings. It isn't stored with each reading: the device keeps the value
from the newest reading that had it (a late backfill doesn't overwrite a newer one), in
`battery_capacity_kwh` and `battery_capacity_reported_at` on the device. The latest reading then
gives `battery_stored_kwh`, the charge times that capacity, and the web app shows "6.1 of 10 kWh
stored". A site whose inverter doesn't report it shows the charge in % only. Sending it once a
day is enough; sending it in every reading is fine too.

The monitoring board on the inverter also sends `irradiance_wm2` (sunlight on the panel plane),
`panel_temp_c` and `strings` (each string's DC `voltage_v` and `current_a`). See
[docs/monitoring-board.md](docs/monitoring-board.md) for what it must measure, how to send it, and
how the health check uses it.

**Panel health** (`/health`, logic in `internal/health`):
- **With the board:** it rates performance against the measured sunlight, corrected for panel
  temperature, so clouds don't count as faults. It also compares the strings with each other to
  find dead, dirty, shaded and bypassed ones, and checks inverter efficiency and the sensors
  themselves.
- **Without the board:** it compares daily output with the PVGIS typical day. Weather can't be
  separated from a fault that way, so it only ever warns, never reports a problem.

The answer has an overall `status` (`good`, `watch`, `problem`, `not_enough_data`) and a list of
`findings`, each with a plain-language explanation and what to do.

Charts and savings read TimescaleDB continuous aggregates in real-time mode. Readings sent live
show up immediately. Late readings, such as a batch a device buffered while offline, fall into
a range that is already aggregated, so they appear only after the next refresh: within 5 minutes
on the 5-minute series, and within an hour on the hourly series and in savings.

```sh
curl -X POST localhost:4000/v1/telemetry \
  -H "X-Device-Key: rbd_..." -H "Content-Type: application/json" \
  -d '{"readings":[{"recorded_at":"2026-12-05T10:00:00Z","pv_power_watts":1520,"load_power_watts":980,"grid_power_watts":-540,"battery_soc_pct":76}]}'
```

**How savings are worked out.** For each calendar month, the hourly averages are summed into
kWh. "Cost without solar" prices the whole load under the project's tariff. "Cost with solar"
prices only the energy imported from the grid (both with the tariff's rule: flat, progressive
tiers, or consumption groups including the monthly fee). Savings is the difference. Exported energy is
reported but not credited. An hour with only some readings is extrapolated from the readings it
has. Values are `null` when a sensor is missing, never zero.

### Energy documents and metrics

`/v1/energy-documents[/:id]`: reading needs `edocs:read` (granted at sign-up); writing needs
`edocs:write`. `/debug/vars` (expvar metrics) needs `metrics:read`.

### Admin

The admin dashboard (`../RenewableBuddyAdmin`) uses these endpoints. All need `admin:access`.

| Method | Path | Notes |
| ------ | ---- | ----- |
| GET | `/v1/admin/stats` | Counts: users, sign-ups in 7 days, admins, projects, devices, devices online, readings in 24 hours, tariff schemes, projects with a monitoring board |
| GET | `/v1/admin/users?search=&page=&page_size=&sort=` | Users with their permissions and project count; `search` matches name or email |
| GET, PATCH, DELETE | `/v1/admin/users/:id` | PATCH `{"name","activated","version"}`; DELETE removes the user with their projects and readings |
| PUT | `/v1/admin/users/:id/permissions` | `{"permissions": [...]}` replaces the user's permissions |
| GET | `/v1/admin/permissions` | Every permission code, and `admin_set`, what "make admin" grants |
| GET | `/v1/admin/projects?search=&owner_id=&page=` | Every user's projects with owner, tariff, device count and last reading; `search` matches title or owner email |
| DELETE | `/v1/admin/projects/:id` | Deletes any project |
| POST | `/v1/admin/seed/tariffs` | `{"replace": false}` adds the official tariffs (see above); returns created, updated and skipped titles |

An admin can't deactivate or delete their own account, or remove their own `admin:access`.
`/v1/users/me` returns the user and their `permissions`, which the dashboard uses to decide
whether to let someone in (the API checks again on every request).

To make the first admin, run `make admin email=you@example.com` (or `make admin/local`), which
runs `scripts/grant-admin.sql`. The demo account (`go run ./cmd/simulator -demo`) is an admin in
development.

## Device simulator

`cmd/simulator` plays the part of on-site inverters and meters, so the whole telemetry path can be
tested without hardware. Its readings are physically consistent. Solar output runs from the site's
real sunrise to sunset. On a sunny day it adds up to PVGIS's typical day for that month:
daily kWh per kWp × system size × panel health. The battery charges from surplus and discharges
into the load, and the grid covers the rest.

The simulator gets the PVGIS figures through `/v1/solar-estimate`, so it also exercises that
endpoint and its cache. If PVGIS is unavailable it falls back to 5 kWh per kWp per day, says so, and
skips the checks that compare output with PVGIS.

### Test every scenario

With the Docker stack running:

```sh
make sim                       # every scenario (about a minute)
make sim scenario=device-auth  # one scenario; comma-separate several
make sim/list                  # what each scenario covers
```

The scenarios cover clear, cloudy and sunless days, heavy export, sites without a battery or a grid
meter, two devices on one site, sparse readings, a week of history across a month boundary, a device
that backfills after going offline, live streaming, retries and duplicates, every kind of invalid
upload, device-key handling, tiered and tier-less tariffs, and a grouped tariff with monthly fees
(`grouped-tariff`, which checks the savings against Egypt's residential groups). Three scenarios cover the solar
estimate:

- `solar-estimate` checks the endpoint: the values, caching and the locations it refuses.
- `expected-output` uploads yesterday as a whole sunny day from healthy panels. It then checks that
  the API's hourly data comes to within 3% of PVGIS's expectation.
- `degraded-panels` does the same at 70% health. The output must fall below the 80% at which the
  web app warns.

Four scenarios play the monitoring board, with sunlight, panel temperature and per-string voltage and
current that follow the same physics:

- `board-uploads` checks its upload format and validation.
- `board-healthy` must come out healthy at the simulated 95% performance and 96.5% inverter efficiency.
- `board-cloudy` makes sure cloudy days aren't reported as faults.
- `board-faults` injects a dead string, an afternoon-shaded string, a weak string, bypassed panels,
  dust, heavy dirt, a dirty sensor and a struggling inverter. Each must be found, with the right
  string named.

In device mode, `-board-strings 3` adds the board's readings for three strings, and `-dead-string 2`
makes one of them dead.

Each scenario creates a `Sim: <scenario>` project in Cairo with the installed size set, and uploads
generated readings. It then checks the
5-minute and hourly charts, the latest readings and the monthly savings against values it computes
independently from the same readings. A failed check prints the first difference, and the command
exits with status 1.

On first run the simulator creates its own account, `sim@renewablebuddy.test` /
`Sim-runner-2026`, activating it through Mailpit. Sign in as that account to look at the scenario
projects in the web app. Each run replaces the previous run's projects, and `-keep=false` deletes
them at the end.

The simulator also connects directly to the **development** database (`-db`; by default the
compose database on port 5433). It uses the connection for two things:

- To refresh the TimescaleDB aggregates straight after each upload, so checks on backfilled
  readings don't wait for the refresh policies.
- To grant itself `tariffs:write` for the tariff scenarios.

With `-db none` it uses only the API. Checks on backfilled readings then wait for the policies (up to
an hour for the hourly view; see `-wait`), and the tariff scenarios are skipped unless the account
already has `tariffs:write`. Never point `-db` at production.

The simulator's addresses and account can also come from environment variables: `SIM_API_URL`,
`SIM_WEB_URL`, `SIM_MAILPIT_URL`, `SIM_DB_DSN`, `SIM_EMAIL` and `SIM_PASSWORD`. Other useful
flags are `-seed` (same seed, same readings), `-tz` (site time zone, default `Africa/Cairo`) and
`-wait`.

### Drive one real device

To watch the web app update live, register a device on a project in the web app and stream readings
to it with the key it shows:

```sh
go run ./cmd/simulator -key rbd_... -backfill 24h -interval 10s
go run ./cmd/simulator -key rbd_... -weather cloudy -battery 0 -kwp 6
go run ./cmd/simulator -key rbd_... -backfill 72h -health 0.7   # dusty panels
```

Set `-kwp`, and `-lat`/`-lon`, to match the project, so the output lines up with what the web
app expects. Device mode asks PVGIS directly, because it has no account. `-health` scales the output,
for example 0.7 for dusty or faulty panels. `-backfill` first uploads that much history, up to 7 days. The command then sends a reading every
`-interval` until Ctrl-C, or until `-count` readings have been sent. Run with `-h` for every flag.

### Expected solar output

| Method | Path | |
| ------ | ---- | - |
| GET | `/v1/solar-estimate?latitude=30.04&longitude=31.24` | Activated users |

This returns what a 1 kWp system would produce at the location in a typical year: per month and
for the whole year, after 14% system losses, with panels at the optimal tilt and direction. Scale
the kWh figures by the system size. The data comes from [PVGIS](https://re.jrc.ec.europa.eu/pvg_tools/),
the European Commission's free photovoltaic calculator, which uses satellite irradiance for
2005–2023 (PVGIS-SARAH3: Europe, Africa and most of Asia).

Locations are rounded to 0.01° (about 1 km). Each one is fetched from PVGIS once and cached in
`solar_estimates` for a year. A location PVGIS refuses, such as one at sea, returns 422 with its
reason. If PVGIS can't be reached the endpoint returns 503, and the web app falls back to a rule of
thumb and says so.

**Quotes.** `POST /v1/tariff-quote` prices months with the API's rules, so clients don't repeat
them: give one tariff (`scheme_id`, unsaved rates as `scheme`, or `flat_rate`), and `kwh` (monthly
totals to price) and/or `bills` (monthly bills to turn into kWh), at most 50 of each. Each quote
says which group priced the month and whether the zero-consumption fee applied. The web app uses
it for the kWh behind a project's bill; the admin dashboard for its bill previews.

### Six months of history (home and farm)

```sh
go run ./cmd/simulator -history            # -months 6 by default
```

This fills `history@renewablebuddy.test` / `History-solar-2026` with two hypothetical sites and
six full months of readings every 15 minutes, plus the current month so far, then prints each
site's monthly savings:
- **Family home, New Cairo:** 5 kWp, a 10 kWh battery, the official residential tariff, a
  household load with summer air conditioning (heavy June–September, gone by November) and a
  winter water heater.
- **Olive farm, Minya:** 12 kWp, no battery, the official irrigation tariff, a 5.5 kW borehole
  pump that runs from 07:00 on watering days, more days and longer runs in summer.

Solar output follows each site's PVGIS typical month; the weather is drawn per day from each
month's share of cloudy days in the Nile valley. The API only accepts readings up to 7 days old,
so this mode writes them straight into the development database (`-db`) and builds the hourly
aggregate at once. The raw rows then age out after 30 days like real ones; the charts and savings
read the aggregate, which keeps them. Re-running it replaces the account's projects.

### Demo account

```sh
go run ./cmd/simulator -demo
```

This fills `demo@renewablebuddy.test` / `Demo-solar-2026` (created and activated on first run)
with seven example projects covering every state of the web app:
- the official residential tariff (seeded through the admin API) and a flat rate, a farm;
- two sites with a monitoring board: one with dust and a shaded string, one with a dead string;
- under-performing panels without a board;
- a planned site with no devices, and one with no location.

Each site with a device gets the last week through the API, and the six full months before it
(`-months`) written straight into the development database, so the savings chart and totals cover
real months. Without the database (`-db none`) only the last week is there.

It then keeps two of the devices streaming live until Ctrl-C (`-demo-live=false` stops after
seeding). Re-running it replaces the account's projects. The demo account is also given admin
access, so it can sign in to the admin dashboard.

## Migrations

`000001`–`000006` create the base schema. `000007` brings projects, devices and the
telemetry aggregates up to date with the code. `000008` adds the permissions above. `000009` adds
`projects.system_kwp` and the PVGIS cache. `000010` adds the board's fields to `telemetry_logs` and
the `string_readings` hypertable. `000011` adds tariff consumption groups (`tariff_groups`,
`tariff_group_tiers`), `tariff_schemes.source` and the `admin:access` permission. `000012` adds
`tariff_schemes.stamp_per_kwh` and `zero_month_fee`. A database
already at version 6 only needs `migrate up`.

## License

[MIT](LICENSE)
