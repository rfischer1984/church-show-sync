// The Users page: every account, adding one, and managing one.

import { $, h, emptyNote, messenger, sayOk } from './dom.js';
import { api, errorText, load, me, signedOut, type Current } from './api.js';
import { closeDialog, field, openDialog, showPassword, tickBox } from './dialog.js';
import { bytes, count } from './format.js';
import { showSharing } from './sharing.js';
import type { Account, AccountCreated, PasswordSet, User } from './types.js';

const accountsUrl = '/v1/admin/accounts';
const accountUrl = (id: string): string => accountsUrl + '/' + encodeURIComponent(id);
const usersMsg = $('users-msg');
const usersSay = messenger(usersMsg);

export function showUsers(): void {
  void load(usersSay, loadAccounts);
  showSharing();
}

export function resetUsers(): void {
  $('accounts').replaceChildren(emptyNote('Loading…'));
  usersSay('');
}

async function loadAccounts(current: Current): Promise<void> {
  const accounts = await api<Account[]>('GET', accountsUrl);
  if (!current()) return;
  renderAccounts(accounts);
}

function pill(text: string, kind: string): HTMLSpanElement {
  return h('span', { className: 'pill ' + kind, text });
}

function renderAccounts(accounts: Account[]): void {
  const box = $('accounts');
  if (!accounts.length) {
    box.replaceChildren(emptyNote('There are no accounts yet.'));
    return;
  }
  const self = me();
  const list = h('ul', { className: 'accounts' });
  for (const account of accounts) {
    const manage = h('button', { text: 'Manage', attrs: { type: 'button', 'aria-label': 'Manage ' + account.name } });
    manage.addEventListener('click', () => manageAccount(account));
    list.append(h('li', { className: 'account' + (account.disabled ? ' off' : '') },
      h('div', { className: 'account-name' },
        h('b', { text: account.name }),
        account.id === self?.id && pill('You', 'plain'),
        account.admin && pill('Admin', 'blue'),
        account.disabled && pill('Turned off', 'red'),
        h('small', { text: account.email }),
      ),
      h('div', { className: 'account-stat' }, h('span', { text: String(account.devices) }), h('small', { text: 'Signed-in computers' })),
      h('div', { className: 'account-stat' }, h('span', { text: bytes(account.storage_used) }), h('small', { text: 'Storage used' })),
      manage,
    ));
  }
  box.replaceChildren(h('p', { className: 'who', text: count(accounts.length, 'account', 'accounts') }), list);
}

function reload(message: string): void {
  sayOk(usersMsg, message);
  void load(usersSay, loadAccounts);
  showSharing();
}

/** After an admin turns off or demotes their own account, this page can't work for them any more. */
async function leaveIfNoLongerAdmin(account: User, change: { admin?: boolean; disabled?: boolean }): Promise<boolean> {
  if (account.id !== me()?.id || !(change.admin === false || change.disabled === true)) return false;
  await api('POST', '/v1/logout').catch(() => {});
  signedOut();
  return true;
}

async function changeAccount(account: User, change: { name?: string; admin?: boolean; disabled?: boolean }, done: string): Promise<void> {
  await api<User>('PATCH', accountUrl(account.id), change);
  closeDialog();
  if (await leaveIfNoLongerAdmin(account, change)) return;
  reload(done);
}

