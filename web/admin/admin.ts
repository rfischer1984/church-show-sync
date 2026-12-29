// The admin page: signing in, the sidebar and the pages behind #dashboard, #shows and so on.
// An address can name something inside a page: #devices/{id}, #shows/{team}/{id}.

import { $, fillIcons } from './dom.js';
import { api, errorText, forgetToken, keepMe, keepToken, onSignedOut, sessionToken } from './api.js';
import { closeDialog, setUpDialog } from './dialog.js';
import { loadHealth, resetDashboard, showDashboard } from './dashboard.js';
import { resetDevices, showDevices } from './devices.js';
import { dropZone, loadReleases, resetPublishing } from './releases.js';
import { checkServiceFlag, hideServiceMode, resetServiceMode, showServiceMode } from './service-mode.js';
import { resetSharing } from './sharing.js';
import { hideActivity, resetActivity, showActivity } from './sync-activity.js';
import { resetSettings, showSettings } from './settings.js';
import { hideSetup, setUpSetup, showSetupIfNeeded } from './setup.js';
import { resetShows, showShows } from './shows.js';
import { resetTeams, showTeams } from './teams.js';
import { resetUsers, showUsers } from './users.js';
import type { Login, Me } from './types.js';

interface Page {
  title: string;
  /** Shows the page; `path` is what the address has after the page name. */
  show: (path: string[]) => void;
  /** Runs when the address moves to another page, to stop what `show` started. */
  hide?: () => void;
}

const pages: Record<string, Page> = {
  dashboard: { title: 'Dashboard', show: showDashboard },
  shows: { title: 'Shows', show: showShows },
  devices: { title: 'Devices', show: showDevices },
  'service-mode': { title: 'Service Mode', show: showServiceMode, hide: hideServiceMode },
  activity: { title: 'Sync Activity', show: showActivity, hide: hideActivity },
  users: { title: 'Users', show: showUsers },
  teams: { title: 'Teams', show: showTeams },
  updates: { title: 'Updates', show: () => void loadReleases() },
  settings: { title: 'Settings', show: showSettings },
};

/** The page the address names and the rest of the address. */
function address(): { name: string; path: string[] } {
  const [name = '', ...rest] = location.hash.slice(1).split('/');
  if (!Object.hasOwn(pages, name)) return { name: 'dashboard', path: [] };
  const path: string[] = [];
  for (const part of rest) {
    try {
      path.push(decodeURIComponent(part));
    } catch {
      return { name, path: [] };
    }
  }
  return { name, path };
}

let signedIn = false;
/** The page on screen, so it can be told when the address leaves it. */
let pageShown = '';

/** Shows the page named in the address and loads its data. */
function route(moveFocus: boolean): void {
  if (!signedIn) return;
  const { name, path } = address();
  const page = pages[name];
  if (!page) return;
  if (pageShown !== name) pages[pageShown]?.hide?.();
  pageShown = name;
  for (const other of Object.keys(pages)) $('page-' + other).hidden = other !== name;
  for (const link of document.querySelectorAll<HTMLAnchorElement>('#rail a[href^="#"]')) {
    if (link.getAttribute('href') === '#' + name) link.setAttribute('aria-current', 'page');
    else link.removeAttribute('aria-current');
  }
  document.title = page.title + ' · Church Show Sync';
  setMenu(false);
  page.show(path);
  checkServiceFlag();
  if (moveFocus) {
    const section = $('page-' + name);
    (section.querySelector<HTMLElement>('.view:not([hidden]) h1') ?? section.querySelector<HTMLElement>('h1'))?.focus();
  }
}

// ------------------------------------------------------------------ the menu on small screens

function setMenu(open: boolean): void {
  $('rail').classList.toggle('open', open);
  $('menu').setAttribute('aria-expanded', String(open));
}

$('menu').addEventListener('click', () => setMenu(!$('rail').classList.contains('open')));
document.addEventListener('keydown', event => {
  if (event.key === 'Escape' && $('rail').classList.contains('open')) {
    setMenu(false);
    $('menu').focus();
  }
});
window.addEventListener('hashchange', () => route(true));

// ------------------------------------------------------------------ signing in and out

function showSignedOut(): void {
  signedIn = false;
  pages[pageShown]?.hide?.();
  pageShown = '';
  forgetToken();
  closeDialog();
  resetDashboard();
  resetPublishing();
  resetShows();
  resetDevices();
  resetServiceMode();
  resetActivity();
  resetUsers();
  resetSharing();
  resetTeams();
  resetSettings();
  setMenu(false);
  document.title = 'Sign In · Church Show Sync';
  $('shell').hidden = true;
  hideSetup();
  $('signin').hidden = false;
}

/** Shows setup when the server has no accounts yet, and sign-in otherwise. */
async function showSetupOrSignIn(): Promise<void> {
  if (!(await showSetupIfNeeded())) showSignedOut();
}

async function start(moveFocus = false): Promise<void> {
  if (!sessionToken()) return showSetupOrSignIn();
  try {
    const current = await api<Me>('GET', '/v1/me');
    if (!current.user.admin) {
      await api('POST', '/v1/logout').catch(() => {});
      showSignedOut();
      $('signin-msg').textContent = 'That account isn\'t an admin. Sign in with an admin account.';
      return;
    }
    keepMe(current.user, current.device_id);
    $('who').textContent = current.user.name + ' (' + current.user.email + ')';
    $('signin').hidden = true;
    hideSetup();
    $('shell').hidden = false;
    signedIn = true;
    route(moveFocus);
  } catch {
    showSignedOut();
    await showSetupIfNeeded();
  }
}

$('signin-form').addEventListener('submit', async event => {
  event.preventDefault();
  const button = $<HTMLButtonElement>('signin-btn');
  button.disabled = true;
  $('signin-msg').textContent = '';
  try {
    const result = await api<Login>('POST', '/v1/login', {
      email: $<HTMLInputElement>('email').value.trim(),
      password: $<HTMLInputElement>('password').value,
      app: 'suite-admin',
      device: 'Admin page',
    });
    keepToken(result.token);
    $<HTMLInputElement>('password').value = '';
    await start();
  } catch (e) {
    $('signin-msg').textContent = errorText(e);
  }
  button.disabled = false;
});

async function signOut(): Promise<void> {
  await api('POST', '/v1/logout').catch(() => {});
  showSignedOut();
}

for (const button of document.querySelectorAll<HTMLButtonElement>('[data-sign-out]')) {
  button.addEventListener('click', () => void signOut());
}

onSignedOut(showSignedOut);
setUpSetup(() => start(true), message => {
  showSignedOut();
  $('signin-msg').textContent = message;
});
fillIcons(document);
setUpDialog();
$('dash-publish').append(dropZone('dash'));
$('updates-publish').append(dropZone('updates'));
void loadHealth();
void start();
