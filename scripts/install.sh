#!/usr/bin/env bash
# Coda installer for Debian and Debian-based distros (systemd) on amd64/arm64.
#
# System install (default, run as root via sudo or a root shell):
#   curl -fsSL https://raw.githubusercontent.com/PPabloMunoz/coda/main/scripts/install.sh | sudo bash
#   sudo bash -s -- --roots /mnt/music --port 8687    (with options, note the separator)
#   sudo ./scripts/install.sh --roots /mnt/music:/mnt/other
#
# User install (no root, run as your normal user):
#   curl -fsSL .../scripts/install.sh | bash -s -- --user-install --roots /mnt/music
#
# What it does: downloads the release binary + checksums.txt, verifies the
# checksum, and installs it atomically. Unless --no-systemd is passed it
# also writes the systemd unit (system: dedicated coda service user;
# --user-install: systemctl --user as you). The unit is enabled but NOT
# started until roots are configured in the config file — pass --start to
# start it right away. On Debian without systemd running it installs the
# binary only.
#
# What it does NOT do: fix your system. A missing tool, a missing music dir,
# a bad flag, or a permission problem is reported as an error — you fix it
# and re-run. Re-running upgrades in place: it stops nothing that is not
# running, swaps the binary atomically, keeps the previous port, roots,
# data dir and user from the installed unit/config, and restarts the
# service only if it was running (or --start is passed).
#
# Coda has no authentication and listens on all interfaces by default: only
# run it on trusted LANs, or set host: 127.0.0.1 in the config file (or
# CODA_HOST) and put it behind a reverse proxy (see docs/guide.md).
set -euo pipefail

# Everything lives in main() and is only called on the last line, so a
# truncated download piped into bash can never execute a partial script.
main() {
REPO="PPabloMunoz/coda"
BIN_NAME="coda"

# Empty means "not passed": on re-run the value is kept from the previously
# installed unit/config, falling back to the built-in defaults.
PORT=""
PORT_PASSED=0
ROOTS=""
DATA_DIR=""
SERVICE_USER=""
SERVICE_GROUP_FLAG=""
USER_INSTALL=0
WITH_SERVICE=1
WITH_START=0

usage() {
  cat <<'EOF'
Usage: install.sh [options]

System install (run as root, e.g. via sudo) or --user-install (run as your
normal user). The service is enabled but not started until roots are set
in the config file; pass --start to start it now. Re-running upgrades in
place and keeps previous port, roots, data dir and user; a flag you pass
overrides it.

Options:
  --port PORT       port coda listens on (default: 8687)
  --roots PATHS     music dirs, ':'-separated (default: none yet; written
                    into the config file, each path must already exist)
  --user USER       system installs: service user to create/run as
                    (default: coda, never root)
  --group GROUP     system installs: existing group added via
                    SupplementaryGroups (e.g. your music library group)
  --user-install    install for the invoking user instead of system-wide:
                    binary in ~/.local/bin, systemctl --user unit, state
                    under the XDG data dir. Must run without sudo/root.
  --start           start the service now (default: enable only; a running
                    service is restarted for upgrades either way)
  --no-systemd      install the binary only, skip service setup
  --help            print this and exit

Always installs the latest release. To pin a version, use the manual
binary install from docs/guide.md instead. The state dir is fixed
(/var/lib/coda, or the XDG data dir for --user-install); on upgrades an
existing DB found via the old unit keeps its location.
EOF
}

log() {
  printf '%s\n' "$*"
}

fail() {
  printf 'error: %s\n' "$*" >&2
  exit 1
}

have() {
  command -v "$1" >/dev/null 2>&1
}

# True when $1 contains a newline; such values can never be written to the
# unit or config file, so they are rejected up front.
has_newline() {
  case "$1" in
  *"
"*) return 0 ;;
  *) return 1 ;;
  esac
}

# True when $1 contains a character that would break the systemd unit or
# the generated config. The installer does not escape anything — it rejects.
has_bad_char() {
  case "$1" in
  *\"* | *\\* | *'$'* | *'`'* | *%*) return 0 ;;
  *) return 1 ;;
  esac
}

# Reject one flag value ($1=name, $2=value) before anything else happens.
check_value() {
  if has_newline "$2"; then
    fail "$1 must not contain a newline"
  fi
  if has_bad_char "$2"; then
    fail "$1 must not contain '\"', '\\', '\$', backtick or '%'"
  fi
}

# First capture of sed expression $1 in file $2, or empty. Never fails the
# script under pipefail (a missing file/entry is a normal "not set" here).
sed_first() {
  sed -n "$1" "$2" 2>/dev/null | head -n 1 || true
}

