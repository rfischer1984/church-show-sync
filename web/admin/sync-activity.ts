// The Sync Activity page (#activity): what the server recorded, newest first, with filters,
// Load older, Export Logs (CSV made here, in the browser) and live updates every 15 seconds
// while the page is open and visible.

import { $, emptyNote, h, icon, messenger, type IconName } from './dom.js';
import { api, load, newest, saveBlob, type Current } from './api.js';
import { dayLabel, localStamp } from './format.js';
import type { ActivityEvent, ActivityKind, ActivityPage, AdminDevices } from './types.js';

const activityUrl = '/v1/admin/activity';
const activitySay = messenger($('activity-msg'));
const ACTIVITY_REFRESH_MS = 15_000;
const PAGE_SIZE = 200;
/** The most a live check or an export asks for at once (the server's own limit). */
const BIG_PAGE = 1000;
/** Export stops after this many pages, so a huge log can't hang the page. */
const EXPORT_PAGES = 50;

interface KindInfo {
  /** The Event type filter's choice. */
  label: string;
  /** One event, for its icon and the CSV. */
  one: string;
  icon: IconName;
  tone: string;
}

const KINDS: Record<ActivityKind, KindInfo> = {
  library: { label: 'Library changes', one: 'Library change', icon: 'refresh', tone: 'blue' },
  save: { label: 'Show saves', one: 'Show saved', icon: 'updates', tone: 'green' },
  restore: { label: 'Restores', one: 'Restore', icon: 'restore', tone: 'gold' },
  show: { label: 'Show changes', one: 'Show change', icon: 'shows', tone: 'blue' },
  comment: { label: 'Comments', one: 'Comment', icon: 'comment', tone: 'blue' },
  signin: { label: 'Sign-ins', one: 'Sign-in', icon: 'computer', tone: 'blue' },
  signout: { label: 'Sign-outs', one: 'Sign-out', icon: 'signout', tone: 'gold' },
  release: { label: 'Releases', one: 'Release', icon: 'download', tone: 'green' },
  'service-mode': { label: 'Service Mode', one: 'Service Mode', icon: 'lock', tone: 'green' },
  backup: { label: 'Backups', one: 'Backup', icon: 'archive', tone: 'blue' },
  settings: { label: 'Settings changes', one: 'Settings change', icon: 'settings', tone: 'gold' },
};

let activityEvents: ActivityEvent[] = [];
let nextBefore: number | undefined;
let activityTimer = 0;
let searchTimer = 0;
/** Only the newest list counts: a filter change or leaving the page makes earlier answers out of date. */
const listRequests = newest();
/** Whether the list on screen is still the one for the current filters. */
let listCurrent: Current = () => false;

/**
 * What the list is doing: `off` while another page is open; `reloading` while it loads afresh
 * (live checks and Load older wait, as they'd add to the old list); `older` while Load older
 * runs; `live` while a live check runs; `idle` otherwise. A reload can start during `older` or
 * `live` (a filter change); their answers then no longer count (`listCurrent`).
 */
type Mode = 'off' | 'idle' | 'reloading' | 'older' | 'live';
let mode: Mode = 'off';

/** Ends a run of `from`, unless something else (a reload, leaving the page) took over. */
function done(from: Mode): void {
  if (mode === from) mode = 'idle';
}

const deviceSelect = (): HTMLSelectElement => $<HTMLSelectElement>('activity-device');
const kindSelect = (): HTMLSelectElement => $<HTMLSelectElement>('activity-kind');
const timeSelect = (): HTMLSelectElement => $<HTMLSelectElement>('activity-time');
const searchBox = (): HTMLInputElement => $<HTMLInputElement>('activity-search');

kindSelect().append(...(Object.keys(KINDS) as ActivityKind[]).map(kind =>
  h('option', { text: KINDS[kind].label, attrs: { value: kind } })));

export function showActivity(): void {
  window.clearInterval(activityTimer);
  mode = 'idle';
  activitySay('');
  activityTimer = window.setInterval(activityTick, ACTIVITY_REFRESH_MS);
  void loadDeviceChoices();
  void reloadActivity();
}

export function hideActivity(): void {
  mode = 'off';
  window.clearInterval(activityTimer);
  window.clearTimeout(searchTimer);
  activityTimer = 0;
  listRequests.drop();
}

