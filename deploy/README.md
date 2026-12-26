# Public demo deployment

Everything for a permanent, public Renewable Buddy demo on one small server:

| Address | What |
| ------- | ---- |
| `https://APP_DOMAIN` | The web app, with a **Try the live demo** button on the sign-in page |
| `https://APP_DOMAIN/docs` | The API docs (Swagger UI) |
| `https://ADMIN_DOMAIN` | The admin dashboard (for your own admin account) |

The demo account is **read-only**: visitors can open every page, but the API refuses any change
(`403 read_only_account`). A simulator rebuilds it with example homes and farms and months of
history each time it starts, then streams two devices live, around the clock.

Each site serves its app and the API (`/v1`, `/docs`) on the same address, so the sign-in cookie
stays on one site. Caddy gets and renews the HTTPS certificates.

## 1. A server and two addresses

- A Linux server with **4 GB of memory** or more (building the two Next.js apps needs it), e.g.
  Hetzner CX22 or a DigitalOcean 4 GB droplet, Ubuntu 24.04. Allow ports 22, 80 and 443.
- Two DNS **A records** pointing at the server's IP address, e.g. `demo.example.com` and
  `admin.example.com`. Wait until they resolve (`ping demo.example.com`).

## 2. Install Docker and get the code

```sh
curl -fsSL https://get.docker.com | sh

mkdir -p /opt/renewablebuddy && cd /opt/renewablebuddy
git clone https://github.com/TarekDTM/RenewableBuddyServer.git
git clone https://github.com/TarekDTM/RenewablyBuddyWeb.git
git clone https://github.com/TarekDTM/RenewableBuddyAdmin.git
```

## 3. Configure

```sh
cd RenewableBuddyServer/deploy
cp .env.example .env
sed -i "s/^DB_PASSWORD=.*/DB_PASSWORD=$(openssl rand -hex 24)/" .env
nano .env   # set APP_DOMAIN and ADMIN_DOMAIN; change DEMO_EMAIL/DEMO_PASSWORD if you like
```

`.env` holds the database password: keep it on the server, never commit it.

## 4. Start

```sh
docker compose up -d --build
```

The first build takes about 10 minutes. Then the simulator needs a few more minutes to write the
demo's history. Follow it with:

```sh
docker compose logs -f simulator   # "Demo account ready", then "Streaming 2 devices live"
```

Open `https://APP_DOMAIN` and choose **Open the demo**.

## Your own admin account

Sign up on `https://APP_DOMAIN`. Without SMTP settings the activation email stays inside the
server, so activate and make yourself an admin from the database:

```sh
docker compose exec db psql -U renewablebuddy -d renewablebuddy \
  -v email=you@example.com -f /dev/stdin < ../scripts/grant-admin.sql
```

Then sign in on `https://ADMIN_DOMAIN`.

## Updating

```sh
cd /opt/renewablebuddy
for r in RenewableBuddyServer RenewablyBuddyWeb RenewableBuddyAdmin; do git -C $r pull; done
cd RenewableBuddyServer/deploy && docker compose up -d --build
```

Migrations run on every start. The simulator rebuilds the demo account when it restarts.

## Handy commands

```sh
docker compose ps                      # what is running
docker compose logs -f api             # API logs (JSON)
docker compose restart simulator       # rebuild the demo data
docker compose down                    # stop everything (the data is kept)
```

## Notes

- **Email.** With `SMTP_*` empty, emails go to an internal Mailpit that nobody outside can read, so
  visitors who sign up can't activate their account. The demo account needs no email. Fill in
  `SMTP_*` (e.g. the Mailtrap or SendGrid SMTP details) to let visitors sign up for real.
- **Rate limiting** is per visitor IP: Caddy passes it on, and the API trusts it only from the
  Docker network (`TRUSTED_PROXIES`).
- **Backups.** The database is the `renewablebuddy-demo_db-data` volume. For a demo, losing it
  only means the simulator writes the history again.
