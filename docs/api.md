# Coda API

HTTP reference for Coda's API. It backs the embedded UI and is stable enough
for scripts. All routes live under `/api/v1` on the configured port (default
`8687`). Requests and responses are JSON unless noted. See [README.md]
(../README.md) for setup, [library.md](library.md) for what linking writes to
your files, [navidrome.md](navidrome.md) for player integration, and
[operations.md](operations.md) for runtime concerns.

## Conventions

### List envelope

List endpoints return a single object with a total and an item array:

```json
{"total": 42, "items": [ ... ]}
```

`total` is the full filtered count, not the page size. Entity GETs return the
object directly, not wrapped.

### Pagination

| Param    | Range | Default | Notes                             |
|----------|-------|---------|-----------------------------------|
| `limit`  | 1–100 | 20      | Non-integer or out of range → 400 |
| `offset` | ≥ 0   | 0       | Negative or non-integer → 400     |

Sort params are `sort` and `order`. Allowed `sort` keys are listed per
endpoint; an unknown key falls back to the endpoint's default. `order` is
`asc` (default) or `desc` (case-insensitive).

### Errors

Every handled failure returns JSON:

```json
{"error": "human-readable message", "code": "NOT_FOUND"}
```

| Code                | HTTP | Meaning                                  |
|---------------------|------|------------------------------------------|
| `NOT_FOUND`         | 404  | Not present, or hidden (see below)       |
| `UNAUTHORIZED`      | 401  | Not authenticated                        |
| `FORBIDDEN`         | 403  | Not allowed                              |
| `ALREADY_EXISTS`    | 409  | Conflict (occupied path, already linked) |
| `INVALID_INPUT`     | 400  | Bad query param or body                  |
| `INVALID_ID`        | 400  | Malformed MBID or file id                |
| `PAYLOAD_TOO_LARGE` | 413  | JSON body over the 1 MiB API limit       |
| `INVALID_HOST`      | 421  | Host header not in the allowlist         |
| `MUSICBRAINZ_FAILED`| 502  | MusicBrainz or artwork upstream failed   |
| *(anything else)*   | 500  | An unexpected error occurred (no code)   |

A truly unexpected error has no `code` field. 404 means "not present or
hidden": a file under a root removed from the config and a collaboration-only
artist both answer 404. The UI treats 404 as `null`.

### Request limits and security headers

JSON API bodies are capped at 1 MiB: a declared `Content-Length` over the
limit is rejected before reading, and chunked bodies are cut off while
reading. Oversized bodies answer `413 PAYLOAD_TOO_LARGE` without buffering
the whole body. Cover uploads (`PUT /releases/:id/cover`,
`PUT /artists/:id/cover`) are exempt and keep their 15 MiB limit — an
oversized cover answers `400 INVALID_INPUT`, like other cover validation
failures.