export function resetActivity(): void {
  hideActivity();
  activityEvents = [];
  nextBefore = undefined;
  deviceSelect().replaceChildren(h('option', { text: 'All Devices', attrs: { value: '' } }));
  kindSelect().value = '';
  timeSelect().value = 'today';
  searchBox().value = '';
  $('activity-events').replaceChildren(emptyNote('Loading…'));
  $('activity-older').hidden = true;
  activitySay('');
}

function activityTick(): void {
  if (!document.hidden) void liveUpdate();
}

document.addEventListener('visibilitychange', () => {
  if (!document.hidden && mode !== 'off') void liveUpdate();
});

// ------------------------------------------------------------------ filters

/** The device choices: every signed-in computer, by name and account. */
async function loadDeviceChoices(): Promise<void> {
  await load(activitySay, async current => {
    const list = await api<AdminDevices>('GET', '/v1/admin/devices');
    if (!current() || mode === 'off') return;
    const select = deviceSelect();
    const picked = select.value;
    select.replaceChildren(h('option', { text: 'All Devices', attrs: { value: '' } }),
      ...list.devices.map(device => h('option', { text: device.name + ' (' + device.account.name + ')', attrs: { value: device.id } })));
    select.value = [...select.options].some(option => option.value === picked) ? picked : '';
  });
}

/** The earliest time the Time filter takes in, or undefined for All. */
function filterSince(): number | undefined {
  const choice = timeSelect().value;
  if (choice === 'all') return undefined;
  const start = new Date();
  start.setHours(0, 0, 0, 0);
  if (choice !== 'today') start.setDate(start.getDate() - Number(choice) + 1);
  return Math.floor(start.getTime() / 1000);
}

/** The address for the current filters, with `extra` (before, since, limit) on top. */
function activityQuery(extra: Record<string, string | number | undefined> = {}): string {
  const params = new URLSearchParams();
  const values: Record<string, string | number | undefined> = {
    device: deviceSelect().value,
    kind: kindSelect().value,
    q: searchBox().value.trim(),
    since: filterSince(),
    limit: PAGE_SIZE,
    ...extra,
  };
  for (const [name, value] of Object.entries(values)) {
    if (value !== undefined && value !== '') params.set(name, String(value));
  }
  return activityUrl + '?' + params.toString();
}

for (const id of ['activity-device', 'activity-kind', 'activity-time']) {
  $(id).addEventListener('change', () => void reloadActivity());
}
searchBox().addEventListener('input', () => {
  window.clearTimeout(searchTimer);
  searchTimer = window.setTimeout(() => void reloadActivity(), 300);
});

// ------------------------------------------------------------------ loading

async function reloadActivity(): Promise<void> {
  const latest = listRequests.next();
  listCurrent = latest;
  mode = 'reloading';
  activitySay('');
  try {
    await load(text => {
      if (latest()) activitySay(text, true);
    }, async current => {
      const page = await api<ActivityPage>('GET', activityQuery());
      if (!current() || !latest()) return;
      activityEvents = page.events;
      nextBefore = page.next_before;
      renderActivity();
    });
  } finally {
    if (latest()) done('reloading');
  }
}

$('activity-older').addEventListener('click', () => void loadOlder());

async function loadOlder(): Promise<void> {
  if (nextBefore === undefined || mode !== 'idle') return;
  const still = listCurrent;
  mode = 'older';
  $<HTMLButtonElement>('activity-older').disabled = true;
  try {
    await load(text => {
      if (still()) activitySay(text, true);
    }, async current => {
      const page = await api<ActivityPage>('GET', activityQuery({ before: nextBefore }));
      if (!current() || !still()) return;
      activityEvents = activityEvents.concat(page.events);
      nextBefore = page.next_before;
      renderActivity();
    });
  } finally {
    done('older');
    $<HTMLButtonElement>('activity-older').disabled = false;
  }
}

/**
 * Asks for what's new since the newest line's minute and puts it on top. Library changes are
 * grouped by minute, so the newest minute is asked for again: its group may have grown.
 */
