// Whether backups are working, in words: the Dashboard's warning and the Backups card use it.

import { count, when } from './format.js';
import type { BackupStatus } from './types.js';

/** When the last good backup was made, in words. */
export function lastGood(status: BackupStatus, hasFiles: boolean): string {
  if (status.last_good) return when(status.last_good);
  return hasFiles ? 'Not known yet' : 'None yet';
}

/** Since when and how often backups failed, or nothing when they work. */
export function failingWords(status: BackupStatus): string {
  const failure = status.failure;
  if (!failure) return '';
  return 'Since ' + when(failure.since) + ', ' + count(failure.tries, 'try has', 'tries have') + ' failed. The server tries again every hour.';
}

/** Why the newest try failed, as a sentence. */
export function failureReason(status: BackupStatus): string {
  return status.failure ? 'Reason: ' + status.failure.reason : '';
}
