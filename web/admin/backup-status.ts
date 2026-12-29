// Whether backups are working, in words: the Dashboard's warning and the Backups card use it.

import { count, when } from './format.js';
import type { BackupsInfo, BackupStatus } from './types.js';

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

/** What the checks found wrong with the files and backups, one sentence or two for each. */
export function fileTroubles(info: BackupsInfo): string[] {
  const { lost, backup_only: backupOnly } = info.status.main;
  const damaged = info.files.filter(file => file.check === 'damaged').length;
  const out: string[] = [];
  if (lost.length) out.push(count(lost.length, 'uploaded file is', 'uploaded files are') + ' lost: gone or damaged on the server, with no good copy in the backup folder.');
  if (backupOnly.length) out.push(count(backupOnly.length, 'uploaded file is', 'uploaded files are') + ' gone or damaged on the server, but the backup folder has a good copy.');
  if (damaged) out.push(count(damaged, 'backup is', 'backups are') + ' damaged. Restore from a different one.');
  return out;
}
