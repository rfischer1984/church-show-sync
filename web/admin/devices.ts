// The Devices page: every signed-in computer by account, and one computer's page (#devices/{id})
// with what it syncs and Sign Out This Computer.

import { $, h, emptyNote, fact, icon, messenger, sayOk } from './dom.js';
import { adminAction, api, load, myDevice, newest, signedOut, type Current } from './api.js';
import { appName, bytes, count, day, isOnline, lastSeen, seenAgo, when } from './format.js';
import type { AdminDevice, AdminDeviceDetails, AdminDevices, SyncStatus } from './types.js';

const devicesUrl = '/v1/admin/devices';
const deviceUrl = (id: string): string => devicesUrl + '/' + encodeURIComponent(id);
const devicesMsg = $('devices-msg');
const devicesSay = messenger(devicesMsg);
const deviceSay = messenger($('device-msg'));

let devices: AdminDevice[] = [];
/** A message for the list after leaving a computer's page (it was signed out). */
let pendingNote = '';

/** Shows the list, or one computer's page when the address names it. */
export function showDevices(path: string[]): void {
  const id = path[0];
  $('devices-list-view').hidden = Boolean(id);
  $('device-view').hidden = !id;
  $('page-devices').setAttribute('aria-labelledby', id ? 'device-title' : 'devices-title');
  if (id) {
    void showDevice(id);
    return;
  }
  clearDevice();
  devicesSay('');
  if (pendingNote) sayOk(devicesMsg, pendingNote);
  pendingNote = '';
  void load(devicesSay, loadDevices);
}

export function resetDevices(): void {
  devices = [];
  pendingNote = '';
  $<HTMLInputElement>('devices-filter').value = '';
  $('devices-summary').textContent = '';
  $('devices').replaceChildren(emptyNote('Loading…'));
  clearDevice();
  $<HTMLFieldSetElement>('device-fields').disabled = false;
  devicesSay('');
}

async function loadDevices(current: Current): Promise<void> {
  const list = await api<AdminDevices>('GET', devicesUrl);
  if (!current()) return;
  devices = list.devices;
  renderDevices();
}

/** The status line: a mint dot when online, a gray one otherwise. */
export function deviceStatus(lastSeenAt: number): HTMLSpanElement {
  const online = isOnline(lastSeenAt);
  return h('span', { className: 'row dot status' + (online ? ' green' : ' off'), text: lastSeen(lastSeenAt) });
}

/** The app, with the version and operating system the computer reported: "Church Show 0.81.0 · macOS 27.2.1". */
function appLine(device: AdminDevice): string {
  return [appName(device.app) + (device.version ? ' ' + device.version : ''), device.os].filter(Boolean).join(' · ');
}

function matches(device: AdminDevice, search: string): boolean {
  if (!search) return true;
  return [device.name, appLine(device), device.account.name, device.account.email]
    .some(text => text.toLocaleLowerCase().includes(search));
}

function renderDevices(): void {
  const box = $('devices');
  const online = devices.filter(device => isOnline(device.last_seen)).length;
  $('devices-summary').textContent = devices.length
    ? count(devices.length, 'signed-in computer', 'signed-in computers') + ' · ' + online + ' online now'
    : '';
  if (!devices.length) {
    box.replaceChildren(emptyNote('No computers are signed in.'));
    return;
  }
  const search = $<HTMLInputElement>('devices-filter').value.trim().toLocaleLowerCase();
  const groups = new Map<string, AdminDevice[]>();
  for (const device of devices) {
    if (!matches(device, search)) continue;
    const group = groups.get(device.account.id);
    if (group) group.push(device);
    else groups.set(device.account.id, [device]);
  }
  if (!groups.size) {
    box.replaceChildren(emptyNote('No computers match that filter.'));
    return;
  }
  const sections: HTMLElement[] = [];
  for (const [accountId, group] of groups) {
    const account = group[0]!.account;
    const titleId = 'devices-of-' + accountId;
    const list = h('ul', { className: 'devices' });
    for (const device of group) {
      list.append(h('li', {},
        h('a', { className: 'device', attrs: { href: '#devices/' + encodeURIComponent(device.id) } },
          h('span', { className: 'tile blue' }, icon('computer')),
          h('span', { className: 'device-name' }, h('b', { text: device.name }), h('small', { text: appLine(device) })),
          deviceStatus(device.last_seen),
          h('small', { className: 'device-since', text: 'Signed in ' + day(device.created) }),
        ),
      ));
    }
    sections.push(h('section', { className: 'device-group', attrs: { 'aria-labelledby': titleId } },
      h('h2', { attrs: { id: titleId } }, account.name, h('small', { text: account.email })),
      list,
    ));
  }
  box.replaceChildren(...sections);
}

