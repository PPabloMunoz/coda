// Shared DOM helpers and deterministic placeholder art.
// Ported verbatim from the Astro `src/lib/ui.ts` — types stripped, runtime identical.

import { api, coverUrl, creditName, fmtDuration, mbUrl } from './api.js';
import { baseName, formatBytes, formatDateTime } from './format.js';

export function el(tag, className, text) {
  const node = document.createElement(tag);
  if (className) node.className = className;
  if (text != null) node.textContent = text;
  return node;
}

export function clear(node) {
  node.replaceChildren();
}

export function byId(id) {
  const node = document.getElementById(id);
  if (!node) throw new Error(`Missing #${id}`);
  return node;
}

export function pathIs(...paths) {
  const path = location.pathname.replace(/\/+$/, '') || '/';
  return paths.includes(path);
}

// Per-page list-filter persistence (artists, release groups, unlinked,
// all files, permanently deleted). Values live under a versioned prefix
// so a future shape change can ignore stale entries; every operation is
// best-effort — unavailable storage (private mode, quota) degrades to
// in-memory defaults. The split is deliberate: view choices (sort, type,
// per-page, page) persist in localStorage across visits, while the typed
// search text goes to sessionStorage so a stale query never greets a
// later visit — it survives reloads within the tab session only.
const FILTER_STORAGE_PREFIX = 'coda-filters:v1:';
const SESSION_FILTER_STORAGE_PREFIX = 'coda-session-filters:v1:';

function loadFilters(getStorage, prefix, key) {
  try {
    const raw = getStorage().getItem(prefix + key);
    if (!raw) return {};
    const parsed = JSON.parse(raw);
    return parsed && typeof parsed === 'object' ? parsed : {};
  } catch {
    return {};
  }
}

function saveFilters(getStorage, prefix, key, value) {
  try {
    getStorage().setItem(prefix + key, JSON.stringify(value));
  } catch {
    /* storage unavailable: filters simply won't persist */
  }
}

function clearFilters(getStorage, prefix, key) {
  try {
    getStorage().removeItem(prefix + key);
  } catch {
    /* storage unavailable */
  }
}

export function loadStoredFilters(key) {
  return loadFilters(
    () => window.localStorage,
    FILTER_STORAGE_PREFIX,
    key,
  );
}

export function saveStoredFilters(key, value) {
  saveFilters(() => window.localStorage, FILTER_STORAGE_PREFIX, key, value);
}

export function clearStoredFilters(key) {
  clearFilters(() => window.localStorage, FILTER_STORAGE_PREFIX, key);
}

export function loadSessionFilters(key) {
  return loadFilters(
    () => window.sessionStorage,
    SESSION_FILTER_STORAGE_PREFIX,
    key,
  );
}

export function saveSessionFilters(key, value) {
  saveFilters(
    () => window.sessionStorage,
    SESSION_FILTER_STORAGE_PREFIX,
    key,
    value,
  );
}

export function clearSessionFilters(key) {
  clearFilters(
    () => window.sessionStorage,
    SESSION_FILTER_STORAGE_PREFIX,
    key,
  );
}

export function link(href, text, className) {
  const anchor = el('a', className, text);
  anchor.href = href;
  return anchor;
}

export function externalLink(href, text, className, iconURL) {
  const anchor = link(href, '', className);
  if (iconURL) {
    const icon = document.createElement('img');
    icon.src = iconURL;
    icon.alt = '';
    icon.width = 14;
    icon.height = 14;
    icon.className = 'ext-icon';
    icon.setAttribute('aria-hidden', 'true');
    anchor.append(icon);
  }
  if (text) anchor.append(el('span', '', text));
  anchor.target = '_blank';
  anchor.rel = 'noreferrer noopener';
  return anchor;
}

/**
 * An outbound MusicBrainz link rendered as the MusicBrainz logo instead of
 * text. Always pass an accessible `label` since the image is decorative.
 * Pass `text` to render a labeled row link (logo + word) instead of an icon
 * button.
 */
export function mbLogoLink(href, className, label = 'MusicBrainz', text) {
  const anchor = link(href, '', className);
  // Icon-only links get a hook so CSS can animate the logo on hover/focus;
  // labeled links (logo + word) stay static.
  if (!text) anchor.classList.add('mb-logo-link');
  anchor.target = '_blank';
  anchor.rel = 'noreferrer noopener';
  anchor.setAttribute('aria-label', label);
  const img = document.createElement('img');
  img.src = '/musicbrainz.svg';
  img.alt = '';
  img.width = 26;
  img.height = 26;
  img.className = 'mb-logo';
  img.setAttribute('aria-hidden', 'true');
  anchor.append(img);
  if (text) anchor.append(el('span', '', text));
  return anchor;
}

/**
 * Custom replacement for `window.confirm`. Resolves `true` only when the
 * confirm button is clicked; Cancel, the close button, a backdrop click,
 * and Esc (the native `cancel` event) all resolve `false`. Focus starts on
 * Cancel so a destructive default can never fire from an stray Enter.
 * Safe to call while another modal dialog is open: the confirm dialog
 * stacks above it in the top layer.
 */