Requests whose `Host` header is not localhost, an IP literal, the
configured listen `host`, or a name in `allowed_hosts` answer `421
INVALID_HOST` (see [configuration.md](configuration.md#host-allowlist)).
The port is ignored: `coda.lan:8687` matches `coda.lan`.

Every response carries `X-Content-Type-Options: nosniff`,
`Referrer-Policy: no-referrer`, and a same-origin `Content-Security-Policy`
(`script-src 'self'`, `style-src 'self'`, `img-src 'self' data:`,
`connect-src 'self'`). The UI ships no inline scripts or styles, so the
policy needs no `'unsafe-inline'` exception.

### MusicBrainz IDs

All `:id` path params for artists, release groups, and releases, plus
`track_id`, `artist`, and `group` values, must be a 36-character lowercase
UUID. Anything else is `INVALID_ID` (400). Local file ids are positive
integers; other values are `INVALID_ID` (400).

## Health & scan

| Method | Path           | Purpose                        |
|--------|----------------|--------------------------------|
| GET    | `/health`      | Liveness                       |
| POST   | `/scan`        | Enqueue a library rescan       |
| GET    | `/scan/status` | Scan lifecycle and last run    |
| POST   | `/scan/unlinked` | Re-read unlinked files' tags and retry linking |
| GET    | `/scan/unlinked/status` | Targeted-rescan lifecycle |

`GET /health` returns `200` with the plain text `ok` (not JSON).

`POST /scan` always returns `202` with an empty body; the scan runs
asynchronously. A pending scan is not enqueued twice (a force request
upgrades the pending scan), but a new scan queues behind one that is
already running. `?force_prune=true` allows pruning a root whose complete
walk yields zero files; without it the empty root keeps its rows, and
incomplete walks never prune even with force. An invalid `force_prune`
value is `400 INVALID_INPUT`.

`GET /scan/status` returns `200` with the scan lifecycle:

```json
{
  "state": "done",
  "queued_at": "2026-11-27T12:00:00Z",
  "started_at": "2026-11-27T12:00:01Z",
  "finished_at": "2026-11-27T12:00:05Z",
  "duration_ms": 4000,
  "found": 120,
  "upserted": 118,
  "pruned": 2,
  "autolinked": 30,
  "moved": 12,
  "skipped_conflict": 0,
  "failed_count": 1,
  "failed_files": ["/music/broken.mp3"],
  "kept_roots": [],
  "incomplete_roots": [],
  "walk_ms": 800,
  "sync_ms": 2200,
  "tag_read_ms": 1500,
  "autolink_ms": 900,
  "tag_reads": 5,
  "unchanged": 113
}
```

`state` is `idle` (no scan queued yet), `queued`, `running`, `done`, or
`failed` (with an `error` message). Timestamps describe the current
lifecycle; counters come from the last completed run's sync pass
(`found`, `upserted`, `pruned`) and auto-link pass (`autolinked`,
`moved`, `skipped_conflict`) and stay visible while a new run is
queued/running until it finishes. `failed_files` keeps the first 50
failed paths while `failed_count` is the full count. `kept_roots` lists
roots whose prune was skipped by a fail-safe guard, `incomplete_roots`
lists roots whose walk did not complete. `walk_ms`, `sync_ms`,
`tag_read_ms`, and `autolink_ms` are per-phase timings; `tag_reads`
counts tag parses attempted and `unchanged` counts settled files that
skipped the tag read. Only `done`/`failed` runs
persist, so the last completed run survives a restart; `queued`/`running`
are memory-only.

```sh
curl -X POST http://localhost:8687/api/v1/scan
curl -X POST 'http://localhost:8687/api/v1/scan?force_prune=true'
```

### `POST /scan/unlinked`

Always returns `202` with an empty body; the pass runs asynchronously. It is
the targeted counterpart of a scan for the Unlinked page: every file row
without a track link under an active root is re-stat'ed, and only files
whose size/mtime changed (or were never read) get their tags read again —
the scan's settle rule, so a repeat run with nothing new parses no tags.
Then any file whose stored release-track MBID resolves to a known track is
linked and moved through the normal auto-link pipeline, including tracks
imported since the last scan. It does not walk the roots, so brand-new or
externally moved files still need a full `POST /scan`; rows whose path has
vanished are counted as `missing` and left for that scan to prune. A pending
targeted rescan is not queued twice, and a running full scan does not block
it (the serial queue runs it afterwards).

`GET /scan/unlinked/status` returns the lifecycle plus counters. The status
is memory-only: it shows `idle` after a restart. While running, `phase` is
`reading` (with `files`/`total` row progress) or `linking`.

```json
{
  "state": "done",
  "phase": "linking",
  "queued_at": "2026-11-27T12:00:00Z",
  "started_at": "2026-11-27T12:00:01Z",
  "finished_at": "2026-11-27T12:00:03Z",
  "duration_ms": 2400,
  "files": 37,
  "total": 37,
  "tag_reads": 5,
  "linked": 5,
  "moved": 4,
  "skipped_conflict": 0,
  "missing": 2,
  "failed_count": 0
}
```

`files` counts rows examined, `total` counts unlinked rows at pass start,
`tag_reads` counts tag parses attempted,
`missing` counts paths no longer on disk, and `failed_count`/`failed_files`
describe unreadable tags (the path list is bounded to 50).

## Stats

| Method | Path          | Purpose                                    |
|--------|---------------|--------------------------------------------|
| GET    | `/stats`      | Library-wide counts                        |
| GET    | `/files/stats`| File totals and per-format counts          |

`GET /stats`:

```json
{
  "artists": 10,
  "release_groups": 120,
  "releases": 135,
  "tracks": 1400,
  "ignored": 2,
  "files": {"total": 1300, "linked": 1200, "unlinked": 100,
            "formats": {"mp3": 900, "flac": 400}}
}
```

`GET /files/stats` returns the `files` object above on its own. Counts only
include files under currently configured roots.

## Files

| Method | Path                     | Purpose                               |
|--------|--------------------------|---------------------------------------|
| GET    | `/files`                 | List scanned files                    |
| GET    | `/files/stats`           | File stats (above)                    |
| GET    | `/files/:id`             | One file                              |
| GET    | `/files/:id/suggestions` | Ranked link candidates                |
| POST   | `/files/:id/link`        | Link to a track (writes tags, moves)  |
| DELETE | `/files/:id/link`        | Unlink (clears tags, keeps file)      |
| DELETE | `/files/:id`             | Delete an unlinked file from disk     |
| POST   | `/files/:id/refresh`     | Re-apply tags/cover/move for the link |
| POST   | `/files/:id/switch-release` | Save the release tagged on an unlinked file |

### `GET /files`

| Param     | Notes                                                      |
|-----------|------------------------------------------------------------|
| `limit`, `offset`, `order` | Standard pagination (above)               |
| `q`       | Substring match on path (diacritics ignored)               |
| `sort`    | `path` (default), `size`, `scanned_at`, `format`           |
| `linked`  | `true` / `false` filter on link state                      |
| `unlink`  | Any non-empty value filters to unlinked files              |
| `format`  | Case-insensitive extension match (`mp3`, `flac`, ...)      |
| `include` | `track` embeds the linked track context                    |

File objects:

```json
{
  "id": 17,
  "root_id": 1,
  "path": "/music/Artist/Album/01-03_Title.mp3",
  "size_bytes": 8123456,
  "mtime_ns": 1732000000000000000,
  "format_hint": "mp3",
  "scanned_at": "2026-01-01T10:00:00Z",
  "track_id": "b10b5e0a-...",
  "mb_release_group_id": "f1a2...",
  "mb_release_id": "ab5a...",
  "track": { "id": "b10b5e0a-...", "title": "...", "release": {...},
             "group": {...}, "credit": [...], "recording_id": "..." }
}
```

`track_id` is `null` while unlinked; `track` appears only with
`include=track`. A missing id or a file under a removed root is 404.
`mb_release_group_id` and `mb_release_id` echo the file's
`MUSICBRAINZ_RELEASEGROUPID` and `MUSICBRAINZ_ALBUMID` tags (validated
lowercase MBIDs, `null` when absent or not read yet). They are tag evidence,
not a link: the tagged release need not be the group's saved release.
`mtime_ns` is the file's modification time as Unix nanoseconds (an integer
for change detection, not a display clock). All other timestamps in the API
(`scanned_at`, `created_at`, `deleted_at`, `fetched_at`, `checked_at`,
import/scan `queued_at`/`started_at`/`finished_at`) are RFC3339 UTC strings
(`2026-01-01T10:00:00Z`) so they parse consistently in every browser.

### `GET /files/:id/suggestions`

Returns `{"detected": ..., "suggestions": [...]}` for an unlinked file.
`detected` echoes the file's tags (`title`, `album`, `artists`, `track`,
`disc`, `filename_guess` — true when blanks were filled from the path).
Each suggestion carries `artist`, `group`, `release`, `track` context plus
`score` (0–1), `reasons`, and `has_file`.

