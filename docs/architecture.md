# Architecture

A human-facing overview of how Coda fits together. For the agent-facing
rulebook, see [AGENTS.md](../AGENTS.md); for day-to-day usage, the other
pages under `docs/`.

## Shape

One Go binary, one SQLite file, one embedded web UI. No external services,
no downloads, no automation. The binary:

- reads audio files from configured roots,
- links them to MusicBrainz releases and writes tags,
- serves a small HTTP API plus the static UI.

SQLite is `modernc.org/sqlite` (pure Go, no cgo), so release builds are
fully static (`CGO_ENABLED=0`).

## Package map

| Package | Role |
| --- | --- |
| `cmd/coda` | wiring: config → store → clients → queue/runner/scheduler → HTTP server, 10s graceful shutdown |
| `internal/config` | `config.yaml` + env overrides; per-OS config/DB paths; SQLite pragmas; covers dir |
| `internal/store` | SQLite via a single connection; pre-migration backup; goose migrations; all queries; scan sync |
| `internal/lock` | single-instance lock file (`<db>.lock`, flock) taken at startup |
| `internal/errors` | the error vocabulary: `AppError{Code, Message, Cause}` and sentinels |
| `internal/library` | filesystem walk (symlink-skipping) and canonical library paths |
| `internal/tags` | tag read/write via pooled go.senan.xyz/taglib WASM instances; atomic writes; link key set |
| `internal/artwork` | cover/artist-photo fetcher with provider fallback, shared chain cap (3) plus large-download serialization and per-fetch deadline |
| `internal/musicbrainz` | rate-limited WS/2 client (~1 req/1.1s, retries, mandatory User-Agent) |
| `internal/server` | Gin handlers, `/api/v1` routes, embedded UI serving, error→status mapping |
| `internal/tasks` | serial FIFO task queue: scans, imports, prunes, cover prefetch; scheduler ticks |
| `internal/utils` | tiny logger, MBID validation, path sanitization |
| `web/` | vanilla HTML/CSS/JS, embedded via `go:embed` (see `web/README.md`) |

## Startup and request flow

`cmd/coda/main.go` resolves config and the DB path, takes the single-instance
lock (`<db>.lock`, fail-fast when held), opens the store (which snapshots
the DB to `<db>.bak-<schema-version>` when migrations are pending, then
runs them), validates roots, creates the shared MusicBrainz client
and artwork fetcher, then starts the task runner, the scheduler, and the
HTTP server, and enqueues the initial scan.

Requests flow: UI or scripts → Gin (`/api/v1`) → handler → store → SQLite.
Handlers do touch the filesystem: link/unlink/refresh handlers move audio
files (via `internal/library` path building) and rewrite tags and embedded
covers (via `internal/tags` atomic temp-copy + rename), and cover handlers
read and write the covers dir. Image responses stream the cached files
from disk via `http.ServeContent` (never buffered into memory) with
`Range` support. Mutation handlers serialize through
fine-grained locks (per-file, per-release/per-artist cover,
per-destination) shared with the background queue.

## Errors

All errors are `internal/errors.AppError`. Service code wraps at the
origin with a stable `Code`; `server/errors.go` maps Code → HTTP status
(`NOT_FOUND` 404, `ALREADY_EXISTS` 409, `INVALID_ID`/`INVALID_INPUT` 400,
`MUSICBRAINZ_FAILED` 502, else 500) and returns only the safe `Message`
to clients. Codes are the API contract — never rename one. Server logs
render the cause chain with `apperrors.LogDetail`; that string is
log-only and must never be returned to a client (`Error()` remains the
safe message).

## Background tasks

A serial FIFO queue runs every queued job one at a time: scans, imports,
prunes, file jobs, and low-priority cover prefetch (one short task per
release plus one per artist photo, deduped via an index; normal tasks always
jump ahead, so user work never waits behind art). HTTP handlers run
concurrently with the queue (cover lazy-fetch, uploads, link/unlink tag
writes) and share the artwork fetcher (at most 3 provider chains at once;
large or unknown-length image bodies serialize further so oversized
originals never buffer together). Serialization across queue and handlers
comes from fine-grained
locks: per-file operation locks, per-release/per-artist cover locks, and
per-destination move locks. The scheduler ticks: scan every 6h,
orphan-credit prune (`prune-artists`) every 24h, `delete-inactive-artists`
weekly, and a discography refresh every Friday at 03:00 server-local time
(one `refresh-discographies` fan-out that requeues an import per library
artist). A scan gets 10 minutes, a discography import 30. Scan failures are
logged and the previous database state keeps serving.

