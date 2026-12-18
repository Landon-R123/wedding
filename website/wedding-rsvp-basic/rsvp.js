/*
 * Wedding RSVP browser connector.
 * Configure window.RSVP_CONFIG.API_BASE in index.html before this script runs.
 * An empty API_BASE uses the website's own origin; otherwise use the Go API's HTTPS origin.
 * Guest details are sent only in the POST body and are never saved in browser storage.
 */
(function (root) {
  'use strict';

  function apiConfig(config, pageOrigin) {
    var raw = config && typeof config.API_BASE === 'string' ? config.API_BASE.trim() : '';
    var url;
    try {
      url = new root.URL(raw || pageOrigin, pageOrigin);
    } catch (error) {
      return { ready: false, base: '' };
    }

    if (url.username || url.password || url.search || url.hash || (raw && url.pathname !== '/')) {
      return { ready: false, base: '' };
    }
    if (url.hostname.toLowerCase() === 'your-go-service.example') {
      return { ready: false, base: '' };
    }
    var localHost = ['localhost', '127.0.0.1', '[::1]', '::1'].indexOf(url.hostname.toLowerCase()) !== -1;
    if (url.protocol !== 'https:' && !(url.protocol === 'http:' && localHost)) {
      return { ready: false, base: '' };
    }
    return { ready: true, base: url.origin };
  }

  function buildPayload(values) {
    var name = typeof values.name === 'string' ? values.name.trim() : '';
    var contact = typeof values.contact === 'string' ? values.contact.trim() : '';
    if (!name) throw new Error('Please enter your name.');
    if (!contact) throw new Error('Please enter your email address.');
    if (!/^[^\s@]+@[^\s@]+(?:\.[^\s@]+)+$/.test(contact)) {
      throw new Error('Please enter a valid email address.');
    }
    if (values.attendance !== 'yes' && values.attendance !== 'no') {
      throw new Error('Please choose whether you can attend.');
    }

    var attending = values.attendance === 'yes';
    var guestCount = attending ? Number(values.guest_count) : 0;
    if (attending && (!Number.isInteger(guestCount) || guestCount < 1 || guestCount > 20)) {
      throw new Error('Please choose a valid number of guests.');
    }
    var additionalGuests = attending && typeof values.additional_guests === 'string' ? values.additional_guests.trim() : '';
    if (attending && guestCount > 1 && !additionalGuests) {
      throw new Error('Please list the names of your additional guests.');
    }

    return {
      name: name,
      contact: contact,
      attending: attending,
      guest_count: guestCount,
      additional_guests: additionalGuests,
      notes: typeof values.notes === 'string' ? values.notes.trim() : ''
    };
  }

  function selectedValue(form, selector) {
    var field = form.querySelector(selector);
    return field ? field.value : '';
  }

  function init(win, doc) {
    var form = doc.querySelector('.rsvp-form');
    if (!form) return;

    var status = form.querySelector('#form-status');
    var button = form.querySelector('button[type="submit"]');
    var count = form.querySelector('[name="guest_count"]');
    var additionalGuestNames = form.querySelector('[name="additional_guests"]');
    var additionalGuestRequiredMark = form.querySelector('[data-additional-guest-required-mark]');
    var detailGroups = form.querySelectorAll('[data-attendance-details]');
    var config = apiConfig(win.RSVP_CONFIG || {}, win.location.origin);
    var complete = false;

    button.disabled = !config.ready;
    if (!config.ready && status) {
      status.textContent = 'RSVP submissions will be available once the Go API address is configured.';
    } else if (status) {
      status.textContent = 'Your RSVP will be sent securely to the wedding RSVP service.';
    }

    function updateAttendanceFields() {
      var selected = form.querySelector('input[name="attendance"]:checked');
      var attending = !!selected && selected.value === 'yes';
      Array.prototype.forEach.call(detailGroups, function (group) {
        group.hidden = !attending;
        Array.prototype.forEach.call(group.querySelectorAll('input, select, textarea'), function (field) {
          field.disabled = !attending;
        });
      });
      if (count) {
        count.required = attending;
        if (!attending) count.value = '';
      }
      var countValue = count ? Number(count.value) : 0;
      var requiresAdditionalNames = attending && Number.isInteger(countValue) && countValue > 1;
      if (additionalGuestNames) additionalGuestNames.required = requiresAdditionalNames;
      if (additionalGuestRequiredMark) additionalGuestRequiredMark.hidden = !requiresAdditionalNames;
    }

    if (count) count.addEventListener('change', updateAttendanceFields);
    Array.prototype.forEach.call(form.querySelectorAll('input[name="attendance"]'), function (radio) {
      radio.addEventListener('change', updateAttendanceFields);
    });
    updateAttendanceFields();

    form.addEventListener('submit', function (event) {
      event.preventDefault();
      if (!config.ready || complete) {
        if (status) status.textContent = 'RSVP submissions are not available yet. Please try again later.';
        return;
      }
      if (!form.reportValidity()) return;

      var payload;
      try {
        payload = buildPayload({
          name: selectedValue(form, '[name="name"]'),
          contact: selectedValue(form, '[name="contact"]'),
          attendance: selectedValue(form, 'input[name="attendance"]:checked'),
          guest_count: selectedValue(form, '[name="guest_count"]'),
          additional_guests: selectedValue(form, '[name="additional_guests"]'),
          notes: selectedValue(form, '[name="notes"]')
        });
      } catch (error) {
        if (status) status.textContent = error.message;
        return;
      }

      button.disabled = true;
      if (status) status.textContent = 'Sending your RSVP…';

      win.fetch(config.base + '/api/rsvp', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(payload),
        credentials: 'omit',
        cache: 'no-store'
      }).then(function (response) {
        if (response.ok) return null;
        return response.json().catch(function () { return {}; }).then(function (body) {
          throw new Error(body && typeof body.error === 'string' ? body.error : 'We could not save your RSVP. Please try again.');
        });
      }).then(function () {
        if (complete) return;
        complete = true;
        form.reset();
        updateAttendanceFields();
        button.disabled = true;
        if (status) status.textContent = 'Your RSVP has been received. Thank you!';
      }).catch(function (error) {
        button.disabled = false;
        if (status) status.textContent = error && error.message ? error.message : 'We could not reach the RSVP service. Please try again.';
      });
    });
  }

  var api = { apiConfig: apiConfig, buildPayload: buildPayload, init: init };
  if (typeof module !== 'undefined' && module.exports) module.exports = api;
  if (root && root.document) init(root, root.document);
})(typeof window !== 'undefined' ? window : globalThis);
