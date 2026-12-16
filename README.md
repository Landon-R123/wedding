# Wedding RSVP Go backend

A Go HTTP server for collecting wedding RSVPs, counting site visits, and showing a private admin dashboard. The repository also includes the guest-site source and an updated ZIP with the browser form connector. The API is not deployed; the send button remains disabled until its real HTTPS address is configured. The server uses SQLite and Argon2id password hashing.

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

The server listens on `:8080` by default. Open `http://localhost:8080/admin` to log in. The initial password must be at least 12 characters and is required only when creating the first admin record. It is stored as an Argon2id hash; after that, the database is authoritative. The dashboard supports changing the password.

## Hosting

GitHub can store this source and run tests, but GitHub Pages cannot run the Go server or preserve its SQLite database. Deploy this directory to a Go-capable host that supports a long-running HTTP process and a durable writable volume. Configure:

- `ADMIN_INITIAL_PASSWORD` — a private initial password (at least 12 characters), only needed to initialize a fresh database.
- `DB_PATH` — a path on a durable volume.
- `COOKIE_SECURE=true` — use HTTPS in production.
- `ALLOWED_ORIGINS` — exact HTTPS website origins, comma-separated if needed, with no paths and no wildcard, e.g. `https://your-site.example`.

Use HTTPS, restrict and privately back up the SQLite file, and apply request-rate limits at the reverse proxy or host. Behind a proxy, configure it so the server receives the real client address; the app does not trust `X-Forwarded-For`.

## Guest website

The editable guest-page source is in `website/`. The updated `RSVP for wedding   (3).zip` contains the same connected form and its JavaScript client. Before use, replace the example `API_BASE` in `website/wedding-rsvp-basic/index.html` with the deployed Go service's HTTPS origin; the example address intentionally leaves the form disabled. Set `ALLOWED_ORIGINS` on the Go host to the exact HTTPS origin of the website. Setup details and front-end tests are in [`frontend/README.md`](frontend/README.md).

The static website and Go API are separate pieces: hosting the ZIP or using GitHub Pages will not run the Go server or retain RSVP records. Do not invite guests to submit until the API is hosted and reachable.

## API and dashboard

`POST /api/rsvp` accepts JSON:

```json
{"name":"Guest name","contact":"email or phone","attending":true,"guest_count":2,"additional_guests":"Other guest","notes":"Optional"}
```

Guest count must be 1–20 when attending, and exactly zero for a decline. Name and contact are required. Success returns HTTP 201.

`POST /api/visit` accepts `{ "visitor_id": "<random opaque 16–128 character ID>" }`. The browser should generate and retain a random ID in local storage; do not use names, email, phone, or IP address for this. Unique-browser totals are approximate and page views count accepted requests. No RSVP data is stored in browser local storage.

`GET /admin` shows all responses and totals: responses, acceptances, declines, total guests attending, approximate unique browsers, and page views. It includes password change and logout. Login is `POST /admin/login` with a form field named `password`. Password changes require the current password and a new password of at least 12 characters; they invalidate all sessions. Admin responses use `Cache-Control: no-store`.

## Operational limits

Sessions and login throttling are held in process memory, so a restart signs the admin out and resets throttling counters. SQLite is intended for a modest, single-instance wedding workload. Use a persistent volume; a temporary filesystem can lose responses.