export function confirmAction({
  title,
  message,
  confirmLabel = 'Confirm',
  danger = false,
}) {
  return new Promise((resolve) => {
    const dialog = document.createElement('dialog');
    dialog.className = 'confirm-dialog';
    dialog.setAttribute('aria-label', title);

    const form = el('form', 'dialog__panel');
    form.method = 'dialog';

    const head = el('div', 'dialog__head');
    const headText = el('div');
    headText.append(el('h2', '', title));
    const close = el('button', 'icon-btn', '×');
    close.type = 'button';
    close.setAttribute('aria-label', 'Close');
    head.append(headText, close);

    const copy = el('p', 'dialog__copy', message);

    const actions = el('div', 'dialog__actions');
    const cancel = el('button', 'btn btn--ghost', 'Cancel');
    cancel.type = 'button';
    const confirm = el(
      'button',
      danger ? 'btn btn--danger' : 'btn btn--primary',
      confirmLabel,
    );
    confirm.type = 'button';
    actions.append(cancel, confirm);

    form.append(head, copy, actions);
    dialog.append(form);
    document.body.append(dialog);

    let settled = false;
    const settle = (value) => {
      if (settled) return;
      settled = true;
      resolve(value);
    };
    const finish = (value) => {
      settle(value);
      if (dialog.open) dialog.close();
      dialog.remove();
    };

    close.addEventListener('click', () => finish(false));
    cancel.addEventListener('click', () => finish(false));
    confirm.addEventListener('click', () => finish(true));
    dialog.addEventListener('click', (event) => {
      if (event.target === dialog) finish(false);
    });
    dialog.addEventListener('cancel', () => {
      settle(false);
      dialog.remove();
    });

    dialog.showModal();
    cancel.focus();
  });
}

export function normalize(value) {
  return (value ?? '')
    .normalize('NFD')
    .replace(/[\u0300-\u036f]/g, '')
    .toLowerCase();
}

export function creditFragment(credit) {
  const fragment = document.createDocumentFragment();
  if (!credit || credit.length === 0) {
    fragment.append(document.createTextNode('Unknown artist'));
    return fragment;
  }

  for (const entry of credit) {
    const name = entry.credited_name || entry.name;
    const anchor = link(
      `/artist?id=${encodeURIComponent(entry.artist_id)}`,
      name,
    );
    if (entry.disambiguation) anchor.title = entry.disambiguation;
    fragment.append(anchor);
    if (entry.join_phrase)
      fragment.append(document.createTextNode(entry.join_phrase));
  }

  return fragment;
}

const ART_HUES = [36, 22, 152, 168, 210, 8, 42, 145];

function hashString(value) {
  let hash = 2166136261;
  for (let i = 0; i < value.length; i += 1) {
    hash ^= value.charCodeAt(i);
    hash = Math.imul(hash, 16777619);
  }
  return hash >>> 0;
}

export function initials(value) {
  const words = value
    .trim()
    .split(/\s+/)
    .filter((word) => word && !/^[()[\]{}]+$/.test(word));

  if (words.length === 0) return '?';
  if (words.length === 1) {
    return Array.from(words[0]).slice(0, 2).join('').toUpperCase();
  }

  const first = Array.from(words[0])[0] ?? '';
  const last = Array.from(words[words.length - 1])[0] ?? '';
  return (first + last).toUpperCase();
}

/**
 * The deterministic hue for an art tile seed (artist, group, release or
 * track id). Exposed so pages can paint a same-hue placeholder before the
 * data arrives.
 */
export function artHue(seed) {
  return ART_HUES[hashString(seed || '?') % ART_HUES.length];
}

/**
 * Shared-element name pairing a card tile with its detail hero. Kept as a
 * `view-transition-name` hook; harmless when the browser has no active view
 * transition. Returns null under reduced motion.
 */
export function sharedArtName(kind, id) {
  if (
    typeof matchMedia !== 'undefined' &&
    matchMedia('(prefers-reduced-motion: reduce)').matches
  ) {
    return null;
  }
  return `coda-${kind}-${id}`;
}

/** Applies (or clears) a shared-element name on an art tile. */
export function setSharedArtName(node, name) {
  if (!node) return;
  if (name) node.style.setProperty('view-transition-name', name);
  else node.style.removeProperty('view-transition-name');
}

/**
 * A deterministic artist avatar: tinted tile with a person glyph and the
 * artist name (truncated for very long names). Pass `variant: "initials"`
 * for tiny contexts like pickers, where the name would be unreadable.
 * No disc, no images, no network.
 */
export function artistAvatar(seed, label = seed, className = '', options = {}) {
  const { maxChars = 20, variant = 'name' } = options;
  const root = el('div', `avatar${className ? ` ${className}` : ''}`);
  const hash = hashString(seed || label);
  const hue = ART_HUES[hash % ART_HUES.length];

  root.style.setProperty('--avatar-hue', String(hue));
  root.setAttribute('aria-hidden', 'true');

  const svgNS = 'http://www.w3.org/2000/svg';
  const icon = document.createElementNS(svgNS, 'svg');
  icon.setAttribute('viewBox', '0 0 24 24');
  icon.setAttribute('class', 'avatar__icon');
  icon.setAttribute('aria-hidden', 'true');
  const head = document.createElementNS(svgNS, 'circle');
  head.setAttribute('cx', '12');
  head.setAttribute('cy', '8');
  head.setAttribute('r', '3.6');
  const shoulders = document.createElementNS(svgNS, 'path');
  shoulders.setAttribute('d', 'M5 19.5c1.4-3.4 4-5 7-5s5.6 1.6 7 5');
  icon.append(head, shoulders);

  root.append(icon);

  if (variant === 'initials') {
    root.append(el('span', 'avatar__initials', initials(label)));
  } else {
    const name = (label || '?').trim().replace(/\s+/g, ' ');
    const chars = Array.from(name);
    const text =
      chars.length > maxChars
        ? `${chars.slice(0, Math.max(1, maxChars - 1)).join('')}…`
        : name;
    const nameNode = el('span', 'avatar__name', text || '?');
    nameNode.title = name;
    root.append(nameNode);
  }

  return root;
}

