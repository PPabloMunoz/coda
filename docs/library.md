# Library behaviour

What the scan does, how files are laid out, and exactly which tags Coda
writes. Scans, unlinking, and deleting artists or release groups never
delete an audio file; only the explicit file delete on an unlinked file does.

## Scanning

Coda scans your roots at startup, every 6 hours, and whenever you ask:

```sh
curl -X POST localhost:8687/api/v1/scan   # 202, runs in the background
```

Force a full clear after deleting every file in a root:

```sh
curl -X POST 'localhost:8687/api/v1/scan?force_prune=true'
```

A scan:

- Walks each root and records every supported audio file. Symlinks are
  never followed; files and folders behind a symlink are skipped. Hidden
  files and directories (names starting with `.`) are skipped too, so
  tag-write temp copies (`.coda-tag-*`), AppleDouble `._*` files, and
  trash stay out of the library. A root whose own name starts with `.`
  is still scanned. Point roots at real directories.
- Syncs the database by absolute path in streamed batches. Settled files
  (same size+mtime with stored tag evidence) skip the tag read entirely,
  so a rescan of an unchanged library parses nothing; only new, changed,
  or never-read files are parsed once to store their release-track MBID.
  Unchanged files keep their links. Rows for files that vanished from disk
  are pruned, and their links go with them. A file you moved outside Coda
  re-appears at its new path and, if its tags still carry the
  release-track MBID, is auto-linked again (including tracks imported
  since the last scan).
- Fails safe on missing or unreadable roots: a root whose walk did not
  complete never prunes, and a root whose complete walk suddenly yields
  zero files keeps its rows (with a warning in the logs) instead of
  wiping links for an unmounted drive, emptied mount point, or permission
  change. Deleting individual files still prunes those rows. Pass
  `?force_prune=true` when you really deleted everything and want the
  empty root cleared.
- Tolerates unreadable files: logged, counted in the scan stats, existing
  link preserved.
- Auto-links exactly-identifiable files: a file whose tags carry a
  MusicBrainz release-track ID that resolves to a known track gets the same
  treatment as a manual link — tags rewritten and cover embedded in one
  atomic rewrite, file moved to its canonical library path. Everything else
  is left for the link wizard (or the Link file button on an unlinked track
  row); nothing is guessed. Candidates page from the database in batches of
  200 and link with up to `autolink_workers` files in parallel (default 2,
  `1` is serial); per-file and per-destination locks keep concurrent links
  from overwriting each other. Tag refreshes and cover embed/clear tasks
  rewrite their files with the same worker pool.
- Rescans the unlinked files on demand: the **Rescan unlinked** button on
  the Unlinked page (`POST /api/v1/scan/unlinked`) re-reads changed tags for
  files without a track link and retries auto-linking, without walking the
  roots. Settled files skip the tag parse (a repeat run reads nothing), while
  newly imported tracks still link from stored evidence. Use it after tagging
  files outside Coda. It does not discover new
  or externally moved files (a normal scan does) and never prunes missing
  rows; those are reported as `missing`.
- Removes stale tag-write temp copies: `.coda-tag-*` files older than 24
  hours are deleted at the start of each scan (each removal is logged).
  Fresh ones are left alone so in-flight link operations are never
  disturbed. A crash leftover is therefore ignored by the walk even
  before its cleanup age arrives.
- Fails safe: if the scan errors out, the API keeps serving the previous
  database state. Check the logs.

A scan never touches the network. Cover art is fetched when a client asks
for it, not during the scan. A scan gets a 10 minute budget, a discography
import 30 minutes.

## Library layout

Linked files move to a canonical path under their root:

```text
<root>/<Artist>/<Album>/NN_Title.ext
<root>/<Artist>/<Album>/DD-TT_Title.ext   # multi-disc releases
```

- The artist folder uses the first artist of the release-group credit
  (falling back to the release, then the track credit). Tags still carry
  the full credit list.
- `NN` is the zero-padded track number; `DD-TT` adds the disc number only
  when the release has more than one disc.
