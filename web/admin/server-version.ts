// The notice that a newer server version is out: on the Dashboard and in the Server card.

import { $, fact, h } from './dom.js';
import { when } from './format.js';
import type { ServerVersionInfo } from './types.js';

/** Fills one notice, or hides it when there's nothing newer. */
function showNotice(box: string, info: ServerVersionInfo): void {
  const newer = info.newer;
  $(box).hidden = !newer;
  $(box + '-text').replaceChildren(...newer ? [
    h('p', { text: 'Version ' + newer.version + ' is out. This server runs ' + info.running + '.' }),
    // noreferrer: GitHub isn't told this server's address.
    h('p', {}, h('a', { text: 'See what changed', attrs: { href: newer.link, target: '_blank', rel: 'noopener noreferrer' } })),
  ] : []);
}

export function showVersionOnDashboard(info: ServerVersionInfo): void {
  showNotice('version-flag', info);
}

export function showVersionInSettings(info: ServerVersionInfo): void {
  showNotice('version-notice', info);
  $('version-facts').replaceChildren(
    fact('Address', location.host),
    fact('Version', info.running),
    fact('Last check that worked', info.last_worked ? when(info.last_worked) : 'None yet'),
  );
}

export function resetServerVersion(): void {
  $('version-flag').hidden = true;
  $('version-notice').hidden = true;
  $('version-facts').replaceChildren();
}