const TRACK_SVG =
  '<path d="M9.5 17.5V6l9-2v11"/><circle cx="7" cy="17.5" r="2.5"/><circle cx="16" cy="15" r="2.5"/>';

/**
 * A cover photo served by the API (`GET …/cover`), with the same footprint
 * as the deterministic tiles. When the item has no cached art (404) or the
 * image fails to load, it swaps itself for the fallback tile (disc by
 * default) — call sites never handle the fallback. No width/height: artwork
 * dimensions vary per item and CSS (`aspect-ratio: 1`) reserves the space.
 */
export function coverArt(kind, id, alt = '', options = {}) {
  const { eager, fallback } = options;
  const img = document.createElement('img');
  img.className = 'cover-img';
  img.src =
    kind === 'release'
      ? coverUrl.release(id)
      : kind === 'group'
        ? coverUrl.releaseGroup(id)
        : coverUrl.artist(id);
  img.alt = alt;
  img.decoding = 'async';
  img.loading = eager ? 'eager' : 'lazy';
  img.addEventListener(
    'error',
    () => {
      const fb = fallback ? fallback() : discArt(id);
      const name = img.style.getPropertyValue('view-transition-name');
      if (name) setSharedArtName(fb, name);
      img.replaceWith(fb);
    },
    { once: true },
  );
  return img;
}

/**
 * A deterministic disc tile for release groups and releases: coloured card
 * stock with a vinyl record and a blank centre label. No letters, no images,
 * no network.
 */
export function discArt(seed, className = '') {
  const root = el('div', `disc${className ? ` ${className}` : ''}`);
  const hash = hashString(seed || 'disc');
  const hue = ART_HUES[hash % ART_HUES.length];

  root.style.setProperty('--disc-hue', String(hue));
  root.style.setProperty('--disc-angle', `${(hash % 24) - 12}deg`);
  root.setAttribute('aria-hidden', 'true');

  const record = el('span', 'disc__record');
  const ring = el('span', 'disc__ring');
  const label = el('span', 'disc__label');
  root.append(record, ring, label);

  return root;
}

/**
 * A deterministic icon tile for tracks: tinted card stock with a music-note
 * glyph. No letters, no images, no network.
 */
export function trackArt(seed, className = '') {
  const root = el('div', `art art--track${className ? ` ${className}` : ''}`);
  const hash = hashString(seed || 'track');
  const hue = ART_HUES[hash % ART_HUES.length];

  root.style.setProperty('--art-hue', String(hue));
  root.setAttribute('aria-hidden', 'true');

  const svgNS = 'http://www.w3.org/2000/svg';
  const icon = document.createElementNS(svgNS, 'svg');
  icon.setAttribute('viewBox', '0 0 24 24');
  icon.setAttribute('class', 'art__icon');
  icon.setAttribute('aria-hidden', 'true');
  icon.innerHTML = TRACK_SVG;

  root.append(icon);

  return root;
}

let toastTimer;

export function toast(message, tone = 'ok') {
  const node = document.getElementById('toast');
  if (!node) return;

  node.textContent = message;
  node.dataset.tone = tone;
  node.classList.add('is-visible');

  window.clearTimeout(toastTimer);
  toastTimer = window.setTimeout(() => {
    node.classList.remove('is-visible');
  }, 4200);
}

export function setFormStatus(node, message, tone = 'info') {
  if (!node) return;
  node.textContent = message;
  node.dataset.tone = tone;
  if (tone === 'error' && message) {
    // Move focus to the error so screen-reader and keyboard users land on
    // it; the node is only ever focused programmatically.
    if (!node.hasAttribute('tabindex')) node.setAttribute('tabindex', '-1');
    node.focus({ preventScroll: true });
  }
}

export function setBusy(button, busy, busyLabel = 'Working…') {
  if (!button) return;
  if (busy) {
    if (!button.dataset.label) button.dataset.label = button.textContent ?? '';
    button.textContent = busyLabel;
    button.disabled = true;
  } else {
    button.textContent = button.dataset.label ?? button.textContent;
    button.disabled = false;
  }
}

/**
 * Cover/photo upload limit shared with the API (15MB, same as the artwork
 * fetcher cap). The server enforces it; the client prechecks so an
 * oversized pick fails fast without a round trip.
 */
export const COVER_UPLOAD_MAX_BYTES = 15 * 1024 * 1024;

/** MIME types the cover endpoints accept (sniffed server-side). */
export const COVER_UPLOAD_ACCEPT = 'image/jpeg,image/png,image/webp';

/**
 * Parses a pasted image URL for a cover/photo upload. Returns `{url}` with
 * the normalized link, or `{error}` with a message safe to show inline.
 */
export function parseImageURL(value) {
  const raw = (value ?? '').trim();
  if (!raw) return { error: 'Paste an image URL first.' };
  let parsed;
  try {
    parsed = new URL(raw);
  } catch {
    return { error: 'That URL doesn’t look right — paste the full link.' };
  }
  if (parsed.protocol !== 'http:' && parsed.protocol !== 'https:') {
    return { error: 'Use an http(s) image link.' };
  }
  if (parsed.username || parsed.password) {
    return { error: 'Use an http(s) image link.' };
  }
  return { url: parsed.toString() };
}