- Names are sanitized: `/` and `\` become `_`, the reserved characters
  `:*?"<>|` and control characters become `_`, spaces become `_`, leading
  and trailing dots/underscores are trimmed, repeated `_` collapse, Windows
  reserved device names (`CON`, `PRN`, `AUX`, `NUL`, `COM1`–`COM9`,
  `LPT1`–`LPT9`, with or without an extension) gain a trailing `_`, and a
  segment is capped at 100 bytes (UTF-8 safe, so multi-byte titles cannot
  exceed `NAME_MAX`). A name that sanitizes away entirely (e.g. the track title `?`) falls back to `_` so the link still succeeds; tags keep the real title.
- An occupied destination refuses the move with `409` and leaves the
  source file untouched, except when source and destination are already the
  same file (e.g. a case-only difference on a case-insensitive filesystem),
  which links in place instead of conflicting. Coda never overwrites an existing file: moves use
  no-replace semantics (hard link plus an `O_EXCL` copy fallback, so
  cross-filesystem moves work too), and link/refresh operations for the
  same file or the same destination are serialized against each other and
  the scan auto-link.

## Supported formats

aac, aif, aiff, alac, ape, flac, m4a, m4b, mp3, mpc, oga, ogg, opus, wav,
wma, wv

## Tags

Linking a file writes exactly these standard keys, plus the release cover
embedded as the front cover picture:

| Key | Content |
| --- | --- |
| `TITLE` | track title |
| `ALBUM` | album (release) title |
| `ARTIST` | artist display string |
| `ARTISTS` | per-artist credit list |
| `ALBUMARTIST` | album-artist display string |
| `ALBUMARTISTS` | per-artist album credit list |
| `TRACKNUMBER` | track number |
| `DISCNUMBER` | disc number |
| `DATE` | release date |
| `MUSICBRAINZ_TRACKID` | recording MBID |
| `MUSICBRAINZ_RELEASETRACKID` | release-track MBID (what auto-link keys on) |
| `MUSICBRAINZ_ALBUMID` | release MBID |
| `MUSICBRAINZ_RELEASEGROUPID` | release-group MBID |
| `MUSICBRAINZ_ARTISTID` | artist MBIDs |
| `MUSICBRAINZ_ALBUMARTISTID` | album-artist MBIDs |
| `RELEASETYPE` | release type (album, ep, single, …) |
| `RELEASESTATUS` | release status (official, …) |

Unlinking clears exactly those keys and the embedded cover. Every other
frame in the file is preserved.

All tag writes go through a same-directory temp copy and an atomic rename,
so a crash mid-write cannot corrupt a file. The temp copy is hidden
(`.coda-tag-*` plus the original extension, which taglib needs to detect
the file type) and is removed on handled errors; a crash leftover is
skipped by the scan like any other hidden file, and deleted once older
than 24 hours. The replacement keeps the original permission bits and, on
Unix, the original uid/gid, so files owned by another user (or written
while Coda runs as root) do not silently change hands. A chown that the
process is not permitted to make only warns and the tag write still
commits with the temp's owner. Extended attributes and ACLs are not
preserved; the new file inherits the directory defaults. Linking runs one shared
pipeline (manual link, refresh, and scan auto-link): the file moves to its
canonical path first with no-replace semantics, then tags and cover are
written together in a single atomic temp-copy + rename and the database
link is recorded — one full copy, fsync, and ownership preservation per
linked file instead of one for tags and another for the cover. Same-filesystem moves keep the
file's inode (owner included); the copy fallback for cross-device or
no-hard-link filesystems preserves the permission bits and, on Unix, the
uid/gid best effort, like tag writes do. Each run holds a per-file
operation lock across move, tag write, cover embed, and database link, plus
a per-destination lock, so concurrent links to the same file or the same
destination cannot overwrite each other. A failed move leaves tags and the
database untouched; a failed tag, cover, or database step moves the file
back without replacing anything.

Switching the saved release for a release group preserves links by
recording MBID plus disc/position: matching files stay linked (remapped
synchronously) and a background task rewrites their tags, cover, and paths;
non-matching files unlink. The pending rewrite survives a restart.
The release-group page lists every official edition of the group to pick
from (oldest first), with a paste-an-MBID fallback for direct entry.
An unlinked file whose tags carry both `MUSICBRAINZ_RELEASEGROUPID` and
`MUSICBRAINZ_ALBUMID` also offers **Use tagged release** on the Unlinked
page. That path uses the tagged edition (any status, not only official) and
refuses to switch while the group's saved release still has linked files, so
it never remaps or unlinks existing links; the file itself stays unlinked.
Discography refreshes keep a switched release
and reconcile changed tracklists instead of aborting the import.
The release-group page also offers **Refresh tags…** next to the switch
action: it rewrites tags, re-embeds the cached cover, and moves every file
linked to the saved release to its canonical library path — the same work
as the per-file refresh, queued as one background task. Useful after
editing release metadata or fixing files outside Coda; the queue coalesces
repeat presses and the pending rewrite survives a restart.

