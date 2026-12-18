// Settings page: edit config.yaml values (file layer) while the server
// live-applies the effective subset. Host/port are saved but only apply
// on restart; env-overridden keys are flagged with their effective value.

import { api } from './api.js';
import { byId, el, setBusy, setFormStatus, toast } from './ui.js';

let snapshot = null;
let configPath = '';

function prettyDuration(value) {
  return (value ?? '')
    .replace(/^(\d+)h0m0s$/, '$1h')
    .replace(/^(\d+)h(\d+)m0s$/, '$1h$2m')
    .replace(/m0s$/, 'm');
}

function formatValue(value) {
  if (Array.isArray(value)) return value.length ? value.join(', ') : '(empty)';
  return value === '' ? '(empty = all interfaces)' : String(value);
}

function rootRow(value) {
  const row = el('div', 'settings-root-row');
  const field = el('label', 'field');
  const input = el('input');
  input.type = 'text';
  input.className = 'settings-root-input';
  input.value = value ?? '';
  input.placeholder = '/path/to/music';
  input.autocomplete = 'off';
  input.spellcheck = false;
  input.setAttribute('aria-label', 'Music folder path');
  field.append(
    el('span', '', 'Music folder'),
    input,
    el(
      'span',
      'settings-hint',
      'Absolute paths to existing music directories. Removing a folder ' +
        'hides its files without deleting them; adding one scans it right ' +
        'away. Folders cannot overlap.',
    ),
  );
  const remove = el('button', 'icon-btn', '×');
  remove.type = 'button';
  remove.title = 'Remove this folder';
  remove.setAttribute('aria-label', 'Remove this folder');
  remove.addEventListener('click', () => row.remove());
  row.append(field, remove);
  return row;
}

function renderNotices(snap) {
  const envNotice = byId('env-notice');
  const keys = Object.keys(snap.env_overrides ?? {});
  if (keys.length === 0) {
    envNotice.hidden = true;
    return;
  }
  const lines = keys.map(
    (key) =>
      `${key} is set by ${snap.env_overrides[key]} (effective: ${formatValue(snap.effective?.[key])})`,
  );
  envNotice.textContent =
    'Environment overrides win over the values below — including after a restart. ' +
    lines.join('; ') +
    '. Edit the environment variable to change these for good.';
  envNotice.hidden = false;
}

function renderRestartNotice(snap) {
  const notice = byId('restart-notice');
  const fields = snap.restart_required ?? [];
  if (fields.length === 0) {
    notice.hidden = true;
    return;
  }
  notice.textContent = `Saved, but ${fields.join(' and ')} only apply after you restart Coda. Everything else is already live.`;
  notice.hidden = false;
}

function render(snap) {
  snapshot = snap;
  configPath = snap.path;
  byId('config-path').textContent = snap.path;
  byId('copy-config-path').disabled = false;
  const file = snap.file;
  byId('host').value = file.host ?? '';
  byId('port').value = file.port;
  byId('allowed-hosts').value = (file.allowed_hosts ?? []).join('\n');
  byId('scan-timeout').value = prettyDuration(file.scan_timeout);
  byId('autolink-workers').value = file.autolink_workers;

  const rootsList = byId('roots-list');
  rootsList.replaceChildren();
  const roots = file.roots ?? [];
  if (roots.length === 0) {
    rootsList.append(rootRow(''));
  } else {
    for (const root of roots) rootsList.append(rootRow(root));
  }

  renderNotices(snap);
  renderRestartNotice(snap);
}

function collect() {
  const roots = [...document.querySelectorAll('.settings-root-input')]
    .map((input) => input.value.trim())
    .filter((value) => value !== '');
  const allowedHosts = byId('allowed-hosts')
    .value.split(/\r?\n/)
    .map((value) => value.trim())
    .filter((value) => value !== '');
  return {
    host: byId('host').value.trim(),
    port: Number(byId('port').value),
    roots,
    allowed_hosts: allowedHosts,
    scan_timeout: byId('scan-timeout').value.trim(),
    autolink_workers: Number(byId('autolink-workers').value),
  };
}

