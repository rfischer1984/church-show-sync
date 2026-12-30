// Making the first admin, shown instead of sign-in while the server has no accounts.

import { $ } from './dom.js';
import { api, ApiError, errorText, keepToken } from './api.js';
import { showComputer } from './computer.js';
import type { LocalInfo, Login, SetupNeeded } from './types.js';

/**
 * The Setup Code, when the server's own computer opened this page from the Start menu. Browsers don't
 * send this part of an address anywhere. It's taken out of the address and the history right away.
 */
const CODE_START = '#setup=';
let codeFromAddress = '';
if (location.hash.startsWith(CODE_START)) {
  codeFromAddress = location.hash.slice(CODE_START.length);
  history.replaceState(null, '', location.pathname + location.search);
  if (!/^[A-Za-z0-9-]{12,20}$/.test(codeFromAddress)) codeFromAddress = '';
}

/** An installed server gets its name here. With Docker that's in Settings. */
let namesServer = false;

/** Shows the setup form when the server has no accounts. False when it has, or didn't answer. */
export async function showSetupIfNeeded(): Promise<boolean> {
  let setup: SetupNeeded;
  try {
    setup = await api<SetupNeeded>('GET', '/v1/setup');
  } catch {
    return false;
  }
  if (!setup.needed) return false;
  namesServer = setup.server_name !== undefined;
  for (const box of $('setup').querySelectorAll<HTMLElement>('[data-with]')) box.hidden = (box.dataset.with === 'installed') !== namesServer;
  $<HTMLInputElement>('setup-server').value = setup.server_name ?? '';
  if (codeFromAddress) {
    $<HTMLInputElement>('setup-code').value = codeFromAddress;
    $('setup-code-help').textContent = 'Filled in for you.';
  }
  document.title = 'Set Up · Church Show Sync';
  $('signin').hidden = true;
  $('setup').hidden = false;
  return true;
}

export function hideSetup(): void {
  $('setup').hidden = true;
  $('next').hidden = true;
  $<HTMLFormElement>('setup-form').reset();
  $('setup-msg').textContent = '';
}

/** Tells the first admin of an installed server how other computers find it. */
async function showNextSteps(done: () => Promise<void>): Promise<void> {
  const local = await api<LocalInfo>('GET', '/v1/admin/local');
  if (!local.on) return done();
  document.title = 'Next Steps · Church Show Sync';
  $('next-steps').hidden = !!local.problem;
  $('next-problem').hidden = !local.problem;
  $('next-problem-text').textContent = local.problem;
  $('next-name').textContent = local.name;
  const code = local.server_code ?? '';
  $('next-code').textContent = code;
  $('next-code').setAttribute('aria-label', 'Server Code: ' + code.split('-').map(part => [...part].join(' ')).join(', '));
  hideSetup();
  $('next').hidden = false;
  $('next-title').focus();
  $('next-btn').onclick = () => void done();
  await showComputer('next-computer').catch(() => {});
}

/** `done` runs once the new admin is signed in, `closed` when someone else made an account first. */
export function setUpSetup(done: () => Promise<void>, closed: (message: string) => void): void {
  $('setup-form').addEventListener('submit', async event => {
    event.preventDefault();
    const password = $<HTMLInputElement>('setup-password');
    const repeat = $<HTMLInputElement>('setup-repeat');
    const code = $<HTMLInputElement>('setup-code');
    const message = $('setup-msg');
    message.textContent = '';
    if (password.value !== repeat.value) {
      message.textContent = 'The passwords don\'t match. Type the same password in both boxes.';
      repeat.focus();
      return;
    }
    const button = $<HTMLButtonElement>('setup-btn');
    button.disabled = true;
    try {
      const result = await api<Login>('POST', '/v1/setup', {
        name: $<HTMLInputElement>('setup-name').value,
        email: $<HTMLInputElement>('setup-email').value,
        password: password.value,
        code: code.value,
        ...namesServer ? { server_name: $<HTMLInputElement>('setup-server').value } : {},
      });
      codeFromAddress = '';
      keepToken(result.token);
      if (namesServer) await showNextSteps(done).catch(done);
      else await done();
    } catch (e) {
      if (e instanceof ApiError && e.status === 409) {
        closed(errorText(e));
      } else {
        message.textContent = errorText(e);
        if (e instanceof ApiError && e.status === 403) code.focus();
      }
    } finally {
      button.disabled = false;
    }
  });
}