## Custom covers

Hover the hero image on the artist page or the release-group page for the
refresh, upload and remove actions (icon-only; always visible on touch
screens). A small badge over the image shows where the cached art came
from ("From Cover Art Archive", "Uploaded", …). Upload replaces Coda's
cached image with a JPEG, PNG, or WebP file up to 15MB. Every image —
provider art, URL import, or file upload — is normalized before caching:
downscaled to 1200px on the longest side, transparency flattened onto
white, and stored as JPEG quality 85, so the cache and the front cover
embedded into linked files stay small. No library rescan
is needed: the next cover GET serves the upload, with `"source": "upload"`
in the metadata row.

- Release covers propagate to audio files: the upload queues a background
  task that re-embeds the new art as the front cover picture of every file
  already linked to the release. Per-file failures only log; the upload
  itself already succeeded. The pending embed survives a restart and is
  re-enqueued at startup.
- Removing a cover deletes the cached file and keeps it gone: later cover
  requests stay empty instead of fetching provider art again. Removing a
  release cover also queues a background task that clears the embedded
  front cover from its linked files; the pending clear survives a restart
  too.
- When no provider has art, the miss is remembered instead of retried on
  every page load: later cover requests stay `404` without provider calls
  until the retry time (6h at first, doubling up to 7 days). Refreshing the
  cover bypasses the wait and fetches immediately.
- Artist photos are display-only and are never written into audio files.
- Fetching provider art again ("Refresh cover"/"Refresh photo") fetches
  first and swaps the cache only on success: a failed refresh or a no-art
  miss keeps the existing upload or cached art, while a successful refresh
  replaces an upload or a removal. A successful release-cover refresh also
  queues the same background re-embed into linked files that uploads use.

## What Coda never does

- Never deletes an audio file except through the explicit file delete:
  unlinking and deleting artists only clear database rows and tags. The
  file details page offers **Delete file** for unlinked files only
  (`DELETE /api/v1/files/:id`), which removes the file from disk.
- Never overwrites a file at a destination path (`409` instead).
- Never guesses a link: only exact MBID matches auto-link; ambiguous files
  wait in the link wizard.

## Root and artist lifecycle

- Removing a root from the config hides its files; rows and links are kept
  and come back when the root is re-added.
- Deleting an artist removes its groups with no other library artist from
  the database, unlinks its files, and leaves the audio files and their
  tags alone. Groups shared with another library artist are kept so they
  still show in that artist's "appears in". A permanent
  delete (`?permanent=true`) also tombstones the artist so later imports
  and re-adds cannot bring it back; deleting an artist during an in-flight
  import cancels the import instead of resurrecting anything. Tombstones
  live under Permanently deleted in the navbar until removed — removing an
  artist tombstone also reactivates a surviving soft-deleted row as a
  collaborator, so its page offers Add to library even when the artist is
  still credited on a shared release; either way, nothing refreshes eagerly.
- Deleting a release group removes its release and tracks. A permanent
  delete tombstones the group so the next artist refresh or import skips
  it until allowed again.
- Adding a single release group by MBID (Artists home → Add release group)
  stores that group with its earliest release: the earliest official
  edition, or the earliest edition of any status when there is no official
  one. Any primary type and any status is accepted. The group's artist must
  already be in the library; add the artist first when it is not.
- Skipping a release group (artist page card or release-group page) keeps
  its release and tracks but excludes them from the artist linked/total
  track counts; the card renders gray and dimmed under a Skipped bucket.
- The Release groups page lists every group, most recently added first
  (`created_at` ordering, searchable/filterable/paginated). Groups store
  their first-added time on insert; re-imports and release switches never
  change it.
- Background jobs: a daily prune of collaboration-only artists left
  trackless, a weekly purge of soft-deleted artists with no remaining
  credits, and a Friday 03:00 discography refresh (one import per library
  artist, so new releases land overnight). See [operations.md](operations.md)
  for what runs when.
