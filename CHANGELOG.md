# Changelog

All notable changes to Coda are documented here. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/); versions follow
[Semantic Versioning](https://semver.org). Coda is `0.x`: breaking
changes are expected between releases, so read the **Breaking** notes
before upgrading and back up your database (see
[docs/guide.md](docs/guide.md#backup-and-restore)).

## [Unreleased]

### Fixed

- MusicBrainz responses that claim tracks on a medium but send none
  (intermittent degraded answers) no longer save silently trackless
  releases: single-release fetches retry and fall back to
  browse-by-group, failing with `502` when still incomplete, and
  discography imports refetch such releases (warning and saving
  trackless only when every refetch fails).

## [0.9.0] - 2026-12-31

### Added

- Release-group pages gained a **Refresh group…** button that
  re-fetches the group's saved release from MusicBrainz and upserts
  its metadata and tracklist — the per-group counterpart of the
  artist discography refresh, without re-importing the whole
  discography.

## [0.8.6] - 2026-12-31

### Fixed

- In a release group's Link file dialog, filtering the unlinked
  files down to a single result now autoselects it, and pressing
  Enter in the search field links it without clicking first.

## [0.8.5] - 2026-12-28

### Fixed

- Cover downloads now only target authorized provider hosts
  (Cover Art Archive/archive.org, Deezer, iTunes, and Wikimedia
  CDNs), and the fetcher's dialer rejects private, loopback, and
  link-local addresses, closing an SSRF path where a poisoned cover
  URL could make the server request internal addresses. Operator-
  pasted cover URLs still work, subject to the same dial-time
  filtering.

## [0.8.4] - 2026-12-28

### Fixed

- Release-group cards now show completeness as a categorical progress
  bar with a matching colored counts line — green only at 100% linked,
  orange while partial, red at zero — instead of a dot whose
  interpolated color turned green well before completion on the artist
  page. Cards in a grid row now share one height, with the counts and
  bar pinned to the card bottom, and covers are larger with fewer
  cards per row.

## [0.8.3] - 2026-12-27

### Changed

- Web UI cleanup: removed eyebrow labels, boxed metadata chips, colored
  edge bars, and duplicate stat cards (plain text tags and the existing
  detail rows now carry that information); trimmed explanatory sublabels
  from dialogs and settings fields (hidden constraints still surface as
  inline errors); dropped decorative motion (page entrance and shared
  cover transitions, card hover scaling) while keeping functional
  feedback. The artist page release-group filter now also round-trips
  through the `?q=` URL parameter like the other list filters.

## [0.8.2] - 2026-12-23

### Changed

- Artist cards on the artists page no longer show the MusicBrainz
  disambiguation subtitle under the artist name; each card now shows just
  the name, the linked/total song count, and the progress bar. Filtering
  by disambiguation on the page still works.

## [0.8.1] - 2026-12-22

### Changed

- Library paths now fold accented letters to their base letters in every
  segment (`Sofía Cámara` → `Sofia_Camara`, `Canción` → `Cancion`,
  `01_El_Niño.mp3` → `01_El_Nino.mp3`), so folder and file names stay plain
  for tools that struggle with `ñ`/accents. Tags are untouched and keep the
  real spelling; letters without a decomposition (`ß`, `ø`) and non-Latin
  scripts are kept as-is. Names differing only by accents now share a
  folder, and a destination collision still refuses without overwriting.
- Linked files already sitting in accented (or otherwise unsanitized)
  folders move to their canonical folded path on the next scan — move plus
  tag rewrite, with emptied legacy album/artist folders removed — instead
  of waiting for a manual Refresh tags. Back up before upgrading, expect
  one rewrite of every affected file on the first scan (raise
  `scan_timeout` on very large libraries), and rescan Navidrome afterwards
  so it drops the old paths.
- The same scan also normalizes unlinked files in place (structure kept,
  names folded, database path updated), so files Coda cannot auto-link yet
  no longer keep accented folders. Only tracked audio files move;
  sidecars stay put.

## [0.8.0] - 2026-12-22

### Changed

- Artist cards now show the linked/total progress bar on its own row below
  the track count instead of beside it.
- On the artist page, the overall linked-tracks bar and each release-group
  card's completeness bar/dot now interpolate from red to green by linked
  percentage, with the special red/green palette colors at exactly 0%
  (no songs linked) and 100% (all songs linked).
- Incomplete release-group cards (no linked songs) no longer render at
  reduced opacity/desaturation; they stay at full strength like partial
  and complete cards. Skipped groups keep their dimmed gray treatment.
- Release-group cards scale up subtly on hover (and dip slightly when
  pressed), except under reduced-motion preferences.

### Fixed

- Linked files no longer split one artist across folders when releases
  credit variant spellings (e.g. "Anuel AA" vs "Anuel"): the artist folder
  now uses the canonical MusicBrainz artist name instead of the per-release
  credited name (tags still carry the full credit). Files already linked
  into a credited-name folder move on the next Refresh tags for their
  release-group/artist; unlinked files are untouched as before.

## [0.7.0] - 2026-12-21

### Changed

- Cover and artist-photo fetches now query every provider concurrently
  (one goroutine per provider) and choose the art in preference order —
  Cover Art Archive → Deezer → iTunes for releases, Deezer → iTunes →
  Wikimedia for artist photos — once all providers have answered, instead
  of stopping at the first hit. Each provider is bounded by a new 10s
  per-provider timeout (capped by the existing 20s overall fetch
  deadline), so a slow provider now fails without holding the fetch open:
  a cache miss can take as long as its slowest provider, up to those
  timeouts, and every fetch now calls all providers.

### Fixed

- Artist photos can reach Deezer again: the Deezer artist search rejects
  the `artist:"…"` field operator Coda sent (it returned zero results
  even for exact names), so the fetcher now sends the plain artist name
  (exact-name verification of the hits is unchanged). Deezer placeholder
  detection also no longer treats the `-000000-80-0-0` CDN suffix as a
  blank image — real Deezer pictures carry it too; only the empty hash
  segment (`…/artist//…`) marks the blank placeholder. The iTunes artist
  search window widens from 5 to 25 results so a solo album is not
  crowded out by collaboration entries. Artists such as Bad Bunny, which
  previously fell through to a Wikimedia photo, now get the preferred
  Deezer photo on the next cover refresh (cached art is unchanged until
  refreshed).

## [0.6.7] - 2026-12-20

### Added

- Deleting an unlinked file now removes its folder when the delete
  leaves it empty. Folders still holding anything else (another file,
  a sidecar, a subfolder) are kept, grandparents are never climbed,
  and the library root itself is never removed. Link moves are
  unaffected and still leave source folders behind.

## [0.6.6] - 2026-12-20

### Added

- The Artists page gains a completeness filter (Complete / Partial /
  Missing), a sort selector (name, MusicBrainz sort name, most tracks,
  most linked, largest on disk, least complete) and a Reset filters
  button. The full filtered list always renders — no pagination.

### Fixed

- Typed searches on the Artists, Release groups, Unlinked, All files
  and Permanently deleted pages are now kept only for the tab session
  (session storage) instead of local storage, so a stale query no
  longer greets a fresh visit; sort/type/per-page choices are still
  remembered across visits.

## [0.6.5] - 2026-12-20

### Added

- The artist page hero now shows the total on-disk size of the artist's
  linked files next to the track count, like the release-group page.
  The size counts primary, non-skipped release groups under active
  roots and is exposed as `stats.size_bytes` with
  `include=track_stats`.

### Fixed

- Actions no longer blank the page while they reload: linking,
  switching, skipping, tag refreshes and file changes on the artist,
  release-group and file pages now keep the current content on screen
  until fresh data arrives (a failed reload keeps the last good page
  and reports via toast). The release-groups list likewise keeps its
  grid during filter/sort/paging instead of flashing skeletons, and
  the artists Refresh button reuses the quiet reload.

## [0.6.4] - 2026-12-19

### Changed

- The release-group on-disk size now renders its value in the same strong
  style as the release date and track count.

### Fixed

- Fixed a shutdown hang: when the HTTP server failed to start (for example
  the port was already in use), Coda logged the error but never exited,
  leaking its background workers. Shutdown now cancels the workers on
  every path and force-exits if they do not stop within the grace period.
  Background work is also more responsive to cancellation throughout:
  tag reads/writes, file copies, cover fetches, and per-file/per-release
  locks now honor context cancellation instead of waiting unboundedly,
  and the lock registries no longer grow with every file/release ever
  touched.

## [0.6.3] - 2026-12-18

### Changed

- On the Unlinked page, clicking anywhere on a file card now opens the
  file popup (the action buttons keep their own behavior).

## [0.6.2] - 2026-12-18

### Changed

- The release-group page hero now shows the total on-disk size of the
  release's linked files next to the track count.

### Fixed

- Dialogs (such as the delete confirmation) no longer overflow when the
  file name or path is very long; the text wraps inside the panel.

## [0.6.1] - 2026-12-18

### Changed

- Destructive actions (unlink, delete, cached-cover/photo removal) now ask
  through custom confirmation dialogs instead of native browser confirms.
  The file popup shows Unlink only (plus Refresh tags) for linked files —
  the disabled Delete button is gone; Delete appears only for unlinked
  files.
- The Link file dialog on a release group now shows the release-group
  cover, the track's artists, and its disc/track numbers at the top.

## [0.6.0] - 2026-12-18

### Changed

- The web UI now follows the OpenCode site style: a dark neutral grey
  scale, square corners, mono headings/labels with system sans body text,
  and a fixed left sidebar (library nav with counts, library search,
  health, and Rescan) that collapses to a top bar with a menu sheet on
  narrow screens. The main column is fluid full-width beside the sidebar.
  The file popup drops its separate MusicBrainz button and its duplicated
  path line, linking the Recording MBID in the detail table instead.

### Fixed

- The file popup's info column aligns to the top of the hero instead of
  stretching to the cover's height.

## [0.5.0] - 2026-12-18

### Added

- The file popup shows audio quality in its detail table: a Quality row
  (`FLAC · 1,100 kbps`, `MP3 · 256 kbps`) plus bitrate, sample rate,
  channels, bit depth, and duration rows. Quality is read from TagLib's
  audio properties during scans and persisted per file (migration
  `0019`); the first scan after upgrading re-reads each file once to
  backfill it.

## [0.4.1] - 2026-12-18

### Added

- File details now open in a popup instead of navigating away: clicking a
  file card on All files (the whole card is the button, now led by the
  release-group cover — or a disc placeholder for unlinked files) shows
  the cover, link/track info, stats, detail table, and Refresh tags /
  Unlink / Delete actions in a dialog. The same dialog opens from
  Unlinked filenames and from files on the release-group page; the
  standalone file page remains for direct links.

## [0.4.0] - 2026-12-18

### Added

- Settings page (Settings tab, `GET`/`PUT /api/v1/settings`): edit
  `config.yaml` values from the UI instead of by hand. Saves are validated
  with the startup rules and written atomically with comments preserved;
  roots, allowed hosts, scan timeout, and auto-link workers apply live
  (a roots change queues a scan), while host/port are saved as
  restart-required. Keys overridden by `CODA_*` environment variables are
  shown with their effective values and a warning.
- First-run setup wizard (`/setup`, `GET /api/v1/fs/browse`): a fresh
  install (no roots, empty library) opens the wizard on first visit. Pick
  music folders by browsing the server machine's directory tree
  (bookmarks, up-navigation; symlinked and hidden folders skipped),
  optionally adjust host/port/allowed hosts/scan settings, and finish —
  settings save through the settings endpoint and the first scan queues
  itself. “Skip for now” dismisses it for the browser session; Settings
  relaunches it via **Run setup wizard**.
- List filters now persist per page in browser local storage: the Release
  groups, Unlinked, All files, and Permanently deleted pages restore
  their search, type, sort, per-page size, and page position on revisit
  (URL parameters still win per-field for shared links). Each toolbar
  gains a **Reset filters** button that clears the saved view to defaults.

## [0.3.6] - 2026-12-16

### Added

- Editor support for `config.yaml`: a JSON Schema
  (`config.schema.json`) referenced from the first-run config, which is
  now generated commented with per-key guidance. Editors with
  yaml-language-server validate the file and offer completions; Coda's
  own startup validation remains authoritative.
- Unprivileged `--user-install` installer mode (binary in `~/.local/bin`,
  `systemctl --user` unit, XDG state dir) alongside the system install,
  plus `--group` for supplementary library-group access and `--start`
  to opt into starting the service during installation.

### Changed

- **Breaking:** config decoding is strict — an unknown key (a typo like
  `prt:`) now fails startup naming the field instead of being silently
  ignored. Remove or fix unknown keys in `config.yaml`.
- **Breaking:** installer overhaul. Debian and Debian-based distros with
  systemd only (OpenRC and other distros now get the binary-only mode);
  run via `curl … | sudo bash`. The service is enabled but not started
  until roots are configured, upgrades swap the binary atomically and
  roll back on a failed health check, and roots/port now live in the
  config file (`/etc/coda/config.yaml` for system installs, migrated
  automatically on upgrade) instead of unit env vars.
- **Breaking:** installer flags `--version`, `--data-dir`, and
  `--no-service` are removed (always installs the latest release — pin
  via the manual binary install; the binary-only flag is now
  `--no-systemd`).
- **Breaking:** documentation consolidated from seven files into
  `docs/guide.md` and `docs/api.md`, with architecture notes in
  `CONTRIBUTING.md`. Old deep links into the removed files no longer
  resolve.

## [0.3.5] - 2026-12-14

### Changed

- Faster scans and browsing, with no behavior or API changes:
  settled rescans now only touch `scanned_at` for unchanged files instead
  of rewriting every row; tag reads and writes reuse pooled TagLib WASM
  instances instead of instantiating one per file (~3× faster reads, far
  fewer allocations); file and artist list sorting/searching use new
  folded-text indexes (migration `0018`, applied automatically with the
  usual pre-migration backup snapshot) so paged lists no longer
  sort/scan the whole table per request; multiple library roots are
  walked in parallel (up to 4 at a time); and link suggestions plus
  diacritic-insensitive search are faster on large libraries through
  memoized text folding.

## [0.3.4] - 2026-12-09

### Added

- External links on the artist page: the hero links row lists the
  artist's curated MusicBrainz URL relationships (official homepage,
  Wikipedia, Discogs, AllMusic, Bandcamp, YouTube, Last.fm, IMDb, one link
  per streaming/social service, …) next to the MusicBrainz link. Links to
  known services render with the brand-coloured service icon and name,
  matched by link hostname. Artist responses carry a `urls` array of
  `{type, url}` (omitted from lists) stored at add time and refreshed —
  along with the artist's name fields — on every discography import;
  artists added earlier gain links on the next refresh.
- External links in the release-group hero: the hero links row lists the
  saved release's MusicBrainz URL relationships (Discogs, AllMusic, official
  homepage, streaming, …) as outbound links next to two MusicBrainz links —
  "Release group" for the group and "Release" for the saved edition.
  Links to known services (Spotify, Deezer, Apple Music, Tidal, Qobuz,
  YouTube, Bandcamp, …) render with the brand-coloured service icon and name,
  matched by link hostname. The Release card is gone: the release date moved
  into the hero facts row. Release responses carry a `urls` array of
  `{type, url}` stored at import/switch time; releases imported earlier
  gain links on the next discography refresh or release switch.
- Delete an unlinked file from its details page: **Delete file**
  (`DELETE /api/v1/files/:id`) permanently removes the audio file from disk
  and drops its database row. Linked files are refused with `409` and must be
  unlinked first; the button stays disabled until then.
- Add a single release group by MBID from the Artists home: **Add release
  group** (`POST /api/v1/release-groups`) stores that group with its
  earliest release — the earliest official edition, or the earliest edition
  of any status when there is no official one. Any primary type and any
  status is accepted. The group's artist must already be in the library.
- Switch-release dialog lists the group's official editions: the
  release-group page offers every switchable release from MusicBrainz
  (`GET /api/v1/release-groups/:id/releases`, oldest first with disambiguation,
  date, country, format, and track count) in a searchable picker that marks the
  current release (preselected on open), with the paste-an-MBID field kept as a collapsed fallback.
  Each row shows its 2-letter country tile, its MBID, and a MusicBrainz link.
- Use the release tagged on an unlinked file: the Unlinked page offers
  **Use tagged release** (`POST /api/v1/files/:id/switch-release`) when the
  file carries both `MUSICBRAINZ_RELEASEGROUPID` and `MUSICBRAINZ_ALBUMID`.
  It replaces the group's saved release with that edition — any status, not
  only official — and refuses when the saved release still has linked files,
  so no existing link is remapped or unlinked. The confirmation dialog links
  to the release group and the tagged MusicBrainz release. The file itself
  stays unlinked. File responses now expose the stored
  `mb_release_group_id` and `mb_release_id` tag evidence; the first scan
  after upgrading re-reads unlinked files once to fill them.
- Rescan just the unlinked files from the Unlinked page: the new
  **Rescan unlinked** button (`POST /api/v1/scan/unlinked`,
  `GET /api/v1/scan/unlinked/status`) re-reads changed tags for files without
  a track link and retries auto-linking, without walking the library roots.
  Settled files skip the tag parse and the button shows live progress
  (`Rescanning… 320/1200`, then `Linking…`).
  Useful after tagging files outside Coda; new or moved files still need a
  normal rescan, and missing paths are reported but left for that scan to
  prune.
- Scan auto-link parallelism: `autolink_workers` (`CODA_AUTOLINK_WORKERS`,
  default `2`, 1–8) sets how many files the auto-link pass links at once.
  Per-file and per-destination locks still serialize colliding links, and
  the single SQLite connection still serializes the short DB queries while
  the slow filesystem copies and TagLib rewrites overlap. Shown in
  `coda --check-config`.
- Refresh tags for a whole release group: the release-group page offers
  **Refresh tags…** (`POST /api/v1/release-groups/:id/refresh-tags`,
  `202` with `{"release_id", "files"}`), which queues one background task
  that rewrites tags, re-embeds the cached cover, and moves every file
  linked to the saved release — the same work as the per-file refresh.
  Repeat presses coalesce while queued and the pending rewrite survives a
  restart; groups with no linked files queue nothing.
- Weekly discography refresh: every Friday at 03:00 server-local time Coda
  queues one import per library artist, so new releases land overnight
  through the existing serial import pipeline (MusicBrainz rate limit
  respected, per-artist progress at `GET /api/v1/artists/:id/import`).
- Release groups page: **Release groups** in the navbar lists every group,
  most recently added first (`GET /api/v1/release-groups?sort=created&order=desc&include=release`,
  searchable by title/artist, filterable by type, 25/50/100 per page,
  deep-linkable). Groups store a `created_at` timestamp on first insert;
  re-imports and release switches never change it, and existing rows are
  backfilled with the migration time (used for ordering only).
- Artist photos fall back to iTunes: the photo fetcher tries Deezer, then
  the iTunes Search API, then Wikimedia Commons, so artists missing from
  Deezer still get a photo without a manual upload. The hero source badge
  reports the new `itunes` source via `GET /artists/:id/cover/meta`.
- Skip or restore release groups without deleting them: the artist page
  offers a per-group toggle (`PATCH /api/v1/release-groups/:id/active`)
  that excludes the group from linked/total track counts while keeping
  its rows and links. Skipped groups render gray under a Skipped bucket
  and restore with one press.
- Search inputs have a clear button: the topbar search, release-group
  filters, and picker searches show an × that empties the field and
  restores the full list.

### Changed

- The unlinked-files page is paginated server-side (`limit`/`offset`/`q`
  on `GET /files?unlink=1`, 25/50/100 per page, deep-linkable like All
  files) instead of loading every unlinked file up front. The Formats
  stat card and format filter were removed with the client-side list.
- Linking writes tags and the front cover in a single atomic temp-copy +
  rename per file instead of one rewrite for tags and another for the
  cover: half the full-file copies, fsyncs, and ownership-preservation
  chowns on slow (network) filesystems, and one `preserve ownership`
  warning per file instead of two where chown is denied (e.g. squashed
  NFS). Tag+cover application is atomic together; rollback semantics are
  unchanged.
- Tag refreshes and cover embed/clear tasks rewrite their files in
  parallel with the scan auto-link worker pool (`autolink_workers`,
  default 2, `1` is serial): each queued release fans out over its files
  and the queue advances only when every started file finished. The
  release cover resolves once per task and is shared by every worker, so
  memory stays bounded by the worker count. Progress reporting stays
  monotonic and logs/stats fold in file order, matching a serial run.

### Fixed

- Import-time RAM spikes are bounded: the artwork fetcher runs at most 3
  provider chains at once (down from 8), oversized bodies fail fast on a
  declared `Content-Length` and large/unknown-length downloads serialize so
  several 15MB originals never buffer together, decode buffers are pre-sized
  and large covers scale straight onto the 1200px canvas (no full-size
  intermediate) with the decode cap lowered 20MP to 12MP, scan tag reads run
  across 2 WASM workers (down from 4), prefetch dedupe is O(1), and the Go
  heap has a 512MiB soft cap. Debug logs now show in-flight fetches, bytes
  downloaded, and normalized sizes (`CODA_DEBUG=1`).
- Discography imports stream one MusicBrainz page at a time (one
  transaction per page) instead of retaining the whole discography in
  memory, so large discographies stay memory-flat. Earlier pages stay
  saved when a later page fails; the next refresh fills the gap.
- Cover and artist-photo prefetch runs through the serial task queue at
  low priority (one short task per release plus the artist photo) instead
  of detached per-artist worker pools, so imports and scans always jump
  ahead and only one fetch runs at a time. Prefetch tasks are best-effort
  and never persisted; lazy cover `GET`s backfill gaps after a restart.
- Artwork decoding is serialized process-wide and capped at 12MP (down from
  20MP), and CAA is asked for the 1200px thumbnail first (falling back to the
  original), so concurrent large covers can no longer stack hundreds of
  megabytes of transient decode memory. Large covers scale directly onto the
  target-size canvas instead of allocating a full-size intermediate.
- Accepting a link suggestion now highlights the suggested track: the track
  is preselected before the track step renders, so the row shows selected
  and **Link file** is ready without re-picking.
- Punctuation-only track titles link instead of failing with `INTERNAL_ERROR`: a name that sanitizes away entirely (e.g. `?`) falls back to `_` in the filename while tags keep the real title.
- Tag-refresh runs no longer spin the **Refresh tags** button over an empty
  queue: a relink that exceeds its 10-minute bound now ends its runs as
  failed (with the timeout in the status) instead of leaving them
  `queued`/`running` forever, and refreshes with nothing to do no longer
  leave a queued placeholder behind. The button also releases on `idle`
  (e.g. after a restart mid-run) instead of polling to the cap.
- **Refresh tags** stays clickable when a release or artist has no linked
  files: instead of rendering faded/disabled (easily mistaken for a stuck
  busy state), pressing it answers "No linked files to refresh." with
  nothing queued.
- MP3 `TXXX` frames carrying MusicBrainz IDs are written UTF-8-encoded so
  TagLib reads them back on re-scan (previously they came back unreadable,
  breaking stored tag evidence for linked MP3s).

## [0.3.3] - 2026-11-28

### Added

- Cover and artist-photo images are normalized on save: every provider
  image, URL import, and file upload is downscaled to 1200px on the longest
  side (never upscaled), flattened onto white, and stored as JPEG quality
  85. The cache holds one small JPEG per release/artist instead of the
  multi-MB provider original, and the same compact bytes are embedded as
  the front cover of linked files. A `GET` that lazily fetches provider art
  for an already-linked release now queues the background re-embed, so the
  new cover reaches the audio files without a manual refresh.

### Changed

- Cover and artist-photo failure logs now include the real cause chain
  instead of only the client-safe message. Failed provider chains log
  every provider attempted and its outcome, HTTP error lines name the
  release/artist from the request path, stale-file recovery records what
  was dropped, and explicit refreshes/uploads/deletes log completion.
  Normal `404` cover misses now log only at debug level.

## [0.3.2] - 2026-11-28

### Changed

- Cover and artist-photo responses stream the cached file from disk
  (`http.ServeContent`) instead of loading it into memory, with
  `Accept-Ranges: bytes` and `206 Partial Content` support for `Range`
  requests.
- Faster covers and scans for large libraries: cover endpoints serve from
  one cached-row lookup instead of loading the full release (tracks,
  group, credits) per image request, and scan tag reads parse across 4
  workers per 500-file chunk — still aggregated in walk order, so logs
  match a serial run.

### Fixed

- Release counts and track file lists hide files under inactive (removed)
  roots, matching the file lists: removing a root from config no longer
  leaves its files visible on release pages.

## [0.3.1] - 2026-11-28

### Added

- Cover and artist-photo uploads accept an image URL as well as a file:
  `POST /releases/:id/cover/url` and `POST /artists/:id/cover/url` take
  `{"url": "https://…"}` and fetch the image server-side (direct `http(s)`
  link, JPEG/PNG/WebP, max 15MB; the fetched link is recorded as
  `source_url`). The upload button on the artist and release-group pages
  now opens a dialog with both choices: choose a file, or paste a URL.

## [0.3.0] - 2026-11-27

### Breaking

- Requests whose `Host` header is not allowlisted now answer `421
  INVALID_HOST`: configure `allowed_hosts` (`CODA_ALLOWED_HOSTS`) when
  serving behind a reverse proxy, and see `operations.md`
  (421 troubleshooting).
- `POST /artists` for an artist already in the library now returns `200`
  with the existing artist instead of `304`, which clients treat as a
  cache response.

### Security

- HTTP hardening: `ReadTimeout`/`WriteTimeout` 90s, `IdleTimeout` 120s,
  `MaxHeaderBytes` 64 KiB, JSON API bodies capped at 1 MiB (`413
  PAYLOAD_TOO_LARGE`; cover uploads keep their 15 MiB limit), and
  `X-Content-Type-Options: nosniff`, `Referrer-Policy: no-referrer` plus a
  same-origin `Content-Security-Policy` on every response. The Host header
  is allowlisted (localhost, IP literals, configured `host`, and new
  `allowed_hosts` / `CODA_ALLOWED_HOSTS`); anything else answers `421
  INVALID_HOST`. See `configuration.md` (host allowlist),
  `api.md` (limits, headers), and `operations.md` (421 troubleshooting).

### Fixed

- Tag rewrites keep the original file owner: the atomic temp-copy write
  now copies the source uid/gid onto the replacement (Unix; Windows keeps
  the process owner) alongside the permission bits, so linking, unlinking,
  and cover updates no longer silently hand files to the Coda user when it
  runs as root or as a different user than the library owner. The
  copy-fallback library move (cross-device or no-hard-link filesystems;
  same-filesystem moves keep the inode and were never affected) preserves
  ownership the same way. A chown the process is not permitted to make
  only warns and the write or move still commits.
- Library moves are non-overwriting and serialized: manual link, refresh,
  and scan auto-link share one pipeline that moves with no-replace
  semantics (hard link plus an `O_EXCL` copy fallback for filesystems
  without hard links and cross-device moves) before writing tags, holds a
  per-file lock across move, tag write, cover embed, and database link plus
  a per-destination lock, and rolls back without replacing anything. An
  occupied destination answers `409` with the source untouched; concurrent
  links to the same destination resolve to one success and one `409` with
  no lost file.
- Scan pruning no longer wipes links when a root is unreadable or suddenly
  empty: the walk reports per-root completeness, incomplete roots never
  prune, and empty-but-previously-populated roots keep their rows unless
  the scan is forced (`POST /api/v1/scan?force_prune=true`).
- Switching the saved release no longer drops all file links or fails later
  imports: discography refreshes keep the user-selected release, tracklists
  reconcile (removed tracks unlink, moved tracks keep links, duplicate
  positions skip) instead of aborting, and files whose recording plus
  disc/position match the new release stay linked with tags, cover, and
  paths rewritten by a background task.
- Cover refreshes are non-destructive and re-embed: fetching provider art
  again swaps the cache only on success (a failure or no-art miss keeps the
  existing upload or cached art), a successful release-cover refresh queues
  the same background re-embed into linked files that uploads use, and
  upload/delete/refresh serialize per release or artist so concurrent
  operations can't overwrite each other. Artist-photo refreshes follow the
  same fetch-before-swap rule.
- Link actions return the real error code instead of masking missing
  entities as 500: link, unlink, refresh, and suggestions on a missing
  file, an unknown track, or a file under a removed root answer `404
  NOT_FOUND`, while an occupied destination still answers `409`.
- Artist and release-group deletes are durable: `DELETE /artists/:id` and
  `DELETE /release-groups/:id` accept `?permanent=true`, which tombstones
  the MBID in a new `ignored` table so later discography imports skip it.
  Artist deletes keep groups shared with a surviving library artist so
  they still show in that artist's "appears in". Permanently deleted
  artists block `POST /artists` with `403` until allowed again, ignored
  collaborators never reactivate, and deleting an artist during an
  in-flight import cancels the import instead of resurrecting anything.
  Allowing a permanently deleted artist again reactivates a surviving
  soft-deleted row as a collaborator, so its page offers Add to library
  instead of 404ing when it is still credited on a shared release;
  membership still requires an explicit re-add.
- Scans ignore hidden files and directories (names starting with `.`),
  so a leftover `.coda-tag-*` tag-write temp copy from a crash can never
  be indexed or auto-linked; each scan also deletes `.coda-tag-*` files
  older than 24 hours (fresh ones are left alone for in-flight writes).
- Path and timestamp edge cases: path segments are capped at 100 bytes
  (UTF-8 safe) instead of 100 runes and Windows reserved device names
  (`CON`, `NUL`, `COM1`, …) are mangled, so multi-byte titles cannot hit
  `ENAMETOOLONG` and names are creatable on Windows; same-file destinations
  (e.g. a case-only difference on a case-insensitive filesystem) link in
  place instead of wrongly answering `409`; stored and API timestamps are
  RFC3339 UTC (migration `0011` normalizes legacy rows) so they parse in
  every browser; and the installer never creates or chowns `--roots`
  directories — they must already exist.
- Background work survives restarts: discography import lifecycles
  (queued/running/done/failed) and pending cover-embed, cover-clear, and
  release-relink jobs persist in the database and are re-enqueued at
  startup, so an interrupted import resumes instead of silently resetting
  to idle and a promised cover embed still reaches linked files. Shutdown
  waits for detached cover prefetch work before the database is closed.

### Changed

- Scans are incremental and batched: `local_files` stores tag evidence
  (`mb_track_id` + `tags_read_at`, migration `0010`) so a settled rescan
  skips tag parses (same size+mtime with evidence), failed reads retry
  next time, upserts are batched multi-row statements in streamed 500-file
  chunks, and the auto-link pass pages DB candidates instead of re-reading
  every file's tags. Newly imported tracks still auto-link files with
  unresolved MBIDs. The scan bound is configurable (`scan_timeout`,
  default `10m`, `CODA_SCAN_TIMEOUT` override) and per-phase timings
  (`walk_ms`, `sync_ms`, `tag_read_ms`, `autolink_ms`) plus `tag_reads` /
  `unchanged` counters are logged and exposed in `GET /scan/status`.
  See `configuration.md`, `api.md`, `architecture.md`, and `library.md`.
- Cover image responses use `Cache-Control: no-cache` with ETag
  revalidation instead of a 24h max-age, so uploads, refreshes, and
  removals show up without a hard reload; `fetched_at` carries
  millisecond precision so rapid updates never share an ETag.
- `POST /artists` for an artist already in the library now returns `200`
  with the existing artist (and queues a refresh) instead of `304`, which
  clients treat as a cache response; `201` is for newly created artists and
  `200` for promoted collaborators. `GET /files` keeps `mtime_ns` as a raw
  Unix-nanosecond integer for change detection — all other timestamps are
  documented as RFC3339 UTC. See `api.md`.
- The install script keeps the previous port, roots, data dir and service
  user when re-run; a passed flag overrides them.
- The outbound User-Agent contact is now the project URL instead of a
  personal email.

### Added

- Cover-art miss negative cache with backoff: when no provider has art for
  a release or artist, the miss is recorded (`release_cover_misses` /
  `artist_cover_misses`) and later cover `GET`s stay `404` without provider
  calls until the retry time (6h after the first miss, doubling up to 7
  days). Removal tombstones stay separate and always win, uploads and
  successful fetches clear the miss, explicit `POST …/cover/refresh`
  always fetches immediately, and prefetch skips known gaps. Provider work
  is bounded process-wide (8 concurrent cover fetches, 20s total deadline
  per fetch) and cache hits, miss hits, and provider fetches log at debug
  level.
- Cover and artist-photo uploads (`PUT /releases/:id/cover`,
  `PUT /artists/:id/cover`, plus hover-overlay "Upload cover"/"Upload
  photo" actions on the hero image in the web UI). Release uploads replace
  the cached art immediately and queue a background task that re-embeds it
  into the release's linked files.
- Cover and artist-photo removal (`DELETE /releases/:id/cover`,
  `DELETE /artists/:id/cover`, plus a hover-overlay remove action). The
  cached file is deleted and stays deleted until the next upload or
  refresh; removing a release cover also queues a background task that
  clears the embedded art from its linked files.
- Hero source badge: the web UI shows where cached art came from ("From
  Cover Art Archive", "Uploaded", …) via new `GET …/cover/meta` endpoints
  that read the cached metadata without fetching.
- Permanently deleted list (`GET /ignored`, `DELETE /ignored/:id`, plus a
  Permanently deleted navbar tab). Delete dialogs offer an unchecked
  Permanently delete checkbox; permanent deletes tombstone the MBID so
  refreshes and imports skip it until allowed again from the new page.
- Configurable listen address: `host` in `config.yaml` (or `CODA_HOST`),
  resolved with the port into the HTTP listen address (`coda
  --check-config` shows `host`/`listen`). Docker Compose now publishes on
  loopback by default via `CODA_BIND_ADDR` (`127.0.0.1`; set `0.0.0.0` to
  expose to a trusted LAN).
- User and contributor documentation under `docs/` (install,
  configuration, library, navidrome, api, operations, architecture), a
  CONTRIBUTING guide, a security policy, a code of conduct, and this
  changelog.
- Scan status and last-run diagnostics (`GET /api/v1/scan/status`):
  the scan lifecycle (`idle`/`queued`/`running`/`done`/`failed`) with
  timestamps, duration, sync/auto-link counters, and the last failure
  plus the first 50 failed paths. The last completed run persists, so it
  survives a restart; the Rescan button polls the endpoint and reports
  queued/running/done/failed instead of a one-shot toast.
- Link unlinked files from release-group track rows: each unlinked track
  row offers a file picker so the link happens in context, and linked
  tracks read as links to their file.
- Linked-track panel on the file page: linked files show their track
  context with a link back to the release group.
- Operational guardrails: single-instance lock (`coda.db.lock` next to the
  database — a second process on the same data dir exits immediately
  instead of scanning, moving, and tagging concurrently); automatic
  pre-migration backup (`coda.db.bak-<schema-version>` via `VACUUM INTO`
  before pending migrations, one per version, never overwritten — a failed
  snapshot aborts startup); cover cache GC on every scan and after the
  weekly inactive-artist sweep (orphaned, tombstoned, and stale-MIME files
  go away); and OpenRC log rotation (`/etc/logrotate.d/coda`, weekly,
  4 kept) from the installer. `coda --check-config` also prints the lock
  path. See `operations.md` and `architecture.md`.

## [0.2.0] - 2026-11-26

### Added

- POSIX install script for Linux (systemd and OpenRC; Debian/Ubuntu,
  Fedora/RHEL, openSUSE, Arch, Alpine, Void), installing the release
  binary as a verified, hardened service.
- Docker image hardening: non-root by default, read-only root
  filesystem, dropped capabilities, image healthcheck.

### Fixed

- Atomic tag writes: same-directory temp copy, fsync and rename, so a
  crash mid-write cannot corrupt an audio file; per-path mutexes
  serialize scan-time vs handler-time writes.
- Resilient scan sync: tags are read before the write transaction,
  unchanged files are skipped, unreadable files are logged instead of
  failing the scan, and link state survives re-scans.
- Error handling hardening across the store and server layers.

## [0.1.2] - 2026-11-25

### Fixed

- Docker image metadata outputs for the ghcr.io push.

## [0.1.1] - 2026-11-25

### Added

- Docker packaging (image, compose file), env-based configuration
  (`CODA_PORT`, `CODA_ROOTS`, `CODA_CONFIG`, `CODA_DB_PATH`), and
  automated release builds (`--version` flag, checksums, ghcr.io image).

## [0.1.0] - 2026-11-25

### Added

- First public release: library scan into SQLite, MusicBrainz-backed
  artist imports and discography caching, file linking with standard tag
  writes, cover art and artist photos, embedded web UI, background task
  queue and scheduler, release automation.

[0.3.5]: https://github.com/PPabloMunoz/coda/compare/v0.3.4...v0.3.5
[0.3.4]: https://github.com/PPabloMunoz/coda/compare/v0.3.3...v0.3.4
[0.3.3]: https://github.com/PPabloMunoz/coda/compare/v0.3.2...v0.3.3
[0.3.2]: https://github.com/PPabloMunoz/coda/compare/v0.3.1...v0.3.2
[0.3.1]: https://github.com/PPabloMunoz/coda/compare/v0.3.0...v0.3.1
[0.3.0]: https://github.com/PPabloMunoz/coda/compare/v0.2.0...v0.3.0
[0.2.0]: https://github.com/PPabloMunoz/coda/compare/v0.1.2...v0.2.0
[0.1.2]: https://github.com/PPabloMunoz/coda/compare/v0.1.1...v0.1.2
[0.1.1]: https://github.com/PPabloMunoz/coda/compare/v0.1.0...v0.1.1
[0.1.0]: https://github.com/PPabloMunoz/coda/releases/tag/v0.1.0