| Param    | Notes                                       |
|----------|---------------------------------------------|
| `limit`  | 1–10, default 5                             |
| `artist` | Optional artist MBID scoping the candidates |

An already-linked file is 409 `ALREADY_EXISTS`; a missing file is 404. An
unreadable file yields empty suggestions, not an error. Read-only: never
writes tags or moves files.

### `POST /files/:id/link`

```json
{"track_id": "<musicbrainz release-track MBID>"}
```

`track_id` is the release-track MBID (`tracks.id`), not the recording MBID.
On success (`204`, empty body) Coda writes standard tags, embeds the cached
release cover, and moves the file to `<root>/<Artist>/<Album>/NN_Title.ext`.
A missing file, an unknown `track_id`, or a file under a removed root
answers `404 NOT_FOUND`. If the destination is occupied the call fails `409`
and the source file is untouched. See `library.md` for the exact tag set.

### `DELETE /files/:id/link`

`204` on success. Clears the link-written tags and the embedded cover and
removes the DB link; the file stays where it is. A missing file or a file
under a removed root answers `404 NOT_FOUND`. `POST
/files/:id/refresh` re-applies tags, cover, and the move for the file's
current link (`204`; `404` for a missing file or a file under a removed
root, `400` if the file is not linked).

### `DELETE /files/:id`

`204` on success. Permanently deletes the audio file from disk and removes
its DB row; the file must be unlinked first. A linked file is refused with
`409 ALREADY_EXISTS` and nothing is touched. A missing file or a file under
a removed root answers `404 NOT_FOUND`; a file already missing from disk
still drops its row and answers `204`.

