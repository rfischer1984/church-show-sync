// The Shows page: Church Show's services in Team Libraries as cards (Upcoming, Past, No date),
// and one show's page (#shows/{team}/{id}) with its version history and files. Read only.

import { $, h, emptyNote, fact, messenger, table } from './dom.js';
import { activityList } from './activity.js';
import { api, load, newest, type Current } from './api.js';
import { bytes, count, groupShows, occurrence, serviceDate, serviceTime, showName, today, when, type ShowGroups } from './format.js';
import type { AdminShow, AdminShowDetails, AdminShows } from './types.js';

const showsUrl = '/v1/admin/shows';
const showPath = (team: string, id: string): string => encodeURIComponent(team) + '/' + encodeURIComponent(id);
const showsSay = messenger($('shows-msg'));
const showSay = messenger($('show-msg'));

type Tab = 'upcoming' | 'past' | 'undated';
const TABS: Tab[] = ['upcoming', 'past', 'undated'];
let tab: Tab = 'upcoming';
let shows: AdminShow[] = [];

/** Shows the cards, or one show's page when the address names it. */
export function showShows(path: string[]): void {
  const [team, id] = path;
  const detail = Boolean(team && id);
  $('shows-list-view').hidden = detail;
  $('show-view').hidden = !detail;
  $('page-shows').setAttribute('aria-labelledby', detail ? 'show-title' : 'shows-title');
  if (team && id) {
    void showShow(team, id);
    return;
  }
  clearShow();
  showsSay('');
  void load(showsSay, loadShows);
}

export function resetShows(): void {
  shows = [];
  tab = 'upcoming';
  $<HTMLInputElement>('shows-search').value = '';
  $('shows').replaceChildren(emptyNote('Loading…'));
  clearShow();
  showsSay('');
  renderTabs();
}

async function loadShows(current: Current): Promise<void> {
  const list = await api<AdminShows>('GET', showsUrl);
  if (!current()) return;
  shows = list.shows;
  renderShows();
}

function renderTabs(groups?: ShowGroups): void {
  for (const name of TABS) {
    const button = $('shows-tab-' + name);
    button.setAttribute('aria-pressed', String(name === tab));
    const badge = button.querySelector('span');
    if (badge) badge.textContent = groups ? String(groups[name].length) : '';
  }
}

function showCard(show: AdminShow): HTMLElement {
  const link = h('a', { text: showName(show), attrs: { href: '#shows/' + showPath(show.team_id, show.id) } });
  const stats = h('div', { className: 'stats' },
    h('span', { text: count(show.files, 'file', 'files') }),
    show.files > 0 && h('span', { text: bytes(show.size) }),
    h('span', { text: 'Version ' + show.revision }),
    h('span', { text: count(show.versions, 'saved version', 'saved versions') }),
  );
  return h('article', { className: 'show' },
    h('div', { className: 'show-head' }, h('h2', {}, link), h('span', { className: 'pill blue', text: show.team_name })),
    h('p', { className: 'muted', text: occurrence(show) || 'No date' }),
    stats,
    h('p', { className: 'who', text: 'Owner: ' + show.owner_name + ' · Saved ' + when(show.updated_at) + ' by ' + show.updated_by }),
  );
}

function renderShows(): void {
  const groups = groupShows(shows, today());
  renderTabs(groups);
  const box = $('shows');
  if (!shows.length) {
    box.replaceChildren(emptyNote('There are no shows yet. Shows appear here when someone saves a service to a Team Library in Church Show.'));
    return;
  }
  const search = $<HTMLInputElement>('shows-search').value.trim().toLocaleLowerCase();
  const list = groups[tab].filter(show => !search
    || [show.name, show.team_name, show.owner_name].some(text => text.toLocaleLowerCase().includes(search)));
  if (!list.length) {
    const empty = search ? 'No shows match that search.' : tab === 'upcoming' ? 'No upcoming shows.' : tab === 'past' ? 'No past shows.' : 'Every show has a date.';
    box.replaceChildren(emptyNote(empty));
    return;
  }
  box.replaceChildren(h('div', { className: 'show-list' }, ...list.map(showCard)));
}

for (const name of TABS) {
  $('shows-tab-' + name).addEventListener('click', () => {
    tab = name;
    renderShows();
  });
}
$('shows-search').addEventListener('input', renderShows);
$('refresh-shows').addEventListener('click', () => {
  showsSay('');
  void load(showsSay, loadShows);
});

// ------------------------------------------------------------------ one show

/** A late answer for an earlier address isn't shown. */
const showRequests = newest();

function clearShow(): void {
  showRequests.drop();
  $('show-crumb').textContent = '';
  $('show-title').textContent = '';
  $('show-sub').textContent = '';
  $('show-facts').replaceChildren();
  $('show-history').replaceChildren();
  $('show-files').replaceChildren();
  $('show-activity').replaceChildren();
  $('show-body').hidden = true;
  showSay('');
}

async function showShow(team: string, id: string): Promise<void> {
  clearShow();
  const latest = showRequests.next();
  $('show-title').textContent = 'Loading…';
  await load(text => {
    if (!latest()) return;
    $('show-title').textContent = 'Show';
    showSay(text, true);
  }, async current => {
    const show = await api<AdminShowDetails>('GET', showsUrl + '/' + showPath(team, id));
    if (current() && latest()) renderShow(show);
  });
}

function renderShow(show: AdminShowDetails): void {
  const name = showName(show);
  document.title = name + ' · Shows · Church Show Sync';
  $('show-crumb').textContent = name;
  $('show-title').textContent = name;
  $('show-sub').textContent = [show.team_name, occurrence(show)].filter(Boolean).join(' · ');
  $('show-facts').replaceChildren(
    fact('Team', show.team_name),
    fact('Owner', show.owner_name),
    fact('Date', show.date ? serviceDate(show.date) : 'No date'),
    fact('Time', show.time ? serviceTime(show.time) : 'No time'),
    fact('Last saved', when(show.updated_at) + ' by ' + show.updated_by),
    fact('Files', count(show.files, 'file', 'files') + (show.files ? ' · ' + bytes(show.size) : '')),
  );
  $('show-history').replaceChildren(show.history.length
    ? table(['Version', 'Saved by', 'Saved'], show.history.map(v => [
      v.revision === show.revision ? h('span', {}, 'Version ' + v.revision + ' ', h('span', { className: 'pill plain', text: 'Current' })) : 'Version ' + v.revision,
      v.updated_by,
      when(v.updated_at),
    ]))
    : emptyNote('No saved versions.'));
  $('show-files').replaceChildren(show.attachments.length
    ? table(['File', 'Size'], show.attachments.map(f => [f.name || 'Unnamed file', f.size ? bytes(f.size) : 'Not on the server']))
    : emptyNote('No attached files.'));
  $('show-activity').replaceChildren(activityList(show.activity));
  $('show-body').hidden = false;
}
