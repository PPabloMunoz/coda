// Card builders shared by the library pages.
// Ported verbatim from the Astro `src/lib/cards.ts` — types stripped, runtime identical.

import { api, creditName } from './api.js';
import { plural, typeLabel, yearOf } from './format.js';
import { artistAvatar, coverArt, el, link } from './ui.js';

export function artistCard(artist) {
  const card = link(
    `/artist?id=${encodeURIComponent(artist.id)}`,
    '',
    'artist-card',
  );
  card.setAttribute('aria-label', artist.name);

  const cover = el('div', 'artist-card__cover');
  const photo = coverArt('artist', artist.id, '', {
    fallback: () =>
      artistAvatar(artist.id, artist.name, '', { variant: 'initials' }),
  });
  cover.append(photo);

  const body = el('div', 'artist-card__body');
  body.append(el('h2', 'artist-card__name', artist.name));

  if (artist.stats) {
    const total = artist.stats.track_count;
    const linked = artist.stats.linked_track_count;
    const percent = total > 0 ? Math.round((linked / total) * 100) : 0;

    const stats = el('div', 'artist-card__stats');
    stats.title = `${linked} linked of ${plural(total, 'song')}`;

    const bar = el('span', 'artist-card__bar');
    const fill = el('span', 'artist-card__bar-fill');
    fill.style.width = `${percent}%`;
    bar.append(fill);
    bar.setAttribute('aria-hidden', 'true');

    stats.append(
      el(
        'span',
        'artist-card__stats-text',
        `${linked} / ${plural(total, 'song')}`,
      ),
      bar,
    );
    body.append(stats);
  }

  card.append(cover, body);
  return card;
}

export function isGroupActive(group) {
  return group.active !== 0;
}

export function releaseGroupCard(group, options = {}) {
  const { showCredit = true, showType = true } = options;
  const active = isGroupActive(group);
  const card = link(
    `/release-group?id=${encodeURIComponent(group.id)}`,
    '',
    active ? 'rg-card' : 'rg-card is-inactive',
  );
  card.setAttribute('aria-label', group.title);

  const art = el('div', 'rg-card__art');
  const cover = coverArt('group', group.id);
  art.append(cover);

  const body = el('div', 'rg-card__body');
  if (!active) {
    body.append(el('span', 'tag', 'Skipped'));
  } else if (showType) {
    body.append(el('span', 'tag', typeLabel(group.type)));
  }
  const title = el('h3', 'rg-card__title', group.title);
  const year = el('p', 'rg-card__year');
  const releaseLine = el('p', 'rg-card__release is-loading');
  const counts = el('span', 'rg-card__counts');
  counts.append(
    el('span', 'rg-card__count-num', 'Checking saved release…'),
    el('span', 'rg-card__count-word'),
  );
  releaseLine.append(counts);
  const bar = el('span', 'rg-card__bar');
  bar.append(el('span', 'rg-card__bar-fill'));
  bar.setAttribute('aria-hidden', 'true');
  // Status line + bar pin to the card bottom (see .rg-card__foot) so
  // every card in a grid row lines up regardless of title/credit wraps.
  const foot = el('div', 'rg-card__foot');
  foot.append(releaseLine, bar);

  body.append(title, year);

  if (showCredit) {
    const credit = el('p', 'rg-card__credit');
    credit.textContent = creditName(group.credit);
    if (!credit.textContent) credit.hidden = true;
    body.append(credit);
  }
  body.append(foot);

  card.append(art, body);
  return { card, releaseLine };
}

// Progress-bar color for a linked percentage: the special endpoint colors
// at exactly 0% (--danger red) and 100% (--ok green), interpolating
// red -> green in between.
export function progressColor(percent) {
  const value = Number.isFinite(percent) ? percent : 0;
  if (value <= 0) return '#ed5a5a';
  if (value >= 100) return '#54d483';
  const ratio = value / 100;
  const hue = Math.round(ratio * 140);
  const saturation = Math.round(72 - ratio * 8);
  const lightness = Math.round(62 - ratio * 3);
  return `hsl(${hue} ${saturation}% ${lightness}%)`;
}

export function releaseCompleteness(trackCount, linkedCount) {
  if (trackCount > 0 && linkedCount >= trackCount) return 'complete';
  if (linkedCount > 0) return 'partial';
  return 'missing';
}

function setReleaseTexts(line, yearText, countNum, countWord = '') {
  const year = line.closest('.rg-card')?.querySelector('.rg-card__year');
  const num = line.querySelector('.rg-card__count-num');
  const word = line.querySelector('.rg-card__count-word');
  if (year) year.textContent = yearText;
  if (num) num.textContent = countNum;
  if (word) word.textContent = countWord;
}

function setBarFill(line, percent) {
  const fill = line.closest('.rg-card')?.querySelector('.rg-card__bar-fill');
  if (fill) fill.style.width = `${percent}%`;
}

