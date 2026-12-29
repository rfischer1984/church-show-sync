// Settings, Email: the church's mail server, so the server can email its admins, and Send
// Test Email.

import { $, h, messenger, sayOk } from './dom.js';
import { adminAction, api, load, newest } from './api.js';
import { when } from './format.js';
import type { EmailInfo } from './types.js';

const emailUrl = '/v1/admin/email';
const emailBox = $('email-msg');
const emailSay = messenger(emailBox);
const emailRequests = newest();

const mailHostInput = $<HTMLInputElement>('email-host');
const mailPortInput = $<HTMLInputElement>('email-port');
const mailSecurity = $<HTMLSelectElement>('email-security');
const mailUserInput = $<HTMLInputElement>('email-user');
const mailPasswordInput = $<HTMLInputElement>('email-password');
const mailFromInput = $<HTMLInputElement>('email-from');
const emailControls = [mailHostInput, mailPortInput, mailSecurity, mailUserInput, mailPasswordInput, mailFromInput];

/** The settings the page last loaded, to tell what the admin changed. */
let loadedEmail: EmailInfo | null = null;

function emailChanged(): boolean {
  const was = loadedEmail;
  return was !== null && (mailHostInput.value.trim() !== was.host || mailPortInput.value !== String(was.port)
    || mailSecurity.value !== was.security || mailUserInput.value.trim() !== was.user
    || mailPasswordInput.value !== '' || mailFromInput.value.trim() !== was.from);
}

/** Save works once something changed; the test uses the saved settings, so only while nothing did. */
function updateEmailButtons(): void {
  const changed = emailChanged();
  $<HTMLButtonElement>('email-save').disabled = !changed;
  $<HTMLButtonElement>('email-test').disabled = changed || !loadedEmail?.host;
}

/** The warning stays until an email can be sent. */
function showEmailTrouble(info: EmailInfo | null): void {
  const failure = info?.failure;
  $('email-warning').hidden = !failure;
  $('email-warning-since').textContent = failure ? 'Since ' + when(failure.since) + '. The newest email that failed was to ' + failure.to + '.' : '';
  $('email-warning-reason').textContent = failure ? 'Reason: ' + failure.reason : '';
}

function fillEmail(info: EmailInfo): void {
  loadedEmail = info;
  showEmailTrouble(info);
  mailHostInput.value = info.host;
  mailPortInput.value = String(info.port);
  mailSecurity.value = info.security;
  mailUserInput.value = info.user;
  mailPasswordInput.value = '';
  mailFromInput.value = info.from;
  $('email-password-help').textContent = info.password_saved
    ? 'Saved. Leave this empty to keep it. Type it again if you change the mail server, port or user name.'
    : info.user ? 'The password isn\'t saved for this mail server. Type it again.' : 'It\'s never shown again and isn\'t in backups.';
  $('email-source').replaceChildren(info.updated
    ? h('small', { text: 'Set here' + (info.updated_by ? ' by ' + info.updated_by : '') + ', ' + when(info.updated) + '.' })
    : h('small', { text: 'Email isn\'t set up. Everything else works without it.' }));
  updateEmailButtons();
}

/** Loads the card. Changes the admin hasn't saved stay. */
export function showEmail(): void {
  emailSay('');
  const still = emailRequests.next();
  void load(emailSay, async current => {
    const info = await api<EmailInfo>('GET', emailUrl);
    if (!current() || !still()) return;
    if (emailChanged()) showEmailTrouble(info);
    else fillEmail(info);
  });
}

export function resetEmail(): void {
  emailRequests.drop();
  loadedEmail = null;
  showEmailTrouble(null);
  emailSay('');
  for (const control of emailControls) control.value = '';
  $('email-password-help').textContent = '';
  $('email-source').replaceChildren();
  updateEmailButtons();
}

for (const control of emailControls) control.addEventListener('input', updateEmailButtons);

$('email-save').addEventListener('click', () => {
  void adminAction('email-fields', emailSay, async current => {
    const host = mailHostInput.value.trim();
    const port = Number(mailPortInput.value);
    if (host && (mailPortInput.value.trim() === '' || !Number.isInteger(port))) {
      mailPortInput.focus();
      throw new Error('Type a whole number in Port.');
    }
    const info = await api<EmailInfo>('PUT', emailUrl, {
      host, port: Number.isInteger(port) ? port : 0, security: mailSecurity.value, user: mailUserInput.value.trim(),
      password: mailPasswordInput.value || undefined, from: mailFromInput.value.trim(),
    });
    if (!current()) return;
    emailRequests.drop();
    fillEmail(info);
    sayOk(emailBox, info.host ? 'Saved. Send a test email to check that it works.' : 'Email is off.');
  });
});

$('email-test').addEventListener('click', () => {
  void adminAction('email-fields', emailSay, async current => {
    const label = $('email-test-label');
    label.textContent = 'Sending…';
    try {
      const sent = await api<{ sent_to: string }>('POST', emailUrl + '/test');
      if (current()) sayOk(emailBox, 'Sent to ' + sent.sent_to + '. If it doesn\'t arrive in a few minutes, check the junk folder.');
    } finally {
      label.textContent = 'Send Test Email';
      const info = await api<EmailInfo>('GET', emailUrl).catch(() => null);
      if (info && current()) showEmailTrouble(info);
    }
  });
});
