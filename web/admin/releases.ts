// Publishing updates: the release drop box, Download the latest and Published updates.

import { $, h, icon, emptyNote } from './dom.js';
import { api, errorText, sessionToken, signedOut } from './api.js';
import { mb, platformName, when } from './format.js';
import type { Published, Release } from './types.js';

const releaseListeners: ((list: Release[]) => void)[] = [];

/** Runs `listener` with every new list of releases (the dashboard counts them). */
export function onReleases(listener: (list: Release[]) => void): void {
  releaseListeners.push(listener);
}

const downloadUrl = (r: Release): string => '/v1/releases/' + [r.app, r.platform, r.version].map(encodeURIComponent).join('/') + '/download';

function apps(list: Release[]): string[] {
  return [...new Set(list.map(r => r.app))];
}

export async function loadReleases(): Promise<void> {
  const box = $('releases');
  try {
    const list = await api<Release[]>('GET', '/v1/admin/releases');
    showLatest(list);
    showPublished(list);
    for (const listener of releaseListeners) listener(list);
  } catch (e) {
    const failed = (): HTMLParagraphElement => h('p', { className: 'msg err', text: errorText(e) });
    box.replaceChildren(failed());
    for (const latest of document.querySelectorAll<HTMLElement>('[data-latest]')) latest.replaceChildren(failed());
  }
}

function showPublished(list: Release[]): void {
  const box = $('releases');
  if (!list.length) {
    box.replaceChildren(emptyNote('Nothing is published yet.'));
    return;
  }
  box.replaceChildren();
  for (const app of apps(list)) {
    box.append(h('h3', { className: 'app', text: app }));
    const table = h('table');
    table.innerHTML = '<thead><tr><th scope="col">Version</th><th scope="col">For</th><th scope="col" class="file">File</th><th scope="col">Size</th><th scope="col">Published</th><th scope="col"><span class="visually-hidden">Actions</span></th></tr></thead>';
    const body = table.createTBody();
    for (const r of list.filter(r => r.app === app)) {
      const row = body.insertRow();
      for (const [label, text, cls] of [['Version', r.version, ''], ['For', platformName(r.platform), ''], ['File', r.file_name, 'file'], ['Size', mb(r.size), 'num'], ['Published', when(r.published), 'num']]) {
        const cell = row.insertCell();
        cell.textContent = text ?? '';
        cell.dataset.label = label ?? '';
        if (cls) cell.className = cls;
      }
      const cell = row.insertCell();
      cell.className = 'num release-actions';
      const link = h('a', { className: 'dl', text: 'Download', attrs: { href: downloadUrl(r) } });
      const takeDown = h('button', { className: 'danger', text: 'Take Down', attrs: { type: 'button' } });
      takeDown.addEventListener('click', async () => {
        if (!confirm('Take down ' + app + ' ' + r.version + ' for ' + platformName(r.platform) + '? Computers already on it keep it; others stop being offered it.')) return;
        takeDown.disabled = true;
        try {
          await api('DELETE', '/v1/admin/releases/' + [app, r.platform, r.version].map(encodeURIComponent).join('/'));
          await loadReleases();
        } catch (e) {
          takeDown.disabled = false;
          alert(errorText(e));
        }
      });
      cell.append(link, takeDown);
    }
    box.append(h('div', { className: 'wrap' }, table));
  }
}

/** The newest release of each app for each computer, as download links. */
function showLatest(list: Release[]): void {
  const newest = new Map<string, Release>();
  for (const r of list) {
    const key = r.app + '/' + r.platform;
    const known = newest.get(key);
    if (!known || r.published > known.published) newest.set(key, r);
  }
  for (const box of document.querySelectorAll<HTMLElement>('[data-latest]')) {
    if (!list.length) {
      box.replaceChildren(emptyNote('Nothing is published yet.'));
      continue;
    }
    box.replaceChildren();
    for (const app of apps(list)) {
      box.append(h('h3', { className: 'app', text: app }));
      const rows = h('ul', { className: 'latest' });
      for (const r of [...newest.values()].filter(r => r.app === app)) {
        const link = h('a', { attrs: { href: downloadUrl(r) } }, icon('download'), 'Download for ' + platformName(r.platform));
        rows.append(h('li', {}, link, h('span', { className: 'who', text: 'Version ' + r.version + ' · ' + mb(r.size) })));
      }
      box.append(rows);
    }
  }
}