export function releaseGroupToggleButton(group, onToggle) {
  const active = isGroupActive(group);
  const button = el(
    'button',
    'rg-card__toggle btn--icon bookmark-btn',
    '',
  );
  button.type = 'button';
  button.setAttribute(
    'aria-label',
    active
      ? `Skip ${group.title} (exclude from linked totals)`
      : `Restore ${group.title} (include in linked totals)`,
  );
  button.setAttribute('aria-pressed', active ? 'false' : 'true');
  button.title = active
    ? 'Skip: exclude from linked/total track counts'
    : 'Restore: include in linked/total track counts';
  button.addEventListener('click', (event) => {
    event.preventDefault();
    event.stopPropagation();
    onToggle(group, button);
  });
  return button;
}

function setSkippedLine(line, opts) {
  line.classList.remove(
    'is-loading',
    'is-saved',
    'is-complete',
    'is-partial',
    'is-missing',
  );
  line.classList.add('is-skipped');
  const card = line.closest('.rg-card');
  if (card) {
    card.classList.remove('is-complete', 'is-partial', 'is-missing');
    card.classList.add('is-inactive');
  }
  setReleaseTexts(
    line,
    opts.year || '',
    opts.trackCount > 0
      ? `${opts.linkedCount}/${opts.trackCount}`
      : 'Skipped',
    opts.trackCount > 0 ? ' linked' : '',
  );
  setBarFill(
    line,
    opts.trackCount > 0 ? (opts.linkedCount / opts.trackCount) * 100 : 0,
  );
  line.title = `${opts.title} — skipped, excluded from linked totals`;
  line.setAttribute('aria-label', line.title);
}

function setCompletenessLine(line, opts) {
  // Skipped groups never show the red/orange/green completeness colors.
  if (opts.inactive) {
    setSkippedLine(line, opts);
    return;
  }
  const status = releaseCompleteness(opts.trackCount, opts.linkedCount);
  line.classList.remove(
    'is-loading',
    'is-saved',
    'is-complete',
    'is-partial',
    'is-missing',
    'is-skipped',
  );
  line.classList.add(`is-${status}`);
  const card = line.closest('.rg-card');
  if (card) {
    card.classList.remove('is-complete', 'is-partial', 'is-missing');
    card.classList.add(`is-${status}`);
  }
  const percent =
    opts.trackCount > 0 ? (opts.linkedCount / opts.trackCount) * 100 : 0;
  setBarFill(line, percent);
  setReleaseTexts(
    line,
    opts.year || '',
    `${opts.linkedCount}/${opts.trackCount}`,
    ' linked',
  );
  line.title = `${opts.title} — ${opts.linkedCount} of ${opts.trackCount} tracks linked`;
  line.setAttribute('aria-label', line.title);
}

function markCardMissing(line) {
  const card = line.closest('.rg-card');
  if (card) {
    if (card.classList.contains('is-inactive')) return;
    card.classList.remove('is-complete', 'is-partial');
    card.classList.add('is-missing');
  }
}

export async function hydrateReleaseLine(line, group, cache) {
  const inactive = !isGroupActive(group);
  try {
    if (group.release) {
      if (!line.isConnected) return true;
      setCompletenessLine(line, {
        inactive,
        year: yearOf(group.release.date),
        title: group.release.title,
        trackCount: group.release.track_count,
        linkedCount: group.release.linked_file_count,
      });
      return true;
    }

    let release = cache?.get(group.id);
    if (release === undefined) {
      release = await api.getReleaseByGroup(group.id, true);
      cache?.set(group.id, release);
    }

    if (!line.isConnected) return Boolean(release);

    line.classList.remove(
      'is-loading',
      'is-saved',
      'is-complete',
      'is-partial',
      'is-skipped',
    );

    if (!release) {
      if (inactive) {
        setSkippedLine(line, {
          year: '',
          title: group.title,
          trackCount: 0,
          linkedCount: 0,
        });
        return false;
      }
      line.classList.add('is-missing');
      markCardMissing(line);
      setReleaseTexts(line, '', 'No release saved yet');
      line.title = 'No release saved yet — no tracks linked';
      line.setAttribute('aria-label', line.title);
      return false;
    }

    const tracks = release.tracks ?? [];
    const linked = tracks.filter(
      (track) => (track.files?.length ?? 0) > 0,
    ).length;
    setCompletenessLine(line, {
      inactive,
      year: yearOf(release.date),
      title: release.title,
      trackCount: tracks.length,
      linkedCount: linked,
    });
    return true;
  } catch {
    if (!line.isConnected) return false;
    if (inactive) {
      setSkippedLine(line, {
        year: '',
        title: group.title,
        trackCount: 0,
        linkedCount: 0,
      });
      return false;
    }
    line.classList.remove(
      'is-loading',
      'is-saved',
      'is-complete',
      'is-partial',
      'is-skipped',
    );
    line.classList.add('is-missing');
    markCardMissing(line);
    setReleaseTexts(line, '', 'Could not read saved release');
    line.removeAttribute('aria-label');
    return false;
  }
}
