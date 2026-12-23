// One modal dialog, reused for every form that needs one (accounts, passwords).

import { $, h, messenger, type Say } from './dom.js';
import { errorText } from './api.js';

interface FormDialog {
  title: string;
  body: Node[];
  /** The submit button's label; leave out for a dialog with only Close. */
  submit?: string;
  danger?: boolean;
  /** Runs on submit. The dialog closes when it resolves, unless it returns false. */
  run?: (say: Say) => Promise<boolean | void>;
}

let returnFocus: HTMLElement | null = null;

export function openDialog(options: FormDialog): void {
  const dialog = $<HTMLDialogElement>('dialog');
  const form = $<HTMLFormElement>('dialog-form');
  const say = messenger($('dialog-msg'));
  $('dialog-title').textContent = options.title;
  $('dialog-body').replaceChildren(...options.body);
  say('');

  const actions = $('dialog-actions');
  const close = h('button', { text: options.submit ? 'Cancel' : 'Close', attrs: { type: 'button' } });
  close.addEventListener('click', () => dialog.close());
  actions.replaceChildren(close);
  let submit: HTMLButtonElement | null = null;
  if (options.submit) {
    submit = h('button', { className: options.danger ? 'primary danger-fill' : 'primary', text: options.submit, attrs: { type: 'submit' } });
    actions.append(submit);
  }

  form.onsubmit = async event => {
    event.preventDefault();
    if (!options.run || !submit || submit.disabled) return;
    submit.disabled = true;
    say('');
    try {
      const keepOpen = (await options.run(say)) === false;
      if (!keepOpen && form.contains(submit)) dialog.close();
    } catch (e) {
      say(errorText(e), true);
    } finally {
      submit.disabled = false;
    }
  };

  if (!dialog.open) {
    returnFocus = document.activeElement instanceof HTMLElement ? document.activeElement : null;
    dialog.showModal();
  }
  const first = $('dialog-body').querySelector<HTMLElement>('input:not([disabled]), select, button') ?? submit ?? close;
  first.focus();
  if (first instanceof HTMLInputElement && first.type === 'text') first.select();
}

export function closeDialog(): void {
  const dialog = $<HTMLDialogElement>('dialog');
  if (dialog.open) dialog.close();
}

export function setUpDialog(): void {
  const dialog = $<HTMLDialogElement>('dialog');
  dialog.addEventListener('close', () => {
    // The close event arrives a moment later; the dialog may have been opened again since.
    if (dialog.open) return;
    $('dialog-body').replaceChildren();
    $('dialog-form').onsubmit = null;
    if (returnFocus?.isConnected) returnFocus.focus();
    returnFocus = null;
  });
}

/** A labelled field for a dialog form. */
export function field(label: string, input: HTMLInputElement): HTMLLabelElement {
  return h('label', { className: 'field' }, h('span', { text: label }), input);
}

export function tickBox(label: string, input: HTMLInputElement): HTMLLabelElement {
  input.type = 'checkbox';
  return h('label', { className: 'tick' }, input, h('span', { text: label }));
}

/** Shows a password the server made up. It isn't stored anywhere, so this is the only time. */
export function showPassword(title: string, intro: string, password: string): void {
  const value = h('input', { className: 'secret', attrs: { type: 'text', readonly: '', value: password, 'aria-label': 'Password', spellcheck: 'false', autocomplete: 'off' } });
  const copy = h('button', { text: 'Copy', attrs: { type: 'button' } });
  const copied = h('span', { className: 'msg ok', attrs: { role: 'status' } });
  copy.addEventListener('click', async () => {
    try {
      await navigator.clipboard.writeText(password);
      copied.textContent = 'Copied.';
    } catch {
      value.select();
      copied.textContent = 'Select the password and copy it.';
    }
  });
  openDialog({
    title,
    body: [
      h('p', { text: intro }),
      h('div', { className: 'secret-row' }, value, copy),
      copied,
      h('p', { className: 'who', text: 'The password isn\'t shown again after you close this.' }),
    ],
  });
}
