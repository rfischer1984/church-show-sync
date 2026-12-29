// Settings, Backups: the Second Copy, the same backups in another folder an admin chose.

import { $, actionButton, fact, h, messenger, sayOk } from './dom.js';
import { adminAction, api, ApiError, load, newest } from './api.js';
import { openDialog } from './dialog.js';
import { failingWords, failureReason, lastGood } from './backup-status.js';
import { showSpaceInSettings } from './disk-space.js';
import { when } from './format.js';
import type { BackupsInfo } from './types.js';

const copyUrl = '/v1/admin/second-copy';
const copyBox = $('copy-msg');
const copySay = messenger(copyBox);
const copyInput = $<HTMLInputElement>('copy-folder');
const copyRequests = newest();
const COPY_CHECK_MS = 3000;

let loadedFolder = '';
let copyTimer = 0;

function updateCopyButtons(): void {
  // A folder that stopped working can be chosen again, such as for a new drive.
  $<HTMLButtonElement>('copy-save').disabled = copyInput.value.trim() === '';
  $<HTMLButtonElement>('copy-off').disabled = loadedFolder === '';
}

/** Shows the Second Copy. A folder the admin is typing stays, unless `saved`. */
export function showSecondCopy(info: BackupsInfo, saved = false): void {
  const copy = info.second_copy;
  const status = info.status.second_copy;
  const typing = !saved && copyInput.value.trim() !== loadedFolder;
  loadedFolder = copy.folder;
  if (!typing) copyInput.value = copy.folder;

  const state = copy.running ? 'Copying…'
    : status.failure ? h('span', { className: 'red', text: 'Failing' })
    : status.last_good ? h('span', { className: 'green', text: 'Working' }) : 'No copy made yet';
  $('copy-facts').replaceChildren(...copy.folder
    ? [fact('Second Copy', state), fact('Last good Second Copy', lastGood(status, false)),
      fact('Last weekly check', copy.checking ? 'Checking now' : status.last_check ? when(status.last_check) : 'None yet'), fact('Second Copy folder', copy.folder)]
    : [fact('Second Copy', 'Off')]);
  $('copy-warning').hidden = !status.failure;
  $('copy-warning-since').textContent = failingWords(status);
  $('copy-warning-reason').textContent = failureReason(status);
  // While it fails, the disk it was seen on may be the one the drive is missing from.
  $('copy-same-disk').hidden = !copy.same_disk || !!status.failure;

  const source = $('copy-source');
  if (copy.source === 'saved') {
    source.replaceChildren(h('small', { text: 'Set here' + (copy.updated_by ? ' by ' + copy.updated_by : '') + (copy.updated ? ', ' + when(copy.updated) : '') + '. ' }));
    if (copy.setup) {
      const back = actionButton('Use setup file value (' + copy.setup + ')', () => saveSecondCopy({ clear: true }));
      back.classList.add('link');
      source.append(back);
    }
  } else {
    source.replaceChildren(h('small', { text: copy.source === 'env' ? 'From the server\'s setup file (SYNC_BACKUP_COPY_DIR).' : 'Default.' }));
  }
  showSpaceInSettings(info);
  updateCopyButtons();

  window.clearTimeout(copyTimer);
  copyTimer = copy.running ? window.setTimeout(checkSecondCopy, COPY_CHECK_MS) : 0;
}

/** Looks again while a copy runs and the Settings page is open. */
function checkSecondCopy(): void {
  copyTimer = 0;
  if ($('page-settings').hidden) return;
  const still = copyRequests.next();
  void load(copySay, async current => {
    const info = await api<BackupsInfo>('GET', '/v1/admin/backups');
    if (current() && still()) showSecondCopy(info);
  });
}

export function resetSecondCopy(): void {
  copyRequests.drop();
  window.clearTimeout(copyTimer);
  copyTimer = 0;
  loadedFolder = '';
  copyInput.value = '';
  copySay('');
  $('copy-facts').replaceChildren();
  $('copy-source').replaceChildren();
  $('copy-warning').hidden = true;
  $('copy-same-disk').hidden = true;
  updateCopyButtons();
}

interface CopySave {
  folder?: string;
  clear?: boolean;
  confirm?: boolean;
}

async function sendSecondCopy(body: CopySave): Promise<void> {
  const info = await api<BackupsInfo>('PUT', copyUrl, body);
  copyRequests.drop();
  showSecondCopy(info, true);
  sayOk(copyBox, info.second_copy.folder ? 'Saved. Backups are copied there now, and after each backup.' : 'The Second Copy is off. The files already copied are still in the folder.');
}

function saveSecondCopy(body: CopySave): void {
  void adminAction('copy-fields', copySay, async current => {
    try {
      await sendSecondCopy(body);
    } catch (e) {
      if (!(e instanceof ApiError) || e.status !== 409 || !current()) throw e;
      openDialog({
        title: 'Use this folder?',
        body: [h('p', { text: e.message })],
        submit: 'Use This Folder',
        danger: true,
        run: () => sendSecondCopy({ ...body, confirm: true }),
      });
    }
  });
}

copyInput.addEventListener('input', updateCopyButtons);
$('copy-save').addEventListener('click', () => saveSecondCopy({ folder: copyInput.value.trim() }));
$('copy-off').addEventListener('click', () => saveSecondCopy({ folder: '' }));
