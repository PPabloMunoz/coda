# Coda API

HTTP reference for Coda's API, backing the embedded UI and stable enough
for scripts. All routes live under `/api/v1` on the configured port
(default `8687`); requests and responses are JSON unless noted. Setup,
library/tag behaviour, and operations are in the [guide](guide.md) —
this page is endpoints, parameters, status codes, and response shapes.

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

JSON bodies are capped at 1 MiB (declared `Content-Length` rejected
upfront, chunked bodies cut off while reading) → `413 PAYLOAD_TOO_LARGE`.
Cover uploads are exempt (15 MiB; oversized → `400 INVALID_INPUT`).
A `Host` outside localhost/IP literals/configured `host`/`allowed_hosts`
→ `421 INVALID_HOST` (port ignored; see
[guide](guide.md#host-allowlist)). Every response carries
`X-Content-Type-Options: nosniff`, `Referrer-Policy: no-referrer`, and a
same-origin `Content-Security-Policy`.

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

`POST /scan` always answers `202` (empty body, async; pending scans
dedupe, a force request upgrades the pending one). `?force_prune=true`
allows pruning a root whose complete walk yields zero files (incomplete
walks never prune, even forced); invalid value → `400 INVALID_INPUT`.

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

`state`: `idle`/`queued`/`running`/`done`/`failed` (with `error`).
Counters are from the last completed run (`found`/`upserted`/`pruned`
from sync; `autolinked` from auto-link, `moved`/`skipped_conflict` from
auto-link plus the stale-path heal that moves already-linked files sitting
at a non-canonical path and the in-place rename of unlinked files at
non-normalized paths) and
stay visible during the next queue/run. `failed_files` is capped at 50
(`failed_count` is total); `kept_roots`/`incomplete_roots` list roots
whose prune was skipped / walk incomplete; `walk_ms`/`sync_ms`/
`tag_read_ms`/`autolink_ms` are phase timings; `tag_reads` parses
attempted, `unchanged` settled files skipped. Only `done`/`failed`
persist across restarts.

```sh
curl -X POST http://localhost:8687/api/v1/scan
curl -X POST 'http://localhost:8687/api/v1/scan?force_prune=true'
```

### `POST /scan/unlinked`

Always `202`, empty body, deduped while queued. The targeted counterpart
of a scan for the Unlinked page: unlinked rows under active roots are
re-stat'ed, only changed/never-read files get tags re-read (the scan's
settle rule), then resolvable MBIDs auto-link through the normal pipeline.
No root walk — new/moved files still need `POST /scan`; vanished paths
count as `missing`. `GET /scan/unlinked/status` (memory-only) returns the
lifecycle plus counters; while running, `phase` is `reading`
(`files`/`total` progress) or `linking`.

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

`files`/`total`: rows examined / unlinked at pass start. `failed_files`
is capped at 50.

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

## Settings

| Method | Path         | Purpose                              |
|--------|--------------|--------------------------------------|
| GET    | `/settings`  | Read file + effective configuration  |
| PUT    | `/settings`  | Replace, persist, and live-apply     |

Both return the same snapshot shape:

```json
{
  "path": "/home/you/.config/coda/config.yaml",
  "file": {"host": "", "port": 8687, "roots": ["/music"],
           "allowed_hosts": [], "scan_timeout": "10m0s",
           "autolink_workers": 2},
  "effective": {"host": "", "port": 8687, "roots": ["/music"],
                "allowed_hosts": [], "scan_timeout": "10m0s",
                "autolink_workers": 2},
  "env_overrides": {},
  "restart_required": []
}
```

`file` is the `config.yaml` layer exactly as written; `effective` applies
`CODA_*` env overrides on top (keys listed in `env_overrides`, mapping the
yaml key to the variable name, e.g. `{"roots": "CODA_ROOTS"}`).
`restart_required` lists `host`/`port` when the effective values differ
from the listener the process started with. `scan_timeout` is a Go
duration string (`"15m"`) in both layers.

`PUT /settings` takes a full replacement in the `file` shape (unknown
fields rejected). It runs startup validation — the same rules as
`--check-config`, including existing absolute non-nested roots — then
rewrites `config.yaml` atomically with comments preserved, then applies
the effective subset live: roots (queueing a scan when they changed),
`allowed_hosts`, `scan_timeout`, and `autolink_workers`. `host` and `port`
are persisted but never rebound live; they apply on restart. Invalid
values answer `400 INVALID_INPUT` with the specific reason as the
message and leave the file untouched. Responses are `200` with the new
snapshot.

```sh
curl localhost:8687/api/v1/settings
curl -X PUT localhost:8687/api/v1/settings -H 'Content-Type: application/json' \
  -d '{"host":"","port":8687,"roots":["/music"],"allowed_hosts":[],"scan_timeout":"15m","autolink_workers":2}'
```

## Filesystem browse

| Method | Path          | Purpose                              |
|--------|---------------|--------------------------------------|
| GET    | `/fs/browse`  | List subdirectories for the wizard   |

Backs the first-run setup wizard's folder picker (registered alongside
`/settings`, same gating — directory names are only exposed where settings
edits are already possible). `?path=` is an absolute directory; omitted
means the server user's home. The path is symlink-resolved before
listing; a relative, missing, or non-directory path answers
`400 INVALID_INPUT` with the specific reason.

