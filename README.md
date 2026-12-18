# Wedding RSVP Go backend

A Go HTTP server for collecting wedding RSVPs, counting site visits, and showing a private admin dashboard. The repository also includes the guest-site source and an updated ZIP with the browser form connector. The API is not deployed; the send button remains disabled until its real HTTPS address is configured. The server uses SQLite locally by default, supports PostgreSQL through `database/sql` and pgx/v5, and uses Argon2id password hashing.

## Run locally

From this directory:

```sh
go test ./...
mkdir -p data
chmod 700 data
export ADMIN_INITIAL_PASSWORD='choose-your-own-long-password'
export DB_PATH="$PWD/data/wedding.sqlite"
export COOKIE_SECURE=false  # local HTTP only; use true with HTTPS
go run .
```

The server listens on `:8080` by default. `ADDR` takes precedence when set; otherwise a numeric `PORT` (as supplied by hosts such as Koyeb) is used. Open `http://localhost:8080/admin` to log in. The initial password must be at least 12 characters and is required only when creating the first admin record. It is stored as an Argon2id hash; after that, the database is authoritative. The dashboard supports changing the password and removing a single RSVP submission with an explicit confirmation step; deleting one duplicate leaves the guest’s other submissions intact.

## Hosting

GitHub can store this source and run tests, but GitHub Pages cannot run the Go server or preserve its SQLite database. Deploy this directory to a Go-capable host that supports a long-running HTTP process and a durable writable volume. Configure:

- `ADMIN_INITIAL_PASSWORD` — a private initial password (at least 12 characters), only needed to initialize a fresh database.
- `DB_PATH` — a path on a durable volume.
- `COOKIE_SECURE=true` — use HTTPS in production.
- `ALLOWED_ORIGINS` — exact HTTPS website origins, comma-separated if needed, with no paths and no wildcard, e.g. `https://your-site.example`.

Use HTTPS, restrict and privately back up the SQLite file, and apply request-rate limits at the reverse proxy or host. Behind a proxy, configure it so the server receives the real client address; the app does not trust `X-Forwarded-For`.

### PostgreSQL (including a Reverhost PostgreSQL service)

For a PostgreSQL service, set these private host environment variables:

- `DB_DRIVER=postgres`
- `DATABASE_URL` — the provider-issued PostgreSQL connection URL; never commit or log it.
- `ADMIN_INITIAL_PASSWORD` — required only when the database has no admin row.
- `COOKIE_SECURE=true` and `ALLOWED_ORIGINS` as described above.

The application uses pgx/v5 through `database/sql`, accepts the host-provided `PORT` (with `ADDR` taking precedence), runs one schema statement at a time, creates an identity-generated RSVP ID column, and converts application `?` parameters to PostgreSQL `$1`, `$2`, etc. The PostgreSQL schema preserves the existing admin password hash, RSVP records, browser visit counters, and password/session behavior. `GET /healthz` performs a database-backed readiness check and returns only generic status.

This checkout does not sign in to Reverhost, verify an account or plan, provision a database, deploy the API, or publish the guest website. Reverhost’s public site returned HTTP 403 to this sandbox, so no claim about free/no-card limits is independently verified here; confirm current pricing, connection requirements, TLS behavior, and backup/retention policy in Reverhost’s official dashboard/docs before provisioning. The guest site remains unpublished and its RSVP button remains disabled until you deliberately configure a real HTTPS API origin.

### Optional Turso remote database

The default `DB_DRIVER=sqlite` uses the local `DB_PATH` file. Existing Turso support remains available with either `DB_DRIVER=tursogo-serverless` or `DB_DRIVER=libsql`; set `TURSO_DATABASE_URL` and `TURSO_AUTH_TOKEN` as private host secrets. Do not put tokens in source, URLs committed to files, logs, or the guest website. Remote schema setup runs one statement at a time and `GET /healthz` returns only generic status.

## Guest website

The editable guest-page source is in `website/`. The updated `RSVP for wedding   (3).zip` contains the same connected form and its JavaScript client. The form is configured for the Reverhost API at `https://wedding-rsvp-api-4f44b661.reverhost.com`. The guest-facing site remains unpublished. The planned site URL is `https://landon-r123.github.io/wedding/`; its GitHub Pages origin is `https://landon-r123.github.io`. Set `ALLOWED_ORIGINS` on the Go host to the exact HTTPS origin of the website. Setup details and front-end tests are in [`frontend/README.md`](frontend/README.md).

The static website and Go API are separate pieces: hosting the ZIP or using GitHub Pages will not run the Go server or retain RSVP records. Do not invite guests to submit until the API is hosted and reachable.

## API and dashboard

`POST /api/rsvp` accepts JSON:

```json
{"name":"Guest name","contact":"email or phone","attending":true,"guest_count":2,"additional_guests":"Other guest","notes":"Optional"}
```

Guest count must be 1–20 when attending, and exactly zero for a decline. Name and contact are required. Success returns HTTP 201.

`POST /api/visit` accepts `{ "visitor_id": "<random opaque 16–128 character ID>" }`. The browser should generate and retain a random ID in local storage; do not use names, email, phone, or IP address for this. Unique-browser totals are approximate and page views count accepted requests. No RSVP data is stored in browser local storage.

`GET /admin` shows all responses and totals: responses, acceptances, declines, total guests attending, approximate unique browsers, and page views. It includes password change, logout, and confirmed deletion of individual RSVP submissions. Delete a duplicate using the action on that row; only that one response is removed. Login is `POST /admin/login` with a form field named `password`. Password changes require the current password and a new password of at least 12 characters; they invalidate all sessions. Admin responses use `Cache-Control: no-store`.

## Operational limits

Sessions and login throttling are held in process memory, so a restart signs the admin out and resets throttling counters. The throttle keys on the TCP peer address and deliberately does not trust `X-Forwarded-For`; if a reverse proxy presents one shared address, repeated failed logins can throttle every admin behind that proxy. Configure the host/proxy to provide an appropriate client-IP policy and add proxy-level rate limits rather than changing this application to trust spoofable headers. SQLite is intended for a modest, single-instance wedding workload. PostgreSQL is the recommended stateless-host option. Use provider backups where available; a temporary filesystem can lose SQLite responses.
