// Settings: who is signed in, signing out, changing the admin's own password, and the server's
// settings (storage limits, backups, Service Mode timing, cleanup times), one card each. The
// Email card is in email.ts, and Local Connections in local.ts.

import { $, actionButton, fact, h, messenger, sayOk, table, type Say } from './dom.js';
import { adminAction, api, downloadFile, errorText, load, me, newest } from './api.js';
import { showSettingsFor } from './computer.js';
import { openDialog } from './dialog.js';
import { resetEmail, showEmail } from './email.js';
import { bytes, count, when } from './format.js';
import { resetLocal, showLocal } from './local.js';
import { resetSecondCopy, showSecondCopy } from './second-copy.js';
import { showVersionInSettings } from './server-version.js';
import { failingWords, failureReason, fileTroubles, lastGood } from './backup-status.js';
import type { BackupFile, BackupMade, BackupsInfo, SettingInfo, SettingKey, SettingsPage, TroubledFile } from './types.js';

const passwordMsg = $('password-msg');
const passwordSay = messenger(passwordMsg);
const settingsUrl = '/v1/admin/settings';
const backupsUrl = '/v1/admin/backups';
const settingsRequests = newest();

/** A size in MB: a MB/GB choice, and maybe a No limit tick box. */
interface SizeControls {
  unit: string;
  none?: string;
}

/** One setting's controls. The server says how its values read (`value_words`, `setup_words`). */
interface SettingField {
  key: SettingKey;
  input: string;
  size?: SizeControls;
  /** The input is a tick box: 1 is on, 0 is off. */
  onOff?: true;
}

/** One card: its controls, Save button and message area. */
interface SettingCard {
  fieldset: string;
  save: string;
  say: Say;
  box: HTMLElement;
  fields: SettingField[];
}

function card(name: string, fields: SettingField[]): SettingCard {
  const box = $(name + '-msg');
  return { fieldset: name + '-fields', save: name + '-save', say: messenger(box), box, fields };
}

const storageCard = card('storage', [
  { key: 'quota_mb', input: 'set-quota', size: { unit: 'set-quota-unit', none: 'set-quota-none' } },
  { key: 'max_upload_mb', input: 'set-upload', size: { unit: 'set-upload-unit' } },
]);
const backupCard = card('backup', [{ key: 'backup_keep', input: 'set-keep' }]);
const settingCards: SettingCard[] = [
  storageCard,
  backupCard,
  card('service-timing', [{ key: 'service_mode_hours', input: 'set-hours' }]),
  card('cleanup', [
    { key: 'stale_days', input: 'set-stale' },
    { key: 'activity_days', input: 'set-activity' },
    { key: 'device_days', input: 'set-devices' },
  ]),
  card('version', [{ key: 'update_check', input: 'set-update-check', onOff: true }]),
];

/** The values the page last loaded, to tell what the admin changed. */
let loadedSettings: Partial<Record<SettingKey, number>> = {};

/** The value a field's controls hold now, in MB for sizes; NaN when the box isn't a whole number. */
function fieldValue(field: SettingField): number {
  const size = field.size;
  if (size?.none && $<HTMLInputElement>(size.none).checked) return 0;
  const box = $<HTMLInputElement>(field.input);
  if (field.onOff) return box.checked ? 1 : 0;
  const n = box.value.trim() === '' ? NaN : Number(box.value);
  const unit = size ? Number($<HTMLSelectElement>(size.unit).value) : 1;
  return Number.isInteger(n) ? n * unit : NaN;
}

/** Turns a size's number and unit off while No limit is ticked. */
function showNoLimit(size: SizeControls, input: HTMLInputElement): boolean {
  const ticked = size.none ? $<HTMLInputElement>(size.none).checked : false;
  input.disabled = ticked;
  $<HTMLSelectElement>(size.unit).disabled = ticked;
  return ticked;
}

/** True when the admin changed a loaded value (nothing counts as changed before the first load). */
function fieldChanged(field: SettingField): boolean {
  const loaded = loadedSettings[field.key];
  return loaded !== undefined && fieldValue(field) !== loaded;
}

