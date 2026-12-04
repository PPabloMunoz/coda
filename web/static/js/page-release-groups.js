// Release groups page: searchable, filterable, paginated grid ordered by
// most recently added first. Cards reuse the artist-page builders; the
// saved-release line hydrates from ?include=release without extra requests.

import { api, pageParams } from './api.js';
import { hydrateReleaseLine, releaseGroupCard } from './cards.js';
import { plural } from './format.js';
import {
  byId,
  clear,
  emptyState,
  mapLimit,
  skeletonGrid,
} from './ui.js';

function initReleaseGroupsPage() {
  const grid = byId('grid');
  const empty = byId('empty');
  const status = byId('status');
  const pageInfo = byId('page-info');
  const filter = byId('filter');
  const typeSelect = byId('type');
  const sortSelect = byId('sort');
  const limitSelect = byId('limit');
  const prev = byId('prev');
  const next = byId('next');

  const initial = pageParams(50);
  let limit = initial.limit;
  let offset = initial.offset;
  let total = 0;
  let groups = [];
  let loadToken = 0;
  let searchTimer;
  const releaseCache = new Map();

  limitSelect.value = String(limit);

  // Deep-linkable view state: limit/offset come from pageParams, the rest
  // is restored here so shared URLs reopen the same filtered view.
  const initialParams = new URLSearchParams(location.search);
  filter.value = initialParams.get('q') ?? '';
  const initialType = initialParams.get('type') ?? '';
  if (
    [...typeSelect.options].some((option) => option.value === initialType)
  ) {
    typeSelect.value = initialType;
  }
  const initialSort = `${initialParams.get('sort') ?? 'created'}:${initialParams.get('order') ?? 'desc'}`;
  if ([...sortSelect.options].some((option) => option.value === initialSort)) {
    sortSelect.value = initialSort;
  } else if (
    initialParams.get('sort') === null &&
    initialParams.get('order') === null
  ) {
    sortSelect.value = 'created:desc';
  }

  function render() {
    const query = filter.value.trim();

    clear(grid);
    const fragment = document.createDocumentFragment();
    const entries = [];
    for (const group of groups) {
      const { card, releaseLine } = releaseGroupCard(group, {
        showCredit: true,
      });
      fragment.append(card);
      entries.push({ group, line: releaseLine });
    }
    grid.append(fragment);

    if (groups.length === 0) {
      empty.hidden = false;
      let state;
      if (query || typeSelect.value) {
        state = emptyState(
          'No matching release groups',
          'Try a different search or type.',
        );
      } else if (total === 0 && offset === 0) {
        state = emptyState(
          'No release groups yet',
          'Add an artist and Coda will import their discography.',
        );
      } else {
        state = emptyState(
          'No release groups on this page',
          'The library changed since this page was loaded.',
          { href: '/release-groups', label: 'Start over' },
        );
      }
      empty.replaceChildren(state);
    } else {
      empty.hidden = true;
      empty.replaceChildren();
    }

    if (total > 0) {
      const end = offset + groups.length;
      status.textContent = `Showing ${offset + 1}–${end} of ${plural(total, 'release group')}`;
      const page = Math.floor(offset / limit) + 1;
      const pages = Math.max(1, Math.ceil(total / limit));
      pageInfo.textContent = `Page ${page} of ${pages}`;
    } else {
      status.textContent = query ? '0 matches' : '0 release groups';
      pageInfo.textContent = '';
    }

    prev.disabled = offset <= 0;
    next.disabled = offset + groups.length >= total;

    void mapLimit(entries, 4, ({ group, line }) =>
      hydrateReleaseLine(line, group, releaseCache),
    );
  }

  async function load() {
    const token = ++loadToken;
    const [sortField, sortOrder] = sortSelect.value.split(':');
    const type = typeSelect.value;

    prev.disabled = true;
    next.disabled = true;
    skeletonGrid(grid, Math.min(limit, 12), 'rg');
    status.textContent = 'Loading release groups…';

    try {
      const query = filter.value.trim();
      // The store falls back to artist order for unknown sort keys, so
      // "artist" intentionally sends no sort param (default ordering).
      const sort = sortField === 'artist' ? undefined : sortField;
      const page = await api.listReleaseGroups(limit, offset, {
        includeRelease: true,
        query,
        type: type || undefined,
        sort,
        order: sortOrder,
      });
      if (token !== loadToken) return;

      groups = page?.items ?? [];
      total = page?.total ?? 0;

      if (groups.length === 0 && offset > 0) {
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
      if (type) urlParams.set('type', type);
      if (sort) urlParams.set('sort', sort);
      else if (sortField === 'artist') urlParams.set('sort', 'artist');
      if (sortOrder) urlParams.set('order', sortOrder);
      history.replaceState(history.state, '', `?${urlParams.toString()}`);
    } catch (error) {
      if (token !== loadToken) return;
      clear(grid);
      empty.hidden = false;
      const message =
        error instanceof Error ? error.message : String(error);
      empty.replaceChildren(
        emptyState('Could not load release groups', message),
      );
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
  typeSelect.addEventListener('change', () => {
    offset = 0;
    void load();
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

initReleaseGroupsPage();
