// The Dashboard: the server's status and counts from its own data.

import { $, h, messenger } from './dom.js';
import { api, load, type Current } from './api.js';
import { count, isOnline } from './format.js';
import { loadReleases, onReleases } from './releases.js';
import { failingWords, failureReason, fileTroubles, lastGood } from './backup-status.js';
import { resetComputer, showComputerOnDashboard } from './computer.js';
import { resetSpace, showSpaceOnDashboard } from './disk-space.js';
import { resetServerVersion, showVersionOnDashboard } from './server-version.js';
import type { Account, AdminDevices, BackupsInfo, EmailInfo, Health, ServerVersionInfo, Teams } from './types.js';

const dashSay = messenger($('dash-msg'));

/** Asks the server for its version; it answers without signing in. */
export async function loadHealth(): Promise<void> {
  const status = $('server-status');
  let version = '';
  let online = false;
  try {
    const res = await fetch('/health', { cache: 'no-store' });
    const health = (await res.json()) as Health;
    online = res.ok && health.ok;
    version = health.version;
  } catch {
    online = false;
  }
  status.classList.toggle('green', online);
  status.classList.toggle('red', !online);
  status.textContent = online ? 'Online' : 'Can\'t reach the server';
  for (const box of document.querySelectorAll<HTMLElement>('[data-version]')) {
    box.textContent = version && 'Version ' + version;
  }
}

function stat(name: string, value: string, note = ''): void {
  $('stat-' + name).textContent = value;
  $('stat-' + name + '-note').textContent = note;
}

async function loadCounts(current: Current): Promise<void> {
  const [accounts, teams, devices] = await Promise.all([
    api<Account[]>('GET', '/v1/admin/accounts'),
    api<Teams>('GET', '/v1/admin/teams'),
    api<AdminDevices>('GET', '/v1/admin/devices'),
  ]);
  if (!current()) return;
  const off = accounts.filter(account => account.disabled).length;
  const admins = accounts.filter(account => account.admin && !account.disabled).length;
  // The admin page signs in too, and isn't a computer with Church Show.
  const computers = devices.devices.filter(device => device.app !== 'suite-admin');
  const online = computers.filter(device => isOnline(device.last_seen)).length;
  stat('accounts', String(accounts.length), count(admins, 'admin', 'admins') + (off ? ' · ' + off + ' turned off' : ''));
  stat('online', String(online), 'of ' + count(computers.length, 'signed-in computer', 'signed-in computers'));
  stat('teams', String(teams.teams.length), '');
}

/** Shows a warning only while backups or the Second Copy are failing, files are lost or damaged, or a disk is too full for the next backup. */
async function loadBackupWarning(current: Current): Promise<void> {
  const info = await api<BackupsInfo>('GET', '/v1/admin/backups');
  if (!current()) return;
  const status = info.status.main;
  $('backup-flag').hidden = !status.failure;
  $('backup-flag-text').textContent = failingWords(status) + ' Last good backup: ' + lastGood(status, info.files.length > 0) + '.';
  $('backup-flag-reason').textContent = failureReason(status);
  const troubles = fileTroubles(info);
  $('files-flag').hidden = !troubles.length;
  $('files-flag-text').replaceChildren(...troubles.map(text => h('p', { text })));
  const copy = info.status.second_copy;
  $('copy-flag').hidden = !copy.failure;
  $('copy-flag-text').textContent = failingWords(copy) + ' Last good Second Copy: ' + lastGood(copy, false) + '.';
  $('copy-flag-reason').textContent = failureReason(copy);
  showSpaceOnDashboard(info);
}

async function loadEmailWarning(current: Current): Promise<void> {
  const info = await api<EmailInfo>('GET', '/v1/admin/email');
  if (current()) $('email-flag').hidden = !info.failure;
}

async function loadServerVersion(current: Current): Promise<void> {
  const info = await api<ServerVersionInfo>('GET', '/v1/admin/server-version');
  if (current()) showVersionOnDashboard(info);
}

onReleases(list => {
  const apps = new Set(list.map(r => r.app)).size;
  stat('updates', String(list.length), list.length ? count(apps, 'app', 'apps') : 'Nothing is published yet.');
});

export function showDashboard(): void {
  $('server-address').textContent ||= location.host;
  void loadHealth();
  void load(dashSay, loadCounts);
  void load(dashSay, loadBackupWarning);
  void load(dashSay, loadEmailWarning);
  void load(dashSay, loadServerVersion);
  void load(dashSay, showComputerOnDashboard);
  void loadReleases();
}

export function resetDashboard(): void {
  for (const name of ['accounts', 'online', 'teams', 'updates']) stat(name, '…');
  $('backup-flag').hidden = true;
  $('files-flag').hidden = true;
  $('copy-flag').hidden = true;
  $('email-flag').hidden = true;
  resetSpace();
  resetServerVersion();
  resetComputer();
  $('server-address').textContent = '';
  dashSay('');
}