# Print each entry of $2 (split on $1) as a quoted YAML list item.
yaml_items() {
  local IFS="$1" item
  local -a parts=()
  read -ra parts <<<"$2" || true
  for item in "${parts[@]}"; do
    item="${item#"${item%%[! ]*}"}"
    item="${item%"${item##*[! ]}"}"
    [ -n "$item" ] && printf '  - "%s"\n' "$item"
  done
}

# Print the roots listed in config $1 as one ':'-joined line (block or
# flow style), or nothing. Used on re-runs to recover the effective roots
# for unit hardening/existence checks when neither --roots nor the old
# unit's CODA_ROOTS provides them. Read-only; the file is never rewritten
# from this.
config_roots() {
  awk '
    function emit(v) { gsub(/^[[:space:]]+|[[:space:]]+$/, "", v); gsub(/^"|"$/, "", v); if (v != "") print v }
    /^roots:/ {
      if ($0 ~ /\[[^]]*\]/) {
        s = $0; sub(/^[^[]*\[/, "", s); sub(/\]$/, "", s)
        n = split(s, parts, ",")
        for (i = 1; i <= n; i++) emit(parts[i])
        inr = 0
      } else { inr = 1 }
      next
    }
    inr && /^[^[:space:]-]/ { inr = 0 }
    inr && /^[[:space:]]*-[[:space:]]*/ { v = $0; sub(/^[[:space:]]*-[[:space:]]*/, "", v); emit(v) }
  ' "$1" | paste -sd: - || true
}

# Write the initial config (only when absent). EXISTING_HOST /
# EXISTING_ALLOWED_HOSTS come from a previous unit (migration) and are
# empty on a fresh install.
write_initial_config() {
  {
    printf '# yaml-language-server: $schema=https://raw.githubusercontent.com/PPabloMunoz/coda/main/config.schema.json\n'
    printf '# Coda configuration. Set roots to your music directories (absolute\n'
    printf '# paths), validate with: CODA_CONFIG=%s coda --check-config\n' "$CONFIG_PATH"
    printf 'host: "%s"\n' "$EXISTING_HOST"
    printf 'port: %s\n' "$PORT"
    if [ -n "$ROOTS" ]; then
      printf 'roots:\n'
      yaml_items ':' "$ROOTS"
    else
      printf 'roots: []\n'
    fi
    if [ -n "$EXISTING_ALLOWED_HOSTS" ]; then
      printf 'allowed_hosts:\n'
      yaml_items ',' "$EXISTING_ALLOWED_HOSTS"
    else
      printf 'allowed_hosts: []\n'
    fi
    printf 'scan_timeout: 10m\n'
    printf 'autolink_workers: 2\n'
  } >"$CONFIG_PATH" || fail "cannot write $CONFIG_PATH"
}

# One-time migration of a copied legacy config: fill roots/host/
# allowed_hosts from the old unit when the copied file still has the
# generated empty defaults, and apply an explicit --port. An existing
# non-empty value in the file always wins.
inject_config_values() {
  local inj_roots="" inj_allowed=""
  if [ -n "$ROOTS" ]; then inj_roots="$(yaml_items ':' "$ROOTS")"$'\n'; fi
  if [ -n "$EXISTING_ALLOWED_HOSTS" ]; then inj_allowed="$(yaml_items ',' "$EXISTING_ALLOWED_HOSTS")"$'\n'; fi
  INJ_ROOTS="$inj_roots" INJ_ALLOWED="$inj_allowed" INJ_HOST="$EXISTING_HOST" \
  INJ_PORT="$PORT" INJ_PORT_PASSED="$PORT_PASSED" awk '
    BEGIN {
      roots = ENVIRON["INJ_ROOTS"]; allowed = ENVIRON["INJ_ALLOWED"]
      host = ENVIRON["INJ_HOST"]; port = ENVIRON["INJ_PORT"]
      portpassed = ENVIRON["INJ_PORT_PASSED"]
      seenr = 0; seena = 0
    }
    /^roots:[[:space:]]*\[\][[:space:]]*$/ {
      seenr = 1
      if (roots != "") { print "roots:"; printf "%s", roots } else print
      next
    }
    /^roots:/ { seenr = 1; print; next }
    /^allowed_hosts:[[:space:]]*\[\][[:space:]]*$/ {
      seena = 1
      if (allowed != "") { print "allowed_hosts:"; printf "%s", allowed } else print
      next
    }
    /^allowed_hosts:/ { seena = 1; print; next }
    /^host:[[:space:]]*""[[:space:]]*$/ && host != "" { print "host: \"" host "\""; next }
    /^port:/ && portpassed == "1" { print "port: " port; next }
    { print }
    END {
      if (!seenr && roots != "") { print "roots:"; printf "%s", roots }
      if (!seena && allowed != "") { print "allowed_hosts:"; printf "%s", allowed }
    }
  ' "$CONFIG_PATH" >"$CONFIG_PATH.tmp" || fail "cannot migrate $CONFIG_PATH"
  cat "$CONFIG_PATH.tmp" >"$CONFIG_PATH" || fail "cannot migrate $CONFIG_PATH"
  rm -f "$CONFIG_PATH.tmp"
}

# Make sure a config file exists at $CONFIG_PATH: migrate the previous
# install's config (and unit-only settings) once, else write a fresh one.
# An existing $CONFIG_PATH is never rewritten.
ensure_config() {
  [ -e "$CONFIG_PATH" ] && return 0
  mkdir -p "$(dirname "$CONFIG_PATH")" || fail "cannot create $(dirname "$CONFIG_PATH")"
  if [ -n "$OLD_CONFIG" ] && [ "$OLD_CONFIG" != "$CONFIG_PATH" ] && [ -e "$OLD_CONFIG" ]; then
    cp "$OLD_CONFIG" "$CONFIG_PATH" || fail "cannot migrate config from $OLD_CONFIG to $CONFIG_PATH"
    log "migrated config: $OLD_CONFIG -> $CONFIG_PATH"
    inject_config_values
  else
    write_initial_config
  fi
}

# Atomically swap the downloaded binary into place (same-dir temp + rename,
# so a running service keeps its old binary until the rename).
install_binary() {
  local tmp_bin="${INSTALL_PATH}.tmp.$$"
  mkdir -p "$(dirname "$INSTALL_PATH")" || fail "cannot create $(dirname "$INSTALL_PATH")"
  if ! install -m 0755 "${TMP}/${ASSET}" "$tmp_bin"; then
    rm -f "$tmp_bin"
    fail "cannot install to $INSTALL_PATH"
  fi
  mv -f "$tmp_bin" "$INSTALL_PATH" || fail "cannot replace $INSTALL_PATH"
}

while [ $# -gt 0 ]; do
  case "$1" in
  --port)
    PORT="${2:?--port needs a value}"
    PORT_PASSED=1
    shift 2
    ;;
  --roots)
    ROOTS="${2:?--roots needs a value}"
    shift 2
    ;;
  --user)
    SERVICE_USER="${2:?--user needs a value}"
    shift 2
    ;;
  --group)
    SERVICE_GROUP_FLAG="${2:?--group needs a value}"
    shift 2
    ;;
  --user-install)
    USER_INSTALL=1
    shift
    ;;
  --start)
    WITH_START=1
    shift
    ;;
  --no-systemd)
    WITH_SERVICE=0
    shift
    ;;
  --help)
    usage
    exit 0
    ;;
  --)
    shift
    break
    ;;
  -*) fail "unknown flag: $1 (see --help)" ;;
  *) fail "unexpected argument: $1 (see --help)" ;;
  esac
