// Small DOM helpers shared by every page.

export function $<T extends HTMLElement = HTMLElement>(id: string): T {
  const found = document.getElementById(id);
  if (!found) throw new Error('The page is missing #' + id + '.');
  return found as T;
}

type Child = Node | string | null | undefined | false;

interface Props {
  className?: string;
  text?: string;
  attrs?: Record<string, string>;
}

/** Makes an element with an optional class, text, attributes and children. */
export function h<K extends keyof HTMLElementTagNameMap>(tag: K, props: Props = {}, ...children: Child[]): HTMLElementTagNameMap[K] {
  const node = document.createElement(tag);
  if (props.className) node.className = props.className;
  if (props.text !== undefined) node.textContent = props.text;
  for (const [name, value] of Object.entries(props.attrs ?? {})) node.setAttribute(name, value);
  for (const child of children) if (child) node.append(child);
  return node;
}

/** A plain button that runs `action` when clicked. */
export function actionButton(label: string, action: () => void, danger = false): HTMLButtonElement {
  const button = h('button', { className: danger ? 'danger' : '', text: label, attrs: { type: 'button' } });
  button.addEventListener('click', action);
  return button;
}

export function emptyNote(text: string): HTMLParagraphElement {
  return h('p', { className: 'empty', text });
}

/** A message area: plain, success (ok) or error text. */
export type Say = (text: string, error?: boolean) => void;

export function messenger(box: HTMLElement): Say {
  return (text, error = false) => {
    box.classList.toggle('err', error);
    box.classList.remove('ok');
    box.textContent = text;
  };
}

export function sayOk(box: HTMLElement, text: string): void {
  box.classList.remove('err');
  box.classList.add('ok');
  box.textContent = text;
}

/** A person's name with their email on a second, dimmer line. */
export function nameAndEmail(name: string, email: string): DocumentFragment {
  const fragment = document.createDocumentFragment();
  fragment.append(name, h('div', { className: 'who', text: email }));
  return fragment;
}

/** One term and its value in a `<dl class="facts">`. */
export function fact(term: string, ...value: (Node | string)[]): HTMLDivElement {
  return h('div', {}, h('dt', { text: term }), h('dd', {}, ...value));
}

/** A table with column headings, in a scrolling wrapper. */
export function table(headings: string[], rows: (Node | string)[][]): HTMLDivElement {
  const t = h('table');
  const head = t.createTHead().insertRow();
  for (const text of headings) head.append(h('th', { text, attrs: { scope: 'col' } }));
  const body = t.createTBody();
  for (const cells of rows) {
    const row = body.insertRow();
    for (const cell of cells) row.insertCell().append(cell);
  }
  return h('div', { className: 'wrap' }, t);
}

const SVG = 'http://www.w3.org/2000/svg';

// Line icons from the approved mockups (24 by 24, stroked).
const ICONS = {
  home: 'M3 21V10l9-8 9 8v11h-6v-7H9v7z',
  users: 'M2 21v-2a6 5 0 0 1 12 0v2M8 3a4 4 0 1 0 .01 0M16 4a4 4 0 0 1 0 7m1 3q5 1 5 7',
  teams: 'M2 7l10-5 10 5-10 5zM2 12l10 5 10-5M2 17l10 5 10-5',
  updates: 'M12 15V2m-6 6 6-6 6 6M3 14v7h18v-7',
  download: 'M12 2v13m-6-6 6 6 6-6M3 14v7h18v-7',
  settings: 'M9 2h6l1 3 3 1 2 4-2 2 2 3-2 4-3 0-2 3h-4l-2-3H5l-2-4 2-3-2-2 2-4 3-1zM12 9a3 3 0 1 0 .01 0',
  menu: 'M3 6h18M3 12h18M3 18h18',
  computer: 'M2 4h20v13H2z M12 17v4 M7 21h10',
  shows: 'M3 4h18v13H3z M10 8.5v5l4.5-2.5z M8 21h8',
  admin: 'M12 2l8 3v6c0 5-3.5 9-8 11-4.5-2-8-6-8-11V5z',
  check: 'M12 2a10 10 0 1 0 .01 0 M7 12l3 3 7-7',
  plus: 'M12 5v14M5 12h14',
  signout: 'M15 3h5v18h-5M10 17l5-5-5-5M15 12H3',
  lock: 'M5 10h14v11H5z M8 10V7a4 4 0 0 1 8 0v3',
  refresh: 'M21 10A9 9 0 0 0 5 6L3 9 M3 4v5h5 M3 14a9 9 0 0 0 16 4l2-3 M21 20v-5h-5',
  alert: 'M12 2a10 10 0 1 0 .01 0 M12 7v6 M12 16.5v.5',
  activity: 'M3 12h4l3-8 4 16 3-8h4',
  restore: 'M3 9a9 9 0 1 1 0 6 M3 4v5h5 M12 7v6l4 2',
  comment: 'M4 4h16v12H9l-5 4z',
  archive: 'M3 4h18v5H3z M5 9v11h14V9 M10 13h4',
} as const;

export type IconName = keyof typeof ICONS;

export function icon(name: IconName): SVGSVGElement {
  const svg = document.createElementNS(SVG, 'svg');
  svg.setAttribute('viewBox', '0 0 24 24');
  svg.setAttribute('aria-hidden', 'true');
  const path = document.createElementNS(SVG, 'path');
  path.setAttribute('d', ICONS[name]);
  svg.append(path);
  return svg;
}

/** Fills every `<svg data-icon="name">` placeholder in the static page. */
export function fillIcons(root: ParentNode): void {
  for (const holder of root.querySelectorAll<SVGSVGElement>('svg[data-icon]')) {
    const name = holder.dataset.icon as IconName;
    if (name in ICONS) holder.replaceWith(icon(name));
  }
}