/**
 * Hover overlay for the detail hero art: icon-only refresh, upload and
 * remove buttons over the image, revealed on hover/focus (always visible
 * on touch). Callers render the art node, append `tools` to the same hero
 * container, and drive `setHasArt` as the image proves itself so Remove
 * only shows for real art. Busy state is the caller's via `setBusy`.
 *
 * When `onUploadUrl` is given, the upload button opens a small dialog with
 * both choices — pick a file, or paste a direct image URL — instead of
 * opening the file picker straight away.
 */
export function coverTools(options = {}) {
  const {
    refreshLabel = 'Refresh',
    refreshTitle,
    uploadLabel = 'Upload',
    uploadTitle,
    uploadDialogTitle = 'Upload image',
    uploadDialogCopy = 'Choose an image file, or paste a direct link to a JPEG, PNG, or WebP image (max 15MB).',
    removeLabel = 'Remove',
    removeTitle,
    onRefresh,
    onUpload,
    onUploadUrl,
    onRemove,
  } = options;
  const tools = el('div', 'hero-media__tools');
  tools.setAttribute('role', 'group');
  tools.setAttribute('aria-label', 'Artwork actions');
  const refreshButton = el(
    'button',
    'hero-media__btn btn--icon btn--icon-refresh',
  );
  refreshButton.type = 'button';
  refreshButton.setAttribute('aria-label', refreshLabel);
  if (refreshTitle) refreshButton.title = refreshTitle;
  const uploadButton = el(
    'button',
    'hero-media__btn btn--icon btn--icon-upload',
  );
  uploadButton.type = 'button';
  uploadButton.setAttribute('aria-label', uploadLabel);
  if (uploadTitle) uploadButton.title = uploadTitle;
  const removeButton = el(
    'button',
    'hero-media__btn btn--icon btn--icon-trash',
  );
  removeButton.type = 'button';
  removeButton.setAttribute('aria-label', removeLabel);
  if (removeTitle) removeButton.title = removeTitle;
  removeButton.hidden = true;
  const input = document.createElement('input');
  input.type = 'file';
  input.accept = COVER_UPLOAD_ACCEPT;
  input.hidden = true;
  input.tabIndex = -1;
  input.setAttribute('aria-hidden', 'true');
  refreshButton.addEventListener('click', () => {
    if (typeof onRefresh === 'function') void onRefresh();
  });
  uploadButton.addEventListener('click', () => {
    if (typeof onUploadUrl === 'function') openUploadDialog();
    else input.click();
  });
  input.addEventListener('change', () => {
    const file = input.files?.[0];
    input.value = '';
    if (!file) return;
    if (uploadDialog) {
      chooseDialogFile(file);
      return;
    }
    if (typeof onUpload !== 'function') return;
    if (file.size > COVER_UPLOAD_MAX_BYTES) {
      toast('That image is over the 15MB limit.', 'error');
      return;
    }
    void onUpload(file);
  });
  removeButton.addEventListener('click', () => {
    if (typeof onRemove === 'function') void onRemove();
  });
  tools.append(refreshButton, uploadButton, removeButton, input);
  const source = el('span', 'hero-media__source');
  source.hidden = true;
  source.setAttribute('aria-hidden', 'true');

  // The open upload dialog, if any. While set, picked files route to the
  // dialog (inline size error or close + upload) instead of uploading
  // straight away. Only one dialog opens at a time.
  let uploadDialog = null;

  function openUploadDialog() {
    if (uploadDialog) {
      uploadDialog.querySelector('input[type="url"]')?.focus();
      return;
    }
    const dialog = document.createElement('dialog');
    dialog.setAttribute('aria-label', uploadDialogTitle);
    const form = el('form', 'dialog__panel');
    form.method = 'dialog';

    const head = el('div', 'dialog__head');
    const headText = el('div');
    headText.append(
      el('p', 'eyebrow', 'Artwork'),
      el('h2', '', uploadDialogTitle),
    );
    const close = el('button', 'icon-btn', '×');
    close.type = 'button';
    close.setAttribute('aria-label', 'Close');
    head.append(headText, close);

    const copy = el('p', 'dialog__copy', uploadDialogCopy);

    const choose = el(
      'button',
      'btn btn--secondary btn--icon btn--icon-upload',
      'Choose file…',
    );
    choose.type = 'button';

    const divider = el('div', 'dialog__divider', 'or');

    const field = el('label', 'field', 'Image URL');
    const urlInput = document.createElement('input');
    urlInput.type = 'url';
    urlInput.placeholder = 'https://…';
    urlInput.autocomplete = 'off';
    urlInput.spellcheck = false;
    field.append(urlInput);

    const status = el('p', 'form-status');
    status.setAttribute('role', 'status');

    const actions = el('div', 'dialog__actions');
    const cancel = el('button', 'btn btn--ghost', 'Cancel');
    cancel.type = 'button';
    const confirm = el('button', 'btn btn--primary', 'Use URL');
    confirm.type = 'submit';
    actions.append(cancel, confirm);

    form.append(head, copy, choose, divider, field, status, actions);
    dialog.append(form);
    document.body.append(dialog);
    uploadDialog = dialog;

    const closeDialog = () => {
      uploadDialog = null;
      dialog.close();
      dialog.remove();
    };

    close.addEventListener('click', closeDialog);
    cancel.addEventListener('click', closeDialog);
    dialog.addEventListener('click', (event) => {
      if (event.target === dialog) closeDialog();
    });
    dialog.addEventListener('cancel', () => {
      uploadDialog = null;
      dialog.remove();
    });
    choose.addEventListener('click', () => input.click());
    form.addEventListener('submit', (event) => {
      event.preventDefault();
      const parsed = parseImageURL(urlInput.value);
      if (parsed.error) {
        setFormStatus(status, parsed.error, 'error');
        return;
      }
      const url = parsed.url;
      closeDialog();
      void onUploadUrl(url);
    });

    dialog.showModal();
    urlInput.focus();
  }

  function chooseDialogFile(file) {
    if (!uploadDialog) return;
    const status = uploadDialog.querySelector('.form-status');
    if (file.size > COVER_UPLOAD_MAX_BYTES) {
      setFormStatus(
        status,
        'That image is over the 15MB limit.',
        'error',
      );
      return;
    }
    const node = uploadDialog;
    uploadDialog = null;
    node.close();
    node.remove();
    if (typeof onUpload === 'function') void onUpload(file);
  }

  return {
    tools,
    refreshButton,
    uploadButton,
    uploadInput: input,
    removeButton,
    source,
    setHasArt(has) {
      removeButton.hidden = !has;
      if (!has) setSourceText('');
    },
    setSource(text) {
      setSourceText(text);
    },
    setBusy(busy) {
      refreshButton.disabled = busy;
      uploadButton.disabled = busy;
      removeButton.disabled = busy;
    },
  };

  function setSourceText(text) {
    source.textContent = text || '';
    source.hidden = !text;
  }
}

