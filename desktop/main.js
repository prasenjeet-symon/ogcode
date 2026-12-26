'use strict';

// ogcode desktop shell — Electron main process (Electron 45.8.2, plain CommonJS,
// zero npm dependencies). Contract: .ogcode/specs/desktop-shell.md.
//
// Two bridges drive the same per-session native WebContentsView tabs:
//   * loopback HTTP control bridge on 127.0.0.1:<--ogcode-control-port>, used by
//     the Go server: GET /health, GET /state, POST /ensure, POST /tab, POST /cdp
//   * IPC bridge (ipcMain.handle('ogdesktop:browser')) used by the ogcode UI via
//     window.ogcodeDesktop.browser (see preload.js)
//
// Exactly one session is attached (visible in the side panel) at a time; the
// attached session's active tab is the only visible view, positioned at the
// placeholder bounds reported by the UI.

const fs = require('fs');
const http = require('http');
const path = require('path');
const { app, BrowserWindow, WebContentsView, ipcMain } = require('electron');

const ELECTRON_VERSION = process.versions.electron || '45.8.2';
const DEFAULT_UI_URL = 'http://127.0.0.1:9595/';
const ZERO_BOUNDS = { x: 0, y: 0, width: 0, height: 0 };
// Hidden views still need a real layout box: a 0x0 WebContentsView makes
// Page.captureScreenshot hang and reports clientWidth 0, so the agent could not
// screenshot a session whose panel is closed. Views stay invisible until the
// panel attaches and reports the placeholder bounds.
const HIDDEN_VIEW_BOUNDS = { x: 0, y: 0, width: 1280, height: 800 };
const CDP_TIMEOUT_MS = 20000;
const MAX_BODY_BYTES = 16 * 1024 * 1024;
// CDP domains enabled on every tab so dialog/network/console events flow.
const CAPTURE_DOMAINS = ['Page', 'Runtime', 'Network', 'Log'];
// Unsolicited debugger events the Go side folds into its capture rings.
const FORWARDED_EVENTS = new Set([
  'Page.javascriptDialogOpening',
  'Page.javascriptDialogClosed',
  'Page.downloadWillBegin',
  'Page.downloadProgress',
  'Network.requestWillBeSent',
  'Network.responseReceived',
  'Network.loadingFinished',
  'Network.loadingFailed',
  'Runtime.consoleAPICalled',
  'Runtime.exceptionThrown',
  'Log.entryAdded',
]);
const DOWNLOAD_GUID_PREFIX = 'ogcode-dl-';

const IPC_BROWSER_CHANNEL = 'ogdesktop:browser';
const EVENT_BROWSER_STATE = 'ogdesktop:browser-state';
const EVENT_FOCUS_ADDRESS = 'ogdesktop:focus-address';

// The app's own identity: macOS reads the Dock name/icon and the application
// menu from the app bundle, which internal/desktop brands at launch
// (Info.plist + ogcode.icns) — a per-project clone when a project directory
// is known; Linux and Windows take the window icon from the files below, and
// Windows groups the taskbar button by AppUserModelID.
const APP_NAME = 'ogcode';
const APP_USER_MODEL_ID_BASE = 'in.ogcode.desktop';
const ASSETS_DIR = path.join(__dirname, 'assets');

app.setName(APP_NAME);

// ---------------------------------------------------------------------------
// CLI arguments
// ---------------------------------------------------------------------------

function readArg(name) {
  const argv = process.argv.slice(1);
  const eq = '--' + name + '=';
  for (let i = 0; i < argv.length; i += 1) {
    const item = argv[i];
    if (typeof item !== 'string') continue;
    if (item.startsWith(eq)) return item.slice(eq.length);
    if (item === '--' + name) {
      const next = argv[i + 1];
      if (typeof next === 'string' && !next.startsWith('--')) return next;
    }
  }
  return '';
}

const UI_URL = readArg('ogcode-url') || DEFAULT_UI_URL;

// Per-project identity passed by `ogcode app` (internal/desktop): the project
// name goes beside "ogcode" in the window title and About panel, the project
// id keeps each project's app identity separate (Windows taskbar grouping),
// and the colour — the project's accent from Settings, or one derived from
// the project path while it is still the default black — tints the icon set
// written into the per-project identity folder. Without them the shared
// ogcode branding is used unchanged.
const PROJECT_NAME = readArg('ogcode-project-name');
const PROJECT_ID = readArg('ogcode-project-id');
let PROJECT_COLOR = readArg('ogcode-project-color');
const DISPLAY_NAME = PROJECT_NAME ? APP_NAME + ' — ' + PROJECT_NAME : APP_NAME;
let ICON_PNG = readArg('ogcode-icon-png') || path.join(ASSETS_DIR, 'icon.png');
let ICON_ICNS = readArg('ogcode-icon-icns') || path.join(ASSETS_DIR, 'icon.icns');
let ICON_ICO = readArg('ogcode-icon-ico') || path.join(ASSETS_DIR, 'icon.ico');
const APP_USER_MODEL_ID = PROJECT_ID ? APP_USER_MODEL_ID_BASE + '.' + PROJECT_ID : APP_USER_MODEL_ID_BASE;
function windowIconPath() {
  return process.platform === 'win32' ? ICON_ICO : ICON_PNG;
}
if (process.platform === 'win32' && typeof app.setAppUserModelId === 'function') {
  app.setAppUserModelId(APP_USER_MODEL_ID);
}