### `POST /files/:id/switch-release`

Reads the file's tags and replaces the saved release of its tagged
release-group with the tagged release. This is the Unlinked page's
tag-driven switch; the file must be unlinked and stays unlinked afterwards.
Both `MUSICBRAINZ_RELEASEGROUPID` and `MUSICBRAINZ_ALBUMID` must be valid
MBIDs. Any release status is accepted, and the tagged release must belong to
the tagged group.

Unlike `PUT /release-groups/:id/update`, this path never remaps or unlinks
local files: the group's currently saved release must have **no** linked
files, otherwise the switch is refused with `409 ALREADY_EXISTS` and nothing
changes. The old release's cached cover is dropped and the new release's
cover is prefetched.

```json
{"changed": true, "group_id": "...", "release_id": "...",
 "release_title": "..."}
```

`changed` is `false` when the tagged release is already saved (the request
is a no-op). Errors: `400 INVALID_INPUT` for missing/invalid tags or a
release that belongs to another group, `404 NOT_FOUND` for a missing file, a
group with no saved release, or an unknown release, `409 ALREADY_EXISTS` for
an already-linked file or a saved release with linked files, `502
MUSICBRAINZ_FAILED` on MusicBrainz failure.

## Artists

| Method | Path                         | Purpose                            |
|--------|------------------------------|------------------------------------|
| GET    | `/artists`                   | List library artists               |
| GET    | `/artists/:id`               | One artist                         |
| POST   | `/artists`                   | Add an artist by MusicBrainz MBID  |
| DELETE | `/artists/:id`               | Remove an artist                   |
| GET    | `/artists/:id/import`        | Discography import status          |
| POST   | `/artists/:id/refresh`       | Requeue discography import         |
| POST   | `/artists/:id/refresh-tags`  | Refresh tags for primary groups    |
| GET    | `/artists/:id/refresh-tags/status` | Tag refresh progress         |
| GET    | `/artists/:id/cover`         | Cached artist photo (image)        |
| POST   | `/artists/:id/cover/refresh` | Re-fetch the photo                 |

### `GET /artists`

| Param     | Notes                                            |
|-----------|--------------------------------------------------|
| `limit`, `offset`, `order` | Standard pagination (above)      |
| `q`       | Matches name, sort name, disambiguation          |
| `sort`    | `name` (default), `sort_name`                    |
| `all`     | `true` includes collaboration-only artists       |
| `include` | `track_stats` adds per-artist file counts        |

```json
{"id": "83d91898-...", "name": "...", "sort-name": "...",
 "disambiguation": null, "active": 1, "in_library": 1,
 "stats": {"track_count": 140, "linked_track_count": 120},
 "urls": [{"type": "official homepage", "url": "https://..."}]}
```

`stats` appears only with `include=track_stats`. Collaboration-only artists
(`in_library: 0`) are hidden from single-artist GETs unless `?all=true`.
`urls` holds the artist's curated external links from MusicBrainz URL relationships
(`type` is the relation type, `url` the absolute target), stored at
add/import time and refreshed with every discography import; it is
omitted from list responses. The artist page renders the curated subset
(official homepage, Wikipedia, Discogs, streaming/social services, …)
next to the MusicBrainz link. Artists added before the links existed
gain them on the next discography refresh.

### `POST /artists`

```json
{"id": "<musicbrainz artist MBID>"}
```

| Status | Meaning                                                        |
|--------|----------------------------------------------------------------|
| 201    | Created; body is the artist; discography import is queued      |
| 200    | Already in the library (or collaborator promoted); body is the |
|        | artist and a discography import/refresh is queued              |
| 403    | Artist was permanently deleted; allow it again first           |

The MBID is required and must be valid (`400` otherwise). A permanently
deleted artist answers `403 FORBIDDEN` until its tombstone is removed
from `/ignored`.

### Import status and refresh

`GET /artists/:id/import` returns:

```json
{"artist_id": "83d91898-...", "state": "running",
 "queued_at": "...", "started_at": "...", "finished_at": null,
 "error": ""}
```

