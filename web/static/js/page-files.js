// All-files page: searchable, sortable, paginated file list.
// Ported from `src/pages/files.astro` — Astro guards dropped, runtime identical.

import {
  api,
  creditName,
  pageParams,
} from './api.js';
import {
  baseName,
  dirName,
  extension,
  formatBytes,
  formatDate,
  plural,
} from './format.js';
import {
  byId,
  clear,
  clearSessionFilters,
  clearStoredFilters,
  coverArt,
  discArt,
  el,
  emptyState,
  loadSessionFilters,
  loadStoredFilters,
  openFileDialog,
  saveSessionFilters,
  saveStoredFilters,
} from './ui.js';

function initFilesPage() {
  const list = byId('list');
  const empty = byId('empty');
  const status = byId('status');
  const pageInfo = byId('page-info');
  const filter = byId('filter');
  const sortSelect = byId('sort');
  const limitSelect = byId('limit');
  const prev = byId('prev');
  const next = byId('next');
  const resetFiltersButton = byId('reset-filters');

  // View state layers, per field: URL param > stored filters > default.
  const FILTER_KEY = 'files';
  const stored = loadStoredFilters(FILTER_KEY);
  const sessionStored = loadSessionFilters(FILTER_KEY);
  const initialParams = new URLSearchParams(location.search);
  const initial = pageParams(50);
  const storedLimitValue = Number(stored.limit);
  let limit = initialParams.has('limit')
    ? initial.limit
    : [...limitSelect.options].some(
        (option) => option.value === String(storedLimitValue),
      )
      ? storedLimitValue
      : 50;
  const storedOffsetValue = Number(stored.offset);
  let offset = initialParams.has('offset')
    ? initial.offset
    : Number.isInteger(storedOffsetValue) && storedOffsetValue >= 0
      ? storedOffsetValue
      : 0;
  let total = 0;
  let files = [];
  let loadToken = 0;
  let searchTimer;
  limitSelect.value = String(limit);

  filter.value =
    initialParams.get('q') ??
    (typeof sessionStored.q === 'string' ? sessionStored.q : '');
  const initialSortField =
    initialParams.get('sort') ??
    (typeof stored.sort === 'string' ? stored.sort : null);
  const initialSortOrder =
    initialParams.get('order') ??
    (typeof stored.order === 'string' ? stored.order : null);
  const initialSort = `${initialSortField ?? 'path'}:${initialSortOrder ?? 'asc'}`;
  if ([...sortSelect.options].some((option) => option.value === initialSort)) {
    sortSelect.value = initialSort;
  }

  function fileRow(file) {
    // The whole card is a button opening the file dialog; there are no
    // per-card actions anymore (they live in the dialog).
    const row = el(
      'button',
      `file-row file-card ${file.track_id ? 'is-linked' : 'is-unlinked'}`,
    );
    row.type = 'button';
    row.title = file.path;
    row.setAttribute('aria-label', `View details for ${baseName(file.path)}`);

    const art = el('span', 'file-card__art');
    if (file.track?.group?.id) {
      art.append(coverArt('group', file.track.group.id));
    } else {
      art.append(discArt(file.path));
    }

    const main = el('span', 'file-row__main');
    main.append(
      el('span', 'file-row__name', baseName(file.path)),
      el('span', 'file-row__path', dirName(file.path)),
    );

    if (file.track) {
      const artist = creditName(file.track.credit);
      main.append(
        el(
          'span',
          'file-row__track',
          artist ? `${file.track.title} — ${artist}` : file.track.title,
        ),
      );
    }

    const meta = el('span', 'file-row__meta');
    meta.append(
      el(
        'span',
        '',
        (file.format_hint || extension(file.path)).toUpperCase(),
      ),
      el('span', '', formatBytes(file.size_bytes)),
      el('span', '', `Scanned ${formatDate(file.scanned_at)}`),
    );
    main.append(meta);

    row.append(art, main);
    row.addEventListener('click', () =>
      openFileDialog(file, { onChanged: () => void load() }),
    );
    return row;
  }

  function render() {
    const query = filter.value.trim();

    clear(list);
    const fragment = document.createDocumentFragment();
    for (const file of files) fragment.append(fileRow(file));
    list.append(fragment);

    if (files.length === 0) {
      empty.hidden = false;
      let state;
      if (query) {
        state = emptyState(
          'No matching files',
          'Try a different path or clear the search.',
        );
      } else if (total === 0 && offset === 0) {
        state = emptyState(
          'No files scanned yet',
          'Add a root folder in config.yaml and restart Coda. Files appear here after a scan.',
        );
      } else {
        state = emptyState(
          'No files on this page',
          'The library changed since this page was loaded.',
          { href: '/files', label: 'Start over' },
        );
        state
          .querySelector('a')
          ?.addEventListener('click', () =>
            clearStoredFilters(FILTER_KEY),
          );
      }
      empty.replaceChildren(state);
    } else {
      empty.hidden = true;
      empty.replaceChildren();
    }

    if (total > 0) {
      const end = offset + files.length;
      status.textContent = `Showing ${offset + 1}–${end} of ${plural(total, 'file')}`;
      pageInfo.textContent = `Page ${Math.floor(offset / limit) + 1}`;
    } else {
      status.textContent = query ? '0 matches' : '0 files';
      pageInfo.textContent = '';
    }

    prev.disabled = offset <= 0;
    next.disabled = offset + limit >= total;
  }

  async function load() {
    const token = ++loadToken;
    const [sortField, sortOrder] = sortSelect.value.split(':');

    prev.disabled = true;
    next.disabled = true;
    status.textContent = 'Loading files…';

    try {
      const query = filter.value.trim();
      const page = await api.listFiles(limit, offset, {
        includeTrack: true,
        query,
        sort: sortField,
        order: sortOrder,
      });
      if (token !== loadToken) return;

      files = page?.items ?? [];
      total = page?.total ?? 0;

      if (files.length === 0 && offset > 0) {
        offset = Math.max(0, offset - limit);
        await load();
        return;
      }

      render();

      const urlParams = new URLSearchParams({
        limit: String(limit),
        offset: String(offset),
      });
      if (query) urlParams.set('q', query);
      if (sortField !== 'path' || sortOrder !== 'asc') {
        urlParams.set('sort', sortField);
        urlParams.set('order', sortOrder);
      }
      history.replaceState(history.state, '', `?${urlParams.toString()}`);
      saveSessionFilters(FILTER_KEY, { q: query });
      saveStoredFilters(FILTER_KEY, {
        sort: sortField,
        order: sortOrder,
        limit,
        offset,
      });
    } catch (error) {
      if (token !== loadToken) return;
      clear(list);
      empty.hidden = false;
      const message =
        error instanceof Error ? error.message : String(error);
      empty.replaceChildren(emptyState('Could not load files', message));
      status.textContent = 'Failed to load';
    }
  }

  filter.addEventListener('input', () => {
    window.clearTimeout(searchTimer);
    searchTimer = window.setTimeout(() => {
      offset = 0;
      void load();
    }, 250);
  });
  sortSelect.addEventListener('change', () => {
    offset = 0;
    void load();
  });
  limitSelect.addEventListener('change', () => {
    limit = Number(limitSelect.value) || 50;
    offset = 0;
    void load();
  });
  resetFiltersButton.addEventListener('click', () => {
    clearStoredFilters(FILTER_KEY);
    clearSessionFilters(FILTER_KEY);
    filter.value = '';
    sortSelect.value = 'path:asc';
    limit = 50;
    limitSelect.value = '50';
    offset = 0;
    void load();
  });
  prev.addEventListener('click', () => {
    offset = Math.max(0, offset - limit);
    void load();
  });
  next.addEventListener('click', () => {
    offset += limit;
    void load();
  });

  load();
}

initFilesPage();
