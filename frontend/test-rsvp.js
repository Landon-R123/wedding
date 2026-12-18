const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const { apiConfig, buildPayload, init } = require('../website/wedding-rsvp-basic/rsvp.js');

const siteOrigin = 'https://wedding.example.org';

assert.deepEqual(apiConfig({ API_BASE: 'https://api.wedding.example.org/' }, siteOrigin), {
  ready: true,
  base: 'https://api.wedding.example.org'
});
assert.deepEqual(apiConfig({ API_BASE: '' }, siteOrigin), { ready: true, base: siteOrigin });
assert.equal(apiConfig({ API_BASE: 'https://your-go-service.example' }, siteOrigin).ready, false);
assert.equal(apiConfig({ API_BASE: 'https://api.wedding.example.org/v1' }, siteOrigin).ready, false);
assert.equal(apiConfig({ API_BASE: 'http://api.wedding.example.org' }, siteOrigin).ready, false);
assert.equal(apiConfig({ API_BASE: 'http://localhost:8080' }, siteOrigin).ready, true);

assert.deepEqual(buildPayload({
  name: '  Guest Name  ',
  contact: ' guest@example.org ',
  attendance: 'yes',
  guest_count: '2',
  additional_guests: '  Other Guest  ',
  notes: '  Dietary note  '
}), {
  name: 'Guest Name',
  contact: 'guest@example.org',
  attending: true,
  guest_count: 2,
  additional_guests: 'Other Guest',
  notes: 'Dietary note'
});

assert.deepEqual(buildPayload({
  name: 'Guest Name',
  contact: 'guest@example.org',
  attendance: 'yes',
  guest_count: '1',
  additional_guests: '',
  notes: ''
}), {
  name: 'Guest Name',
  contact: 'guest@example.org',
  attending: true,
  guest_count: 1,
  additional_guests: '',
  notes: ''
});

assert.deepEqual(buildPayload({
  name: 'Guest Name',
  contact: 'guest@example.org',
  attendance: 'no',
  guest_count: '10',
  additional_guests: 'Should be omitted',
  notes: ''
}), {
  name: 'Guest Name',
  contact: 'guest@example.org',
  attending: false,
  guest_count: 0,
  additional_guests: '',
  notes: ''
});

for (const input of [
  { name: '', contact: 'x', attendance: 'yes', guest_count: '1' },
  { name: 'x', contact: ' ', attendance: 'yes', guest_count: '1' },
  { name: 'x', contact: '555-0100', attendance: 'no' },
  { name: 'x', contact: 'not-an-email', attendance: 'no' },
  { name: 'x', contact: 'guest@', attendance: 'no' },
  { name: 'x', contact: 'y', attendance: '', guest_count: '1' },
  { name: 'x', contact: 'y', attendance: 'yes', guest_count: '0' },
  { name: 'x', contact: 'y', attendance: 'yes', guest_count: '21' },
  { name: 'x', contact: 'y', attendance: 'yes', guest_count: '2', additional_guests: '' },
  { name: 'x', contact: 'y', attendance: 'yes', guest_count: '2', additional_guests: '   ' }
]) {
  assert.throws(() => buildPayload(input), Error);
}

function makeForm() {
  const status = { textContent: '' };
  const button = { disabled: true };
  const fields = {
    name: { value: '  Guest Name  ', disabled: false },
    contact: { value: ' guest@example.org ', disabled: false },
    guest_count: {
      value: '2',
      disabled: false,
      required: false,
      addEventListener(name, handler) { if (name === 'change') this.changeHandler = handler; }
    },
    additional_guests: { value: ' Other Guest ', disabled: false, required: false },
    notes: { value: ' Dietary note ', disabled: false }
  };
  const requiredMark = { hidden: true };
  const yes = { value: 'yes', checked: true, addEventListener(name, handler) { if (name === 'change') this.changeHandler = handler; } };
  const no = { value: 'no', checked: false, addEventListener(name, handler) { if (name === 'change') this.changeHandler = handler; } };
  const radios = [yes, no];
  const groups = [
    { hidden: false, querySelectorAll() { return [fields.guest_count]; } },
    { hidden: false, querySelectorAll() { return [fields.additional_guests]; } }
  ];
  const listeners = {};
  const form = {
    querySelector(selector) {
      if (selector === '#form-status') return status;
      if (selector === 'button[type="submit"]') return button;
      if (selector === '[data-additional-guest-required-mark]') return requiredMark;
      if (selector === '[name="name"]') return fields.name;
      if (selector === '[name="contact"]') return fields.contact;
      if (selector === '[name="guest_count"]') return fields.guest_count;
      if (selector === '[name="additional_guests"]') return fields.additional_guests;
      if (selector === '[name="notes"]') return fields.notes;
      if (selector === 'input[name="attendance"]:checked') return radios.find((radio) => radio.checked) || null;
      return null;
    },
    querySelectorAll(selector) {
      if (selector === '[data-attendance-details]') return groups;
      if (selector === 'input[name="attendance"]') return radios;
      return [];
    },
    addEventListener(name, handler) { listeners[name] = handler; },
    reportValidity() { return true; },
    reset() {
      yes.checked = false;
      no.checked = false;
      Object.values(fields).forEach((field) => { field.value = ''; });
    }
  };
  return { form, status, button, fields, groups, listeners, requiredMark, yes, no };
}