done

# --- Mode and paths -------------------------------------------------------

if [ "$USER_INSTALL" -eq 1 ]; then
  [ "$(id -u)" -ne 0 ] || fail "--user-install runs as your normal user: re-run without sudo/root"
  if [ -n "$SERVICE_USER" ] || [ -n "$SERVICE_GROUP_FLAG" ]; then
    fail "--user/--group only apply to system installs (omit them, or drop --user-install)"
  fi
  : "${HOME:?--user-install needs HOME set}"
  INSTALL_PATH="${HOME}/.local/bin/${BIN_NAME}"
  UNIT_FILE="${HOME}/.config/systemd/user/${BIN_NAME}.service"
  SYSTEMCTL=(systemctl --user)
  SYSTEMCTL_HINT="systemctl --user"
  DEFAULT_DATA_DIR="${XDG_DATA_HOME:-${HOME}/.local/share}/coda"
  SERVICE_USER="$(id -un)"
else
  [ "$(id -u)" -eq 0 ] || fail "run as root (e.g. 'sudo bash install.sh' or 'sudo ./scripts/install.sh')"
  INSTALL_PATH="/usr/local/bin/${BIN_NAME}"
  UNIT_FILE="/etc/systemd/system/${BIN_NAME}.service"
  SYSTEMCTL=(systemctl)
  SYSTEMCTL_HINT="sudo systemctl"
  DEFAULT_DATA_DIR="/var/lib/coda"
fi

# Debian only, including derivatives (Ubuntu, Proxmox VE, Raspberry Pi OS,
# ...) which declare ID_LIKE=debian in /etc/os-release.
[ -r /etc/os-release ] || fail "cannot read /etc/os-release; this installer supports Debian only"
OS_ID="$(sed_first 's/^ID=//p' /etc/os-release)"
OS_ID_LIKE="$(sed_first 's/^ID_LIKE=//p' /etc/os-release)"
OS_ID="${OS_ID//\"/}"
OS_ID_LIKE="${OS_ID_LIKE//\"/}"
case " $OS_ID " in
*" debian "*) ;;
*)
  case " $OS_ID_LIKE " in
  *" debian "*) ;;
  *) fail "this installer supports Debian and Debian-based distros only (found ID=${OS_ID:-unknown}); use the manual binary or Docker install instead (see docs/guide.md)" ;;
  esac
  ;;
esac