function updateSave(c: SettingCard): void {
  $<HTMLButtonElement>(c.save).disabled = !c.fields.some(fieldChanged);
}

/** Puts a setting's value into its controls and says where it comes from. */
function showField(field: SettingField, info: SettingInfo, c: SettingCard): void {
  const box = $<HTMLInputElement>(field.input);
  const size = field.size;
  box.min = String(size ? 1 : info.min);
  box.max = size ? '' : String(info.max);
  let shown = info.value;
  let ticked = false;
  if (size) {
    const gb = info.value >= 1024 && info.value % 1024 === 0;
    $<HTMLSelectElement>(size.unit).value = gb ? '1024' : '1';
    if (gb) shown = info.value / 1024;
    if (size.none) $<HTMLInputElement>(size.none).checked = info.no_limit && info.value === 0;
    ticked = showNoLimit(size, box);
  }
  if (field.onOff) box.checked = info.value === 1;
  else box.value = ticked ? '' : String(shown);
  loadedSettings[field.key] = info.value;

  const source = $(field.input + '-source');
  if (info.source === 'saved') {
    const back = info.setup_source === 'env' ? 'Use setup file value' : 'Use default';
    const button = actionButton(back + ' (' + info.setup_words + ')', () => void clearSetting(c, field));
    button.classList.add('link');
    source.replaceChildren(h('small', { text: 'Set here' + (info.updated_by ? ' by ' + info.updated_by : '') + (info.updated ? ', ' + when(info.updated) : '') + '. ' }), button);
  } else if (info.source === 'env') {
    source.replaceChildren(h('small', { text: 'From the server\'s setup file (' + info.env + ').' }));
  } else {
    source.replaceChildren(h('small', { text: 'Default.' }));
  }
}

function showStorage(page: SettingsPage): void {
  const { used, largest, accounts } = page.storage;
  $('storage-use').replaceChildren(
    fact('Used by all accounts', bytes(used)),
    fact('Most used by one account', bytes(largest)),
    fact('Accounts', String(accounts)),
  );
}

function showBackups(info: BackupsInfo): void {
  const status = info.status.main;
  const working = status.last_good ? h('span', { className: 'green', text: 'Working' }) : 'No backup made yet';
  $('backup-facts').replaceChildren(
    fact('Status', status.failure ? h('span', { className: 'red', text: 'Failing' }) : working),
    fact('Last good backup', lastGood(status, info.files.length > 0)),
    fact('Last weekly check', info.checking ? 'Checking now' : status.last_check ? when(status.last_check) : 'None yet'),
    fact('Backup folder', info.folder),
  );
  $('safety-copies').hidden = !info.safety_copies.length;
  $('safety-list').replaceChildren(...info.safety_copies.map(copy => h('li', {},
    when(copy.created) + ', from ' + (copy.from === 'unknown' ? 'an older version' : copy.from) + ' to ' + copy.to + ' (' + bytes(copy.size) + ')',
    h('div', { className: 'who', text: copy.path }))));
  $('backup-warning').hidden = !status.failure;
  $('backup-warning-since').textContent = failingWords(status);
  $('backup-warning-reason').textContent = failureReason(status);
  const troubles = fileTroubles(info);
  $('files-warning').hidden = !troubles.length;
  $('files-warning-text').replaceChildren(...troubles.map(text => h('p', { text })));
  $('troubled-files').replaceChildren(
    ...troubledFiles('Lost Files', 'Upload the missing ones again from a computer that still has them. A damaged one has to be removed from the server\'s files first. The warning goes away after the next backup.', status.lost.filter(file => !file.unchecked)),
    ...troubledFiles('Files that may be lost', 'The Second Copy couldn\'t be checked, and it may still have good copies. Connect its drive. The server looks there every hour, and a file it finds goes off this list by itself.', status.lost.filter(file => file.unchecked)),
    ...troubledFiles('Files only in the backup folder', 'Restoring the newest backup puts these files back, also in place of damaged ones. It also puts every library back to how it was when that backup was made.', status.backup_only),
  );
  showSecondCopy(info);
  $('backup-now-label').textContent = info.running ? 'Backing up…' : 'Back Up Now';
  $('backup-list').replaceChildren(info.files.length
    ? table(['Backup', 'Date', 'Size', ''], info.files.map(file => [
      backupName(file), when(file.created), bytes(file.size),
      actionButton('Download', () => confirmDownload(file.name, file.size)),
    ]))
    : h('p', { className: 'empty', text: 'No backups yet. The first one is made when the server starts, or press Back Up Now.' }));
}