$('devices-filter').addEventListener('input', renderDevices);
$('refresh-devices').addEventListener('click', () => {
  devicesSay('');
  void load(devicesSay, loadDevices);
});

// ------------------------------------------------------------------ one computer

let shown: AdminDeviceDetails | null = null;
/** A late answer for an earlier address isn't shown. */
const deviceRequests = newest();

function clearDevice(): void {
  deviceRequests.drop();
  shown = null;
  $('device-crumb').textContent = '';
  $('device-status').replaceChildren();
  $('device-title').textContent = '';
  $('device-sub').textContent = '';
  $('device-facts').replaceChildren();
  $('device-syncs').replaceChildren();
  $('device-update').hidden = true;
  $('device-body').hidden = true;
  deviceSay('');
}

async function showDevice(id: string): Promise<void> {
  clearDevice();
  const latest = deviceRequests.next();
  $('device-title').textContent = 'Loading…';
  await load(text => {
    if (!latest()) return;
    $('device-title').textContent = 'Computer';
    deviceSay(text, true);
  }, async current => {
    const device = await api<AdminDeviceDetails>('GET', deviceUrl(id));
    if (current() && latest()) renderDevice(device);
  });
}

function renderDevice(device: AdminDeviceDetails): void {
  shown = device;
  document.title = device.name + ' · Devices · Church Show Sync';
  $('device-crumb').textContent = device.name;
  $('device-status').replaceChildren(deviceStatus(device.last_seen));
  $('device-title').textContent = device.name;
  $('device-sub').textContent = appName(device.app) + ' · ' + device.account.name;
  const self = device.id === myDevice();
  const facts = [
    fact('Account', device.account.name, h('div', { className: 'who', text: device.account.email })),
    fact('App', appName(device.app) + (self ? ' (this page)' : '')),
  ];
  const admin = device.app === 'suite-admin';
  if (!admin) facts.push(...reported(device));
  facts.push(
    fact('IP address', ...orNotReported(device.info?.ip, device.info?.ip_at)),
    fact('Signed in', when(device.created)),
    fact('Last seen', isOnline(device.last_seen) ? 'Online now' : when(device.last_seen)),
  );
  if (!admin) facts.push(lastSync(device));
  $('device-facts').replaceChildren(...facts);
  const old = !admin && device.info?.version && olderThan(device.info.version, UPDATE_FOR_DETAILS);
  $('device-update').hidden = !old;
  $('device-syncs').replaceChildren(...syncs(device));
  $('device-body').hidden = false;
}

/** The Church Show version that reports the operating system and free space. */
const UPDATE_FOR_DETAILS = '0.81.0';
/** Free space under this is shown as low (copper). */
const LOW_FREE_BYTES = 10e9;

/** True when version a (like "0.80.2") comes before b; anything after the numbers is ignored. */
export function olderThan(a: string, b: string): boolean {
  const parts = (v: string): number[] => (/^[\d.]+/.exec(v)?.[0] ?? '').split('.').filter(Boolean).map(Number);
  const x = parts(a), y = parts(b);
  for (let i = 0; i < Math.max(x.length, y.length); i++) {
    const d = (x[i] ?? 0) - (y[i] ?? 0);
    if (d) return d < 0;
  }
  return false;
}

