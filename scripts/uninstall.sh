#!/usr/bin/env bash
# Coda uninstaller for Debian and Debian-based distros (systemd).
#
# Usage (system install, run as root via sudo or a root shell):
#   sudo ./scripts/uninstall.sh
#   sudo ./scripts/uninstall.sh --remove-state --remove-user
# User install (run as your normal user):
#   ./scripts/uninstall.sh --user-install [--remove-state]
#
# Removes the service unit and the coda binary. State (DB + covers) and
# the service user are kept unless --remove-state / --remove-user are
# passed. For system installs the state dir comes from the installed
# unit's CODA_DB_PATH, or from --data-dir / the default when no unit is
# installed; --remove-state also removes /etc/coda (the config file).
# Nothing is guessed beyond those documented fallbacks.
set -euo pipefail

BIN_NAME="coda"

REMOVE_STATE=0
REMOVE_USER=0
USER_INSTALL=0
DATA_DIR=""
SERVICE_USER=""

usage() {
  cat <<'EOF'
Usage: uninstall.sh [options]

Removes the service unit and the coda binary. State and user are kept
unless asked for; re-run with the flags below to delete them.

Options:
  --remove-state   also delete the state dir (DB + covers; for system
                   installs also /etc/coda with the config file)
  --remove-user    also delete the service user (system installs only)
  --data-dir DIR   state dir for --remove-state when no unit is
                   installed to read it from
  --user USER      service user for --remove-user (default: read from
                   the installed unit, else 'coda')
  --user-install   remove a --user-install install instead of the
                   system one (run as your normal user, no sudo)
  --help           print this and exit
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

# First capture of sed expression $1 in file $2, or empty. Never fails
# the script under pipefail.
sed_first() {
  sed -n "$1" "$2" 2>/dev/null | head -n 1 || true
}

while [ $# -gt 0 ]; do
  case "$1" in
  --remove-state)
    REMOVE_STATE=1
    shift
    ;;
  --remove-user)
    REMOVE_USER=1
    shift
    ;;
  --user-install)
    USER_INSTALL=1
    shift
    ;;
  --data-dir)
    DATA_DIR="${2:?--data-dir needs a value}"
    shift 2
    ;;
  --user)
    SERVICE_USER="${2:?--user needs a value}"
    shift 2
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

# --- Mode and paths (mirrors install.sh) ----------------------------------

if [ "$USER_INSTALL" -eq 1 ]; then
  [ "$(id -u)" -ne 0 ] || fail "--user-install runs as your normal user: re-run without sudo/root"
  if [ "$REMOVE_USER" -eq 1 ]; then
    fail "--remove-user does not apply to --user-install (there is no service user to delete)"
  fi
  : "${HOME:?--user-install needs HOME set}"
  INSTALL_PATH="${HOME}/.local/bin/${BIN_NAME}"
  UNIT_FILE="${HOME}/.config/systemd/user/${BIN_NAME}.service"
  SYSTEMCTL=(systemctl --user)
  DEFAULT_DATA_DIR="${XDG_DATA_HOME:-${HOME}/.local/share}/coda"
  CONFIG_PATH="${DATA_DIR:-${DEFAULT_DATA_DIR}}/config.yaml"
else
  [ "$(id -u)" -eq 0 ] || fail "run as root (e.g. 'sudo bash uninstall.sh' or 'sudo ./scripts/uninstall.sh')"
  INSTALL_PATH="/usr/local/bin/${BIN_NAME}"
  UNIT_FILE="/etc/systemd/system/${BIN_NAME}.service"
  SYSTEMCTL=(systemctl)
  DEFAULT_DATA_DIR="/var/lib/coda"
  CONFIG_PATH="/etc/coda/config.yaml"
fi

# Debian only, including derivatives such as Ubuntu or Proxmox VE
# (ID_LIKE=debian in /etc/os-release), matching install.sh.
[ -r /etc/os-release ] || fail "cannot read /etc/os-release; this uninstaller supports Debian only"
OS_ID="$(sed_first 's/^ID=//p' /etc/os-release)"
OS_ID_LIKE="$(sed_first 's/^ID_LIKE=//p' /etc/os-release)"
OS_ID="${OS_ID//\"/}"
OS_ID_LIKE="${OS_ID_LIKE//\"/}"
case " $OS_ID " in
*" debian "*) ;;
*)
  case " $OS_ID_LIKE " in
  *" debian "*) ;;
  *) fail "this uninstaller supports Debian and Debian-based distros only (found ID=${OS_ID:-unknown}); remove the install by hand (see docs/guide.md)" ;;
  esac
  ;;
esac

if [ "$USER_INSTALL" -eq 1 ]; then
  if have systemctl; then INIT="systemd"; else INIT="none"; fi
elif [ -d /run/systemd/system ]; then
  INIT="systemd"
else
  INIT="none"
fi

# The state dir and (system) user come from the installed unit;
# --data-dir / --user override them (needed when none is installed).
EXISTING_DB=""
EXISTING_USER=""
if [ -f "$UNIT_FILE" ]; then
  EXISTING_DB="$(sed_first 's/^Environment="CODA_DB_PATH=\(.*\)"/\1/p' "$UNIT_FILE")"
  EXISTING_USER="$(sed_first 's/^User=\(.*\)$/\1/p' "$UNIT_FILE")"
