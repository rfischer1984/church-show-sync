// Making the first admin, shown instead of sign-in while the server has no accounts.

import { $ } from './dom.js';
import { api, ApiError, errorText, keepToken } from './api.js';
import type { Login, SetupNeeded } from './types.js';

/** Shows the setup form when the server has no accounts. False when it has, or didn't answer. */
export async function showSetupIfNeeded(): Promise<boolean> {
  try {
    if (!(await api<SetupNeeded>('GET', '/v1/setup')).needed) return false;
  } catch {
    return false;
  }
  document.title = 'Set Up · Church Show Sync';
  $('signin').hidden = true;
  $('setup').hidden = false;
  return true;
}

export function hideSetup(): void {
  $('setup').hidden = true;
  $<HTMLFormElement>('setup-form').reset();
  $('setup-msg').textContent = '';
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
      });
      keepToken(result.token);
      await done();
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
