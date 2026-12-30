// What an admin should know about the computer that an installed server runs on. With Docker the
// server says nothing, and nothing is shown.

import { $, h, icon } from './dom.js';
import { api } from './api.js';
import type { ComputerInfo } from './types.js';

function computerWarning(title: string, ...text: string[]): HTMLDivElement {
  return h('div', { className: 'warning', attrs: { role: 'status' } },
    h('p', { className: 'row' }, icon('alert'), h('b', { text: title })), ...text.map(words => h('p', { text: words })));
}

function computerWarnings(info: ComputerInfo): HTMLDivElement[] {
  const found: HTMLDivElement[] = [];
  if (info.public_network) {
    found.push(computerWarning('Windows keeps other computers out',
      'The network is set to Public in Windows on this server\'s computer, so Church Show on other computers can\'t connect here. If it\'s your church\'s own network, change it to Private on that computer.',
      'Windows 11: open Settings, Network & internet. Choose Ethernet, or Wi-Fi and then your network\'s properties. Choose Private network.',
      'Windows 10: open Settings, Network & Internet, Status. Choose Properties under your network, then Private.'));
  }
  if (info.sleeps) {
    found.push(computerWarning('This server\'s computer goes to sleep',
      'Other computers can\'t sync while it sleeps. Change that on the server\'s computer.',
      'Windows 11: open Settings, System, Power. Under the sleep settings, choose Never for when it\'s plugged in.',
      'Windows 10: open Settings, System, Power & sleep. Under Sleep, choose Never for when it\'s plugged in.'));
  }
  return found;
}

/** Fills `box` with the warnings, if there are any. */
export async function showComputer(box: string, current: () => boolean = () => true): Promise<void> {
  const info = await api<ComputerInfo>('GET', '/v1/admin/computer');
  if (current()) $(box).replaceChildren(...computerWarnings(info));
}

/** Says how to write the Second Copy's folder on an installed server. The page has Docker's words. */
export async function showFolderHelp(current: () => boolean): Promise<void> {
  const info = await api<ComputerInfo>('GET', '/v1/admin/computer');
  if (current() && info.installed) $('copy-folder-help').textContent = 'Type its full path, such as E:\\Church Show Sync. The folder must be there already. For a folder on the network, type \\\\server\\share\\folder. The server can\'t see drive letters that a person set up for a network folder.';
}

export function resetComputer(): void {
  $('computer-flags').replaceChildren();
}