function parseControlPort(raw) {
  const port = parseInt(String(raw || ''), 10);
  if (!Number.isInteger(port) || port <= 0 || port > 65535) return 0;
  return port;
}

const CONTROL_PORT = parseControlPort(readArg('ogcode-control-port'));
// Electron user-data directory passed by `ogcode app` (a per-project profile
// under ~/.ogcode/electron/userdata-<hash>): cookies, logins and partitions
// never depend on the project directory itself or on the OS default
// application-support path.
const USER_DATA_DIR = readArg('ogcode-user-data');
if (USER_DATA_DIR) {
  try {
    app.setPath('userData', path.resolve(USER_DATA_DIR));
  } catch (_err) {
    // Keep Electron's default if the override is unusable.
  }
}

// ---------------------------------------------------------------------------
// Shell state
// ---------------------------------------------------------------------------

/** @type {BrowserWindow | null} */
let win = null;
/** @type {import('http').Server | null} */
let controlServer = null;
/** Session currently shown in the side panel, '' when none. */
let attachedSessionId = '';
/** Last placeholder rect reported by the UI in CSS pixels, or null. */
let panelBounds = null;
let nextTabNumber = 1;

// sessionId -> { id, tabs: [tab], activeTabId }
// tab = { id, sessionId, view, url, title, loading, error }
const sessions = new Map();

// Open GET /events subscribers (ServerResponse objects). The Go server holds
// one long-lived stream and folds each event into its per-tab capture rings.
const eventSubscribers = new Set();
let nextDownloadNumber = 1;

function broadcastEvent(payload) {
  if (eventSubscribers.size === 0) return;
  const body = 'data: ' + JSON.stringify(payload) + '\n\n';
  for (const res of eventSubscribers) {
    // Skip (and drop) slow consumers rather than stalling the tab.
    if (res.writableEnded || res.destroyed || (res.writableLength || 0) > 1024 * 1024) {
      try { res.destroy(); } catch (_err) { /* ignore */ }
      continue;
    }
    try { res.write(body); } catch (_err) { /* dropped below on close */ }
  }
}

function safeSessionId(sessionId) {
  const safe = String(sessionId || '').replace(/[^A-Za-z0-9_-]/g, '_');
  return safe || 'default';
}

function errorMessage(err) {
  if (!err) return 'unknown error';
  if (typeof err === 'string') return err;
  return err.message ? String(err.message) : String(err);
}

function httpError(status, message) {
  const err = new Error(message);
  err.status = status;
  return err;
}

// ---------------------------------------------------------------------------
// BrowserState
// ---------------------------------------------------------------------------

function emptyState(sessionId) {
  return {
    sessionId: typeof sessionId === 'string' ? sessionId : '',
    tabs: [],
    activeTab: '',
    url: '',
    title: '',
    loading: false,
    error: '',
  };
}

function stateFor(sessionId) {
  const session = sessions.get(sessionId);
  if (!session || session.tabs.length === 0) return emptyState(sessionId);
  let active = session.tabs.find((tab) => tab.id === session.activeTabId);
  if (!active) {
    active = session.tabs[0];
    session.activeTabId = active.id;
  }
  return {
    sessionId,
    tabs: session.tabs.map((tab) => ({ id: tab.id, url: tab.url, title: tab.title })),
    activeTab: active.id,
    url: active.url,
    title: active.title,
    loading: !!active.loading,
    error: active.error || '',
  };
}

function pushState(sessionId) {
  if (!win || win.isDestroyed()) return;
  const contents = win.webContents;
  if (!contents || contents.isDestroyed()) return;
  try {
    contents.send(EVENT_BROWSER_STATE, stateFor(sessionId));
  } catch (_err) {
    // Window teardown races are harmless here.
  }
}

// ---------------------------------------------------------------------------
// Views and tabs
// ---------------------------------------------------------------------------

function ensureSession(sessionId) {
  let session = sessions.get(sessionId);
  if (!session) {
    session = { id: sessionId, tabs: [], activeTabId: '' };
    sessions.set(sessionId, session);
  }
  return session;
}

function getActiveTab(sessionId) {
  const session = sessions.get(sessionId);
  if (!session || session.tabs.length === 0) return null;
  let active = session.tabs.find((tab) => tab.id === session.activeTabId);
  if (!active) {
    active = session.tabs[0];
    session.activeTabId = active.id;
  }
  return active;
}

function loadUrl(tab, url) {
  if (!tab || !tab.view) return;
  const wc = tab.view.webContents;
  if (!wc || wc.isDestroyed()) return;
  try {
    ensureCapture(tab);
    const pending = wc.loadURL(url);
    if (pending && typeof pending.catch === 'function') {
      pending.catch((err) => {
        if (err && (err.code === 'ERR_ABORTED' || err.errno === -3)) return;
        tab.loading = false;
        tab.error = errorMessage(err);
        pushState(tab.sessionId);
      });
    }
  } catch (err) {
    tab.loading = false;
    tab.error = errorMessage(err);
  }
}