async function liveUpdate(): Promise<void> {
  if (mode !== 'idle') return;
  const newestAt = activityEvents[0]?.at;
  if (newestAt === undefined) {
    await reloadActivity();
    return;
  }
  const still = listCurrent;
  const from = Math.max(newestAt - (newestAt % 60), filterSince() ?? 0);
  mode = 'live';
  try {
    await load(text => {
      if (still()) activitySay(text, true);
    }, async current => {
      const page = await api<ActivityPage>('GET', activityQuery({ since: from, limit: BIG_PAGE }));
      if (!current() || !still()) return;
      if (page.next_before !== undefined) {
        // More than one big page since the last check: start over.
        await reloadActivity();
        return;
      }
      const older = activityEvents.filter(event => event.at < from);
      const next = page.events.concat(older);
      if ($('activity-msg').classList.contains('err')) activitySay('');
      if (JSON.stringify(next) === JSON.stringify(activityEvents)) return;
      activityEvents = next;
      renderActivity();
    });
  } finally {
    done('live');
  }
}

// ------------------------------------------------------------------ the list

const dayKey = (t: number): string => new Date(t * 1000).toDateString();

const timeOfDay = (t: number): string => new Date(t * 1000).toLocaleTimeString([], { hour: 'numeric', minute: '2-digit', second: '2-digit' });

/** Who the line is about: the computer, else the account, else the server itself. */
const eventSource = (event: ActivityEvent): string => event.device?.name ?? event.account?.name ?? 'Server';

function eventRow(event: ActivityEvent): HTMLLIElement {
  const info = KINDS[event.kind];
  const text: Node = event.link ? h('a', { text: event.text, attrs: { href: event.link } }) : document.createTextNode(event.text);
  return h('li', { className: 'event' },
    h('time', { text: timeOfDay(event.at), attrs: { datetime: new Date(event.at * 1000).toISOString() } }),
    h('span', { className: 'tile ' + info.tone, attrs: { role: 'img', 'aria-label': info.one } }, icon(info.icon)),
    h('b', { className: 'event-source', text: eventSource(event) }),
    h('span', { className: 'event-text' }, text),
  );
}

function renderActivity(): void {
  const box = $('activity-events');
  $('activity-older').hidden = nextBefore === undefined;
  if (!activityEvents.length) {
    const filtered = deviceSelect().value || kindSelect().value || searchBox().value.trim();
    box.replaceChildren(emptyNote(nextBefore !== undefined
      ? 'No matches in the newest events. Load older to keep looking.'
      : filtered ? 'No events match these filters.' : 'No events in this time range.'));
    return;
  }
  const days: [string, ActivityEvent[]][] = [];
  for (const event of activityEvents) {
    const key = dayKey(event.at);
    const last = days[days.length - 1];
    if (last && last[0] === key) last[1].push(event);
    else days.push([key, [event]]);
  }
  box.replaceChildren(...days.map(([, list]) => h('section', { className: 'event-day' },
    h('h2', { text: dayLabel(list[0]!.at) }),
    h('ul', { className: 'events' }, ...list.map(eventRow)))));
}

// ------------------------------------------------------------------ Export Logs

/** A CSV cell: quoted, and a leading = + - @ made harmless for spreadsheet apps. */
function csvCell(value: string): string {
  const safe = /^[=+\-@\t\r]/.test(value) ? '\'' + value : value;
  return '"' + safe.replace(/"/g, '""') + '"';
}

/** Every event the filters match, not just the pages loaded, as a CSV download. */
$('activity-export').addEventListener('click', () => {
  const button = $<HTMLButtonElement>('activity-export');
  if (button.disabled) return;
  button.disabled = true;
  const still = listCurrent;
  void load(text => activitySay(text, true), async current => {
    const all: ActivityEvent[] = [];
    let before: number | undefined;
    let pages = 0;
    do {
      const page = await api<ActivityPage>('GET', activityQuery({ before, limit: BIG_PAGE }));
      if (!current()) return;
      all.push(...page.events);
      before = page.next_before;
    } while (before !== undefined && ++pages < EXPORT_PAGES);
    const rows = [['Time', 'Event type', 'Device', 'Account', 'Message'].map(csvCell).join(',')];
    for (const event of all) {
      rows.push([localStamp(event.at), KINDS[event.kind].one, event.device?.name ?? '', event.account?.name ?? '', event.text]
        .map(csvCell).join(','));
    }
    saveBlob(new Blob(['\ufeff' + rows.join('\r\n') + '\r\n'], { type: 'text/csv;charset=utf-8' }),
      'sync-activity-' + localStamp(Math.floor(Date.now() / 1000)).slice(0, 10) + '.csv');
    if (still()) activitySay(before === undefined ? '' : 'Exported the newest ' + all.length + ' events. Narrow the filters to export older ones.');
  }).finally(() => {
    button.disabled = false;
  });
});