`state` is `idle`, `queued`, `running`, `done`, or `failed`; timestamps and
`error` are omitted when not set. `POST /artists/:id/refresh` returns `202`
with the same object. Both return 404 for artists not in the library.
`DELETE /artists/:id` returns `200` with `{"pruned": <collaborator count>}`.
Groups with no other library artist are deleted; groups shared with a
surviving library artist are kept so they still show in that artist's
"appears in".
`?permanent=true` also tombstones the artist so later imports and re-adds
cannot resurrect it; an invalid `permanent` value is `400`. A permanently
deleted artist also cancels an in-flight import instead of resurrecting it.

### `GET /artists/:id/refresh-tags/status`

Returns the observable lifecycle of the artist-wide tag refresh, so the
button can stay busy with live progress instead of answering immediately:

```json
{"scope": "artist", "target_id": "83d91898-...", "state": "running",
 "queued_at": "...", "started_at": "...",
 "releases": 3, "releases_done": 1,
 "files": 12, "total": 28,
 "relinked": 10, "moved": 8, "skipped_conflict": 1, "failed_count": 0}
```

`state` is `idle` (no run this session), `queued`, `running`, or `done`
(`failed` only on unexpected lifecycle errors — per-file failures land in
`failed_count` and still finish `done`). `releases`/`total` are the press-time
totals, `releases_done`/`files` the progress. Like the unlinked-rescan
status it is memory-only: the queued rewrite itself still survives a restart
via pending relink tasks, but progress reporting starts over from `idle`.
Errors: `400` for a malformed artist id, `404` when the artist is not in
the library.

### `POST /artists/:id/refresh-tags`

Queues a background rewrite of every file linked to the artist's primary
release groups and answers `202`:

```json
{"releases": 3, "files": 28}
```

Each file gets the same treatment as `POST /files/:id/refresh` (standard
tags rewritten, cached cover embedded, moved to its canonical library
path). The work fans out to the relink task `POST
/release-groups/:id/refresh-tags` uses, so repeat presses coalesce while
queued and pending rewrites survive a restart. `releases` counts kept
releases with at least one linked file and `files` counts those linked
files under active roots; when both are `0` nothing is queued. Only
primary groups are covered — guest appearances belong to another artist's
page and are skipped. Errors: `400` for a malformed artist id, `404` when
the artist is not in the library.

## MusicBrainz search

| Method | Path                    | Purpose                          |
|--------|-------------------------|----------------------------------|
| GET    | `/musicbrainz/artists`  | Proxy a MusicBrainz artist search|

| Param   | Notes                                              |
|---------|----------------------------------------------------|
| `q`     | Required, at least 2 characters                    |
| `limit` | 1–25, default 10                                   |

Items are `{id, name, sort-name, disambiguation, type, country, score}` where
`score` is MusicBrainz's own relevance value. `total` equals the number of
returned items. Upstream failure is `502` `MUSICBRAINZ_FAILED`; no results is
`404`. The client rate-limits to about one request per second against
MusicBrainz, so callers do not need their own throttling.

## Release groups

| Method | Path                         | Purpose                            |
|--------|------------------------------|------------------------------------|
| GET    | `/release-groups`            | List release groups                |
| POST   | `/release-groups`            | Add one group by MBID              |
| GET    | `/release-groups/:id`        | One release group                  |
| GET    | `/release-groups/:id/releases` | Official editions of the group   |
| GET    | `/release-groups/:id/cover`  | Cover of the group's release       |
| PUT    | `/release-groups/:id/update` | Swap the kept release              |
| POST   | `/release-groups/:id/refresh-tags` | Refresh tags for linked files  |
| GET    | `/release-groups/:id/refresh-tags/status` | Tag refresh progress   |
| PATCH  | `/release-groups/:id/active` | Skip/restore the group             |
| DELETE | `/release-groups/:id`        | Delete the group                   |

### `GET /release-groups`

| Param         | Notes                                       |
|---------------|---------------------------------------------|
| `limit`, `offset`, `order` | Standard pagination (above)    |
| `q`           | Matches title or credited artist name       |
| `sort`        | `title`, `type`, `created` (default: artist) |
| `artist`      | Artist MBID filter                          |
| `type`        | `album`, `ep`, `single`, `other`            |
| `has_release` | `true` / `false`                            |
| `primary`     | `true` / `false`; requires `artist`         |
| `include`     | `release` embeds the saved release summary  |

```json
{"id": "f1a2...",
 "title": "...",
 "type": "album",
 "created_at": "2026-11-27T12:00:00Z",
 "credit": [{"artist_id": "...", "name": "...", "credited_name": "...",
             "join_phrase": "", "sort_name": null, "disambiguation": null}],
 "release": {"id": "...", "title": "...", "date": "1977",
             "status": "Official", "track_count": 10,
             "linked_file_count": 8}}
```

