// First-run setup wizard: pick root folders by browsing this machine,
// then review the remaining settings and save them through the same
// PUT /settings the Settings page uses (which queues the first scan).

import { api } from './api.js';
import { byId, el, setBusy, setFormStatus, toast } from './ui.js';

let snapshot = null;
let currentPath = '';
let parentPath = '';
let selected = [];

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

function folderIcon() {
  const icon = el('span', 'setup-dir-icon btn--icon-folder');
  icon.setAttribute('aria-hidden', 'true');
  return icon;
}

function pathSegments(path) {
  return path.split(/[\\/]+/).filter(Boolean);
}

// True when `child` is `parent` itself or lives underneath it.
function isAtOrBeneath(child, parent) {
  const childSegs = pathSegments(child);
  const parentSegs = pathSegments(parent);
  if (parentSegs.length > childSegs.length) return false;
  return parentSegs.every((seg, i) => seg === childSegs[i]);
}

function renderSelected() {
  const wrap = byId('setup-selected');
  wrap.replaceChildren();
  if (selected.length === 0) {
    wrap.append(el('p', 'faint', 'No folders selected yet.'));
  } else {
    for (const path of selected) {
      const chip = el('span', 'settings-path-chip setup-selected-chip');
      const label = el('span', 'mono', path);
      const remove = el('button', 'icon-btn', '×');
      remove.type = 'button';
      remove.title = 'Remove this folder';
      remove.setAttribute('aria-label', `Remove ${path}`);
      remove.addEventListener('click', () => {
        selected = selected.filter((p) => p !== path);
        renderSelected();
      });
      chip.append(folderIcon(), label, remove);
      wrap.append(chip);
    }
  }
  byId('setup-continue').disabled = selected.length === 0 || !snapshot;
}

function bookmarkIconClass(label) {
  switch (label) {
    case 'Home':
      return 'btn--icon-home';
    case 'Filesystem root':
      return 'btn--icon-root';
    default:
      return 'btn--icon-music';
  }
}

function renderBookmarks(bookmarks) {
  const wrap = byId('setup-bookmarks');
  wrap.replaceChildren();
  for (const bookmark of bookmarks ?? []) {
    const button = el(
      'button',
      `btn btn--secondary btn--sm btn--icon ${bookmarkIconClass(bookmark.label)}`,
      bookmark.label,
    );
    button.type = 'button';
    button.title = bookmark.path;
    button.addEventListener('click', () => void navigate(bookmark.path));
    wrap.append(button);
  }
}

function renderListing(resp) {
  currentPath = resp.path;
  parentPath = resp.parent ?? '';
  byId('setup-current-path').textContent = resp.path;
  byId('setup-up').disabled = !parentPath;
  byId('setup-use-folder').disabled = false;
  byId('setup-truncated').hidden = !resp.truncated;
  renderBookmarks(resp.bookmarks);

  const list = byId('setup-dir-list');
  list.replaceChildren();
  if ((resp.entries ?? []).length === 0) {
    list.append(el('p', 'faint', 'No subfolders here.'));
    return;
  }
  for (const entry of resp.entries) {
    const row = el('button', 'setup-dir-row');
    row.type = 'button';
    const main = el('span', 'setup-dir-main');
    main.append(folderIcon(), el('span', '', entry.name));
    row.append(main, el('span', 'setup-dir-arrow', '›'));
    row.addEventListener('click', () => void navigate(entry.path));
    list.append(row);
  }
}

async function navigate(path) {
  const error = byId('setup-browse-error');
  const list = byId('setup-dir-list');
  if (!currentPath) {
    list.replaceChildren();
    list.append(el('p', 'faint', 'Loading folders…'));
  }
  try {
    const resp = await api.browseFolders(path || undefined);
    if (!resp) throw new Error('Folder browsing is unavailable on this server.');
    error.hidden = true;
    renderListing(resp);
  } catch (err) {
    const message = err instanceof Error ? err.message : 'Could not list that folder.';
    error.textContent = `Could not list that folder: ${message}`;
    error.hidden = false;
  }
}

function renderEnvNotice(snap) {
  const notice = byId('env-notice');
  const keys = Object.keys(snap.env_overrides ?? {});
  if (keys.length === 0) {
    notice.hidden = true;
    return;
  }
  const lines = keys.map(
    (key) =>
      `${key} is set by ${snap.env_overrides[key]} (effective: ${formatValue(snap.effective?.[key])})`,
  );
  notice.textContent =
    'Environment overrides win over the values below — including after a restart. ' +
    lines.join('; ') +
    '.';
  notice.hidden = false;
}