```json
{
  "path": "/Users/you/Music",
  "parent": "/Users/you",
  "truncated": false,
  "bookmarks": [{"label": "Home", "path": "/Users/you"},
                {"label": "Music", "path": "/Users/you/Music"},
                {"label": "Filesystem root", "path": "/"}],
  "entries": [{"name": "Rock", "path": "/Users/you/Music/Rock"}]
}
```

Entries are directories only — symlinked and hidden (dot) directories are
skipped, mirroring the scanner — sorted case-insensitively and capped at
500 (`truncated: true` when capped). `parent` is empty at the filesystem
root. Bookmarks list only directories that exist (Home, Music, `/music`
in Docker, filesystem root).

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
  "bitrate_kbps": 256,
  "sample_rate": 44100,
  "channels": 2,
  "bit_depth": 0,
  "duration_ms": 213000,
  "scanned_at": "2026-01-01T10:00:00Z",
  "track_id": "b10b5e0a-...",
  "mb_release_group_id": "f1a2...",
  "mb_release_id": "ab5a...",
  "track": { "id": "b10b5e0a-...", "title": "...", "release": {...},
             "group": {...}, "credit": [...], "recording_id": "..." }
}
```

`track_id` is `null` while unlinked; `track` appears only with
`include=track`. The audio-quality fields (`bitrate_kbps` average,
`sample_rate` Hz, `channels`, `bit_depth`, `duration_ms`) are persisted
at scan time from TagLib's audio properties; `0` means unknown or not
yet read (the first scan after upgrading to the release that introduced
them backfills them). Missing id (or file under a removed root) → 404.
`mb_release_group_id`/`mb_release_id` echo the file's
`MUSICBRAINZ_RELEASEGROUPID`/`MUSICBRAINZ_ALBUMID` tags (`null` when
absent) — tag evidence, not a link. `mtime_ns` is Unix nanoseconds.
All other timestamps are RFC3339 UTC strings.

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
On success (`204`) Coda writes standard tags (see
[guide](guide.md#tags)), embeds the cached cover, and moves the file to
its canonical path. Missing file / unknown `track_id` / removed root →
`404`. Occupied destination → `409`, source untouched.

### `DELETE /files/:id/link`

`204` on success: clears link tags + embedded cover and the DB link; the
file stays put. Missing/removed-root → `404`. `POST /files/:id/refresh`
re-applies tags/cover/move for the current link (`204`; `404` missing/
removed-root, `400` if unlinked).

### `DELETE /files/:id`

`204`: permanently deletes the (unlinked) file from disk and its row.
When it was the last entry in its folder, the folder is removed too (a
folder still holding anything else is kept; the library root itself is
never removed).
Linked → `409`, nothing touched. Missing/removed-root → `404`; a file
already gone from disk still drops its row with `204`.

### `POST /files/:id/switch-release`

The Unlinked page's tag-driven switch: replaces the saved release of the
file's tagged release-group with the tagged release (any status; must
belong to the group; both group and album tag MBIDs required). The file
must be unlinked and stays unlinked. Unlike `PUT …/:id/update` it never
remaps files: if the currently saved release has **any** linked files the
switch is refused `409` and nothing changes. Old cover dropped, new one
prefetched.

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
 "stats": {"track_count": 140, "linked_track_count": 120, "size_bytes": 812345678},
 "urls": [{"type": "official homepage", "url": "https://..."}]}
```

