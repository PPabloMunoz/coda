# Coda guide

Everything for running Coda: [install](#install), [configure](#configure),
[library behaviour](#library), and [day-to-day operations](#operate). The
HTTP reference is [api.md](api.md); contributor/architecture notes live in
[CONTRIBUTING.md](../CONTRIBUTING.md).

## Install

Coda ships as a single static binary with the web UI embedded — no external
dependencies, no database server. Releases exist for `linux/amd64`,
`linux/arm64`, `darwin/amd64` and `darwin/arm64`, plus `checksums.txt`.
There are no prebuilt Windows binaries; build from source instead.

| Method | Best for |
| --- | --- |
| [Install script](#install-script) | Debian and Debian-based distros with systemd (Debian, Ubuntu, Proxmox VE, Raspberry Pi OS) — e.g. a Proxmox LXC/VM |
| [Docker Compose](#docker-compose) | Any Docker host |
| [Manual binary](#manual-binary) | macOS and Linux when you manage the process yourself |
| [Build from source](#build-from-source) | Any OS, including Windows |

### Install script

Debian-only (including derivatives that declare `ID_LIKE=debian`, such as
Ubuntu or Proxmox VE), systemd required for the service mode. Needs
`curl` already on the host (checksum verification uses Debian's
`sha256sum`); the script reports what's missing instead of installing it.

System install — run with `sudo` (or as root); the service itself runs as
the dedicated `coda` user, never as root:

```sh
curl -fsSL https://raw.githubusercontent.com/PPabloMunoz/coda/main/scripts/install.sh | sudo bash
# with options (note the -s -- separator when piping):
curl -fsSL https://raw.githubusercontent.com/PPabloMunoz/coda/main/scripts/install.sh \
  | sudo bash -s -- --roots /mnt/music --port 8687
```

No root? `--user-install` installs for your normal user instead (binary
in `~/.local/bin`, `systemctl --user` unit, XDG state dir) — run it
*without* sudo:

```sh
curl -fsSL https://raw.githubusercontent.com/PPabloMunoz/coda/main/scripts/install.sh \
  | bash -s -- --user-install --roots /mnt/music
```

Either way the script downloads the latest release, verifies
`checksums.txt`, installs the binary atomically, writes the config file
(`/etc/coda/config.yaml` for system installs, in the state dir for user
installs — `--roots`/`--port` are written there, not passed via unit env),
writes and **enables** the systemd unit, but deliberately does **not
start** it: a first start with empty roots is useless, and the first scan
rewrites/moves files. It prints the next steps (edit the config, run
`CODA_CONFIG=… coda --check-config`, then start the service); pass
`--start` to start immediately. Upgrades restart the service only if it
was already running. Without systemd running it installs the binary only
(`--no-systemd`). All flags are validated before anything is replaced, so
a bad flag never leaves a new binary behind with an old service config.

The script never creates library directories or changes their ownership,
and never `chown -R`s your music. The service user needs read/write on
your roots (linking moves files, tag writes need directory write for
their temp copy — and the rewritten file ends up owned by the service
user): if the library has a real owner, running as that owner
(`--user <owner>`) is usually the better choice; otherwise give the
library group write access yourself and make the dirs setgid
(`chmod g+rw,g+s` on the root dirs) so rewritten files keep your group
and stay writable by your other tools (Picard, a file manager, Navidrome
— `--group` lands in `SupplementaryGroups=`). When roots are passed at install
time the unit is generated hardened (`ProtectSystem=strict` +
`ReadWritePaths=` per root, `PrivateTmp`, `NoNewPrivileges`); if you add
roots later by editing the config, either re-run the installer with
`--roots` or add a drop-in (`/etc/systemd/system/coda.service.d/roots.conf`
with `ReadWritePaths=` lines for the new roots).

| Flag | Default | Meaning |
| --- | --- | --- |
| `--port PORT` | `8687` | port in the written config (1–65535) |
| `--roots PATHS` | none | music dirs, `:`-separated; written into the config (each must already exist) |
| `--user USER` | `coda` | system installs: service user to create/run as (never `root`) |
| `--group GROUP` | — | system installs: existing group added via `SupplementaryGroups=` (e.g. your music group) |
| `--user-install` | — | install for the invoking user (no root/sudo, `systemctl --user`) |
| `--start` | — | start the service now (default: enable only) |
| `--no-systemd` | — | install the binary only |

The installer always installs the latest release (resolved via the
download redirect, no GitHub API call) and verifies it against the
release's `checksums.txt` — that checks integrity (corruption), not
authenticity (a compromised release signs its own checksums). To pin a
specific version, use the [manual binary](#manual-binary) install. The
state dir is fixed (`/var/lib/coda`, or the XDG data dir for
`--user-install`); an existing DB found via the old unit keeps its
location across upgrades.

Roots are optional at install time: skip `--roots` and edit them into the
config before starting, then rescan after starting. Coda has **no
authentication** and listens on all interfaces by default — run it on
trusted LANs only, set `host: 127.0.0.1` in the config for loopback only,
and put it behind a reverse proxy for anything beyond that (see
[Host allowlist](#host-allowlist)).

**Upgrade:** re-run the script (with `sudo` for system installs); it
swaps the binary atomically, keeps the previous port, roots, data dir,
and user from the installed unit/config, and restarts the service only if
it was running. If the post-upgrade health check fails, the previous
binary is restored and restarted. Back up first on 0.x
([backups](#backup-and-restore)).

**Uninstall:**

```sh
sudo ./scripts/uninstall.sh                              # service + binary; keeps state, config, and user
sudo ./scripts/uninstall.sh --remove-state --remove-user # also delete DB/covers, /etc/coda, and the service user
./scripts/uninstall.sh --user-install                    # user install, as your normal user
```

The script reads the state dir/user from the installed systemd unit and
validates flags before deleting anything. By hand: `systemctl disable
--now coda`, remove the binary and unit, optionally `userdel coda`,
`rm -rf /var/lib/coda /etc/coda` for state.

### Docker Compose

```sh
mkdir -p music data
PUID=$(id -u) PGID=$(id -g) docker compose up -d
curl localhost:8687/api/v1/health
```

The compose file uses `ghcr.io/ppablomunoz/coda` and mounts `music/` and
`data/` (compose variables are tabled under
[Configure](#docker-compose-variables)). The port binds to loopback by
default (`127.0.0.1:8687`) because Coda has no authentication; set
`CODA_BIND_ADDR=0.0.0.0` only on trusted LANs. Files Coda moves/tags are
written as `PUID:PGID`, so the host dirs must be owned by those ids —
pointing `MUSIC_DIR` at an existing library, `chown` it first.
**Upgrade:** `docker compose pull && docker compose up -d`.
**Logs:** `docker compose logs -f`.
**Uninstall:** `docker compose down`, then remove `music/`/`data/` when done.

### Manual binary

Download the binary for your platform plus `checksums.txt` from
[GitHub Releases](https://github.com/PPabloMunoz/coda/releases), verify,
and put `coda` on your `PATH` (`--ignore-missing` matters: the checksums
file lists all four platform binaries, you download one):

```sh
sha256sum -c --ignore-missing checksums.txt        # GNU coreutils (Linux)
shasum -a 256 -c --ignore-missing checksums.txt    # macOS
install -m 0755 coda-linux-amd64 /usr/local/bin/coda   # as root; or mv it onto your PATH
```

Run `coda --version`, then configure per [Configure](#configure). Run it
under your init system of choice, or a plain `systemd` unit equivalent to
what the installer writes (env-only: `CODA_HOST`, `CODA_PORT`,
`CODA_ROOTS`, `CODA_ALLOWED_HOSTS`, `CODA_CONFIG`, `CODA_DB_PATH`). Set
`CODA_HOST=127.0.0.1` for loopback only.

### Build from source

Requires [Go](https://go.dev) (developed with 1.27.4) — no cgo:

```sh
git clone https://github.com/PPabloMunoz/coda && cd coda
go build -o coda ./cmd/coda                        # dev build
CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o coda ./cmd/coda
# or: just build / just build-prod / just run
```

See [CONTRIBUTING.md](../CONTRIBUTING.md) for development setup.

### First run

Coda creates `config.yaml` on first start (per-OS path in
[Data locations](#data-locations)). When no roots are configured and the
library is still empty, the web UI opens a **setup wizard** instead: browse
this machine's folders to pick your music directories, review the remaining
settings, and finish — the first scan queues itself. **Skip for now** parks
the wizard for that browser session; it returns on the next visit until
folders are configured. (Installer installs that pass `--roots`, and
`CODA_ROOTS` deployments, skip the wizard entirely.) You can also hand-edit
`roots` in the file, validate with `coda --check-config`, and reopen the
wizard anytime from **Settings → Run setup wizard**. Then add artists by
MusicBrainz ID (each import queues a background discography import), and
open **Link** to attach unlinked files to release tracks — linking writes
standard tags, embeds the cover, and moves the file into
`<root>/<Artist>/<Album>/` (see [Library](#library)).

## Configure

Coda reads a small YAML file plus environment variables. Precedence:
command-line flags, then environment, then the config file.

### Config file

Override the location with `CODA_CONFIG` or `coda --config /path/to/config.yaml`.
The file created on first run is commented and carries a
`# yaml-language-server: $schema=…` directive pointing at
[`config.schema.json`](../config.schema.json), so supporting editors
validate it and offer completions. The schema is editor aid only —
Coda's own validation at startup is authoritative. Minimal shape:

```yaml
host: ""            # empty = all interfaces; 127.0.0.1 = loopback only
port: 8687
roots:
  - /absolute/path/to/music
allowed_hosts: []   # extra accepted Host names (see below)
scan_timeout: 10m   # Go duration bounding the whole scan
autolink_workers: 2 # parallel file rewrites, 1-8 (1 = serial)
```

Validation: unknown keys are rejected by name (strict decoding — a typo
like `prt:` fails loudly instead of being ignored); `host` must be empty
or a bare hostname/IP (`127.0.0.1`, `::1`) — `host:port` is rejected; `port`
1–65535; `scan_timeout` a positive Go duration; `autolink_workers` 1–8;
each root an absolute path to an existing directory, duplicates and
nested roots rejected, symlinks resolved. `allowed_hosts` entries must be
bare hostnames/IPs (lowercased, trailing dots stripped, duplicates
collapsed); empty entries, `*`, URLs, paths, and `host:port` are rejected.

### Settings page

The **Settings** tab edits the same file values without a terminal. Saving
rewrites `config.yaml` atomically (comments and key order preserved) after
running the exact startup validation above — invalid values are rejected
with the reason and the file is left untouched.

Most changes apply live, no restart needed: `roots` (a scan is queued when
they change; removed roots hide their files immediately), `allowed_hosts`,
`scan_timeout`, and `autolink_workers`. `host` and `port` are saved but
only take effect on restart — the page flags them as restart-required
until then, since the listener is never rebound under a running server.

Where a `CODA_*` environment variable overrides a key, the page shows both
the file value and the effective value and warns that the environment wins
— including after a restart. This matters most in Docker, where the image
sets `CODA_ROOTS` and `CODA_PORT`: edit those in your compose file instead
of expecting the page (or the file) to win. Like the rest of Coda there is
no authentication; run it on trusted networks only (see
[Host allowlist](#host-allowlist)).

### Host allowlist

Coda has no authentication, so it checks the `Host` header as
DNS-rebinding mitigation (port ignored). Accepted: `localhost`, any IP
literal, the configured `host` (unless empty/wildcard), or a name in
`allowed_hosts`/`CODA_ALLOWED_HOSTS`. Anything else answers
`421 INVALID_HOST`. Behind a reverse proxy, list the public hostname:

```yaml
host: "127.0.0.1"
allowed_hosts:
  - coda.example.com
```

Direct-IP access never needs listing. If the UI shows `421`, add the name
you browse by ([troubleshooting](#troubleshooting)).

### Environment variables

| Variable | Meaning |
| --- | --- |
| `CODA_CONFIG` | config file path (`--config` wins) |
| `CODA_HOST` | listen address, bare hostname/IP; empty keeps the file's `host`; empty file value = all interfaces |
| `CODA_PORT` | server port (1–65535), wins over the file |
| `CODA_ROOTS` | music roots, **replaces** the file's `roots`; OS path list (`:`-separated, `;` on Windows); empty entries dropped |
| `CODA_ALLOWED_HOSTS` | extra Host-allowlist names, **replaces** the file's `allowed_hosts`; comma-separated; empty keeps the file's list |
| `CODA_SCAN_TIMEOUT` | scan bound as Go duration (`15m`); empty keeps the file's |
| `CODA_AUTOLINK_WORKERS` | auto-link parallelism 1–8; empty keeps the file's |
| `CODA_DB_PATH` | SQLite database path (`covers/`, `coda.db.lock`, and `coda.db.bak-*` sidecars land next to it) |
| `CODA_DEBUG` / `CODA_LOG_LEVEL` | debug logs on stderr (`1`/`true`/`yes`/`on`, resp. `debug`) |
| `GIN_MODE` | `debug` opts back into Gin's debug route dump; release is the default |

```sh
CODA_PORT=8687 CODA_ROOTS=/music:/other coda --check-config
```

### `--check-config`

Prints the resolved configuration (host, port, listen address, roots,
allowed hosts, timeouts, DB/covers/lock paths) and exits without starting
or opening the database — the first thing to run when config seems off:

```sh
$ coda --check-config
coda 0.3.1
host: 127.0.0.1
port: 8687
listen: 127.0.0.1:8687
roots: 2
  - /music
  - /other
allowed_hosts: 1
  - coda.lan
scan_timeout: 10m0s
autolink_workers: 2
db: /home/you/.local/share/coda/coda.db
covers: /home/you/.local/share/coda/covers
lock: /home/you/.local/share/coda/coda.db.lock
```

Run it the way the service runs (same env/user) when debugging a server
install — from a root shell it resolves root's own default paths instead
of the service's. An empty `host` prints `host: (all interfaces)` and
`listen: :8687`.

### Docker Compose variables

| Variable | Default | Meaning |
| --- | --- | --- |
| `PUID` / `PGID` | `1000` | user/group the container runs as; must own `music/` and `data/` on the host |
| `MUSIC_DIR` | `./music` | host path mounted at `/music` |
| `DATA_DIR` | `./data` | host path mounted at `/data` (config, DB, covers) |
| `CODA_PORT` | `8687` | host-side port of the published mapping |
| `CODA_BIND_ADDR` | `127.0.0.1` | host interface to publish on; `0.0.0.0` exposes Coda to the LAN (trusted networks only) |
| `CODA_TAG` | `latest` | image tag (`latest`, `0.3`, `0.3.5`) |

### Data locations

| | Config | Database + covers |
| --- | --- | --- |
| macOS | `~/Library/Application Support/Coda/config.yaml` | same dir |
| Linux | `~/.config/coda/config.yaml` | `~/.local/share/coda/` (or `$XDG_DATA_HOME/coda/`) |
| Windows | `%APPDATA%\Coda\config.yaml` | `%LOCALAPPDATA%\Coda\` |
| Docker | `/data/config.yaml` | `/data/` |
| Installer (system) | `/etc/coda/config.yaml` | `/var/lib/coda/` |
| Installer (`--user-install`) | `~/.local/share/coda/config.yaml` (or `$XDG_DATA_HOME/coda/`) | same dir |

Inside the state dir: `coda.db` (SQLite, WAL mode, with `coda.db-wal`/
`-shm` sidecars while running), `coda.db.lock` (single-instance guard),
`coda.db.bak-<version>` pre-migration snapshots,
`covers/` (one normalized JPEG per release plus `artist-<mbid>.jpg`
photos), and `config.yaml`. Everything except the database and covers is
disposable — files are read from your roots, covers re-fetched, config
regenerated.

## Library

What the scan does, how files are laid out, and exactly which tags Coda
writes. Scans, unlinking, and deleting artists/release groups never delete
an audio file; only the explicit file delete on an unlinked file does. That
delete also removes the file's folder when it leaves it empty — immediate
parent only, and only when nothing else (another file, a sidecar, a
subfolder) remains in it; the library root itself is never removed.

### Scanning

Coda scans at startup, every 6 hours, and on demand:

```sh
curl -X POST localhost:8687/api/v1/scan                        # 202, background
curl -X POST 'localhost:8687/api/v1/scan?force_prune=true'     # clear an emptied root
```

A scan:

- Walks each root and records every supported audio file. Symlinks are
  never followed, and hidden files/dirs (names starting with `.`) are
  skipped, so tag-write temp copies and trash stay out of the library.
- Syncs the database by absolute path in streamed batches. Settled files
  (same size+mtime with stored tag evidence) skip the tag read, so an
  unchanged library parses nothing; rows for vanished files are pruned.
  A file moved outside Coda re-appears at its new path and auto-links
  again if its tags still carry the release-track MBID.
- Fails safe per root: an incomplete walk never prunes, and a complete
  walk yielding zero files keeps its rows (with a log warning) instead of
  wiping links for an unmounted drive — unless `?force_prune=true`.
  Unreadable files are logged/counted with their existing link preserved.
- Auto-links exactly-identifiable files: a tag MBID resolving to a known
  track gets the manual-link treatment (tags rewritten, cover embedded
  in one atomic rewrite, file moved to its canonical path), with up to
  `autolink_workers` files in parallel. Everything else waits for the
  link wizard — nothing is guessed.
- Offers a targeted rescan of unlinked files (**Rescan unlinked**,
  `POST /scan/unlinked`): re-reads changed tags and retries auto-linking
  without walking the roots, so newly imported tracks link from stored
  evidence. It discovers no new/moved files and never prunes.
- If the scan errors, the API keeps serving the previous database state.

A scan never touches the network (covers are fetched on demand); staleness
temp copies older than 24h are swept at scan start. Budget: 10 min for a
scan (`scan_timeout`), 30 min for a discography import.

### Library layout

Linked files move to `<root>/<Artist>/<Album>/NN_Title.ext`
(`DD-TT_Title.ext` when the release has multiple discs). The artist folder
is the canonical MusicBrainz name of the first artist of the release-group
credit (falling back to release, then track credit) — not the per-release
credited spelling, so one artist MBID maps to one folder even when releases
credit variants (e.g. "Anuel AA" vs "Anuel"); tags keep the full credit.
Names are sanitized:
accented letters fold to their base letters (`ñ` → `n`, `á` → `a`, `ç` →
`c`; letters without a decomposition like `ß`/`ø` and non-Latin scripts are
kept), `/`/`\` and `:*?"<>|`/controls become `_`, spaces become `_`, leading/
trailing dots/underscores trimmed, repeats collapsed, Windows reserved
device names (`CON`, `COM1`, …) gain a trailing `_`, segments capped at
100 bytes (UTF-8 safe). Only folder/file names fold — tags always keep the
real spelling. Because sinking accents can make distinct names coincide
(`José` and `Jose` share a folder), files that would land on the same
destination cannot overwrite each other: an occupied destination refuses
with `409` and the source is untouched — Coda never overwrites; moves use
no-replace semantics (hard link plus `O_EXCL` copy fallback across
filesystems). A successful move also removes the source album/artist
folders when the move leaves them empty (never your root).

Files linked before this folding existed sit in accented folders; the next
scan heals them to their canonical folded path (move + tag rewrite), then
re-scan Navidrome so it drops the old paths. Unlinked files (no resolvable
MusicBrainz ID in their tags) are renamed in place on scan instead: the
folder structure is kept and each directory/file name is folded, with the
database path updated to match. Only tracked audio files move — sidecars
and other non-audio files stay where they are (and keep their folder from
being swept). The first such scan rewrites
every affected file once, so very large libraries may want a larger
`scan_timeout`. Stale paths the sanitizer would not change (e.g. a
credited-spelling folder from before the canonical-artist rule) still heal
via **Refresh tags** on the artist/release-group page.

### Supported formats

aac, aif, aiff, alac, ape, flac, m4a, m4b, mp3, mpc, oga, ogg, opus, wav,
wma, wv

### Tags

Linking writes exactly these standard keys, plus the release cover as the
front-cover picture. Unlinking clears exactly those keys and the embedded
cover; every other frame is preserved.

| Key | Content | Key | Content |
| --- | --- | --- | --- |
| `TITLE` | track title | `MUSICBRAINZ_ALBUMID` | release MBID |
| `ALBUM` | album (release) title | `MUSICBRAINZ_RELEASEGROUPID` | release-group MBID |
| `ARTIST` | artist display string | `MUSICBRAINZ_ARTISTID` | artist MBIDs |
| `ARTISTS` | per-artist credit list | `MUSICBRAINZ_ALBUMARTISTID` | album-artist MBIDs |
| `ALBUMARTIST` | album-artist display string | `RELEASETYPE` | release type (album, ep, …) |
| `ALBUMARTISTS` | per-artist album credit list | `RELEASESTATUS` | release status (official, …) |
| `TRACKNUMBER` | track number | `MUSICBRAINZ_TRACKID` | recording MBID |
| `DISCNUMBER` | disc number | `MUSICBRAINZ_RELEASETRACKID` | release-track MBID (auto-link keys on this) |
| `DATE` | release date | | |

All writes go through a same-directory hidden temp copy
(`.coda-tag-*` + original extension) and atomic rename, preserving
permission bits (and best-effort uid/gid on Unix), so a crash mid-write
cannot corrupt a file. Manual link, refresh, and scan auto-link share one
pipeline: move first (no-replace), then tags + cover in a single rewrite,
then record the DB link; a failed later step moves the file back.

Switching a group's saved release preserves links by recording MBID +
disc/position (non-matching files unlink); the artist/release-group pages
offer **Refresh group…** to re-fetch the group's saved release from
MusicBrainz and **Refresh tags…** to rewrite every linked file, and an unlinked
file whose tags name a release group + release offers **Use tagged
release** — refused while the group's saved release still has linked
files, and the file itself stays unlinked. Details and status codes are
in [api.md](api.md).

### Custom covers

Hover the hero image on artist/release-group pages for refresh, upload
(JPEG/PNG/WebP ≤15MB), and remove actions; a badge shows the art's source.
Every image — provider, URL import, or upload — is normalized before
caching (1200px longest side, transparency flattened onto white, JPEG
quality 85). No rescan needed: the next cover request serves it.
Release-cover upload/refresh/removal also queues a background re-embed
(or clear) into the release's linked files. When no provider has art the
miss is remembered (retry at 6h, doubling to 7 days) instead of hammering
providers; an explicit refresh bypasses the wait. Artist photos are
display-only and never embedded into audio files.

### Root and artist lifecycle

- Removing a root from config hides its files (`active=0`); rows and links
  are kept and restored verbatim when the root is re-added at the same
  canonical path.
- Deleting an artist removes groups with no other library artist, unlinks
  its files, and leaves audio files/tags untouched; shared groups survive
  for the other artist's "appears in". `?permanent=true` tombstones the
  artist (and a group, likewise) so imports/re-adds can't resurrect it
  until allowed again under **Permanently deleted**; deleting during an
  in-flight import cancels the import.
- Adding a single release group by MBID stores it with its earliest
  release (earliest official, else earliest of any status); its credited
  artist must already be in the library. Skipping a group
  (`active=0`) keeps its rows but excludes it from linked/total counts.
- The Release groups page lists groups most-recently-added first
  (`created_at` set on insert, never bumped by re-imports/switches).
- The Artists, Release groups, Unlinked, All files, and Permanently
  deleted pages remember their view choices (type/completeness, sort,
  per-page size, page position) in the browser's local storage, so
  revisiting a page restores the last view. The typed search text is
  kept only for the tab session, in session storage, so a stale query
  never greets a fresh visit; it survives reloads within the tab. URL
  parameters still win when present (shared links keep working);
  **Reset filters** in each toolbar clears the saved view back to
  defaults. Both stores are per browser — clear site data to forget
  the remembered choices everywhere.
- Clicking a file card on **All files** opens its details in a popup —
  release-group cover art, link/track info, audio quality (format +
  bitrate, sample rate, channels, bit depth, duration, read at scan time),
  stats, and the Refresh tags / Unlink / Delete actions — instead of
  navigating to a separate page. The same popup opens from Unlinked
  filenames and from a file on the release-group page; the standalone
  file page remains for direct links. (The first scan after upgrading
  re-reads every file once to backfill quality.)
- Background jobs: daily prune of trackless collaboration-only artists,
  weekly purge of soft-deleted artists with no credits, Friday 03:00
  discography refresh (one import per library artist).

### What Coda never does

- Never deletes an audio file except via the explicit **Delete file** on an
  unlinked file (`DELETE /files/:id`).
- Never overwrites a file at a destination path (`409` instead).
- Never guesses a link: only exact MBID matches auto-link.

### Using Coda with Navidrome

Coda's job is to make files carry correct, standard tags so players like
[Navidrome](https://www.navidrome.org) show the right metadata — nothing
written is player-specific (see [Tags](#tags) for the full key list).

- Point Navidrome's music folder at the same directory (or a parent of
  your Coda roots), let Coda manage tags, and don't edit the same files
  with two taggers at once.
- **Rescan Navidrome after linking** (or any scan that moved files) so it
  picks up new paths/tags.
- Covers are embedded as the front-cover picture (1200px JPEGs), so
  Navidrome shows art without sidecar files; cover upload/refresh/removal
  in Coda re-embeds/clears linked files in the background — rescan after.
- `ARTIST`/`ALBUMARTIST` keep display strings; `ARTISTS`/`ALBUMARTISTS`
  carry per-artist lists; how a player combines them is up to the player.
- The generated placeholder sleeve in Coda's UI is browser-side only —
  nothing is written to your library for unlinked files.

## Operate

Day-to-day care: backups, upgrades, logs, and what to check when something
looks wrong.

### Backup and restore

Stop Coda first so the WAL is checkpointed, then copy the state directory
(`cp -a /var/lib/coda /backup/coda-$(date +%F)` for installer installs;
the `data/` dir for Docker). To back up a live database without stopping,
use SQLite's online backup: `sqlite3 …/coda.db ".backup '/backup/coda.db'"`.
Restore by stopping Coda, replacing the directory contents, and starting
again. Covers can be omitted from a backup — missing ones are re-fetched
lazily and stale ones swept by cover GC on the next scan.

### Automatic pre-migration backup

Before applying pending schema migrations at startup, Coda snapshots the
database to `coda.db.bak-<schema-version>` next to it (a consistent
`VACUUM INTO` copy, safe with WAL active). One snapshot per version, never
overwritten; a failed snapshot aborts startup so a migration never runs
unprotected. To roll back after a bad migration: stop Coda, replace
`coda.db` with the `coda.db.bak-*` copy, restore the previous binary, and
start again. Old snapshots can be removed by hand once you're happy.

### Upgrades

Migrations run automatically at startup (forward-only — no downgrade path
besides the snapshot rollback above). Coda is `0.x`, so before upgrading:
back up, read [CHANGELOG.md](../CHANGELOG.md) for breaking changes, then
upgrade your way (re-run installer, `docker compose pull && up -d`, or
replace the binary) and check `coda --version` plus
`GET /api/v1/health`. A failed scan after an upgrade keeps serving the
previous database state; check the logs.

### Logs

Logs go to stderr as `YYYY-MM-DD HH:MM:SS LEVEL message`; debug is off by
default (`CODA_DEBUG=1` or `CODA_LOG_LEVEL=debug` enables it).

| Install | Where |
| --- | --- |
| systemd | `journalctl -u coda -f` (user installs: `journalctl --user -u coda -f`) |
| Docker | `docker compose logs -f` |
| Manual | stderr; redirect as you like |

### Health and diagnostics

`GET /api/v1/health` answers `200 ok`. `coda --check-config` prints the
resolved config (see [Configure](#configure)) — run it the way the
service runs. `GET /api/v1/scan/status` reports the scan lifecycle with
per-phase timings and counters (a settled rescan shows `tag_reads` near 0);
the last `done`/`failed` run survives a restart. Scheduled work: scan
every 6h, orphan prune daily, inactive-artist purge weekly, discography
refresh Fridays 03:00 server-local (per-artist progress at
`GET /artists/:id/import`). Import and pending cover/relink jobs survive
restarts; scans are re-enqueued at startup.

### Troubleshooting

**Scan finds 0 files.** Check `coda --check-config` (run as the service):
roots empty or wrong? Symlinks inside a root are skipped — point roots at
real directories. Unreadable dirs mark the root's walk incomplete;
unsupported extensions are ignored (see
[Supported formats](#supported-formats)).

**Files vanished from the UI.** They were pruned (gone from disk) or their
root was removed from config (soft-hidden, restored on re-add — see
[Lifecycle](#root-and-artist-lifecycle)). A missing/unreadable root never
prunes; an emptied root keeps rows unless the prune was forced. Files
moved outside Coda re-appear and auto-link again if their tags identify
the track.

**Link fails with 409.** The destination path is occupied. Coda never
overwrites — resolve the duplicate by hand and retry.

**Permission errors on link/scan.** The service user (or `PUID:PGID` in
Docker) needs read/write on the roots — linking moves files. Fix with
`chown`.

**`preserve ownership … operation not permitted` warnings.** Expected on
NFS (especially `all_squash`) and LXC bind mounts with unmapped user
namespaces: the best-effort `chown` that keeps the original uid/gid is
denied. The write still commits and the warning is harmless as-is.

**MusicBrainz errors (502).** Upstream trouble; Coda rate-limits itself
(~1 req/1.1s) with retries. Try again later.

**Cover art missing.** Covers fetch lazily — all providers are queried
concurrently and the art is chosen in preference order (Cover Art Archive →
Deezer → iTunes; artist photos: Deezer → iTunes → Wikimedia). A no-art miss is
remembered (6h, doubling to 7 days) so pages stop hammering providers;
explicit refresh endpoints always fetch immediately (see [api.md](api.md)).

**Cover refresh fails with “An unexpected error occurred”.** That safe
message is what clients see; the server log names the release/artist,
every provider tried, and the outcome, and says whether previous cached
art was kept. Normal `404` cover misses log only with `CODA_DEBUG=1`.

**HTTP 421 host not allowed.** Your `Host` header isn't localhost, an IP,
the configured `host`, or in `allowed_hosts`. Add the browsed name and
restart; verify with `--check-config` (see [Host allowlist](#host-allowlist)).

**“Another coda instance is already running”.** A second process owns the
same data dir (`CODA_DB_PATH`). Stop the first; the lock is host-local and
does not arbitrate network filesystems.

**UI seems stale.** Check `GET /api/v1/scan/status` first, then the logs;
fix the cause and rescan (`POST /api/v1/scan`).

**Restart during an import or cover update.** Imports and pending
cover/relink jobs resume after restart (`done`/`failed` states stay
visible); an interrupted scan is not resumed — the startup scan and
scheduler re-enqueue it.
