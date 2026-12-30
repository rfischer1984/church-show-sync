// Settings, Local Connections: computers on the church's own network, the Server Code they
// compare, and what the server tells them about itself.

import { $, actionButton, fact, h, messenger, sayOk } from './dom.js';
import { adminAction, api, load, newest } from './api.js';
import { when } from './format.js';
import type { LocalInfo } from './types.js';

const localUrl = '/v1/admin/local';
const localBox = $('local-msg');
const localSay = messenger(localBox);
const localRequests = newest();

const onInput = $<HTMLInputElement>('local-on');
const announceInput = $<HTMLInputElement>('local-announce');
const nameInput = $<HTMLInputElement>('local-name');
const webInput = $<HTMLInputElement>('local-web');
const localControls = [onInput, announceInput, nameInput, webInput];

interface LocalSave {
  on?: boolean;
  clear?: boolean;
  announce?: boolean;
  name?: string;
  web_address?: string;
}

/** The settings the page last loaded, to tell what the admin changed. */
let loadedLocal: LocalInfo | null = null;

function localChanges(): LocalSave {
  const was = loadedLocal;
  const changes: LocalSave = {};
  if (!was) return changes;
  if (onInput.checked !== was.on) changes.on = onInput.checked;
  if (announceInput.checked !== was.announce) changes.announce = announceInput.checked;
  if (nameInput.value.trim() !== was.name) changes.name = nameInput.value.trim();
  if (webInput.value.trim() !== was.web_address) changes.web_address = webInput.value.trim();
  return changes;
}

/** This page's own address, when it looks like one that works away from church. */
function pageAddress(): string {
  const host = location.hostname;
  const near = !host.includes('.') || /^[\d.]+$/.test(host) || host.includes(':') || /\.(local|localhost|lan|internal|home\.arpa|test)$/.test(host);
  return location.protocol === 'https:' && !near ? location.origin : '';
}

function updateLocal(): void {
  $<HTMLButtonElement>('local-save').disabled = !Object.keys(localChanges()).length;
  const address = pageAddress();
  const filled = !!loadedLocal && !loadedLocal.web_address && !!address && webInput.value.trim() === address;
  $('local-web-unsaved').textContent = filled ? 'Filled in from the address of this page. It isn\'t saved until you choose Save.' : '';
}

/** Whether the admin changed something. The Web Address the page filled in doesn't count. */
function adminChanged(): boolean {
  const changes = localChanges();
  if (!loadedLocal?.web_address && changes.web_address === pageAddress()) delete changes.web_address;
  return Object.keys(changes).length > 0;
}

/** What the server does now. It doesn't touch the controls. */
function showLocalState(info: LocalInfo): void {
  $('local-warning').hidden = !info.problem;
  $('local-no-web').hidden = !info.on || !!info.web_address;
  $('local-problem').textContent = info.problem;
  const code = info.server_code ?? '';
  $('local-code-box').hidden = !code;
  $('local-code').textContent = code;
  // Read out one character at a time.
  $('local-code').setAttribute('aria-label', 'Server Code: ' + code.split('-').map(part => [...part].join(' ')).join(', '));
  const state = info.problem ? h('span', { className: 'red', text: 'Not working' }) : info.on ? h('span', { className: 'green', text: 'On' }) : 'Off';
  const facts = [fact('Status', state)];
  if (code) {
    const addresses: Node[] = info.addresses.map(address => h('div', { text: address }));
    addresses.push(h('small', { text: info.address_from_setup ? 'From the server\'s setup file (SYNC_LOCAL_ADDRESS).'
      : 'If the server runs in Docker, set SYNC_LOCAL_ADDRESS in its setup file to that computer\'s own address.' }));
    if (!info.addresses.length) addresses.unshift(h('div', { text: 'None. The server isn\'t on a network.' }));
    facts.push(fact('Local address', ...addresses));
  }
  $('local-facts').replaceChildren(...facts);

  const source = $('local-on-source');
  const setup = info.setup ? 'On' : 'Off';
  if (info.source === 'saved') {
    const back = actionButton((info.setup_source === 'env' ? 'Use setup file value' : 'Use default') + ' (' + setup + ')', () => saveLocal({ clear: true }));
    back.classList.add('link');
    source.replaceChildren(h('small', { text: 'Set here. ' }), back);
  } else {
    source.replaceChildren(h('small', { text: info.source === 'env' ? 'From the server\'s setup file.' : 'Default.' }));
  }
  $('local-source').replaceChildren(info.updated
    ? h('small', { text: 'Last changed here' + (info.updated_by ? ' by ' + info.updated_by : '') + ', ' + when(info.updated) + '.' }) : '');
}

function fillLocal(info: LocalInfo): void {
  loadedLocal = info;
  onInput.checked = info.on;
  announceInput.checked = info.announce;
  nameInput.value = info.name;
  webInput.value = info.web_address;
  showLocalState(info);
  updateLocal();
}

/** Loads the card. Changes the admin hasn't saved stay. */
export function showLocal(): void {
  localSay('');
  const still = localRequests.next();
  void load(localSay, async current => {
    const info = await api<LocalInfo>('GET', localUrl);
    if (!current() || !still()) return;
    if (adminChanged()) {
      showLocalState(info);
      return;
    }
    fillLocal(info);
    if (!info.web_address) webInput.value = pageAddress();
    updateLocal();
  });
}

export function resetLocal(): void {
  localRequests.drop();
  loadedLocal = null;
  localSay('');
  for (const box of [onInput, announceInput]) box.checked = false;
  for (const box of [nameInput, webInput]) box.value = '';
  $('local-warning').hidden = true;
  $('local-no-web').hidden = true;
  $('local-code-box').hidden = true;
  $('local-code').textContent = '';
  $('local-code').removeAttribute('aria-label');
  for (const id of ['local-facts', 'local-on-source', 'local-source']) $(id).replaceChildren();
  updateLocal();
}

function saveLocal(changes: LocalSave): void {
  void adminAction('local-fields', localSay, async current => {
    const info = await api<LocalInfo>('PUT', localUrl, changes);
    if (!current()) return;
    localRequests.drop();
    // Going back to the setup file's value leaves the other boxes as they are.
    const others = changes.clear ? localChanges() : {};
    fillLocal(info);
    if (others.announce !== undefined) announceInput.checked = others.announce;
    if (others.name !== undefined) nameInput.value = others.name;
    if (others.web_address !== undefined) webInput.value = others.web_address;
    updateLocal();
    if (info.problem) localSay('Saved, but Local Connections don\'t work yet. The reason is above.', true);
    else sayOk(localBox, 'Saved. Local Connections are ' + (info.on ? 'on. The Server Code is at the top of this card.' : 'off.'));
  });
}

for (const control of localControls) control.addEventListener('input', updateLocal);
$('local-save').addEventListener('click', () => saveLocal(localChanges()));
