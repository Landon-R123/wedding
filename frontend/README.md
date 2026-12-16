# Wedding RSVP website connector

The editable guest-site source is in `website/`; the updated download package is `RSVP for wedding   (3).zip`. The RSVP form is wired to the Go backend's `POST /api/rsvp` endpoint by `website/wedding-rsvp-basic/rsvp.js`.

## Configure the service address

In `website/wedding-rsvp-basic/index.html`, replace the example API address with the HTTPS origin of the deployed Go service:

```html
window.RSVP_CONFIG = { API_BASE: 'https://your-real-api-host.example' };
```

Use only the origin—no path. The example `your-go-service.example` address deliberately keeps the send button disabled. Set `API_BASE: ''` only if the website and API are served from the same origin. For local development, `http://localhost:8080` is allowed.

On the Go host, set `ALLOWED_ORIGINS` to the exact HTTPS origin serving the wedding website, without a path or wildcard. The backend must be reachable over HTTPS before guests use the form. Hosting the static site alone (including on GitHub Pages) does not run the Go API or store RSVP responses.

## Form behavior

The form sends `name`, `contact`, `attending`, `guest_count`, `additional_guests`, and `notes` as JSON. Acceptances include the respondent in the guest count; declines send `attending: false`, `guest_count: 0`, and an empty `additional_guests`. The form disables guest details when someone declines, displays success only after an HTTP success response, and shows API/network errors in the status message. Guest data is sent in the request body and is not saved in browser storage.

## Test

From the repository root:

```sh
node frontend/test-rsvp.js
node --check website/wedding-rsvp-basic/rsvp.js
```

The tests check API URL rules, request-payload normalization, validation, and the page's script/form hooks without contacting a live service.