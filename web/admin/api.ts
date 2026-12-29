// Talks to the server with the signed-in admin's token.

import { $, type Say } from './dom.js';
import type { User } from './types.js';

let token: string | null = sessionStorage.getItem('token');
let signedInUser: User | null = null;
let signedInDevice = '';
let signedOutHandler: () => void = () => {};

export function sessionToken(): string | null {
  return token;
}

export function keepToken(next: string): void {
  token = next;
  sessionStorage.setItem('token', next);
}

export function forgetToken(): void {
  token = null;
  signedInUser = null;
  signedInDevice = '';
  sessionStorage.removeItem('token');
}

/** The admin who is signed in, once /v1/me has answered. */
export function me(): User | null {
  return signedInUser;
}

export function keepMe(user: User, device: string): void {
  signedInUser = user;
  signedInDevice = device;
}

/** The id of this admin page's own signed-in device. */
export function myDevice(): string {
  return signedInDevice;
}

/** What to run when the server says the token no longer works. */
export function onSignedOut(handler: () => void): void {
  signedOutHandler = handler;
}

export function signedOut(): void {
  signedOutHandler();
}

/** True while the session that started some work is still the signed-in one. */
export type Current = () => boolean;

/** Sends a request with the admin's token; a 401 for the signed-in session signs the page out. */
async function send(method: string, path: string, body?: unknown): Promise<Response> {
  const requestToken = token;
  const headers: Record<string, string> = {};
  if (requestToken) headers.Authorization = 'Bearer ' + requestToken;
  if (body) headers['Content-Type'] = 'application/json';
  const res = await fetch(path, { method, headers, body: body ? JSON.stringify(body) : undefined });
  if (res.status === 401 && requestToken && token === requestToken) {
    signedOut();
    throw new Error('You were signed out. Sign in again.');
  }
  return res;
}

/** A failed answer: the server's words for it and the HTTP status. */
export class ApiError extends Error {
  readonly status: number;

  constructor(message: string, status: number) {
    super(message);
    this.status = status;
  }
}

/** The server's `{"error"}` text for a failed answer. */
function failure(res: Response, data: unknown): ApiError {
  const error = data && typeof data === 'object' && 'error' in data && typeof data.error === 'string' ? data.error : '';
  return new ApiError(error || 'The server answered ' + res.status + '.', res.status);
}

export async function api<T = unknown>(method: string, path: string, body?: unknown, readResult = true): Promise<T> {
  const res = await send(method, path, body);
  if (res.ok && !readResult) {
    await res.body?.cancel();
    return null as T;
  }
  const text = await res.text();
  let data: unknown = null;
  try {
    data = text ? JSON.parse(text) : null;
  } catch {
    data = null;
  }
  if (!res.ok) throw failure(res, data);
  return data as T;
}

/** Downloads a file that needs the admin's token, and saves it under the server's file name. */
export async function downloadFile(path: string, fallbackName: string): Promise<void> {
  const res = await send('GET', path);
  if (!res.ok) {
    let data: unknown = null;
    try {
      data = await res.json();
    } catch {
      data = null;
    }
    throw failure(res, data);
  }
  const named = /filename="([^"]+)"/.exec(res.headers.get('Content-Disposition') ?? '');
  saveBlob(await res.blob(), named?.[1] ?? fallbackName);
}

/** Saves a blob made or downloaded by the page as a file on this computer. */
export function saveBlob(blob: Blob, name: string): void {
  const url = URL.createObjectURL(blob);
  const link = document.createElement('a');
  link.href = url;
  link.download = name;
  document.body.append(link);
  link.click();
  link.remove();
  setTimeout(() => URL.revokeObjectURL(url), 60_000);
}

export function errorText(error: unknown): string {
  return error instanceof Error ? error.message : String(error);
}

/**
 * Runs one admin action at a time for a group of controls: the fieldset is turned off while it
 * runs, and errors land in its message area unless the admin signed out in the meantime.
 */
export async function adminAction(fieldset: string, say: Say, action: (current: Current) => Promise<void>): Promise<void> {
  const session = token;
  const fields = $<HTMLFieldSetElement>(fieldset);
  if (!session || fields.disabled) return;
  fields.disabled = true;
  say('');
  try {
    await action(() => token === session);
  } catch (e) {
    if (token === session) say(errorText(e), true);
  } finally {
    if (token === session) fields.disabled = false;
  }
}

/** Runs a load for a page without a fieldset, reporting errors with `say`. */
export async function load(say: Say, action: (current: Current) => Promise<void>): Promise<void> {
  const session = token;
  if (!session) return;
  try {
    await action(() => token === session);
  } catch (e) {
    if (token === session) say(errorText(e), true);
  }
}

/** A run of requests where only the newest answer counts. */
export interface Newest {
  /** Starts a request: the check stays true until another one starts or `drop` is called. */
  next: () => Current;
  /** Makes every request started so far out of date. */
  drop: () => void;
}

export function newest(): Newest {
  let latest = 0;
  return {
    next: () => {
      const mine = ++latest;
      return () => mine === latest;
    },
    drop: () => {
      latest++;
    },
  };
}