/** Clears what the last admin saw: messages, progress and lists. */
export function resetPublishing(): void {

  for (const msg of document.querySelectorAll<HTMLElement>('.publish .msg')) {
    msg.className = 'msg';
    msg.textContent = '';
  }
  for (const bar of document.querySelectorAll<HTMLProgressElement>('.publish progress')) bar.hidden = true;
  const loading = (): HTMLParagraphElement => emptyNote('Loading…');
  $('releases').replaceChildren(loading());
  for (const latest of document.querySelectorAll<HTMLElement>('[data-latest]')) latest.replaceChildren(loading());
}

/** A drop box for a release file. `prefix` keeps its ids unique on the page. */
export function dropZone(prefix: string): HTMLElement {
  const helpId = prefix + '-drop-help';
  const input = h('input', { attrs: { type: 'file', accept: '.tar', hidden: '', id: prefix + '-file', 'aria-label': 'Release file' } });
  const choose = h('button', { className: 'primary', attrs: { type: 'button', 'aria-describedby': helpId } }, icon('updates'), 'Choose a Release File');
  const bar = h('progress', { attrs: { max: '1', value: '0', hidden: '', 'aria-label': 'Upload progress' } });
  const msg = h('div', { className: 'msg', attrs: { role: 'status' } });
  const art = document.createElementNS('http://www.w3.org/2000/svg', 'svg');
  art.setAttribute('class', 'folder');
  art.setAttribute('viewBox', '0 0 200 160');
  art.setAttribute('aria-hidden', 'true');
  const use = document.createElementNS('http://www.w3.org/2000/svg', 'use');
  use.setAttribute('href', '#folder-art');
  art.append(use);
  const zone = h('div', { className: 'drop' },
    art,
    h('strong', { text: 'Drop a release file here' }),
    h('span', { className: 'drop-help', text: 'or choose one (the …-release.tar made when the app is packaged)', attrs: { id: helpId } }),
    choose,
  );
  choose.addEventListener('click', event => {
    event.stopPropagation();
    input.click();
  });
  zone.addEventListener('click', () => input.click());
  input.addEventListener('change', () => {
    const file = input.files?.[0];
    if (file) upload(file, bar, msg);
    input.value = '';
  });
  zone.addEventListener('dragover', event => {
    event.preventDefault();
    zone.classList.add('over');
  });
  zone.addEventListener('dragleave', () => zone.classList.remove('over'));
  zone.addEventListener('drop', event => {
    event.preventDefault();
    zone.classList.remove('over');
    const file = event.dataTransfer?.files[0];
    if (file) upload(file, bar, msg);
  });
  return h('div', { className: 'publish' }, zone, input, bar, msg);
}

function upload(file: File, bar: HTMLProgressElement, msg: HTMLElement): void {
  const token = sessionToken();
  if (!token) return;
  msg.className = 'msg';
  msg.textContent = 'Sending ' + file.name + '…';
  bar.hidden = false;
  bar.value = 0;
  const xhr = new XMLHttpRequest();
  xhr.open('POST', '/v1/admin/releases/bundle');
  xhr.setRequestHeader('Authorization', 'Bearer ' + token);
  xhr.upload.onprogress = e => {
    if (e.lengthComputable) bar.value = e.loaded / e.total;
    if (e.loaded === e.total) msg.textContent = 'Checking the installers…';
  };
  xhr.onload = () => {
    bar.hidden = true;
    let data: (Published & { error?: string }) | null = null;
    try {
      data = JSON.parse(xhr.responseText) as Published & { error?: string };
    } catch {
      data = null;
    }
    if (xhr.status === 401) {
      if (sessionToken() === token) signedOut();
      return;
    }
    if (xhr.status >= 200 && xhr.status < 300 && data) {
      msg.className = 'msg ok';
      msg.textContent = 'Published ' + data.app + ' ' + data.version + ' for ' + data.platforms.map(platformName).join(' and ') + '. Apps on those computers will offer it.';
      void loadReleases();
    } else {
      msg.className = 'msg err';
      msg.textContent = data?.error || (xhr.status === 413 ? 'The file is too big to send through the proxy in front of the server (Cloudflare allows 100 MB).' : 'The server answered ' + xhr.status + '. Try again.');
    }
  };
  xhr.onerror = () => {
    bar.hidden = true;
    msg.className = 'msg err';
    msg.textContent = 'The upload didn\'t reach the server. Check your connection and try again.';
  };
  xhr.send(file);
}