export async function mapLimit(items, limit, fn) {
  const results = Array.from({ length: items.length });
  let next = 0;

  const workers = Array.from(
    { length: Math.min(Math.max(1, limit), items.length) },
    async () => {
      for (;;) {
        const index = next;
        next += 1;
        if (index >= items.length) break;
        results[index] = await fn(items[index], index);
      }
    },
  );

  await Promise.all(workers);
  return results;
}

export function skeletonGrid(container, count = 8, variant = 'artist') {
  clear(container);
  for (let i = 0; i < count; i += 1) {
    const card = el('div', variant === 'artist' ? 'artist-card' : 'rg-card');
    card.append(el('div', 'skeleton skeleton--cover'));
    const body = el('div', 'skeleton-card__body');
    body.append(
      el('div', 'skeleton skeleton--line skeleton--wide'),
      el('div', 'skeleton skeleton--line skeleton--short'),
    );
    card.append(body);
    container.append(card);
  }
}

export function emptyState(title, body, action) {
  const wrap = el('div', 'empty');
  wrap.append(
    el('p', 'eyebrow', 'Nothing here'),
    el('h3', '', title),
    el('p', '', body),
  );
  if (action) wrap.append(link(action.href, action.label, 'btn btn--secondary'));
  return wrap;
}

/**
 * Attaches a clear (×) button to a search input. The button lives inside a
 * `span.search-control` wrapper so it can sit at the input's right edge no
 * matter which label or container the field renders in. Visibility is purely
 * CSS (`:placeholder-shown`), so programmatic clears (dialog resets, open
 * handlers) hide it with no extra JS. Clicking clears the field, re-fires
 * `input`/`change` so every existing filter re-runs, and keeps focus in the
 * field. Safe to call twice — extra calls are no-ops.
 */
export function attachSearchClear(input) {
  if (!input || input.type !== 'search') return;
  if (input.dataset.clearAttached) return;
  input.dataset.clearAttached = 'true';

  const control = document.createElement('span');
  control.className = 'search-control';
  input.before(control);
  control.append(input);

  const button = document.createElement('button');
  button.type = 'button';
  button.className = 'search-clear';
  button.setAttribute('aria-label', 'Clear search');
  button.title = 'Clear search';
  // Kept out of the Tab order so Tab moves from the field straight to what
  // follows it (e.g. the topbar result list); the button stays clickable
  // with a pointer and reachable to assistive tech via its label.
  button.tabIndex = -1;
  button.textContent = '×';
  button.addEventListener('click', () => {
    if (!input.value) {
      input.focus();
      return;
    }
    input.value = '';
    input.dispatchEvent(new Event('input', { bubbles: true }));
    input.dispatchEvent(new Event('change', { bubbles: true }));
    input.focus();
  });
  control.append(button);
}

/**
 * A searchable single-select list used by the link wizard steps and the
 * switch-release dialog. Items carry `{data, title, meta?, search?,
 * artSeed?, artKind?, number?, href?}`; `artKind` is `artist` (avatar),
 * `track` (note tile), or anything else (group cover), and `number` renders
 * a short tile when there is no art seed. Selection is single-pick: `onSelect`
 * fires on click and the pressed row is marked with `aria-pressed`. When
 * `href` is set, a MusicBrainz icon link renders beside the row (a sibling
 * of the select button, never nested inside it).
 */
