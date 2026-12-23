// Sharing (on the Users page): a person's media folders shared with other people.

import { $, actionButton, emptyNote, h, messenger, nameAndEmail } from './dom.js';
import { adminAction, api, type Current } from './api.js';
import { personLabel } from './format.js';
import type { Account, Folder, Share } from './types.js';

const sharesUrl = '/v1/admin/shares';
const shareMessage = messenger($('share-msg'));

function shareAction(action: (current: Current) => Promise<void>): Promise<void> {
  return adminAction('share-fields', shareMessage, action);
}

export function showSharing(): void {
  void shareAction(loadSharing);
}

export function resetSharing(): void {
  $('share-owner').replaceChildren();
  const folder = $<HTMLSelectElement>('share-folder');
  folder.replaceChildren();
  folder.disabled = true;
  $<HTMLButtonElement>('share-btn').disabled = true;
  $('shares').replaceChildren();
  $<HTMLFieldSetElement>('share-fields').disabled = false;
  shareMessage('');
}

async function loadSharing(current: Current): Promise<void> {
  const [accounts, shares] = await Promise.all([api<Account[]>('GET', '/v1/admin/accounts'), api<Share[]>('GET', sharesUrl)]);
  if (!current()) return;
  const picker = $<HTMLSelectElement>('share-owner');
  const selected = picker.value;
  picker.replaceChildren(new Option('Choose a person', ''), ...accounts.map(account => new Option(personLabel(account), account.id)));
  if (accounts.some(account => account.id === selected)) picker.value = selected;
  renderShares(shares, accounts);
  await loadShareFolders(current);
}

async function loadShareFolders(current: Current): Promise<void> {
  const owner = $<HTMLSelectElement>('share-owner').value;
  const picker = $<HTMLSelectElement>('share-folder');
  picker.replaceChildren();
  picker.disabled = true;
  $<HTMLButtonElement>('share-btn').disabled = true;
  if (!owner) return;
  const folders = await api<Folder[]>('GET', '/v1/admin/accounts/' + encodeURIComponent(owner) + '/folders');
  if (!current() || $<HTMLSelectElement>('share-owner').value !== owner) return;
  picker.replaceChildren(new Option(folders.length ? 'Choose a folder' : 'No folders', ''), ...folders.map(folder => new Option(folder.name, folder.id)));
  picker.disabled = !folders.length;
}

function renderShares(shares: Share[], accounts: Account[]): void {
  const box = $('shares');
  if (!shares.length) {
    box.replaceChildren(emptyNote('Nothing is shared yet.'));
    return;
  }
  box.replaceChildren(...shares.map((share, index) => renderShare(share, index, accounts)));
}

function renderShare(share: Share, index: number, accounts: Account[]): HTMLElement {
  const block = h('div', { className: 'share' }, h('h3', { text: 'Shared by ' + personLabel(share.owner) }));
  const shareUrl = sharesUrl + '/' + encodeURIComponent(share.space_id);

  const folders = h('table');
  folders.innerHTML = '<thead><tr><th scope="col">Folder</th><th scope="col"><span class="visually-hidden">Actions</span></th></tr></thead>';
  const folderRows = folders.createTBody();
  for (const folder of share.folders) {
    const row = folderRows.insertRow();
    row.insertCell().textContent = folder.name;
    row.insertCell().append(actionButton('Stop sharing', () => {
      if (!confirm('Stop sharing ' + folder.name + '? The people below lose it.')) return;
      void shareAction(async current => {
        await api('DELETE', shareUrl + '/folders/' + encodeURIComponent(folder.id), null, false);
        if (current()) await loadSharing(current);
      });
    }, true));
  }
  if (!share.folders.length) folderRows.insertRow().insertCell().textContent = 'No folders.';

  const people = h('table');
  people.innerHTML = '<thead><tr><th scope="col">People</th><th scope="col"><span class="visually-hidden">Actions</span></th></tr></thead>';
  const peopleRows = people.createTBody();
  for (const member of share.members) {
    const row = peopleRows.insertRow();
    const name = row.insertCell();
    name.className = 'team-member-name';
    name.append(nameAndEmail(member.name, member.email));
    row.insertCell().append(actionButton('Remove', () => {
      if (!confirm('Remove ' + personLabel(member) + ' from this share?')) return;
      void shareAction(async current => {
        await api('DELETE', shareUrl + '/members/' + encodeURIComponent(member.id), null, false);
        if (current()) await loadSharing(current);
      });
    }, true));
  }
  if (!share.members.length) peopleRows.insertRow().insertCell().textContent = 'No one yet.';
  block.append(folders, people);

  const taken = new Set([share.owner.id, ...share.members.map(member => member.id)]);
  const candidates = accounts.filter(account => !taken.has(account.id));
  if (candidates.length) {
    const id = 'share-add-' + index;
    const select = h('select', { attrs: { id, required: '' } });
    select.append(new Option('Choose a person', ''), ...candidates.map(account => new Option(personLabel(account), account.id)));
    const form = h('form', { className: 'team-form' },
      h('label', { text: 'Add a person', attrs: { for: id } }),
      select,
      h('button', { text: 'Add', attrs: { type: 'submit' } }),
    );
    form.addEventListener('submit', event => {
      event.preventDefault();
      if (!select.value) return;
      void shareAction(async current => {
        await api('PUT', shareUrl + '/members/' + encodeURIComponent(select.value), null, false);
        if (current()) await loadSharing(current);
      });
    });
    block.append(form);
  }
  return block;
}

$('share-owner').addEventListener('change', () => void shareAction(loadShareFolders));
$('share-folder').addEventListener('change', () => {
  $<HTMLButtonElement>('share-btn').disabled = !$<HTMLSelectElement>('share-folder').value;
});
$('share-btn').addEventListener('click', () => {
  const ownerId = $<HTMLSelectElement>('share-owner').value;
  const folderId = $<HTMLSelectElement>('share-folder').value;
  if (!ownerId || !folderId) return;
  const name = $<HTMLSelectElement>('share-folder').selectedOptions[0]?.text ?? '';
  void shareAction(async current => {
    await api('POST', sharesUrl, { owner_id: ownerId, folder_id: folderId });
    if (!current()) return;
    await loadSharing(current);
    if (current()) shareMessage('Shared ' + name + '. Add people below.');
  });
});
