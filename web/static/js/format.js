export function baseName(path) {
  const parts = path.split(/[\\/]/).filter(Boolean);
  return parts[parts.length - 1] ?? path;
}

export function dirName(path) {
  const normalized = path.replace(/[\\/]+$/, '');
  const index = Math.max(
    normalized.lastIndexOf('/'),
    normalized.lastIndexOf('\\'),
  );
  return index > 0 ? normalized.slice(0, index) : '';
}

export function extension(path) {
  const name = baseName(path);
  const dot = name.lastIndexOf('.');
  return dot > 0 ? name.slice(dot + 1).toUpperCase() : 'FILE';
}

export function formatNumber(value) {
  return new Intl.NumberFormat(undefined).format(value);
}

export function formatBytes(bytes) {
  if (!Number.isFinite(bytes) || bytes <= 0) return '0 B';
  const units = ['B', 'KB', 'MB', 'GB', 'TB'];
  const exponent = Math.min(
    units.length - 1,
    Math.floor(Math.log(bytes) / Math.log(1024)),
  );
  const value = bytes / 1024 ** exponent;
  return `${value.toFixed(value >= 10 || exponent === 0 ? 0 : 1)} ${units[exponent]}`;
}

export function formatDate(value) {
  if (!value) return '';
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return value;
  return new Intl.DateTimeFormat(undefined, {
    year: 'numeric',
    month: 'short',
    day: 'numeric',
  }).format(date);
}

export function formatDateTime(value) {
  if (!value) return '';
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return value;
  return new Intl.DateTimeFormat(undefined, {
    year: 'numeric',
    month: 'short',
    day: 'numeric',
    hour: '2-digit',
    minute: '2-digit',
  }).format(date);
}

export function yearOf(value) {
  if (!value) return '';
  const match = value.match(/\d{4}/);
  return match ? match[0] : '';
}

export function typeLabel(value) {
  if (!value) return 'Other';
  return value.charAt(0).toUpperCase() + value.slice(1);
}

/**
 * Friendly name for a cover/photo source key from the cover metadata row.
 * Unknown keys pass through unchanged so new providers degrade gracefully.
 */
export function coverSourceText(source) {
  switch (source) {
    case 'coverartarchive':
      return 'Cover Art Archive';
    case 'deezer':
      return 'Deezer';
    case 'itunes':
      return 'iTunes';
    case 'wikimedia':
      return 'Wikimedia Commons';
    case 'upload':
      return 'Uploaded';
    default:
      return source || '';
  }
}

/**
 * Hero badge text for a cover source: "Uploaded" for manual uploads,
 * "From <provider>" otherwise. Empty source means no badge.
 */
export function coverSourceBadge(source) {
  if (!source) return '';
  if (source === 'upload') return 'Uploaded';
  return `From ${coverSourceText(source)}`;
}

export function plural(count, singular, pluralForm) {
  return `${count} ${count === 1 ? singular : (pluralForm ?? `${singular}s`)}`;
}

// Friendly names for MusicBrainz URL relationship types. Anything not
// listed falls back to the prettified type string, so new relation types
// still render something readable.
const EXTERNAL_LINK_LABELS = {
  'official homepage': 'Official homepage',
  discogs: 'Discogs',
  wikipedia: 'Wikipedia',
  wikidata: 'Wikidata',
  allmusic: 'AllMusic',
  bandcamp: 'Bandcamp',
  'amazon asin': 'Amazon',
  'amazon music': 'Amazon Music',
  'discography entry': 'Discography entry',
  'other databases': 'Other database',
  'social network': 'Social network',
  streaming: 'Streaming',
  'purchase for download': 'Buy digital',
  'purchase for mail-order': 'Buy physical',
  'download for free': 'Free download',
  'free streaming': 'Free streaming',
  'youtube music': 'YouTube Music',
  'last.fm': 'Last.fm',
  imdb: 'IMDb',
  bandsintown: 'Bandsintown',
  songkick: 'Songkick',
  secondhandsongs: 'SecondHandSongs',
  setlistfm: 'Setlist.fm',
  myspace: 'Myspace',
  'bbc music page': 'BBC Music',
};

