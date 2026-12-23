// The Service Mode page (#service-mode): whether every Church Show computer on a show's team has
// checked in since the show's last save, and Start Service Mode / End Service. While Service
// Mode is on, the server offers no app updates, and a marker at the top of every other page says so.

import { $, h, icon, messenger } from './dom.js';
import { adminAction, api, load, newest } from './api.js';
import { clock, count, groupShows, occurrence, seenAgo, showName, today, when, type ShowGroups } from './format.js';
import type { AdminShow, AdminShows, ServiceComputer, ServiceMode } from './types.js';

const serviceModeUrl = '/v1/admin/service-mode';
const serviceModeSay = messenger($('service-mode-msg'));
const REFRESH_MS = 15_000;
/** How often other pages ask again while Service Mode is on, so the marker goes when another admin ends it. */
const FLAG_REFRESH_MS = 60_000;

let serviceState: ServiceMode | null = null;
let showGroups: ShowGroups = { upcoming: [], past: [], undated: [] };
/** The show the admin picked while Service Mode is off ("team/id"), or '' for the suggested one. */
let pickedShow = '';
/** Only the newest answer is shown; Start and End make earlier ones out of date. */
const stateRequests = newest();
/** True while Start or End runs: refreshes wait, so they can't show an answer from before it. */
let acting = false;
let onServicePage = false;
let refreshTimer = 0;
let flagTimer = 0;

const showKey = (show: AdminShow): string => show.team_id + '/' + show.id;
const shownKey = (): string => (serviceState?.show ? showKey(serviceState.show) : '');

/** Sets text only when it changed, so the live region doesn't repeat itself on every check. */
function setServiceText(id: string, text: string): void {
  const box = $(id);
  if (box.textContent !== text) box.textContent = text;
}

export function showServiceMode(): void {
  window.clearInterval(refreshTimer);
  onServicePage = true;
  serviceModeSay('');
  refreshTimer = window.setInterval(serviceTick, REFRESH_MS);
  void refreshService(true);
}

export function hideServiceMode(): void {
  onServicePage = false;
  window.clearInterval(refreshTimer);
  refreshTimer = 0;
  stateRequests.drop();
}

export function resetServiceMode(): void {
  hideServiceMode();
  serviceState = null;
  showGroups = { upcoming: [], past: [], undated: [] };
  pickedShow = '';
  $('service-mode-body').hidden = true;
  $('service-computers').replaceChildren();
  $('service-show-picker').replaceChildren();
  $<HTMLFieldSetElement>('service-mode-fields').disabled = false;
  serviceModeSay('');
  setServiceFlag(null);
}

function serviceTick(): void {
  if (!document.hidden) void refreshService(false);
}

document.addEventListener('visibilitychange', () => {
  if (!document.hidden && refreshTimer) void refreshService(false);
});

/** The show to check while Service Mode is off: the picked one, else the next upcoming one. */
function wantedShow(): string {
  if (serviceState?.session) return shownKey();
  const next = showGroups.upcoming[0];
  return pickedShow || (next ? showKey(next) : '');
}

/** The state's address, naming a show ("team/id") to check while Service Mode is off. */
function stateUrl(key: string): string {
  if (!key) return serviceModeUrl;
  const [team = '', id = ''] = key.split('/');
  return serviceModeUrl + '?team=' + encodeURIComponent(team) + '&service=' + encodeURIComponent(id);
}

/** Asks the server again, and with `withShows` reloads the show list first. */
async function refreshService(withShows: boolean): Promise<void> {
  if (acting) return;
  const latest = stateRequests.next();
  await load(text => {
    if (latest()) serviceModeSay(text, true);
  }, async current => {
    if (withShows) {
      const list = await api<AdminShows>('GET', '/v1/admin/shows');
      if (!current()) return;
      showGroups = groupShows(list.shows, today());
      renderPicker();
    }
    if (!latest()) return;
    const next = await api<ServiceMode>('GET', stateUrl(serviceState?.session ? '' : wantedShow()));
    if (!current() || !latest()) return;
    if ($('service-mode-msg').classList.contains('err')) serviceModeSay('');
    renderService(next);
  });
}

