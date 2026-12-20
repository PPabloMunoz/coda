// Unlinked-files page + link wizard (artist → group → track).
// Ported from `src/pages/link.astro` — Astro guards dropped, runtime identical.

import {
  api,
  ApiError,
  creditName,
  fmtDuration,
  MBID_RE,
  mbUrl,
  pageParams,
} from './api.js';
import {
  baseName,
  dirName,
  extension,
  formatBytes,
  formatDate,
  plural,
  typeLabel,
} from './format.js';
import {
  byId,
  clear,
  clearSessionFilters,
  clearStoredFilters,
  el,
  emptyState,
  link,
  loadSessionFilters,
  loadStoredFilters,
  saveSessionFilters,
  saveStoredFilters,
  setBusy,
  setFormStatus,
  coverArt,
  openFileDialog,
  picker,
  toast,
} from './ui.js';

function formatKey(file) {
  return (file.format_hint || extension(file.path)).toUpperCase();
}

function loading(text) {
  return el('p', 'notice', text);
}

function initLinkPage() {
  const list = byId('list');
  const empty = byId('empty');
  const status = byId('status');
  const pageInfo = byId('page-info');
  const filter = byId('filter');
  const limitSelect = byId('limit');
  const prev = byId('prev');
  const next = byId('next');
  const refresh = byId('refresh');
  const resetFiltersButton = byId('reset-filters');
  const rescanUnlinked = byId('rescan-unlinked');
  const statUnlinked = byId('stat-unlinked');
  const statLinked = byId('stat-linked');

  // View state layers, per field: URL param > stored filters > default.
  // The ?file= wizard deep link is independent of this list state.
  const FILTER_KEY = 'unlinked';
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
  let deepLinkHandled = false;
  limitSelect.value = String(limit);

  filter.value =
    initialParams.get('q') ??
    (typeof sessionStored.q === 'string' ? sessionStored.q : '');

  const dialog = byId('wizard');
  const wizardFileFormat = byId('wizard-file-format');
  const wizardFileName = byId('wizard-file-name');
  const wizardFilePath = byId('wizard-file-path');
  const wizardSteps = byId('wizard-steps');
  const wizardTrail = byId('wizard-trail');
  const wizardSuggest = byId('wizard-suggest');
  const wizardBody = byId('wizard-body');
  const wizardStatus = byId('wizard-status');
  const wizardBack = byId('wizard-back');
  const wizardNext = byId('wizard-next');

  const switchDialog = byId('switch-release-dialog');
  const switchForm = byId('switch-release-form');
  const switchFile = byId('switch-release-file');
  const switchGroupLink = byId('switch-release-group-link');
  const switchCurrent = byId('switch-release-current');
  const switchReleaseLink = byId('switch-release-release-link');
  const switchStatus = byId('switch-release-status');
  const switchSubmit = byId('switch-release-submit');
  const switchCancel = byId('switch-release-cancel');
  const switchClose = byId('switch-release-close');

  let fileStats = null;
  let artistsCache = null;
  const groupsCache = new Map();
  let wizardState = null;
  let stepToken = 0;
  let suggestToken = 0;
  let pendingSuggestedTrackID = null;
  let pendingSwitch = null;
  let switchInFlight = false;
  // Artist id for which scoped suggestions were loaded (or attempted).
  // Reset whenever the artist pick changes so re-entering the group step
  // refetches instead of reusing a stale scope.
  let scopedArtistID = null;

  function fileRow(file) {
    const row = el('article', 'file-row is-unlinked');
    const openPopup = () =>
      openFileDialog(file, { onChanged: () => void loadFiles() });
    // The whole card opens the file popup; clicks on the action buttons
    // inside it keep their own behavior (the name button still handles
    // keyboard activation, so the card itself stays a plain article).
    row.addEventListener('click', (event) => {
      if (event.target.closest('button')) return;
      openPopup();
    });

    const format = el('div', 'file-row__format', formatKey(file));

    const main = el('div', 'file-row__main');
    const nameButton = el(
      'button',
      'file-row__name file-name-button',
      baseName(file.path),
    );
    nameButton.type = 'button';
    nameButton.title = file.path;
    nameButton.setAttribute(
      'aria-label',
      `View details for ${baseName(file.path)}`,
    );
    nameButton.addEventListener('click', openPopup);
    main.append(
      nameButton,
      el('p', 'file-row__path', dirName(file.path)),
    );

    const meta = el('div', 'file-row__meta');
    meta.append(
      el('span', '', formatBytes(file.size_bytes)),
      el('span', '', `Scanned ${formatDate(file.scanned_at)}`),
    );
    main.append(meta);

    const actions = el('div', 'file-row__actions');
    const linkButton = el(
      'button',
      'btn btn--sm btn--primary btn--icon btn--icon-link',
      'Link to track',
    );
    linkButton.type = 'button';
    linkButton.addEventListener('click', () => openWizard(file));
    actions.append(linkButton);

    // Tag-driven release switch: only meaningful when the file carries both
    // MBIDs. The server re-reads the tags and refuses when the outgoing
    // release still has linked files.
    if (
      MBID_RE.test(file.mb_release_group_id || '') &&
      MBID_RE.test(file.mb_release_id || '')
    ) {
      const switchButton = el(
        'button',
        'btn btn--sm btn--secondary btn--icon btn--icon-repeat',
        'Use tagged release',
      );
      switchButton.type = 'button';
      switchButton.title =
        'Replace the group’s saved release with the release tagged on this file';
      switchButton.addEventListener(
        'click',
        () => void switchTaggedRelease(file, switchButton),
      );
      actions.append(switchButton);
    }

    row.append(format, main, actions);
    return row;
  }

  // openSwitchDialog presents the confirmation with links to the release
  // group and the tagged release before the switch request runs.
  function openSwitchDialog(file, groupID, releaseID, saved) {
    pendingSwitch = { file, groupID, releaseID };
    switchFile.textContent = baseName(file.path);
    switchGroupLink.textContent = saved.group?.title || groupID;
    switchGroupLink.href = `/release-group?id=${encodeURIComponent(groupID)}`;
    switchCurrent.textContent = saved.date
      ? `${saved.title || '—'} · ${saved.date}`
      : saved.title || '—';
    switchCurrent.href = mbUrl.release(saved.id);
    switchCurrent.title = 'Open the saved release on MusicBrainz';
    switchReleaseLink.textContent = releaseID;
    switchReleaseLink.href = mbUrl.release(releaseID);
    switchReleaseLink.title = 'Open this release on MusicBrainz';
    setFormStatus(switchStatus, '');
    switchSubmit.textContent = 'Switch release';
    switchSubmit.disabled = false;
    switchCancel.disabled = false;
    switchClose.disabled = false;
    if (!switchDialog.open) switchDialog.showModal();
  }

  function closeSwitchDialog() {
    if (switchInFlight) return;
    switchDialog.close();
  }

  async function submitSwitchDialog() {
    if (!pendingSwitch || switchInFlight) return;
    const { file } = pendingSwitch;
    switchInFlight = true;
    setBusy(switchSubmit, true, 'Switching…');
    switchCancel.disabled = true;
    switchClose.disabled = true;
    setFormStatus(switchStatus, 'Fetching the release from MusicBrainz…');
    try {
      const result = await api.switchFileRelease(file.id);
      if (result?.changed === false) {
        setFormStatus(
          switchStatus,
          'That release is already the saved release.',
          'error',
        );
        return;
      }
      toast(
        result?.release_title
          ? `Saved release switched to “${result.release_title}”. The file is still unlinked.`
          : 'Saved release switched. The file is still unlinked.',
        'ok',
      );
      switchDialog.close();
      await loadFiles();
    } catch (error) {
      let message =
        error instanceof Error ? error.message : String(error);
      if (error instanceof ApiError && error.status === 409) {
        message =
          'The saved release still has linked files. Unlink them first, or switch from the release group page.';
      }
      setFormStatus(
        switchStatus,
        `Could not switch release: ${message}`,
        'error',
      );
    } finally {
      switchInFlight = false;
      setBusy(switchSubmit, false);
      switchSubmit.disabled = false;
      switchCancel.disabled = false;
      switchClose.disabled = false;
    }
  }

  // switchTaggedRelease validates that the saved release has no linked
  // files, then opens the confirmation dialog. The tagged release itself is
  // switched from submitSwitchDialog; the file stays unlinked.
  async function switchTaggedRelease(file, button) {
    const groupID = file.mb_release_group_id || '';
    const releaseID = file.mb_release_id || '';
    if (!MBID_RE.test(groupID) || !MBID_RE.test(releaseID)) return;

    setBusy(button, true, 'Checking…');
    try {
      const saved = await api.getReleaseByGroup(groupID, true);
      if (!saved) {
        toast('No release is saved for that group yet.', 'info');
        return;
      }
      if (saved.id === releaseID) {
        toast('That release is already the saved release.', 'info');
        return;
      }

      const linked = (saved.tracks ?? []).reduce(
        (count, track) => count + (track.files?.length ?? 0),
        0,
      );
      if (linked > 0) {
        toast(
          `“${saved.group?.title || 'That group'}” still has linked files. Unlink them first, or switch from the release group page.`,
          'error',
        );
        return;
      }

      openSwitchDialog(file, groupID, releaseID, saved);
    } catch (error) {
      const message =
        error instanceof Error ? error.message : String(error);
      toast(`Could not switch release: ${message}`, 'error');
    } finally {
      setBusy(button, false);
    }
  }

  function updateStats() {
    statUnlinked.textContent = fileStats
      ? String(fileStats.unlinked)
      : String(total);
    statLinked.textContent = fileStats ? String(fileStats.linked) : '—';
  }

  function renderFiles() {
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
          'Try a different name or folder.',
        );
      } else if (fileStats && fileStats.unlinked === 0) {
        state = emptyState(
          'Everything is linked',
          'Every scanned file is tied to a MusicBrainz track. New files appear here after a scan.',
          { href: '/files', label: 'Browse all files' },
        );
      } else {
        state = emptyState(
          'No unlinked files',
          'The scanner may still be running. Refresh in a moment.',
        );
      }
      empty.replaceChildren(state);
    } else {
      empty.hidden = true;
      empty.replaceChildren();
    }

    if (total > 0) {
      const end = offset + files.length;
      status.textContent = `Showing ${offset + 1}–${end} of ${plural(total, 'unlinked file')}`;
      pageInfo.textContent = `Page ${Math.floor(offset / limit) + 1}`;
    } else {
      status.textContent = query
        ? '0 matches'
        : fileStats && fileStats.unlinked === 0
          ? 'All files are linked'
          : '0 files';
      pageInfo.textContent = '';
    }

    prev.disabled = offset <= 0;
    next.disabled = offset + limit >= total;
  }

  function syncUrl() {
    const query = filter.value.trim();
    const urlParams = new URLSearchParams({
      limit: String(limit),
      offset: String(offset),
    });
    if (query) urlParams.set('q', query);
    history.replaceState(history.state, '', `?${urlParams.toString()}`);
    saveSessionFilters(FILTER_KEY, { q: query });
    saveStoredFilters(FILTER_KEY, { limit, offset });
  }

  function takeDeepLinkParam() {
    const params = new URLSearchParams(location.search);
    const requested = Number(params.get('file'));
    if (!Number.isInteger(requested) || requested <= 0) return 0;
    params.delete('file');
    const rest = params.toString();
    history.replaceState(history.state, '', rest ? `?${rest}` : '/link');
    return requested;
  }

  async function handleDeepLink() {
    if (deepLinkHandled) return;
    deepLinkHandled = true;
    const requested = takeDeepLinkParam();
    if (!requested) return;
    const file = await api.getFile(requested).catch(() => null);
    if (!file) return;
    if (!file.track_id) {
      openWizard(file);
    } else {
      toast('This file is already linked.', 'info');
    }
  }

  async function loadFiles() {
    const token = ++loadToken;
    const query = filter.value.trim();

    prev.disabled = true;
    next.disabled = true;
    status.textContent = 'Loading files…';
    try {
      const [filesResult, statsResult] = await Promise.allSettled([
        api.listUnlinkedFiles(limit, offset, { query }),
        api.getFileStats(),
      ]);
      if (token !== loadToken) return;

      if (filesResult.status === 'rejected') throw filesResult.reason;

      files = filesResult.value?.items ?? [];
      total = filesResult.value?.total ?? 0;
      fileStats =
        statsResult.status === 'fulfilled' ? statsResult.value : null;

      if (files.length === 0 && offset > 0) {
        offset = Math.max(0, offset - limit);
        await loadFiles();
        return;
      }

      updateStats();
      renderFiles();
      await handleDeepLink();
      if (token !== loadToken) return;
      syncUrl();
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

  function canContinue() {
    const state = wizardState;
    if (!state) return false;
    if (state.step === 0) return Boolean(state.artist);
    if (state.step === 1) {
      return Boolean(state.release && state.release.tracks.length > 0);
    }
    return Boolean(state.track);
  }

  const NEXT_LABELS = ['Choose release group', 'Choose track', 'Link file'];
  const BACK_LABELS = ['Back', 'Back to artists', 'Back to release groups'];

  function updateFooter() {
    if (!wizardState) return;
    wizardNext.textContent = NEXT_LABELS[wizardState.step] ?? 'Continue';
    wizardBack.textContent = BACK_LABELS[wizardState.step] ?? 'Back';
    wizardNext.disabled = !canContinue();
    wizardBack.disabled = wizardState.step === 0;
  }

  function updateSteps() {
    if (!wizardState) return;
    const steps = Array.from(wizardSteps.querySelectorAll('li'));
    steps.forEach((step, index) => {
      step.classList.toggle('is-active', index === wizardState?.step);
      step.classList.toggle('is-done', index < (wizardState?.step ?? 0));
    });
  }

  function updateTrail() {
    if (!wizardState) return;
    clear(wizardTrail);

    if (wizardState.artist) {
      wizardTrail.append(
        el('span', 'chip', `Artist: ${wizardState.artist.name}`),
      );
    }
    if (wizardState.group) {
      wizardTrail.append(
        el('span', 'chip', `Group: ${wizardState.group.title}`),
      );
    }
    if (wizardState.release) {
      wizardTrail.append(
        el('span', 'chip', `Release: ${wizardState.release.title}`),
      );
    }
    if (wizardState.track) {
      wizardTrail.append(
        el(
          'span',
          'chip',
          `Track: ${wizardState.track.number || wizardState.track.position} · ${wizardState.track.title}`,
        ),
      );
    }
  }

  function markChanged() {
    updateTrail();
    updateFooter();
  }

  function advance() {
    if (!wizardState || wizardState.step === 2) return;
    wizardState.step = wizardState.step + 1;
    renderWizard();
  }

  async function renderArtistStep(token) {
    wizardBody.append(loading('Loading artists…'));
    try {
      if (!artistsCache) {
        const result = await api.listAllArtists();
        artistsCache = result.items;
      }
      if (token !== stepToken || !wizardState) return;

      clear(wizardBody);
      const state = wizardState;

      if (artistsCache.length === 0) {
        wizardBody.append(
          el(
            'div',
            'picker__empty',
            'No artists in the library yet. Add one from the Artists page first.',
          ),
        );
        return;
      }

      wizardBody.append(
        picker(
          artistsCache.map((artist) => ({
            data: artist,
            title: artist.name,
            meta:
              artist.disambiguation ||
              (artist['sort-name'] && artist['sort-name'] !== artist.name
                ? `Sort name: ${artist['sort-name']}`
                : 'MusicBrainz artist'),
            search: artist['sort-name'] ?? '',
            artSeed: artist.id,
            artKind: 'artist',
          })),
          {
            placeholder: 'Find an artist…',
            emptyText: 'No artists match.',
            isSelected: (artist) => state.artist?.id === artist.id,
            onSelect: (artist) => {
              state.artist = artist;
              state.group = null;
              state.release = null;
              state.track = null;
              // A new pick invalidates any scoped suggestion: the next
              // group step refetches for this artist.
              scopedArtistID = null;
              pendingSuggestedTrackID = null;
              clear(wizardSuggest);
              wizardSuggest.hidden = true;
              markChanged();
              // Selecting an artist advances immediately; Back/Continue
              // stay available for manual navigation.
              if (wizardState === state && state.step === 0) advance();
            },
          },
        ),
      );
    } catch (error) {
      if (token !== stepToken) return;
      clear(wizardBody);
      const message =
        error instanceof Error ? error.message : String(error);
      wizardBody.append(
        el('div', 'picker__empty', `Could not load artists: ${message}`),
      );
    }
  }

  async function renderGroupStep(token) {
    const state = wizardState;
    if (!state?.artist) return;

    // Second-chance suggestions scoped to the picked artist. Skipped
    // while an accepted suggestion is being applied (group already set).
    if (
      !state.group &&
      scopedArtistID !== state.artist.id &&
      !pendingSuggestedTrackID
    ) {
      void loadScopedSuggestions(state);
    }

    wizardBody.append(loading('Loading release groups…'));
    try {
      let groups = groupsCache.get(state.artist.id);
      if (!groups) {
        const result = await api.listAllReleaseGroups({
          artist: state.artist.id,
        });
        groups = result.items;
        groupsCache.set(state.artist.id, groups);
      }
      if (token !== stepToken || !wizardState) return;

      clear(wizardBody);

      if (groups.length === 0) {
        wizardBody.append(
          el(
            'div',
            'picker__empty',
            'No release groups for this artist yet. The discography import may still be running.',
          ),
        );
        return;
      }

      wizardBody.append(
        picker(
          groups.map((group) => ({
            data: group,
            title: group.title,
            meta: typeLabel(group.type),
            artSeed: group.id,
            artKind: 'group',
            search: creditName(group.credit),
          })),
          {
            placeholder: 'Find a release group…',
            emptyText: 'No release groups match.',
            isSelected: (group) => state.group?.id === group.id,
            onSelect: (group) => {
              state.group = group;
              state.release = null;
              state.track = null;
              pendingSuggestedTrackID = null;
              markChanged();
              // One saved release per group: skip the release step and
              // jump straight to its tracks.
              void loadReleaseAndAdvance();
            },
          },
        ),
      );
    } catch (error) {
      if (token !== stepToken) return;
      clear(wizardBody);
      const message =
        error instanceof Error ? error.message : String(error);
      wizardBody.append(
        el(
          'div',
          'picker__empty',
          `Could not load release groups: ${message}`,
        ),
      );
    }
  }

  async function loadReleaseAndAdvance() {
    const state = wizardState;
    if (!state?.group || state.step !== 1) return;

    // A group is now fixed; any scoped banner for the artist is stale.
    wizardSuggest.hidden = true;

    const token = ++stepToken;
    clear(wizardBody);
    wizardBody.append(loading('Loading tracks…'));
    updateFooter();

    try {
      const release = await api.getReleaseByGroup(state.group.id);
      if (token !== stepToken || wizardState !== state) return;

      if (!release) {
        clear(wizardBody);
        wizardBody.append(
          el(
            'div',
            'picker__empty',
            'No release is saved for this group yet. Choose another group or wait for the discography import.',
          ),
        );
        updateFooter();
        pendingSuggestedTrackID = null;
        return;
      }

      if (release.tracks.length === 0) {
        state.release = release;
        updateTrail();
        clear(wizardBody);
        wizardBody.append(
          el(
            'div',
            'picker__empty',
            'This release has no tracks saved, so there is nothing to link.',
          ),
        );
        updateFooter();
        pendingSuggestedTrackID = null;
        return;
      }

      state.release = release;
      state.track = null;
      if (pendingSuggestedTrackID) {
        const match = release.tracks.find(
          (candidate) => candidate.id === pendingSuggestedTrackID,
        );
        if (match) {
          state.track = match;
        }
        pendingSuggestedTrackID = null;
      }
      state.step = 2;
      renderWizard();
    } catch (error) {
      if (token !== stepToken || wizardState !== state) return;
      pendingSuggestedTrackID = null;
      clear(wizardBody);
      const message =
        error instanceof Error ? error.message : String(error);
      wizardBody.append(
        el('div', 'picker__empty', `Could not load tracks: ${message}`),
      );
      updateFooter();
    }
  }

  function renderTrackStep(token) {
    const state = wizardState;
    if (!state?.release) return;

    clear(wizardBody);
    const tracks = state.release.tracks;

    if (tracks.length === 0) {
      wizardBody.append(
        el(
          'div',
          'picker__empty',
          'This release has no tracks saved, so there is nothing to link.',
        ),
      );
      return;
    }

    wizardBody.append(
      picker(
        tracks.map((track) => ({
          data: track,
          title: track.title,
          meta: [
            `${track.disc}.${track.number || track.position}`,
            fmtDuration(track.dur_ms),
            creditName(track.credit),
          ]
            .filter(Boolean)
            .join(' · '),
          artSeed: track.id,
          artKind: 'track',
          search: creditName(track.credit),
        })),
        {
          placeholder: 'Find a track…',
          emptyText: 'No tracks match.',
          isSelected: (track) => state.track?.id === track.id,
          onSelect: (track) => {
            state.track = track;
            // Last step: select only, wait for the Link button.
            markChanged();
          },
        },
      ),
    );
    updateFooter();
    if (token !== stepToken) return;
  }

  async function renderStep() {
    if (!wizardState) return;
    const token = ++stepToken;
    clear(wizardBody);
    setFormStatus(wizardStatus, '');

    if (wizardState.step === 0) await renderArtistStep(token);
    else if (wizardState.step === 1) await renderGroupStep(token);
    else renderTrackStep(token);
  }

  function renderWizard() {
    if (!wizardState) return;
    updateSteps();
    updateTrail();
    updateFooter();
    void renderStep();
  }

  function openWizard(file) {
    wizardState = {
      file,
      step: 0,
      artist: null,
      group: null,
      release: null,
      track: null,
    };
    scopedArtistID = null;

    wizardFileFormat.textContent = formatKey(file);
    wizardFileName.textContent = baseName(file.path);
    wizardFilePath.textContent = dirName(file.path);

    if (!dialog.open) dialog.showModal();
    renderWizard();
    void loadSuggestions(file);
  }

  function renderSuggestBanner(top, preserveArtist = false) {
    clear(wizardSuggest);

    const banner = el('div', 'suggest-banner');
    const art = el('span', 'pick__art');
    art.append(coverArt('group', top.group.id, top.group.title));
    banner.append(art);

    const main = el('span', 'pick__main');
    main.append(el('span', 'eyebrow', 'Suggested match'));
    const pct = Math.round(top.score * 100);
    // Confidence tiers mirror the design-system chips: green ≥ 90
    // (exact/tag-strong), blue 70–89 (good, incl. filename-capped),
    // amber < 70 (weak — confirm carefully).
    const tier =
      top.score >= 0.9 ? 'high' : top.score >= 0.7 ? 'med' : 'low';
    banner.classList.add(`suggest-banner--${tier}`);
    main.append(
      el(
        'span',
        'pick__title',
        `${top.track.title} — ${top.artist.name} · ${top.release.title}`,
      ),
    );
    const details = [
      top.track.credit?.length ? creditName(top.track.credit) : '',
      top.reasons.join(' · '),
      top.has_file ? 'already has a file' : '',
    ]
      .filter(Boolean)
      .join(' · ');
    if (details) main.append(el('span', 'pick__meta', details));
    banner.append(main);

    const actions = el('span', 'suggest-banner__actions');
    const tone =
      tier === 'high'
        ? 'chip--ok'
        : tier === 'low'
          ? 'chip--warn'
          : 'chip--type';
    const score = el('span', `chip ${tone}`, `${pct}% match`);
    score.title = `Match confidence: ${pct}%`;
    actions.append(score);
    const accept = el(
      'button',
      'btn btn--sm btn--primary',
      'Use suggestion',
    );
    accept.type = 'button';
    accept.addEventListener('click', () => {
      if (!wizardState) return;
      // Scoped accept: the artist is already fixed by the user's pick.
      if (!preserveArtist) {
        wizardState.artist = top.artist;
      } else if (!wizardState.artist) {
        return;
      }
      wizardState.group = top.group;
      wizardState.release = null;
      wizardState.track = null;
      wizardState.step = 1;
      pendingSuggestedTrackID = top.track.id;
      wizardSuggest.hidden = true;
      renderWizard();
      void loadReleaseAndAdvance();
    });
    const dismiss = el('button', 'btn btn--sm btn--ghost', 'Dismiss');
    dismiss.type = 'button';
    dismiss.addEventListener('click', () => {
      wizardSuggest.hidden = true;
      clear(wizardSuggest);
    });
    actions.append(accept, dismiss);
    banner.append(actions);

    wizardSuggest.append(banner);
    wizardSuggest.hidden = false;
  }

  async function loadScopedSuggestions(state) {
    const artist = state.artist;
    if (!artist) return;
    scopedArtistID = artist.id;

    const token = ++suggestToken;
    clear(wizardSuggest);
    wizardSuggest.hidden = false;
    wizardSuggest.append(el('p', 'muted', 'Finding suggestions…'));

    try {
      const res = await api.getSuggestions(state.file.id, 3, artist.id);
      if (token !== suggestToken || wizardState !== state) {
        return;
      }
      clear(wizardSuggest);
      if (!res || res.suggestions.length === 0) {
        wizardSuggest.append(
          el(
            'p',
            'muted',
            'No suggestions for this artist — pick a group below.',
          ),
        );
        return;
      }
      renderSuggestBanner(res.suggestions[0], true);
    } catch {
      if (token !== suggestToken || wizardState !== state) return;
      clear(wizardSuggest);
      wizardSuggest.append(
        el(
          'p',
          'muted',
          'No suggestions for this artist — pick a group below.',
        ),
      );
    }
  }

  // Global suggestions: ranked by the server's (deliberately simple,
  // heuristic — see internal/store/suggest.go) matcher. The banner only
  // preselects; the user always confirms via the Link button.
  async function loadSuggestions(file) {
    const token = ++suggestToken;
    clear(wizardSuggest);
    wizardSuggest.hidden = false;
    wizardSuggest.append(el('p', 'muted', 'Finding suggestions…'));

    try {
      const res = await api.getSuggestions(file.id, 3);
      if (
        token !== suggestToken ||
        !wizardState ||
        wizardState.file.id !== file.id
      ) {
        return;
      }
      clear(wizardSuggest);
      if (!res || res.suggestions.length === 0) {
        wizardSuggest.append(
          el('p', 'muted', 'No suggestions found — pick manually below.'),
        );
        return;
      }
      renderSuggestBanner(res.suggestions[0]);
    } catch {
      if (token !== suggestToken || !wizardState) return;
      clear(wizardSuggest);
      wizardSuggest.append(
        el('p', 'muted', 'No suggestions found — pick manually below.'),
      );
    }
  }

  async function linkSelected() {
    const state = wizardState;
    if (!state?.file || !state.track) return;

    const file = state.file;
    const track = state.track;

    wizardNext.disabled = true;
    wizardBack.disabled = true;
    wizardNext.textContent = 'Moving…';
    setFormStatus(wizardStatus, 'Moving file and writing tags…');

    try {
      const response = await api.link(file.id, track.id);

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
        setFormStatus(wizardStatus, message, 'error');
        updateFooter();
        return;
      }

      toast(`${baseName(file.path)} linked to “${track.title}”.`, 'ok');
      // The path may have changed, so reload from the server.
      await loadFiles();
      dialog.close();
    } catch (error) {
      const message =
        error instanceof Error ? error.message : String(error);
      setFormStatus(
        wizardStatus,
        `Could not link file: ${message}`,
        'error',
      );
      updateFooter();
    }
  }

  byId('wizard-close').addEventListener('click', () => dialog.close());
  dialog.addEventListener('click', (event) => {
    if (event.target === dialog) dialog.close();
  });
  dialog.addEventListener('close', () => {
    wizardState = null;
    stepToken += 1;
    suggestToken += 1;
    pendingSuggestedTrackID = null;
    scopedArtistID = null;
    clear(wizardSuggest);
    wizardSuggest.hidden = true;
  });

  switchClose.addEventListener('click', closeSwitchDialog);
  switchCancel.addEventListener('click', closeSwitchDialog);
  switchDialog.addEventListener('click', (event) => {
    if (event.target === switchDialog) closeSwitchDialog();
  });
  switchDialog.addEventListener('cancel', (event) => {
    // The switch request cannot be canceled once MusicBrainz is fetching.
    if (switchInFlight) event.preventDefault();
  });
  switchDialog.addEventListener('close', () => {
    pendingSwitch = null;
    setFormStatus(switchStatus, '');
  });
  switchForm.addEventListener('submit', (event) => {
    event.preventDefault();
    void submitSwitchDialog();
  });

  wizardBack.addEventListener('click', () => {
    if (!wizardState || wizardState.step === 0) return;
    wizardState.step = wizardState.step - 1;
    if (wizardState.step === 0) {
      // Reconsidering the artist invalidates its scoped suggestion;
      // re-advancing refetches instead of showing a stale artist.
      scopedArtistID = null;
      clear(wizardSuggest);
      wizardSuggest.hidden = true;
    }
    renderWizard();
  });

  wizardNext.addEventListener('click', () => {
    if (!wizardState) return;
    if (wizardState.step === 2) {
      void linkSelected();
      return;
    }
    advance();
  });

  let rescanTimer = null;

  function stopRescanWatch() {
    window.clearInterval(rescanTimer);
    rescanTimer = null;
  }

  function rescanSummary(status) {
    const files = status.files ?? 0;
    if (status.state === 'failed') {
      return `Unlinked rescan failed: ${status.error || 'unknown error'}`;
    }
    if (files === 0) return 'No unlinked files to rescan.';
    const details = [];
    if (status.linked) details.push(`${status.linked} linked`);
    if (status.moved) details.push(`${status.moved} moved`);
    if (status.missing) details.push(`${status.missing} missing`);
    if (status.failed_count) details.push(`${status.failed_count} failed`);
    const suffix = details.length ? `: ${details.join(', ')}` : '';
    return `Rescanned ${plural(files, 'unlinked file')}${suffix}.`;
  }

  // runningLabel renders the button label for an in-flight pass: the
  // reading phase shows row progress (files/total), the linking phase is a
  // short indeterminate tail.
  function runningLabel(status) {
    if (status?.phase === 'linking') return 'Linking…';
    if (
      status?.phase === 'reading' &&
      Number.isInteger(status?.total) &&
      status.total > 0
    ) {
      return `Rescanning… ${status.files ?? 0}/${status.total}`;
    }
    return 'Rescanning…';
  }

  // watchRescan polls the targeted-rescan lifecycle until done/failed. It
  // mirrors the masthead scan watcher but uses its own endpoint, so a full
  // scan running in parallel can't be mistaken for this pass.
  function watchRescan() {
    stopRescanWatch();
    let polls = 0;
    let failures = 0;
    let inFlight = false;

    const tick = async () => {
      if (inFlight) return;
      inFlight = true;
      polls += 1;
      try {
        const status = await api.rescanUnlinkedStatus();
        failures = 0;
        if (status?.state === 'queued') {
          setBusy(rescanUnlinked, true, 'Rescan queued…');
        } else if (status?.state === 'running') {
          setBusy(rescanUnlinked, true, runningLabel(status));
        } else if (status?.state === 'done' || status?.state === 'failed') {
          stopRescanWatch();
          setBusy(rescanUnlinked, false);
          toast(
            rescanSummary(status),
            status.state === 'failed' ? 'error' : 'ok',
          );
          void loadFiles();
          return;
        }
      } catch {
        failures += 1;
        if (failures >= 3) {
          stopRescanWatch();
          setBusy(rescanUnlinked, false);
          toast('Rescan status unavailable. Check the logs.', 'error');
          return;
        }
      } finally {
        inFlight = false;
      }
      if (polls >= 400) {
        stopRescanWatch();
        setBusy(rescanUnlinked, false);
      }
    };

    rescanTimer = window.setInterval(tick, 1500);
    void tick();
  }

  async function startRescanUnlinked() {
    setBusy(rescanUnlinked, true, 'Rescan queued…');
    try {
      const response = await api.rescanUnlinked();
      if (!response.ok) {
        let message = response.statusText;
        try {
          message = (await response.json()).error ?? message;
        } catch {
          /* keep status text */
        }
        toast(`Could not start rescan: ${message}`, 'error');
        setBusy(rescanUnlinked, false);
        return;
      }
      watchRescan();
    } catch (error) {
      const message =
        error instanceof Error ? error.message : String(error);
      toast(`Could not start rescan: ${message}`, 'error');
      setBusy(rescanUnlinked, false);
    }
  }

  filter.addEventListener('input', () => {
    window.clearTimeout(searchTimer);
    searchTimer = window.setTimeout(() => {
      offset = 0;
      void loadFiles();
    }, 250);
  });
  limitSelect.addEventListener('change', () => {
    limit = Number(limitSelect.value) || 50;
    offset = 0;
    void loadFiles();
  });
  resetFiltersButton.addEventListener('click', () => {
    clearStoredFilters(FILTER_KEY);
    clearSessionFilters(FILTER_KEY);
    filter.value = '';
    limit = 50;
    limitSelect.value = '50';
    offset = 0;
    void loadFiles();
  });
  prev.addEventListener('click', () => {
    offset = Math.max(0, offset - limit);
    void loadFiles();
  });
  next.addEventListener('click', () => {
    offset += limit;
    void loadFiles();
  });
  refresh.addEventListener('click', loadFiles);
  rescanUnlinked.addEventListener('click', () => void startRescanUnlinked());

  // If a targeted rescan is already queued/running (another tab), reflect it
  // instead of looking idle.
  api
    .rescanUnlinkedStatus()
    .then((status) => {
      if (status?.state === 'queued' || status?.state === 'running') {
        watchRescan();
      }
    })
    .catch(() => {
      /* status is optional */
    });

  void loadFiles();
}

initLinkPage();