OS="$(uname -s | tr '[:upper:]' '[:lower:]')"
[ "$OS" = "linux" ] || fail "this script targets Linux; on macOS grab the darwin binary or use Docker"
case "$(uname -m)" in
x86_64 | amd64) ARCH="amd64" ;;
aarch64 | arm64) ARCH="arm64" ;;
*) fail "unsupported architecture: $(uname -m) (releases exist for amd64 and arm64)" ;;
esac

# systemd is the only supported init. /run/systemd/system is the canonical
# "systemd is PID 1" test (a bare `command -v systemctl` also matches
# containers and chroots where systemd is installed but not running).
# Without systemd the binary-only mode below is forced.
if [ "$USER_INSTALL" -eq 1 ]; then
  if have systemctl; then INIT="systemd"; else INIT="none"; WITH_SERVICE=0; fi
elif [ -d /run/systemd/system ]; then
  INIT="systemd"
else
  INIT="none"
  WITH_SERVICE=0
fi

# Keep existing settings on re-run: a flag you omit falls back to the value
# in the installed unit, then to the built-in default. CODA_HOST /
# CODA_ALLOWED_HOSTS have no installer flags; when an existing unit sets
# them (added by hand), they are migrated into the config file so an
# upgrade never silently widens what the service listens on.
OLD_CONFIG=""
EXISTING_HOST=""
EXISTING_ALLOWED_HOSTS=""
PORT_FROM_UNIT=0
resolve_settings() {
  local existing_port="" existing_roots="" existing_db="" existing_user=""
  if [ -f "$UNIT_FILE" ]; then
    existing_port="$(sed_first 's/^Environment="CODA_PORT=\(.*\)"/\1/p' "$UNIT_FILE")"
    existing_roots="$(sed_first 's/^Environment="CODA_ROOTS=\(.*\)"/\1/p' "$UNIT_FILE")"
    OLD_CONFIG="$(sed_first 's/^Environment="CODA_CONFIG=\(.*\)"/\1/p' "$UNIT_FILE")"
    existing_db="$(sed_first 's/^Environment="CODA_DB_PATH=\(.*\)"/\1/p' "$UNIT_FILE")"
    existing_user="$(sed_first 's/^User=\(.*\)$/\1/p' "$UNIT_FILE")"
    EXISTING_HOST="$(sed_first 's/^Environment="CODA_HOST=\(.*\)"/\1/p' "$UNIT_FILE")"
    EXISTING_ALLOWED_HOSTS="$(sed_first 's/^Environment="CODA_ALLOWED_HOSTS=\(.*\)"/\1/p' "$UNIT_FILE")"
  fi

  if [ -z "$PORT" ]; then
    if [ -n "$existing_port" ]; then PORT="$existing_port"; else PORT="8687"; fi
  fi
  if [ -z "$ROOTS" ]; then
    # No default: the app starts fine with no roots; the written config
    # holds the roots and the user edits them there.
    ROOTS="$existing_roots"
  fi
  # The data dir is derived, not a flag: an existing install keeps its
  # DB location (custom dirs from older installers keep working), fresh
  # installs get the mode default.
  if [ -n "$existing_db" ]; then
    DATA_DIR="$(dirname "$existing_db")"
  else
    DATA_DIR="$DEFAULT_DATA_DIR"
  fi
  if [ -n "$existing_port" ] && [ "$PORT_PASSED" -eq 0 ]; then
    PORT_FROM_UNIT=1
  fi
  if [ "$USER_INSTALL" -eq 0 ] && [ -z "$SERVICE_USER" ]; then
    if [ -n "$existing_user" ]; then SERVICE_USER="$existing_user"; else SERVICE_USER="coda"; fi
  fi
}
resolve_settings

if [ "$USER_INSTALL" -eq 1 ]; then
  CONFIG_PATH="${DATA_DIR}/config.yaml"
else
  CONFIG_PATH="/etc/coda/config.yaml"
fi
DB_PATH="${DATA_DIR}/coda.db"

# Effective roots/port for hardening and the health check when neither a
# flag nor the old unit provided them: fall back to the existing config.
if [ -z "$ROOTS" ] && [ -e "$CONFIG_PATH" ]; then
  ROOTS="$(config_roots "$CONFIG_PATH")"
fi
if [ "$PORT_PASSED" -eq 0 ] && [ "$PORT_FROM_UNIT" -eq 0 ] && [ -e "$CONFIG_PATH" ]; then
  cfg_port="$(sed_first 's/^port:[[:space:]]*\([0-9][0-9]*\).*/\1/p' "$CONFIG_PATH")"
  [ -n "$cfg_port" ] && PORT="$cfg_port"
fi