// Service icons matched by link hostname rather than the MusicBrainz
// relation type, so e.g. a `free streaming` relation pointing at Spotify
// renders as Spotify. Hosts match exactly or as sub-domains
// (`open.spotify.com`, `artist.bandcamp.com`); unknown hosts keep the
// text-only relation label. `icon: null` upgrades the label without an
// icon (no usable asset exists); `rank` orders artist-page links.
const EXTERNAL_SERVICE_ICONS = [
  { hosts: ['spotify.com'], label: 'Spotify', icon: '/icons/spotify.svg', rank: 20 },
  { hosts: ['deezer.com'], label: 'Deezer', icon: '/icons/deezer.svg', rank: 20 },
  { hosts: ['music.apple.com'], label: 'Apple Music', icon: '/icons/applemusic.svg', rank: 20 },
  { hosts: ['itunes.apple.com'], label: 'iTunes', icon: '/icons/itunes.svg', rank: 20 },
  { hosts: ['tidal.com'], label: 'Tidal', icon: '/icons/tidal.svg', rank: 20 },
  { hosts: ['qobuz.com'], label: 'Qobuz', icon: '/icons/qobuz.svg', rank: 20 },
  {
    hosts: [
      'music.amazon.com',
      'music.amazon.co.uk',
      'music.amazon.de',
      'music.amazon.fr',
      'music.amazon.co.jp',
      'music.amazon.com.au',
      'music.amazon.ca',
      'music.amazon.es',
      'music.amazon.it',
    ],
    label: 'Amazon Music',
    icon: null,
    rank: 20,
  },
  { hosts: ['music.youtube.com'], label: 'YouTube Music', icon: '/icons/youtubemusic.svg', rank: 8 },
  { hosts: ['youtube.com', 'youtu.be'], label: 'YouTube', icon: '/icons/youtube.svg', rank: 7 },
  { hosts: ['soundcloud.com'], label: 'SoundCloud', icon: '/icons/soundcloud.svg', rank: 6 },
  { hosts: ['bandcamp.com'], label: 'Bandcamp', icon: '/icons/bandcamp.svg', rank: 5 },
  { hosts: ['discogs.com'], label: 'Discogs', icon: '/icons/discogs.svg', rank: 3 },
  { hosts: ['wikipedia.org'], label: 'Wikipedia', icon: '/icons/wikipedia.svg', rank: 1 },
  { hosts: ['wikidata.org'], label: 'Wikidata', icon: '/icons/wikidata.svg', rank: 2 },
  { hosts: ['x.com', 'twitter.com'], label: 'X', icon: '/icons/x.svg', rank: 30 },
  { hosts: ['instagram.com'], label: 'Instagram', icon: '/icons/instagram.svg', rank: 30 },
  { hosts: ['facebook.com', 'fb.com'], label: 'Facebook', icon: '/icons/facebook.svg', rank: 30 },
  { hosts: ['tiktok.com'], label: 'TikTok', icon: '/icons/tiktok.svg', rank: 30 },
  { hosts: ['threads.com', 'threads.net'], label: 'Threads', icon: '/icons/threads.svg', rank: 30 },
  { hosts: ['bsky.app'], label: 'Bluesky', icon: '/icons/bluesky.svg', rank: 30 },
  {
    // Best effort: self-hosted instances can't be enumerated, so only the
    // largest ones match; the rest fall back to the "Social network" label.
    hosts: [
      'mastodon.social',
      'mstdn.social',
      'mas.to',
      'fosstodon.org',
      'mastodon.online',
      'universeodon.com',
      'mstdn.jp',
      'pawoo.net',
      'mastodon.world',
      'infosec.exchange',
      'techhub.social',
      'mastodon.art',
    ],
    label: 'Mastodon',
    icon: '/icons/mastodon.svg',
    rank: 30,
  },
  { hosts: ['last.fm', 'lastfm.com'], label: 'Last.fm', icon: '/icons/lastdotfm.svg', rank: 9 },
  { hosts: ['imdb.com'], label: 'IMDb', icon: '/icons/imdb.svg', rank: 10 },
  { hosts: ['songkick.com'], label: 'Songkick', icon: '/icons/songkick.svg', rank: 41 },
  { hosts: ['bandsintown.com'], label: 'Bandsintown', icon: '/icons/bandsintown.svg', rank: 40 },
];

function externalServiceFor(rawUrl) {
  let host = '';
  try {
    host = new URL(rawUrl).hostname.toLowerCase();
  } catch {
    return null;
  }
  if (!host) return null;
  for (const service of EXTERNAL_SERVICE_ICONS) {
    if (
      service.hosts.some(
        (suffix) => host === suffix || host.endsWith(`.${suffix}`),
      )
    ) {
      return service;
    }
  }
  return null;
}

function externalTypeLabel(type) {
  const key = (type ?? '').trim().toLowerCase();
  if (EXTERNAL_LINK_LABELS[key]) return EXTERNAL_LINK_LABELS[key];
  if (!key) return 'Link';
  return key.charAt(0).toUpperCase() + key.slice(1);
}

// Describes how one stored external link renders: a host match overrides
// the relation-type label (and may add an icon); otherwise the label comes
// from the relation type. `rank` is the artist-page order, or null when the
// link is not curated for artist pages. `group` dedupes repeats.
export function externalLinkMeta(href, type) {
  const service = externalServiceFor(href);
  if (service) {
    return {
      label: service.label,
      icon: service.icon,
      rank: service.rank,
      group: `service:${service.label}`,
    };
  }
  return {
    label: externalTypeLabel(type),
    icon: null,
    rank: ARTIST_LINK_RANK[(type ?? '').trim().toLowerCase()] ?? null,
    group: `type:${(type ?? '').trim().toLowerCase() || 'link'}`,
  };
}

// Artist pages show a curated subset of URL relationships: the reference
// and profile links below, plus one link per matched streaming/social
// service. Bulk relations (other databases, purchases, lyrics, images,
// fanpages, …) stay hidden.
const ARTIST_LINK_RANK = {
  'official homepage': 0,
  wikipedia: 1,
  wikidata: 2,
  discogs: 3,
  allmusic: 4,
  bandcamp: 5,
  soundcloud: 6,
  youtube: 7,
  'youtube music': 8,
  'last.fm': 9,
  imdb: 10,
  bandsintown: 40,
  songkick: 41,
  setlistfm: 42,
};

// Filters stored artist links down to the curated set, deduped by service
// or relation type and ordered for the hero row. Non-http(s) targets are
// never rendered.
export function curateArtistLinks(entries) {
  const kept = [];
  const seen = new Set();
  for (const entry of entries ?? []) {
    const href = (entry?.url ?? '').trim();
    if (!entry || !/^https?:\/\//i.test(href)) continue;
    const meta = externalLinkMeta(href, entry.type);
    if (meta.rank == null || seen.has(meta.group)) continue;
    seen.add(meta.group);
    kept.push({ href, label: meta.label, icon: meta.icon, rank: meta.rank });
  }
  kept.sort((a, b) => a.rank - b.rank || a.label.localeCompare(b.label));
  return kept;
}