function createTab(sessionId, rawUrl, activate) {
  if (!win || win.isDestroyed()) return null;
  const session = ensureSession(sessionId);
  const url = typeof rawUrl === 'string' && rawUrl.trim() ? rawUrl.trim() : 'about:blank';
  const tab = {
    id: 'tab-' + nextTabNumber,
    sessionId,
    view: null,
    url,
    title: '',
    loading: true,
    error: '',
  };
  nextTabNumber += 1;

  const view = new WebContentsView({
    webPreferences: {
      partition: 'persist:ogcode-' + safeSessionId(sessionId),
      contextIsolation: true,
      nodeIntegration: false,
      sandbox: true,
      // Keep the page painting when the panel is closed or another window is
      // in front: agent screenshots and scrolls must work on a hidden tab.
      backgroundThrottling: false,
    },
  });
  tab.view = view;
  try {
    view.setBounds(HIDDEN_VIEW_BOUNDS);
    view.setVisible(false);
  } catch (_err) {
    // View is not parented yet; visibility is re-applied by syncVisibility.
  }
  if (win && !win.isDestroyed()) {
    try {
      win.contentView.addChildView(view);
    } catch (_err) {
      // Window went away between the check and the call.
    }
  }

  wireTab(sessionId, tab);

  session.tabs.push(tab);
  if (activate !== false || !session.activeTabId) session.activeTabId = tab.id;

  loadUrl(tab, url);
  return tab;
}

// Attaches the tab's debugger (once) and enables the capture domains, so the
// Go side sees dialog/network/console/download events from the first op.
// Best-effort: a failure here only costs capture, never the tab itself.
function ensureCapture(tab) {
  if (!tab || !tab.view || tab.captureStarted) return;
  const wc = tab.view.webContents;
  if (!wc || wc.isDestroyed()) return;
  tab.captureStarted = true;
  try {
    if (!wc.debugger.isAttached()) wc.debugger.attach('1.3');
  } catch (_err) {
    tab.captureStarted = false;
    return;
  }
  for (const dom of CAPTURE_DOMAINS) {
    wc.debugger.sendCommand(dom + '.enable').catch(() => {});
  }
}

function destroyTabView(tab) {
  if (!tab || !tab.view) return;
  const view = tab.view;
  tab.view = null;
  let wc = null;
  try {
    wc = view.webContents;
  } catch (_err) {
    wc = null;
  }
  if (wc && !wc.isDestroyed()) {
    try {
      if (wc.debugger.isAttached()) wc.debugger.detach();
    } catch (_err) {
      // Debugger detaches on close anyway.
    }
  }
  try {
    if (win && !win.isDestroyed()) win.contentView.removeChildView(view);
  } catch (_err) {
    // Already detached from the window.
  }
  try {
    if (wc && !wc.isDestroyed()) wc.close();
  } catch (_err) {
    // Already destroyed with the window.
  }
}

// uniqueDownloadPath is where a download with this suggested name lands:
// <dir>/<name>, or <dir>/<stem> (1)<ext>, " (2)" … when that file already
// exists — the naming Chrome uses, so a download never overwrites an earlier
// one in ~/Downloads.
function uniqueDownloadPath(dir, filename) {
  const base = filename || 'download';
  let candidate = path.join(dir, base);
  if (!fs.existsSync(candidate)) return candidate;
  const ext = path.extname(base);
  const stem = ext ? base.slice(0, base.length - ext.length) : base;
  for (let n = 1; n < 1000; n += 1) {
    candidate = path.join(dir, stem + ' (' + n + ')' + ext);
    if (!fs.existsSync(candidate)) return candidate;
  }
  return path.join(dir, stem + ' (' + Date.now() + ')' + ext);
}