export function picker(items, options) {
  const wrap = el('div', 'picker');
  const searchWrap = el('label', 'picker__search');
  const input = el('input');
  input.type = 'search';
  input.name = 'q';
  input.placeholder = options.placeholder;
  input.setAttribute('aria-label', options.placeholder.replace(/…$/, ''));
  input.autocomplete = 'off';
  input.spellcheck = false;
  searchWrap.append(input);
  attachSearchClear(input);
  wrap.append(searchWrap);

  const listNode = el('div', 'picker__list');
  const entries = [];
  const noMatch = el('div', 'picker__empty', 'No matches.');
  noMatch.hidden = true;

  for (const item of items) {
    const button = el('button', 'pick');
    button.type = 'button';
    button.setAttribute(
      'aria-pressed',
      options.isSelected(item.data) ? 'true' : 'false',
    );

    const art = el('span', 'pick__art');
    if (item.artSeed) {
      art.append(
        item.artKind === 'artist'
          ? artistAvatar(item.artSeed, item.title, '', {
              variant: 'initials',
            })
          : item.artKind === 'track'
            ? trackArt(item.artSeed)
            : coverArt('group', item.artSeed, item.title),
      );
    } else {
      art.append(el('span', 'pick__num', item.number ?? ''));
    }

    const main = el('span', 'pick__main');
    main.append(el('span', 'pick__title', item.title));
    if (item.meta) main.append(el('span', 'pick__meta', item.meta));

    button.append(art, main, el('span', 'pick__mark', '✓'));

    button.addEventListener('click', () => {
      options.onSelect(item.data);
      for (const entry of entries) {
        entry.button.setAttribute(
          'aria-pressed',
          entry.button === button ? 'true' : 'false',
        );
      }
    });

    // An outbound link (MusicBrainz) sits beside the select button so
    // keyboard and screen-reader users get two distinct controls.
    const row = item.href ? el('div', 'pick-row') : null;
    if (row) {
      row.append(
        button,
        mbLogoLink(item.href, 'pick__ext', `Open ${item.title} on MusicBrainz`),
      );
      listNode.append(row);
    } else {
      listNode.append(button);
    }
    entries.push({
      button,
      row: row ?? button,
      text: normalize(
        `${item.title} ${item.meta ?? ''} ${item.search ?? ''}`,
      ),
    });
  }

  if (items.length === 0) {
    listNode.append(el('div', 'picker__empty', options.emptyText));
  } else {
    listNode.append(noMatch);
  }

  input.addEventListener('input', () => {
    const query = normalize(input.value);
    let visible = 0;
    for (const entry of entries) {
      const show = !query || entry.text.includes(query);
      entry.row.hidden = !show;
      if (show) visible += 1;
    }
    noMatch.hidden = visible > 0;
  });

  wrap.append(listNode);

  if (options.autoFocus !== false && window.matchMedia('(pointer: fine)').matches) {
    requestAnimationFrame(() => input.focus());
  }

  return wrap;
}

/**
 * Shared permanent-delete dialog. Replaces window.confirm for artist and
 * release-group removes: an unchecked "Permanently delete" checkbox plus
 * Cancel / Remove actions. Resolves {confirmed, permanent} and removes
 * itself; Escape or backdrop click cancels.
 */
export function openDeleteDialog({ title, copy, permanentHint }) {
  return new Promise((resolve) => {
    const dialog = document.createElement('dialog');
    dialog.setAttribute('aria-label', title);
    const form = el('form', 'dialog__panel');
    form.method = 'dialog';

    const head = el('div', 'dialog__head');
    const headText = el('div');
    headText.append(el('p', 'eyebrow', 'Remove'), el('h2', '', title));
    const close = el('button', 'icon-btn', '×');
    close.type = 'button';
    close.setAttribute('aria-label', 'Close');
    head.append(headText, close);

    const body = el('p', 'dialog__copy', copy);

    const permanentLabel = el('label', 'delete-dialog__permanent');
    const checkbox = document.createElement('input');
    checkbox.type = 'checkbox';
    checkbox.name = 'permanent';
    const hint = el('span', '', permanentHint);
    permanentLabel.append(checkbox, hint);

    const status = el('p', 'form-status');
    status.setAttribute('role', 'status');

    const actions = el('div', 'dialog__actions');
    const cancel = el('button', 'btn btn--ghost', 'Cancel');
    cancel.type = 'button';
    const confirm = el('button', 'btn btn--danger', 'Remove');
    confirm.type = 'submit';
    actions.append(cancel, confirm);

    form.append(head, body, permanentLabel, status, actions);
    dialog.append(form);
    document.body.append(dialog);

    let settled = false;
    const done = (value) => {
      if (settled) return;
      settled = true;
      dialog.close();
      dialog.remove();
      resolve(value);
    };

    close.addEventListener('click', () => done({ confirmed: false }));
    cancel.addEventListener('click', () => done({ confirmed: false }));
    dialog.addEventListener('click', (event) => {
      if (event.target === dialog) done({ confirmed: false });
    });
    dialog.addEventListener('cancel', () => done({ confirmed: false }));
    form.addEventListener('submit', (event) => {
      event.preventDefault();
      done({ confirmed: true, permanent: checkbox.checked });
    });

    dialog.showModal();
  });
}

function qualityLabel(file) {
  const base = (file.format_hint || 'audio').toUpperCase();
  return file.bitrate_kbps > 0
    ? `${base} · ${file.bitrate_kbps.toLocaleString()} kbps`
    : base;
}

function sampleRateLabel(hz) {
  return `${(hz / 1000).toFixed(1).replace(/\.0$/, '')} kHz`;
}

/**
 * Shared file-details dialog: the standalone /file page's content (cover
 * art, link panel, stats, detail table, and Refresh/Unlink/Delete
 * actions) in a modal, so list pages can show a file in place instead of
 * navigating away. `seed` is a file object from a list response (used for
 * the instant heading) or a bare id; the dialog always re-fetches the
 * fresh record. `options.onChanged` runs after a successful Refresh,
 * Unlink, or Delete so the host page can reload its list. Unlink
 * re-renders the dialog in its unlinked state; Delete closes it.
 */