function choiceLabel(show: AdminShow): string {
  return [showName(show), occurrence(show), show.team_name].filter(Boolean).join(' · ');
}

/** Upcoming shows soonest first, then past ones most recent first, then those with no date. */
function renderPicker(): void {
  const picker = $<HTMLSelectElement>('service-show-picker');
  const groups: [string, AdminShow[]][] = [['Upcoming', showGroups.upcoming], ['Past', showGroups.past], ['No date', showGroups.undated]];
  const any = groups.some(([, list]) => list.length);
  picker.replaceChildren(
    h('option', { text: any ? 'Pick a show' : 'No shows yet', attrs: { value: '' } }),
    ...groups.filter(([, list]) => list.length).map(([label, list]) =>
      h('optgroup', { attrs: { label } }, ...list.map(show =>
        h('option', { text: choiceLabel(show), attrs: { value: showKey(show) } })))));
  syncPicker();
}

/**
 * Selects the show the page is for. Start is on only when the picked show is the one on the
 * page, so it never starts Service Mode for a show the admin hasn't seen checked.
 */
function syncPicker(): void {
  const picker = $<HTMLSelectElement>('service-show-picker');
  const want = wantedShow();
  picker.value = [...picker.options].some(option => option.value === want) ? want : '';
  picker.disabled = picker.options.length < 2;
  $<HTMLButtonElement>('service-mode-start').disabled = !picker.value || picker.value !== shownKey();
}

$('service-show-picker').addEventListener('change', () => {
  pickedShow = $<HTMLSelectElement>('service-show-picker').value;
  syncPicker();
  void refreshService(false);
});

// ------------------------------------------------------------------ what the page shows

function renderService(next: ServiceMode): void {
  serviceState = next;
  setServiceFlag(next);
  const { show, session } = next;
  const state = $('service-mode-state');
  state.className = 'pill ' + (session ? 'green' : 'plain');
  state.textContent = session ? 'On' : 'Off';

  setServiceText('service-show-name', show ? showName(show) : session ? 'Show not found' : 'No show picked');
  setServiceText('service-show-when', show ? [occurrence(show), show.team_name].filter(Boolean).join(' · ') : '');
  setServiceText('service-show-saved', show ? 'Last saved ' + when(show.updated_at) + ' by ' + show.updated_by : '');
  renderHero(next);
  $('service-computers').replaceChildren(...next.computers.map(computerCard));
  const stale = $('service-stale');
  stale.hidden = !next.stale;
  setServiceText('service-stale', next.stale
    ? count(next.stale, 'computer', 'computers') + ' not seen in ' + next.stale_days + ' days ' + (next.stale === 1 ? 'isn\'t' : 'aren\'t') + ' counted.'
    : '');

  setServiceText('service-paused-text', session
    ? 'Automatic updates are paused until End Service (ends on its own at ' + clock(session.ends) + ').'
    : 'Automatic updates are on. Start Service Mode to pause them during the service.');
  $('service-paused').classList.toggle('on', Boolean(session));
  $('service-start').hidden = Boolean(session);
  $('service-end').hidden = !session;
  setServiceText('service-checked', 'Checked at ' + new Date(next.checked * 1000).toLocaleTimeString() + '. The page checks again every 15 seconds.');
  syncPicker();
  $('service-mode-body').hidden = false;
}