# Validate every flag (and migrated unit values that will be quoted into
# the config) before touching the network or the installed binary.
check_value "--port" "$PORT"
check_value "--roots" "$ROOTS"
check_value "existing CODA_HOST" "$EXISTING_HOST"
check_value "existing CODA_ALLOWED_HOSTS" "$EXISTING_ALLOWED_HOSTS"
if [ "$USER_INSTALL" -eq 0 ]; then
  check_value "--user" "$SERVICE_USER"
  check_value "--group" "$SERVICE_GROUP_FLAG"
fi

case "$PORT" in
"" | *[!0-9]*) fail "invalid --port '$PORT' (expected 1-65535)" ;;
esac
if [ "$PORT" -lt 1 ] || [ "$PORT" -gt 65535 ]; then
  fail "invalid --port '$PORT' (expected 1-65535)"
fi

# Empty roots are fine (the user adds them to the config before starting).
# When passed, every entry must be an absolute path.
if [ -n "$ROOTS" ]; then
  case "$ROOTS" in
  :* | *: | *::*) fail "empty entry in --roots (check for '::' or leading/trailing ':')" ;;
  esac
  roots_left="$ROOTS"
  while [ -n "$roots_left" ]; do
    case "$roots_left" in
    *:*)
      r="${roots_left%%:*}"
      roots_left="${roots_left#*:}"
      ;;
    *)
      r="$roots_left"
      roots_left=""
      ;;
    esac
    [ -n "$r" ] || fail "empty entry in --roots (check for '::' or trailing ':')"
    case "$r" in
    /*) ;;
    *) fail "root must be absolute: $r" ;;
    esac
  done
fi

# Sanity-guard the derived data dir (it comes from the old unit or the
# mode default, never directly from a flag any more).
case "$DATA_DIR" in
/*) ;;
*) fail "derived data dir must be absolute: $DATA_DIR" ;;
esac
while [ "${DATA_DIR%/}" != "$DATA_DIR" ] && [ "$DATA_DIR" != "/" ]; do
  DATA_DIR="${DATA_DIR%/}"
done
[ "$DATA_DIR" = "/" ] && fail "refusing to use / as the data dir"

if [ "$USER_INSTALL" -eq 0 ]; then
  case "$SERVICE_USER" in
  "") fail "--user must not be empty" ;;
  root) fail "--user must not be root (the service must not run as root)" ;;
  esac
  if [ "${#SERVICE_USER}" -gt 32 ]; then
    fail "invalid --user '$SERVICE_USER' (max 32 characters)"
  fi
  case "$SERVICE_USER" in
  *[!A-Za-z0-9_.-]* | [-.0-9]*) fail "invalid --user '$SERVICE_USER' (letters, digits, '_', '-', '.'; must not start with '-', '.' or a digit)" ;;
  esac
  if [ -n "$SERVICE_GROUP_FLAG" ]; then
    getent group "$SERVICE_GROUP_FLAG" >/dev/null 2>&1 ||
      fail "--group '$SERVICE_GROUP_FLAG' does not exist (create it first, e.g. 'groupadd $SERVICE_GROUP_FLAG')"
  fi
fi

# Dependencies are reported, not installed. Install the missing one and re-run.
have curl || fail "need 'curl' installed (e.g. 'apt install curl')"
# sha256sum is part of coreutils, Essential on Debian — verify, don't assume.
have sha256sum || fail "need 'sha256sum' (package 'coreutils') to verify the download"

fetch() { curl -fsSL "$1" -o "$2"; }
fetch_stdout() { curl -fsSL "$1"; }

ASSET="${BIN_NAME}-${OS}-${ARCH}"
# Always the latest release, via the /latest/download/ redirect — no
# GitHub API call (and no 60/hr API rate limit). The tag is resolved
# from the redirect best-effort, for display only.
TAG="latest"
DL_TAG="latest"
effective_url="$(curl -fsSLI -o /dev/null -w '%{url_effective}' "https://github.com/${REPO}/releases/latest/download/${ASSET}" 2>/dev/null || true)"
case "$effective_url" in
*/tag/v*) TAG="${effective_url##*/tag/}" ;;
esac
log "installing ${BIN_NAME} ${TAG} (${OS}/${ARCH})..."

TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT
fetch "https://github.com/${REPO}/releases/download/${DL_TAG}/${ASSET}" "${TMP}/${ASSET}" ||
  fail "download failed for ${ASSET} (check your network)"
fetch "https://github.com/${REPO}/releases/download/${DL_TAG}/checksums.txt" "${TMP}/checksums.txt" ||
  fail "download failed for checksums.txt (check the version and your network)"
# Exact filename match (checksums.txt lines are "<hash>  <name>" or "<hash> *<name>").
awk -v a="$ASSET" '$2 == a || $2 == "*" a { print; found = 1 } END { exit !found }' \
  "${TMP}/checksums.txt" >"${TMP}/expected.sha256" || fail "no checksum entry for ${ASSET}"
(cd "$TMP" && sha256sum -c expected.sha256) || fail "checksum verification failed for ${ASSET}"