async function loadSettings() {
  try {
    const snap = await api.getSettings();
    if (!snap) {
      const notice = byId('load-error');
      notice.textContent =
        'Settings are unavailable on this server. You can still edit config.yaml by hand.';
      notice.hidden = false;
      byId('setup-finish').disabled = true;
      return;
    }
    snapshot = snap;
    const file = snap.file;
    byId('setup-host').value = file.host ?? '';
    byId('setup-port').value = file.port;
    byId('setup-allowed-hosts').value = (file.allowed_hosts ?? []).join('\n');
    byId('setup-scan-timeout').value = prettyDuration(file.scan_timeout);
    byId('setup-autolink-workers').value = file.autolink_workers;
    renderEnvNotice(snap);
    renderSelected();
  } catch (err) {
    const message =
      err instanceof Error ? err.message : 'Could not load settings.';
    const notice = byId('load-error');
    notice.textContent = `Could not load settings: ${message}`;
    notice.hidden = false;
    byId('setup-finish').disabled = true;
  }
}

function showStep(details) {
  byId('setup-step-folders').hidden = details;
  byId('setup-step-details').hidden = !details;
  if (details) {
    const summary = byId('setup-summary');
    summary.replaceChildren();
    for (const path of selected) {
      summary.append(el('li', 'mono', path));
    }
    byId('setup-host').focus({ preventScroll: true });
  }
  window.scrollTo({ top: 0 });
}

function useCurrentFolder() {
  const status = byId('setup-folders-status');
  if (!currentPath) return;
  if (selected.includes(currentPath)) {
    setFormStatus(status, 'That folder is already selected.', 'error');
    return;
  }
  const conflict = selected.find(
    (p) => isAtOrBeneath(currentPath, p) || isAtOrBeneath(p, currentPath),
  );
  if (conflict) {
    setFormStatus(
      status,
      `Folders cannot overlap: ${currentPath} overlaps ${conflict}.`,
      'error',
    );
    return;
  }
  selected.push(currentPath);
  setFormStatus(status, '', 'info');
  renderSelected();
}

function collect() {
  const allowedHosts = byId('setup-allowed-hosts')
    .value.split(/\r?\n/)
    .map((value) => value.trim())
    .filter((value) => value !== '');
  return {
    host: byId('setup-host').value.trim(),
    port: Number(byId('setup-port').value),
    roots: [...selected],
    allowed_hosts: allowedHosts,
    scan_timeout: byId('setup-scan-timeout').value.trim(),
    autolink_workers: Number(byId('setup-autolink-workers').value),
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

async function finish() {
  if (!snapshot) return;
  const status = byId('setup-status');
  const button = byId('setup-finish');
  const payload = collect();
  const clientError = validateClient(payload);
  if (clientError) {
    setFormStatus(status, clientError, 'error');
    return;
  }
  setBusy(button, true, 'Finishing…');
  try {
    const snap = await api.updateSettings(payload);
    if (!snap) {
      setFormStatus(status, 'Settings are unavailable on this server.', 'error');
      return;
    }
    try {
      window.sessionStorage.removeItem('coda-setup-dismissed');
    } catch {
      /* storage unavailable */
    }
    let message = 'Setup complete — Coda is scanning your folders.';
    if ((snap.restart_required ?? []).length > 0) {
      message += ' Restart Coda to apply host/port.';
    }
    toast(message, 'ok');
    window.location.assign('/');
  } catch (err) {
    const message =
      err instanceof Error ? err.message : 'Could not finish setup.';
    setFormStatus(status, message, 'error');
    toast(message, 'error');
  } finally {
    setBusy(button, false);
  }
}

function skip() {
  try {
    window.sessionStorage.setItem('coda-setup-dismissed', '1');
  } catch {
    /* storage unavailable: the wizard will prompt again next visit */
  }
  window.location.assign('/');
}

function initSetupPage() {
  byId('setup-up').addEventListener('click', () => {
    if (parentPath) void navigate(parentPath);
  });
  byId('setup-use-folder').addEventListener('click', useCurrentFolder);
  byId('setup-skip').addEventListener('click', skip);
  byId('setup-continue').addEventListener('click', () => showStep(true));
  byId('setup-back').addEventListener('click', () => showStep(false));
  byId('setup-finish').addEventListener('click', () => void finish());
  renderSelected();
  void loadSettings();
  void navigate('');
}

initSetupPage();
