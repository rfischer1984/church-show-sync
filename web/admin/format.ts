// How numbers, dates and platforms read on the page.

import type { AdminShow, Person } from './types.js';

const PLATFORMS: Record<string, string> = {
  'macos-arm64': 'Mac (Apple silicon)',
  'macos-x64': 'Mac (Intel)',
  'windows-x64': 'Windows',
};

export const platformName = (platform: string): string => PLATFORMS[platform] || platform;

export const mb = (n: number): string => (n / 1e6).toFixed(1) + ' MB';

/** Bytes in the largest unit that keeps the number readable. */
export function bytes(n: number): string {
  if (n < 1e3) return n + ' bytes';
  if (n < 1e6) return (n / 1e3).toFixed(1) + ' KB';
  if (n < 1e9) return mb(n);
  return (n / 1e9).toFixed(1) + ' GB';
}

export const when = (t: number): string => new Date(t * 1000).toLocaleString([], { dateStyle: 'medium', timeStyle: 'short' });

export const personLabel = (person: Person): string => person.name + ' (' + person.email + ')';

export const count = (n: number, one: string, many: string): string => n + ' ' + (n === 1 ? one : many);

/** The apps' names, as the server's Sync Activity lines write them (activityApps in activity.go). */
const APPS: Record<string, string> = {
  churchshow: 'Church Show',
  'suite-admin': 'Admin page',
};

/** An app id in plain words; an app the page doesn't know keeps its id. */
export const appName = (app: string): string => APPS[app] || app;

/** A computer counts as online when the server heard from it in the last 3 minutes. */
export const ONLINE_SECONDS = 180;

export const nowSeconds = (): number => Math.floor(Date.now() / 1000);

export const isOnline = (lastSeen: number, at = nowSeconds()): boolean => at - lastSeen < ONLINE_SECONDS;

const startOfDay = (d: Date): number => new Date(d.getFullYear(), d.getMonth(), d.getDate()).getTime();

/** A day like "Dec 3", with the year when it isn't this year. */
export function day(t: number): string {
  const date = new Date(t * 1000);
  const sameYear = date.getFullYear() === new Date().getFullYear();
  return date.toLocaleDateString([], sameYear ? { month: 'short', day: 'numeric' } : { month: 'short', day: 'numeric', year: 'numeric' });
}

/** A day heading: "Today", "Yesterday" or "Monday, Dec 3". */
export function dayLabel(t: number): string {
  const date = new Date(t * 1000);
  const now = new Date();
  if (startOfDay(date) === startOfDay(now)) return 'Today';
  if (startOfDay(date) === new Date(now.getFullYear(), now.getMonth(), now.getDate() - 1).getTime()) return 'Yesterday';
  return date.toLocaleDateString([], { weekday: 'long' }) + ', ' + day(t);
}

/** A local time as "2026-12-21 13:05:09", for files and exports. */
export function localStamp(t: number): string {
  const d = new Date(t * 1000);
  const two = (n: number): string => String(n).padStart(2, '0');
  return d.getFullYear() + '-' + two(d.getMonth() + 1) + '-' + two(d.getDate()) + ' ' + two(d.getHours()) + ':' + two(d.getMinutes()) + ':' + two(d.getSeconds());
}

/** When something was last seen: "5 minutes ago", "2 hours ago", "yesterday", "Dec 3". */
export function seenAgo(t: number, at = nowSeconds()): string {
  const minutes = Math.max(1, Math.floor((at - t) / 60));
  if (minutes < 60) return count(minutes, 'minute', 'minutes') + ' ago';
  const now = new Date(at * 1000);
  const seen = startOfDay(new Date(t * 1000));
  if (seen === startOfDay(now)) return count(Math.floor(minutes / 60), 'hour', 'hours') + ' ago';
  if (seen === new Date(now.getFullYear(), now.getMonth(), now.getDate() - 1).getTime()) return 'yesterday';
  return day(t);
}

/** "Online", or when the computer was last seen: "Last seen 5 minutes ago". */
export function lastSeen(t: number): string {
  const at = nowSeconds();
  return isOnline(t, at) ? 'Online' : 'Last seen ' + seenAgo(t, at);
}

/** A time of day like "1:30 PM". */
export const clock = (t: number): string => new Date(t * 1000).toLocaleTimeString([], { hour: 'numeric', minute: '2-digit' });

/** Today as YYYY-MM-DD in this computer's time zone, the form a service's date has. */
export function today(): string {
  const d = new Date();
  return d.getFullYear() + '-' + String(d.getMonth() + 1).padStart(2, '0') + '-' + String(d.getDate()).padStart(2, '0');
}

/** A service date (YYYY-MM-DD) like "Sun, Dec 6, 2026"; anything else as written. */
export function serviceDate(date: string): string {
  const m = /^(\d{4})-(\d{2})-(\d{2})$/.exec(date);
  if (!m) return date;
  const d = new Date(Number(m[1]), Number(m[2]) - 1, Number(m[3]));
  return d.toLocaleDateString([], { weekday: 'short', month: 'short', day: 'numeric', year: 'numeric' });
}

/** A service time (HH:MM) like "10:30 AM"; anything else as written. */
export function serviceTime(time: string): string {
  const m = /^(\d{1,2}):(\d{2})$/.exec(time);
  if (!m) return time;
  return new Date(2000, 0, 1, Number(m[1]), Number(m[2])).toLocaleTimeString([], { hour: 'numeric', minute: '2-digit' });
}

/** A show's name, or "Untitled service" when it has none. */
export const showName = (show: AdminShow): string => show.name || 'Untitled service';

/** The date and time of a show in words, or nothing when it has no date. */
export function occurrence(show: AdminShow): string {
  return [show.date && serviceDate(show.date), show.time && serviceTime(show.time)].filter(Boolean).join(' · ');
}

/**
 * Minutes after midnight for a service time, so 9:00 AM comes before 11:00 AM and 1:00 PM on
 * the same day. The server only takes 24-hour HH:MM, which also sorts as text; this reads
 * "9:00" and "9:00 AM" too, in case an older save has them. No time sorts first, as the
 * server lists it; a time it can't read sorts last.
 */
export function timeKey(time: string | undefined): number {
  if (!time) return -1;
  const m = /^\s*(\d{1,2}):(\d{2})\s*(?:([ap])\.?\s*m\.?)?\s*$/i.exec(time);
  if (!m) return 24 * 60;
  let hour = Number(m[1]);
  const half = m[3]?.toLowerCase();
  if (half) hour = (hour % 12) + (half === 'p' ? 12 : 0);
  return hour * 60 + Number(m[2]);
}

/** Sorts shows by date, then time, then name and team (soonest first). */
const byWhen = (a: AdminShow, b: AdminShow): number =>
  (a.date ?? '').localeCompare(b.date ?? '') || timeKey(a.time) - timeKey(b.time)
  || showName(a).localeCompare(showName(b)) || a.team_name.localeCompare(b.team_name);

export interface ShowGroups {
  /** From `day` (YYYY-MM-DD) on, soonest first. */
  upcoming: AdminShow[];
  /** Before `day`, most recent first. */
  past: AdminShow[];
  /** No date, as the server lists them. */
  undated: AdminShow[];
}

/** Shows split into upcoming, past and undated, each in the order the pages list them. */
export function groupShows(shows: AdminShow[], day: string): ShowGroups {
  const dated = shows.filter(show => show.date).sort(byWhen);
  return {
    upcoming: dated.filter(show => show.date! >= day),
    past: dated.filter(show => show.date! < day).reverse(),
    undated: shows.filter(show => !show.date),
  };
}