function validateClient(payload) {
  if (!Number.isInteger(payload.port) || payload.port < 1 || payload.port > 65535) {
    return 'Port must be a whole number between 1 and 65535.';
  }
  if (
    !Number.isInteger(payload.autolink_workers) ||
    payload.autolink_workers < 1 ||
    payload.autolink_workers > 8
  ) {
    return 'Auto-link workers must be a whole number between 1 and 8.';
  }
  if (!payload.scan_timeout) return 'Scan timeout needs a value like 10m.';
  return '';
}

function sameList(a, b) {
  const left = a ?? [];
  const right = b ?? [];
  return left.length === right.length && left.every((v, i) => v === right[i]);
}

async function load() {
  const status = byId('settings-status');
  try {
    const snap = await api.getSettings();
    if (!snap) {
      const notice = byId('load-error');
      notice.textContent =
        'Settings are unavailable on this server. You can still edit config.yaml by hand.';
      notice.hidden = false;
      byId('save-settings').disabled = true;
      return;
    }
    render(snap);
  } catch (error) {
    const message =
      error instanceof Error ? error.message : 'Could not load settings.';
    setFormStatus(status, message, 'error');
    const notice = byId('load-error');
    notice.textContent = `Could not load settings: ${message}`;
    notice.hidden = false;
  }
}

async function save(event) {
  event.preventDefault();
  if (!snapshot) return;
  const status = byId('settings-status');
  const button = byId('save-settings');
  const payload = collect();
  const clientError = validateClient(payload);
  if (clientError) {
    setFormStatus(status, clientError, 'error');
    return;
  }
  const previousRoots = snapshot.effective?.roots;
  setBusy(button, true, 'Saving…');
  try {
    const snap = await api.updateSettings(payload);
    if (!snap) {
      setFormStatus(status, 'Settings are unavailable on this server.', 'error');
      return;
    }
    const rootsChanged = !sameList(previousRoots, snap.effective?.roots);
    render(snap);
    let message = 'Settings saved.';
    if ((snap.restart_required ?? []).length > 0) {
      message += ' Restart Coda to apply host/port.';
    }
    if (rootsChanged) message += ' A scan is queued for the new folders.';
    setFormStatus(status, message, 'ok');
    toast(message, 'ok');
  } catch (error) {
    const message =
      error instanceof Error ? error.message : 'Could not save settings.';
    setFormStatus(status, message, 'error');
    toast(message, 'error');
  } finally {
    setBusy(button, false);
  }
}

// Quotes a path for POSIX shells so it can be pasted into a terminal
// verbatim (the default macOS config dir contains spaces). Safe paths —
// letters, digits, and _@%+=:,./- — stay bare; anything else is
// single-quoted with embedded quotes escaped as '\''.
function shellQuote(value) {
  if (/^[A-Za-z0-9_@%+=:,./-]+$/.test(value)) return value;
  return "'" + value.replace(/'/g, "'\\''") + "'";
}

async function copyText(text) {
  if (window.isSecureContext && navigator.clipboard) {
    await navigator.clipboard.writeText(text);
    return;
  }
  // Non-secure contexts (e.g. http:// on a LAN IP) have no async
  // Clipboard API; fall back to a temporary selection + execCommand.
  const area = document.createElement('textarea');
  area.value = text;
  area.setAttribute('readonly', '');
  area.style.position = 'fixed';
  area.style.opacity = '0';
  document.body.append(area);
  area.select();
  try {
    if (!document.execCommand('copy')) throw new Error('copy failed');
  } finally {
    area.remove();
  }
}

async function copyConfigPath() {
  if (!configPath) return;
  try {
    await copyText(shellQuote(configPath));
    toast('Config path copied.', 'ok');
  } catch {
    toast('Could not copy the path — select it manually.', 'error');
  }
}

function initSettingsPage() {
  byId('copy-config-path').addEventListener('click', () =>
    void copyConfigPath(),
  );
  byId('add-root').addEventListener('click', () => {
    const list = byId('roots-list');
    const row = rootRow('');
    list.append(row);
    row.querySelector('input')?.focus();
  });
  byId('settings-form').addEventListener('submit', (event) => void save(event));
  void load();
}

initSettingsPage();