function renderHero(next: ServiceMode): void {
  const total = next.computers.length;
  const ready = next.computers.filter(computer => computer.ready).length;
  let good = false;
  let title: string;
  let text: string;
  if (next.show) {
    if (!total) {
      title = 'No Church Show computers';
      text = 'No one on the ' + next.show.team_name + ' team is signed in to Church Show.';
    } else if (ready === total) {
      good = true;
      title = 'Ready for Service';
      text = total === 1 ? 'The computer checked in after the last save.' : 'All ' + total + ' computers checked in after the last save.';
    } else {
      title = ready + ' of ' + count(total, 'computer', 'computers') + ' ready';
      text = 'The computers that aren\'t ready are listed first.';
    }
  } else if (next.session) {
    title = 'The show is gone';
    text = 'The Service Mode show isn\'t in its Team Library anymore. End Service, or start Service Mode for another show.';
  } else if ($<HTMLSelectElement>('service-show-picker').options.length > 1) {
    title = 'Pick a show';
    text = 'There are no upcoming shows. Pick a show to check its computers.';
  } else {
    title = 'Nothing to check';
    text = 'Shows appear here when someone saves a service with a date to a Team Library in Church Show.';
  }
  const hero = $('service-hero');
  hero.classList.toggle('green', good);
  hero.classList.toggle('gold', !good);
  $('service-hero-icon').replaceChildren(icon(good ? 'check' : 'alert'));
  setServiceText('service-hero-title', title);
  setServiceText('service-hero-text', text);
}

/** Ready, or what's missing. */
function computerStatus(computer: ServiceComputer): { text: string; tone: string } {
  if (computer.ready) return { text: 'Ready', tone: 'green' };
  if (computer.online) return { text: 'Online, hasn\'t checked in since the last save', tone: 'gold' };
  return { text: 'Offline, last seen ' + seenAgo(computer.last_seen), tone: 'red' };
}

function computerCard(computer: ServiceComputer): HTMLLIElement {
  const status = computerStatus(computer);
  return h('li', { className: 'ready-card' },
    h('div', { className: 'ready-name' },
      h('a', { text: computer.name, attrs: { href: '#devices/' + encodeURIComponent(computer.id) } }),
      h('small', { text: computer.account.name })),
    h('p', { className: 'ready-status ' + status.tone }, icon(computer.ready ? 'check' : 'alert'), status.text),
  );
}

// ------------------------------------------------------------------ actions

/**
 * Runs Start or End: refreshes already asked for are dropped and new ones wait, so the page
 * shows this action's own answer, which the server builds in the same step as the change.
 */
function modeAction(send: () => Promise<ServiceMode>, after: (next: ServiceMode) => void): void {
  void adminAction('service-mode-fields', serviceModeSay, async current => {
    acting = true;
    stateRequests.drop();
    try {
      const next = await send();
      if (!current()) return;
      after(next);
      renderService(next);
    } finally {
      acting = false;
    }
  });
}

$('service-mode-start').addEventListener('click', () => {
  const show = serviceState?.show;
  if (!show || $<HTMLSelectElement>('service-show-picker').value !== showKey(show)) return;
  modeAction(() => api<ServiceMode>('POST', serviceModeUrl, { team: show.team_id, service: show.id }), () => {
    pickedShow = '';
  });
});

$('service-check').addEventListener('click', () => {
  serviceModeSay('');
  void refreshService(true);
});

$('service-end').addEventListener('click', () => {
  if (!confirm('End Service Mode? Church Show computers can get automatic updates again.')) return;
  modeAction(() => api<ServiceMode>('DELETE', stateUrl(shownKey())), next => {
    // Keep showing the show Service Mode was on.
    pickedShow = next.show ? showKey(next.show) : '';
  });
});

// ------------------------------------------------------------------ the marker on every page

/** Shows "Service Mode is on" at the top of every page but this one while it's on. */
export function setServiceFlag(next: ServiceMode | null): void {
  window.clearTimeout(flagTimer);
  const session = next?.session;
  $('service-flag').hidden = !session || onServicePage;
  $('service-flag-until').textContent = session ? 'Updates paused until ' + clock(session.ends) : '';
  // Look again every minute, and right after it ends on its own.
  if (session && next && !onServicePage) {
    flagTimer = window.setTimeout(checkServiceFlag, Math.min(FLAG_REFRESH_MS, (session.ends - next.checked + 1) * 1000));
  }
}

/** Asks the server whether Service Mode is on, for the marker. Names no show, so it reads little. */
export function checkServiceFlag(): void {
  if (onServicePage) return;
  void load(() => {}, async current => {
    const next = await api<ServiceMode>('GET', serviceModeUrl);
    if (current() && !onServicePage) setServiceFlag(next);
  });
}