function wireTab(sessionId, tab) {
  const wc = tab.view.webContents;

  // Downloads auto-save into ~/Downloads (picker-free, like the headless
  // pane) and report progress as forwarded CDP events. A page debugger
  // session cannot call Browser.setDownloadBehavior, so will-download is
  // the desktop lane's equivalent. The dangerous-file interstitial is the
  // user's call: this never accepts on their behalf.
  wc.on('will-download', (_event, item) => {
    const guid = DOWNLOAD_GUID_PREFIX + nextDownloadNumber++;
    const filename = item.getFilename() || '';
    const url = typeof item.getURL === 'function' ? item.getURL() : '';
    let downloadPath = '';
    try {
      downloadPath = uniqueDownloadPath(path.join(require('os').homedir(), 'Downloads'), filename);
      item.setSavePath(downloadPath);
    } catch (_err) { /* fall back to Electron's default path */ }
    broadcastEvent({
      sessionId,
      tabId: tab.id,
      method: 'Page.downloadWillBegin',
      params: { guid, url, suggestedFilename: filename },
    });
    item.on('updated', (_e, state) => {
      broadcastEvent({
        sessionId,
        tabId: tab.id,
        method: 'Page.downloadProgress',
        params: {
          guid,
          state: state === 'interrupted' ? 'canceled' : 'inProgress',
          totalBytes: item.getTotalBytes(),
          receivedBytes: item.getReceivedBytes(),
        },
      });
    });
    item.once('done', (_e, state) => {
      broadcastEvent({
        sessionId,
        tabId: tab.id,
        method: 'Page.downloadProgress',
        params: {
          guid,
          state: state === 'completed' ? 'completed' : 'canceled',
          totalBytes: item.getTotalBytes(),
          receivedBytes: item.getReceivedBytes(),
        },
      });
    });
  });

  // Forward unsolicited CDP events to the Go server's capture rings.
  // sendCommand replies are not events and never reach this listener.
  wc.debugger.on('message', (_event, method, params) => {
    if (!FORWARDED_EVENTS.has(method)) return;
    broadcastEvent({ sessionId, tabId: tab.id, method, params: params || {} });
  });

  // Popups become a new tab in the same session; no native windows.
  wc.setWindowOpenHandler(({ url }) => {
    if (win && !win.isDestroyed()) {
      createTab(sessionId, url || 'about:blank', true);
      syncVisibility();
      pushState(sessionId);
    }
    return { action: 'deny' };
  });

  wc.on('did-navigate', (_event, navUrl) => {
    if (typeof navUrl === 'string' && navUrl) tab.url = navUrl;
    tab.error = '';
    pushState(sessionId);
  });

  wc.on('did-navigate-in-page', (_event, navUrl, isMainFrame) => {
    if (isMainFrame === false) return;
    if (typeof navUrl === 'string' && navUrl) tab.url = navUrl;
    pushState(sessionId);
  });

  wc.on('page-title-updated', (_event, title) => {
    tab.title = typeof title === 'string' ? title : '';
    pushState(sessionId);
  });

  wc.on('did-start-loading', () => {
    tab.loading = true;
    tab.error = '';
    pushState(sessionId);
  });

  wc.on('did-stop-loading', () => {
    tab.loading = false;
    pushState(sessionId);
  });

  wc.on('did-fail-load', (_event, errorCode, errorDescription, _validatedURL, isMainFrame) => {
    if (isMainFrame === false) return;
    if (errorCode === -3) return; // ERR_ABORTED: superseded navigation, not a failure
    tab.error = errorDescription || 'load failed (' + errorCode + ')';
    tab.loading = false;
    pushState(sessionId);
  });

  wc.on('before-input-event', (event, input) => {
    if (!input || input.type !== 'keyDown' || input.isAutoRepeat) return;
    const mod = process.platform === 'darwin' ? input.meta === true : input.control === true;
    if (!mod || input.alt) return;
    const key = String(input.key || '').toLowerCase();
    if (key === 't') {
      event.preventDefault();
      if (!win || win.isDestroyed()) return;
      createTab(sessionId, 'about:blank', true);
      syncVisibility();
      pushState(sessionId);
      return;
    }
    if (key === 'w') {
      event.preventDefault();
      const session = sessions.get(sessionId);
      if (!session) return;
      closeTabInSession(sessionId, session.activeTabId);
      return;
    }
    if (key === 'l') {
      event.preventDefault();
      if (win && !win.isDestroyed() && win.webContents && !win.webContents.isDestroyed()) {
        win.webContents.focus();
        try {
          win.webContents.send(EVENT_FOCUS_ADDRESS);
        } catch (_err) {
          // Window closed mid-keypress.
        }
      }
    }
  });
}

/** Creates one about:blank tab when the session has none; leaves tabs alone otherwise. */
function ensureTab(sessionId) {
  const session = sessions.get(sessionId);
  if (session && session.tabs.length > 0) {
    return getActiveTab(sessionId);
  }
  const tab = createTab(sessionId, 'about:blank', true);
  if (!tab) return null;
  syncVisibility();
  pushState(sessionId);
  return tab;
}

function selectTabInSession(sessionId, tabId) {
  const session = sessions.get(sessionId);
  if (!session || !tabId) return false;
  const tab = session.tabs.find((item) => item.id === tabId);
  if (!tab) return false;
  if (session.activeTabId !== tab.id) {
    session.activeTabId = tab.id;
    syncVisibility();
    pushState(sessionId);
  }
  return true;
}

function closeTabInSession(sessionId, tabId) {
  const session = sessions.get(sessionId);
  if (!session || session.tabs.length === 0) return;
  const wanted = tabId || session.activeTabId;
  const index = session.tabs.findIndex((tab) => tab.id === wanted);
  if (index === -1) return;
  const [tab] = session.tabs.splice(index, 1);
  const wasActive = session.activeTabId === tab.id;
  destroyTabView(tab);
  if (session.tabs.length === 0) {
    session.activeTabId = '';
    createTab(sessionId, 'about:blank', true);
  } else if (wasActive) {
    const neighbour = session.tabs[Math.min(index, session.tabs.length - 1)];
    session.activeTabId = neighbour.id;
  }
  syncVisibility();
  pushState(sessionId);
}

function dropSession(sessionId) {
  const session = sessions.get(sessionId);
  if (session) {
    for (const tab of session.tabs) destroyTabView(tab);
    session.tabs = [];
    session.activeTabId = '';
    sessions.delete(sessionId);
  }
  if (attachedSessionId === sessionId) attachedSessionId = '';
  syncVisibility();
  pushState(sessionId);
  return emptyState(sessionId);
}

/**
 * Only the attached session's active view is visible, at the last reported
 * bounds. Every other view (inactive tabs, other sessions) is hidden but alive.
 */