/** At most this many files are listed; a dead disk can lose thousands. */
const FILES_SHOWN = 100;

/** A heading, what to do and the files, or nothing when there are none. */
function troubledFiles(title: string, help: string, files: TroubledFile[]): Node[] {
  if (!files.length) return [];
  const more = files.length - FILES_SHOWN;
  return [
    h('h3', { text: title }),
    h('p', { className: 'muted', text: help }),
    table(['File', 'Used in', 'Size', 'On the server'], files.slice(0, FILES_SHOWN).map(file => [
      h('span', { className: 'backup-name' }, file.name || 'No name to show', h('div', { className: 'who', text: file.hash })),
      file.where || 'Not known', bytes(file.size), (file.damaged ? 'Damaged' : 'Missing') + (file.searching ? ', looking in the Second Copy' : ''),
    ])),
    more > 0 && h('p', { className: 'muted', text: 'And ' + count(more, 'more file', 'more files') + '.' }),
  ].filter(node => node !== false);
}

/** A backup's name, with markers: Manual on Back Up Now's (they're kept apart from the nightly ones), and how its check went unless it's good. */
function backupName(file: BackupFile): Node {
  const name = h('span', { className: 'backup-name' }, file.name);
  if (file.manual) name.append(' ', h('span', { className: 'pill plain', text: 'Manual' }));
  if (file.check === 'damaged') name.append(' ', h('span', { className: 'pill red', text: 'Damaged' }));
  if (file.check === 'not_checked') name.append(' ', h('span', { className: 'pill plain', text: 'Not Checked' }));
  return name;
}

/**
 * Shows the page's settings. Fields with changes the admin hasn't saved keep them, unless the
 * action that loaded the page changed that card (`touched`).
 */
function showSettingsPage(page: SettingsPage, touched?: SettingCard): void {
  for (const c of settingCards) {
    for (const field of c.fields) {
      if (c === touched || !fieldChanged(field)) showField(field, page.settings[field.key], c);
    }
    updateSave(c);
  }
  showStorage(page);
  showBackups(page.backups);
  showVersionInSettings(page.server_version);
}

/** Shows the page; the addresses #settings/backups and #settings/email go to their cards. */
export function showSettings(path: string[]): void {
  const user = me();
  $('settings-name').textContent = user?.name ?? '';
  $('settings-email').textContent = user?.email ?? '';
  passwordSay('');
  for (const c of settingCards) c.say('');
  showEmail();
  showLocal();
  void load(storageCard.say, showSettingsFor);
  const still = settingsRequests.next();
  void load(storageCard.say, async current => {
    const page = await api<SettingsPage>('GET', settingsUrl);
    if (!current() || !still()) return;
    showSettingsPage(page);
    if (path[0] === 'backups') $('backups-title').focus();
    if (path[0] === 'email') $('email-title').focus();
  });
}

export function resetSettings(): void {
  settingsRequests.drop();
  $<HTMLFormElement>('password-form').reset();
  passwordSay('');
  loadedSettings = {};
  for (const c of settingCards) {
    c.say('');
    for (const field of c.fields) {
      $<HTMLInputElement>(field.input).value = '';
      $(field.input + '-source').replaceChildren();
    }
    $<HTMLButtonElement>(c.save).disabled = true;
  }
  resetEmail();
  resetLocal();
  resetSecondCopy();
  $('storage-use').replaceChildren();
  $('backup-facts').replaceChildren();
  $('backup-list').replaceChildren();
  $('safety-copies').hidden = true;
  $('safety-list').replaceChildren();
  $('backup-warning').hidden = true;
  $('files-warning').hidden = true;
  $('troubled-files').replaceChildren();
}

