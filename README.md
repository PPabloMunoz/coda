<div align="center">
  <img src="docs/assets/logo.png" alt="Coda logo" width="128" />
  <h1>Coda</h1>
  <p><strong>Self-hosted music library management, done carefully.</strong></p>
  <p>
    <a href="https://github.com/PPabloMunoz/coda/actions/workflows/ci.yml"><img src="https://github.com/PPabloMunoz/coda/actions/workflows/ci.yml/badge.svg" alt="CI" /></a>
    <a href="https://github.com/PPabloMunoz/coda/releases"><img src="https://img.shields.io/github/v/release/PPabloMunoz/coda" alt="Release" /></a>
    <a href="LICENSE"><img src="https://img.shields.io/badge/license-GPL--3.0-blue" alt="License: GPL v3" /></a>
  </p>
</div>

> Early prototype (`0.x`) — expect breaking changes. See the
> [changelog](CHANGELOG.md) and [back up](docs/guide.md#backup-and-restore)
> before upgrading.

## What is Coda

Coda scans audio files from your configured folders into a local SQLite
database and serves them in an embedded web UI. Files whose tags already
carry a MusicBrainz release-track ID are auto-linked: tags are rewritten,
the cover is embedded, and the file moves to its canonical library path.
Everything ambiguous waits for review in the link wizard — nothing is
guessed. The full behavior is in the [guide](docs/guide.md#library).

<p align="center">
  <img src="docs/assets/screenshot-artists.png" alt="Coda artist grid" width="800" />
</p>

## Features

- **Files only** — one static Go binary, one SQLite file. No downloads,
  download clients, or automation.
- **MusicBrainz metadata** — import artists by MBID; discographies are
  cached locally and refreshed in the background.
- **Linking you can trust** — standard tags written back, front cover
  embedded, files moved to `<root>/<Artist>/<Album>/`. Ambiguous files
  are never guessed.
- **Artwork** — covers from Cover Art Archive, Deezer, and iTunes;
  artist photos from Deezer and Wikimedia Commons; custom uploads
  supported.
- **Navidrome-friendly** — standard tags only, so other tag-aware
  players see the same library ([guide](docs/guide.md#using-coda-with-navidrome)).

## Install

Debian server (Debian and derivatives with systemd) — recommended,
needs `sudo`:

```sh
curl -fsSL https://raw.githubusercontent.com/PPabloMunoz/coda/main/scripts/install.sh | sudo bash
```

No root — installs a user service instead:

```sh
curl -fsSL https://raw.githubusercontent.com/PPabloMunoz/coda/main/scripts/install.sh | bash -s -- --user-install --roots /mnt/music
```

The script enables the service but does not start it until roots are
configured. All install flags are in the [guide](docs/guide.md#install).

Docker, from the repo root:

```sh
mkdir -p music data
PUID=$(id -u) PGID=$(id -g) docker compose up -d
```

Manual binary, macOS, and build-from-source (including Windows) are in
the [guide](docs/guide.md#install).

> Coda has no authentication — bind it to loopback or run it only on a
> trusted LAN, ideally behind a reverse proxy.

## Quick start

1. Pick your music folders: the setup wizard on first open, or `roots`
   in `config.yaml` / `CODA_ROOTS`; validate with `coda --check-config`
   — see [Configure](docs/guide.md#configure).
2. Open `http://localhost:8687` and add artists by MusicBrainz ID.
3. Open **Link** to attach unlinked files to release tracks.

## Documentation

- [Guide](docs/guide.md) — install, configuration, library behaviour,
  operations
- [API](docs/api.md) — HTTP routes, parameters, errors
- [Contributing](CONTRIBUTING.md) — development setup and PR workflow
- [Changelog](CHANGELOG.md) — release notes

Issues and pull requests are welcome — see
[CONTRIBUTING.md](CONTRIBUTING.md). Security issues go through
[SECURITY.md](SECURITY.md).

## License

Coda is free software under the GPL-3.0-or-later. See [LICENSE](LICENSE).