`stats` appears only with `include=track_stats`. `size_bytes` is the total
on-disk size of the linked files counted by `linked_track_count`:
primary-credit, non-skipped release groups under active roots only, every
linked file counted (a track with two files contributes both). Collaboration-only
artists (`in_library: 0`) are hidden from single GETs unless `?all=true`.
`urls` (omitted from lists) holds MusicBrainz URL-relationship links
(`{type, url}`), stored at add/import and refreshed per import; artists
added before links existed gain them on next refresh.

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

`state`: `idle`/`queued`/`running`/`done`/`failed` (unset timestamps/
`error` omitted). `POST /artists/:id/refresh` → `202`, same object; both
`404` outside the library. `DELETE /artists/:id` → `200 {"pruned": N}`
(orphan groups deleted, shared groups kept); `?permanent=true` tombstones
(invalid value → `400`, and cancels any in-flight import).

### `GET /artists/:id/refresh-tags/status`

Lifecycle of the artist-wide tag refresh (same shape/semantics as
`GET /release-groups/:id/refresh-tags/status` below): memory-only status
(progress resets to `idle` on restart; the queued rewrite itself
survives via pending relink tasks).

```json
{"scope": "artist", "target_id": "83d91898-...", "state": "running",
 "queued_at": "...", "started_at": "...",
 "releases": 3, "releases_done": 1,
 "files": 12, "total": 28,
 "relinked": 10, "moved": 8, "skipped_conflict": 1, "failed_count": 0}
```

`state`: `idle`/`queued`/`running`/`done` (`failed` only on lifecycle
errors; per-file failures land in `failed_count`, still finish `done`).
`releases`/`total` are press-time totals. `400` malformed id, `404` not
in library.

### `POST /artists/:id/refresh-tags`

Queues a background rewrite (same treatment as `POST /files/:id/refresh`)
of every file linked to the artist's **primary** groups — guest
appearances are skipped — and answers `202` with press-time counts.
Both `0` → nothing queued. Repeat presses coalesce; pending rewrites
survive a restart. `400` malformed id, `404` not in library.

```json
{"releases": 3, "files": 28}
```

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
| POST   | `/release-groups/:id/refresh` | Re-fetch the saved release        |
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

`created_at` (first-stored time, never bumped by re-imports/switches)
backs `sort=created&order=desc` on the Release groups page. `release`
appears only with `include=release` and when saved (one per group,
schema-enforced). `active: 0` = skipped: listed, but excluded from the
artist's linked/total counts.

### `POST /release-groups`

```json
{"id": "<musicbrainz release-group MBID>"}
```

Adds one group by MBID (any primary type/status; kept release = earliest
official, else earliest of any status). A credited artist must be in the
library. `201` stored / `200` already stored; `400` malformed MBID or no
library artist, `403` permanently deleted, `404` unknown/no releases,
`502` MusicBrainz failure.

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
undated last; no pagination) for the switch-release dialog. Only official
releases are listed — `PUT …/:id/update` rejects anything else.

```json
{"total": 12, "items": [{"id": "...", "title": "...", "status": "Official",
  "date": "2007-04-16", "country": "GB", "disambiguation": "",
  "medium_count": 1, "track_count": 16, "formats": ["CD"]}]}
```

`400` malformed id, `502 MUSICBRAINZ_FAILED` on upstream failure; a group
unknown to MusicBrainz answers an empty list.

### `PUT /release-groups/:id/update`

```json
{"new_release_id": "<musicbrainz release MBID>"}
```

Replaces the group's kept release with another release of the same group
(fetched from MusicBrainz; `200`, empty body; old rows/cover dropped).
Files whose recording MBID + disc/position match stay linked (synchronous
remap; background retag/move), the rest unlink. Later refreshes keep the
switched release. `404` no such release, `400` belongs to another group,
`502` MusicBrainz failure.

### `POST /release-groups/:id/refresh`

Re-fetches the group's kept release from MusicBrainz (any status) and
upserts the group metadata, release, and tracks synchronously; `200`
with the updated group. Responses whose tracklist is missing tracks the
release's media claim are retried and refetched via browse-by-group; if
still incomplete the request fails instead of saving a trackless
release. The per-group counterpart of
`POST /artists/:id/refresh`, scoped to the single saved release.
File tags are not rewritten (see `refresh-tags` below); MusicBrainz
failures leave the stored data untouched. `400` malformed id, `404`
group/no saved release, `502` MusicBrainz failure.