export function openFileDialog(seed, options = {}) {
  const onChanged = options.onChanged ?? (() => {});
  const fileID =
    seed && typeof seed === 'object' ? seed.id : seed;
  const seedName =
    seed && typeof seed === 'object' && seed.path
      ? baseName(seed.path)
      : 'File';

  const dialog = document.createElement('dialog');
  dialog.className = 'file-dialog';
  dialog.setAttribute('aria-labelledby', 'file-dialog-title');
  const panel = el('div', 'dialog__panel');
  dialog.append(panel);
  document.body.append(dialog);

  let current = null;
  let actionBusy = false;

  function closeDialog() {
    if (actionBusy || !dialog.open) return;
    dialog.close();
  }
  dialog.addEventListener('close', () => dialog.remove());
  dialog.addEventListener('click', (event) => {
    if (event.target === dialog) closeDialog();
  });
  dialog.addEventListener('cancel', (event) => {
    if (actionBusy) event.preventDefault();
  });

  function buildHead(titleText) {
    const head = el('div', 'dialog__head');
    const headText = el('div');
    const title = el('h2', '', titleText);
    title.id = 'file-dialog-title';
    headText.append(el('p', 'eyebrow', 'File'), title);
    const close = el('button', 'icon-btn', '×');
    close.type = 'button';
    close.setAttribute('aria-label', 'Close');
    close.addEventListener('click', closeDialog);
    head.append(headText, close);
    return head;
  }

  async function responseMessage(response) {
    let message = response.statusText;
    try {
      message = (await response.json()).error ?? message;
    } catch {
      /* keep status text */
    }
    return message;
  }

  function metaRow(label, valueNode) {
    const row = el('div', 'link-panel__meta');
    row.append(el('span', '', label), valueNode);
    return row;
  }

  function renderLinkInfo(file) {
    const info = el('div', 'file-dialog__info');

    const track = file.track;
    if (track) {
      info.append(el('div', 'link-panel__title', track.title));
      const artist = creditName(track.credit);
      if (artist) {
        const line = el('p', 'muted');
        const first = track.credit?.[0];
        const firstName = first?.credited_name || first?.name || '';
        if (first?.artist_id && firstName) {
          line.append(
            link(
              `/artist?id=${encodeURIComponent(first.artist_id)}`,
              firstName,
            ),
          );
          const suffix = artist.startsWith(firstName)
            ? artist.slice(firstName.length)
            : '';
          if (suffix) line.append(document.createTextNode(suffix));
        } else {
          line.append(document.createTextNode(artist));
        }
        info.append(line);
      }
      info.append(
        metaRow('Release', el('span', '', track.release?.title || '—')),
      );
      if (track.group?.id) {
        info.append(
          metaRow(
            'Group',
            link(
              `/release-group?id=${encodeURIComponent(track.group.id)}`,
              track.group.title,
            ),
          ),
        );
      }
    } else if (file.track_id) {
      info.append(el('div', 'link-panel__title', 'This file is linked'));
    } else {
      info.append(
        el('div', 'link-panel__title', 'This file isn’t linked yet'),
        el(
          'p',
          'muted',
          'Choose an artist, release group, release, and track to write MusicBrainz tags.',
        ),
      );
    }
    return info;
  }

  function detailRow(label, value, mono = false) {
    const row = el('tr');
    const head = el('th', '', label);
    head.scope = 'row';
    const cell = el('td', mono ? 'mono' : '');
    if (typeof value === 'string') cell.textContent = value;
    else cell.append(value);
    row.append(head, cell);
    return row;
  }

  function render(file) {
    current = file;
    const name = baseName(file.path);
    panel.replaceChildren();

    const hero = el('div', 'file-dialog__hero');
    const art = el('div', 'file-dialog__art');
    if (file.track?.group?.id) {
      art.append(
        coverArt('group', file.track.group.id, `${file.track.group.title} cover`),
      );
    } else {
      art.append(discArt(file.path));
    }
    hero.append(art, renderLinkInfo(file));

    const recordingID = file.track?.recording_id || '';
    const recordingNode = recordingID
      ? externalLink(
          mbUrl.recording(recordingID),
          recordingID,
          'track-link',
        )
      : '—';

    const tbody = el('tbody');
    tbody.append(
      detailRow('Path', file.path, true),
      detailRow('Format hint', file.format_hint || '—'),
      detailRow('Quality', qualityLabel(file)),
      detailRow(
        'Bitrate',
        file.bitrate_kbps > 0
          ? `${file.bitrate_kbps.toLocaleString()} kbps`
          : '—',
      ),
      detailRow(
        'Sample rate',
        file.sample_rate > 0 ? sampleRateLabel(file.sample_rate) : '—',
      ),
      detailRow('Channels', file.channels > 0 ? String(file.channels) : '—'),
      detailRow(
        'Bit depth',
        file.bit_depth > 0 ? `${file.bit_depth}-bit` : '—',
      ),
      detailRow(
        'Duration',
        file.duration_ms > 0 ? fmtDuration(file.duration_ms) : '—',
      ),
      detailRow('Size', formatBytes(file.size_bytes)),
      detailRow(
        'Modified',
        file.mtime_ns > 0
          ? formatDateTime(new Date(file.mtime_ns / 1_000_000).toISOString())
          : '—',
      ),
      detailRow('Scanned', formatDateTime(file.scanned_at)),
      detailRow('Link', file.track_id ? 'Linked' : 'Unlinked'),
      detailRow('Recording MBID', recordingNode, true),
    );
    const table = el('table', 'data-table detail-table');
    table.append(tbody);
    const tableWrap = el('div', 'table-wrap');
    tableWrap.append(table);

    panel.append(buildHead(name), hero, tableWrap, renderActions(file));
  }

  function actionButton(label, className, onClick, title) {
    const button = el('button', className, label);
    button.type = 'button';
    if (title) button.title = title;
    button.addEventListener('click', () => void onClick(button));
    return button;
  }

  function renderActions(file) {
    const actions = el('div', 'dialog__actions file-dialog__actions');
    if (file.track_id) {
      actions.append(
        actionButton(
          'Refresh tags',
          'btn btn--secondary btn--icon btn--icon-refresh',
          refreshFile,
        ),
        actionButton(
          'Unlink',
          'btn btn--danger btn--icon btn--icon-trash',
          unlinkFile,
        ),
      );
    } else {
      // A plain <a> inside a modal <dialog> gets its navigation eaten in
      // some engines (the dialog closes and the click goes nowhere), so
      // close explicitly and navigate from code instead.
      const linkButton = el(
        'button',
        'btn btn--primary btn--icon btn--icon-link',
        'Link this file',
      );
      linkButton.type = 'button';
      linkButton.addEventListener('click', () => {
        const href = `/link?file=${file.id}`;
        dialog.close();
        window.location.assign(href);
      });
      actions.append(
        linkButton,
        actionButton(
          'Delete file',
          'btn btn--danger btn--icon btn--icon-trash',
          deleteFile,
        ),
      );
    }
    return actions;
  }

  async function refreshFile(button) {
    if (!current || actionBusy) return;
    const name = baseName(current.path);
    actionBusy = true;
    setBusy(button, true, 'Refreshing…');
    try {
      const response = await api.refreshFile(current.id);
      if (!response.ok) {
        toast(
          `Could not refresh tags: ${await responseMessage(response)}`,
          'error',
        );
        return;
      }
      toast(`Tags refreshed for ${name}.`, 'ok');
      onChanged();
      await load();
    } catch (error) {
      const message =
        error instanceof Error ? error.message : String(error);
      toast(`Could not refresh tags: ${message}`, 'error');
    } finally {
      actionBusy = false;
      setBusy(button, false);
    }
  }

  async function unlinkFile(button) {
    if (!current || actionBusy) return;
    const name = baseName(current.path);
    const confirmed = await confirmAction({
      title: 'Unlink file?',
      message: `Remove the MusicBrainz link and clear tags from “${name}”?`,
      confirmLabel: 'Unlink',
      danger: true,
    });
    if (!confirmed) return;
    actionBusy = true;
    setBusy(button, true, 'Unlinking…');
    try {
      const response = await api.unlink(current.id);
      if (!response.ok) {
        toast(
          `Could not unlink: ${await responseMessage(response)}`,
          'error',
        );
        return;
      }
      toast(`${name} unlinked.`, 'ok');
      onChanged();
      await load();
    } catch (error) {
      const message =
        error instanceof Error ? error.message : String(error);
      toast(`Could not unlink: ${message}`, 'error');
    } finally {
      actionBusy = false;
      setBusy(button, false);
    }
  }

  async function deleteFile(button) {
    if (!current || actionBusy) return;
    const name = baseName(current.path);
    const confirmed = await confirmAction({
      title: 'Delete file?',
      message: `Permanently delete “${name}” at ${current.path}? Its folder is removed too if left empty. This cannot be undone.`,
      confirmLabel: 'Delete file',
      danger: true,
    });
    if (!confirmed) return;
    actionBusy = true;
    setBusy(button, true, 'Deleting…');
    try {
      const response = await api.deleteFile(current.id);
      if (response.status === 409) {
        toast('Unlink this file before deleting it.', 'error');
        await load();
        return;
      }
      if (!response.ok) {
        toast(
          `Could not delete: ${await responseMessage(response)}`,
          'error',
        );
        return;
      }
      toast(`${name} deleted.`, 'ok');
      actionBusy = false;
      dialog.close();
      onChanged();
    } catch (error) {
      const message =
        error instanceof Error ? error.message : String(error);
      toast(`Could not delete: ${message}`, 'error');
    } finally {
      actionBusy = false;
      setBusy(button, false);
    }
  }

  function renderError(message) {
    const notice = el('div', 'notice is-error', message);
    const actions = el('div', 'dialog__actions');
    const close = el('button', 'btn btn--secondary', 'Close');
    close.type = 'button';
    close.addEventListener('click', closeDialog);
    actions.append(close);
    panel.replaceChildren(buildHead(seedName), notice, actions);
  }

  async function load() {
    if (!fileID) {
      renderError('Missing file id.');
      return;
    }
    try {
      const file = await api.getFile(fileID, true);
      if (!file) {
        renderError('File not found.');
        return;
      }
      render(file);
    } catch (error) {
      const message =
        error instanceof Error ? error.message : String(error);
      renderError(`Could not load file: ${message}`);
    }
  }

  panel.append(
    buildHead(seedName),
    el('p', 'notice', 'Loading file…'),
  );
  dialog.showModal();
  void load();
}