Scan cleanup (and the weekly inactive-artist sweep right after it) also
runs cover GC: cached files whose release/artist row is gone, whose row is
a removal tombstone, or whose extension no longer matches the row's MIME
go away, along with stale cover temp files. Unknown files in the covers
dir are never touched.

Import lifecycles and pending release file jobs (cover embeds/clears,
relinks) are durable: they persist in `artist_imports` and
`pending_release_tasks` and are re-enqueued at startup, so a restart
resumes an interrupted import instead of resetting its status to idle,
and a promised cover embed still reaches linked files. Scans, periodic
prunes, and the weekly discography fan-out are not persisted — the startup
scan and the scheduler re-enqueue them (a restart during the Friday window
simply waits for the next Friday). Cover prefetch tasks are best-effort
and never persisted: a restart drops them and lazy cover GETs backfill
the gaps.

## Scan pipeline

1. `library.Scan` walks roots concurrently — bounded at 4 concurrent
   walks, symlinks never followed — and reports per-root walk
   completeness. The walk streams into the sync in bounded
   chunks (500 files) so large libraries never materialize; each chunk is
   one short write tx.
2. `store.SyncLocalFiles` upserts by absolute path, preserving `track_id`,
   and stores tag evidence (`mb_track_id` + `tags_read_at`). Tags are read
   outside any write tx across 2 workers on pooled TagLib WASM instances
   (bounded reuse, see `internal/tags/wasm.go`);
   settled files (same size+mtime with evidence)
   skip the parse, failed reads clear `tags_read_at` so the next scan
   retries, and upserts are batched multi-row statements. Linking is not
   done here — the auto-link pass links via stored evidence. Rows for
   vanished files are pruned afterwards, except roots with an incomplete
   walk (never prune) and roots whose complete walk yields zero files
   (kept unless the scan was force-pruned).
3. The auto-link pass (`tasks/autolink.go`) pages DB candidates whose
   stored tag MBID resolves to a known track but whose link differs
   (unlinked or changed, including newly imported tracks) through the same
   shared no-replace link pipeline as manual link: move first, then tags,
   cover, and database link. No tags are re-read here; settled rescans do
   zero tag parses in this pass. Occupied destinations are skipped and
   reported, never overwritten. Files link with up to `autolink_workers`
   in parallel; tag refresh (relink) and cover embed/clear tasks reuse the
   same worker pool.
4. Orphan credits and trackless collaborators are cleaned up. Per-phase
   timings (`walk_ms`, `sync_ms`, `tag_read_ms`, `autolink_ms`) and
   incremental counters (`tag_reads`, `unchanged`) are logged and exposed
   in the scan status.

A targeted rescan (`POST /api/v1/scan/unlinked`, the Unlinked page's
**Rescan unlinked** button) skips the walk entirely: it counts unlinked rows
up front (for `total` progress), pages them from the database, re-stats and
syncs their tags through the same `SyncFileChunk` machinery under the scan's
settle rule (changed or never-read files re-read; settled files skip the
parse), then runs the auto-link candidate pass restricted to unlinked rows.
Missing paths are counted and left alone; new or moved files still require
a full scan. Progress (`phase` `reading`/`linking`, `files`/`total`) is
reported in the memory-only status the button polls.

## Data model

`artists / artist_credits / artist_credit_items / release_groups /
releases / tracks / local_files / roots`, plus cover tables, the cover
miss tables (`release_cover_misses`, `artist_cover_misses`) that suppress
re-fetching known gaps until their retry time, the external-link tables
(`release_urls`, `artist_urls`) backing the outbound links on release and
artist pages, the `ignored` tombstone
table, and the background-task intent tables (`artist_imports`,
`pending_release_tasks`). The split is deliberate: credits are normalized
(`artist_credits`), recording MBIDs live on `tracks`, and
`local_files.track_id` is the single link between the filesystem and music
metadata; `local_files.mb_track_id` + `tags_read_at` is the stored tag
evidence that makes rescans incremental. One saved release per
release-group. `ignored` holds permanently
deleted artist and release-group MBIDs so imports skip them until removed.

## Conventions worth knowing

- MBIDs are validated everywhere; lookups and refreshes go by MBID, never
  by text matching.
- `db.SetMaxOpenConns(1)` is load-bearing: SQLite through one connection.
- Tag writes only touch the link key set; everything else in the file is
  preserved.
- `vendor/` is gitignored local output (`just tidy`); the UI has no build
  step and is committed static files.
