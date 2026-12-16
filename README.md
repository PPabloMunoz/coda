<div align="center">
  <img src="docs/assets/logo.png" alt="Coda logo" width="128" />
  <h1>Coda</h1>
  <p><strong>Self-hosted music library management, done carefully.</strong></p>
  <p>Accurate metadata first. Automation only when it's trustworthy.</p>
  <p>
    <a href="https://github.com/PPabloMunoz/coda/actions/workflows/ci.yml"><img src="https://github.com/PPabloMunoz/coda/actions/workflows/ci.yml/badge.svg" alt="CI" /></a>
    <a href="https://github.com/PPabloMunoz/coda/releases"><img src="https://img.shields.io/github/v/release/PPabloMunoz/coda" alt="Release" /></a>
    <a href="LICENSE"><img src="https://img.shields.io/badge/license-GPL--3.0-blue" alt="License: GPL v3" /></a>
    <a href="https://github.com/PPabloMunoz/coda/pkgs/container/coda"><img src="https://img.shields.io/badge/image-ghcr.io-blue" alt="ghcr.io image" /></a>
  </p>
</div>

> Early prototype (`0.x`) — expect breaking changes. Read the
> [changelog](CHANGELOG.md) and back up before upgrading
> ([how](docs/guide.md#backup-and-restore)).

## What is Coda

Coda is open-source, self-hosted music library management software. It
takes inspiration from [Lidarr](https://lidarr.audio/),
[MusicBrainz Picard](https://picard.musicbrainz.org/), and the self-hosted
music ecosystem (e.g. Navidrome) — with a narrower focus: a library and
metadata you can trust.

Coda scans audio files from your configured folders into a local SQLite
database and serves them over a small HTTP API plus an embedded web UI.
The scan auto-links files whose tags already carry a MusicBrainz
release-track ID: those get their tags rewritten, the cover embedded, and
the file moved to its canonical library path. Everything ambiguous waits
for review in the link wizard — nothing is guessed. The full read/write
contract is in the [guide](docs/guide.md#library).

<p align="center">
  <img src="docs/assets/screenshot-artists.png" alt="Coda artist grid" width="800" />
</p>
<p align="center">
  <img src="docs/assets/screenshot-artist.png" alt="Artist page with release groups" width="49%" />
  <img src="docs/assets/screenshot-link.png" alt="Link wizard with a suggested match" width="49%" />
</p>

## Features

- Files-only by design: one static Go binary, one SQLite file, no
  downloads, no download clients, no automation.
- MusicBrainz-backed: artists imported by MBID, discography cached
  locally, refreshes rate-limited and retried.
- Link files to release tracks: standard tags written, front cover
  embedded, files moved to `<root>/<Artist>/<Album>/`.
- Works with Navidrome and other tag-aware players
  ([guide](docs/guide.md#using-coda-with-navidrome)).
- Cover art from Cover Art Archive, Deezer and iTunes; artist photos from
  Deezer and Wikimedia Commons. Custom JPEG/PNG/WebP uploads replace the
  cached art (release uploads re-embed into linked files); covers can also
  be removed entirely from the hero image overlay.
- Embedded web UI: plain HTML/CSS/JS, no build step, no Node.

## Install

Debian server (Debian and Debian-based distros with systemd):

Recommended — system install (needs `sudo`):

```sh
curl -fsSL https://raw.githubusercontent.com/PPabloMunoz/coda/main/scripts/install.sh | sudo bash
```

No root — installs a user service for your own account instead:

```sh
curl -fsSL https://raw.githubusercontent.com/PPabloMunoz/coda/main/scripts/install.sh | bash -s -- --user-install --roots /mnt/music
```

Install flags (after `bash -s --` when piping, or pass to
`./scripts/install.sh` from a clone):

- `--roots PATHS` — music dirs, `:`-separated; written into the config (each must already exist)
- `--port PORT` — listen port (default `8687`)
- `--user USER` / `--group GROUP` — system service account / supplementary library group (defaults: `coda` user)
- `--user-install` — no root/sudo: binary in `~/.local/bin`, `systemctl --user` unit
- `--start` — start now (default: enable only — edit the config, then start)
- `--no-systemd` — binary only, no service setup

Always installs the latest release; the service is enabled but not
started until roots are configured. Details in the [guide](docs/guide.md#install).

Docker:

```sh
mkdir -p music data
PUID=$(id -u) PGID=$(id -g) docker compose up -d
```

macOS, Windows (build from source), and every other option:
the [guide](docs/guide.md#install). Releases are published for
`linux` and `darwin` on `amd64` and `arm64`; there are no prebuilt
Windows binaries.

## Quick start

1. Point Coda at your library (`roots` in `config.yaml`, or
   `CODA_ROOTS=/music:/other`; validate with `coda --check-config`) —
   see [Configure](docs/guide.md#configure).
2. Open `http://localhost:8687` and add artists by MusicBrainz ID.
3. Open **Link** to attach unlinked files to release tracks.

## Documentation

| | |
| --- | --- |
| [Guide](docs/guide.md) | install, configuration, library behaviour, Navidrome, operations |
| [API](docs/api.md) | routes, parameters, envelopes, errors |
| [Contributing](CONTRIBUTING.md) | development setup and how the code fits together |

## Contributing

Issues and pull requests are welcome — see
[CONTRIBUTING.md](CONTRIBUTING.md) for scope, setup, and the PR workflow.
In short: files-only scope, small focused PRs, Conventional Commit titles,
and the full gate before pushing:

```sh
just check
```

Security issues go through [SECURITY.md](SECURITY.md). Note that Coda has
no authentication — bind it to loopback (`host: 127.0.0.1`) or run it
behind a reverse proxy, and keep it off the public internet.

## License

Copyright (C) 2026 Pablo Muñoz.

Coda is free software: you can redistribute it and/or modify it under the
terms of the GNU General Public License as published by the Free Software
Foundation, either version 3 of the License, or (at your option) any later
version. See [LICENSE](LICENSE) for the full text.