/** A value, with when it was reported on a second line, or "Not reported". */
function orNotReported(value: string | null | undefined, at?: number | null, warn = false): (Node | string)[] {
  if (value === null || value === undefined) return [h('span', { className: 'not-reported', text: 'Not reported' })];
  const shown: (Node | string)[] = [warn ? h('span', { className: 'gold', text: value }) : value];
  if (at) shown.push(h('div', { className: 'who', text: (warn ? 'Low on space · reported ' : 'Reported ') + seenAgo(at) }));
  return shown;
}

/** What Church Show reported about the computer: its version, operating system and free space. */
function reported(device: AdminDeviceDetails): HTMLDivElement[] {
  const info = device.info;
  const os = info?.os ? info.os + (info.arch ? ' · ' + info.arch : '') : null;
  const free = info?.free_bytes ?? null;
  return [
    fact('Church Show version', ...orNotReported(info?.version)),
    fact('Operating system', ...orNotReported(os)),
    fact('Free space', ...orNotReported(free === null ? null : bytes(free), info?.free_at, free !== null && free < LOW_FREE_BYTES)),
  ];
}

function lastSync(device: AdminDeviceDetails): HTMLDivElement {
  const last = device.last_sync;
  if (!last) return fact('Last sync', h('span', { className: 'not-reported', text: 'No library changes yet' }));
  return fact('Last sync', when(last.at), h('div', { className: 'who', text: count(last.changes, 'change', 'changes') }));
}

/** Up to date (mint) or Has changes waiting (copper), with when the latest change was. */
function syncState(status: SyncStatus): HTMLSpanElement {
  if (status.up_to_date) return h('span', { className: 'row dot sync-state green', text: 'Up to date' });
  const latest = status.changed === null ? '' : ' · latest change ' + seenAgo(status.changed);
  return h('span', { className: 'row dot sync-state gold', text: 'Has changes waiting' + latest });
}

function syncRow(title: string, status: SyncStatus | null, ...detail: (Node | string)[]): HTMLLIElement {
  return h('li', {},
    h('div', { className: 'sync-head' }, h('b', { text: title }), status && syncState(status)),
    h('div', { className: 'who' }, ...detail));
}

/** What the computer's account syncs. The server decides what counts for the computer's app. */
function syncs(device: AdminDeviceDetails): Node[] {
  const rows: HTMLLIElement[] = [];
  if (device.personal_library) {
    rows.push(syncRow('Personal library', device.personal_status, device.account.name + '\'s own library. What\'s in it is private.'));
  }
  for (const share of device.shared) {
    for (const folder of share.folders) rows.push(syncRow(folder, share.status, 'Shared folder from ' + share.owner.name));
  }
  for (const team of device.teams) {
    rows.push(syncRow(team.name, team.status, 'Team Library · ' + (team.lead ? 'Team Lead' : 'Member')));
  }
  if (!rows.length) return [emptyNote('This computer doesn\'t sync anything.')];
  const notes: Node[] = [h('ul', { className: 'syncs' }, ...rows)];
  notes.push(h('p', { className: 'who', text: 'Up to date means this computer checked in with the server after the latest change. Checking in takes up to a minute or two to show.' }));
  if (device.teams.length) {
    notes.push(h('p', { className: 'who', text: 'Church Show syncs the Team Library of the team picked on this computer.' }));
  }
  return notes;
}

$('device-sign-out').addEventListener('click', () => {
  const device = shown;
  if (!device) return;
  const self = device.id === myDevice();
  const question = self
    ? 'Sign out this admin page? You\'ll go back to the sign-in screen.'
    : 'Sign out ' + device.name + ' (' + device.account.name + ')? It stops syncing until someone signs in on it again.';
  if (!confirm(question)) return;
  void adminAction('device-fields', deviceSay, async current => {
    await api('DELETE', deviceUrl(device.id), undefined, false);
    if (!current()) return;
    if (self) {
      // Signing in again opens the Devices list, not this computer's page.
      history.replaceState(null, '', '#devices');
      signedOut();
      return;
    }
    pendingNote = 'Signed out ' + device.name + '.';
    location.hash = '#devices';
  });
});
