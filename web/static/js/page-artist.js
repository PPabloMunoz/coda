// Artist detail page: hero, import status, primary + guest release groups.
// Ported from `src/pages/artist.astro` — Astro page-swap hooks dropped, runtime identical.

import {
  api,
  ApiError,
  creditName,
  mbUrl,
} from './api.js';
import { hydrateReleaseLine, isGroupActive, releaseGroupCard, releaseGroupToggleButton } from './cards.js';
import {
  coverSourceBadge,
  coverSourceText,
  curateArtistLinks,
  formatBytes,
  formatDateTime,
  plural,
} from './format.js';
import {
  byId,
  clear,
  confirmAction,
  coverTools,
  el,
  emptyState,
  externalLink,
  mapLimit,
  normalize,
  openDeleteDialog,
  setBusy,
  setSharedArtName,
  sharedArtName,
  artistAvatar,
  coverArt,
  toast,
} from './ui.js';

const GROUP_TYPE_ORDER = ['album', 'ep', 'single', 'other'];

function normalizeGroupType(value) {
  return value === 'album' || value === 'ep' || value === 'single'
    ? value
    : 'other';
}

function matchesQuery(group, query) {
  if (!query) return true;
  return normalize(`${group.title} ${creditName(group.credit)}`).includes(
    query,
  );
}

function sortTypeGroups(typeGroups) {
  typeGroups.sort((a, b) => {
    const dateA = a.release?.date ?? '';
    const dateB = b.release?.date ?? '';
    if (dateA && dateB && dateA !== dateB) {
      return dateB.localeCompare(dateA);
    }
    if (dateA && !dateB) return -1;
    if (!dateA && dateB) return 1;
    return a.title.localeCompare(b.title, undefined, {
      sensitivity: 'base',
    });
  });
}

