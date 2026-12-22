# Contributing

Thanks for considering a contribution. Coda is a files-only music library
manager: single binary + SQLite, no downloads, no download clients, no
automation. Changes that fit that scope are welcome; changes that don't
will be declined, so it's worth checking an issue first.

## Reporting issues

Use the issue templates: bug report, feature request, or question. Before
filing, search existing issues and read the docs under
[`docs/`](docs/guide.md). A bug report is most useful with
`coda --version`, your install method, OS, and redacted logs or curl
output.

Feature requests should state the library/metadata problem first — see
the scope check in the template. Security issues go through
[SECURITY.md](SECURITY.md), not a public issue.

## Development setup

- [Go](https://go.dev) 1.27.4 (see `go.mod`). No cgo; no other toolchain.
- [just](https://just.systems/) wraps the common commands.
- [golangci-lint](https://golangci-lint.run) for vet/lint/fmt.

| Command | What it does |
| --- | --- |
| `just run` | build, then `./bin/coda` (UI on `http://localhost:8687`) |
| `just test` | `go test ./... -cover` |
| `just test-race` | `go test -race ./...` (local only, not in CI) |
| `just vuln` | `govulncheck ./...` (CI vuln job, pinned version) |
| `just vet` / `just lint` | `go vet` / golangci-lint |
| `just fmt` / `just fmt-check` | apply / check formatting |
| `just check` | the full gate: fmt-check + vet + lint + tests + build |
| `just tidy` | `go mod tidy && go mod vendor` |
| `just build-prod` | static production binary (`CGO_ENABLED=0`) |
| `just db-reset` | remove the local dev DB (macOS) |

Run `just check` before pushing — CI runs the same gate.

## Working on the code

- `main` is protected. Work on a topic branch and open a PR; a maintainer
  merges.
- PR titles follow Conventional Commits: `feat:`, `fix:`, `chore:`,
  `docs:`, `refactor:`, `test:`, `perf:`, `ci:`, `revert:`.
- Keep PRs small and focused. Fill in the PR template (the checklist
  reflects the project's invariants).
- Tests live next to the code (`go test ./...`); no fixtures are needed —
  `testdata/` is a gitignored local playground for real audio files.
- The web UI is plain HTML/CSS/JS under `web/static/`, no build step; see
  `web/README.md`. Don't add frontend tooling.
- Schema changes go in a new `000N_*.sql` migration; never edit an applied
  one. Tags written to files must stay Navidrome-compatible (standard
  frames only).
- User-facing changes need a docs update under `docs/` and a
  [CHANGELOG.md](CHANGELOG.md) entry.

For larger or cross-cutting changes, open an issue describing the problem
and smallest proposed scope before writing code.

## AI-assisted contributions

AI tools may help you write code or docs. Whatever they produce, you are
the contributor: personally review the full diff, verify the behaviour
yourself, and be able to explain and maintain the change. Declare in the
PR description whether AI was used (a simple Yes/No is enough). An agent
must not check the PR template's boxes for you.

## Releases

Maintainers only. Tag `vX.Y.Z` and CI builds the binaries
(linux/darwin, amd64/arm64), `checksums.txt`, and the `ghcr.io` image
(`X.Y.Z`, `X.Y`, `latest`). Before tagging: update `CHANGELOG.md`, and
make sure the docs match the release. Release builds report the version
via `coda --version`; local builds report `dev`.

## How the code fits together

One Go binary, one SQLite file (`modernc.org/sqlite`, pure Go — release
builds are fully static, `CGO_ENABLED=0`), one embedded web UI. No
external services. For the agent-facing rulebook (load-bearing
invariants), see [AGENTS.md](AGENTS.md); this is the human overview.

| Package | Role |
| --- | --- |
| `cmd/coda` | wiring: config → store → clients → queue/runner/scheduler → HTTP server, 10s graceful shutdown |
| `internal/config` | `config.yaml` + env overrides (strict decode, JSON Schema in `config.schema.json`); per-OS config/DB paths, pragmas, covers dir |
| `internal/store` | SQLite via a single connection; pre-migration backup; goose migrations; all queries; scan sync |
| `internal/lock` | single-instance flock on `<db>.lock`, fail-fast at startup |
| `internal/errors` | the error vocabulary: `AppError{Code, Message, Cause}` + sentinels |
| `internal/library` | filesystem walk (symlinks never followed) and canonical library paths |
| `internal/tags` | tag read/write via pooled TagLib WASM instances; atomic temp-copy + rename; link key set only |
| `internal/artwork` | cover/artist-photo fetcher with provider fallback and bounded concurrency |
| `internal/musicbrainz` | rate-limited client (~1 req/1.1s, retries, mandatory User-Agent) |
| `internal/server` | Gin handlers, `/api/v1` routes, embedded UI serving, Code→status mapping |
| `internal/tasks` | serial FIFO queue (scans, imports, prunes, file jobs, low-priority cover prefetch) + scheduler |
| `internal/utils` | tiny stderr logger, MBID validation |
| `web/` | vanilla HTML/CSS/JS via `go:embed`, no build step (see `web/README.md`) |

Startup: resolve config + DB path → take the single-instance lock →
open store (snapshot `<db>.bak-<version>` if migrations pending, then
migrate) → shared MusicBrainz/artwork clients → runner + scheduler +
HTTP server → enqueue initial scan. Requests flow UI/scripts → Gin →
handler → store; link/cover handlers also move files and rewrite tags
under fine-grained locks (per-file, per-cover, per-destination) shared
with the background queue. Image responses stream from disk with `Range`
support.

Errors: service code wraps at the origin with a stable `Code`
(`internal/errors`); `server/errors.go` maps Code → HTTP status and
returns only the safe `Message` to clients (cause chain is log-only).
Codes are the API contract — never rename one.

Background work is a serial FIFO queue (normal tasks before low-priority
cover prefetch, deduped while queued); handlers run concurrently with it.
Scheduler: scan 6h, orphan prune 24h, delete-inactive weekly, Friday
03:00 discography refresh. Durable: import lifecycles and pending
cover/relink jobs persist and resume on restart; scans/prunes/prefetch
do not (re-enqueued or lazily backfilled).

Scan pipeline: (1) concurrent root walk streamed in 500-file chunks;
(2) sync upserts by path, reading tags outside any write tx — settled
files (same size+mtime with stored evidence) skip the parse, linking
never happens here; (3) prune guarded per root (incomplete walks and
zero-file complete walks keep rows unless forced); (4) auto-link pass
links files whose stored tag MBID resolves to a known track through the
manual-link pipeline (move → tags+cover → DB link), workers bounded by
`autolink_workers`, then orphan-credit/cover sweeps.

Conventions worth knowing:

- MBIDs validated everywhere; lookups/refreshes by MBID, never text.
- `db.SetMaxOpenConns(1)` is load-bearing — don't raise it.
- Tag writes touch only the link key set; all other frames preserved.
- `vendor/` is gitignored local output (`just tidy`); UI is committed
  static files.

## Documentation

- User docs: [docs/guide.md](docs/guide.md) (install, configuration,
  library, operations) and [docs/api.md](docs/api.md) (HTTP reference).
  One fact, one home — link instead of repeating.
- Architecture: the section above; the agent-facing rulebook is
  [AGENTS.md](AGENTS.md).
- UI internals: `web/README.md`.

Keep docs in sync with behavior — a user-facing change without a docs
update is an incomplete change.