function syncVisibility() {
  const hasWindow = !!win && !win.isDestroyed();
  for (const [sessionId, session] of sessions) {
    for (const tab of session.tabs) {
      const view = tab.view;
      if (!view) continue;
      const show =
        hasWindow &&
        sessionId === attachedSessionId &&
        tab.id === session.activeTabId &&
        !!panelBounds;
      try {
        if (show) {
          view.setBounds(panelBounds);
          view.setVisible(true);
        } else {
          view.setVisible(false);
        }
      } catch (_err) {
        // View destroyed with the window.
      }
    }
  }
}

function normalizeBounds(input) {
  if (!input || typeof input !== 'object') return null;
  const x = Number(input.x);
  const y = Number(input.y);
  const width = Number(input.width);
  const height = Number(input.height);
  if (![x, y, width, height].every((value) => Number.isFinite(value))) return null;
  if (width <= 0 || height <= 0) return null;
  return {
    x: Math.max(0, Math.round(x)),
    y: Math.max(0, Math.round(y)),
    width: Math.max(1, Math.round(width)),
    height: Math.max(1, Math.round(height)),
  };
}

// ---------------------------------------------------------------------------
// IPC bridge operations (called from the main UI through preload.js)
// ---------------------------------------------------------------------------

function requiredSessionId(value) {
  if (typeof value !== 'string' || !value.trim()) {
    throw new Error('ogdesktop: sessionId is required');
  }
  return value.trim();
}

function attachedAliveSession() {
  if (!attachedSessionId) return '';
  if (!win || win.isDestroyed()) return '';
  return attachedSessionId;
}

// activeViewSessionId names the view the shell is showing: the attached
// session when it holds a tab, else the first session that does. '' when the
// shell holds no tab at all.
function activeViewSessionId() {
  if (attachedSessionId) {
    const attached = sessions.get(attachedSessionId);
    if (attached && attached.tabs.length > 0) return attachedSessionId;
  }
  for (const [id, session] of sessions) {
    if (session && session.tabs.length > 0) return id;
  }
  return attachedSessionId || '';
}

function attachSession(sessionId) {
  if (!win || win.isDestroyed()) return stateFor(sessionId);
  attachedSessionId = sessionId;
  ensureTab(sessionId);
  syncVisibility();
  pushState(sessionId);
  return stateFor(sessionId);
}

function detachSession(sessionId) {
  const target = typeof sessionId === 'string' && sessionId ? sessionId : attachedSessionId;
  if (!target) return;
  if (attachedSessionId === target) attachedSessionId = '';
  syncVisibility();
}

function setPanelBounds(rect) {
  const next = normalizeBounds(rect);
  if (!next) return;
  panelBounds = next;
  syncVisibility();
}

function navigateAttached(rawUrl) {
  const sessionId = attachedAliveSession();
  if (!sessionId) return emptyState('');
  const tab = ensureTab(sessionId);
  if (!tab) return stateFor(sessionId);
  const target = typeof rawUrl === 'string' && rawUrl.trim() ? rawUrl.trim() : 'about:blank';
  tab.url = target;
  tab.error = '';
  tab.loading = true;
  loadUrl(tab, target);
  syncVisibility();
  pushState(sessionId);
  return stateFor(sessionId);
}

function newTabAttached(rawUrl) {
  const sessionId = attachedAliveSession();
  if (!sessionId) return emptyState('');
  const url = typeof rawUrl === 'string' && rawUrl.trim() ? rawUrl.trim() : 'about:blank';
  createTab(sessionId, url, true);
  syncVisibility();
  pushState(sessionId);
  return stateFor(sessionId);
}

function selectTabAttached(id) {
  const sessionId = attachedAliveSession();
  if (!sessionId) return emptyState('');
  selectTabInSession(sessionId, typeof id === 'string' ? id : '');
  return stateFor(sessionId);
}

function closeTabAttached(id) {
  const sessionId = attachedAliveSession();
  if (!sessionId) return emptyState('');
  const session = sessions.get(sessionId);
  const target = typeof id === 'string' && id ? id : session ? session.activeTabId : '';
  closeTabInSession(sessionId, target);
  return stateFor(sessionId);
}

function backAttached() {
  const sessionId = attachedAliveSession();
  if (!sessionId) return emptyState('');
  const tab = ensureTab(sessionId);
  const wc = tab && tab.view ? tab.view.webContents : null;
  if (wc && !wc.isDestroyed()) {
    try {
      const history = wc.navigationHistory;
      if (history && history.canGoBack()) history.goBack();
    } catch (_err) {
      // No navigation history available yet.
    }
  }
  return stateFor(sessionId);
}

function forwardAttached() {
  const sessionId = attachedAliveSession();
  if (!sessionId) return emptyState('');
  const tab = ensureTab(sessionId);
  const wc = tab && tab.view ? tab.view.webContents : null;
  if (wc && !wc.isDestroyed()) {
    try {
      const history = wc.navigationHistory;
      if (history && history.canGoForward()) history.goForward();
    } catch (_err) {
      // No navigation history available yet.
    }
  }
  return stateFor(sessionId);
}

function reloadAttached() {
  const sessionId = attachedAliveSession();
  if (!sessionId) return emptyState('');
  const tab = ensureTab(sessionId);
  const wc = tab && tab.view ? tab.view.webContents : null;
  if (wc && !wc.isDestroyed()) {
    try {
      wc.reload();
    } catch (_err) {
      // View closing mid-reload.
    }
  }
  return stateFor(sessionId);
}