function initArtistPage() {
  const status = byId('status');
  const content = byId('content');
  const crumb = byId('crumb');
  const heroArt = byId('hero-art');
  const artistName = byId('artist-name');
  const artistMb = byId('artist-mb');
  const artistMbRow = byId('artist-mb-row');
  const artistActions = byId('artist-actions');
  const importStatusNode = byId('import-status');
  const trackTotal = byId('track-total');
  const artistSize = byId('artist-size');
  const artistSizeValue = byId('artist-size-value');
  const artistSizeSep = byId('artist-size-sep');
  const linkedBar = byId('linked-bar');
  const linkedFill = byId('linked-fill');
  const groupStatus = byId('group-status');
  const legendComplete = byId('legend-complete');
  const legendPartial = byId('legend-partial');
  const legendMissing = byId('legend-missing');
  const legendSkipped = byId('legend-skipped');
  const filter = byId('filter');
  const groupsNode = byId('groups');
  const groupsEmpty = byId('groups-empty');
  const appearsSection = byId('appears-section');
  const appearsGroupsNode = byId('appears-groups');
  const appearsEmpty = byId('appears-empty');
  const appearsStatus = byId('appears-status');

  const artistID = new URLSearchParams(location.search).get('id') ?? '';
  const releaseCache = new Map();
  // Same-hue tile shown instantly; replaced with the named artist on load.
  {
    const heroName = artistID ? sharedArtName('artist', artistID) : null;
    if (heroName) {
      const placeholder = artistAvatar(artistID, '', {
        variant: 'initials',
      });
      for (const label of placeholder.querySelectorAll('span')) {
        label.remove();
      }
      setSharedArtName(placeholder, heroName);
      heroArt.replaceChildren(placeholder);
    }
  }
  let groups = [];
  let appearsGroups = [];
  let artist = null;
  let coverInFlight = false;
  let heroTools = null;
  let heroRefreshTagsButton = null;
  let tagsRefreshInFlight = false;
  let refreshTagsTimer = null;
  let coverMetaToken = 0;
  let importPollTimer;
  let importPollToken = 0;
  let lastImportState = 'idle';
  let loadToken = 0;
  let hasLoaded = false;

  const stopImportPolling = () => {
    window.clearTimeout(importPollTimer);
    importPollToken += 1;
  };
  // MPA: timers die with the page, but stop explicitly on hide.
  window.addEventListener('pagehide', stopImportPolling);
  window.addEventListener('pagehide', stopRefreshTagsWatch);

  function showError(message) {
    status.hidden = false;
    status.classList.add('is-error');
    status.textContent = message;
    content.hidden = true;
  }

  // Builds the hero outbound-links row: the artist MusicBrainz link first,
  // then the curated external URL relationships (official homepage,
  // Wikipedia, Discogs, streaming/social services, …) for library
  // artists. Collaborators keep the MusicBrainz link only. Previously
  // appended links are dropped first so re-renders never duplicate.
  function renderArtistLinks(entry, curated) {
    artistMb.href = mbUrl.artist(entry.id);
    artistMb.setAttribute(
      'aria-label',
      `Open ${entry.name} on MusicBrainz`,
    );
    let node = artistMb.nextSibling;
    while (node) {
      const next = node.nextSibling;
      node.remove();
      node = next;
    }
    if (curated) {
      for (const { href, label, icon } of curateArtistLinks(entry.urls)) {
        const dot = el('span', '', '·');
        dot.setAttribute('aria-hidden', 'true');
        artistMbRow.append(dot);
        const anchor = externalLink(href, label, 'ext-link', icon);
        anchor.title = href;
        artistMbRow.append(anchor);
      }
    }
    artistMbRow.hidden = false;
  }

  function showNotInLibrary(collab) {
    document.title = `${collab.name} · Coda`;
    crumb.textContent = collab.name;

    heroArt.replaceChildren(
      artistAvatar(collab.id, collab.name, '', { variant: 'initials' }),
    );
    setSharedArtName(
      heroArt.firstElementChild,
      sharedArtName('artist', collab.id),
    );
    artistName.textContent = collab.name;
    renderArtistLinks(collab, false);

    const addButton = el(
      'button',
      'btn btn--primary btn--icon btn--icon-plus',
      'Add to library',
    );
    addButton.type = 'button';
    addButton.addEventListener('click', () => addToLibrary(addButton));
    artistActions.replaceChildren(addButton);

    importStatusNode.hidden = true;
    trackTotal.textContent = '—';
    artistSize.hidden = true;
    artistSizeSep.hidden = true;
    setLinkedBar(0, 0);
    groupStatus.textContent = '';
    appearsSection.hidden = true;
    groupsEmpty.hidden = true;
    groupsEmpty.replaceChildren();
    groupsNode.replaceChildren(
      emptyState(
        'Not in your library yet',
        'Add this artist to import their discography.',
      ),
    );

    status.hidden = true;
    content.hidden = false;
  }

  function setImportStatus(importStatus) {
    if (!importStatus || importStatus.state === 'idle') {
      importStatusNode.hidden = true;
      importStatusNode.textContent = '';
      importStatusNode.dataset.state = 'idle';
      return;
    }

    let message = '';
    switch (importStatus.state) {
      case 'queued':
        message = 'Discography import queued…';
        break;
      case 'running':
        message = 'Importing discography…';
        break;
      case 'done':
        message = 'Discography updated';
        if (importStatus.finished_at) {
          message += ` · ${formatDateTime(importStatus.finished_at)}`;
        }
        break;
      case 'failed':
        message = importStatus.error
          ? `Import failed: ${importStatus.error}`
          : 'Import failed';
        break;
    }

    importStatusNode.hidden = false;
    importStatusNode.textContent = message;
    importStatusNode.dataset.state = importStatus.state;
  }

  async function pollImportStatus(token, announce) {
    if (!artist) return;

    try {
      const importStatus = await api.getArtistImportStatus(artist.id);
      if (token !== importPollToken || !artist) return;

      setImportStatus(importStatus);

      const state = importStatus?.state ?? 'idle';
      const wasPending =
        lastImportState === 'queued' || lastImportState === 'running';
      lastImportState = state;

      if (state === 'queued' || state === 'running') {
        importPollTimer = window.setTimeout(
          () => void pollImportStatus(token, announce),
          2000,
        );
        return;
      }

      if (wasPending && state === 'done') {
        if (announce) toast('Discography updated.', 'ok');
        await reloadGroups();
      }
    } catch {
      if (token !== importPollToken || !artist) return;
      setImportStatus({
        artist_id: artist.id,
        state: 'failed',
        error: 'Could not check import status.',
      });
    }
  }

  function startImportPolling(announce) {
    if (!artist) return;
    importPollToken += 1;
    window.clearTimeout(importPollTimer);
    void pollImportStatus(importPollToken, announce);
  }

  async function refreshDiscography(button) {
    if (!artist) return;
    setBusy(button, true, 'Queueing…');
    try {
      const importStatus = await api.refreshArtist(artist.id);
      if (!importStatus) {
        toast('Artist not found.', 'error');
        return;
      }
      setImportStatus(importStatus);
      lastImportState = importStatus.state;
      toast('Discography refresh queued.', 'ok');
      startImportPolling(true);
    } catch (error) {
      const message =
        error instanceof Error ? error.message : String(error);
      toast(`Could not queue refresh: ${message}`, 'error');
    } finally {
      setBusy(button, false);
    }
  }

  function stopRefreshTagsWatch() {
    window.clearInterval(refreshTagsTimer);
    refreshTagsTimer = null;
    tagsRefreshInFlight = false;
  }

  function refreshTagsSummary(status) {
    if (status.state === 'failed') {
      return `Tag refresh failed: ${status.error || 'unknown error'}`;
    }
    const files = status.files ?? 0;
    if (files === 0) return 'No linked files to refresh.';
    const releases = status.releases ?? 0;
    const across =
      releases > 0
        ? ` across ${releases} ${releases === 1 ? 'release' : 'releases'}`
        : '';
    const details = [];
    if (status.moved) details.push(`${status.moved} moved`);
    if (status.skipped_conflict) {
      details.push(`${status.skipped_conflict} skipped`);
    }
    if (status.failed_count) {
      details.push(`${status.failed_count} failed`);
    }
    const suffix = details.length ? `: ${details.join(', ')}` : '';
    return `Refreshed ${plural(files, 'linked file')}${across}${suffix}.`;
  }

  function refreshTagsRunningLabel(status) {
    if (status?.state === 'queued') return 'Refresh queued…';
    if (
      status?.state === 'running' &&
      Number.isInteger(status?.total) &&
      status.total > 0
    ) {
      return `Refreshing… ${status.files ?? 0}/${status.total}`;
    }
    return 'Refreshing…';
  }

  // watchRefreshTags polls the artist refresh lifecycle until it reaches a
  // terminal state, mirroring the unlinked-rescan watcher. The button stays
  // busy while queued/running; on completion the groups reload so moved
  // files show their new paths.
  function watchRefreshTags(button) {
    if (!button) return;
    stopRefreshTagsWatch();
    tagsRefreshInFlight = true;
    let polls = 0;
    let failures = 0;
    let inFlight = false;

    const tick = async () => {
      if (inFlight) return;
      inFlight = true;
      polls += 1;
      try {
        const status = await api.refreshArtistTagsStatus(artist.id);
        failures = 0;
        if (!status) {
          // Artist gone mid-refresh: stop quietly, the next load 404s.
          stopRefreshTagsWatch();
          setBusy(button, false);
          return;
        }
        if (status.state === 'queued' || status.state === 'running') {
          setBusy(button, true, refreshTagsRunningLabel(status));
        } else if (status.state === 'done' || status.state === 'failed') {
          stopRefreshTagsWatch();
          setBusy(button, false);
          toast(
            refreshTagsSummary(status),
            status.state === 'failed' ? 'error' : 'ok',
          );
          void reloadGroups();
          return;
        } else {
          // Idle (e.g. the server restarted mid-run and the memory-only
          // status is gone): release the button instead of spinning until
          // the poll cap.
          stopRefreshTagsWatch();
          setBusy(button, false);
          return;
        }
      } catch {
        failures += 1;
        if (failures >= 3) {
          stopRefreshTagsWatch();
          setBusy(button, false);
          toast('Refresh status unavailable. Check the logs.', 'error');
          return;
        }
      } finally {
        inFlight = false;
      }
      if (polls >= 400) {
        stopRefreshTagsWatch();
        setBusy(button, false);
      }
    };

    refreshTagsTimer = window.setInterval(tick, 1500);
    void tick();
  }

  async function refreshArtistTags(button) {
    if (!artist || tagsRefreshInFlight) return;
    tagsRefreshInFlight = true;
    setBusy(button, true, 'Queueing…');
    try {
      const response = await api.refreshArtistTags(artist.id);
      if (response.status === 404) {
        toast('Artist not found.', 'error');
        tagsRefreshInFlight = false;
        setBusy(button, false);
        return;
      }
      if (!response.ok) {
        let message = response.statusText;
        try {
          const body = await response.json();
          if (typeof body?.error === 'string' && body.error) {
            message = body.error;
          }
        } catch {
          /* keep status text */
        }
        toast(`Could not refresh tags: ${message}`, 'error');
        tagsRefreshInFlight = false;
        setBusy(button, false);
        return;
      }
      let files = 0;
      try {
        const body = await response.json();
        if (typeof body?.files === 'number') files = body.files;
      } catch {
        /* queued without a count */
      }
      if (files === 0) {
        toast('No linked files to refresh.', 'info');
        tagsRefreshInFlight = false;
        setBusy(button, false);
        return;
      }
      watchRefreshTags(button);
    } catch (error) {
      const message =
        error instanceof Error ? error.message : String(error);
      toast(`Could not refresh tags: ${message}`, 'error');
      tagsRefreshInFlight = false;
      setBusy(button, false);
    }
  }

  async function refreshArtistCover() {
    if (!artist || coverInFlight) return;
    coverInFlight = true;
    heroTools.setBusy(true);
    try {
      const row = await api.refreshArtistCover(artist.id);
      // Rebuild the hero either way: the page may be showing the avatar
      // fallback (when there was no cached photo before) or stale art
      // (when the refresh found nothing and dropped the cache).
      renderHeroPhoto();
      if (!row) {
        toast('No photo found for this artist.', 'info');
        return;
      }
      toast(
        `Artist photo refreshed (${coverSourceText(row.source)}).`,
        'ok',
      );
    } catch (error) {
      const message =
        error instanceof Error ? error.message : String(error);
      toast(`Could not refresh photo: ${message}`, 'error');
    } finally {
      coverInFlight = false;
      heroTools.setBusy(false);
    }
  }

  // Renders the hero art with the overlay tools and source badge. Remove
  // and the badge only show once the <img> proves itself; fallback tiles
  // keep them hidden.
  function renderHeroPhoto() {
    const art = coverArt('artist', artist.id, '', {
      eager: true,
      fallback: () =>
        artistAvatar(artist.id, artist.name, '', {
          variant: 'initials',
        }),
    });
    setSharedArtName(art, sharedArtName('artist', artist.id));
    heroArt.replaceChildren(art, heroTools.tools, heroTools.source);
    syncPhotoSource(art);
  }

  function syncPhotoSource(art) {
    const token = ++coverMetaToken;
    heroTools.setHasArt(false);
    if (art.tagName !== 'IMG') return;
    const onLoad = () => {
      heroTools.setHasArt(true);
      void loadPhotoSource(token);
    };
    if (art.complete && art.naturalWidth > 0) {
      onLoad();
      return;
    }
    art.addEventListener('load', onLoad);
    art.addEventListener('error', () => heroTools.setHasArt(false));
  }

  async function loadPhotoSource(token) {
    if (!artist || token !== coverMetaToken) return;
    try {
      const row = await api.getArtistCoverMeta(artist.id);
      if (token !== coverMetaToken || !artist) return;
      heroTools.setSource(row ? coverSourceBadge(row.source) : '');
    } catch {
      if (token === coverMetaToken) heroTools.setSource('');
    }
  }

  async function uploadArtistPhoto(file) {
    if (!artist || coverInFlight) return;
    coverInFlight = true;
    heroTools.setBusy(true);
    try {
      const row = await api.uploadArtistCover(artist.id, file);
      if (!row) {
        toast('Upload finished with no photo.', 'info');
        return;
      }
      renderHeroPhoto();
      toast('Artist photo uploaded.', 'ok');
    } catch (error) {
      const message =
        error instanceof Error ? error.message : String(error);
      toast(`Could not upload photo: ${message}`, 'error');
    } finally {
      coverInFlight = false;
      heroTools.setBusy(false);
    }
  }

  async function uploadArtistPhotoFromURL(url) {
    if (!artist || coverInFlight) return;
    coverInFlight = true;
    heroTools.setBusy(true);
    try {
      const row = await api.uploadArtistCoverFromURL(artist.id, url);
      if (!row) {
        toast('Upload finished with no photo.', 'info');
        return;
      }
      renderHeroPhoto();
      toast('Artist photo uploaded.', 'ok');
    } catch (error) {
      toast(`Could not use that photo URL: ${urlUploadError(error)}`, 'error');
    } finally {
      coverInFlight = false;
      heroTools.setBusy(false);
    }
  }

  // The URL endpoints answer 400 for any unusable link (not a direct
  // image, wrong type, too big), so translate that into what to paste
  // instead of the generic API message.
  function urlUploadError(error) {
    if (error instanceof ApiError && error.status === 400) {
      return 'the link must point directly at a JPEG, PNG, or WebP image under 15MB';
    }
    return error instanceof Error ? error.message : String(error);
  }

  async function removeArtistPhoto() {
    if (!artist || coverInFlight) return;
    if (
      !(await confirmAction({
        title: 'Remove artist photo?',
        message: `Remove the artist photo for ${artist.name}? The cached file is deleted. Upload a new photo or refresh to fetch one again.`,
        confirmLabel: 'Remove photo',
        danger: true,
      }))
    ) {
      return;
    }
    coverInFlight = true;
    heroTools.setBusy(true);
    try {
      const response = await api.deleteArtistCover(artist.id);
      if (response.status === 404) {
        toast('Artist not found.', 'error');
        return;
      }
      if (!response.ok) {
        let message = response.statusText;
        try {
          const body = await response.json();
          if (typeof body?.error === 'string' && body.error) {
            message = body.error;
          }
        } catch {
          /* keep status text */
        }
        toast(`Could not remove photo: ${message}`, 'error');
        return;
      }
      renderHeroPhoto();
      toast('Artist photo removed.', 'ok');
    } catch (error) {
      const message =
        error instanceof Error ? error.message : String(error);
      toast(`Could not remove photo: ${message}`, 'error');
    } finally {
      coverInFlight = false;
      heroTools.setBusy(false);
    }
  }

  async function addToLibrary(button) {
    setBusy(button, true, 'Adding…');
    try {
      const response = await api.addArtist(artistID);
      if (response.status === 200 || response.status === 201) {
        toast('Artist added. Importing discography…', 'ok');
        await load(true);
        return;
      }
      if (response.status === 403) {
        toast(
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
      toast(`Could not add artist: ${message}`, 'error');
    } catch (error) {
      const message =
        error instanceof Error ? error.message : String(error);
      toast(`Could not add artist: ${message}`, 'error');
    } finally {
      setBusy(button, false);
    }
  }

  async function deleteArtist(button) {
    if (!artist) return;
    const name = artist.name;
    const choice = await openDeleteDialog({
      title: `Remove ${name}?`,
      copy: 'Groups with no other library artist are deleted and their linked files become unlinked. Groups shared with another library artist are kept so they still show in that artist\u2019s \u201cappears in\u201d. Audio files are kept.',
      permanentHint:
        'Permanently delete: never import this artist again until allowed from Permanently deleted.',
    });
    if (!choice.confirmed) return;
    setBusy(button, true, 'Removing…');
    try {
      const response = await api.deleteArtist(artist.id, choice.permanent);
      if (response.status === 404) {
        toast('Artist not found.', 'error');
        return;
      }
      if (!response.ok) {
        let message = response.statusText;
        try {
          const body = await response.json();
          if (typeof body?.error === 'string' && body.error) {
            message = body.error;
          }
        } catch {
          /* keep status text */
        }
        toast(`Could not remove artist: ${message}`, 'error');
        return;
      }
      stopImportPolling();
      let message = choice.permanent
        ? `${name} permanently removed. It will not be imported again.`
        : `${name} removed.`;
      try {
        const body = await response.json();
        const pruned = typeof body?.pruned === 'number' ? body.pruned : 0;
        if (pruned > 0) {
          message += ` ${pruned === 1 ? '1 collaborator' : `${pruned} collaborators`} cleaned up.`;
        }
      } catch {
        /* count is optional */
      }
      toast(message, 'ok');
      window.location.assign('/');
    } catch (error) {
      const message =
        error instanceof Error ? error.message : String(error);
      toast(`Could not remove artist: ${message}`, 'error');
    } finally {
      setBusy(button, false);
    }
  }

  function setLinkedBar(linkedCount, total) {
    const percent =
      total > 0 ? Math.round((linkedCount / total) * 100) : 0;
    linkedFill.style.width = `${percent}%`;
    linkedBar.dataset.state =
      percent >= 100 ? 'complete' : percent > 0 ? 'partial' : 'empty';
    linkedBar.setAttribute('aria-valuenow', String(percent));
    linkedBar.title =
      total > 0 ? `${linkedCount} of ${plural(total, 'track')} linked` : '';
  }

  function setTrackStats(current) {
    if (!current.stats) {
      trackTotal.textContent = '—';
      artistSize.hidden = true;
      artistSizeSep.hidden = true;
      setLinkedBar(0, 0);
      return;
    }
    const total = current.stats.track_count;
    const linkedCount = current.stats.linked_track_count;
    trackTotal.textContent = `${linkedCount} / ${total}`;
    setLinkedBar(linkedCount, total);
    // Mirrors the release-group hero: the total only appears once files
    // are linked (size_bytes counts active-root files in primary,
    // non-skipped groups — the same scope as the track counts above).
    if (current.stats.size_bytes > 0) {
      artistSizeValue.textContent = formatBytes(current.stats.size_bytes);
      artistSize.hidden = false;
      artistSizeSep.hidden = false;
    } else {
      artistSize.hidden = true;
      artistSizeSep.hidden = true;
    }
  }

  async function hydrateCards(entries, updateTotals = true) {
    await mapLimit(entries, 4, ({ group, line }) =>
      hydrateReleaseLine(line, group, releaseCache),
    );
    if (!updateTotals) return;

    let complete = 0;
    let partial = 0;
    let missing = 0;
    let skipped = 0;
    for (const { group, line } of entries) {
      if (!isGroupActive(group)) skipped += 1;
      else if (line.classList.contains('is-complete')) complete += 1;
      else if (line.classList.contains('is-partial')) partial += 1;
      else if (line.classList.contains('is-missing')) missing += 1;
    }
    legendComplete.textContent = String(complete);
    legendPartial.textContent = String(partial);
    legendMissing.textContent = String(missing);
    if (legendSkipped) legendSkipped.textContent = String(skipped);
  }

  const GROUP_TYPE_LABELS = {
    album: 'Albums',
    ep: 'EPs',
    single: 'Singles',
    other: 'Other',
  };

  async function toggleGroup(group, button) {
    const nextActive = !isGroupActive(group);
    button.disabled = true;
    try {
      const response = await api.setReleaseGroupActive(group.id, nextActive);
      if (!response.ok) {
        let message = response.statusText;
        try {
          const body = await response.json();
          if (typeof body?.error === 'string' && body.error) message = body.error;
        } catch {
          /* keep status text */
        }
        toast(`Could not update release group: ${message}`, 'error');
        return;
      }
      group.active = nextActive ? 1 : 0;
      toast(
        nextActive
          ? `"${group.title}" restored to linked totals.`
          : `"${group.title}" skipped (excluded from linked totals).`,
        'ok',
      );
      await reloadGroups();
    } catch (error) {
      const message = error instanceof Error ? error.message : String(error);
      toast(`Could not update release group: ${message}`, 'error');
    } finally {
      button.disabled = false;
    }
  }

  function renderInto(node, visibleList, showCredit) {
    clear(node);
    const buckets = {
      album: [],
      ep: [],
      single: [],
      other: [],
    };
    for (const group of visibleList) {
      buckets[normalizeGroupType(group.type)].push(group);
    }

    const fragment = document.createDocumentFragment();
    const entries = [];

    for (const type of GROUP_TYPE_ORDER) {
      const typeGroups = buckets[type];
      if (typeGroups.length === 0) continue;
      sortTypeGroups(typeGroups);

      const section = el('section', 'rg-section');
      const heading = el(
        'h3',
        'rg-section__title',
        GROUP_TYPE_LABELS[type],
      );
      heading.append(
        el('span', 'rg-section__count', String(typeGroups.length)),
      );

      const head = el('div', 'rg-section__head');
      head.append(heading);

      const grid = el('div', 'rg-grid');
      for (const group of typeGroups) {
        const { card, releaseLine } = releaseGroupCard(group, {
          showCredit,
          showType: false,
        });
        // The toggle lives beside the card link, not inside it: a
        // <button> in an <a> is invalid HTML and swallows navigation.
        const wrap = el(
          'div',
          isGroupActive(group) ? 'rg-card-wrap' : 'rg-card-wrap is-inactive',
        );
        wrap.append(
          card,
          releaseGroupToggleButton(group, toggleGroup),
        );
        grid.append(wrap);
        entries.push({ group, line: releaseLine });
      }

      section.append(head, grid);
      fragment.append(section);
    }
    node.append(fragment);
    return entries;
  }

  function renderGroups() {
    const query = normalize(filter.value);
    const visible = groups.filter((group) => matchesQuery(group, query));
    const visibleAppears = appearsGroups.filter((group) =>
      matchesQuery(group, query),
    );

    const entries = renderInto(groupsNode, visible, false);
    const appearsEntries = renderInto(
      appearsGroupsNode,
      visibleAppears,
      true,
    );

    if (visible.length === 0) {
      groupsEmpty.hidden = false;
      const state = groups.length
        ? emptyState(
            'No matching release groups',
            'Try a different filter.',
          )
        : emptyState(
            'No release groups yet',
            'The discography import may still be running. Refresh in a moment.',
          );
      if (!groups.length) {
        const button = el(
          'button',
          'btn btn--primary btn--icon btn--icon-refresh',
          'Refresh discography',
        );
        button.type = 'button';
        button.addEventListener('click', () => refreshDiscography(button));
        state.append(button);
      }
      groupsEmpty.replaceChildren(state);
    } else {
      groupsEmpty.hidden = true;
      groupsEmpty.replaceChildren();
    }

    groupStatus.textContent = query
      ? `${visible.length} of ${plural(groups.length, 'release group')}`
      : plural(groups.length, 'release group');

    if (appearsGroups.length === 0) {
      appearsSection.hidden = true;
      appearsEmpty.hidden = true;
      appearsEmpty.replaceChildren();
      appearsStatus.textContent = '';
    } else {
      appearsSection.hidden = false;
      if (visibleAppears.length === 0) {
        appearsEmpty.hidden = false;
        appearsEmpty.replaceChildren(
          emptyState(
            'No matching guest appearances',
            'Try a different filter.',
          ),
        );
      } else {
        appearsEmpty.hidden = true;
        appearsEmpty.replaceChildren();
      }
      appearsStatus.textContent = query
        ? `${visibleAppears.length} of ${plural(appearsGroups.length, 'release group')}`
        : plural(appearsGroups.length, 'release group');
    }

    void hydrateCards(entries);
    void hydrateCards(appearsEntries, false);
  }

  async function reloadGroups() {
    if (!artist) return;

    groupStatus.textContent = 'Refreshing…';
    appearsStatus.textContent = '';
    try {
      const [groupResult, appearsResult, artistResult] = await Promise.all([
        api.listAllReleaseGroups({
          artist: artist.id,
          includeRelease: true,
          primary: true,
        }),
        api.listAllReleaseGroups({
          artist: artist.id,
          includeRelease: true,
          primary: false,
        }),
        api.getArtist(artist.id, true),
      ]);
      groups = groupResult.items;
      appearsGroups = appearsResult.items;
      if (artistResult) {
        artist = artistResult;
        setTrackStats(artist);
        renderArtistLinks(artist, true);
      }
      releaseCache.clear();
      renderGroups();
    } catch (error) {
      const message =
        error instanceof Error ? error.message : String(error);
      toast(`Could not reload discography: ${message}`, 'error');
      renderGroups();
    }
  }

  // Post-action reloads (addToLibrary) pass background=true so the page
  // stays on screen while fresh data loads instead of blanking to the
  // Loading notice; only the first load (hasLoaded=false) shows it.
  // Most actions already reload via reloadGroups(), which never hid
  // the content. The token drops responses from superseded loads.
  async function load(background = false) {
    if (!artistID) {
      showError('Missing artist id. Open an artist from the library.');
      return;
    }

    const token = ++loadToken;
    if (!background && !hasLoaded) {
      status.hidden = false;
      status.classList.remove('is-error');
      status.textContent = 'Loading artist…';
      content.hidden = true;
    }

    try {
      const [initialArtist, groupResult, appearsResult] = await Promise.all(
        [
          api.getArtist(artistID, true),
          api.listAllReleaseGroups({
            artist: artistID,
            includeRelease: true,
            primary: true,
          }),
          api.listAllReleaseGroups({
            artist: artistID,
            includeRelease: true,
            primary: false,
          }),
        ],
      );
      if (token !== loadToken) return;

      let artistResult = initialArtist;
      if (!artistResult) {
        // Hidden by the library-only default: probe the full view to see
        // if this is a collaboration-only artist we can add.
        let collab = null;
        try {
          collab = await api.getArtist(artistID, false, true);
        } catch {
          collab = null;
        }
        if (token !== loadToken) return;
        if (!collab) {
          showError('Artist not found.');
          return;
        }
        if (collab.in_library !== 1) {
          groups = [];
          appearsGroups = [];
          releaseCache.clear();
          showNotInLibrary(collab);
          hasLoaded = true;
          return;
        }
        // Joined the library between the two reads.
        artistResult = collab;
      }

      artist = artistResult;
      groups = groupResult.items;
      appearsGroups = appearsResult.items;
      releaseCache.clear();

      document.title = `${artist.name} · Coda`;
      crumb.textContent = artist.name;

      heroTools = coverTools({
        refreshLabel: 'Refresh photo',
        refreshTitle:
          'Fetch the artist photo again (Deezer, then Wikimedia Commons)',
        uploadLabel: 'Upload photo',
        uploadTitle:
          'Upload a JPEG, PNG, or WebP photo — file or image URL (max 15MB)',
        uploadDialogTitle: 'Upload artist photo',
        removeLabel: 'Remove photo',
        removeTitle: 'Remove the cached photo',
        onRefresh: () => void refreshArtistCover(),
        onUpload: (file) => void uploadArtistPhoto(file),
        onUploadUrl: (url) => void uploadArtistPhotoFromURL(url),
        onRemove: () => void removeArtistPhoto(),
      });
      renderHeroPhoto();
      artistName.textContent = artist.name;

      renderArtistLinks(artist, true);
      const refreshButton = el(
        'button',
        'btn btn--secondary btn--icon btn--icon-refresh',
        'Refresh discography',
      );
      refreshButton.type = 'button';
      refreshButton.addEventListener('click', () =>
        refreshDiscography(refreshButton),
      );
      const refreshTagsButton = el(
        'button',
        'btn btn--secondary btn--icon btn--icon-refresh',
        'Refresh tags',
      );
      refreshTagsButton.type = 'button';
      refreshTagsButton.title =
        'Rewrite tags, embed the cached cover, and move every linked file in this artist’s primary release groups to its library path';
      refreshTagsButton.setAttribute(
        'aria-label',
        'Refresh tags for every linked file in this artist’s primary release groups',
      );
      refreshTagsButton.addEventListener('click', () =>
        refreshArtistTags(refreshTagsButton),
      );
      heroRefreshTagsButton = refreshTagsButton;
      const deleteButton = el(
        'button',
        'btn btn--danger btn--icon btn--icon-trash',
        'Remove artist',
      );
      deleteButton.type = 'button';
      deleteButton.addEventListener('click', () =>
        deleteArtist(deleteButton),
      );
      artistActions.replaceChildren(
        refreshButton,
        refreshTagsButton,
        deleteButton,
      );

      setTrackStats(artist);

      hasLoaded = true;
      status.hidden = true;
      content.hidden = false;
      renderGroups();
      startImportPolling(false);
      // If a refresh is already queued/running (another tab), reflect it
      // instead of looking idle.
      void api
        .refreshArtistTagsStatus(artist.id)
        .then((refreshStatus) => {
          if (
            (refreshStatus?.state === 'queued' ||
              refreshStatus?.state === 'running') &&
            heroRefreshTagsButton
          ) {
            watchRefreshTags(heroRefreshTagsButton);
          }
        })
        .catch(() => {
          /* status is optional */
        });
    } catch (error) {
      if (token !== loadToken) return;
      const message =
        error instanceof Error ? error.message : String(error);
      if (hasLoaded) {
        // A failed background reload keeps the last good page on screen.
        toast(`Could not reload artist: ${message}`, 'error');
        return;
      }
      showError(`Could not load artist: ${message}`);
    }
  }

  filter.addEventListener('input', renderGroups);
  load();
}

initArtistPage();