`created_at` is the RFC3339 UTC time the group was first stored; re-imports
and release switches never bump it. `sort=created&order=desc` (recently
added first) backs the Release groups page; ties (same-second imports)
break on insertion order.

`release` appears only with `include=release` and only when a release is
saved for the group. One release per group is enforced by the schema.
`active` is `1` normally and `0` when the group is skipped: skipped groups
stay listed but are excluded from the artist linked/total track counts and
render gray under a Skipped legend bucket.

### `POST /release-groups`

```json
{"id": "<musicbrainz release-group MBID>"}
```

Adds a single release group by MBID. Any primary type and any release
status is accepted: the kept release is the earliest official edition,
falling back to the earliest edition of any status when the group has no
official release. The group's credited artist must already be a library
member, so the group is always reachable from an artist page. Returns
`201` with the stored group; an already-stored group returns `200`.
`400` when the MBID is malformed or no credited artist is in the library,
`403` when the group was permanently deleted, `404` when MusicBrainz has
no such group or the group has no releases, `502` on MusicBrainz failure.

### `PATCH /release-groups/:id/active`

```json
{"active": false}
```

Skips (`false`) or restores (`true`) a release group without deleting rows.
Returns `200` with an empty body; `400` when `active` is missing or not a
boolean, `404` when the group does not exist. Discography refreshes and
release switches preserve the flag.

### `GET /release-groups/:id/releases`

Lists the group's official editions live from MusicBrainz (oldest first,
undated last) so the switch-release dialog can offer every switchable
release instead of asking for an MBID:

```json
{"total": 12, "items": [{"id": "...", "title": "...", "status": "Official",
  "date": "2007-04-16", "country": "GB", "disambiguation": "",
  "medium_count": 1, "track_count": 16, "formats": ["CD"]}]}
```

No pagination: groups rarely have more than a few dozen official editions
and the full list fits the picker. `400` for a malformed group id, `502`
`MUSICBRAINZ_FAILED` when MusicBrainz fails. A group unknown to
MusicBrainz answers with an empty list. Only official releases are listed:
`PUT /release-groups/:id/update` rejects anything else, so non-official
editions would not be switchable.

### `PUT /release-groups/:id/update`

```json
{"new_release_id": "<musicbrainz release MBID>"}
```

Replaces the group's kept release with another release of the same group
(fetched from MusicBrainz). Returns `200` with an empty body; the old
release's rows and cached cover are dropped. Files whose recording MBID
plus disc/position match a track on the new release stay linked (the
database remap is synchronous) and are retagged, re-covered, and moved to
their canonical paths by a background task; the rest unlink. A later
discography refresh keeps the switched release instead of overwriting it.
The new release must belong to
the group: `404` when MusicBrainz has no such release, `400` when it belongs
to a different group, `502` on MusicBrainz failure.

### `POST /release-groups/:id/refresh-tags`

Queues a background rewrite of every file linked to the group's kept
release and answers `202`:

```json
{"release_id": "...", "files": 12}
```

Each file gets the same treatment as `POST /files/:id/refresh` (standard
tags rewritten, cached cover embedded, moved to its canonical library
path). The work reuses the relink task the release switch uses, so repeat
presses coalesce while queued and the pending rewrite survives a restart.
`files` counts linked files under active roots; when it is `0` nothing is
queued. Errors: `400` for a malformed group id, `404` when the group or its
saved release does not exist.

### `GET /release-groups/:id/refresh-tags/status`

Returns the observable lifecycle of the group's tag refresh, so the button
can stay busy with live progress instead of answering immediately:

```json
{"scope": "release_group", "target_id": "f1a2...", "state": "running",
 "queued_at": "...", "started_at": "...",
 "releases": 1, "releases_done": 0,
 "files": 5, "total": 12,
 "relinked": 4, "moved": 3, "skipped_conflict": 0, "failed_count": 0}
```

Same shape and memory-only semantics as the artist status above (`idle`
before the first run, press-time totals, `done` reconciles `files` with
`total`). Errors: `400` for a malformed group id, `404` when the group or
its saved release does not exist.

`DELETE /release-groups/:id` returns `200` with an empty body and cascades to
the release and its tracks. Files on disk are never touched.
`?permanent=true` also tombstones the group so later discography imports
skip it; an invalid `permanent` value is `400`.

## Ignored (permanently deleted)