function senderIsMainUi(event) {
  if (!win || win.isDestroyed()) return false;
  const contents = win.webContents;
  if (!contents || contents.isDestroyed()) return false;
  return !!event && event.sender === contents;
}

ipcMain.handle(IPC_BROWSER_CHANNEL, async (event, method, payload) => {
  if (!senderIsMainUi(event)) {
    throw new Error('ogdesktop: browser ipc is only available to the main window');
  }
  const data = payload && typeof payload === 'object' && !Array.isArray(payload) ? payload : {};
  switch (method) {
    case 'attach':
      return attachSession(requiredSessionId(data.sessionId));
    case 'detach': {
      const sessionId = typeof data.sessionId === 'string' && data.sessionId ? data.sessionId : attachedSessionId;
      detachSession(sessionId);
      return undefined;
    }
    case 'setBounds':
      setPanelBounds(data);
      return undefined;
    case 'navigate':
      return navigateAttached(data.url);
    case 'newTab':
      return newTabAttached(data.url);
    case 'selectTab':
      return selectTabAttached(data.id);
    case 'closeTab':
      return closeTabAttached(data.id);
    case 'back':
      return backAttached();
    case 'forward':
      return forwardAttached();
    case 'reload':
      return reloadAttached();
    case 'getState':
      return stateFor(requiredSessionId(data.sessionId));
    default:
      throw new Error('ogdesktop: unknown browser method: ' + String(method));
  }
});

// ---------------------------------------------------------------------------
// Control bridge (loopback HTTP, JSON)
// ---------------------------------------------------------------------------

function sendJson(res, status, payload) {
  if (!res || res.writableEnded) return;
  const body = JSON.stringify(payload === undefined ? null : payload);
  try {
    res.writeHead(status, {
      'Content-Type': 'application/json',
      'Content-Length': Buffer.byteLength(body),
      'Cache-Control': 'no-store',
    });
    res.end(body);
  } catch (_err) {
    // Client went away.
  }
}

function readJsonBody(req) {
  return new Promise((resolve, reject) => {
    let size = 0;
    let settled = false;
    const chunks = [];
    const fail = (err) => {
      if (settled) return;
      settled = true;
      reject(err);
    };
    req.on('data', (chunk) => {
      if (settled) return;
      size += chunk.length;
      if (size > MAX_BODY_BYTES) {
        fail(httpError(413, 'request body too large'));
        try {
          req.destroy();
        } catch (_err) {
          // ignore
        }
        return;
      }
      chunks.push(chunk);
    });
    req.on('end', () => {
      if (settled) return;
      settled = true;
      const text = Buffer.concat(chunks).toString('utf8').trim();
      if (!text) {
        resolve({});
        return;
      }
      try {
        const parsed = JSON.parse(text);
        if (parsed === null || typeof parsed !== 'object' || Array.isArray(parsed)) {
          reject(httpError(400, 'request body must be a JSON object'));
          return;
        }
        resolve(parsed);
      } catch (_err) {
        reject(httpError(400, 'invalid JSON body'));
      }
    });
    req.on('error', (err) => fail(httpError(400, errorMessage(err))));
  });
}

function controlSessionId(body) {
  if (typeof body.sessionId !== 'string') return '';
  const id = body.sessionId.trim();
  return id;
}