# Binary-only mode: no user, data dir creation, or service setup. The
# config file is still written/migrated so the printed run command works
# with the roots you passed instead of needing CODA_ROOTS.
if [ "$WITH_SERVICE" -eq 0 ]; then
  ensure_config
  install_binary
  # No state dir creation here: coda creates the DB parent dir itself on
  # first start, owned by whoever runs it. (ensure_config may already
  # have created it as a side effect for --user-install, where the config
  # lives inside it — that is owned by you either way.)
  if [ "$INIT" = "none" ]; then
    log "no systemd found; installed the binary only (this installer supports Debian with systemd for the service mode)."
  else
    log "installed the binary only (--no-systemd); no service was set up."
  fi
  log "run manually: CODA_CONFIG=${CONFIG_PATH} CODA_DB_PATH=${DB_PATH} ${INSTALL_PATH}"
  log "edit ${CONFIG_PATH} (roots, host) before starting; validate with CODA_CONFIG=${CONFIG_PATH} ${INSTALL_PATH} --check-config"
  log ""
  log "created:"
  log "  binary:   ${INSTALL_PATH}"
  log "  config:   ${CONFIG_PATH}"
  log "  database: ${DB_PATH} (created on first start)"
  exit 0
fi

# --- Service installs only from here on. ---

# Roots must already exist when given: Coda never creates library directories.
if [ -n "$ROOTS" ]; then
  roots_left="$ROOTS"
  while [ -n "$roots_left" ]; do
    case "$roots_left" in
    *:*)
      r="${roots_left%%:*}"
      roots_left="${roots_left#*:}"
      ;;
    *)
      r="$roots_left"
      roots_left=""
      ;;
    esac
    [ -d "$r" ] || fail "root does not exist: $r (create or mount it first, then re-run)"
  done
fi

# --user-install needs a reachable user manager; fail early and clearly
# instead of a confusing systemctl error (common over bare SSH).
if [ "$USER_INSTALL" -eq 1 ] && [ -z "${XDG_RUNTIME_DIR:-}" ]; then
  fail "systemctl --user needs a user session (XDG_RUNTIME_DIR is unset): use 'ssh -t', a login shell, or another session — or a system install with sudo"
fi

# Was the service running before we touch anything? An upgrade restarts
# it; a fresh install is enabled but deliberately not started (roots may
# still be empty, and the first scan rewrites/moves files).
WAS_ACTIVE=0
if [ "$INIT" = "systemd" ] && "${SYSTEMCTL[@]}" is-active --quiet "$BIN_NAME" 2>/dev/null; then
  WAS_ACTIVE=1
fi

SERVICE_GROUP=""
SUPPLEMENTARY_GROUP=""
if [ "$USER_INSTALL" -eq 0 ]; then
  if ! id -u "$SERVICE_USER" >/dev/null 2>&1; then
    log "creating user ${SERVICE_USER}..."
    have useradd || fail "cannot create user ${SERVICE_USER}: install 'useradd' (package 'passwd') first, or re-run with --user <existing user>"
    NOLOGIN="$(command -v nologin 2>/dev/null || true)"
    [ -n "$NOLOGIN" ] || NOLOGIN="/bin/false"
    getent group "$SERVICE_USER" >/dev/null 2>&1 || groupadd --system "$SERVICE_USER"
    useradd --system --no-create-home --shell "$NOLOGIN" -g "$SERVICE_USER" "$SERVICE_USER" ||
      fail "cannot create user ${SERVICE_USER}"
  fi
  # --user may name an existing account whose primary group differs from its name.
  SERVICE_GROUP="$(id -gn "$SERVICE_USER")" || fail "cannot read primary group of ${SERVICE_USER}"
  if [ -n "$SERVICE_GROUP_FLAG" ] && [ "$SERVICE_GROUP_FLAG" != "$SERVICE_GROUP" ]; then
    SUPPLEMENTARY_GROUP="$SERVICE_GROUP_FLAG"
  fi
fi

ensure_config

# State dir: for the default system install systemd creates and owns it
# (StateDirectory= below); everywhere else the installer creates it now.
if [ "$USER_INSTALL" -eq 1 ] || [ "$DATA_DIR" != "/var/lib/coda" ]; then
  mkdir -p "$DATA_DIR" || fail "cannot create $DATA_DIR"
  if [ "$USER_INSTALL" -eq 0 ]; then
    chown "$SERVICE_USER:$SERVICE_GROUP" "$DATA_DIR" || fail "cannot chown $DATA_DIR to ${SERVICE_USER}:${SERVICE_GROUP}"
    chmod 0750 "$DATA_DIR" || fail "cannot chmod $DATA_DIR"
  fi
fi

# The binary goes in only after every check above passed, so an invalid
# flag or a missing root never leaves a new binary behind with an old
# service config. The swap itself is atomic (temp + rename), and the
# previous binary is kept alongside for rollback if the post-upgrade
# health check fails.
PREV_BINARY=""
if [ -f "$INSTALL_PATH" ]; then
  PREV_BINARY="${INSTALL_PATH}.prev"
  cp -p "$INSTALL_PATH" "$PREV_BINARY" || fail "cannot back up current binary to $PREV_BINARY"