function manageAccount(account: Account): void {
  const self = account.id === me()?.id;
  const actions = h('div', { className: 'manage-actions' });
  const run = (work: () => Promise<void>) => async () => {
    const say = messenger($('dialog-msg'));
    say('');
    for (const button of actions.querySelectorAll('button')) button.disabled = true;
    try {
      await work();
    } catch (e) {
      say(errorText(e), true);
    } finally {
      for (const button of actions.querySelectorAll('button')) button.disabled = false;
    }
  };
  const add = (label: string, work: () => Promise<void> | void, danger = false): void => {
    const button = h('button', { className: danger ? 'danger' : '', text: label, attrs: { type: 'button' } });
    button.addEventListener('click', run(async () => { await work(); }));
    actions.append(button);
  };

  add('Rename', () => renameAccount(account));
  if (account.admin) {
    add('Remove Admin', async () => {
      if (self && !confirm('Remove your own admin rights? You\'ll be signed out of this page.')) return;
      await changeAccount(account, { admin: false }, account.name + ' is no longer an admin.');
    });
  } else {
    add('Make Admin', () => changeAccount(account, { admin: true }, account.name + ' is now an admin.'));
  }
  if (account.disabled) {
    add('Turn On', () => changeAccount(account, { disabled: false }, account.name + '\'s account is on again.'));
  } else {
    add('Turn Off', async () => {
      const question = self
        ? 'Turn off your own account? You\'ll be signed out and can\'t sign in again until another admin turns it on.'
        : 'Turn off ' + account.name + '\'s account? Their computers are signed out, and they can\'t sign in until you turn it on again.';
      if (!confirm(question)) return;
      await changeAccount(account, { disabled: true }, account.name + '\'s account is turned off.');
    }, true);
  }
  add('Reset Password', () => resetPassword(account));

  const details = h('p', { className: 'who', text: account.email + (account.admin ? ' · Admin' : '') + (account.disabled ? ' · Turned off' : '') });
  openDialog({ title: account.name, body: [details, actions] });
}

function renameAccount(account: User): void {
  const name = h('input', { attrs: { type: 'text', name: 'name', required: '', maxlength: '80', autocomplete: 'off', value: account.name } });
  openDialog({
    title: 'Rename ' + account.name,
    body: [field('Name', name)],
    submit: 'Save',
    run: async () => {
      await changeAccount(account, { name: name.value }, 'Renamed ' + account.name + ' to ' + name.value.trim() + '.');
    },
  });
}

/** A password field with a "Make one up" tick box that turns it off. */
function passwordChoice(): { nodes: Node[]; value: () => string | undefined } {
  const password = h('input', { attrs: { type: 'password', name: 'password', autocomplete: 'new-password', minlength: '10', maxlength: '200' } });
  const makeOne = h('input', { attrs: { type: 'checkbox', name: 'make-one-up' } });
  makeOne.checked = true;
  password.disabled = true;
  makeOne.addEventListener('change', () => {
    password.disabled = makeOne.checked;
    password.required = !makeOne.checked;
    if (!makeOne.checked) password.focus();
  });
  const box = tickBox('Make one up', makeOne);
  return {
    nodes: [box, field('Password', password)],
    value: () => (makeOne.checked ? undefined : password.value),
  };
}

function resetPassword(account: User): void {
  const choice = passwordChoice();
  openDialog({
    title: 'Reset password',
    body: [h('p', { text: 'This signs out all computers for ' + account.name + '.' }), ...choice.nodes],
    submit: 'Reset Password',
    run: async () => {
      const result = await api<PasswordSet>('POST', accountUrl(account.id) + '/password', { password: choice.value() });
      if (account.id === me()?.id) {
        // The server signed out every device of this account, this page included.
        signedOut();
        if (result.password) showPassword('New password', 'Your new password. Sign in with it again.', result.password);
        return false;
      }
      reload('Reset the password for ' + account.name + '. Their computers were signed out.');
      if (!result.password) return true;
      showPassword('New password', 'Pass this password on to ' + account.name + ' (' + account.email + ').', result.password);
      return false;
    },
  });
}

function addAccount(): void {
  const name = h('input', { attrs: { type: 'text', name: 'name', required: '', maxlength: '80', autocomplete: 'off' } });
  const email = h('input', { attrs: { type: 'email', name: 'email', required: '', autocomplete: 'off' } });
  const admin = h('input', { attrs: { name: 'admin' } });
  const choice = passwordChoice();
  openDialog({
    title: 'Add account',
    body: [field('Name', name), field('Email', email), tickBox('Admin', admin), ...choice.nodes],
    submit: 'Add Account',
    run: async () => {
      const created = await api<AccountCreated>('POST', accountsUrl, {
        name: name.value, email: email.value.trim(), admin: admin.checked, password: choice.value(),
      });
      reload('Added ' + created.user.name + ' (' + created.user.email + ').');
      if (!created.password) return true;
      showPassword('Account added', 'Pass this password on to ' + created.user.name + ' (' + created.user.email + ').', created.password);
      return false;
    },
  });
}

$('add-account').addEventListener('click', addAccount);