async function handleControl(req, res) {
  let url;
  try {
    url = new URL(req.url || '/', 'http://127.0.0.1');
  } catch (_err) {
    return sendJson(res, 400, { error: 'invalid request url' });
  }
  const pathname = url.pathname.replace(/\/+$/, '') || '/';
  const method = req.method || 'GET';

  try {
    if (method === 'GET' && pathname === '/events') {
      // Long-lived SSE stream of unsolicited CDP events for the Go agent
      // lane. Loopback-only server; one subscriber is expected.
      res.writeHead(200, {
        'Content-Type': 'text/event-stream',
        'Cache-Control': 'no-store',
        Connection: 'keep-alive',
      });
      if (typeof res.flushHeaders === 'function') res.flushHeaders();
      eventSubscribers.add(res);
      const cleanup = () => eventSubscribers.delete(res);
      req.on('close', cleanup);
      res.on('close', cleanup);
      res.on('error', cleanup);
      return;
    }

    if (method === 'GET' && pathname === '/health') {
      return sendJson(res, 200, { ok: true, version: ELECTRON_VERSION });
    }

    if (method === 'GET' && pathname === '/state') {
      const want = (url.searchParams.get('session') || '').trim();
      // Without ?session=, answer from the attached session's active view
      // (else the first session that holds a tab): the agent's default-op
      // path asks before any session is named.
      return sendJson(res, 200, stateFor(want || activeViewSessionId()));
    }

    if (method === 'POST' && pathname === '/ensure') {
      const body = await readJsonBody(req);
      const sessionId = controlSessionId(body);
      if (!sessionId) return sendJson(res, 400, { error: 'sessionId is required' });
      ensureTab(sessionId);
      return sendJson(res, 200, stateFor(sessionId));
    }

    if (method === 'POST' && pathname === '/tab') {
      const body = await readJsonBody(req);
      const sessionId = controlSessionId(body);
      if (!sessionId) return sendJson(res, 400, { error: 'sessionId is required' });
      const action = typeof body.action === 'string' ? body.action : '';
      const tabId = typeof body.tabId === 'string' ? body.tabId : '';
      const tabUrl = typeof body.url === 'string' ? body.url.trim() : '';

      if (action === 'newTab') {
        createTab(sessionId, tabUrl || 'about:blank', true);
        syncVisibility();
        pushState(sessionId);
        return sendJson(res, 200, stateFor(sessionId));
      }
      if (action === 'selectTab') {
        selectTabInSession(sessionId, tabId);
        return sendJson(res, 200, stateFor(sessionId));
      }
      if (action === 'closeTab') {
        const active = getActiveTab(sessionId);
        closeTabInSession(sessionId, tabId || (active ? active.id : ''));
        return sendJson(res, 200, stateFor(sessionId));
      }
      if (action === 'drop') {
        return sendJson(res, 200, dropSession(sessionId));
      }
      return sendJson(res, 400, { error: 'unknown action: ' + (action || '(none)') });
    }

    if (method === 'POST' && pathname === '/cdp') {
      const body = await readJsonBody(req);
      const sessionId = controlSessionId(body);
      if (!sessionId) return sendJson(res, 400, { error: 'sessionId is required' });
      const cdpMethod = typeof body.method === 'string' ? body.method.trim() : '';
      if (!cdpMethod) return sendJson(res, 400, { error: 'method is required' });
      const params =
        body.params && typeof body.params === 'object' && !Array.isArray(body.params)
          ? body.params
          : {};

      const wantTabId = typeof body.tabId === 'string' ? body.tabId.trim() : '';
      let tab = ensureTab(sessionId);
      if (wantTabId) {
        const session = sessions.get(sessionId);
        const named = session ? session.tabs.find((t) => t.id === wantTabId) : null;
        if (!named) return sendJson(res, 404, { error: 'tab not found: ' + wantTabId });
        tab = named;
      }
      const wc = tab && tab.view ? tab.view.webContents : null;
      if (!wc || wc.isDestroyed()) {
        return sendJson(res, 502, { error: 'active tab view is not available' });
      }
      try {
        ensureCapture(tab);
        if (!wc.debugger.isAttached()) {
          return sendJson(res, 502, { error: 'debugger attach failed: debugger is not attached' });
        }
      } catch (err) {
        return sendJson(res, 502, { error: 'debugger attach failed: ' + errorMessage(err) });
      }
      try {
        const timeoutMs = cdpMethod === 'Page.captureScreenshot' ? 5000 : CDP_TIMEOUT_MS;
        const result = await Promise.race([
          wc.debugger.sendCommand(cdpMethod, params),
          new Promise((_resolve, reject) => {
            const timer = setTimeout(
              () => reject(httpError(504, 'CDP command timed out: ' + cdpMethod)),
              timeoutMs
            );
            if (timer && typeof timer.unref === 'function') timer.unref();
          }),
        ]);
        return sendJson(res, 200, { result: result === undefined ? null : result });
      } catch (err) {
        // A hidden or occluded WebContentsView can stall Page.captureScreenshot
        // even though the page is painted at its 1280x800 layout box. Electron's
        // own capturePage still returns the frame, so the agent screenshot works
        // with the panel closed.
        if (cdpMethod === 'Page.captureScreenshot') {
          try {
            const quality = Number.isFinite(Number(params.quality))
              ? Math.max(1, Math.min(100, Math.round(Number(params.quality))))
              : 80;
            const image = await wc.capturePage();
            if (image && !image.isEmpty()) {
              return sendJson(res, 200, {
                result: { data: image.toJPEG(quality).toString('base64') },
              });
            }
          } catch (_captureErr) {
            // Fall through to the CDP error below.
          }
        }
        return sendJson(res, 502, { error: errorMessage(err) });
      }
    }

    if (
      pathname === '/health' ||
      pathname === '/state' ||
      pathname === '/ensure' ||
      pathname === '/tab' ||
      pathname === '/cdp' ||
      pathname === '/events'
    ) {
      return sendJson(res, 405, { error: 'method not allowed' });
    }
    return sendJson(res, 404, { error: 'not found' });
  } catch (err) {
    const status = err && Number.isInteger(err.status) ? err.status : 500;
    return sendJson(res, status, { error: errorMessage(err) });
  }
}

function startControlServer(port) {
  if (!port) return null;
  const server = http.createServer((req, res) => {
    handleControl(req, res).catch((err) => {
      const status = err && Number.isInteger(err.status) ? err.status : 500;
      sendJson(res, status, { error: errorMessage(err) });
    });
  });
  server.on('error', (err) => {
    console.error('[ogcode-desktop] control bridge error: ' + errorMessage(err));
  });
  server.listen(port, '127.0.0.1', () => {
    console.log('[ogcode-desktop] control bridge listening on http://127.0.0.1:' + port);
  });
  controlServer = server;
  return server;
}

// ---------------------------------------------------------------------------
// Window and app lifecycle
// ---------------------------------------------------------------------------