fi
install_binary

# --- systemd unit ---------------------------------------------------------
# Hardening: with known roots the unit is strict + ReadWritePaths per root
# (tag writes need write access to the root *directory* for their temp
# copy). Without known roots it falls back to full, and the guide shows a
# drop-in for adding roots later. ProtectHome is only enabled when no
# root lives under /home (read-only there would break tag writes).
root_parts=()
roots_under_home=0
if [ -n "$ROOTS" ]; then
  IFS=':' read -ra root_parts <<<"$ROOTS" || true
  for r in "${root_parts[@]}"; do
    case "$r" in
    /home/*) roots_under_home=1 ;;
    esac
  done
fi

log "writing systemd unit..."
mkdir -p "$(dirname "$UNIT_FILE")" || fail "cannot create $(dirname "$UNIT_FILE")"
{
  printf '[Unit]\n'
  printf 'Description=Coda music library manager\n'
  printf 'After=network-online.target\n'
  printf 'Wants=network-online.target\n'
  for r in "${root_parts[@]}"; do
    printf 'RequiresMountsFor="%s"\n' "$r"
  done
  if [ "$DATA_DIR" != "/var/lib/coda" ]; then
    printf 'RequiresMountsFor="%s"\n' "$DATA_DIR"
  fi
  printf '\n[Service]\n'
  if [ "$USER_INSTALL" -eq 0 ]; then
    printf 'User=%s\n' "$SERVICE_USER"
    printf 'Group=%s\n' "$SERVICE_GROUP"
    if [ -n "$SUPPLEMENTARY_GROUP" ]; then
      printf 'SupplementaryGroups=%s\n' "$SUPPLEMENTARY_GROUP"
    fi
    if [ "$DATA_DIR" = "/var/lib/coda" ]; then
      printf 'StateDirectory=coda\n'
    fi
    printf 'ConfigurationDirectory=coda\n'
  fi
  printf 'Environment="CODA_CONFIG=%s"\n' "$CONFIG_PATH"
  printf 'Environment="CODA_DB_PATH=%s"\n' "$DB_PATH"
  printf 'Environment="GIN_MODE=release"\n'
  printf 'ExecStart=%s\n' "$INSTALL_PATH"
  printf 'Restart=on-failure\n'
  printf 'RestartSec=5\n'
  printf 'NoNewPrivileges=true\n'
  if [ "$USER_INSTALL" -eq 0 ]; then
    # System installs get the sandbox. --user-install deliberately does
    # not: strict needs unprivileged user namespaces, and sandboxing your
    # own user buys little (the data dir also sits under $HOME there).
    printf 'PrivateTmp=true\n'
    printf 'UMask=0002\n'
    if [ -n "$ROOTS" ]; then
      printf 'ProtectSystem=strict\n'
      for r in "${root_parts[@]}"; do
        printf 'ReadWritePaths="%s"\n' "$r"
      done
      if [ "$DATA_DIR" != "/var/lib/coda" ]; then
        printf 'ReadWritePaths="%s"\n' "$DATA_DIR"
      fi
    else
      printf 'ProtectSystem=full\n'
    fi
    if [ -n "$ROOTS" ] && [ "$roots_under_home" -eq 0 ]; then
      printf 'ProtectHome=true\n'
    fi
  fi
  printf '\n[Install]\n'
  if [ "$USER_INSTALL" -eq 1 ]; then
    printf 'WantedBy=default.target\n'
  else
    printf 'WantedBy=multi-user.target\n'
  fi
} >"$UNIT_FILE" || fail "cannot write $UNIT_FILE"

"${SYSTEMCTL[@]}" daemon-reload || fail "${SYSTEMCTL_HINT} daemon-reload failed"
"${SYSTEMCTL[@]}" enable "$BIN_NAME" || fail "${SYSTEMCTL_HINT} enable ${BIN_NAME} failed"

START_NOW=0
if [ "$WAS_ACTIVE" -eq 1 ] || [ "$WITH_START" -eq 1 ]; then
  START_NOW=1
fi
if [ "$USER_INSTALL" -eq 1 ]; then
  FAIL_HINT="see 'journalctl --user -u ${BIN_NAME} -e'"
  LOG_HINT="journalctl --user -u ${BIN_NAME} -f"
else
  FAIL_HINT="see 'journalctl -u ${BIN_NAME} -e'"
  LOG_HINT="journalctl -u ${BIN_NAME} -f"
fi
probe_host="127.0.0.1"
if [ "$START_NOW" -eq 1 ]; then
  if [ "$WAS_ACTIVE" -eq 1 ]; then
    "${SYSTEMCTL[@]}" restart "$BIN_NAME" || fail "failed to restart ${BIN_NAME}; ${FAIL_HINT}"
  else
    "${SYSTEMCTL[@]}" start "$BIN_NAME" || fail "failed to start ${BIN_NAME}; ${FAIL_HINT}"
  fi
  # Probe the address the config actually binds: with a specific LAN IP
  # in host:, probing 127.0.0.1 would time out and fail a good upgrade.
  cfg_host="$(sed_first 's/^host:[[:space:]]*"\([^"]*\)".*/\1/p' "$CONFIG_PATH")"
  if [ -z "$cfg_host" ]; then
    cfg_host="$(sed_first 's/^host:[[:space:]]*\([^[:space:]#]*\).*/\1/p' "$CONFIG_PATH")"
  fi
  case "$cfg_host" in
  "" | 0.0.0.0 | "::") probe_host="127.0.0.1" ;;
  "::1") probe_host="[::1]" ;;
  *:* ) probe_host="[$cfg_host]" ;;
  *) probe_host="$cfg_host" ;;
  esac
  log "waiting for health check..."
  ok=0
  tries=0
  while [ "$tries" -lt 30 ]; do
    # Capture first: piping curl into grep -q races SIGPIPE under pipefail.
    body="$(fetch_stdout "http://${probe_host}:${PORT}/api/v1/health" 2>/dev/null || true)"
    case "$body" in
    *ok*) ok=1; break ;;
    esac
    tries=$((tries + 1))
    sleep 1
  done
  if [ "$ok" -ne 1 ]; then
    if [ "$WAS_ACTIVE" -eq 1 ] && [ -n "$PREV_BINARY" ] && [ -f "$PREV_BINARY" ]; then
      log "health check failed; rolling back to the previous binary"
      mv -f "$PREV_BINARY" "$INSTALL_PATH" || fail "health check failed and rollback failed; restore ${INSTALL_PATH}.prev by hand"
      "${SYSTEMCTL[@]}" restart "$BIN_NAME" || true
      fail "service did not become healthy after upgrade; rolled back to the previous binary (${FAIL_HINT})"
    fi
    fail "service did not become healthy; ${FAIL_HINT}"
  fi
  [ -n "$PREV_BINARY" ] && rm -f "$PREV_BINARY"
