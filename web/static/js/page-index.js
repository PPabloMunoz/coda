// Artists home page: grid + add-artist dialog.
// Ported from `src/pages/index.astro` — Astro guards dropped, runtime identical.

import {
  api,
  extractMbid,
  mbUrl,
  normMbid,
  MBID_RE,
} from './api.js';
import { artistCard } from './cards.js';
import { plural } from './format.js';
import {
  byId,
  clear,
  clearSessionFilters,
  clearStoredFilters,
  el,
  emptyState,
  loadSessionFilters,
  loadStoredFilters,
  normalize,
  saveSessionFilters,
  saveStoredFilters,
  setBusy,
  setFormStatus,
  skeletonGrid,
  artistAvatar,
  mbLogoLink,
  toast,
} from './ui.js';

function initArtistsPage() {
  const grid = byId('grid');
  const empty = byId('empty');
  const status = byId('status');
  const filter = byId('filter');
  const completenessSelect = byId('completeness');
  const sortSelect = byId('sort');
  const resetFiltersButton = byId('reset-filters');
  const refresh = byId('refresh');
  const dialog = byId('add-dialog');
  const form = byId('add-form');
  const mbidInput = byId('mbid');
  const artistSearchInput = byId('add-artist-search');
  const artistSearchButton = byId('artist-search-submit');
  const artistResults = byId('artist-results');
  const addStatus = byId('add-status');
  const addSubmit = byId('add-submit');
  const groupDialog = byId('add-group-dialog');
  const groupForm = byId('add-group-form');
  const groupMbidInput = byId('group-mbid');
  const groupStatus = byId('add-group-status');
  const groupSubmit = byId('add-group-submit');

  // View state layers, per field: URL param > stored filters > default.
  // Choices (completeness, sort) persist in localStorage; the typed
  // search text only in sessionStorage (see the ui.js filter helpers),
  // so a stale query never greets a fresh visit. The page always loads
  // the full library list once — filtering/sorting below is client-side
  // and never paginated.
  const FILTER_KEY = 'artists';
  const stored = loadStoredFilters(FILTER_KEY);
  const sessionStored = loadSessionFilters(FILTER_KEY);
  const initialParams = new URLSearchParams(location.search);
  filter.value =
    initialParams.get('q') ??
    (typeof sessionStored.q === 'string' ? sessionStored.q : '');
  const initialCompleteness =
    initialParams.get('completeness') ??
    (typeof stored.completeness === 'string' ? stored.completeness : '');
  if (
    [...completenessSelect.options].some(
      (option) => option.value === initialCompleteness,
    )
  ) {
    completenessSelect.value = initialCompleteness;
  }
  const initialSort =
    initialParams.get('sort') ??
    (typeof stored.sort === 'string' ? stored.sort : 'name:asc');
  if (
    [...sortSelect.options].some((option) => option.value === initialSort)
  ) {
    sortSelect.value = initialSort;
  }

  let artists = [];
  let loadToken = 0;
  let filterTimer;
  let artistSearchController = null;
  let artistSearchToken = 0;
  let addInFlight = false;
  let groupAddInFlight = false;

  // Same buckets as cards.js releaseCompleteness, over the artist stats
  // (artists with no saved primary tracks count as missing).
  function completenessOf(artist) {
    const stats = artist.stats;
    if (!stats || stats.linked_track_count === 0) return 'missing';
    if (
      stats.track_count > 0 &&
      stats.linked_track_count >= stats.track_count
    ) {
      return 'complete';
    }
    return 'partial';
  }

  function matchesFilters(artist, query, completeness) {
    if (completeness && completenessOf(artist) !== completeness) {
      return false;
    }
    if (!query) return true;
    const haystack = normalize(
      `${artist.name ?? ''} ${artist['sort-name'] ?? ''} ${artist.disambiguation ?? ''}`,
    );
    return haystack.includes(query);
  }

  function sortArtists(list) {
    const [field, order] = sortSelect.value.split(':');
    const num = (artist, key) => artist.stats?.[key] ?? 0;
    const byNameAsc = (a, b) =>
      normalize(a.name).localeCompare(normalize(b.name)) ||
      a.id.localeCompare(b.id);
    const comparators = {
      name: (a, b) => (order === 'desc' ? -1 : 1) * byNameAsc(a, b),
      sortname: (a, b) =>
        normalize(a['sort-name'] || a.name).localeCompare(
          normalize(b['sort-name'] || b.name),
        ) || byNameAsc(a, b),
      tracks: (a, b) =>
        num(b, 'track_count') - num(a, 'track_count') || byNameAsc(a, b),
      linked: (a, b) =>
        num(b, 'linked_track_count') - num(a, 'linked_track_count') ||
        byNameAsc(a, b),
      size: (a, b) =>
        num(b, 'size_bytes') - num(a, 'size_bytes') || byNameAsc(a, b),
      complete: (a, b) => {
        const ratio = (artist) => {
          const tracks = num(artist, 'track_count');
          return tracks > 0 ? num(artist, 'linked_track_count') / tracks : 0;
        };
        return (
          ratio(a) - ratio(b) ||
          num(a, 'linked_track_count') - num(b, 'linked_track_count') ||
          byNameAsc(a, b)
        );
      },
    };
    return [...list].sort(comparators[field] ?? comparators.name);
  }

  function persistView() {
    const query = filter.value.trim();
    const completeness = completenessSelect.value;
    const sort = sortSelect.value;
    const urlParams = new URLSearchParams();
    if (query) urlParams.set('q', query);
    if (completeness) urlParams.set('completeness', completeness);
    if (sort !== 'name:asc') urlParams.set('sort', sort);
    const qs = urlParams.toString();
    history.replaceState(history.state, '', qs ? `?${qs}` : '/');
    saveSessionFilters(FILTER_KEY, { q: query });
    saveStoredFilters(FILTER_KEY, { completeness, sort });
  }

  function render() {
    const query = normalize(filter.value.trim());
    const completeness = completenessSelect.value;
    const visible = sortArtists(
      artists.filter((artist) =>
        matchesFilters(artist, query, completeness),
      ),
    );

    clear(grid);
    const fragment = document.createDocumentFragment();
    for (const artist of visible) fragment.append(artistCard(artist));
    grid.append(fragment);

    if (visible.length === 0) {
      empty.hidden = false;
      const state = artists.length
        ? emptyState(
            'No matches',
            'Try a different filter or clear the filters.',
          )
        : emptyState(
            'No artists yet',
            'Add an artist by MusicBrainz ID and Coda will import the discography in the background.',
          );
      if (!artists.length) {
        const button = el('button', 'btn btn--primary', 'Add artist');
        button.type = 'button';
        button.addEventListener('click', openAdd);
        state.append(button);
      }
      empty.replaceChildren(state);
    } else {
      empty.hidden = true;
      empty.replaceChildren();
    }

    status.textContent =
      query || completeness
        ? `${visible.length} of ${plural(artists.length, 'artist')}`
        : plural(artists.length, 'artist');
  }

  async function load(quiet = false) {
    const token = ++loadToken;

    if (!quiet) skeletonGrid(grid, 10, 'artist');
    status.textContent = 'Loading artists…';

    try {
      const result = await api.listAllArtists({
        includeTrackStats: true,
      });
      if (token !== loadToken) return;
      artists = result.items;
      render();
      persistView();
    } catch (error) {
      if (token !== loadToken) return;
      clear(grid);
      empty.hidden = false;
      const message =
        error instanceof Error ? error.message : String(error);
      empty.replaceChildren(emptyState('Could not load artists', message));
      status.textContent = 'Failed to load';
    }
  }

  function setResultButtonsDisabled(disabled) {
    for (const button of artistResults.querySelectorAll('button')) {
      button.disabled = disabled;
    }
  }

  function renderArtistResults(items) {
    clear(artistResults);
    if (items.length === 0) return;

    const fragment = document.createDocumentFragment();
    for (const item of items) {
      const row = el('div', 'pick artist-result');

      const art = el('span', 'pick__art');
      art.append(
        artistAvatar(item.id, item.name, '', { variant: 'initials' }),
      );

      const main = el('span', 'pick__main');
      main.append(el('span', 'pick__title', item.name));
      const meta = [item.disambiguation, item.type, item.country]
        .filter(Boolean)
        .join(', ');
      if (meta) main.append(el('span', 'pick__meta', meta));

      const mbLink = mbLogoLink(
        mbUrl.artist(item.id),
        'pick__ext',
        `Open ${item.name} on MusicBrainz`,
      );

      const add = el('button', 'btn btn--sm btn--secondary', 'Add');
      add.type = 'button';
      add.addEventListener('click', () => {
        void addArtistById(item.id, item.name, add);
      });

      row.append(art, main, mbLink, add);
      fragment.append(row);
    }
    artistResults.append(fragment);
  }

  async function runArtistSearch(query) {
    const token = ++artistSearchToken;
    artistSearchController?.abort();
    const controller = new AbortController();
    artistSearchController = controller;

    clear(artistResults);
    artistSearchButton.disabled = true;
    artistSearchButton.textContent = 'Searching…';
    setFormStatus(addStatus, 'Searching MusicBrainz…');

    try {
      const page = await api.searchMusicBrainzArtists(
        query,
        controller.signal,
      );
      if (token !== artistSearchToken) return;

      const items = page?.items ?? [];
      renderArtistResults(items);
      setFormStatus(addStatus, items.length ? '' : 'No artists found.');
    } catch (error) {
      if (controller.signal.aborted || token !== artistSearchToken) return;
      clear(artistResults);
      const message =
        error instanceof Error ? error.message : String(error);
      setFormStatus(addStatus, `Search failed: ${message}`, 'error');
    } finally {
      if (token === artistSearchToken) {
        artistSearchButton.disabled = false;
        artistSearchButton.textContent = 'Search MusicBrainz';
      }
    }
  }

  function triggerArtistSearch() {
    if (artistSearchButton.disabled) return;

    const query = artistSearchInput.value.trim();
    if (query.length < 2) {
      clear(artistResults);
      setFormStatus(addStatus, 'Type at least 2 characters.', 'info');
      return;
    }

    void runArtistSearch(query);
  }

  async function addArtistById(id, displayName, button) {
    if (addInFlight) return;
    addInFlight = true;
    setResultButtonsDisabled(true);
    setBusy(button, true, 'Adding…');
    setFormStatus(addStatus, `Adding ${displayName ?? 'artist'}…`);

    try {
      const response = await api.addArtist(id);

      if (!response.ok) {
        if (response.status === 403) {
          setFormStatus(
            addStatus,
            'This artist was permanently deleted. Allow it again from Permanently deleted first.',
            'error',
          );
          return;
        }
        let message = response.statusText;
        try {
          const body = await response.json();
          if (typeof body?.error === 'string' && body.error) {
            message = body.error;
          }
        } catch {
          /* keep status text */
        }
        setFormStatus(addStatus, message, 'error');
        return;
      }

      let name = displayName ?? 'Artist';
      try {
        const body = await response.json();
        if (typeof body?.name === 'string') name = body.name;
      } catch {
        /* the import still started */
      }

      toast(`${name} added. Discography import started.`, 'ok');
      closeAdd();
      await load(true);
    } catch (error) {
      const message =
        error instanceof Error ? error.message : String(error);
      setFormStatus(addStatus, `Could not add artist: ${message}`, 'error');
    } finally {
      addInFlight = false;
      setResultButtonsDisabled(false);
      setBusy(button, false);
    }
  }

  function openAdd() {
    form.reset();
    artistSearchInput.value = '';
    artistSearchButton.disabled = false;
    artistSearchButton.textContent = 'Search MusicBrainz';
    clear(artistResults);
    artistSearchController?.abort();
    artistSearchToken += 1;
    setFormStatus(addStatus, '');
    dialog.showModal();
    if (window.matchMedia('(pointer: fine)').matches) {
      requestAnimationFrame(() => artistSearchInput.focus());
    }
  }

  function closeAdd() {
    artistSearchController?.abort();
    artistSearchToken += 1;
    dialog.close();
  }

  async function addGroupById(id, button) {
    if (groupAddInFlight) return;
    groupAddInFlight = true;
    setBusy(button, true, 'Adding…');
    setFormStatus(groupStatus, 'Adding release group…');

    try {
      const response = await api.addReleaseGroup(id);

      if (!response.ok) {
        let code = '';
        let message = response.statusText;
        try {
          const body = await response.json();
          if (typeof body?.error === 'string' && body.error) {
            message = body.error;
          }
          if (typeof body?.code === 'string' && body.code) {
            code = body.code;
          }
        } catch {
          /* keep status text */
        }
        if (response.status === 403) {
          setFormStatus(
            groupStatus,
            'This release group was permanently deleted. Allow it again from Permanently deleted first.',
            'error',
          );
          return;
        }
        if (response.status === 404) {
          setFormStatus(
            groupStatus,
            'No such release group on MusicBrainz, or it has no releases.',
            'error',
          );
          return;
        }
        if (code === 'INVALID_INPUT') {
          setFormStatus(
            groupStatus,
            'The group’s artist is not in your library yet — add the artist first.',
            'error',
          );
          return;
        }
        setFormStatus(groupStatus, message, 'error');
        return;
      }

      let groupId = id;
      let title = 'Release group';
      try {
        const body = await response.json();
        if (typeof body?.id === 'string' && body.id) groupId = body.id;
        if (typeof body?.title === 'string' && body.title) title = body.title;
      } catch {
        /* redirect with the pasted id */
      }

      const already = response.status === 200;
      toast(
        already
          ? `"${title}" is already in your library.`
          : `"${title}" added.`,
        'ok',
      );
      groupDialog.close();
      window.location.href = `/release-group?id=${encodeURIComponent(groupId)}`;
    } catch (error) {
      const message =
        error instanceof Error ? error.message : String(error);
      setFormStatus(groupStatus, `Could not add release group: ${message}`, 'error');
    } finally {
      groupAddInFlight = false;
      setBusy(button, false);
    }
  }

  function openGroupAdd() {
    groupForm.reset();
    setFormStatus(groupStatus, '');
    groupDialog.showModal();
    if (window.matchMedia('(pointer: fine)').matches) {
      requestAnimationFrame(() => groupMbidInput.focus());
    }
  }

  function closeGroupAdd() {
    groupDialog.close();
  }

  byId('add-open').addEventListener('click', openAdd);
  byId('add-close').addEventListener('click', closeAdd);
  byId('add-cancel').addEventListener('click', closeAdd);
  dialog.addEventListener('click', (event) => {
    if (event.target === dialog) closeAdd();
  });
  byId('add-group-open').addEventListener('click', openGroupAdd);
  byId('add-group-close').addEventListener('click', closeGroupAdd);
  byId('add-group-cancel').addEventListener('click', closeGroupAdd);
  groupDialog.addEventListener('click', (event) => {
    if (event.target === groupDialog) closeGroupAdd();
  });

  filter.addEventListener('input', () => {
    window.clearTimeout(filterTimer);
    filterTimer = window.setTimeout(() => {
      render();
      persistView();
    }, 250);
  });
  completenessSelect.addEventListener('change', () => {
    render();
    persistView();
  });
  sortSelect.addEventListener('change', () => {
    render();
    persistView();
  });
  resetFiltersButton.addEventListener('click', () => {
    clearStoredFilters(FILTER_KEY);
    clearSessionFilters(FILTER_KEY);
    filter.value = '';
    completenessSelect.value = '';
    sortSelect.value = 'name:asc';
    render();
    persistView();
  });
  artistSearchButton.addEventListener('click', triggerArtistSearch);
  artistSearchInput.addEventListener('keydown', (event) => {
    if (event.key !== 'Enter') return;
    event.preventDefault();
    triggerArtistSearch();
  });
  refresh.addEventListener('click', () => load(true));

  form.addEventListener('submit', (event) => {
    event.preventDefault();
    const id = extractMbid(mbidInput.value);

    if (!MBID_RE.test(id)) {
      setFormStatus(
        addStatus,
        'That doesn’t look like a MusicBrainz artist MBID or URL.',
        'error',
      );
      mbidInput.focus();
      return;
    }

    void addArtistById(id, undefined, addSubmit);
  });

  groupForm.addEventListener('submit', (event) => {
    event.preventDefault();
    const id = normMbid(groupMbidInput.value);

    if (!MBID_RE.test(id)) {
      setFormStatus(
        groupStatus,
        'That doesn’t look like a MusicBrainz release-group MBID.',
        'error',
      );
      groupMbidInput.focus();
      return;
    }

    void addGroupById(id, groupSubmit);
  });

  load();
}

initArtistsPage();