function createWindow() {
  const window = new BrowserWindow({
    width: 1440,
    height: 900,
    minWidth: 1024,
    minHeight: 700,
    title: DISPLAY_NAME,
    icon: windowIconPath(),
    webPreferences: {
      preload: path.join(__dirname, 'preload.js'),
      contextIsolation: true,
      nodeIntegration: false,
      sandbox: true,
    },
  });
  win = window;

  // The page names the browser tab after the project (document.title); the
  // desktop window keeps "ogcode — <project>" so the product name stays beside
  // it.
  window.on('page-title-updated', (event) => {
    event.preventDefault();
  });

  window.on('closed', () => {
    if (win === window) win = null;
    attachedSessionId = '';
    panelBounds = null;
    sessions.clear();
  });

  window.webContents.on('did-fail-load', (_event, errorCode, errorDescription, validatedURL, isMainFrame) => {
    if (isMainFrame === false) return;
    console.error(
      '[ogcode-desktop] window load failed: ' +
        (validatedURL || '') +
        ' ' +
        (errorDescription || '') +
        ' (' +
        String(errorCode) +
        ')'
    );
  });

  window.loadURL(UI_URL).catch((err) => {
    console.error('[ogcode-desktop] failed to load ' + UI_URL + ': ' + errorMessage(err));
  });
  return window;
}

// applyAppIdentity sets the OS-level name and icon that do not come from the
// window itself: the macOS Dock icon and the About panel. The macOS bundle
// name/icon are branded on disk by internal/desktop; a failure here must never
// stop the window from opening.
function applyAppIdentity() {
  try {
    if (process.platform === 'darwin' && app.dock && typeof app.dock.setIcon === 'function') {
      app.dock.setIcon(ICON_PNG);
    }
    if (typeof app.setAboutPanelOptions === 'function') {
      app.setAboutPanelOptions({
        applicationName: DISPLAY_NAME,
        applicationIconPath: process.platform === 'darwin' ? ICON_ICNS : ICON_PNG,
      });
    }
  } catch (err) {
    console.error('[ogcode-desktop] failed to set the app name/icon: ' + errorMessage(err));
  }
}

// The ogcode server the window is showing, for the identity poll below.
const UI_ORIGIN = (() => {
  try {
    return new URL(UI_URL).origin;
  } catch (_err) {
    return '';
  }
})();
const IDENTITY_POLL_MS = 2000;
let identityTimer = null;

// refreshProjectIdentity asks the ogcode server for the project's current
// window identity and re-applies the icons when the user picked a different
// accent colour in Settings. The server re-renders the tinted icon set when
// the colour changed. Best-effort: an unreachable or older server is ignored.
async function refreshProjectIdentity() {
  if (!UI_ORIGIN || !PROJECT_ID || typeof fetch !== 'function') return;
  try {
    const res = await fetch(UI_ORIGIN + '/api/desktop/identity', { method: 'POST' });
    if (!res.ok) return;
    const info = await res.json();
    if (!info || typeof info.color !== 'string' || info.color === PROJECT_COLOR) return;
    PROJECT_COLOR = info.color;
    if (typeof info.iconPng === 'string' && info.iconPng) ICON_PNG = info.iconPng;
    if (typeof info.iconIcns === 'string' && info.iconIcns) ICON_ICNS = info.iconIcns;
    if (typeof info.iconIco === 'string' && info.iconIco) ICON_ICO = info.iconIco;
    applyAppIdentity();
    if (win && !win.isDestroyed() && typeof win.setIcon === 'function') {
      try {
        win.setIcon(windowIconPath());
      } catch (_err) {
        // The window keeps its last icon.
      }
    }
  } catch (_err) {
    // Best-effort poll only.
  }
}

// startWindowedApp registers the window lifecycle and then opens the window,
// the control bridge and the identity poll.
function startWindowedApp() {
  app.whenReady().then(() => {
    applyAppIdentity();
    createWindow();
    startControlServer(CONTROL_PORT);
    if (PROJECT_ID) {
      identityTimer = setInterval(refreshProjectIdentity, IDENTITY_POLL_MS);
      if (identityTimer && typeof identityTimer.unref === 'function') identityTimer.unref();
    }
  });

  app.on('window-all-closed', () => {
    if (identityTimer) {
      clearInterval(identityTimer);
      identityTimer = null;
    }
    app.quit();
  });

  app.on('will-quit', () => {
    if (controlServer) {
      try {
        controlServer.close();
      } catch (_err) {
        // ignore
      }
      controlServer = null;
    }
  });
}

// bringExistingWindowToFront hands a second launch to the window that is
// already running: restore if minimised, show if hidden, then focus.
function bringExistingWindowToFront() {
  if (!win || win.isDestroyed()) return;
  if (typeof win.isMinimized === 'function' && win.isMinimized() && typeof win.restore === 'function') {
    win.restore();
  }
  if (typeof win.show === 'function') win.show();
  if (typeof win.focus === 'function') win.focus();
}

// One window per app instance. `ogcode app` keys the profile per project and
// reuses a running server, so a second launch for the same project would share
// one Chromium profile and its attach would silently replace the first shell.
// The lock makes the second launch focus the existing window and quit here.
const singleInstanceLock =
  typeof app.requestSingleInstanceLock === 'function' ? app.requestSingleInstanceLock() : true;
if (!singleInstanceLock) {
  app.quit();
} else {
  app.on('second-instance', () => {
    bringExistingWindowToFront();
  });
  startWindowedApp();
}