else
  [ -n "$PREV_BINARY" ] && rm -f "$PREV_BINARY"
fi

log ""
if [ "$START_NOW" -eq 1 ]; then
  log "${BIN_NAME} ${TAG} is up: http://${probe_host}:${PORT}"
else
  log "${BIN_NAME} ${TAG} installed (not started yet)."
fi
log "warning: Coda has no authentication and listens on all interfaces by default; trusted LANs only."
log "warning: to bind loopback instead, set host: 127.0.0.1 in ${CONFIG_PATH} and restart the service."
if [ -z "$ROOTS" ]; then
  log "no music roots configured yet: edit ${CONFIG_PATH} and add your library under roots."
else
  if [ "$USER_INSTALL" -eq 0 ]; then
    log "make sure ${SERVICE_USER} can read/write your music dirs (linking moves files; see --group in docs/guide.md)."
  fi
fi
if [ "$START_NOW" -eq 0 ]; then
  log ""
  log "next:"
  log "  1. edit ${CONFIG_PATH} (roots, and host: 127.0.0.1 for loopback only)"
  log "  2. CODA_CONFIG=${CONFIG_PATH} ${INSTALL_PATH} --check-config"
  log "  3. ${SYSTEMCTL_HINT} start ${BIN_NAME}"
fi
if [ "$USER_INSTALL" -eq 1 ]; then
  log "note: to start at boot before you log in, enable linger once: loginctl enable-linger $(id -un)"
fi
log ""
log "created:"
log "  binary:   ${INSTALL_PATH}"
if [ "$USER_INSTALL" -eq 0 ]; then
  log "  user:     ${SERVICE_USER} (group ${SERVICE_GROUP})"
fi
log "  unit:     ${UNIT_FILE}"
log "  config:   ${CONFIG_PATH}"
if [ "$USER_INSTALL" -eq 0 ] && [ "$DATA_DIR" = "/var/lib/coda" ]; then
  log "  data dir: ${DATA_DIR} (created by systemd on first start)"
else
  log "  data dir: ${DATA_DIR}"
fi
log "  database: ${DB_PATH} (created on first start)"
log "  covers:   ${DATA_DIR}/covers (created as needed)"
if [ -n "$ROOTS" ]; then
  log "  roots:    ${ROOTS}"
else
  log "  roots:    none configured yet (see next steps above)"
fi
log "  logs:     ${LOG_HINT}"
log "  restart:  ${SYSTEMCTL_HINT} restart ${BIN_NAME}   # after changing ${CONFIG_PATH} or the unit"
log "upgrade: re-run this script (system installs with sudo); on a failed health check the previous binary is restored"
}

main "$@"