/** Saves the card's changed settings. */
function saveCard(c: SettingCard): void {
  void adminAction(c.fieldset, c.say, async current => {
    const body: Partial<Record<SettingKey, number>> = {};
    for (const field of c.fields) {
      if (!fieldChanged(field)) continue;
      const value = fieldValue(field);
      if (Number.isNaN(value)) {
        $(field.input).focus();
        throw new Error('Type a whole number in ' + ($<HTMLInputElement>(field.input).labels?.[0]?.textContent ?? 'the box') + '.');
      }
      body[field.key] = value;
    }
    const page = await api<SettingsPage>('PUT', settingsUrl, body);
    if (!current()) return;
    settingsRequests.drop();
    showSettingsPage(page, c);
    sayOk(c.box, 'Saved. The new settings are in effect now.');
  });
}

function clearSetting(c: SettingCard, field: SettingField): void {
  void adminAction(c.fieldset, c.say, async current => {
    const page = await api<SettingsPage>('PUT', settingsUrl, { clear: [field.key] });
    if (!current()) return;
    settingsRequests.drop();
    showSettingsPage(page, c);
    const info = page.settings[field.key];
    sayOk(c.box, 'Now using ' + (info.source === 'env' ? 'the setup file value' : 'the default') + ', ' + info.value_words + '.');
  });
}

for (const c of settingCards) {
  $(c.save).addEventListener('click', () => saveCard(c));
  for (const field of c.fields) {
    for (const id of [field.input, field.size?.unit, field.size?.none]) {
      if (id) $(id).addEventListener('input', () => updateSave(c));
    }
    const size = field.size;
    if (size?.none) {
      const none = $<HTMLInputElement>(size.none);
      none.addEventListener('change', () => {
        const input = $<HTMLInputElement>(field.input);
        if (!showNoLimit(size, input) && !input.value) input.focus();
        updateSave(c);
      });
    }
  }
}

$('backup-now').addEventListener('click', () => {
  void adminAction(backupCard.fieldset, backupCard.say, async current => {
    const label = $('backup-now-label');
    label.textContent = 'Backing up…';
    try {
      const made = await api<BackupMade>('POST', backupsUrl).catch(async (e: unknown) => {
        const info = await api<BackupsInfo>('GET', backupsUrl).catch(() => null);
        if (info && current()) showBackups(info);
        throw e;
      });
      if (!current()) return;
      showBackups(made.backups);
      sayOk(backupCard.box, 'Backed up: ' + made.backup.name + ' (' + bytes(made.backup.size) + ').');
    } finally {
      if (current()) label.textContent = 'Back Up Now';
    }
  });
});

function confirmDownload(name: string, size: number): void {
  openDialog({
    title: 'Download this backup?',
    body: [
      h('p', { text: name + ' (' + bytes(size) + ') is the whole database: every account with its password hash, and every library\'s contents. Keep the file somewhere safe and delete it when you\'re done.' }),
      h('p', { className: 'muted', text: 'Attached files such as pictures and videos aren\'t in it. They stay in the backup folder on the server.' }),
    ],
    submit: 'Download',
    run: async () => {
      await downloadFile(backupsUrl + '/' + encodeURIComponent(name), name);
      sayOk(backupCard.box, 'Downloaded ' + name + '.');
    },
  });
}

$('password-form').addEventListener('submit', async event => {
  event.preventDefault();
  const form = $<HTMLFormElement>('password-form');
  const old = $<HTMLInputElement>('old-password');
  const next = $<HTMLInputElement>('new-password');
  const repeat = $<HTMLInputElement>('repeat-password');
  passwordSay('');
  if (next.value !== repeat.value) {
    passwordSay('The new passwords don\'t match. Type the same password in both boxes.', true);
    repeat.focus();
    return;
  }
  const button = $<HTMLButtonElement>('password-btn');
  button.disabled = true;
  try {
    await api('POST', '/v1/password', { old: old.value, new: next.value }, false);
    form.reset();
    sayOk(passwordMsg, 'Password changed. Your other devices were signed out.');
  } catch (e) {
    passwordSay(errorText(e), true);
  } finally {
    button.disabled = false;
  }
});
