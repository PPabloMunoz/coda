// Release-group detail page: saved release panel + tracklist + switch dialog.
// Ported from `src/pages/release-group.astro` — Astro guards dropped, runtime identical.

import {
  api,
  ApiError,
  extractMbid,
  fmtDuration,
  MBID_RE,
  mbUrl,
} from './api.js';
import {
  baseName,
  coverSourceBadge,
  coverSourceText,
  dirName,
  extension,
  externalLinkMeta,
  formatBytes,
  plural,
  typeLabel,
} from './format.js';
import {
  byId,
  clear,
  confirmAction,
  coverTools,
  creditFragment,
  el,
  emptyState,
  externalLink,
  link,
  mbLogoLink,
  normalize,
  openDeleteDialog,
  openFileDialog,
  picker,
  setBusy,
  setFormStatus,
  coverArt,
  discArt,
  toast,
} from './ui.js';

function formatKey(file) {
  return (file.format_hint || extension(file.path)).toUpperCase();
}

function renderFileCell(track, onLink, onFileOpen) {
  const cell = el('td');
  const files = track.files || [];
  if (files.length === 0) {
    const button = el(
      'button',
      'btn btn--sm btn--secondary btn--icon btn--icon-link',
      'Link file',
    );
    button.type = 'button';
    button.setAttribute('aria-label', `Link a file to ${track.title}`);
    button.addEventListener('click', () => onLink(track));
    cell.append(button);
    return cell;
  }

  const first = files[0];
  const anchor = el('button', 'track-file');
  anchor.type = 'button';
  anchor.setAttribute('aria-label', `View details for ${baseName(first.path)}`);
  anchor.addEventListener('click', () => onFileOpen?.(first));
  const fileName = el('span', 'track-file__name', baseName(first.path));
  const fileArrow = el('span', 'track-file__arrow', '↗');
  fileArrow.setAttribute('aria-hidden', 'true');
  anchor.append(fileName, fileArrow);
  anchor.title = files.map((file) => file.path).join('\n');
  cell.append(anchor);
  if (files.length > 1) {
    cell.append(el('span', 'tag', `+${files.length - 1} more`));
  }
  return cell;
}

function renderTrack(track, onLink, options = {}, onFileOpen) {
  const row = el('tr');

  const disc = el('td', 'num', String(track.disc));
  const number = el('td', 'num', track.number || String(track.position));

  const titleCell = el('td');
  titleCell.append(el('span', 'track-title', track.title));

  const creditCell = el('td', 'credit-line');
  creditCell.append(creditFragment(track.credit));

  const length = el('td', 'num', fmtDuration(track.dur_ms));

  const mbCell = el('td');
  mbCell.append(
    mbLogoLink(
      mbUrl.track(track.id),
      'track-link',
      `Open ${track.title} on MusicBrainz`,
    ),
  );

  row.append(
    ...(options.hideDisc ? [] : [disc]),
    number,
    titleCell,
    creditCell,
    length,
    mbCell,
    renderFileCell(track, onLink, onFileOpen),
  );
  return row;
}

function renderTrackTable(tracks, showDisc, onLink, onFileOpen) {
  const tableWrap = el('div', 'table-wrap');
  const table = el('table', 'data-table');
  const thead = el('thead');
  const headRow = el('tr');
  const labels = showDisc
    ? ['Disc', '#', 'Title', 'Artist', 'Length', 'MusicBrainz', 'Local file']
    : ['#', 'Title', 'Artist', 'Length', 'MusicBrainz', 'Local file'];
  for (const label of labels) {
    headRow.append(el('th', '', label));
  }
  thead.append(headRow);
  table.append(thead);
  const tbody = el('tbody');
  if (tracks.length === 0) {
    const row = el('tr');
    const cell = el('td', 'muted', 'No tracks stored for this release.');
    cell.colSpan = labels.length;
    row.append(cell);
    tbody.append(row);
  } else {
    const fragment = document.createDocumentFragment();
    for (const track of tracks) {
      fragment.append(
        showDisc
          ? renderTrack(track, onLink, {}, onFileOpen)
          : renderTrack(track, onLink, { hideDisc: true }, onFileOpen),
      );
    }
    tbody.append(fragment);
  }
  table.append(tbody);
  tableWrap.append(table);
  return tableWrap;
}