async function run() {
  const html = fs.readFileSync(path.join(__dirname, '../website/wedding-rsvp-basic/index.html'), 'utf8');
  assert.match(html, /<script src="\.\/rsvp\.js" defer><\/script>/);
  assert.match(html, /name="additional_guests"/);
  assert.match(html, /required for parties of 2\+/i);
  assert.doesNotMatch(html, /Additional guest names <small>\(optional\)<\/small>/);
  assert.match(html, /<label for="guest-contact">Email <em aria-hidden="true">\*<\/em><\/label>/);
  assert.match(html, /id="guest-contact" name="contact" type="email" autocomplete="email" maxlength="240" placeholder="Email address" required/);
  assert.doesNotMatch(html, /Email or phone|How can we reach you\?/);
  assert.match(html, /name="notes"/);
  assert.match(html, /name="attendance" value="yes"/);
  assert.match(html, /type="submit" class="submit-button" disabled/);
  assert.doesNotMatch(html, /RSVP SUBMISSIONS NOT CONNECTED/);

  const fake = makeForm();
  const submitted = [];
  const win = {
    URL,
    RSVP_CONFIG: { API_BASE: 'https://api.wedding.example.org' },
    location: { origin: siteOrigin },
    fetch(url, options) {
      submitted.push({ url, options });
      return Promise.resolve({ ok: true });
    }
  };
  init(win, { querySelector() { return fake.form; } });
  assert.equal(fake.button.disabled, false);
  assert.equal(fake.groups[0].hidden, false);
  assert.equal(fake.fields.guest_count.disabled, false);
  assert.equal(fake.fields.additional_guests.required, true);
  assert.equal(fake.requiredMark.hidden, false);

  fake.fields.guest_count.value = '1';
  fake.fields.guest_count.changeHandler();
  assert.equal(fake.fields.additional_guests.required, false);
  assert.equal(fake.requiredMark.hidden, true);
  fake.fields.guest_count.value = '2';
  fake.fields.guest_count.changeHandler();
  assert.equal(fake.fields.additional_guests.required, true);
  assert.equal(fake.requiredMark.hidden, false);

  fake.listeners.submit({ preventDefault() {} });
  await new Promise((resolve) => setTimeout(resolve, 0));
  assert.equal(submitted.length, 1);
  assert.equal(submitted[0].url, 'https://api.wedding.example.org/api/rsvp');
  assert.equal(submitted[0].options.method, 'POST');
  assert.equal(submitted[0].options.headers['Content-Type'], 'application/json');
  assert.equal(submitted[0].options.credentials, 'omit');
  assert.deepEqual(JSON.parse(submitted[0].options.body), {
    name: 'Guest Name',
    contact: 'guest@example.org',
    attending: true,
    guest_count: 2,
    additional_guests: 'Other Guest',
    notes: 'Dietary note'
  });
  assert.match(fake.status.textContent, /received/i);
  assert.equal(fake.button.disabled, true);

  const notReady = makeForm();
  const placeholderWin = {
    URL,
    RSVP_CONFIG: { API_BASE: 'https://your-go-service.example' },
    location: { origin: siteOrigin },
    fetch() { throw new Error('fetch should not run while API_BASE is the example placeholder'); }
  };
  init(placeholderWin, { querySelector() { return notReady.form; } });
  assert.equal(notReady.button.disabled, true);
  assert.match(notReady.status.textContent, /API address is configured/i);

  console.log('RSVP frontend checks passed.');
}

run().catch((error) => {
  console.error(error);
  process.exitCode = 1;
});