### `POST /release-groups/:id/refresh-tags`

Queues a background rewrite (same treatment as `POST /files/:id/refresh`)
of every file linked to the group's kept release; `202` with the linked
count under active roots (`0` → nothing queued). Coalesces while queued;
survives restart. `400` malformed id, `404` group/no saved release.

```json
{"release_id": "...", "files": 12}
```

### `GET /release-groups/:id/refresh-tags/status`

Tag-refresh lifecycle; same shape and memory-only semantics as the artist
status above (`idle` before the first run; `done` reconciles `files`
with `total`). `400` malformed id, `404` group/no saved release.

```json
{"scope": "release_group", "target_id": "f1a2...", "state": "running",
 "queued_at": "...", "started_at": "...",
 "releases": 1, "releases_done": 0,
 "files": 5, "total": 12,
 "relinked": 4, "moved": 3, "skipped_conflict": 0, "failed_count": 0}
```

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

Items are `{"id", "name", "type", "deleted_at"}`. `DELETE /ignored/:id`
→ `204`; an artist row may reactivate as collaboration-only (page offers
Add; membership still needs `POST /artists`), a group returns on next
refresh/import. Nothing refreshes eagerly.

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

`urls` holds MusicBrainz URL-relationship links (`{type, url}`), stored
at import/switch; older releases gain them on next refresh/switch.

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

GETs stream the cached file (`image/*`, `ETag: "<size>-<fetched_at>"`,
`Cache-Control: no-cache`, `Range` → `206`; `If-None-Match` → `304` when
unchanged; misses are also `no-cache`). On a cache miss the art is fetched
— all providers concurrently, chosen in preference order once all finish
(release: Cover Art Archive → Deezer → iTunes; artist: Deezer → iTunes →
Wikimedia) — and cached; a no-art miss is remembered with backoff (6h,
doubling to 7 days — see [guide](guide.md#custom-covers)), while upstream
failures error instead of caching a miss. Explicit refresh always fetches
immediately. Provider work is bounded (≤3 concurrent fetches, each provider
10s and the whole fetch 20s).

Refresh (`POST …/cover/refresh`) re-fetches provider art and swaps the
cache only on success (`200` + metadata row; failure/no-art keeps the
previous art; success clears an upload/tombstone). `404` unknown id, `500`
fetching disabled. Artist photos are display-only, never embedded.

```json
{"release_id": "ab5a...", "source": "coverartarchive",
 "source_url": "https://...", "mime": "image/jpeg",
 "size_bytes": 123456, "fetched_at": "2026-01-01T10:00:00Z"}
```

`GET …/cover/meta` returns the same row without fetching (`404` when
unknown/uncached/removed).

### Uploading and removing covers

`PUT …/cover` (raw image bytes, ≤15MB, type sniffed as JPEG/PNG/WebP else
`400 INVALID_INPUT`; `404` unknown id) and `POST …/cover/url`
(`{"url": "https://…"}` — direct http(s) image link, no credentials,
≤2 KiB; fetched server-side) both return `200` + metadata row with
`"source": "upload"` (`source_url` set only for URL imports) and work even
when provider fetching is disabled. Release upload/refresh also queues a
background re-embed into linked files (failures only log).

```sh
curl -X PUT localhost:8687/api/v1/releases/<mbid>/cover \
  --data-binary @cover.png -H 'Content-Type: image/png'
curl -X POST localhost:8687/api/v1/releases/<mbid>/cover/url \
  -H 'Content-Type: application/json' \
  -d '{"url": "https://example.com/cover.png"}'
```

`DELETE …/cover` answers `204` (`404` unknown id; already-removed still
`204`), records a sticky tombstone (later GETs stay `404` until an upload
or refresh), and for releases queues a background clear of the embedded
cover from linked files.

## Async operations

Scans, imports, refresh-tags, and rescan-unlinked enqueue work on a serial
background queue, observable via their status endpoints above. Import
statuses and pending cover/relink jobs persist and resume after restart;
scans and periodic prunes are re-enqueued at startup (see
[guide](guide.md#health-and-diagnostics)).