function initReleaseGroupPage() {
  const status = byId('status');
  const content = byId('content');
  const crumb = byId('crumb');
  const crumbArtist = byId('crumb-artist');
  const heroArt = byId('hero-art');
  const title = byId('title');
  const credit = byId('credit');
  const extLinks = byId('ext-links');
  const actions = byId('actions');
  const typeNode = byId('type');
  const releaseDate = byId('release-date');
  const noRelease = byId('no-release');
  const tracksSection = byId('tracks-section');
  const tracksMeta = byId('tracks-meta');
  const tracksWrap = byId('tracks-wrap');
  const trackTotal = byId('track-total');
  const releaseSize = byId('release-size');
  const releaseSizeValue = byId('release-size-value');


  const groupID = new URLSearchParams(location.search).get('id') ?? '';
  // Same-hue tile shown instantly; replaced with the named release on load.
  if (groupID) {
    byId('hero-art').replaceChildren(discArt(groupID));
  }

  const dialog = byId('switch-dialog');
  const form = byId('switch-form');
  const mbidInput = byId('switch-mbid');
  const switchList = byId('switch-list');
  const switchCurrent = byId('switch-current');
  const switchStatus = byId('switch-status');
  const switchSubmit = byId('switch-submit');
  const switchUseMbid = byId('switch-use-mbid');

  const linkDialog = byId('link-dialog');
  const linkTrackArt = byId('link-track-art');
  const linkTrackTitle = byId('link-track-title');
  const linkTrackArtists = byId('link-track-artists');
  const linkTrackMeta = byId('link-track-meta');
  const linkSearch = byId('link-search');
  const linkList = byId('link-list');
  const linkStatus = byId('link-status');
  const linkSubmit = byId('link-submit');

  let currentGroup = null;
  let currentRelease = null;
  let heroSwitchButton = null;
  let heroRefreshGroupButton = null;
  let heroRefreshTagsButton = null;
  let heroTools = null;
  let coverMetaToken = 0;
  let switchInFlight = false;
  let switchSelectedID = null;
  let switchToken = 0;
  let coverInFlight = false;
  let tagsRefreshInFlight = false;
  let refreshTagsTimer = null;
  let linkTrack = null;
  let linkFiles = [];
  let linkSelectedID = null;
  let linkToken = 0;
  let linkInFlight = false;
  let loadToken = 0;
  let hasLoaded = false;

  function closeLinkDialog() {
    linkDialog.close();
  }

  function openLinkDialog(track) {
    linkTrack = track;
    linkSelectedID = null;
    linkSubmit.disabled = true;
    linkSubmit.textContent = 'Link file';
    linkTrackArt.replaceChildren(
      currentGroup?.id
        ? coverArt('group', currentGroup.id, `${currentGroup.title} cover`)
        : discArt(currentGroup?.title || track.title),
    );
    linkTrackTitle.textContent = track.title;
    linkTrackArtists.replaceChildren(creditFragment(track.credit));
    linkTrackMeta.textContent = `Disc ${track.disc}, track ${track.number || track.position}`;
    linkSearch.value = '';
    setFormStatus(linkStatus, '');
    clear(linkList);
    if (!linkDialog.open) linkDialog.showModal();
    if (window.matchMedia('(pointer: fine)').matches) {
      requestAnimationFrame(() => linkSearch.focus());
    }
    void loadLinkFiles();
  }

  function visibleLinkFiles() {
    const query = normalize(linkSearch.value);
    return linkFiles.filter(
      (file) =>
        !query ||
        normalize(`${file.path} ${formatKey(file)}`).includes(query),
    );
  }

  function renderLinkList() {
    clear(linkList);
    const visible = visibleLinkFiles();
    // A single visible result is the obvious pick: autoselect it so
    // the user can link with Enter instead of a click (see the search
    // keydown handler below). With many results the previous manual
    // selection is kept as-is.
    if (visible.length === 1) {
      linkSelectedID = visible[0].id;
    }
    linkSubmit.disabled = !linkSelectedID;
    if (visible.length === 0) {
      linkList.append(
        el(
          'div',
          'picker__empty',
          linkFiles.length === 0
            ? 'No unlinked files. New files appear here after a scan.'
            : 'No matching files.',
        ),
      );
      return;
    }
    const fragment = document.createDocumentFragment();
    for (const file of visible) {
      const button = el('button', 'pick');
      button.type = 'button';
      button.setAttribute(
        'aria-pressed',
        linkSelectedID === file.id ? 'true' : 'false',
      );
      const art = el('span', 'pick__art');
      art.append(el('span', 'pick__num', formatKey(file)));
      const main = el('span', 'pick__main');
      main.append(el('span', 'pick__title', baseName(file.path)));
      main.append(
        el(
          'span',
          'pick__meta',
          `${dirName(file.path) || '—'}, ${formatBytes(file.size_bytes)}`,
        ),
      );
      button.append(art, main, el('span', 'pick__mark', '✓'));
      button.addEventListener('click', () => {
        linkSelectedID = file.id;
        for (const node of linkList.querySelectorAll('.pick')) {
          node.setAttribute(
            'aria-pressed',
            node === button ? 'true' : 'false',
          );
        }
        linkSubmit.disabled = false;
        setFormStatus(linkStatus, '');
      });
      fragment.append(button);
    }
    linkList.append(fragment);
  }

  async function loadLinkFiles() {
    const token = ++linkToken;
    linkSubmit.disabled = true;
    setFormStatus(linkStatus, 'Loading unlinked files…');
    clear(linkList);
    linkList.append(el('div', 'picker__empty', 'Loading unlinked files…'));
    try {
      const result = await api.listAllUnlinkedFiles();
      if (token !== linkToken || !linkTrack) return;
      linkFiles = result.items;
      linkSelectedID = null;
      renderLinkList();
      if (linkFiles.length === 0) {
        setFormStatus(linkStatus, '');
      } else {
        setFormStatus(
          linkStatus,
          `${linkFiles.length} unlinked file${linkFiles.length === 1 ? '' : 's'}`,
        );
      }
    } catch (error) {
      if (token !== linkToken) return;
      clear(linkList);
      const message =
        error instanceof Error ? error.message : String(error);
      linkList.append(
        el('div', 'picker__empty', `Could not load files: ${message}`),
      );
      setFormStatus(linkStatus, `Could not load files: ${message}`, 'error');
    }
  }

  async function submitLink() {
    if (!linkTrack || !linkSelectedID || linkInFlight) return;
    const track = linkTrack;
    const fileID = linkSelectedID;
    const file = linkFiles.find((candidate) => candidate.id === fileID);
    linkInFlight = true;
    setBusy(linkSubmit, true, 'Linking…');
    setFormStatus(linkStatus, 'Moving file and writing tags…');
    try {
      const response = await api.link(fileID, track.id);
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
        setFormStatus(linkStatus, message, 'error');
        return;
      }
      toast(
        `${file ? baseName(file.path) : 'File'} linked to “${track.title}”.`,
        'ok',
      );
      closeLinkDialog();
      await load(true);
    } catch (error) {
      const message =
        error instanceof Error ? error.message : String(error);
      setFormStatus(linkStatus, `Could not link file: ${message}`, 'error');
    } finally {
      linkInFlight = false;
      setBusy(linkSubmit, false);
      linkSubmit.disabled = !linkSelectedID;
    }
  }

  function openSwitch(release) {
    if (!currentGroup || !release) return;
    form.reset();
    setFormStatus(switchStatus, '');
    switchSelectedID = null;
    switchSubmit.disabled = true;
    switchSubmit.textContent = 'Switch release';
    switchCurrent.textContent = `Current: ${release.title}, ${release.id}`;
    clear(switchList);
    switchList.append(el('div', 'picker__empty', 'Loading releases…'));
    dialog.showModal();
    void loadSwitchReleases();
  }

  function closeSwitch() {
    // Invalidate any in-flight release list so a late response cannot
    // render into the next open.
    switchToken += 1;
    dialog.close();
  }

  function switchMeta(release, isCurrent) {
    const parts = [];
    if (isCurrent) parts.push('Current release');
    if (release.disambiguation) parts.push(release.disambiguation);
    if (release.date) parts.push(release.date);
    if (release.country) parts.push(release.country);
    if (release.formats?.length) parts.push(release.formats.join(' + '));
    const discs =
      release.medium_count > 1 ? `${release.medium_count} discs` : '';
    const tracks =
      release.track_count > 0 ? plural(release.track_count, 'track') : '';
    const counts = [discs, tracks].filter(Boolean).join(', ');
    if (counts) parts.push(counts);
    parts.push(release.id);
    return parts.join(', ');
  }

  async function loadSwitchReleases() {
    const token = ++switchToken;
    const group = currentGroup;
    const release = currentRelease;
    if (!group || !release) return;
    try {
      const result = await api.listGroupReleases(group.id);
      if (token !== switchToken) return;
      clear(switchList);
      const items = result?.items ?? [];
      if (items.length === 0) {
        switchList.append(
          el(
            'div',
            'picker__empty',
            'No official releases found for this group. Paste an MBID below instead.',
          ),
        );
        return;
      }
      // Preselect the current release so the list opens with the saved
      // edition marked; picking any other row enables Switch.
      switchSelectedID = release.id;
      switchList.append(
        picker(
          items.map((item) => ({
            data: item,
            title: item.title,
            meta: switchMeta(item, item.id === release.id),
            number: item.country || '––',
            href: mbUrl.release(item.id),
            search: `${item.disambiguation ?? ''} ${item.country ?? ''} ${item.date ?? ''} ${item.id}`,
          })),
          {
            placeholder: 'Find a release…',
            emptyText: 'No releases match.',
            isSelected: (item) => switchSelectedID === item.id,
            onSelect: (item) => {
              switchSelectedID = item.id;
              const isCurrent = item.id === currentRelease?.id;
              switchSubmit.disabled = isCurrent;
              setFormStatus(
                switchStatus,
                isCurrent ? 'That is the current release.' : '',
              );
            },
          },
        ),
      );
    } catch (error) {
      if (token !== switchToken) return;
      clear(switchList);
      const message =
        error instanceof Error ? error.message : String(error);
      switchList.append(
        el(
          'div',
          'picker__empty',
          `Could not load releases: ${message}. Paste an MBID below instead.`,
        ),
      );
    }
  }

  async function switchRelease(newReleaseId) {
    if (!currentGroup || switchInFlight) return;
    switchInFlight = true;
    setBusy(switchSubmit, true, 'Switching…');
    setFormStatus(switchStatus, 'Fetching the release from MusicBrainz…');
    try {
      const response = await api.updateReleaseGroup(
        currentGroup.id,
        newReleaseId,
      );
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
        setFormStatus(switchStatus, message, 'error');
        return;
      }
      toast('Saved release switched.', 'ok');
      closeSwitch();
      await load(true);
    } catch (error) {
      const message =
        error instanceof Error ? error.message : String(error);
      setFormStatus(
        switchStatus,
        `Could not switch release: ${message}`,
        'error',
      );
    } finally {
      switchInFlight = false;
      setBusy(switchSubmit, false);
    }
  }

  async function refreshCover() {
    if (!currentRelease) return;
    await runCoverRefresh(() =>
      api.refreshReleaseCover(currentRelease.id),
    );
  }

  async function runCoverRefresh(refresh) {
    if (coverInFlight) return;
    coverInFlight = true;
    heroTools.setBusy(true);
    try {
      const row = await refresh();
      // Rebuild the hero either way: the page may be showing the disc
      // fallback (when there was no cached cover before) or stale art
      // (when the refresh found nothing and dropped the cache).
      renderHeroCover();
      if (!row) {
        toast('No cover art found.', 'info');
        return;
      }
      toast(`Cover refreshed (${coverSourceText(row.source)}).`, 'ok');
    } catch (error) {
      const message =
        error instanceof Error ? error.message : String(error);
      toast(`Could not refresh cover: ${message}`, 'error');
    } finally {
      coverInFlight = false;
      heroTools.setBusy(false);
    }
  }

  // Renders the hero art with the overlay tools and source badge. Remove
  // and the badge only show once the <img> proves itself; the disc
  // fallback keeps them hidden.
  function renderHeroCover() {
    if (!currentGroup || !heroTools) return;
    const art = coverArt('group', currentGroup.id, '', { eager: true });
    heroArt.replaceChildren(art, heroTools.tools, heroTools.source);
    syncCoverSource(art);
    if (heroTools) {
      heroTools.tools.hidden = !currentRelease;
      heroTools.source.hidden = heroTools.source.hidden || !currentRelease;
    }
  }

  function syncCoverSource(art) {
    const token = ++coverMetaToken;
    heroTools.setHasArt(false);
    if (art.tagName !== 'IMG' || !currentRelease) return;
    const releaseID = currentRelease.id;
    const onLoad = () => {
      heroTools.setHasArt(true);
      void loadCoverSource(token, releaseID);
    };
    if (art.complete && art.naturalWidth > 0) {
      onLoad();
      return;
    }
    art.addEventListener('load', onLoad);
    art.addEventListener('error', () => heroTools.setHasArt(false));
  }

  async function loadCoverSource(token, releaseID) {
    if (token !== coverMetaToken) return;
    try {
      const row = await api.getReleaseCoverMeta(releaseID);
      if (token !== coverMetaToken) return;
      heroTools.setSource(row ? coverSourceBadge(row.source) : '');
    } catch {
      if (token === coverMetaToken) heroTools.setSource('');
    }
  }

  async function uploadCover(file) {
    if (!currentRelease || coverInFlight) return;
    coverInFlight = true;
    heroTools.setBusy(true);
    try {
      const row = await api.uploadReleaseCover(currentRelease.id, file);
      if (!row) {
        toast('Upload finished with no cover.', 'info');
        return;
      }
      renderHeroCover();
      toast(
        'Cover uploaded. Linked files are updating in the background.',
        'ok',
      );
    } catch (error) {
      const message =
        error instanceof Error ? error.message : String(error);
      toast(`Could not upload cover: ${message}`, 'error');
    } finally {
      coverInFlight = false;
      heroTools.setBusy(false);
    }
  }

  async function uploadCoverFromURL(url) {
    if (!currentRelease || coverInFlight) return;
    coverInFlight = true;
    heroTools.setBusy(true);
    try {
      const row = await api.uploadReleaseCoverFromURL(currentRelease.id, url);
      if (!row) {
        toast('Upload finished with no cover.', 'info');
        return;
      }
      renderHeroCover();
      toast(
        'Cover updated. Linked files are updating in the background.',
        'ok',
      );
    } catch (error) {
      toast(`Could not use that cover URL: ${urlUploadError(error)}`, 'error');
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

  async function removeCover() {
    if (!currentGroup || !currentRelease || coverInFlight) return;
    if (
      !(await confirmAction({
        title: 'Remove cached cover?',
        message: `Remove the cached cover for "${currentGroup.title}"? The cached file is deleted and linked files lose their embedded cover in the background. Upload a new cover or refresh to fetch one again.`,
        confirmLabel: 'Remove cover',
        danger: true,
      }))
    ) {
      return;
    }
    coverInFlight = true;
    heroTools.setBusy(true);
    try {
      const response = await api.deleteReleaseCover(currentRelease.id);
      if (response.status === 404) {
        toast('Release not found.', 'error');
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
        toast(`Could not remove cover: ${message}`, 'error');
        return;
      }
      renderHeroCover();
      toast(
        'Cover removed. Linked files are updating in the background.',
        'ok',
      );
    } catch (error) {
      const message =
        error instanceof Error ? error.message : String(error);
      toast(`Could not remove cover: ${message}`, 'error');
    } finally {
      coverInFlight = false;
      heroTools.setBusy(false);
    }
  }

  async function toggleGroupActive(button) {
    if (!currentGroup) return;
    const nextActive = currentGroup.active === 0;
    // Icon-only button: plain disabled flag, so setBusy never injects
    // text into it (load() rebuilds the actions row anyway).
    button.disabled = true;
    try {
      const response = await api.setReleaseGroupActive(
        currentGroup.id,
        nextActive,
      );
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
        toast(`Could not update release group: ${message}`, 'error');
        return;
      }
      currentGroup.active = nextActive ? 1 : 0;
      toast(
        nextActive
          ? `"${currentGroup.title}" restored to linked totals.`
          : `"${currentGroup.title}" skipped (excluded from linked totals).`,
        'ok',
      );
      await load(true);
    } catch (error) {
      const message =
        error instanceof Error ? error.message : String(error);
      toast(`Could not update release group: ${message}`, 'error');
    } finally {
      button.disabled = false;
    }
  }

  async function deleteGroup(button) {
    if (!currentGroup) return;
    const groupTitle = currentGroup.title;
    const artistId = currentGroup.credit?.[0]?.artist_id;
    const choice = await openDeleteDialog({
      title: `Remove "${groupTitle}"?`,
      copy: 'Its saved release and tracks are deleted and linked files become unlinked. Audio files are kept.',
      permanentHint:
        'Permanently delete: this release group will not return on refresh until allowed from Permanently deleted.',
    });
    if (!choice.confirmed) return;
    setBusy(button, true, 'Removing…');
    try {
      const response = await api.deleteReleaseGroup(
        currentGroup.id,
        choice.permanent,
      );
      if (response.status === 404) {
        toast('Release group not found.', 'error');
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
        toast(`Could not remove release group: ${message}`, 'error');
        return;
      }
      toast(
        choice.permanent
          ? `"${groupTitle}" permanently removed. It will not return on refresh.`
          : `"${groupTitle}" removed.`,
        'ok',
      );
      window.location.assign(
        artistId
          ? `/artist?id=${encodeURIComponent(artistId)}`
          : '/',
      );
    } catch (error) {
      const message =
        error instanceof Error ? error.message : String(error);
      toast(`Could not remove release group: ${message}`, 'error');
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
    const details = [];
    if (status.moved) details.push(`${status.moved} moved`);
    if (status.skipped_conflict) {
      details.push(`${status.skipped_conflict} skipped`);
    }
    if (status.failed_count) {
      details.push(`${status.failed_count} failed`);
    }
    const suffix = details.length ? `: ${details.join(', ')}` : '';
    return `Refreshed ${plural(files, 'linked file')}${suffix}.`;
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

  // watchRefreshTags polls the group refresh lifecycle until it reaches a
  // terminal state, mirroring the unlinked-rescan watcher. The button stays
  // busy while queued/running; the terminal toast replaces the old
  // fire-and-forget "queued" message and the page reloads so moved files
  // show their new paths.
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
        const status = await api.refreshReleaseGroupTagsStatus(
          currentGroup.id,
        );
        failures = 0;
        if (!status) {
          // Group gone mid-refresh: stop quietly, the next load 404s.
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
          void load(true);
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

  async function refreshGroupTags(button) {
    if (!currentGroup || !currentRelease || tagsRefreshInFlight) return;
    tagsRefreshInFlight = true;
    setBusy(button, true, 'Queueing…');
    try {
      const response = await api.refreshReleaseGroupTags(currentGroup.id);
      if (response.status === 404) {
        toast('Release group not found.', 'error');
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

  // Synchronous per-group counterpart of the artist discography
  // refresh: POST re-fetches the saved release from MusicBrainz and
  // upserts it, then the page reloads with the fresh data.
  async function refreshGroupData(button) {
    if (!currentGroup || !currentRelease) return;
    setBusy(button, true, 'Refreshing…');
    try {
      const response = await api.refreshReleaseGroup(currentGroup.id);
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
        toast(`Could not refresh release group: ${message}`, 'error');
        setBusy(button, false);
        return;
      }
      toast('Release group refreshed.', 'ok');
      await load(true);
    } catch (error) {
      const message =
        error instanceof Error ? error.message : String(error);
      toast(`Could not refresh release group: ${message}`, 'error');
      setBusy(button, false);
    }
  }

  function showError(message) {
    status.hidden = false;
    status.classList.add('is-error');
    status.textContent = message;
    content.hidden = true;
  }

  // Builds the hero outbound-links row: the release-group MusicBrainz
  // link first, then — when a release is saved — the release MusicBrainz
  // link plus the release's external URL relationships (Discogs,
  // AllMusic, streaming, …). Both MusicBrainz links keep the logo; the
  // text labels tell them apart. Non-http(s) targets are never rendered.
  function renderHeroLinks(group, release) {
    clear(extLinks);
    extLinks.append(
      mbLogoLink(
        mbUrl.releaseGroup(group.id),
        'ext-link',
        `Open ${group.title} on MusicBrainz`,
        'Release group',
      ),
    );
    if (release) {
      extLinks.append(
        mbLogoLink(
          mbUrl.release(release.id),
          'ext-link',
          `Open ${release.title} on MusicBrainz`,
          'Release',
        ),
      );
      const urls = (release.urls ?? []).filter(
        (entry) =>
          entry && /^https?:\/\//i.test((entry.url ?? '').trim()),
      );
      for (const entry of urls) {
        const href = entry.url.trim();
        // A known service host overrides the relation-type label, so a
        // `free streaming` relation at open.spotify.com reads as Spotify.
        const meta = externalLinkMeta(href, entry.type);
        const anchor = externalLink(href, meta.label, 'ext-link', meta.icon);
        anchor.title = href;
        extLinks.append(anchor);
      }
    }
    extLinks.hidden = false;
  }

  function renderRelease(release, group) {
    currentRelease = release;
    const hasRelease = Boolean(release);
    if (heroTools) heroTools.tools.hidden = !hasRelease;
    if (heroSwitchButton) heroSwitchButton.hidden = !hasRelease;
    if (heroRefreshGroupButton) heroRefreshGroupButton.hidden = !hasRelease;
    if (heroRefreshTagsButton) {
      heroRefreshTagsButton.hidden = !hasRelease;
    }

    renderHeroLinks(group, release);

    if (!release) {
      releaseDate.textContent = '—';
      trackTotal.textContent = '—';
      releaseSize.hidden = true;
      tracksSection.hidden = true;
      noRelease.replaceChildren(
        emptyState(
          'No release saved for this group',
          'The discography import may still be running. Refresh in a moment.',
        ),
      );
      noRelease.hidden = false;
      return;
    }

    noRelease.hidden = true;
    clear(noRelease);
    releaseDate.textContent = release.date || '—';

    const tracks = release.tracks ?? [];
    const linked = tracks.filter(
      (track) => (track.files?.length ?? 0) > 0,
    ).length;
    trackTotal.textContent =
      tracks.length > 0 ? `${linked} / ${tracks.length}` : '—';
    const totalBytes = tracks.reduce(
      (sum, track) =>
        sum +
        (track.files ?? []).reduce((s, f) => s + (f.size_bytes || 0), 0),
      0,
    );
    if (totalBytes > 0) {
      releaseSizeValue.textContent = formatBytes(totalBytes);
      releaseSize.hidden = false;
    } else {
      releaseSize.hidden = true;
    }
    tracksMeta.textContent =
      tracks.length > 0 ? plural(tracks.length, 'track') : '';
    tracksSection.hidden = false;

    clear(tracksWrap);
    const discs = [...new Set(tracks.map((track) => track.disc))].sort(
      (a, b) => a - b,
    );
    if (discs.length > 1) {
      const fragment = document.createDocumentFragment();
      for (const disc of discs) {
        const section = el('section', 'disc-section');
        const head = el('div', 'disc-section__head');
        head.append(
          el('h3', 'disc-section__title', `Disc ${disc}`),
          el(
            'span',
            'disc-section__meta',
            plural(
              tracks.filter((track) => track.disc === disc).length,
              'track',
            ),
          ),
        );
        section.append(head);
        section.append(
          renderTrackTable(
            tracks.filter((track) => track.disc === disc),
            false,
            openLinkDialog,
            (file) =>
              openFileDialog(file, { onChanged: () => void load(true) }),
          ),
        );
        fragment.append(section);
      }
      tracksWrap.append(fragment);
    } else {
      tracksWrap.append(
        renderTrackTable(tracks, false, openLinkDialog, (file) =>
          openFileDialog(file, { onChanged: () => void load(true) }),
        ),
      );
    }
  }

  // Post-action reloads pass background=true so the page stays on screen
  // while fresh data loads instead of blanking to the Loading notice;
  // only the first load (hasLoaded=false) shows it. The token drops
  // responses from superseded loads.
  async function load(background = false) {
    if (!groupID) {
      showError('Missing release group id. Open one from the library.');
      return;
    }

    const token = ++loadToken;
    if (!background && !hasLoaded) {
      status.hidden = false;
      status.classList.remove('is-error');
      status.textContent = 'Loading release group…';
      content.hidden = true;
    }

    try {
      const group = await api.getReleaseGroup(groupID);
      if (token !== loadToken) return;
      if (!group) {
        showError('Release group not found.');
        return;
      }
      currentGroup = group;

      const release = await api.getReleaseByGroup(group.id, true);
      if (token !== loadToken) return;
      // Set before the hero renders so the source badge can load; the
      // hero links row renders it below.
      currentRelease = release;

      document.title = `${group.title} · Coda`;
      crumb.textContent = group.title;
      const firstCredit = group.credit?.[0];
      if (firstCredit?.artist_id) {
        crumbArtist.textContent =
          firstCredit.credited_name || firstCredit.name || 'Artist';
        crumbArtist.href = `/artist?id=${encodeURIComponent(firstCredit.artist_id)}`;
      } else {
        crumbArtist.textContent = 'Artists';
        crumbArtist.href = '/';
      }
      heroTools = coverTools({
        refreshLabel: 'Refresh cover',
        refreshTitle:
          'Fetch the cover art again (Cover Art Archive, then Deezer)',
        uploadLabel: 'Upload cover',
        uploadTitle:
          'Upload a JPEG, PNG, or WebP cover — file or image URL (max 15MB)',
        uploadDialogTitle: 'Upload cover',
        removeLabel: 'Remove cover',
        removeTitle: 'Remove the cached cover',
        onRefresh: () => void refreshCover(),
        onUpload: (file) => void uploadCover(file),
        onUploadUrl: (url) => void uploadCoverFromURL(url),
        onRemove: () => void removeCover(),
      });
      renderHeroCover();
      title.textContent = group.title;
      credit.replaceChildren(creditFragment(group.credit));
      typeNode.textContent = typeLabel(group.type);
      const switchButton = el(
        'button',
        'btn btn--secondary btn--icon btn--icon-repeat',
        'Switch release…',
      );
      switchButton.type = 'button';
      switchButton.addEventListener(
        'click',
        () => void openSwitch(currentRelease),
      );
      heroSwitchButton = switchButton;
      const refreshGroupButton = el(
        'button',
        'btn btn--secondary btn--icon btn--icon-refresh',
        'Refresh group…',
      );
      refreshGroupButton.type = 'button';
      refreshGroupButton.title =
        'Re-fetch this release group and its saved release from MusicBrainz';
      refreshGroupButton.setAttribute(
        'aria-label',
        'Refresh release group from MusicBrainz',
      );
      refreshGroupButton.addEventListener('click', () =>
        refreshGroupData(refreshGroupButton),
      );
      heroRefreshGroupButton = refreshGroupButton;
      const refreshTagsButton = el(
        'button',
        'btn btn--secondary btn--icon btn--icon-refresh',
        'Refresh tags…',
      );
      refreshTagsButton.type = 'button';
      refreshTagsButton.title =
        'Rewrite tags, embed the cached cover, and move every file linked to this release to its library path';
      refreshTagsButton.setAttribute(
        'aria-label',
        'Refresh tags for every file linked to this release',
      );
      refreshTagsButton.addEventListener('click', () =>
        refreshGroupTags(refreshTagsButton),
      );
      heroRefreshTagsButton = refreshTagsButton;
      const activeToggleButton = el(
        'button',
        'btn btn--secondary btn--icon bookmark-btn',
        '',
      );
      activeToggleButton.type = 'button';
      activeToggleButton.setAttribute(
        'aria-label',
        group.active === 0
          ? 'Restore group (include in linked totals)'
          : 'Skip group (exclude from linked totals)',
      );
      activeToggleButton.setAttribute(
        'aria-pressed',
        group.active === 0 ? 'true' : 'false',
      );
      activeToggleButton.title =
        group.active === 0
          ? 'Restore: include in linked/total track counts'
          : 'Skip: exclude from linked/total track counts';
      activeToggleButton.addEventListener('click', () =>
        toggleGroupActive(activeToggleButton),
      );
      const deleteButton = el(
        'button',
        'btn btn--danger btn--icon btn--icon-trash',
        'Remove group',
      );
      deleteButton.type = 'button';
      deleteButton.addEventListener('click', () =>
        deleteGroup(deleteButton),
      );
      actions.replaceChildren(
        switchButton,
        refreshGroupButton,
        refreshTagsButton,
        activeToggleButton,
        deleteButton,
      );

      renderRelease(release, group);
      hasLoaded = true;
      status.hidden = true;
      content.hidden = false;
      // If a refresh is already queued/running (another tab), reflect it
      // instead of looking idle.
      void api
        .refreshReleaseGroupTagsStatus(group.id)
        .then((refreshStatus) => {
          if (
            (refreshStatus?.state === 'queued' ||
              refreshStatus?.state === 'running') &&
            heroRefreshTagsButton &&
            !heroRefreshTagsButton.hidden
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
        toast(`Could not reload release group: ${message}`, 'error');
        return;
      }
      showError(`Could not load release group: ${message}`);
    }
  }

  byId('switch-close').addEventListener('click', closeSwitch);
  byId('switch-cancel').addEventListener('click', closeSwitch);
  // MPA: timers die with the page, but stop explicitly on hide.
  window.addEventListener('pagehide', stopRefreshTagsWatch);
  dialog.addEventListener('click', (event) => {
    if (event.target === dialog) closeSwitch();
  });
  byId('link-close').addEventListener('click', closeLinkDialog);
  byId('link-cancel').addEventListener('click', closeLinkDialog);
  linkDialog.addEventListener('click', (event) => {
    if (event.target === linkDialog) closeLinkDialog();
  });
  linkDialog.addEventListener('close', () => {
    linkTrack = null;
    linkSelectedID = null;
    linkToken += 1;
    setFormStatus(linkStatus, '');
    clear(linkList);
  });
  linkSearch.addEventListener('input', renderLinkList);
  linkSearch.addEventListener('keydown', (event) => {
    if (event.key !== 'Enter') return;
    // Enter links only when the search narrows to exactly one file
    // (autoselected in renderLinkList); otherwise it does nothing, so
    // a stray Enter can never link the wrong file.
    if (visibleLinkFiles().length !== 1) return;
    event.preventDefault();
    void submitLink();
  });
  linkSubmit.addEventListener('click', () => void submitLink());
  form.addEventListener('submit', (event) => {
    event.preventDefault();
    if (!switchSelectedID) {
      setFormStatus(
        switchStatus,
        'Choose a release above, or paste an MBID below.',
        'error',
      );
      return;
    }
    if (switchSelectedID === currentRelease?.id) {
      setFormStatus(switchStatus, 'That is the current release.', 'error');
      return;
    }
    void switchRelease(switchSelectedID);
  });
  switchUseMbid.addEventListener('click', () => {
    const id = extractMbid(mbidInput.value);
    if (!MBID_RE.test(id)) {
      setFormStatus(
        switchStatus,
        'That doesn’t look like a release MBID or URL.',
        'error',
      );
      mbidInput.focus();
      return;
    }
    if (id === currentRelease?.id) {
      setFormStatus(switchStatus, 'That is the current release.', 'error');
      mbidInput.focus();
      return;
    }
    void switchRelease(id);
  });

  load();
}

initReleaseGroupPage();