| Method | Path             | Purpose                          |
|--------|------------------|----------------------------------|
| GET    | `/ignored`       | List tombstoned artists/groups    |
| DELETE | `/ignored/:id`   | Allow the entity again            |

`GET /ignored` lists permanently deleted tombstones with the standard
pagination (`limit`, `offset`, `order`):

| Param  | Notes                                              |
|--------|----------------------------------------------------|
| `q`    | Substring match on name (diacritics ignored)       |
| `type` | `artist`, `release_group`, or empty for all        |
| `sort` | `name` (default), `deleted_at`                     |

Items are `{"id": "...", "name": "...", "type": "artist",
"deleted_at": "..."}`. `DELETE /ignored/:id` returns `204`; removing an
artist tombstone also reactivates a surviving soft-deleted row as a
collaboration-only entry, so its page offers Add instead of 404ing —
membership still requires `POST /artists`. A group returns on the next
artist refresh or import. Nothing refreshes eagerly.

## Releases

| Method | Path                         | Purpose                        |
|--------|------------------------------|--------------------------------|
| GET    | `/releases?group=<rg MBID>`  | The release kept for a group   |
| GET    | `/releases/:id`              | One release by MBID            |
| GET    | `/releases/:id/cover`        | Cover image (below)            |
| POST   | `/releases/:id/cover/refresh`| Re-fetch the cover             |

`GET /releases` requires `group=<release-group MBID>` (`400` otherwise) and
returns that group's single release — the same object as `GET
/releases/:id`. A group with no saved release yet answers `404`. With
`include=files`, each track carries a `files` array of `{id, path,
format_hint, size_bytes}` for its linked local files. Release objects look
like:

```json
{"id": "ab5a...",
 "title": "...", "date": "1977", "status": "Official",
 "credit": [...],
 "group": {"id": "...", "title": "...", "type": "album", "credit": [...]},
 "tracks": [{"id": "...", "release_id": "...", "disc": 1, "position": 3,
             "number": "03", "title": "...", "credit": [...],
             "dur_ms": 234000, "recording_id": "..."}],
 "urls": [{"type": "discogs", "url": "https://www.discogs.com/release/..."}]}
