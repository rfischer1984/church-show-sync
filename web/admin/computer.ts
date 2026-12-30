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

/** Shows what's for an installed server in `box`, or what's for Docker. */
export function showFor(box: HTMLElement, installed: boolean): void {
  for (const part of box.querySelectorAll<HTMLElement>('[data-with]')) part.hidden = (part.dataset.with === 'installed') !== installed;
}

/** Fills `box` with the warnings, if there are any. */
export async function showComputer(box: string, current: () => boolean = () => true): Promise<ComputerInfo> {
  const info = await api<ComputerInfo>('GET', '/v1/admin/computer');
  if (current()) $(box).replaceChildren(...computerWarnings(info));
  return info;
}

/** The Dashboard of an installed server has its name, and nothing about publishing Church Show. */
export async function showComputerOnDashboard(current: () => boolean): Promise<void> {
  const info = await showComputer('computer-flags', current);
  if (!current() || !info.installed) return;
  $('server-address').textContent = info.name;
  showFor($('page-dashboard'), true);
}

/** Settings has other words for an installed server than for Docker. */
export async function showSettingsFor(current: () => boolean): Promise<void> {
  const info = await api<ComputerInfo>('GET', '/v1/admin/computer');
  if (current()) showFor($('page-settings'), info.installed);
}

export function resetComputer(): void {
  $('computer-flags').replaceChildren();
}