fi

if [ -z "$DATA_DIR" ] && [ -n "$EXISTING_DB" ]; then
  DATA_DIR="$(dirname "$EXISTING_DB")"
fi
# Last resort when no unit was found: the installer's default, and only
# when it actually exists. Anything else must be passed explicitly with
# --data-dir — never guessed.
if [ -z "$DATA_DIR" ] && [ -d "$DEFAULT_DATA_DIR" ]; then
  DATA_DIR="$DEFAULT_DATA_DIR"
fi
if [ "$USER_INSTALL" -eq 1 ]; then
  CONFIG_PATH="${DATA_DIR:-${DEFAULT_DATA_DIR}}/config.yaml"
fi
if [ "$USER_INSTALL" -eq 0 ] && [ -z "$SERVICE_USER" ]; then
  if [ -n "$EXISTING_USER" ]; then SERVICE_USER="$EXISTING_USER"; else SERVICE_USER="coda"; fi
fi

# Validate the destructive flags before touching anything: a refused flag
# must never leave a half-removed install behind.
if [ "$REMOVE_STATE" -eq 1 ]; then
  [ -n "$DATA_DIR" ] || fail "cannot determine the state dir (no unit installed and no ${DEFAULT_DATA_DIR}); pass --data-dir DIR"
  case "$DATA_DIR" in
  /*) ;;
  *) fail "--data-dir must be absolute: $DATA_DIR" ;;
  esac
  while [ "${DATA_DIR%/}" != "$DATA_DIR" ] && [ "$DATA_DIR" != "/" ]; do
    DATA_DIR="${DATA_DIR%/}"
  done
  case "$DATA_DIR" in
  /) fail "refusing to delete /" ;;
  /bin | /boot | /dev | /etc | /home | /lib | /lib64 | /media | /mnt | /opt | /proc | /root | /run | /sbin | /srv | /sys | /tmp | /usr | /var | /var/lib | /var/log)
    fail "refusing to delete '$DATA_DIR' (a system directory); delete what you need by hand"
    ;;
  esac
fi
if [ "$REMOVE_USER" -eq 1 ]; then
  case "$SERVICE_USER" in
  "") fail "--user must not be empty" ;;
  root) fail "--user must not be root (will not delete the root user)" ;;
  esac
fi

# Stop and disable the service first. The files are removed below even
# when the service was never enabled; only a running service that refuses
# to stop aborts the uninstall.
if [ "$INIT" = "systemd" ] && [ -f "$UNIT_FILE" ]; then
  log "disabling service..."
  "${SYSTEMCTL[@]}" disable --now "$BIN_NAME" || fail "cannot disable ${BIN_NAME}"
fi

log "removing files..."
# The OpenRC/logrotate paths are legacy files from pre-Debian-only installs:
# removed here so an old install is fully cleaned up, with no OpenRC logic.
rm -f "$INSTALL_PATH" \
  "$UNIT_FILE" || fail "cannot remove installed files"
if [ "$USER_INSTALL" -eq 0 ]; then
  rm -f "/etc/conf.d/${BIN_NAME}" \
    "/etc/init.d/${BIN_NAME}" \
    "/etc/logrotate.d/${BIN_NAME}" \
    "/var/log/${BIN_NAME}.log" || fail "cannot remove legacy files"
fi
if [ "$INIT" = "systemd" ] && have systemctl; then
  "${SYSTEMCTL[@]}" daemon-reload || fail "${SYSTEMCTL[*]} daemon-reload failed"
fi

if [ "$REMOVE_STATE" -eq 1 ]; then
  if [ -e "$DATA_DIR" ]; then
    log "removing state dir ${DATA_DIR}..."
    rm -rf "$DATA_DIR" || fail "cannot remove ${DATA_DIR}"
  else
    log "state dir ${DATA_DIR} does not exist; nothing to remove."
  fi
  if [ "$USER_INSTALL" -eq 0 ] && [ -e "/etc/coda" ]; then
    log "removing config dir /etc/coda..."
    rm -rf "/etc/coda" || fail "cannot remove /etc/coda"
  fi
fi

if [ "$REMOVE_USER" -eq 1 ]; then
  if ! id -u "$SERVICE_USER" >/dev/null 2>&1; then
    log "user ${SERVICE_USER} does not exist; nothing to remove."
  else
    log "removing user ${SERVICE_USER}..."
    have userdel || fail "cannot delete user ${SERVICE_USER}: install 'userdel' (package 'passwd') first, or run 'userdel ${SERVICE_USER}' by hand"
    userdel "$SERVICE_USER" || fail "cannot delete user ${SERVICE_USER}"
  fi
fi

log ""
log "coda uninstalled."
if [ "$REMOVE_STATE" -eq 0 ]; then
  if [ -n "$DATA_DIR" ]; then
    log "kept state dir: ${DATA_DIR} (re-run with --remove-state to delete it)"
    log "kept config:    ${CONFIG_PATH} (re-run with --remove-state to delete it)"
  else
    log "state dir unknown (no unit was installed); remove it by hand if needed."
  fi
fi
if [ "$REMOVE_USER" -eq 0 ] && [ "$USER_INSTALL" -eq 0 ]; then
  log "kept user: ${SERVICE_USER} (re-run with --remove-user to delete it)"
fi
