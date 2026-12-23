// A team service's activity, newest first, as the Teams and Shows pages show it.

import { emptyNote, h } from './dom.js';
import { when } from './format.js';
import type { ServiceEvent } from './types.js';

export function activityList(events: ServiceEvent[]): HTMLElement {
  if (!events.length) return emptyNote('No activity yet.');
  return h('ul', { className: 'activity' }, ...events.map(event => h('li', {}, event.action,
    h('div', { className: 'who', text: event.display_name + ' · ' + when(event.created_at) }))));
}
