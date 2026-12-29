// The warning that a disk is too full for the next backup: on the Dashboard and in the Backups card.

import { $ } from './dom.js';
import { bytes, when } from './format.js';
import type { BackupsInfo, SpaceWarning } from './types.js';

type Place = keyof BackupsInfo['low_space'];

function spaceWords(place: Place, low: SpaceWarning): string {
  const disk = place === 'main' ? 'The backup folder\'s disk' : 'The Second Copy\'s disk';
  const next = low.shared ? 'the next backup and its Second Copy need' : place === 'main' ? 'the next backup needs' : 'the next copy needs';
  return disk + ' has ' + bytes(low.free) + ' free, and ' + next + ' about ' + bytes(low.needed) + '. Make room on it before the next backup. Low since ' + when(low.since) + '.';
}

/** Shows or hides one warning; its text goes in the paragraph named `box` + "-text". */
function show(box: string, text: string): void {
  $(box).hidden = !text;
  $(box + '-text').textContent = text;
}

const wordsFor = (info: BackupsInfo, place: Place): string => {
  const low = info.low_space[place];
  // On one shared disk, the backup folder's warning covers both.
  if (place === 'second_copy' && low?.shared && info.low_space.main) return '';
  return low ? spaceWords(place, low) : '';
};

export function showSpaceOnDashboard(info: BackupsInfo): void {
  show('space-flag', wordsFor(info, 'main'));
  show('copy-space-flag', wordsFor(info, 'second_copy'));
}

export function showSpaceInSettings(info: BackupsInfo): void {
  show('space-warning', wordsFor(info, 'main'));
  show('copy-space-warning', wordsFor(info, 'second_copy'));
}

export function resetSpace(): void {
  for (const box of ['space-flag', 'copy-space-flag', 'space-warning', 'copy-space-warning']) show(box, '');
}