```

`urls` holds the release's external links from MusicBrainz URL
relationships (`type` is the relation type, `url` the absolute target),
stored at import/switch time. Releases imported before the links existed
gain them on the next discography refresh or release switch.

## Covers

| Method | Path                         | Result                            |
|--------|------------------------------|-----------------------------------|
| GET    | `/releases/:id/cover`        | Release front cover image         |
| GET    | `/releases/:id/cover/meta`   | Release cover metadata (below)    |
| GET    | `/release-groups/:id/cover`  | Cover of the group's kept release |
| GET    | `/artists/:id/cover`         | Artist photo image                |
| GET    | `/artists/:id/cover/meta`    | Artist photo metadata (below)     |
| PUT    | `/releases/:id/cover`        | Upload a release cover            |
| PUT    | `/artists/:id/cover`         | Upload an artist photo            |
| POST   | `/releases/:id/cover/url`    | Upload a release cover from a URL |
| POST   | `/artists/:id/cover/url`     | Upload an artist photo from a URL |
| DELETE | `/releases/:id/cover`        | Remove the release cover          |
| DELETE | `/artists/:id/cover`         | Remove the artist photo           |
| POST   | `/releases/:id/cover/refresh`| Re-fetch release cover            |
| POST   | `/artists/:id/cover/refresh` | Re-fetch artist photo             |

GET responses stream the cached file from disk with an `image/*`
Content-Type, an `ETag` of `"<size>-<fetched_at>"`, `Cache-Control:
no-cache`, and `Accept-Ranges: bytes` (`Range` requests answer `206
Partial Content`). The browser stores the image but revalidates it on
every use: send `If-None-Match` with that ETag to get `304` when the
image is unchanged, or `200` with the new bytes after an upload or
refresh. Misses (unknown id, no art, removed art) also answer `no-cache`
so a deleted cover never sticks in the browser. On
a cache miss the cover is fetched (release covers from Cover Art Archive,
then Deezer and iTunes; artist photos from Deezer, then Wikimedia) and
cached. When no provider yields usable art the answer is `404` and the
miss is remembered: later `GET`s stay `404` without calling providers again
until the retry time (6h after the first miss, doubling to 12h, 24h, … up to
7 days). An upstream failure returns an error instead of a cached miss, so
retries are possible. A removal tombstone always wins over a miss, and an
explicit `POST …/cover/refresh` always fetches immediately, bypassing the
miss. Provider work is bounded: at most 8 cover fetches run at once
(prefetch and lazy `GET`s share the budget) and one fetch never runs longer
than 20s in total.

`POST /releases/:id/cover/refresh` and `POST /artists/:id/cover/refresh`
fetch provider art again and swap the cache only on success, returning
`200` with the cover metadata row. A fetch failure or a no-art miss leaves
the previously cached art untouched (the upload or earlier fetch survives);
a successful refresh clears an upload or a removal tombstone:

```json
{"release_id": "ab5a...", "source": "coverartarchive",
 "source_url": "https://...", "mime": "image/jpeg",
 "size_bytes": 123456, "fetched_at": "2026-01-01T10:00:00Z"}
```

Artist refreshes use `artist_id` instead of `release_id`. Refresh endpoints
return `404` for unknown ids and `500` when cover fetching is disabled.
Artist photos are display-only; they are never embedded into audio files.

`GET …/cover/meta` returns the cached metadata row without fetching
anything (same shape as the refresh response). It answers `404` when the
entity is unknown, no art is cached, or the art was removed — the web UI
uses it for the hero "From …" source badge.

### Uploading covers

`PUT /releases/:id/cover` and `PUT /artists/:id/cover` replace the cached
image with caller-supplied bytes. The body is the raw image (no multipart),
up to 15MB; the real type is sniffed from magic bytes and must be JPEG,
PNG, or WebP, otherwise the answer is `400 INVALID_INPUT`. Unknown ids
answer `404`, like the refresh endpoints.

```sh
curl -X PUT localhost:8687/api/v1/releases/<mbid>/cover \
  --data-binary @cover.png -H 'Content-Type: image/png'
```

To set art from a link instead of a file, `POST
/releases/:id/cover/url` and `POST /artists/:id/cover/url` take a JSON
body and fetch the image server-side (the browser never downloads it, so
hosts without CORS headers still work):

```sh
curl -X POST localhost:8687/api/v1/releases/<mbid>/cover/url \
  -H 'Content-Type: application/json' \
  -d '{"url": "https://example.com/cover.png"}'
```

The URL must be a direct `http(s)` image link (no credentials, max 2 KiB
long). The same 15MB cap and JPEG/PNG/WebP sniffing apply, and an unusable
link answers `400 INVALID_INPUT`. A successful URL import returns the same
metadata row shape as a raw upload, with `"source": "upload"` and
`"source_url"` set to the fetched link.

A successful upload returns `200` with the same metadata row shape as a
refresh, with `"source": "upload"` and `"source_url": null` (raw upload).
Uploads work even when provider fetching is disabled. A later refresh
discards the upload and fetches provider art again.

Uploading a release cover also queues a background task that re-embeds the
new art into every file already linked to the release. A successful
refresh queues the same task. The upload or refresh itself succeeds first;
embedding failures only log (check the server logs), so a
file that can't be rewritten doesn't fail the upload or refresh.

### Removing covers

`DELETE /releases/:id/cover` and `DELETE /artists/:id/cover` delete the
cached image file and answer `204` with no body. Unknown ids answer `404`;
removing an already-removed or never-cached cover still answers `204`.

A removal is sticky: it records a tombstone so later `GET …/cover` calls
stay `404` instead of lazy-fetching provider art again. Only a new upload
or a refresh clears it (refresh fetches provider art again as usual).

Removing a release cover also queues a background task that clears the
embedded front cover from every file already linked to the release. Like
the embed task, the removal succeeds first and per-file failures only log.

## Async operations

`POST /scan`, `POST /artists`, `POST /artists/:id/refresh`, and the
refresh-tags endpoints enqueue work
that runs in a serial background queue. Progress is observable for artist
imports (`GET /artists/:id/import`), tag refreshes (`GET
/artists/:id/refresh-tags/status`, `GET
/release-groups/:id/refresh-tags/status`), and the unlinked rescan (`GET
/scan/unlinked/status`); a scan is visible through `/stats` and `/files`
once it has synced. See `operations.md` for the
scheduler's periodic jobs.

Import statuses and pending cover-embed, cover-clear, and release-relink
jobs survive restarts: they persist in the database and are re-enqueued at
startup, so an interrupted import resumes instead of resetting to `idle`
and a promised file update still runs. Terminal states (`done`, `failed`)
stay visible too. Scans and periodic prunes are not persisted — the
startup scan and the scheduler re-enqueue them.
