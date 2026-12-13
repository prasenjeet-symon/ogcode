// ogweb — MV3 service worker.
//
// Connects to THE local ogcode hub over one WebSocket and executes takeover
// ops (navigate / snapshot / content / click / type / key / scroll /
// screenshot) on tabs the user has explicitly granted to the project that
// asked. The hub multiplexes every project server, so there is one socket, one
// key and one reconnect loop for the whole machine.
//
// Wire contract: PROTOCOL.md — v2 on the hub leg, the unchanged v1 body on the
// project leg the hub forwards. Defensive posture: nothing thrown here may
// kill the ws loop; every op is answered with a result frame, always.
"use strict";

// ---------------------------------------------------------------------------
// Constants
// ---------------------------------------------------------------------------
// The hub leg is protocol 2. The hello body forwarded to a project stays v1, so
// PROTOCOL_VERSION is what a project server reads and must not change.
const HUB_PROTOCOL_VERSION = 2;
const PROTOCOL_VERSION = 1;
const EXT_VERSION = chrome.runtime.getManifest().version;

const HEARTBEAT_MS = 15000;        // {"type":"ping"} cadence while connected
const HEARTBEAT_DEADLINE_MS = HEARTBEAT_MS * 2; // two missed pongs = a dead socket
const CLICK_SETTLE_MS = 120;       // wait before the post-click read-back
const BACKOFF_MIN_MS = 1000;       // reconnect backoff start
const BACKOFF_MAX_MS = 30000;      // reconnect backoff cap
const ALARM_RECONNECT = "ogweb-reconnect"; // SW-suspend fallback during backoff (single stable name)
const ALARM_RECONNECT_MINUTES = 1; // repeating reconnect-alarm cadence (~60s)
const HELLO_DEBOUNCE_MS = 300;     // coalesce tabs-changed hellos
const LOAD_TIMEOUT_MS = 12000;     // how long navigate waits for the load
const TEXT_CAP = 20000;            // content: body.innerText cap
const ELEMENT_TEXT_CAP = 120;      // snapshot: per-element text cap
const ELEMENT_CAP = 300;           // snapshot: max elements per page
const SELECTOR_CAP = 200;          // snapshot: selector string cap
const SNAPSHOT_JSON_CAP = 50000;   // snapshot: target size for the JSON payload
const SCREENSHOT_EDGE_MAX = 1024;  // screenshot: delivered image long edge
const SCREENSHOT_JPEG_QUALITY = 0.8; // screenshot: JPEG encoding quality
const CAPTURE_MAX = 300;           // passive capture: default entries kept per tab, per ring
const CAPTURE_RING_SAVE_MS = 300;  // debounce for persisting a tab's rings to storage.session
const ACTIVE_CLEAR_MS = 1500;      // clear the panel's in-use tab this long after an op settles
const OP_LOG_MAX = 50;             // recent ops kept for the side panel's log
const NET_URL_CAP = 500;           // passive capture: stored request url cap
const CONSOLE_TEXT_CAP = 2000;     // passive capture: console/exception text cap
const BODY_TEXT_CAP = 65536;       // network body fetch: returned character cap
const SESSION_OP_LOG = "opLog";  // chrome.storage.session: recentOps across worker suspension
const STALE_MSG = "snapshot stale — run snapshot again";
const NOT_GRANTED_MSG = "is not granted for takeover";

// chrome.storage.local keys (documented in README.md)
const K_CAPTURE = "captureSettings"; // {enabled,max,network,console} for passive capture
const K_HUB = "hub";               // {origin:"http://127.0.0.1:7800", key:"<hex>", mode:"native"}
const K_GRANTS = "grants";         // {"<serverId>":[tabIds…]}

// v1 storage, read once on the first boot after the upgrade only to remove it:
// one paired project (origin + token) and a flat tab list. A flat grant names no
// project, so it cannot be mapped onto a hub server — those grants are dropped
// and the user re-ticks (documented in PROTOCOL.md).
const K_V1_ORIGIN = "serverOrigin";
const K_V1_TOKEN = "pairToken";
const K_V1_MODE = "pairMode";
const K_V1_GRANTED = "grantedTabs";
const V1_KEYS = [K_V1_ORIGIN, K_V1_TOKEN, K_V1_MODE, K_V1_GRANTED];

const NATIVE_HOST_NAME = "com.ogcode"; // native messaging host installed with the ogcode app
const NATIVE_HUB_TIMEOUT_MS = 8000;   // one hub request: the host may spawn the hub first
const NATIVE_HUB_RETRY_MS = 5000;     // cooldown after a failed host attempt
const CONNECT_FAILURES_BEFORE_REPAIR = 3; // then ask the host for a fresh port + key
const REPAIR_THROTTLE_MS = 60000;      // native re-request cooldown
const CONTENT_MAX_CHARS = 200000;      // hard ceiling for one browser_content read

// ---------------------------------------------------------------------------
// State
// ---------------------------------------------------------------------------
let ws = null;                     // the hub socket or null
let wantConnected = true;          // hub mode has no user "off": always reconnect
let backoffMs = BACKOFF_MIN_MS;
let reconnectTimer = null;
let connecting = false;  // in-flight connect construction (openSocket guard)
let connectEpoch = 0;    // bumped by repairHub(): host replies from older intents are void
let pingTimer = null;
let helloTimer = null;
const helloPending = new Set();    // server ids awaiting a hello, "*" for every server
let status = { state: "disconnected", detail: "" };

let lastPongAt = 0; // heartbeat liveness: a pong must land within the deadline
let connectFailures = 0; // handshakes that never opened since the last success
let lastRepairAt = 0; // throttle for a native hub re-request
let hubConfig = null; // {origin,key,mode} the socket is (or will be) dialled with
let hubPort = 0;      // the port the hub announces in hub_state (0 until it does)
let hubVersion = "";  // the hub's own version, from hub_state

let servers = new Map(); // serverId -> {server,project,dir,port,status,version,tabs}
const greeted = new Set(); // server ids already greeted on the CURRENT socket

let grants = new Map();           // serverId -> Set<tabId> the user allow-listed
let captureSettings = null;       // sanitized captureSettings (lazy: see getCaptureSettings)
let recentOps = [];               // last OP_LOG_MAX settled {at,op,tabId,server,project,ok,ms,error?}
let activeTabId = 0;              // tab the side panel marks as in use
let activeClearTimer = null;
const snapshots = new Map();       // "<server>:<tabId>" -> {refToSel: Map, refMeta: Map, url, at}
const tabLocks = new Map();        // tabId -> promise tail, serialises debugger ops
const watchedTabs = new Set();     // tabIds holding a persistent capture debugger session
const attachAttempts = new Map();  // tabId -> unsettled attaches WE started (disambiguates "already attached": ours vs DevTools)
const netRings = new Map();        // tabId -> capped network request entries (see capture)
const orphanTabs = new Map();  // opened tabId -> {opener, server}: the driven click that opened it
const consoleRings = new Map();    // tabId -> capped console entries (see capture)
const dialogTabs = new Map();      // tabId -> {type,message,defaultPrompt,url} while a JS dialog is open
const ringTimers = new Map();      // tabId -> pending capture-ring persistence timer
const sessionFallback = new Map(); // storage.session stand-in when the API is absent (harness/old Chrome)
const downloadState = new Map();   // download id -> last seen chrome.downloads item (capped, see opDownload)
const ownDownloadIds = new Set();  // ids THIS extension started via downloads.download — the interceptor must never cancel its own re-download
let downloadInterceptArmed = null; // {url, filename, resolve, timer} while a download op waits for a page download to intercept

// Grants are per hub server: {serverId: Set<tabId>}. The union is what a single
// debugger watch and the toolbar badge need — Chrome has one session per tab.
function grantsFor(serverId) {
  const key = String(serverId || "");
  let set = grants.get(key);
  if (!set) { set = new Set(); grants.set(key, set); }
  return set;
}

function grantsObject() {
  const out = {};
  for (const [server, set] of grants) {
    if (set && set.size) out[server] = [...set].sort((a, b) => a - b);
  }
  return out;
}

function parseGrants(raw) {
  const out = new Map();
  if (!raw || typeof raw !== "object" || Array.isArray(raw)) return out;
  for (const [server, ids] of Object.entries(raw)) {
    const set = toIdSet(ids);
    if (server && set.size) out.set(String(server), set);
  }
  return out;
}

// Read-only lookup: a gate check for an unknown server must not add a set.
function hasGrant(serverId, tabId) {
  const set = grants.get(String(serverId || ""));
  return !!set && set.has(tabId);
}

function grantedUnion() {
  const out = new Set();
  for (const set of grants.values()) for (const id of set) out.add(id);
  return out;
}

// A tab stays watched while ANY server holds it; dialog tracking is per tab too.
function anyGrant(tabId) {
  for (const set of grants.values()) if (set.has(tabId)) return true;
  return false;
}

function saveGrants() {
  try {
    chrome.storage.local.set({ [K_GRANTS]: grantsObject() },
      () => { void chrome.runtime.lastError; });
  } catch (e) { /* storage unavailable: the in-memory sets still apply */ }
}

// ---------------------------------------------------------------------------
// Small utilities
// ---------------------------------------------------------------------------
function asMsg(e) {
  if (!e) return "unknown error";
  if (typeof e === "string") return e;
  if (e.message) return String(e.message);
  return String(e);
}

function safeSnippet(s, n = 120) {
  try {
    const t = String(s).replace(/\s+/g, " ").trim();
    return t.length > n ? t.slice(0, n) + "…" : t;
  } catch (e) { return "?"; }
}

function toIdSet(raw) {
  const out = new Set();
  if (Array.isArray(raw)) {
    for (const v of raw) {
      const n = Number(v);
      if (Number.isInteger(n) && n > 0) out.add(n);
    }
  }
  return out;
}

// ---------------------------------------------------------------------------
// chrome.* promise wrappers (explicit callbacks so runtime.lastError is read
// exactly once — promise support for chrome.debugger is not assumed)
// ---------------------------------------------------------------------------
function storageGet(keys) {
  return new Promise((resolve) => chrome.storage.local.get(keys, (rows) => resolve(rows || {})));
}

// chrome.storage.local.remove, guarded: the API is absent in some harnesses and
// very old Chrome, and removing is never worth failing a boot over.
function storageRemove(keys) {
  return new Promise((resolve) => {
    try {
      if (!chrome.storage.local || typeof chrome.storage.local.remove !== "function") {
        resolve();
        return;
      }
      chrome.storage.local.remove(keys, () => { void chrome.runtime.lastError; resolve(); });
    } catch (e) { resolve(); }
  });
}

// chrome.storage.session survives service-worker suspension but is absent on
// old Chrome and in some harnesses: every access falls back to a Map so the
// rings and the op log still work in-process.
function sessionArea() {
  try {
    const s = chrome.storage && chrome.storage.session;
    return s && typeof s.get === "function" ? s : null;
  } catch (e) { return null; }
}

function sessionGet(key) {
  return new Promise((resolve) => {
    const area = sessionArea();
    if (!area) { resolve(sessionFallback.get(key)); return; }
    try {
      area.get([key], (rows) => {
        void chrome.runtime.lastError;
        const v = rows && rows[key] !== undefined ? rows[key] : sessionFallback.get(key);
        resolve(v);
      });
    } catch (e) { resolve(sessionFallback.get(key)); }
  });
}

function sessionSet(key, value) {
  sessionFallback.set(key, value);
  const area = sessionArea();
  if (!area || typeof area.set !== "function") return;
  try {
    area.set({ [key]: value }, () => { void chrome.runtime.lastError; });
  } catch (e) { /* in-memory copy is enough */ }
}

function sessionRemove(key) {
  sessionFallback.delete(key);
  const area = sessionArea();
  if (!area || typeof area.remove !== "function") return;
  try {
    area.remove([key], () => { void chrome.runtime.lastError; });
  } catch (e) { /* in-memory copy is enough */ }
}

// Passive-capture settings: OFF by default — a debugger that stays attached
// between ops with Network/Runtime/Log armed is the loudest automation signal
// there is, so capture is opt-in from the side panel. Booleans default false,
// max is clamped 20..300. Sanitized on every read and write so a bad stored
// row can never disable an op or unbound a ring.
function sanitizeCaptureSettings(raw) {
  const r = raw && typeof raw === "object" ? raw : {};
  const bool = (v, d) => (typeof v === "boolean" ? v : d);
  const n = Number(r.max);
  const max = Number.isFinite(n) ? Math.min(300, Math.max(20, Math.round(n))) : 300;
  return {
    enabled: bool(r.enabled, false),
    max: max,
    network: bool(r.network, false),
    console: bool(r.console, false),
  };
}

async function getCaptureSettings() {
  if (!captureSettings) {
    let raw = null;
    try { const rows = await storageGet([K_CAPTURE]); raw = rows[K_CAPTURE]; } catch (e) { raw = null; }
    captureSettings = sanitizeCaptureSettings(raw);
  }
  return captureSettings;
}

function captureMax() {
  return captureSettings ? captureSettings.max : CAPTURE_MAX;
}

function captureRingKey(tabId) { return "captureRing:" + tabId; }

async function hydrateCaptureRing(tabId) {
  if (netRings.has(tabId) || consoleRings.has(tabId)) return;
  let saved = null;
  try { saved = await sessionGet(captureRingKey(tabId)); } catch (e) { saved = null; }
  if (!saved || typeof saved !== "object") return;
  const max = captureMax();
  netRings.set(tabId, Array.isArray(saved.net) ? saved.net.slice(-max) : []);
  consoleRings.set(tabId, Array.isArray(saved.console) ? saved.console.slice(-max) : []);
}

function saveCaptureRing(tabId) {
  const key = captureRingKey(tabId);
  if (!netRings.has(tabId) && !consoleRings.has(tabId)) { sessionRemove(key); return; }
  const max = captureMax();
  sessionSet(key, {
    net: (netRings.get(tabId) || []).slice(-max),
    console: (consoleRings.get(tabId) || []).slice(-max),
  });
}

function scheduleCaptureRingSave(tabId) {
  const prev = ringTimers.get(tabId);
  if (prev) clearTimeout(prev);
  ringTimers.set(tabId, setTimeout(() => {
    ringTimers.delete(tabId);
    saveCaptureRing(tabId);
  }, CAPTURE_RING_SAVE_MS));
}

function deleteCaptureRing(tabId) {
  const prev = ringTimers.get(tabId);
  if (prev) clearTimeout(prev);
  ringTimers.delete(tabId);
  sessionRemove(captureRingKey(tabId));
}

function tabsQuery(query) {
  return new Promise((resolve, reject) => {
    chrome.tabs.query(query || {}, (tabs) => {
      if (chrome.runtime.lastError) reject(new Error(chrome.runtime.lastError.message));
      else resolve(tabs || []);
    });
  });
}

function tabsGet(tabId) {
  return new Promise((resolve, reject) => {
    chrome.tabs.get(tabId, (tab) => {
      const err = chrome.runtime.lastError;
      if (err || !tab) reject(new Error("tab " + tabId + " no longer exists"));
      else resolve(tab);
    });
  });
}

function tabsCreate(props) {
  return new Promise((resolve, reject) => {
    chrome.tabs.create(props, (tab) => {
      const err = chrome.runtime.lastError;
      if (err || !tab) reject(new Error("could not create tab: " + (err ? err.message : "no result")));
      else resolve(tab);
    });
  });
}

function tabsUpdate(tabId, props) {
  return new Promise((resolve, reject) => {
    chrome.tabs.update(tabId, props, (tab) => {
      const err = chrome.runtime.lastError;
      if (err) reject(new Error("could not update tab " + tabId + ": " + err.message));
      else resolve(tab);
    });
  });
}

// Tab lifecycle helpers. Back/forward surface Chrome's own error text (no
// history -> the runtime error), which the caller can act on.
function tabsRemove(tabId) {
  return new Promise((resolve, reject) => {
    chrome.tabs.remove(tabId, () => {
      const err = chrome.runtime.lastError;
      if (err) reject(new Error(err.message || String(err)));
      else resolve();
    });
  });
}

function tabsReload(tabId) {
  return new Promise((resolve, reject) => {
    chrome.tabs.reload(tabId, {}, () => {
      const err = chrome.runtime.lastError;
      if (err) reject(new Error(err.message || String(err)));
      else resolve();
    });
  });
}

function tabsHistory(tabId, dir) {
  return new Promise((resolve, reject) => {
    const fn = dir === "back" ? chrome.tabs.goBack : chrome.tabs.goForward;
    if (typeof fn !== "function") {
      reject(new Error("tab " + dir + " is not supported by this Chrome"));
      return;
    }
    fn.call(chrome.tabs, tabId, () => {
      const err = chrome.runtime.lastError;
      if (err) reject(new Error(err.message || String(err)));
      else resolve();
    });
  });
}

// ---------------------------------------------------------------------------
// Status + side panel messaging
// ---------------------------------------------------------------------------
function broadcast(msg) {
  let out = null;
  try { out = chrome.runtime.sendMessage(msg); } catch (e) { return; }
  if (out && typeof out.catch === "function") out.catch(() => {}); // no panel open: fine
}

function setStatus(state, detail) {
  status = { state: state, detail: detail || "" };
  broadcast({ type: "state", state: state, detail: status.detail, version: EXT_VERSION });
}

// The toolbar badge counts DISTINCT tabs granted to any project: a tab shared by
// two projects is still one tab. Guarded: the action API is absent in older
// workers and in some harnesses.
function updateBadge() {
  try {
    const a = chrome.action;
    if (!a || typeof a.setBadgeText !== "function") return;
    const n = grantedUnion().size;
    a.setBadgeText({ text: n ? String(n) : "" });
    if (typeof a.setBadgeBackgroundColor === "function") {
      a.setBadgeBackgroundColor({ color: "#ff5e1f" });
    }
  } catch (e) { /* no action API: nothing to update */ }
}

function broadcastGrants() {
  updateBadge();
  broadcast({ type: "grants", grants: grantsObject() });
}

function serverList() {
  return [...servers.values()].sort((a, b) => (a.dir || "").localeCompare(b.dir || ""));
}

function broadcastServers() {
  broadcast({ type: "servers", servers: serverList() });
}

// ---------------------------------------------------------------------------
// Native host: {type:"hub"} -> {ok:true, port, key, version}
// The host ensures the hub is running (reads ~/.ogcode/hub.json, spawns
// `ogcode hub` when the health probe fails), so one request buys the current
// port + key. No server list, no per-project token, nothing to rotate here.
// ---------------------------------------------------------------------------

// One native messaging round trip: connect, send, await the first reply, then
// disconnect from the port. Bounded by NATIVE_HUB_TIMEOUT_MS so a hung host
// cannot block the connect loop; chrome.runtime.lastError is read exactly once
// (onDisconnect), like every other chrome.* wrapper above.
function nativeHostRequest(request) {
  return new Promise((resolve, reject) => {
    let port = null;
    let timer = null;
    let done = false;
    const finish = (err, reply) => {
      if (done) return;
      done = true;
      if (timer) { clearTimeout(timer); timer = null; }
      if (port) { try { port.disconnect(); } catch (e) { /* already gone */ } port = null; }
      if (err) reject(err); else resolve(reply);
    };
    timer = setTimeout(() => {
      finish(new Error("ogcode native host did not answer within " + Math.round(NATIVE_HUB_TIMEOUT_MS / 1000) + "s"));
    }, NATIVE_HUB_TIMEOUT_MS);
    try { port = chrome.runtime.connectNative(NATIVE_HOST_NAME); } catch (e) {
      finish(new Error("ogcode native host is not available: " + asMsg(e)));
      return;
    }
    port.onMessage.addListener((reply) => finish(null, reply));
    port.onDisconnect.addListener(() => {
      const err = chrome.runtime.lastError;
      finish(new Error("ogcode native host closed without a reply" + (err ? ": " + err.message : "")));
    });
    try { port.postMessage(request); } catch (e) {
      finish(new Error("could not send the hub request: " + asMsg(e)));
    }
  });
}

// A usable stored/supplied hub: an http(s) origin and a non-empty key.
function validHub(raw) {
  if (!raw || typeof raw !== "object") return null;
  const origin = typeof raw.origin === "string" ? raw.origin.trim() : "";
  const key = typeof raw.key === "string" ? raw.key.trim() : "";
  if (!origin || !key) return null;
  let u;
  try { u = new URL(origin); } catch (e) { return null; }
  if (u.protocol !== "http:" && u.protocol !== "https:") return null;
  return {
    origin: origin.replace(/\/+$/, ""),
    key: key,
    mode: typeof raw.mode === "string" ? raw.mode : "",
  };
}

// An attempt is memoised only while it is IN FLIGHT, so overlapping triggers
// share one host launch. The memo is dropped when it settles: a single
// transient failure must not poison the whole service-worker life. A cooldown
// after a failure keeps a reconnect storm from spawning the host repeatedly.
let nativeHubPromise = null;
let nativeHubRetryAt = 0;

function requestHubFromNativeHost() {
  if (nativeHubPromise) return nativeHubPromise;
  if (Date.now() < nativeHubRetryAt) {
    return Promise.resolve({ ok: false, cooling: true, error: "the native hub request is cooling down" });
  }
  nativeHubPromise = (async () => {
    let reply;
    try {
      reply = await nativeHostRequest({ type: "hub" });
    } catch (e) {
      reply = { ok: false, error: asMsg(e) };
    }
    nativeHubPromise = null;
    if (!reply || typeof reply !== "object" || typeof reply.ok !== "boolean") {
      reply = { ok: false, error: "ogcode native host sent an unrecognised hub reply" };
    }
    if (reply.ok === true) {
      const port = Number(reply.port);
      const key = typeof reply.key === "string" ? reply.key.trim() : "";
      if (!Number.isInteger(port) || port <= 0 || port > 65535 || !key) {
        reply = { ok: false, error: "ogcode native host sent an unusable hub reply" };
      } else {
        reply = {
          ok: true,
          hub: { origin: "http://127.0.0.1:" + port, key: key, mode: "native" },
          version: typeof reply.version === "string" ? reply.version : "",
        };
      }
    }
    if (!reply.ok) nativeHubRetryAt = Date.now() + NATIVE_HUB_RETRY_MS;
    return reply;
  })();
  return nativeHubPromise;
}

// The stored hub, or one native host request that also ensures the hub is up.
// The reply is discarded when a Re-pair bumped the epoch while the host was
// thinking, so a stale reply can neither resurrect the old hub nor overwrite
// the new one.
async function loadHubConfig() {
  let rows;
  try { rows = await storageGet([K_HUB]); } catch (e) { rows = {}; }
  const stored = validHub(rows[K_HUB]);
  if (stored) { hubConfig = stored; return stored; }
  const epoch = connectEpoch;
  if (!nativeHubPromise && Date.now() >= nativeHubRetryAt) {
    setStatus("connecting", "via the ogcode app"); // the native attempt is in flight
  }
  const reply = await requestHubFromNativeHost();
  if (connectEpoch !== epoch) return null; // a Re-pair landed while the host thought
  if (!reply.ok) {
    if (!reply.cooling) console.warn("[ogcode] native hub request unavailable:", reply.error);
    setStatus("unconfigured", "no ogcode app — open the ogcode app once");
    return null;
  }
  hubConfig = reply.hub;
  if (reply.version) hubVersion = reply.version;
  try {
    chrome.storage.local.set({ [K_HUB]: reply.hub }, () => { void chrome.runtime.lastError; });
  } catch (e) { /* the in-memory config still connects */ }
  return hubConfig;
}

// One socket, one credential: ws(s)://<hub host>/api/hub. The key never rides
// in the URL — openSocket presents it as the ogcode-key-<key> subprotocol.
function buildHubUrl(hub) {
  let u;
  try { u = new URL(hub.origin); } catch (e) { return null; }
  if (u.protocol !== "http:" && u.protocol !== "https:") return null;
  // host kept as-is: URL.parse canonicalises it (dropping :443), so copy the
  // substring between the scheme and the first /?# verbatim instead.
  const m = /^[a-z][a-z\d+.-]*:\/\/([^/?#]+)/i.exec(String(hub.origin));
  const host = (m && m[1]) || u.host;
  if (!host || !hub.key) return null;
  const scheme = u.protocol === "https:" ? "wss:" : "ws:";
  return scheme + "//" + host + "/api/hub";
}

function hubLabel(hub) {
  const m = /:\/\/([^/?#]+)/.exec(String((hub && hub.origin) || ""));
  return "hub " + (m ? m[1] : "?");
}

// ---------------------------------------------------------------------------
// WebSocket lifecycle — ONE socket to the hub, for every project.
// ---------------------------------------------------------------------------
function connect() {
  wantConnected = true;
  syncConnectAlarm(); // arm the suspend insurance before the first attempt
  if (ws && (ws.readyState === 0 || ws.readyState === 1)) return;
  clearTimeout(reconnectTimer);
  reconnectTimer = null;
  void openSocket();
}

// Auto (re)connect after a service worker restart. Hub mode has no user
// "Connect" toggle to consult: a stored hub (or the native host) is the intent.
function selfHealConnect() {
  connect();
}

async function openSocket() {
  if (ws && (ws.readyState === 0 || ws.readyState === 1)) return;
  if (!wantConnected) return;
  if (connecting) {
    // Another construction is already in flight (boot, onStartup, a racing
    // storage change, the reconnect timer): it owns the socket — building a
    // second one would have this call's socket overwrite `ws` while the first
    // leaks open.
    return;
  }
  connecting = true;
  try {
    const hub = await loadHubConfig();
    // The settings read and the host round trip both await: a concurrent
    // construction may have won, and a Re-pair may have voided this intent.
    if (ws && (ws.readyState === 0 || ws.readyState === 1)) return;
    if (!wantConnected) return;
    if (!hub) {
      // No hub config (the host failed or is cooling down). Keep asking on the
      // backoff cadence instead of stalling until an unrelated event wakes the
      // worker: the ogcode app may have just been started.
      scheduleHubRetry();
      return;
    }
    const url = buildHubUrl(hub);
    if (!url) {
      setStatus("error", "invalid hub origin: " + hub.origin);
      return;
    }
    hubConfig = hub;
    setStatus("connecting", hubLabel(hub));
    let opened = false;
    let sock;
    // The hub key travels as a WebSocket subprotocol (ogcode-key-<key>), not
    // the URL query: URLs land in logs and history, subprotocols do not.
    try { sock = new WebSocket(url, ["ogcode-key-" + hub.key]); } catch (e) {
      scheduleReconnect("hub socket open failed: " + asMsg(e));
      return;
    }
    ws = sock;

    sock.onopen = () => {
      if (ws !== sock || !wantConnected) {
        // A Re-pair replaced this socket while the open was in flight: never
        // mark connected over it.
        if (ws === sock) ws = null;
        try { sock.close(); } catch (closeErr) { /* already going */ }
        syncConnectAlarm();
        return;
      }
      backoffMs = BACKOFF_MIN_MS;
      opened = true;
      connectFailures = 0;
      greeted.clear();
      helloPending.clear();
      startHeartbeat();
      setStatus("connected", hubLabel(hub));
      syncConnectAlarm(); // stays armed: Firefox suspends the page even with the socket open
      // The hub answers with hub_state; the per-server hellos follow from it.
    };
    sock.onmessage = (ev) => onWsMessage(ev);
    sock.onerror = () => { /* onclose follows */ };
    sock.onclose = async () => {
      const current = ws === sock;
      if (current) ws = null;
      greeted.clear();
      helloPending.clear();
      stopHeartbeat();
      if (current) {
        servers.clear(); // cards come from the hub: a dead socket holds no state
        broadcastServers();
      }
      if (current && !opened) {
        // The handshake never completed: the hub is down, on another port, or
        // the key rotated. Count it and let the recovery path ask the host.
        connectFailures++;
        if (await refreshHubAfterFailures()) return; // it stored a new config and dialled
      }
      if (wantConnected) scheduleReconnect("hub unreachable");
      else setStatus("disconnected", "");
    };
  } finally {
    connecting = false;
  }
}

function scheduleReconnect(reason) {
  if (!wantConnected) return;
  if (reconnectTimer) return;
  const delay = computeBackoff(backoffMs);
  backoffMs = Math.min(backoffMs * 2, BACKOFF_MAX_MS);
  setStatus("reconnecting", reason + " — retrying in " + Math.round(delay / 1000) + "s");
  reconnectTimer = setTimeout(() => { reconnectTimer = null; void openSocket(); }, delay);
  syncConnectAlarm(); // no open socket keeps this worker alive: the alarm takes over
}

// A silent retry for the no-hub-config path: same backoff + alarm as a dropped
// socket, but the status line keeps saying WHY there is no hub.
function scheduleHubRetry() {
  if (!wantConnected || reconnectTimer) return;
  const delay = computeBackoff(backoffMs);
  backoffMs = Math.min(backoffMs * 2, BACKOFF_MAX_MS);
  reconnectTimer = setTimeout(() => { reconnectTimer = null; void openSocket(); }, delay);
  syncConnectAlarm();
}

// A hub that keeps refusing the handshake is down, moved, or holding a rotated
// key. After a few failures (throttled) ask the host again — it ensures the hub
// is up and hands out the current port + key — and dial the fresh config.
async function refreshHubAfterFailures() {
  if (!wantConnected) return false;
  if (connectFailures < CONNECT_FAILURES_BEFORE_REPAIR) return false;
  if (Date.now() - lastRepairAt < REPAIR_THROTTLE_MS) return false;
  lastRepairAt = Date.now();
  connectFailures = 0;
  nativeHubPromise = null; // a memoised failure must not block the refresh
  nativeHubRetryAt = 0;
  const epoch = connectEpoch; // a Re-pair after this point wins every later step
  const reply = await requestHubFromNativeHost();
  if (!wantConnected || connectEpoch !== epoch) return false;
  if (!reply.ok) return false; // keep the stored hub; the backoff loop continues
  console.warn("[ogcode] asking the ogcode app for the hub port + key again");
  hubConfig = reply.hub;
  try {
    chrome.storage.local.set({ [K_HUB]: reply.hub }, () => { void chrome.runtime.lastError; });
  } catch (e) { /* the in-memory config is enough */ }
  connect();
  return true;
}

function sleep(ms) {
  return new Promise((resolve) => setTimeout(resolve, ms));
}

// Exponential backoff capped at 30s with ±20% jitter.
function computeBackoff(base) {
  const j = base * (0.8 + Math.random() * 0.4);
  return Math.min(Math.max(Math.round(j), 250), BACKOFF_MAX_MS);
}

// ---------------------------------------------------------------------------
// chrome.alarms fallback for the suspended service worker
// ---------------------------------------------------------------------------
// During backoff there is no open socket to keep the worker alive, and the
// escalated backoff (30s cap + jitter -> up to ~36s quiet) meets the ~30s idle
// window Chrome uses to suspend the worker: the pending reconnect timer dies
// with it and reconnect silently stops until an unrelated event wakes the
// worker. A repeating alarm bridges exactly that gap while a socket is missing
// under wantConnected; its handler re-enters the same openSocket() path the
// backoff timer uses. The listener is registered TOP-LEVEL: MV3 delivers
// events into a freshly evaluated worker after each suspend. One stable name —
// re-creating replaces, never stacks.
function syncConnectAlarm() {
  // Armed for the whole life of the connection intent, socket or not. Chrome's
  // SW survives on its open socket + hub pings, but Firefox terminates the MV3
  // event page ~30s after last activity even with the socket open (torn down
  // silently, no onclose) — with the alarm dropped on open, nothing would ever
  // resurrect the page. The handler no-ops while a socket is up, so in Chrome
  // this costs one harmless wake per minute.
  const pending = wantConnected;
  try {
    if (pending) {
      chrome.alarms.create(ALARM_RECONNECT,
        { delayInMinutes: ALARM_RECONNECT_MINUTES, periodInMinutes: ALARM_RECONNECT_MINUTES },
        () => { void chrome.runtime.lastError; });
    } else {
      chrome.alarms.clear(ALARM_RECONNECT, () => { void chrome.runtime.lastError; });
    }
  } catch (e) { /* no alarms API: the reconnect timers alone still drive the loop */ }
}

chrome.alarms.onAlarm.addListener((alarm) => {
  if (!alarm || alarm.name !== ALARM_RECONNECT) return;
  try {
    if (ws && (ws.readyState === 0 || ws.readyState === 1)) return; // a socket is already up or coming up
    // A suspended worker that just woke starts with fresh module state
    // (wantConnected false): selfHealConnect re-reads the persisted intent
    // and funnels into the same openSocket() the backoff timer uses.
    void selfHealConnect();
  } catch (e) {
    console.warn("[ogcode] reconnect alarm handling error:", asMsg(e));
  }
});

function startHeartbeat() {
  stopHeartbeat();
  lastPongAt = Date.now();
  pingTimer = setInterval(tickHeartbeat, HEARTBEAT_MS);
}

// Ping, but first check the previous one was answered. A socket whose peer is
// gone (laptop sleep, dead Wi-Fi, a wedged server) stays "open" forever, and
// onclose never fires on its own — the pong deadline is what notices. Closing
// it hands control to the normal onclose -> backoff -> reconnect path.
function tickHeartbeat() {
  const sock = ws;
  if (!sock || sock.readyState !== 1) return;
  if (Date.now() - lastPongAt >= HEARTBEAT_DEADLINE_MS) {
    console.warn("[ogcode] bridge stopped answering pings; dropping the socket");
    try { sock.close(); } catch (e) { /* already closing */ }
    return;
  }
  sendJson({ type: "ping" });
}

function stopHeartbeat() {
  if (pingTimer) { clearInterval(pingTimer); pingTimer = null; }
}

function sendJson(obj) {
  const sock = ws;
  if (!sock || sock.readyState !== 1) return false;
  try {
    sock.send(JSON.stringify(obj));
    return true;
  } catch (e) {
    try { sock.close(); } catch (e2) { /* already closing */ }
    return false;
  }
}

// ---------------------------------------------------------------------------
// Hub messages
// ---------------------------------------------------------------------------
function onWsMessage(ev) {
  if (typeof ev.data !== "string") return; // binary frames are ignored
  let msg;
  try { msg = JSON.parse(ev.data); } catch (e) {
    console.warn("[ogcode] hub sent a non-JSON frame; ignored:", safeSnippet(ev.data));
    return;
  }
  try {
    if (!msg || typeof msg !== "object") return;
    if (msg.type === "pong") { lastPongAt = Date.now(); return; } // heartbeat ack
    if (msg.type === "ping") { sendJson({ type: "pong" }); return; } // the hub's heartbeat
    if (msg.type === "hub_state") { applyHubState(msg); return; }
    if (msg.type === "hello" || msg.type === "result") {
      console.warn("[ogcode] the hub sent a project-leg frame; ignored:", msg.type);
      return;
    }
    if (typeof msg.id === "string" && typeof msg.op === "string") {
      void runOp(msg);
      return;
    }
    console.warn("[ogcode] unrecognized hub frame; ignored:", safeSnippet(ev.data));
  } catch (e) {
    console.warn("[ogcode] message handling error:", asMsg(e));
  }
}

// The hub owns the project links; hub_state is the whole server list, sent on
// connect and on every change. Replacing the map keeps a stopped project's
// card (and its grants) while dropping the ones the hub no longer knows, and
// greets every connected server we have not greeted yet on this socket.
function applyHubState(msg) {
  // Protocol gate: a hub_state naming a protocol this extension does not
  // speak is refused whole — servers cleared, no greetings. Enforced only
  // when present AND numeric (an older hub that omits it still works).
  const rawProto = msg.protocol;
  const protoNum = typeof rawProto === "number" ? rawProto
    : (typeof rawProto === "string" && rawProto.trim() !== "" ? Number(rawProto) : NaN);
  if (Number.isFinite(protoNum) && protoNum !== HUB_PROTOCOL_VERSION) {
    servers = new Map();
    greeted.clear();
    setStatus("error", "hub protocol " + protoNum + " is not supported by this extension (protocol " + HUB_PROTOCOL_VERSION + ")");
    broadcastServers();
    return;
  }
  const list = Array.isArray(msg.servers) ? msg.servers : [];
  const next = new Map();
  for (const raw of list) {
    if (!raw || typeof raw !== "object") continue;
    const id = typeof raw.server === "string" ? raw.server : "";
    if (!id) continue;
    next.set(id, {
      server: id,
      project: typeof raw.project === "string" ? raw.project : "",
      dir: typeof raw.dir === "string" ? raw.dir : "",
      port: Number(raw.port) || 0,
      status: raw.status === "connected" ? "connected" : "stopped",
      version: typeof raw.version === "string" ? raw.version : "",
      tabs: Array.isArray(raw.tabs) ? raw.tabs : [],
    });
  }
  servers = next;
  if (typeof msg.version === "string" && msg.version) hubVersion = msg.version;
  const port = Number(msg.port);
  if (Number.isInteger(port) && port > 0) hubPort = port;
  for (const id of [...greeted]) {
    const info = servers.get(id);
    if (!info || info.status !== "connected") greeted.delete(id);
  }
  broadcastServers();
  for (const [id, info] of servers) {
    if (info.status === "connected" && !greeted.has(id)) void sendHelloFor(id);
  }
}

async function runOp(op) {
  const id = op.id;
  const server = typeof op.server === "string" ? op.server : "";
  try {
    const data = await executeOp(op);
    sendResult(server, id, true, data);
  } catch (e) {
    sendResult(server, id, false, undefined, asMsg(e));
  }
}

// Results carry the server tag the hub put on the op; the hub verifies it and
// restores the original project op id. The received id is opaque: echo it.
function sendResult(server, id, ok, data, error) {
  const msg = { type: "result", server: server, id: id, ok: ok === true };
  if (ok) { if (data !== undefined) msg.data = data; }
  else msg.error = error || "unknown error";
  if (!sendJson(msg)) {
    console.warn("[ogcode] could not deliver result for", id, "— hub socket not open");
  }
}

// ---------------------------------------------------------------------------
// Op gate + dispatch. executeOp is the only entry: validate -> dispatch a
// tab-creating open -> grant check -> tab-exists check -> serialise per tab
// -> run. A navigate with newTab creates its own tab, so it needs no granted
// tab up front — the extension grants the tab it creates (grantTab).
// ---------------------------------------------------------------------------
function noteActiveTab(tabId) {
  if (!(typeof tabId === "number" && tabId > 0)) return;
  activeTabId = tabId;
  if (activeClearTimer) { clearTimeout(activeClearTimer); activeClearTimer = null; }
  broadcast({ type: "active", tabId: tabId });
}

function scheduleActiveClear() {
  if (activeClearTimer) clearTimeout(activeClearTimer);
  activeClearTimer = setTimeout(() => {
    activeClearTimer = null;
    if (!activeTabId) return;
    activeTabId = 0;
    broadcast({ type: "active", tabId: 0 });
  }, ACTIVE_CLEAR_MS);
}

async function hydrateRecentOps() {
  let saved = null;
  try { saved = await sessionGet(SESSION_OP_LOG); } catch (e) { saved = null; }
  recentOps = Array.isArray(saved) ? saved.slice(-OP_LOG_MAX) : [];
}

// One settled op -> one memory entry, the session copy, and a panel broadcast.
// The entry names the hub server and its project, so the panel's log can show
// which project asked even after that project stopped.
function recordOp(server, opName, tabId, ok, ms, error) {
  const entry = {
    at: Date.now(),
    op: opName || "?",
    tabId: typeof tabId === "number" ? tabId : 0,
    ok: ok === true,
    ms: Math.max(0, Math.round(Number(ms) || 0)),
  };
  if (server) entry.server = String(server);
  const info = server ? servers.get(String(server)) : null;
  if (info && info.project) entry.project = info.project;
  if (error) entry.error = String(error);
  recentOps.push(entry);
  while (recentOps.length > OP_LOG_MAX) recentOps.shift();
  sessionSet(SESSION_OP_LOG, recentOps.slice());
  broadcast({ type: "oplog", entry: entry });
}

async function executeOp(op) {
  const server = op && typeof op === "object" && typeof op.server === "string" ? op.server : "";
  const opName = op && typeof op === "object" && typeof op.op === "string" ? op.op : "";
  const tabId = op && typeof op === "object" && typeof op.tab === "number" ? op.tab : 0;
  const started = Date.now();
  try {
    const data = await executeOpInner(op);
    recordOp(server, opName, tabId, true, Date.now() - started);
    return data;
  } catch (e) {
    recordOp(server, opName, tabId, false, Date.now() - started, asMsg(e));
    throw e;
  } finally {
    scheduleActiveClear();
  }
}

async function executeOpInner(op) {
  if (!op || typeof op !== "object") throw new Error("malformed op frame");
  // The hub tags every op with the server that sent it; the grant gate below
  // checks ONLY that server's set, so project A's tick can never drive a tab
  // on project B's behalf.
  const server = typeof op.server === "string" ? op.server : "";
  if (!server) throw new Error("op is missing a hub server tag");
  const args = op.args && typeof op.args === "object" ? op.args : {};
  const run = OP_HANDLERS[op.op];
  if (!run) throw new Error("unknown op: " + JSON.stringify(op.op));
  const tab = op.tab;
  if (op.op === "navigate" && args.newTab === true && typeof tab !== "number") {
    return run(0, args, null, server); // acts on no existing tab
  }
  if (typeof tab !== "number" || !Number.isInteger(tab) || tab <= 0) {
    throw new Error("op is missing a numeric tab id");
  }
  // The one ungranted exception: a driven click may close the orphan tab it
  // opened — the same server's click, not another project's. No other action
  // runs on an ungranted tab, and no debugger watch is armed for one.
  const orphan = orphanTabs.get(tab);
  const orphanClose = op.op === "tab" && args.action === "close" && !!orphan && orphan.server === server;
  const granted = hasGrant(server, tab);
  if (!granted && !orphanClose) {
    throw new Error("tab " + tab + " " + NOT_GRANTED_MSG);
  }
  noteActiveTab(tab); // the panel marks this tab in use while the op runs
  const tabInfo = await tabsGet(tab); // re-verify the tab still exists
  if (granted) await ensureWatch(tab); // passive capture: arm the watch on a granted tab's first op
  // A page dialog blocks every interaction; only the dialog op may proceed.
  if (op.op !== "dialog") {
    const open = dialogTabs.get(tab);
    if (open) {
      throw new Error("page dialog open (" + (open.type || "dialog") + "): " + (open.message || "") +
        " — call the dialog op to accept or dismiss it");
    }
  }
  // The dialog op must NOT queue behind the tab lock: the click (or key) that
  // opened the dialog is itself still awaiting its input dispatch and holds
  // the lock until the dialog is answered — this op is the only one that can
  // answer it, so queueing it behind that lock deadlocks the tab.
  // Re-check the grant when the op RUNS, not only when it queued: a revoke
  // that lands while this op waits behind the tab lock (or in the awaits
  // above) must cancel it. orphanClose keeps the one ungranted exception.
  const assertGrantedNow = () => {
    if (!orphanClose && !hasGrant(server, tab)) {
      throw new Error("tab " + tab + " " + NOT_GRANTED_MSG);
    }
  };
  if (op.op === "dialog") { assertGrantedNow(); return run(tab, args, tabInfo, server); }
  return withTabLock(tab, () => { assertGrantedNow(); return run(tab, args, tabInfo, server); });
}

function withTabLock(tabId, fn) {
  const tail = tabLocks.get(tabId) || Promise.resolve();
  const next = tail.then(fn, fn); // run even if the previous op rejected
  tabLocks.set(tabId, next.catch(() => {}));
  return next;
}

// ---------------------------------------------------------------------------
// chrome.debugger helpers
// ---------------------------------------------------------------------------
function dbgTarget(tabId) { return { tabId: tabId }; }

function dbgErrText(tabId, raw) {
  const msg = String(raw || "unknown debugger error");
  if (/another debugger is already attached/i.test(msg)) {
    return "cannot attach debugger to tab " + tabId + ": another debugger is already attached " +
      "(close DevTools on that tab or detach the other debugger, then retry)";
  }
  if (/not attached|detach/i.test(msg)) {
    return "debugger detached from tab " + tabId + " (the debugging banner was dismissed) — retry the op";
  }
  return "debugger error on tab " + tabId + ": " + msg;
}

function dbgAttach(tabId) {
  return new Promise((resolve, reject) => {
    chrome.debugger.attach(dbgTarget(tabId), "1.3", () => {
      const err = chrome.runtime.lastError;
      if (err) reject(new Error(dbgErrText(tabId, err.message)));
      else resolve();
    });
  });
}

function dbgDetach(tabId) {
  return new Promise((resolve) => {
    chrome.debugger.detach(dbgTarget(tabId), () => {
      void chrome.runtime.lastError; // best effort
      resolve();
    });
  });
}

function dbgSend(tabId, method, params) {
  return new Promise((resolve, reject) => {
    chrome.debugger.sendCommand(dbgTarget(tabId), method, params || {}, (res) => {
      const err = chrome.runtime.lastError;
      if (err) reject(new Error(dbgErrText(tabId, err.message)));
      else resolve(res);
    });
  });
}

async function withDebugger(tabId, fn) {
  if (watchedTabs.has(tabId)) return await fn(); // reuse the persistent capture session
  await dbgAttach(tabId);
  try {
    // Page.enable is always armed: it is what carries the javascriptDialog
    // events the dialog gate relies on, even with passive capture off. A tab
    // that refuses it still runs the op (the gate just cannot see dialogs).
    try { await dbgSend(tabId, "Page.enable", {}); } catch (e) { /* best effort */ }
    return await fn();
  } finally {
    await dbgDetach(tabId);
  }
}

// ---------------------------------------------------------------------------
// Passive capture. The first op on a granted tab arms one debugger session
// that STAYS attached (Network.enable + Runtime.enable + Log.enable) and its
// traffic collects into per-tab rings the `network` and `console` ops read
// back. Only granted tabs collect; an ungrant, a closed tab, or a dismissed
// debug banner drops the session, and a later op re-arms it via ensureWatch.
// ---------------------------------------------------------------------------
async function ensureWatch(tabId) {
  if (watchedTabs.has(tabId)) return;
  const settings = await getCaptureSettings();
  // Capture off (or both streams off): no persistent debugger, no banner
  // between ops. The op itself still runs through withDebugger.
  if (!settings.enabled || (!settings.network && !settings.console)) return;
  let attached = false;
  const attemptsOf = () => attachAttempts.get(tabId) || 0;
  attachAttempts.set(tabId, attemptsOf() + 1); // marker: this attach attempt is ours
  try {
    await dbgAttach(tabId);
    attached = true;
    await dbgSend(tabId, "Page.enable", {}); // dialog tracking is always on
    if (settings.network) await dbgSend(tabId, "Network.enable", {});
    if (settings.console) {
      await dbgSend(tabId, "Runtime.enable", {});
      await dbgSend(tabId, "Log.enable", {});
    }
    watchedTabs.add(tabId);
  } catch (e) {
    // "already attached" is ambiguous — an open DevTools errors the same way.
    // Take the "leftover from us" branch only while ANOTHER attach attempt of
    // ours is in flight (racing ensureWatch calls: the winner owns the
    // session) — then it is genuinely ours and good enough to collect.
    if (/already attached/i.test(asMsg(e)) && attemptsOf() > 1) {
      watchedTabs.add(tabId);
      return;
    }
    // Any other "already attached" is a foreign client (DevTools): we must not
    // track the tab — the op's next real command fails on it and surfaces the
    // dbgErrText remedy (close DevTools / detach the other debugger).
    if (attached) void dbgDetach(tabId); // half-armed session is worse than none
    // capture could not start: leave unwatched — the driving op carries on
  } finally {
    // the marker lives for this attach attempt only: clear it as it settles
    const left = attemptsOf() - 1;
    if (left > 0) attachAttempts.set(tabId, left);
    else attachAttempts.delete(tabId);
  }
}

// Detach the persistent session but keep the rings (a settings change stops
// collection without discarding what was already captured).
function stopWatch(tabId) {
  watchedTabs.delete(tabId);
  attachAttempts.delete(tabId); // attempts cannot outlive a watch they belong to
  void dbgDetach(tabId);
}

// Drop a tab's capture state, its rings and its persisted session copy, then
// detach the persistent session (best effort).
function dropWatch(tabId) {
  stopWatch(tabId);
  netRings.delete(tabId);
  consoleRings.delete(tabId);
  deleteCaptureRing(tabId);
}

// Release every watch whose tab left every server's granted set (a side-panel
// tick or a Revoke). Re-granting re-arms naturally via ensureWatch; a tab still
// held by another project keeps its capture session.
function pruneWatches() {
  for (const tabId of [...watchedTabs]) {
    if (!anyGrant(tabId)) dropWatch(tabId);
  }
}

// Runtime and Log event timestamps are milliseconds since the epoch
// (Network's timestamp is monotonic seconds; that path stamps entries with
// new Date() instead). Multiplying by 1000 here dated every console entry to
// the year 58890.
function cdpIso(ts) {
  const n = typeof ts === "number" && isFinite(ts) ? Math.round(ts) : Date.now();
  return new Date(n).toISOString();
}

// RemoteObject -> text for the console ring. Primitives stringify; objects
// prefer their description, then the preview properties. Never throws.
function dbgValueText(v) {
  try {
    if (v === null || v === undefined) return String(v);
    const t = typeof v;
    if (t === "string" || t === "number" || t === "boolean") return String(v);
    // RemoteObjects wrap primitives: console.log("hi") arrives as {type:"string",value:"hi"}
    if (typeof v.value === "string" || typeof v.value === "number" || typeof v.value === "boolean") return String(v.value);
    if (typeof v.description === "string" && v.description) return v.description;
    if (v.preview && Array.isArray(v.preview.objectProperties)) {
      return v.preview.objectProperties.map((p) => {
        try {
          const name = p && p.name !== undefined ? String(p.name) : "?";
          const value = p && p.value !== undefined ? String(p.value) : "";
          return name + ": " + value;
        } catch (e2) { return "?"; }
      }).join(", ");
    }
    return String(v);
  } catch (e) { return "?"; }
}

function dbgArgsText(args) {
  try {
    const list = Array.isArray(args) ? args : [];
    return list.map(dbgValueText).join(" ");
  } catch (e) { return "?"; }
}

function netRingFor(tabId) {
  let ring = netRings.get(tabId);
  if (!ring) { ring = []; netRings.set(tabId, ring); }
  return ring;
}

function netEntryById(tabId, requestId) {
  const ring = netRings.get(tabId);
  if (!ring) return null;
  for (let i = ring.length - 1; i >= 0; i--) {
    if (ring[i].id === requestId) return ring[i];
  }
  return null;
}

function pushConsoleEntry(tabId, entry) {
  let ring = consoleRings.get(tabId);
  if (!ring) { ring = []; consoleRings.set(tabId, ring); }
  ring.push(entry);
  while (ring.length > captureMax()) ring.shift();
  scheduleCaptureRingSave(tabId);
}

// One CDP event -> one ring update. Reachable only for watched, granted tabs.
function captureEvent(tabId, method, params) {
  if (method === "Network.requestWillBeSent") {
    const ring = netRingFor(tabId);
    let entry = netEntryById(tabId, params.requestId);
    if (!entry) {
      entry = { id: params.requestId };
      ring.push(entry);
      while (ring.length > captureMax()) ring.shift();
    }
    if (params.redirectResponse && entry) {
      // the same requestId rides each redirect hop
      const rr = params.redirectResponse;
      if (rr.status !== undefined) entry.status = rr.status;
      if (rr.statusText !== undefined) entry.statusText = rr.statusText;
      if (rr.mimeType !== undefined) entry.mimeType = rr.mimeType;
    }
    // The URL rides on params.request.url; the event has no top-level url, so
    // reading it there left every captured entry with an empty url (and the
    // `url` filter matching nothing).
    entry.url = String((params.request && params.request.url) || params.url || "").slice(0, NET_URL_CAP);
    entry.method = params.request && params.request.method;
    entry.type = params.type;
    entry.startedAt = new Date().toISOString();
    entry._t0 = params.timestamp;
    scheduleCaptureRingSave(tabId);
    return;
  }
  if (method === "Network.responseReceived" || method === "Network.loadingFinished" ||
      method === "Network.loadingFailed") {
    const entry = netEntryById(tabId, params.requestId);
    if (!entry) return;
    if (method === "Network.responseReceived") {
      const r = params.response || {};
      if (r.status !== undefined) entry.status = r.status;
      if (r.statusText !== undefined) entry.statusText = r.statusText;
      if (r.mimeType !== undefined) entry.mimeType = r.mimeType;
      if (r.resourceSize !== undefined) entry.resourceSize = r.resourceSize;
      if (r.fromDiskCache !== undefined) entry.fromCache = r.fromDiskCache;
      scheduleCaptureRingSave(tabId);
      return;
    }
    if (typeof entry._t0 === "number") {
      entry.durationMs = Math.max(0, Math.round((params.timestamp - entry._t0) * 1000));
    }
    if (method === "Network.loadingFinished") {
      if (params.encodedDataLength !== undefined) entry.encodedSize = params.encodedDataLength;
      scheduleCaptureRingSave(tabId);
      return;
    }
    entry.failed = String(params.errorText || "") + (params.canceled ? " (canceled)" : "");
    scheduleCaptureRingSave(tabId);
    return;
  }
  if (method === "Runtime.consoleAPICalled") {
    const cf = params.stackTrace && params.stackTrace.callFrames && params.stackTrace.callFrames[0];
    pushConsoleEntry(tabId, {
      at: cdpIso(params.timestamp),
      level: params.type,
      source: "console",
      text: dbgArgsText(params.args).slice(0, CONSOLE_TEXT_CAP),
      url: cf && cf.url,
      line: cf && cf.lineNumber,
    });
    return;
  }
  if (method === "Runtime.exceptionThrown") {
    const d = params.exceptionDetails || {};
    const ex = d.exception;
    const top = d.stackTrace && d.stackTrace.callFrames && d.stackTrace.callFrames[0];
    pushConsoleEntry(tabId, {
      at: cdpIso(params.timestamp),
      level: "error",
      source: "exception",
      text: String((ex && ex.description) || d.text || "").slice(0, CONSOLE_TEXT_CAP),
      url: d.url !== undefined ? d.url : top && top.url,
      line: d.lineNumber !== undefined ? d.lineNumber : top && top.lineNumber,
    });
    return;
  }
  if (method === "Log.entryAdded") {
    const le = params.entry || {};
    pushConsoleEntry(tabId, {
      at: new Date().toISOString(),
      level: le.level,
      source: "browser-log",
      text: String((le.source || "") + ": " + (le.text || "")).slice(0, CONSOLE_TEXT_CAP),
      url: le.url,
      line: le.lineNumber,
    });
    return;
  }
}

// Event collector: capture errors never throw. Guarded so the script also
// loads where chrome.debugger is absent (the Firefox build).
if (chrome.debugger && chrome.debugger.onEvent) chrome.debugger.onEvent.addListener((source, method, params) => {
  try {
    if (!source || typeof source.tabId !== "number") return;
    const tabId = source.tabId;
    const name = String(method || "");
    // Dialogs are tracked on EVERY granted tab, watched or per-op attached:
    // the gate in executeOp must see one opened by a session that has ended.
    if (name === "Page.javascriptDialogOpening") {
      if (!anyGrant(tabId)) return;
      const p = params || {};
      dialogTabs.set(tabId, {
        type: String(p.type || "dialog"),
        message: String(p.message || ""),
        defaultPrompt: String(p.defaultPrompt || ""),
        url: String(p.url || ""),
      });
      return;
    }
    if (name === "Page.javascriptDialogClosed") {
      dialogTabs.delete(tabId);
      return;
    }
    if (!watchedTabs.has(tabId) || !anyGrant(tabId)) return;
    captureEvent(tabId, name, params || {});
  } catch (e) { /* capture errors never throw */ }
});

// The debug banner was dismissed (or the session died another way): the watch
// is gone — stop using it so the next op re-attaches fresh. The rings survive
// (and their storage.session copy stays) so a transient detach does not erase
// what was captured.
if (chrome.debugger && chrome.debugger.onDetach) chrome.debugger.onDetach.addListener((source) => {
  try {
    if (!source || typeof source.tabId !== "number") return;
    if (watchedTabs.has(source.tabId)) stopWatch(source.tabId);
  } catch (e) { /* capture errors never throw */ }
});

async function evalIn(tabId, expression) {
  const res = await dbgSend(tabId, "Runtime.evaluate", {
    expression: expression,
    returnByValue: true,
    awaitPromise: true,
    // No userGesture: a page can read navigator.userActivation, and an
    // evaluation that silently claims a gesture is a detectable oddity.
    userGesture: false,
  });
  if (res && res.exceptionDetails) {
    const d = res.exceptionDetails;
    const where = d.exception && (d.exception.description || d.exception.value);
    throw new Error("page evaluation failed: " + String(where || d.text || "exception"));
  }
  const v = res && res.result && res.result.value;
  return v === undefined ? null : v;
}

// CDP modifier bits: Alt 1, Ctrl 2, Meta 4, Shift 8. Pointer button bits:
// left 1, right 2, middle 4 (0 on release).
const MOD_BITS = { alt: 1, ctrl: 2, meta: 4, shift: 8 };
const BUTTON_BITS = { left: 1, right: 2, middle: 4 };

function modifierName(raw) {
  const v = String(raw === undefined || raw === null ? "" : raw).trim().toLowerCase();
  if (v === "alt" || v === "option") return "alt";
  if (v === "ctrl" || v === "control") return "ctrl";
  if (v === "meta" || v === "cmd" || v === "command" || v === "win") return "meta";
  if (v === "shift") return "shift";
  return null;
}

// args.modifiers -> {list, mask}; unknown names are refused with the names the
// caller may use.
function parseModifiers(raw) {
  const list = [];
  let mask = 0;
  const items = Array.isArray(raw) ? raw : [];
  for (const item of items) {
    const name = modifierName(item);
    if (!name) throw new Error("unsupported modifier: " + String(item) + " (Alt, Ctrl, Meta, Shift)");
    if (list.indexOf(name) !== -1) continue;
    list.push(name);
    mask |= MOD_BITS[name];
  }
  return { list: list, mask: mask };
}

// ---------------------------------------------------------------------------
// Human-shaped input
//
// Every event here is scripted, and raw CDP input is perfectly synthetic: the
// pointer teleports to an element centre with no approach path, the button is
// pressed and released in the same tick, and a whole string lands in the field
// in one Input.insertText call. That pattern — not the transport — is what
// behavioural bot scoring looks for, so each interaction is given the shape a
// hand and a keyboard leave behind: an approach path from the pointer's last
// position, a dwell before the press, a held button, per-character key events
// at an uneven cadence with pauses between words, and wheel scrolling in
// several ticks.
//
// HUMAN_SCALE is for the vm harnesses: they set globalThis.__ogwebHuman =
// {scale: 0} to keep the event SEQUENCE without the waits.
// ---------------------------------------------------------------------------
const HUMAN = {
  pathMinSteps: 3,
  pathMaxSteps: 9,
  stepMinMs: 4,
  stepMaxMs: 16,
  dwellMinMs: 40,
  dwellMaxMs: 130,
  holdMinMs: 40,
  holdMaxMs: 110,
  clickJitterPx: 2,
  keyMinMs: 35,
  keyMaxMs: 140,
  wordMinMs: 120,
  wordMaxMs: 320,
  hesitationChance: 0.05,
  hesitationMinMs: 150,
  hesitationMaxMs: 400,
  preOpMinMs: 30,
  preOpMaxMs: 110,
};

const HUMAN_OVERRIDE = typeof globalThis !== "undefined" ? globalThis.__ogwebHuman : null;
const HUMAN_SCALE = HUMAN_OVERRIDE && typeof HUMAN_OVERRIDE.scale === "number" && HUMAN_OVERRIDE.scale >= 0
  ? HUMAN_OVERRIDE.scale
  : 1;

function humanRange(min, max) {
  return min + Math.random() * (max - min);
}

// Scaled wait: zero under the test override, randomized in real use.
function humanMs(min, max) {
  const ms = Math.round(humanRange(min, max) * HUMAN_SCALE);
  return ms > 0 ? sleep(ms) : Promise.resolve();
}

// The pointer's last known position per tab, so an approach starts where the
// cursor actually is instead of materializing on the target.
const pointerAt = new Map();

function humanStart(tabId, to) {
  const last = pointerAt.get(tabId);
  if (last) return last;
  const dx = to.x >= 260 ? -humanRange(120, 320) : humanRange(120, 320);
  return {
    x: Math.max(1, Math.round(to.x + dx)),
    y: Math.max(1, Math.round(to.y + humanRange(-180, 180))),
  };
}

// Move the cursor along a lightly curved, jittered path that ends exactly on
// the point aim tested. A straight run of evenly spaced moves is as synthetic
// as a teleport, and a page sees every intermediate point.
async function humanMove(tabId, to) {
  const from = humanStart(tabId, to);
  const dx = to.x - from.x;
  const dy = to.y - from.y;
  const dist = Math.sqrt(dx * dx + dy * dy);
  if (dist < 2) {
    await dbgSend(tabId, "Input.dispatchMouseEvent", {
      type: "mouseMoved", x: to.x, y: to.y, buttons: 0, pointerType: "mouse",
    });
    pointerAt.set(tabId, { x: to.x, y: to.y });
    return;
  }
  const steps = Math.max(HUMAN.pathMinSteps,
    Math.min(HUMAN.pathMaxSteps, Math.round(dist / 90)));
  const bendX = humanRange(-1, 1) * Math.min(90, Math.abs(dx) * 0.3 + 24);
  const bendY = humanRange(-1, 1) * Math.min(90, Math.abs(dy) * 0.3 + 24);
  const cx = from.x + dx / 2 + bendX;
  const cy = from.y + dy / 2 + bendY;
  for (let i = 1; i <= steps; i++) {
    const t = i / steps;
    const mt = 1 - t;
    let x = mt * mt * from.x + 2 * mt * t * cx + t * t * to.x;
    let y = mt * mt * from.y + 2 * mt * t * cy + t * t * to.y;
    if (i < steps) { // the final point stays exact: the press lands where aim hit-tested
      x += humanRange(-1.2, 1.2);
      y += humanRange(-1.2, 1.2);
    }
    await dbgSend(tabId, "Input.dispatchMouseEvent", {
      type: "mouseMoved", x: Math.max(1, Math.round(x)), y: Math.max(1, Math.round(y)),
      buttons: 0, pointerType: "mouse",
    });
    await humanMs(HUMAN.stepMinMs, HUMAN.stepMaxMs);
  }
  pointerAt.set(tabId, { x: to.x, y: to.y });
}

// Inside a measured element a hand lands near, not exactly on, the centre.
function humanClickPoint(x, y, rect) {
  const r = rect && typeof rect === "object" ? rect : null;
  if (!r || !(r.w >= 8) || !(r.h >= 8)) return { x: x, y: y };
  const rx = Math.min(HUMAN.clickJitterPx, Math.max(0, Math.floor((r.w - 4) / 2)));
  const ry = Math.min(HUMAN.clickJitterPx, Math.max(0, Math.floor((r.h - 4) / 2)));
  const px = x + Math.round(humanRange(-rx, rx));
  const py = y + Math.round(humanRange(-ry, ry));
  return {
    x: Math.min(Math.max(px, r.x + 1), r.x + r.w - 1),
    y: Math.min(Math.max(py, r.y + 1), r.y + r.h - 1),
  };
}

async function mouseClick(tabId, x, y, opts) {
  const o = opts || {};
  const button = o.button || "left";
  const clicks = o.clicks === 2 ? 2 : 1;
  const modifiers = typeof o.modifiers === "number" ? o.modifiers : 0;
  const bits = BUTTON_BITS[button] || 1;
  const at = humanClickPoint(x, y, o.rect);
  const press = async (clickCount) => {
    await dbgSend(tabId, "Input.dispatchMouseEvent", {
      type: "mousePressed", x: at.x, y: at.y, button: button, buttons: bits,
      clickCount: clickCount, modifiers: modifiers, pointerType: "mouse",
    });
    await humanMs(HUMAN.holdMinMs, HUMAN.holdMaxMs);
    await dbgSend(tabId, "Input.dispatchMouseEvent", {
      type: "mouseReleased", x: at.x, y: at.y, button: button, buttons: 0,
      clickCount: clickCount, modifiers: modifiers, pointerType: "mouse",
    });
  };
  await humanMs(HUMAN.preOpMinMs, HUMAN.preOpMaxMs);
  await humanMove(tabId, at);
  await humanMs(HUMAN.dwellMinMs, HUMAN.dwellMaxMs);
  // A modified click is a modifier actually held down while the pointer goes
  // down, not a bitmask on an otherwise bare press.
  let held = 0;
  const heldNames = [];
  for (const name of ["alt", "ctrl", "meta", "shift"]) {
    if (!(modifiers & MOD_BITS[name])) continue;
    held |= MOD_BITS[name];
    heldNames.push(name);
    await modifierKeyEvent(tabId, name, "rawKeyDown", held);
    await humanMs(10, 35);
  }
  await press(1);
  if (clicks === 2) {
    await humanMs(60, 120);
    await press(2);
  }
  for (const name of heldNames.slice().reverse()) {
    held &= ~MOD_BITS[name];
    await humanMs(10, 30);
    await modifierKeyEvent(tabId, name, "keyUp", held);
  }
  return at;
}

const KEY_DEFS = {
  "Enter":      { key: "Enter",      code: "Enter",      vk: 13, text: "\r" },
  "Tab":        { key: "Tab",        code: "Tab",        vk: 9 },
  "Escape":     { key: "Escape",     code: "Escape",     vk: 27 },
  "Backspace":  { key: "Backspace",  code: "Backspace",  vk: 8,  text: "\b" },
  "Delete":     { key: "Delete",     code: "Delete",     vk: 46 },
  "Space":      { key: " ",          code: "Space",      vk: 32, text: " " },
  "ArrowUp":    { key: "ArrowUp",    code: "ArrowUp",    vk: 38 },
  "ArrowDown":  { key: "ArrowDown",  code: "ArrowDown",  vk: 40 },
  "ArrowLeft":  { key: "ArrowLeft",  code: "ArrowLeft",  vk: 37 },
  "ArrowRight": { key: "ArrowRight", code: "ArrowRight", vk: 39 },
  "Home":       { key: "Home",       code: "Home",       vk: 36 },
  "End":        { key: "End",        code: "End",        vk: 35 },
  "PageUp":     { key: "PageUp",     code: "PageUp",     vk: 33 },
  "PageDown":   { key: "PageDown",   code: "PageDown",   vk: 34 },
  "Insert":     { key: "Insert",     code: "Insert",     vk: 45 },
  "F1":  { key: "F1",  code: "F1",  vk: 112 }, "F2":  { key: "F2",  code: "F2",  vk: 113 },
  "F3":  { key: "F3",  code: "F3",  vk: 114 }, "F4":  { key: "F4",  code: "F4",  vk: 115 },
  "F5":  { key: "F5",  code: "F5",  vk: 116 }, "F6":  { key: "F6",  code: "F6",  vk: 117 },
  "F7":  { key: "F7",  code: "F7",  vk: 118 }, "F8":  { key: "F8",  code: "F8",  vk: 119 },
  "F9":  { key: "F9",  code: "F9",  vk: 120 }, "F10": { key: "F10", code: "F10", vk: 121 },
  "F11": { key: "F11", code: "F11", vk: 122 }, "F12": { key: "F12", code: "F12", vk: 123 },
};

// A single printable character is a key too: key=char, code Key<U>/Digit<n>
// (empty otherwise), vk = the uppercase char code.
function printableKeyDef(ch) {
  if (typeof ch !== "string" || ch.length !== 1) return null;
  const up = ch.toUpperCase();
  let code = "";
  if (/^[a-z]$/i.test(ch)) code = "Key" + up;
  else if (/^[0-9]$/.test(ch)) code = "Digit" + ch;
  return { key: ch, code: code, vk: up.charCodeAt(0), text: ch };
}

function keyDefFor(name) {
  if (typeof name !== "string" || !name) return null;
  return KEY_DEFS[name] || printableKeyDef(name);
}

// A key argument may be a named key, one character, or an inline combo like
// "Ctrl+Shift+T": every token but the last must be a modifier. Returns the
// resolved definition plus the canonical modifier list and its bitmask.
function parseKeyCombo(input, extraModifiers) {
  const raw = String(input === undefined || input === null ? "" : input);
  const parts = raw.split("+");
  const modList = [];
  let mask = 0;
  const addMod = (name) => {
    if (modList.indexOf(name) !== -1) return;
    modList.push(name);
    mask |= MOD_BITS[name];
  };
  let last = parts.length - 1;
  while (last > 0 && parts[last] === "") last--; // "Ctrl++" -> key is "+"
  for (let i = 0; i < last; i++) {
    const name = modifierName(parts[i]);
    if (!name) throw new Error("unsupported modifier: " + parts[i] + " (Alt, Ctrl, Meta, Shift)");
    addMod(name);
  }
  const extra = parseModifiers(extraModifiers);
  for (const name of extra.list) addMod(name);
  const keyToken = parts.slice(last).join("+");
  const def = keyDefFor(keyToken);
  if (!def) {
    throw new Error("unsupported key: " + raw +
      " (named keys, a single character, or a Ctrl/Cmd/Alt/Shift combo)");
  }
  return { def: def, modifiers: modList, mask: mask };
}

async function pressKey(tabId, named, extraModifiers) {
  const parsed = parseKeyCombo(named, extraModifiers);
  const def = parsed.def;
  const mask = parsed.mask;
  // A shortcut must not insert its letter: text only without Ctrl/Meta.
  const wantsText = def.text !== undefined && !(mask & (MOD_BITS.ctrl | MOD_BITS.meta));
  const down = {
    type: wantsText ? "keyDown" : "rawKeyDown",
    key: def.key,
    code: def.code,
    modifiers: mask,
    windowsVirtualKeyCode: def.vk,
    nativeVirtualKeyCode: def.vk,
  };
  if (wantsText) down.text = def.text;
  await humanMs(HUMAN.preOpMinMs, HUMAN.preOpMaxMs);
  // Chrome emits a keydown for every held modifier before the key and its
  // keyup after, in reverse order; a page that tracks modifier state expects
  // both, and a shortcut that never pressed Ctrl reads as synthetic.
  let held = 0;
  const modsDown = [];
  for (const name of parsed.modifiers) {
    held |= MOD_BITS[name];
    modsDown.push(name);
    await modifierKeyEvent(tabId, name, "rawKeyDown", held);
    await humanMs(8, 30);
  }
  await dbgSend(tabId, "Input.dispatchKeyEvent", down);
  await humanMs(HUMAN.holdMinMs, HUMAN.holdMaxMs);
  await dbgSend(tabId, "Input.dispatchKeyEvent", {
    type: "keyUp",
    key: def.key,
    code: def.code,
    modifiers: mask,
    windowsVirtualKeyCode: def.vk,
    nativeVirtualKeyCode: def.vk,
  });
  for (const name of modsDown.slice().reverse()) {
    held &= ~MOD_BITS[name];
    await humanMs(8, 25);
    await modifierKeyEvent(tabId, name, "keyUp", held);
  }
  return { key: def.key, modifiers: parsed.modifiers };
}

const MODIFIER_KEYS = {
  alt:   { key: "Alt",     code: "AltLeft",     vk: 18 },
  ctrl:  { key: "Control", code: "ControlLeft", vk: 17 },
  meta:  { key: "Meta",    code: "MetaLeft",    vk: 91 },
  shift: { key: "Shift",   code: "ShiftLeft",   vk: 16 },
};

function modifierKeyEvent(tabId, name, type, mask) {
  const m = MODIFIER_KEYS[name];
  return dbgSend(tabId, "Input.dispatchKeyEvent", {
    type: type,
    key: m.key,
    code: m.code,
    modifiers: mask,
    windowsVirtualKeyCode: m.vk,
    nativeVirtualKeyCode: m.vk,
  });
}

// One character -> the key event a keyboard would send for it. null means the
// character has no simple key mapping (non-Latin input), which falls back to
// Input.insertText for that character only.
const CHAR_KEYS = {
  "`": ["Backquote", 192], "~": ["Backquote", 192, true],
  "-": ["Minus", 189], "_": ["Minus", 189, true],
  "=": ["Equal", 187], "+": ["Equal", 187, true],
  "[": ["BracketLeft", 219], "{": ["BracketLeft", 219, true],
  "]": ["BracketRight", 221], "}": ["BracketRight", 221, true],
  "\\": ["Backslash", 220], "|": ["Backslash", 220, true],
  ";": ["Semicolon", 186], ":": ["Semicolon", 186, true],
  "'": ["Quote", 222], "\"": ["Quote", 222, true],
  ",": ["Comma", 188], "<": ["Comma", 188, true],
  ".": ["Period", 190], ">": ["Period", 190, true],
  "/": ["Slash", 191], "?": ["Slash", 191, true],
  " ": ["Space", 32],
  "!": ["Digit1", 49, true], "@": ["Digit2", 50, true], "#": ["Digit3", 51, true],
  "$": ["Digit4", 52, true], "%": ["Digit5", 53, true], "^": ["Digit6", 54, true],
  "&": ["Digit7", 55, true], "*": ["Digit8", 56, true], "(": ["Digit9", 57, true],
  ")": ["Digit0", 48, true],
};

function charKeyFor(ch) {
  if (/^[a-z]$/.test(ch)) {
    return { key: ch, code: "Key" + ch.toUpperCase(), vk: ch.toUpperCase().charCodeAt(0), text: ch, shift: false };
  }
  if (/^[A-Z]$/.test(ch)) {
    return { key: ch, code: "Key" + ch, vk: ch.charCodeAt(0), text: ch, shift: true };
  }
  if (/^[0-9]$/.test(ch)) {
    return { key: ch, code: "Digit" + ch, vk: ch.charCodeAt(0), text: ch, shift: false };
  }
  const m = CHAR_KEYS[ch];
  if (!m) return null;
  return { key: ch, code: m[0], vk: m[1], text: ch, shift: m[2] === true };
}

// Type one character at a time: a whole string inserted in one call fires no
// keydown, and input handlers that track keystrokes see the difference.
async function typeText(tabId, text) {
  if (!text) return;
  const chars = Array.from(text);
  // A long string must not outrun the server's 30s op budget: cadence shrinks
  // as the text grows (a human typing 500 characters would take minutes).
  const perChar = (HUMAN.keyMinMs + HUMAN.keyMaxMs) / 2 + 25;
  const pace = chars.length * perChar > 12000 ? 12000 / (chars.length * perChar) : 1;
  await humanMs(HUMAN.preOpMinMs, HUMAN.preOpMaxMs);
  let shiftHeld = false;
  const setShift = async (want) => {
    if (want === shiftHeld) return;
    shiftHeld = want;
    await modifierKeyEvent(tabId, "shift", want ? "rawKeyDown" : "keyUp", want ? MOD_BITS.shift : 0);
    await humanMs(8, 30);
  };
  const tap = async (key, code, vk, ch) => {
    const mask = shiftHeld ? MOD_BITS.shift : 0;
    const down = {
      type: "keyDown", key: key, code: code, modifiers: mask,
      windowsVirtualKeyCode: vk, nativeVirtualKeyCode: vk,
    };
    if (ch !== undefined) down.text = ch;
    await dbgSend(tabId, "Input.dispatchKeyEvent", down);
    await humanMs(10, 40);
    await dbgSend(tabId, "Input.dispatchKeyEvent", {
      type: "keyUp", key: key, code: code, modifiers: mask,
      windowsVirtualKeyCode: vk, nativeVirtualKeyCode: vk,
    });
  };
  for (const ch of chars) {
    if (ch === "\n" || ch === "\r") {
      await setShift(false);
      await tap("Enter", "Enter", 13, "\r");
    } else if (ch === "\t") {
      await setShift(false);
      await tap("Tab", "Tab", 9, undefined);
    } else {
      const k = charKeyFor(ch);
      if (!k) {
        await setShift(false);
        await dbgSend(tabId, "Input.insertText", { text: ch });
      } else {
        await setShift(k.shift);
        await tap(k.key, k.code, k.vk, k.text);
      }
    }
    await humanMs(HUMAN.keyMinMs * pace, HUMAN.keyMaxMs * pace);
    if (ch === " ") await humanMs(HUMAN.wordMinMs * pace, HUMAN.wordMaxMs * pace);
    else if (pace === 1 && Math.random() < HUMAN.hesitationChance) {
      await humanMs(HUMAN.hesitationMinMs, HUMAN.hesitationMaxMs);
    }
  }
  await setShift(false);
}

// ---------------------------------------------------------------------------
// In-page expressions (run via Runtime.evaluate, returnByValue)
//
// Snapshot returns a JSON STRING so the size cap can be enforced in-page.
// Selectors are embedded via JSON.stringify(sel) — always a valid JS literal.
//
// Q_SOURCE is the shared in-page selector resolver: it supports " >> "
// (space-angle-angle-space) chains that cross open shadow roots — the first
// segment is queried in the document, each later segment inside the previous
// element's shadowRoot; a missing (e.g. closed) shadowRoot means not found.
// ---------------------------------------------------------------------------
const Q_SOURCE =
  // qIn: one document's own shadow-aware chain (' >> ' crosses open roots).
  "function qIn(root, sel) {" +
  "  const segs = String(sel).split(' >> ');" +
  "  let node = null;" +
  "  try { node = root.querySelector(segs[0]); } catch (e) { node = null; }" +
  "  for (let i = 1; node && i < segs.length; i++) {" +
  "    const sr = node.shadowRoot;" +
  "    if (!sr) return null;" +
  "    try { node = sr.querySelector(segs[i]); } catch (e) { node = null; }" +
  "  }" +
  "  return node || null;" +
  "}" +
  // q: ' |> ' crosses a same-origin frame boundary. The first segment resolves
  // in the top document; each later segment descends through the previous
  // element's contentDocument, so nested frames chain further ' |> 's.
  "function q(sel) {" +
  "  const parts = String(sel).split(' |> ');" +
  "  let doc = document, node = null;" +
  "  for (let i = 0; i < parts.length; i++) {" +
  "    if (i > 0) {" +
  "      let cd = null;" +
  "      try { cd = node && node.contentDocument ? node.contentDocument : null; } catch (e) { cd = null; }" +
  "      if (!cd) return null;" +
  "      doc = cd;" +
  "    }" +
  "    node = qIn(doc, parts[i]);" +
  "    if (!node) return null;" +
  "  }" +
  "  return node || null;" +
  "}";

// Shared label derivation for buildItem (snapshot) and aimExpression's drift
// gate: they must agree or every input ref would look drifted — an <input> has
// no innerText, its label lives in aria-label or its <label>.
const LABEL_SOURCE =
  "function norm(s) { s = s === null || s === undefined ? '' : String(s);" +
  "  return s.trim().replace(/\\s+/g, ' '); }" +
  "function labelOf(el) {" +
  "  const tn = el.tagName.toLowerCase();" +
  "  const aria = (el.getAttribute && el.getAttribute('aria-label')) || '';" +
  "  let text = '';" +
  "  if (tn === 'input') text = aria || ((el.labels && el.labels[0] && el.labels[0].innerText) || '');" +
  "  else text = (el.innerText || aria || '');" +
  "  text = norm(text);" +
  "  if (!text) {" +
  "    const lb = (el.getAttribute && el.getAttribute('aria-labelledby')) || '';" +
  "    if (lb) {" +
  "      let lab = '';" +
  "      for (const idv of lb.split(/\\s+/)) {" +
  "        if (!idv) continue;" +
  "        const lbl = (el.ownerDocument || document).getElementById(idv);" +
  "        if (lbl) lab += (lab ? ' ' : '') + norm(lbl.textContent);" +
  "      }" +
  "      if (lab) text = lab;" +
  "    }" +
  "  }" +
  "  return text;" +
  "}";

// Shared content signature for click's changed flag: visible page text plus
// form state, so an in-place update (expand a row, toggle a checkbox) counts
// as a change even when the URL and title stay put.
const SIG_SOURCE =
  "function sig() {" +
  "  try {" +
  "    const b = document.body ? String(document.body.innerText || '') : '';" +
  "    let h = 0;" +
  "    for (let i = 0; i < b.length; i++) h = (h * 31 + b.charCodeAt(i)) | 0;" +
  "    let n = 0;" +
  "    const f = document.querySelectorAll ? document.querySelectorAll('input,textarea,select,[contenteditable=\"true\"]') : [];" +
  "    for (let i = 0; i < f.length && i < 200; i++) {" +
  "      const el = f[i];" +
  "      const v = String(el.value != null ? el.value : (el.innerText || '')) + (el.checked ? '1' : '0');" +
  "      for (let j = 0; j < v.length; j++) h = (h * 31 + v.charCodeAt(j)) | 0;" +
  "      n++;" +
  "    }" +
  "    return b.length + ':' + h + ':' + n;" +
  "  } catch (e) { return ''; }" +
  "}";

function snapshotExpression(query, limit, rects, viewportOnly, scroll) {
  return "(() => {" +
    "const MAXEL = " + ELEMENT_CAP + ", MAXTEXT = " + ELEMENT_TEXT_CAP + ", SELCAP = " + SELECTOR_CAP + ", JSONCAP = " + SNAPSHOT_JSON_CAP + ";" +
    // WANT_RECT: attach the element's viewport-relative box (rounded CSS px).
    // VONLY: keep only elements whose box intersects the live viewport.
    // refs are still numbered over the unfiltered DOM, so click-by-ref keeps
    // working exactly as before.
    "const WANT_RECT = " + (rects === true) + ", VONLY = " + (viewportOnly === true) + ", MEASURE = " + (rects === true || viewportOnly === true) + ";" +
    // SX/SY: a caller-pinned page offset, applied BEFORE anything is measured
    // so every rect in the reply belongs to that scroll; null = keep live.
    "const SX = " + (scroll && typeof scroll.x === "number" && isFinite(scroll.x) ? Math.round(scroll.x) : "null") + ", SY = " + (scroll && typeof scroll.y === "number" && isFinite(scroll.y) ? Math.round(scroll.y) : "null") + ";" +
    "if ((SX !== null || SY !== null) && typeof window.scrollTo === 'function') {" +
    "  try { window.scrollTo(SX === null ? (window.scrollX || 0) : SX, SY === null ? (window.scrollY || 0) : SY); } catch (e) {}" +
    "}" +
    "function inViewBox(b) { return !!b && b.w > 0 && b.h > 0 && b.x < window.innerWidth && b.y < window.innerHeight && b.x + b.w > 0 && b.y + b.h > 0; }" +
    // QN: lowercase query filter ('' = no filter); LIM: max elements after
    // filtering (0 = no limit) — both applied IN-PAGE so the wire payload is
    // genuinely smaller. refs keep their unfiltered DOM-order numbering.
    "const QN = " + JSON.stringify(typeof query === "string" ? query.toLowerCase() : "") + ";" +
    "const LIM = " + (Number.isInteger(limit) && limit > 0 ? limit : 0) + ";" +
    Q_SOURCE +
    LABEL_SOURCE +
    "const SNAP_Q = 'a[href],button,input,select,textarea,[onclick]," +
      "[tabindex]:not([tabindex=\"-1\"]),[aria-labelledby]," +
      "[role=\"button\"],[role=\"link\"],[role=\"tab\"],[role=\"checkbox\"],[role=\"radio\"],[role=\"switch\"]," +
      "[role=\"menuitem\"],[role=\"menuitemcheckbox\"],[role=\"menuitemradio\"]," +
      "[role=\"option\"],[role=\"combobox\"],[role=\"listbox\"],[role=\"searchbox\"]," +
      "[aria-haspopup],summary," +
      "[contenteditable=\"true\"],[contenteditable=\"\"]';" +
    "const OUT = { url: String(location.href), title: document.title || ''," +
    "  viewport: { w: window.innerWidth, h: window.innerHeight, dpr: window.devicePixelRatio || 1, scrollX: Math.round(window.scrollX || 0), scrollY: Math.round(window.scrollY || 0) }, elements: [], truncated: false };" +
    "if (QN) OUT.totalMatching = 0;" +
    "let refN = 0, matched = 0, droppedByQuery = false, droppedByLimit = false;" +
    "function matchesQuery(item) {" +
    "  const fields = [item.tag, item.text, item.placeholder, item.href, item.value];" +
    "  for (let i = 0; i < fields.length; i++) {" +
    "    const f = fields[i];" +
    "    if (f && String(f).toLowerCase().indexOf(QN) !== -1) return true;" +
    "  }" +
    "  return QN === (item.checked ? 'checked' : 'unchecked');" +
    "}" +
    "function cap(s, n) { if (s === null || s === undefined) return '';" +
    "  s = String(s); return s.length > n ? s.slice(0, n) : s; }" +
    "function chainIn(n) {" +
    "  const segs = [];" +
    "  let cur = n;" +
    "  for (let i = 0; cur && cur.nodeType === 1 && i < 15; i++) {" +
    "    if (cur.id) { try { const s = '#' + CSS.escape(cur.id);" +
    "      if (qIn(cur.ownerDocument || document, s) === cur) { segs.unshift(s); return segs.join(' > '); } } catch (e) {} }" +
    "    let name = cur.tagName.toLowerCase();" +
    "    if (name === 'html' || name === 'body') { segs.unshift(name); return segs.join(' > '); }" +
    "    const p = cur.parentElement;" +
    "    if (p) {" +
    "      let idx = 1, count = 0;" +
    "      for (let j = 0; j < p.children.length; j++) {" +
    "        if (p.children[j].tagName === cur.tagName) { count++; if (p.children[j] === cur) idx = count; }" +
    "      }" +
    "      if (count > 1) name += ':nth-of-type(' + idx + ')';" +
    "    }" +
    "    segs.unshift(name);" +
    "    if (!p) return segs.join(' > ');" +
    "    cur = p;" +
    "  }" +
    "  return segs.join(' > ');" +
    "}" +
    "function selOf(el) {" +
    "  const sdoc = el.ownerDocument || document;" +
    "  if (el.id) { try { const s = '#' + CSS.escape(el.id);" +
    "    if (qIn(sdoc, s) === el) return s.slice(0, SELCAP); } catch (e) {} }" +
    "  const segs = [];" +
    "  let node = el;" +
    "  while (node && node.nodeType === 1) {" +
    "    segs.unshift(chainIn(node));" +
    "    const root = node.getRootNode ? node.getRootNode() : null;" +
    "    const host = root && root.host ? root.host : null;" +
    "    if (!host) break;" +
    "    node = host;" +
    "  }" +
    "  return segs.join(' >> ').slice(0, SELCAP);" +
    "}" +
    "function buildItem(el, prefix, off) {" +
    "  let r = null; try { r = el.getBoundingClientRect(); } catch (e) { return null; }" +
    "  if (!r || (r.width <= 0 && r.height <= 0)) return null;" +
    // Geometry is always TOP-LEVEL viewport space: a frame item adds the
    // accumulated content-box origin of its ancestor frames (off from collect).
    "  const ox = off ? off.x : 0, oy = off ? off.y : 0;" +
    "  const box = { x: Math.round(r.left + ox), y: Math.round(r.top + oy), w: Math.round(r.width), h: Math.round(r.height) };" +
    "  let st = null; try { st = getComputedStyle(el); } catch (e) {}" +
    "  if (st && (st.display === 'none' || st.visibility === 'hidden')) return null;" +
    "  const tagName = el.tagName.toLowerCase();" +
    "  const role = (el.getAttribute && el.getAttribute('role')) || '';" +
    "  const editable = !!el.isContentEditable;" +
    "  const baseTags = ['a', 'button', 'input', 'select', 'textarea'];" +
    "  const tag = baseTags.indexOf(tagName) !== -1 ? tagName : (role || (editable ? 'contenteditable' : tagName));" +
    "  const text = labelOf(el);" +
    "  const item = { ref: 0, tag: tag, tn: tagName, text: cap(text, MAXTEXT), selector: ((prefix ? prefix + ' |> ' : '') + selOf(el)).slice(0, SELCAP), checked: false };" +
    "  if (MEASURE) item.rect = box;" +
    "  if (typeof el.checked === 'boolean') item.checked = el.checked;" +
    "  else if (role === 'checkbox' || role === 'radio' || role === 'switch') item.checked = String(el.getAttribute('aria-checked')) === 'true';" +
    "  if (tagName === 'a') item.href = cap(el.href, 300);" +
    "  if (tagName === 'textarea' || editable) item.value = cap(editable ? (el.innerText || '') : el.value, 300);" +
    "  else if (tagName === 'input' && el.type !== 'checkbox' && el.type !== 'radio') item.value = cap(el.value, 300);" +
    // A select carries its current pick and option count; an option says when
    // it is the selected one.
    "  if (tagName === 'select') { item.value = cap(el.value, 300); item.options = el.options ? el.options.length : 0; }" +
    "  if (tagName === 'option' && el.selected) item.selected = true;" +
    "  const ph = (el.getAttribute && el.getAttribute('placeholder')) || '';" +
    "  if (ph) item.placeholder = cap(ph, 300);" +
    "  if (el.disabled === true || (el.getAttribute && el.getAttribute('aria-disabled')) === 'true') item.disabled = true;" +
    "  item._vis = inViewBox(box);" + // internal ranking flag, deleted before output
    "  return item;" +
    "}" +
    "const visible = [], hidden = [];" +
    "let visCount = 0;" +
    "function collect(root, depth, prefix, off) {" +
    "  let list;" +
    "  try { list = root.querySelectorAll(SNAP_Q); } catch (e) { list = []; }" +
    "  for (const el of list) {" +
    "    const item = buildItem(el, prefix, off);" +
    "    if (!item) continue;" +
    "    item.ref = ++refN;" +
    "    if (QN) {" +
    "      if (!matchesQuery(item)) { droppedByQuery = true; continue; }" +
    "      matched++;" +
    "      OUT.totalMatching = matched;" +
    "    }" +
    "    if (VONLY && item._vis !== true) { if (depth < 6 && el.shadowRoot) collect(el.shadowRoot, depth + 1, prefix, off); continue; }" +
    "    const isVis = item._vis === true;" +
    "    delete item._vis;" +
    "    if (!WANT_RECT) delete item.rect;" +
    "    if (LIM) {" +
    "      if (OUT.elements.length >= LIM) { droppedByLimit = true; continue; }" +
    "      OUT.elements.push(item);" +
    "    } else if (isVis) {" +
    "      if (visCount >= MAXEL) { OUT.truncated = true; return; }" +
    "      visCount++;" +
    "      visible.push(item);" +
    "    } else if (hidden.length < MAXEL) {" +
    "      hidden.push(item);" +
    "    } else { OUT.truncated = true; }" +
    "    if (depth < 6 && el.shadowRoot) collect(el.shadowRoot, depth + 1, prefix, off);" +
    "  }" +
    // Same-origin frames, after this document's own items. The frame's
    // selector prefixes its items with ' |> ' and its content-box origin is
    // added to their rects. Cross-origin/detached/sandboxed frames have no
    // readable contentDocument -> skipped silently (no error, no item).
    "  if (depth >= 6) return;" +
    "  let frames;" +
    "  try { frames = root.querySelectorAll('iframe,frame'); } catch (e) { frames = []; }" +
    "  for (const fe of frames) {" +
    "    let cd = null; try { cd = fe.contentDocument || null; } catch (e) { cd = null; }" +
    "    if (!cd) continue;" +
    "    let fr = null; try { fr = fe.getBoundingClientRect(); } catch (e) { fr = null; }" +
    "    if (!fr || (fr.width <= 0 && fr.height <= 0)) continue;" +
    "    const foff = { x: (off ? off.x : 0) + fr.left + (fe.clientLeft || 0)," +
    "      y: (off ? off.y : 0) + fr.top + (fe.clientTop || 0) };" +
    "    const fsel = selOf(fe);" +
    "    collect(cd, depth + 1, prefix ? prefix + ' |> ' + fsel : fsel, foff);" +
    "  }" +
    "}" +
    "collect(document, 0, '', null);" +
    "if (!LIM) {" +
    "  OUT.elements = visible.concat(hidden);" +
    "  if (OUT.elements.length > MAXEL) { OUT.elements.length = MAXEL; OUT.truncated = true; }" +
    "}" +
    "if (droppedByQuery || droppedByLimit) OUT.truncated = true;" +
    "let s = JSON.stringify(OUT);" +
    // Over the cap: binary-search the keep-count. The old trim popped one
    // element and re-serialized the WHOLE payload per iteration (worst case
    // ~290 serializations of a ~50KB string). Probes serialize only the
    // candidate keep-count; the delivered shape is serialized once. Output
    // contract unchanged: valid JSON, within JSONCAP (never trimmed below 10
    // elements even when the floor itself overflows), truncated when any
    // element was dropped.
    "if (s.length > JSONCAP && OUT.elements.length > 10) {" +
    "  OUT.truncated = true;" + /* the final shape always drops elements: set before probing so probe sizes match the delivered one */
    "  let lo = 10, hi = OUT.elements.length;" +
    "  while (hi - lo > 1) {" +
    "    const mid = (lo + hi) >> 1;" +
    "    const probe = Object.assign({}, OUT);" +
    "    probe.elements = OUT.elements.slice(0, mid);" +
    "    if (JSON.stringify(probe).length <= JSONCAP) { lo = mid; } else { hi = mid; }" +
    "  }" +
    "  OUT.elements.length = lo;" +
    "  s = JSON.stringify(OUT);" +
    "}" +
    "return s;" +
  "})()";
}

// Visible text, pageable: offset/maxChars select a slice of body.innerText and
// the payload always reports the total plus whether this slice is the last, so
// a caller can read a long page in full instead of guessing at the cap.
function contentExpression(offset, maxChars) {
  return "(() => {" +
    "const MAXC = " + CONTENT_MAX_CHARS + ";" +
    "const OFF = " + offset + ";" +
    "const LIMIT = Math.max(1, Math.min(" + maxChars + ", MAXC));" +
    "const body = document.body;" +
    "const head = body ? String(body.innerText || '') : '';" +
    // Same-origin frame body text follows the top document's, in document
    // order, so an embedded checkout is visible to browser_content.
    "function frameTexts(doc, depth, out) {" +
    "  if (depth > 6) return out;" +
    "  let frames; try { frames = doc.querySelectorAll('iframe,frame'); } catch (e) { frames = []; }" +
    "  for (const fe of frames) {" +
    "    let cd = null; try { cd = fe.contentDocument || null; } catch (e) { cd = null; }" +
    "    if (!cd) continue;" +
    "    let t = ''; try { t = cd.body ? String(cd.body.innerText || '') : ''; } catch (e) { t = ''; }" +
    "    if (t) out.push(t);" +
    "    frameTexts(cd, depth + 1, out);" +
    "  }" +
    "  return out;" +
    "}" +
    "const parts = [head];" +
    "try { frameTexts(document, 0, parts); } catch (e) {}" +
    "const text = parts.join('\\n');" +
    "const total = text.length;" +
    "const start = Math.min(OFF, total);" +
    "const end = Math.min(start + LIMIT, total);" +
    "return { url: String(location.href), title: document.title || '', text: text.slice(start, end)," +
    "  offset: start, totalChars: total, truncated: end < total, nextOffset: end < total ? end : null };" +
  "})()";
}

// ONE evaluation per click/type/rect: resolve (shadow-aware), drift-gate
// against the snapshot's ref metadata, scroll into view, clamp the dispatch
// point into the element's own box and then the viewport, and hit-test that
// point through open shadow roots. expectTag/expectText are the ref metadata
// stored with the snapshot; empty strings (direct-selector ops) skip the gate.
// Returns the dispatch point, the viewport-relative rect and the URL/title/
// text baseline — the measure-only `rect` op reads the same payload without
// dispatching any input.
function aimExpression(sel, expectTag, expectText, withSig) {
  return "(() => {" +
    Q_SOURCE +
    LABEL_SOURCE +
    "function cap8(s) { return norm(s).slice(0, 80); }" +
    // Chrome returns the shadow HOST for a point inside its shadow tree; walk
    // each open shadow root down to the element that really owns the point.
    // A same-origin frame answers with the FRAME element, so the descent
    // continues in that frame's own document at frame-local coordinates.
    "function hitAt(x, y) {" +
    "  let doc = document, ox = 0, oy = 0, n = null;" +
    "  for (let d = 0; d < 8; d++) {" +
    "    const lx = x - ox, ly = y - oy;" +
    "    try { n = doc.elementFromPoint(lx, ly); } catch (e) { n = null; }" +
    "    if (!n) return null;" +
    "    for (let i = 0; n && n.shadowRoot && i < 16; i++) {" +
    "      let inner = null;" +
    "      try { inner = n.shadowRoot.elementFromPoint(lx, ly); } catch (e) { inner = null; }" +
    "      if (!inner || inner === n) break;" +
    "      n = inner;" +
    "    }" +
    "    let child = null;" +
    "    try { child = n.contentDocument || null; } catch (e) { child = null; }" +
    "    if (!child) return n;" +
    "    const fo = frameOffset(n);" +
    "    let fr = null; try { fr = n.getBoundingClientRect(); } catch (e) { fr = null; }" +
    "    if (!fr) return n;" +
    "    ox = fo.x + fr.left + (n.clientLeft || 0);" +
    "    oy = fo.y + fr.top + (n.clientTop || 0);" +
    "    doc = child;" +
    "  }" +
    "  return n;" +
    "}" +
    // Node.contains is blind across a shadow/document boundary; walk
    // parentElement, each root's host, and finally the owning document's
    // frameElement. An ancestor hit (a wrapper) is not an overlay.
    "function inside(n, target) {" +
    "  for (let i = 0; n && i < 64; i++) {" +
    "    if (n === target) return true;" +
    "    const doc = n.ownerDocument || document;" +
    "    const root = n.getRootNode ? n.getRootNode() : null;" +
    "    n = n.parentElement || (root && root.host) || (doc.defaultView && doc.defaultView.frameElement) || null;" +
    "  }" +
    "  return false;" +
    "}" +
    "function overlaps(hit, target) {" +
    "  if (!hit || !target) return false;" +
    "  return inside(hit, target) || inside(target, hit);" +
    "}" +
    // Top-level content-box origin of every ancestor frame, so item/click
    // geometry is in the TOP-LEVEL viewport, the space CDP expects.
    "function frameOffset(el) {" +
    "  let x = 0, y = 0;" +
    "  let doc = el.ownerDocument || document;" +
    "  for (let i = 0; doc && doc !== document && i < 6; i++) {" +
    "    const fe = doc.defaultView && doc.defaultView.frameElement;" +
    "    if (!fe) break;" +
    "    let r = null; try { r = fe.getBoundingClientRect(); } catch (e) { r = null; }" +
    "    if (!r) break;" +
    "    x += r.left + (fe.clientLeft || 0);" +
    "    y += r.top + (fe.clientTop || 0);" +
    "    doc = fe.ownerDocument || document;" +
    "  }" +
    "  return { x: x, y: y };" +
    "}" +
    "function measure(el) {" +
    "  const off = frameOffset(el);" +
    "  const r = el.getBoundingClientRect();" +
    "  return { x: Math.round(r.left + off.x), y: Math.round(r.top + off.y), w: Math.round(r.width), h: Math.round(r.height) };" +
    "}" +
    "function fullyInView(r) { return !!r && r.x >= 0 && r.y >= 0 && r.x + r.w <= window.innerWidth && r.y + r.h <= window.innerHeight; }" +
    SIG_SOURCE +
    "const el = q(" + JSON.stringify(sel) + ");" +
    "if (!el) return { found: false };" +
    "const etag = " + JSON.stringify(expectTag || "") + ";" +
    "const etext = " + JSON.stringify(expectText || "") + ";" +
    "const nowText = cap8(labelOf(el));" +
    "const nowTag = el.tagName.toLowerCase();" +
    // A textarea/contenteditable's text IS its value: typing changes it, so
    // comparing it would make the second type on the same ref look drifted.
    "const gateText = etext && nowTag !== 'textarea' && !el.isContentEditable;" +
    "if ((etag && nowTag !== etag) || (gateText && nowText !== etext)) return {" +
    "  found: false, drift: true, tag: nowTag, text: nowText };" +
    // Measure first: a target already in the viewport must NOT move the page
    // under a multi-element enumerate. Only an outside target scrolls, and the
    // frame offset is recomputed AFTER the scroll (which may move the frame
    // and the top page).
    "let rect = null;" +
    "try { rect = measure(el); } catch (e) { return { found: false }; }" +
    "if (!fullyInView(rect)) {" +
    "  try { el.scrollIntoView({ block: 'center', inline: 'nearest', behavior: 'instant' }); } catch (e) {}" +
    "  const frames = [];" +
    "  let fdoc = el.ownerDocument || document;" +
    "  for (let i = 0; fdoc && fdoc !== document && i < 6; i++) {" +
    "    const fe = fdoc.defaultView && fdoc.defaultView.frameElement;" +
    "    if (!fe) break;" +
    "    frames.push(fe);" +
    "    fdoc = fe.ownerDocument || document;" +
    "  }" +
    "  for (let i = frames.length - 1; i >= 0; i--) {" +
    "    try { frames[i].scrollIntoView({ block: 'center', inline: 'nearest', behavior: 'instant' }); } catch (e) {}" +
    "  }" +
    "  try { rect = measure(el); } catch (e) { return { found: false }; }" +
    "}" +
    "if (!rect || (rect.w <= 0 && rect.h <= 0)) return { found: false };" +
    "if (rect.x + rect.w <= 0 || rect.y + rect.h <= 0 || rect.x >= window.innerWidth || rect.y >= window.innerHeight) return { found: false, offscreen: true, rect: rect };" +
    "const left = rect.x, right = rect.x + rect.w, top = rect.y, bottom = rect.y + rect.h;" +
    "let x = (left + right) / 2;" +
    "let y = (top + bottom) / 2;" +
    "x = Math.min(Math.max(x, left), right);" +
    "y = Math.min(Math.max(y, top), bottom);" +
    "x = Math.max(1, Math.min(window.innerWidth - 1, x));" +
    "y = Math.max(1, Math.min(window.innerHeight - 1, y));" +
    "x = Math.round(x);" +
    "y = Math.round(y);" +
    "const hit = hitAt(x, y);" +
    "if (hit && !overlaps(hit, el)) return {" +
    "  found: true, x: x, y: y, rect: rect, blocked: true," +
    "  hitTag: hit.tagName ? hit.tagName.toLowerCase() : ''," +
    "  hitText: cap8(hit.innerText || '') };" +
    "return { found: true, x: x, y: y, rect: rect," +
    "  url: String(location.href), title: document.title || ''," +
    "  tag: nowTag, text: nowText, sig: " + (withSig === true ? "sig()" : "''") + " };" +
  "})()";
}

// Post-click read-back: URL/title plus the shared content signature, so an
// in-place update (no navigation) still registers as a change. In-page
// try/catch because the click itself may tear the context down (navigation).
function postClickExpression() {
  return "(() => { try {" +
    SIG_SOURCE +
    "return { url: String(location.href), title: document.title || '', sig: sig() };" +
  "} catch (e) { return null; } })()";
}

// Type read-back: what the field holds after Input.insertText (value for
// input/textarea, innerText for contenteditable), capped 300.
function readBackExpression(sel) {
  return "(() => {" +
    Q_SOURCE +
    "const el = q(" + JSON.stringify(sel) + ");" +
    "if (!el) return { value: '' };" +
    "let v = '';" +
    "try {" +
    "  if (el.isContentEditable) v = el.innerText || '';" +
    "  else if (el.tagName === 'TEXTAREA' || el.tagName === 'INPUT') v = el.value || '';" +
    "  else v = el.innerText || '';" +
    "} catch (e) {}" +
    "v = String(v);" +
    "return { value: v.length > 300 ? v.slice(0, 300) : v };" +
  "})()";
}

// Typeability probe (checkOnly) and clear-and-focus step for `type`. Both run
// this one expression so the rule the op refuses on and the field it then
// edits can never drift; checkOnly reports without touching the page.
function prepareTypeExpression(sel, checkOnly) {
  return "(() => {" +
    Q_SOURCE +
    "const el = q(" + JSON.stringify(sel) + ");" +
    "if (!el) return { found: false };" +
    "const editable = !!el.isContentEditable;" +
    "const tagName = el.tagName.toLowerCase();" +
    "const isTextarea = el.tagName === 'TEXTAREA';" +
    "const isInput = el.tagName === 'INPUT';" +
    // Controls that never hold free text: clicking one and inserting text
    // would actuate the wrong control and report a meaningless value.
    "const NON_TEXT = ['checkbox','radio','button','submit','reset','file','image','range','color','hidden'];" +
    "const inputType = isInput ? String(el.type || 'text').toLowerCase() : '';" +
    "const typeable = editable || isTextarea || (isInput && NON_TEXT.indexOf(inputType) === -1);" +
    "if (!typeable) return { found: true, typeable: false, tag: tagName, inputType: inputType };" +
    "if (!editable && (el.disabled || el.readOnly)) return { found: false, disabled: true };" +
    "if (" + (checkOnly === true) + ") return { found: true, typeable: true };" +
    "let cleared = false;" +
    "if ((isInput || isTextarea) && !editable && !el.disabled && !el.readOnly && el.value) {" +
    "  const view = (el.ownerDocument && el.ownerDocument.defaultView) || window;" +
    "  const ctor = isTextarea ? view.HTMLTextAreaElement : view.HTMLInputElement;" +
    "  const d = ctor && ctor.prototype ? Object.getOwnPropertyDescriptor(ctor.prototype, 'value') : null;" +
    "  if (d && d.set) d.set.call(el, ''); else el.value = '';" +
    "  el.dispatchEvent(new Event('input', { bubbles: true }));" +
    "  cleared = true;" +
    "}" +
    "el.focus();" +
    "return { found: true, typeable: true, tag: tagName, editable: editable, cleared: cleared };" +
  "})()";
}

// Select one option of a <select>: value exact, label exact on trimmed text,
// else a 0-based index. Setting selectedIndex then bubbling input+change is
// what a real user pick produces for framework listeners.
function selectExpression(sel, pick) {
  return "(() => {" +
    Q_SOURCE +
    "const el = q(" + JSON.stringify(sel) + ");" +
    "if (!el) return { found: false };" +
    "const tn = el.tagName ? el.tagName.toLowerCase() : '';" +
    "if (tn !== 'select') return { found: true, notSelect: true, tag: tn };" +
    "if (el.disabled === true) return { found: false, disabled: true };" +
    "const opts = el.options ? Array.prototype.slice.call(el.options) : [];" +
    "const kind = " + JSON.stringify(pick.kind) + ", want = " + JSON.stringify(pick.value) + ";" +
    "const optText = (o) => String(o.text !== undefined && o.text !== null ? o.text : (o.textContent || '')).trim();" +
    "let idx = -1;" +
    "for (let i = 0; i < opts.length; i++) {" +
    "  const o = opts[i];" +
    "  const oval = o.value !== undefined && o.value !== null ? String(o.value) : '';" +
    "  if (kind === 'value' && oval === want) { idx = i; break; }" +
    "  if (kind === 'label' && optText(o) === want) { idx = i; break; }" +
    "  if (kind === 'index' && i === want) { idx = i; break; }" +
    "}" +
    "const before = typeof el.selectedIndex === 'number' ? el.selectedIndex : -1;" +
    "if (idx < 0) return { found: true, matched: false, options: opts.length, index: -1 };" +
    "try { el.selectedIndex = idx; } catch (e) {}" +
    "try {" +
    "  el.dispatchEvent(new Event('input', { bubbles: true }));" +
    "  el.dispatchEvent(new Event('change', { bubbles: true }));" +
    "} catch (e) {}" +
    "const chosen = opts[idx];" +
    "return { found: true, matched: true, options: opts.length, index: idx, changed: before !== idx," +
    "  value: chosen ? String(chosen.value) : String(el.value || '')," +
    "  label: chosen ? optText(chosen) : '' };" +
  "})()";
}

// Upload target probe: a single evaluation that says whether the selector is
// an <input type=file> before the RemoteObject resolve. No side effects.
function uploadProbeExpression(sel) {
  return "(() => {" +
    Q_SOURCE +
    "const el = q(" + JSON.stringify(sel) + ");" +
    "if (!el) return { found: false };" +
    "const tn = el.tagName ? el.tagName.toLowerCase() : '';" +
    "const type = tn === 'input' ? String(el.type || 'text').toLowerCase() : '';" +
    "return { found: true, tag: tn, type: type, isFile: tn === 'input' && type === 'file' };" +
  "})()";
}

// Wait: poll selector and/or body text in-page until found or the timeout
// elapses. A timeout is a normal {found:false}, not an op error.
function waitExpression(selector, text, timeoutMs, intervalMs) {
  return "(() => new Promise((resolve) => {" +
    Q_SOURCE +
    "const SEL = " + JSON.stringify(selector || "") + ", TEXT = " + JSON.stringify(text || "") + ";" +
    "const LIMIT = " + timeoutMs + ", IV = " + intervalMs + ";" +
    "const t0 = Date.now();" +
    "const hit = () => {" +
    "  let ok = true;" +
    "  if (SEL) { let node = null; try { node = q(SEL); } catch (e) { node = null; } ok = !!node; }" +
    "  if (ok && TEXT) { const body = document.body ? String(document.body.innerText || '') : ''; ok = body.indexOf(TEXT) !== -1; }" +
    "  return ok;" +
    "};" +
    "const done = (found) => resolve({ found: found, elapsedMs: Math.max(0, Date.now() - t0)," +
    "  url: String(location.href), title: document.title || '' });" +
    "if (hit()) { done(true); return; }" +
    "const iv = setInterval(() => { if (hit()) { clearInterval(iv); done(true); } }, IV);" +
    "setTimeout(() => { clearInterval(iv); done(false); }, LIMIT);" +
  "}))()";
}

function viewportCenterExpression() {
  return "(() => ({ x: Math.round(window.innerWidth / 2), y: Math.round(window.innerHeight / 2) }))()";
}

// ---------------------------------------------------------------------------
// Op implementations. Each receives (tabId, args, tabInfo) and returns the
// result `data` object, or throws an Error whose message becomes `error`.
// ---------------------------------------------------------------------------
// Snapshots are namespaced per hub server: a ref from project A must never
// resolve inside project B's tab.
function snapKey(server, tabId) {
  return String(server || "") + ":" + tabId;
}

function dropSnapshotsForTab(tabId) {
  pointerAt.delete(tabId); // the tab is gone: forget where its cursor was
  const suffix = ":" + tabId;
  for (const key of [...snapshots.keys()]) {
    if (key.endsWith(suffix)) snapshots.delete(key);
  }
}

// grantTabFor marks a tab the extension itself created as agent-controlled for
// the ONE server that asked for it: the same bookkeeping as a side-panel tick,
// persisted so the grant survives a service-worker restart, with a hello
// scheduled so that project's status shows the tab.
function grantTabFor(server, tabId) {
  if (!server || typeof tabId !== "number" || tabId <= 0) return;
  grantsFor(server).add(tabId);
  saveGrants();
  broadcastGrants();
  scheduleHello(server); // granted flags changed -> tell that server
}

async function opNavigate(tab, args, tabInfo, server) {
  const url = requireString(args.url, "navigate requires args.url");
  let parsed;
  try { parsed = new URL(url); } catch (e) { throw new Error("invalid url: " + url); }
  if (parsed.protocol !== "http:" && parsed.protocol !== "https:") {
    throw new Error("only http(s) navigation is allowed");
  }
  if (args.newTab === true) {
    if (typeof tab === "number" && tab > 0) {
      throw new Error("specify tab or newTab, not both");
    }
    const created = await tabsCreate({ url: url });
    grantTabFor(server, created.id); // the tab THIS project opened is its to drive
    snapshots.delete(snapKey(server, created.id));
    await ensureWatch(created.id); // capture starts with the created tab's first load
    await waitForTabLoaded(created.id, LOAD_TIMEOUT_MS, ""); // a fresh tab: any complete document is the new one
    const fin = await tabsGet(created.id);
    return { tabId: created.id, url: (fin && fin.url) || url, title: (fin && fin.title) || "" };
  }
  const beforeUrl = (tabInfo && tabInfo.url) || "";
  await ensureWatch(tab); // armed before the navigation so this load is captured
  await tabsUpdate(tab, { url: url });
  snapshots.delete(snapKey(server, tab));
  await waitForTabLoaded(tab, LOAD_TIMEOUT_MS, beforeUrl);
  const fin = await tabsGet(tab);
  return { tabId: tab, url: (fin && fin.url) || url, title: (fin && fin.title) || "" };
}

// Tab lifecycle: close | reload | back | forward. The grant gate in executeOp
// applies, except that an orphan a driven click opened may be closed — and only
// by the server whose click opened it.
async function opTab(tab, args, tabInfo, server) {
  const action = typeof args.action === "string" ? args.action : String(args.action);
  if (action !== "close" && action !== "reload" && action !== "back" && action !== "forward") {
    throw new Error("unsupported tab action: " + action +
      " (supported: close, reload, back, forward)");
  }
  if (action === "close") {
    await tabsRemove(tab);
    orphanTabs.delete(tab);
    snapshots.delete(snapKey(server, tab));
    return { tabId: tab, action: "close", closed: true };
  }
  if (action === "reload") {
    await tabsReload(tab);
    snapshots.delete(snapKey(server, tab)); // the document about to load invalidates the ref map
    return { tabId: tab, action: "reload", reloaded: true };
  }
  await tabsHistory(tab, action);
  snapshots.delete(snapKey(server, tab));
  return { tabId: tab, action: action, moved: true };
}

async function opSnapshot(tab, args, tabInfo, server) {
  const a = args || {};
  const query = typeof a.query === "string" ? a.query : "";
  const limit = Number.isInteger(a.limit) && a.limit > 0 ? a.limit : 0;
  const rects = a.rects === true;
  const viewportOnly = a.viewportOnly === true;
  // A CTA enumerate may pin which page offset its viewport-relative rects
  // belong to: the offset is applied in-page BEFORE measuring, and the
  // request is echoed back so the caller can tell it from the live scroll.
  let wantScroll = null;
  if (a.scroll && typeof a.scroll === "object") {
    const sx = typeof a.scroll.x === "number" && isFinite(a.scroll.x) ? Math.round(a.scroll.x) : null;
    const sy = typeof a.scroll.y === "number" && isFinite(a.scroll.y) ? Math.round(a.scroll.y) : null;
    if (sx !== null || sy !== null) wantScroll = { x: sx, y: sy };
  }
  // viewport {w,h,dpr}: emulated around the measurement, clamped, and always
  // cleared in a finally so a failed eval never leaves the tab resized.
  let emu = null;
  if (a.viewport !== undefined && a.viewport !== null) {
    const v = a.viewport;
    if (typeof v !== "object" || typeof v.w !== "number" || typeof v.h !== "number"
      || !isFinite(v.w) || !isFinite(v.h)) {
      throw new Error("viewport requires numeric w and h");
    }
    const dpr = typeof v.dpr === "number" && isFinite(v.dpr) && v.dpr > 0 ? v.dpr : 1;
    emu = {
      w: Math.min(3840, Math.max(320, Math.round(v.w))),
      h: Math.min(2160, Math.max(240, Math.round(v.h))),
      dpr: Math.min(3, Math.max(1, dpr)),
    };
  }
  return withDebugger(tab, async () => {
    let parsed;
    let emuApplied = !!emu;
    try {
      if (emu) {
        const override = await dbgSend(tab, "Emulation.setDeviceMetricsOverride", {
          width: emu.w, height: emu.h, deviceScaleFactor: emu.dpr, mobile: false,
        });
        // A driver without emulation says so ({unsupported:true}: Firefox)
        // instead of pretending — the snapshot must not claim emulated.
        // Chrome CDP resolves {} here, so Chrome stays emulated:true.
        if (override && override.unsupported === true) emuApplied = false;
      }
      const raw = await evalIn(tab, snapshotExpression(query, limit, rects, viewportOnly, wantScroll));
      if (typeof raw === "string") {
        try { parsed = JSON.parse(raw); } catch (e) { throw new Error("snapshot script returned invalid JSON"); }
      } else if (raw && typeof raw === "object") {
        parsed = raw; // defensive: object result works too
      } else {
        throw new Error("snapshot script returned no data");
      }
    } finally {
      if (emu) {
        try { await dbgSend(tab, "Emulation.clearDeviceMetricsOverride", {}); } catch (e) { /* best effort */ }
      }
    }
    const refToSel = new Map();
    const refMeta = new Map();
    for (const el of (parsed.elements || [])) {
      if (el && typeof el.ref === "number" && typeof el.selector === "string" && el.selector) {
        refToSel.set(el.ref, el.selector);
        refMeta.set(el.ref, {
          tag: typeof el.tn === "string" ? el.tn : "",
          text: typeof el.text === "string" ? String(el.text).slice(0, 80) : "",
        });
      }
    }
    snapshots.set(snapKey(server, tab), { refToSel: refToSel, refMeta: refMeta, url: parsed.url || "", at: Date.now() });
    if (parsed && typeof parsed === "object" && parsed.viewport && typeof parsed.viewport === "object") {
      if (typeof parsed.viewport.dpr !== "number" || !isFinite(parsed.viewport.dpr)) {
        parsed.viewport.dpr = emuApplied ? emu.dpr : 1;
      }
      parsed.viewport.emulated = emuApplied;
      if (wantScroll && wantScroll.x !== null) parsed.viewport.wantScrollX = wantScroll.x;
      if (wantScroll && wantScroll.y !== null) parsed.viewport.wantScrollY = wantScroll.y;
    }
    return parsed;
  });
}

async function opContent(tab, args) {
  const a = args || {};
  const offset = Number.isInteger(a.offset) && a.offset > 0 ? a.offset : 0;
  let maxChars = Number.isInteger(a.maxChars) && a.maxChars > 0 ? a.maxChars : TEXT_CAP;
  maxChars = Math.min(maxChars, CONTENT_MAX_CHARS);
  return withDebugger(tab, async () => {
    const v = await evalIn(tab, contentExpression(offset, maxChars));
    return {
      url: (v && v.url) || "",
      title: (v && v.title) || "",
      text: typeof (v && v.text) === "string" ? v.text : "",
      offset: v && Number.isInteger(v.offset) ? v.offset : 0,
      totalChars: v && Number.isInteger(v.totalChars) ? v.totalChars : 0,
      truncated: !!(v && v.truncated === true),
      nextOffset: v && typeof v.nextOffset === "number" ? v.nextOffset : null,
    };
  });
}

// args {ref} | {selector} -> selector string, plus `meta` for refs (the
// snapshot's tag/text, used by the aim drift gate). Snapshots are per hub
// server, so another project's ref can never resolve here.
function resolveSelector(tabId, args, server) {
  const direct = args && typeof args.selector === "string" && args.selector ? args.selector : "";
  if (direct) return { selector: direct, fromRef: false, meta: null };
  const ref = args.ref;
  if (typeof ref !== "number" && !(typeof ref === "string" && /^\d+$/.test(ref))) {
    throw new Error("op args must include ref or selector");
  }
  const snap = snapshots.get(snapKey(server, tabId));
  if (!snap || !snap.refToSel) throw new Error(STALE_MSG);
  const num = typeof ref === "string" ? Number(ref) : ref;
  const sel = snap.refToSel.get(num);
  if (!sel) throw new Error(STALE_MSG);
  const meta = (snap.refMeta && snap.refMeta.get(num)) || null;
  return { selector: sel, fromRef: true, meta: meta };
}

// When the op used a ref from a snapshot, refuse if the page has navigated
// since (the ref map may point somewhere else now).
async function assertSnapshotFresh(tabId, fromRef, server) {
  if (!fromRef) return;
  const snap = snapshots.get(snapKey(server, tabId));
  if (!snap || !snap.url) throw new Error(STALE_MSG);
  const t = await tabsGet(tabId);
  if (t && t.url && t.url !== snap.url) throw new Error(STALE_MSG);
}

function resolveMiss(resolution) {
  return resolution.fromRef ? STALE_MSG : "no element matched selector: " + resolution.selector;
}

// One aim eval per click/type op: resolve + drift-gate + dispatch point +
// hit-test. Throws on ref drift (stale), an unmatched selector, a fully
// off-viewport element, or an occluded point; returns the aim payload.
async function aimPoint(tab, resolution, withSig) {
  const expectTag = resolution.meta && resolution.meta.tag ? resolution.meta.tag : "";
  const expectText = resolution.meta && resolution.meta.text ? resolution.meta.text : "";
  const aim = await evalIn(tab, aimExpression(resolution.selector, expectTag, expectText, withSig === true));
  if (!aim || aim.found !== true) {
    if (aim && aim.drift) {
      throw new Error(STALE_MSG + " (ref now points at " + String(aim.tag || "?") +
        " \"" + String(aim.text || "").slice(0, 60) + "\")");
    }
    if (aim && aim.offscreen) {
      throw new Error("element is completely outside the viewport: " + resolution.selector);
    }
    throw new Error(resolveMiss(resolution));
  }
  if (aim.blocked) {
    throw new Error("click point blocked by overlay: " + String(aim.hitTag || "?") +
      " \"" + String(aim.hitText || "") + "\"");
  }
  return aim;
}

// Tab membership around a click: ids the page may have opened are reported,
// never granted — a page must not be able to widen the allowlist.
async function tabIdSet() {
  try {
    const raw = await tabsQuery({});
    const out = new Set();
    for (const t of raw) if (t && typeof t.id === "number") out.add(t.id);
    return out;
  } catch (e) { return null; }
}

function parseClickOptions(args) {
  const rawButton = args.button === undefined || args.button === null ? "left" : String(args.button).toLowerCase();
  if (!Object.prototype.hasOwnProperty.call(BUTTON_BITS, rawButton)) {
    throw new Error("unsupported button: " + String(args.button) + " (left, right, middle)");
  }
  const rawClicks = args.clicks === undefined || args.clicks === null ? 1 : args.clicks;
  const clicks = Number(rawClicks);
  if (clicks !== 1 && clicks !== 2) {
    throw new Error("unsupported clicks: " + String(rawClicks) + " (1 or 2)");
  }
  const mods = parseModifiers(args.modifiers);
  return { button: rawButton, clicks: clicks, modifiers: mods.mask };
}

async function opClick(tab, args, tabInfo, server) {
  const pointer = parseClickOptions(args || {});
  const r = resolveSelector(tab, args, server);
  await assertSnapshotFresh(tab, r.fromRef, server);
  return withDebugger(tab, async () => {
    const aim = await aimPoint(tab, r, true); // click is the only op that reads the signature
    const preUrl = aim.url || "";
    const preTitle = aim.title || "";
    const preSig = typeof aim.sig === "string" ? aim.sig : "";
    const beforeTabs = await tabIdSet();
    const point = await mouseClick(tab, aim.x, aim.y, Object.assign({}, pointer, { rect: aim.rect }));
    // A click often updates state instead of navigating, so settle first and
    // compare the content signature as well as the URL/title.
    await sleep(CLICK_SETTLE_MS);
    let post = null;
    try { post = await evalIn(tab, postClickExpression()); } catch (e) { post = null; }
    const postSig = post && typeof post.sig === "string" ? post.sig : "";
    const afterTabs = await tabIdSet();
    const opened = [];
    if (beforeTabs && afterTabs) {
      const grantedNow = grantedUnion();
      for (const id of afterTabs) if (!beforeTabs.has(id) && !grantedNow.has(id)) opened.push(id);
    }
    opened.sort((a, b) => a - b);
    // Remember the orphan so the click's own tab may close it, but do NOT
    // grant it: only the user widens the allowlist (side panel tick).
    for (const id of opened) orphanTabs.set(id, { opener: tab, server: server });
    return {
      tabId: tab,
      x: point.x,
      y: point.y,
      button: pointer.button,
      clicks: pointer.clicks,
      url: (post && post.url) || preUrl,
      title: (post && post.title) || preTitle,
      changed: !post || (post.url || "") !== preUrl || (post.title || "") !== preTitle
        || (preSig !== "" && postSig !== "" && postSig !== preSig)
        || opened.length > 0,
      openedTabs: opened,
    };
  });
}
// Measure-only aim: the same resolution, drift gate, scroll-into-view and
// hit-test as click, but no input is dispatched. The CTA path measures with
// this and only clicks when it means to.
async function opRect(tab, args, tabInfo, server) {
  const r = resolveSelector(tab, args, server);
  await assertSnapshotFresh(tab, r.fromRef, server);
  return withDebugger(tab, async () => {
    const aim = await aimPoint(tab, r);
    return {
      tabId: tab,
      x: aim.x,
      y: aim.y,
      rect: aim.rect,
      url: aim.url || "",
      title: aim.title || "",
      tag: aim.tag || "",
      text: aim.text || "",
    };
  });
}

// Hover: the rect path's resolution/aim (drift gate, scroll only when needed,
// hit test) with an approach move and no click, no signature read.
async function opHover(tab, args, tabInfo, server) {
  const r = resolveSelector(tab, args, server);
  await assertSnapshotFresh(tab, r.fromRef, server);
  return withDebugger(tab, async () => {
    const aim = await aimPoint(tab, r);
    await humanMove(tab, { x: aim.x, y: aim.y });
    await humanMs(HUMAN.dwellMinMs, HUMAN.dwellMaxMs);
    return { tabId: tab, x: aim.x, y: aim.y, tag: aim.tag || "", text: aim.text || "" };
  });
}

const DRAG_STEPS_MIN = 2;
const DRAG_STEPS_MAX = 60;
const DRAG_STEPS_DEFAULT = 12;

// Drag: press on one element, interpolate `steps` moves, release on the other.
// Both sides resolve and drift-gate independently of each other.
async function opDrag(tab, args, tabInfo, server) {
  const a = args || {};
  const from = resolveSelector(tab, { ref: a.fromRef, selector: a.fromSelector }, server);
  const to = resolveSelector(tab, { ref: a.toRef, selector: a.toSelector }, server);
  await assertSnapshotFresh(tab, from.fromRef, server);
  await assertSnapshotFresh(tab, to.fromRef, server);
  let steps = Number.isInteger(a.steps) ? a.steps : DRAG_STEPS_DEFAULT;
  steps = Math.min(DRAG_STEPS_MAX, Math.max(DRAG_STEPS_MIN, steps));
  return withDebugger(tab, async () => {
    const p1 = await aimPoint(tab, from);
    const p2 = await aimPoint(tab, to);
    await humanMove(tab, { x: p1.x, y: p1.y }); // approach the handle like a hand would
    await humanMs(HUMAN.dwellMinMs, HUMAN.dwellMaxMs);
    await dbgSend(tab, "Input.dispatchMouseEvent", {
      type: "mousePressed", x: p1.x, y: p1.y, button: "left", buttons: 1, clickCount: 1,
    });
    await humanMs(HUMAN.holdMinMs, HUMAN.holdMaxMs);
    for (let i = 1; i <= steps; i++) {
      const t = i / (steps + 1);
      const x = Math.round(p1.x + (p2.x - p1.x) * t);
      const y = Math.round(p1.y + (p2.y - p1.y) * t);
      await dbgSend(tab, "Input.dispatchMouseEvent", { type: "mouseMoved", x: x, y: y, buttons: 1 });
      await humanMs(8, 24);
    }
    await dbgSend(tab, "Input.dispatchMouseEvent", {
      type: "mouseReleased", x: p2.x, y: p2.y, button: "left", buttons: 0, clickCount: 1,
    });
    pointerAt.set(tab, { x: p2.x, y: p2.y });
    return { tabId: tab, from: { x: p1.x, y: p1.y }, to: { x: p2.x, y: p2.y }, steps: steps };
  });
}

function parseSelectArgs(args) {
  const a = args || {};
  const given = ["value", "label", "index"].filter((k) => a[k] !== undefined && a[k] !== null);
  if (given.length > 1) throw new Error("select takes exactly one of value, label or index");
  if (given.length === 0) return { kind: "index", value: 0 };
  const kind = given[0];
  if (kind === "index") {
    const n = Number(a.index);
    if (!Number.isInteger(n) || n < 0) throw new Error("select index must be a non-negative integer");
    return { kind: "index", value: n };
  }
  if (typeof a[kind] !== "string") throw new Error("select " + kind + " must be a string");
  return { kind: kind, value: a[kind] };
}

async function opSelect(tab, args, tabInfo, server) {
  const pick = parseSelectArgs(args);
  const r = resolveSelector(tab, args, server);
  await assertSnapshotFresh(tab, r.fromRef, server);
  return withDebugger(tab, async () => {
    const v = await evalIn(tab, selectExpression(r.selector, pick));
    if (!v || v.found !== true) {
      if (v && v.disabled) throw new Error("element is disabled or read-only: " + r.selector);
      throw new Error(resolveMiss(r));
    }
    if (v.notSelect) throw new Error("element is not a <select>: " + r.selector);
    if (v.matched !== true) {
      throw new Error("no option matches " + pick.kind + " \"" + String(pick.value) + "\" (<select> has " +
        (v.options || 0) + " options)");
    }
    return {
      tabId: tab,
      value: String(v.value === undefined || v.value === null ? "" : v.value),
      label: String(v.label || ""),
      index: v.index,
      changed: v.changed === true,
    };
  });
}

function validUploadPath(p) {
  return typeof p === "string" && p.length > 0 &&
    (p.charAt(0) === "/" || /^[A-Za-z]:[\\/]/.test(p));
}

function uploadBasename(p) {
  const parts = String(p).split(/[\\/]/);
  return parts[parts.length - 1] || String(p);
}

async function opUpload(tab, args, tabInfo, server) {
  const files = args && Array.isArray(args.files) ? args.files : null;
  if (!files || files.length < 1 || files.length > 10 || !files.every(validUploadPath)) {
    throw new Error("files must be 1..10 absolute paths");
  }
  const r = resolveSelector(tab, args, server);
  await assertSnapshotFresh(tab, r.fromRef, server);
  return withDebugger(tab, async () => {
    const probe = await evalIn(tab, uploadProbeExpression(r.selector));
    if (!probe || probe.found !== true) throw new Error(resolveMiss(r));
    if (probe.isFile !== true) throw new Error("element is not a file input: " + r.selector);
    const objExpr = "(() => {" + Q_SOURCE + "return q(" + JSON.stringify(r.selector) + "); })()";
    const res = await dbgSend(tab, "Runtime.evaluate", {
      expression: objExpr, returnByValue: false,
    });
    const objectId = res && res.result && res.result.objectId;
    if (!objectId) throw new Error("could not resolve the file input: " + r.selector);
    await dbgSend(tab, "DOM.enable", {});
    await dbgSend(tab, "DOM.setFileInputFiles", { files: files.slice(), objectId: objectId });
    return { tabId: tab, count: files.length, names: files.map(uploadBasename) };
  });
}

const EVAL_TEXT_CAP = 100000;

async function opEvaluate(tab, args) {
  const a = args || {};
  const expression = typeof a.expression === "string" ? a.expression : "";
  if (!expression || expression.length > 20000) {
    throw new Error("expression is required (max 20000 chars)");
  }
  const params = {
    expression: expression,
    returnByValue: true,
    awaitPromise: a.awaitPromise === true,
    userGesture: true,
  };
  if (a.timeoutMs !== undefined && a.timeoutMs !== null && Number.isFinite(Number(a.timeoutMs))) {
    params.timeout = Math.min(30000, Math.max(100, Math.round(Number(a.timeoutMs))));
  }
  return withDebugger(tab, async () => {
    const res = await dbgSend(tab, "Runtime.evaluate", params);
    if (res && res.exceptionDetails) {
      const d = res.exceptionDetails;
      const ex = d.exception || {};
      throw new Error("evaluate failed: " + String(ex.description || ex.value || d.text || "exception"));
    }
    const result = (res && res.result) || {};
    let value = result.value !== undefined ? result.value : result.description;
    let truncated = false;
    try {
      const s = typeof value === "string" ? value : JSON.stringify(value);
      if (typeof s === "string" && s.length > EVAL_TEXT_CAP) {
        value = s.slice(0, EVAL_TEXT_CAP);
        truncated = true;
      }
    } catch (e) { /* unserializable: keep the description */ }
    const out = {
      tabId: tab,
      type: typeof result.type === "string" ? result.type : typeof value,
      value: value === undefined ? null : value,
    };
    if (truncated) out.truncated = true;
    return out;
  });
}

async function opWait(tab, args) {
  const a = args || {};
  const selector = typeof a.selector === "string" && a.selector ? a.selector : "";
  const text = typeof a.text === "string" && a.text ? a.text : "";
  if (!selector && !text) throw new Error("wait requires selector or text");
  const rawTimeout = a.timeoutMs === undefined || a.timeoutMs === null ? 5000 : Number(a.timeoutMs);
  const rawInterval = a.intervalMs === undefined || a.intervalMs === null ? 100 : Number(a.intervalMs);
  const timeout = Math.min(30000, Math.max(100, Number.isFinite(rawTimeout) ? Math.round(rawTimeout) : 5000));
  const interval = Math.min(1000, Math.max(50, Number.isFinite(rawInterval) ? Math.round(rawInterval) : 100));
  return withDebugger(tab, async () => {
    const v = await evalIn(tab, waitExpression(selector, text, timeout, interval));
    const r = v && typeof v === "object" ? v : {};
    return {
      tabId: tab,
      found: r.found === true,
      elapsedMs: Number.isFinite(r.elapsedMs) ? Math.max(0, Math.round(r.elapsedMs)) : 0,
      url: typeof r.url === "string" ? r.url : "",
      title: typeof r.title === "string" ? r.title : "",
    };
  });
}

async function opDialog(tab, args) {
  const a = args || {};
  const accept = typeof a.accept === "boolean" ? a.accept : true;
  const params = { accept: accept };
  if (accept && typeof a.promptText === "string") params.promptText = a.promptText;
  return withDebugger(tab, async () => {
    await dbgSend(tab, "Page.handleJavaScriptDialog", params);
    dialogTabs.delete(tab);
    return { tabId: tab, handled: true, accepted: accept };
  });
}

async function opType(tab, args, tabInfo, server) {
  const text = args.text === null || args.text === undefined ? "" : String(args.text);
  const submit = args.submit === true;
  const r = resolveSelector(tab, args, server);
  await assertSnapshotFresh(tab, r.fromRef, server);
  return withDebugger(tab, async () => {
    // Refuse a non-text target BEFORE the focus click: aiming at a button,
    // checkbox or select and typing into it used to click it and report
    // typed:N with the element's innerText as a bogus value.
    const pre = await evalIn(tab, prepareTypeExpression(r.selector, true));
    if (!pre || pre.found !== true) {
      if (pre && pre.disabled) {
        throw new Error("element is disabled or read-only: " + r.selector);
      }
      throw new Error(resolveMiss(r));
    }
    if (pre.typeable !== true) {
      throw new Error("element does not accept typed text: " + r.selector);
    }
    const aim = await aimPoint(tab, r);
    await mouseClick(tab, aim.x, aim.y); // focus the element (spec)
    const prep = await evalIn(tab, prepareTypeExpression(r.selector));
    if (!prep || prep.found !== true) {
      if (prep && prep.disabled) {
        throw new Error("element is disabled or read-only: " + r.selector);
      }
      throw new Error(resolveMiss(r));
    }
    await typeText(tab, text);
    const rb = await evalIn(tab, readBackExpression(r.selector));
    const value = rb && typeof rb.value === "string" ? rb.value : "";
    if (submit) await pressKey(tab, "Enter");
    return { tabId: tab, typed: text.length, submit: submit, cleared: prep.cleared === true, value: value };
  });
}

async function opKey(tab, args) {
  const key = requireString(args.key, "key requires args.key");
  return withDebugger(tab, async () => {
    const pressed = await pressKey(tab, key, args.modifiers);
    return { tabId: tab, key: pressed.key, modifiers: pressed.modifiers };
  });
}

async function opScroll(tab, args) {
  let direction = typeof args.direction === "string" ? args.direction.toLowerCase() : "down";
  if (direction !== "up" && direction !== "down") direction = "down";
  let amount = typeof args.amount === "number" && isFinite(args.amount) && args.amount > 0 ? args.amount : 600;
  amount = Math.min(Math.round(amount), 30000);
  return withDebugger(tab, async () => {
    const center = await evalIn(tab, viewportCenterExpression());
    const x = (center && center.x) || 300;
    const y = (center && center.y) || 300;
    // A hand scrolls in several wheel ticks, never one large jump.
    const total = direction === "up" ? -amount : amount;
    const ticks = Math.max(2, Math.min(6, Math.round(amount / 120)));
    await humanMs(HUMAN.preOpMinMs, HUMAN.preOpMaxMs);
    let sent = 0;
    for (let i = 0; i < ticks; i++) {
      const delta = i === ticks - 1 ? total - sent : Math.round((total / ticks) * humanRange(0.8, 1.2));
      sent += delta;
      await dbgSend(tab, "Input.dispatchMouseEvent", {
        type: "mouseWheel", x: x, y: y, deltaX: 0, deltaY: delta,
      });
      await humanMs(18, 55);
    }
    return { tabId: tab, direction: direction, amount: amount };
  });
}

// Re-encode a CDP PNG capture for the model: downscale so the long edge is
// SCREENSHOT_EDGE_MAX (keep 1:1 when already within it) and encode JPEG at
// SCREENSHOT_JPEG_QUALITY. Runs on worker-only APIs (Blob, createImageBitmap,
// OffscreenCanvas) — the PNG capture is only ever an intermediate.
async function encodeScreenshotJpeg(pngB64) {
  const bin = atob(pngB64);
  const bytes = new Uint8Array(bin.length);
  for (let i = 0; i < bin.length; i++) bytes[i] = bin.charCodeAt(i);
  const bmp = await createImageBitmap(new Blob([bytes], { type: "image/png" }));
  try {
    const long = Math.max(bmp.width, bmp.height);
    const scale = long > SCREENSHOT_EDGE_MAX ? SCREENSHOT_EDGE_MAX / long : 1;
    const w = Math.max(1, Math.round(bmp.width * scale));
    const h = Math.max(1, Math.round(bmp.height * scale));
    const canvas = new OffscreenCanvas(w, h);
    canvas.getContext("2d").drawImage(bmp, 0, 0, w, h);
    const blob = await canvas.convertToBlob({ type: "image/jpeg", quality: SCREENSHOT_JPEG_QUALITY });
    const out = new Uint8Array(await blob.arrayBuffer());
    const parts = [];
    for (let i = 0; i < out.length; i += 0x8000) {
      parts.push(String.fromCharCode.apply(null, out.subarray(i, Math.min(out.length, i + 0x8000))));
    }
    return { base64: btoa(parts.join("")), width: w, height: h };
  } finally {
    if (bmp.close) bmp.close();
  }
}

async function opScreenshot(tab, args) {
  const format = typeof args.format === "string" && args.format ? args.format : "png";
  if (format !== "png") throw new Error("unsupported screenshot format: " + format + " (only png)");
  return withDebugger(tab, async () => {
    const res = await dbgSend(tab, "Page.captureScreenshot", { format: "png" });
    const b64 = res && typeof res.data === "string" ? res.data : "";
    if (!b64) throw new Error("screenshot returned no image data");
    const jpeg = await encodeScreenshotJpeg(b64);
    return { base64: jpeg.base64, format: "image/jpeg", width: jpeg.width, height: jpeg.height };
  });
}

// ---------------------------------------------------------------------------
// Capture read-back ops: read-only over the rings, except that a requestId
// body fetch goes over the debugger (serialised by executeOp's tab lock like
// every other op).
// ---------------------------------------------------------------------------
const NET_ENTRY_FIELDS = ["id", "url", "method", "type", "startedAt", "status", "statusText",
  "mimeType", "resourceSize", "encodedSize", "durationMs", "fromCache", "failed"];
const CONSOLE_ENTRY_FIELDS = ["at", "level", "source", "text", "url", "line"];

function entryOut(fields, e) {
  const out = {};
  for (const k of fields) {
    if (e[k] !== undefined) out[k] = e[k];
  }
  return out;
}

// default 100, hard clamp 1..the configured ring size
function boundedMax(raw) {
  const n = Number(raw);
  const v = Number.isFinite(n) ? Math.round(n) : 100;
  return Math.min(captureMax(), Math.max(1, v));
}

async function opNetwork(tab, args) {
  const a = args || {};
  const settings = await getCaptureSettings();
  if (!settings.enabled || !settings.network) {
    throw new Error("capture is off — enable it in the side panel");
  }
  await hydrateCaptureRing(tab);
  if (a.clear === true) {
    netRings.set(tab, []);
    saveCaptureRing(tab);
    return { tabId: tab, cleared: true };
  }
  const max = boundedMax(a.max);
  const filter = typeof a.url === "string" && a.url ? a.url.toLowerCase() : null;
  if (a.requestId !== undefined && a.requestId !== null && a.requestId !== "") {
    const reqId = String(a.requestId);
    const entry = netEntryById(tab, reqId);
    if (!entry) {
      throw new Error("no captured request " + reqId + " in tab " + tab +
        " — capture may not have been running");
    }
    const res = await dbgSend(tab, "Network.getResponseBody", { requestId: reqId });
    const body = res && typeof res.body === "string" ? res.body : "";
    const truncated = body.length > BODY_TEXT_CAP;
    return {
      watching: watchedTabs.has(tab),
      entry: entryOut(NET_ENTRY_FIELDS, entry),
      body: truncated ? body.slice(0, BODY_TEXT_CAP) : body,
      base64Encoded: !!(res && res.base64Encoded === true),
      bodyTruncated: truncated,
    };
  }
  const ring = netRings.get(tab) || [];
  const matched = filter
    ? ring.filter((e) => typeof e.url === "string" && e.url.toLowerCase().includes(filter))
    : ring;
  return { watching: watchedTabs.has(tab), entries: matched.slice(-max).map((e) => entryOut(NET_ENTRY_FIELDS, e)) };
}

async function opConsole(tab, args) {
  const a = args || {};
  const settings = await getCaptureSettings();
  if (!settings.enabled || !settings.console) {
    throw new Error("capture is off — enable it in the side panel");
  }
  await hydrateCaptureRing(tab);
  if (a.clear === true) {
    consoleRings.set(tab, []);
    saveCaptureRing(tab);
    return { tabId: tab, cleared: true };
  }
  const max = boundedMax(a.max);
  const level = typeof a.level === "string" && a.level ? a.level : null;
  const source = typeof a.source === "string" && a.source ? a.source : null;
  let matched = consoleRings.get(tab) || [];
  if (level) matched = matched.filter((e) => e.level === level);
  if (source) matched = matched.filter((e) => e.source === source);
  return { watching: watchedTabs.has(tab), entries: matched.slice(-max).map((e) => entryOut(CONSOLE_ENTRY_FIELDS, e)) };
}

// ---------------------------------------------------------------------------
// Downloads (chrome.downloads). The save-as picker for a PAGE-initiated
// download cannot be suppressed by any extension API (Browser.setDownload-
// Behavior needs a browser-level CDP connection the chrome.debugger allow-
// list does not offer), so the honest surface is: (a) extension-initiated
// downloads with saveAs:false never show a picker, (b) a persistent
// onDeterminingFilename listener can — only when a download op explicitly
// arms it with interceptPageDownloads:true — cancel the page download and
// re-download the same URL into a chosen Downloads-relative filename, and
// (c) every download is tracked so the caller learns where the file landed.
// A dangerous-file interstitial needs a visible UI context to accept
// (acceptDanger cannot run in a service worker), so it is reported, never
// silently accepted. Every chrome.downloads touch is guarded: a build or
// harness without the API degrades to a clear error, never a load crash.
// ---------------------------------------------------------------------------
const DOWNLOAD_TRACK_CAP = 50;
const DOWNLOAD_INTERCEPT_TTL_MS = 60000;
const DOWNLOAD_POLL_MS = 250;
const DOWNLOAD_WAIT_DEFAULT_MS = 30000;
const DOWNLOAD_WAIT_MAX_MS = 120000;

function downloadsApi() {
  try {
    if (typeof chrome === "undefined" || typeof chrome.downloads === "undefined" || !chrome.downloads) return null;
    return chrome.downloads;
  } catch (e) { return null; }
}

function downloadsAvailableError() {
  return new Error("downloads API unavailable — the browser build has no chrome.downloads (permission \"downloads\" missing?)");
}

function trackDownload(item) {
  if (!item || typeof item !== "object" || typeof item.id !== "number") return;
  downloadState.set(item.id, item);
  while (downloadState.size > DOWNLOAD_TRACK_CAP) {
    downloadState.delete(downloadState.keys().next().value);
  }
}

// chrome.downloads.* promise wrappers: callback style with lastError read
// exactly once, matching the storage/tabs wrappers above. Firefox returns
// promises from these APIs; the callback form works in both.
function downloadsDownload(options) {
  return new Promise((resolve, reject) => {
    const api = downloadsApi();
    if (!api || typeof api.download !== "function") { reject(downloadsAvailableError()); return; }
    try {
      api.download(options, (id) => {
        const err = chrome.runtime.lastError;
        if (err) reject(new Error("downloads.download failed: " + (err.message || String(err))));
        else resolve(id);
      });
    } catch (e) { reject(new Error("downloads.download failed: " + asMsg(e))); }
  });
}

function downloadsSearch(query) {
  return new Promise((resolve, reject) => {
    const api = downloadsApi();
    if (!api || typeof api.search !== "function") { reject(downloadsAvailableError()); return; }
    try {
      api.search(query, (items) => {
        const err = chrome.runtime.lastError;
        if (err) reject(new Error("downloads.search failed: " + (err.message || String(err))));
        else resolve(Array.isArray(items) ? items : []);
      });
    } catch (e) { reject(new Error("downloads.search failed: " + asMsg(e))); }
  });
}

function downloadsCancel(id) {
  return new Promise((resolve) => {
    const api = downloadsApi();
    if (!api || typeof api.cancel !== "function") { resolve(); return; }
    try {
      api.cancel(id, () => { void chrome.runtime.lastError; resolve(); });
    } catch (e) { resolve(); } // best effort: the re-download is what matters
  });
}

// Filename must be relative to the Downloads directory: no leading slash,
// no drive letter, no ".." segment. Refused outright (never silently
// sanitized): the caller must name a safe relative path.
function validDownloadFilename(p) {
  if (typeof p !== "string" || !p) return false;
  if (p.charAt(0) === "/" || p.charAt(0) === "\\") return false;
  if (/^[A-Za-z]:/.test(p)) return false;
  const segs = p.split(/[\\/]+/);
  for (const seg of segs) if (seg === "..") return false;
  return true;
}

function disarmDownloadIntercept() {
  const armed = downloadInterceptArmed;
  if (!armed) return;
  downloadInterceptArmed = null;
  if (armed.timer) { try { clearTimeout(armed.timer); } catch (e) { /* already gone */ } armed.timer = null; }
}

// Arm the page-download interceptor for one download op: the persistent
// onDeterminingFilename listener matches urls, cancels the page download,
// re-downloads the url into the armed filename, and resolves the op with
// the new download id. Cleared after use or after DOWNLOAD_INTERCEPT_TTL_MS.
// Scoped to the arming op's tab (and server): a same-url download from any
// other tab passes through untouched — see the listener below.
function armDownloadIntercept(url, filename, scope) {
  disarmDownloadIntercept();
  const sc = scope && typeof scope === "object" ? scope : {};
  return new Promise((resolve) => {
    const armed = {
      url: url, filename: filename, resolve: resolve, timer: null,
      tabId: typeof sc.tabId === "number" ? sc.tabId : null,
      server: typeof sc.server === "string" ? sc.server : "",
    };
    armed.timer = setTimeout(() => {
      if (downloadInterceptArmed === armed) disarmDownloadIntercept();
      resolve(null);
    }, DOWNLOAD_INTERCEPT_TTL_MS);
    downloadInterceptArmed = armed;
  });
}

function downloadResultOut(item, waitedMs, notes) {
  const it = item && typeof item === "object" ? item : {};
  const out = {
    id: typeof it.id === "number" ? it.id : null,
    filename: typeof it.filename === "string" ? it.filename : "",
    url: typeof it.url === "string" ? it.url : "",
    state: typeof it.state === "string" ? it.state : "unknown",
    bytesReceived: typeof it.bytesReceived === "number" ? it.bytesReceived : 0,
    fileSize: typeof it.fileSize === "number" ? it.fileSize : 0,
    mime: typeof it.mime === "string" ? it.mime : "",
    waitedMs: waitedMs,
    notes: notes || [],
  };
  if (typeof it.finalUrl === "string" && it.finalUrl) out.finalUrl = it.finalUrl;
  if (typeof it.danger === "string" && it.danger) out.danger = it.danger;
  if (typeof it.error === "string" && it.error) out.error = it.error;
  return out;
}

// Poll one download until it reaches a terminal state (complete /
// interrupted), the caller stops caring (waitFor "started": the first
// in-progress sighting), or waitMs elapses. The carried id can change when
// the interceptor adopts a re-downloaded item — check `adopt()` each poll.
async function pollDownload(getId, waitMs, waitFor, adopt) {
  const t0 = Date.now();
  let item = null;
  let lastId = null;
  let lastSearchAt = 0;
  for (;;) {
    const id = getId();
    // Search on first sight of an id and re-search on a slow cadence while
    // it is non-terminal: the tracked map only sees onChanged deltas, and a
    // delta path that merges imperfectly would otherwise hide the terminal
    // state until waitMs. Terminal state breaks right after its search.
    const needSearch = id !== null && id !== undefined &&
      (id !== lastId || (!item || (item.state !== "complete" && item.state !== "interrupted")) && Date.now() - lastSearchAt >= DOWNLOAD_POLL_MS);
    if (needSearch) {
      lastId = id;
      lastSearchAt = Date.now();
      try {
        const items = await downloadsSearch({ id: id });
        if (items && items[0]) { item = items[0]; trackDownload(item); }
      } catch (e) { /* a transient search failure must not fail a started download */ }
    }
    if (item) {
      if (waitFor === "started" && item.state === "in_progress") break;
      if (item.state === "complete" || item.state === "interrupted") break;
    }
    const elapsed = Date.now() - t0;
    if (elapsed >= waitMs) break;
    await sleep(Math.min(DOWNLOAD_POLL_MS, Math.max(1, waitMs - elapsed)));
    if (adopt) adopt();
  }
  return { item: item, waitedMs: Date.now() - t0 };
}

async function opDownload(tab, args, _tabInfo, server) {
  const a = args && typeof args === "object" ? args : {};
  if (a.clear === true) {
    downloadState.clear();
    disarmDownloadIntercept();
    return { cleared: true };
  }
  const api = downloadsApi();
  if (!api || typeof api.download !== "function") throw downloadsAvailableError();
  const url = typeof a.url === "string" ? a.url.trim() : "";
  if (!url || !(/^(https?|data):/i.test(url))) {
    throw new Error("download requires url (http(s) or data:)");
  }
  let filename = null;
  if (a.filename !== undefined && a.filename !== null && a.filename !== "") {
    if (!validDownloadFilename(a.filename)) {
      throw new Error("download filename must be relative to the Downloads directory (no leading /, drive letter, or .. segment): " + JSON.stringify(String(a.filename)));
    }
    filename = String(a.filename);
  }
  const rawWait = a.waitMs === undefined || a.waitMs === null ? DOWNLOAD_WAIT_DEFAULT_MS : Number(a.waitMs);
  const waitMs = Math.min(DOWNLOAD_WAIT_MAX_MS, Math.max(0, Number.isFinite(rawWait) ? Math.round(rawWait) : DOWNLOAD_WAIT_DEFAULT_MS));
  const waitFor = a.waitFor === "started" ? "started" : "complete";
  const intercept = a.interceptPageDownloads === true;
  const notes = [];
  let armedPromise = null;
  if (intercept) {
    armedPromise = armDownloadIntercept(url, filename || "", { tabId: tab, server: typeof server === "string" ? server : "" });
    notes.push("interceptor armed");
  }
  const options = { url: url, saveAs: false, conflictAction: "uniquify" };
  if (filename) options.filename = filename;
  let id = null;
  try {
    id = await downloadsDownload(options);
    if (typeof id === "number") ownDownloadIds.add(id);
  } catch (e) {
    if (armedPromise) disarmDownloadIntercept();
    throw e;
  }
  let adoptedId = null;
  const adopt = () => {
    if (adoptedId !== null && adoptedId !== undefined) id = adoptedId;
  };
  const polled = await pollDownload(
    () => id,
    waitMs,
    waitFor,
    armedPromise ? () => {
      // Adopt an intercepted re-download as soon as the listener resolves.
      armedPromise.then((nid) => { if (nid !== null && nid !== undefined) adoptedId = nid; }).catch(() => {});
      adopt();
    } : null
  );
  if (armedPromise) {
    const nid = adoptedId !== null && adoptedId !== undefined ? adoptedId : null;
    if (nid !== null && nid !== undefined) {
      id = nid;
      try {
        const items = await downloadsSearch({ id: id });
        if (items && items[0]) trackDownload(items[0]);
      } catch (e) { /* keep the polled item */ }
      notes.push("page download intercepted and re-downloaded");
    } else {
      notes.push("no page download intercepted");
    }
    disarmDownloadIntercept();
  }
  const item = (id !== null && downloadState.get(id)) || polled.item || {};
  const it = item && typeof item === "object" ? item : {};
  if (typeof it.danger === "string" && it.danger && it.danger !== "safe" && it.danger !== "accepted") {
    notes.push("dangerous download pending user acceptance in Chrome UI — cannot be auto-accepted from a service worker");
  }
  if (!api.onDeterminingFilename) {
    notes.push("Firefox: no onDeterminingFilename interceptor or download-UI control — page-initiated downloads keep the browser's own behaviour");
  }
  return downloadResultOut(it, polled.waitedMs, notes);
}

// Persistent download tracking + (Chrome-only) page-download interception.
// Registration is fully guarded: a build without the downloads API (or
// without onDeterminingFilename, i.e. Firefox) must still load.
(function registerDownloads() {
  try {
    const api = downloadsApi();
    if (!api) return;
    if (typeof api.onCreated === "object" && api.onCreated && typeof api.onCreated.addListener === "function") {
      api.onCreated.addListener((item) => { try { trackDownload(item); } catch (e) { /* tracking never throws */ } });
    }
    if (typeof api.onChanged === "object" && api.onChanged && typeof api.onChanged.addListener === "function") {
      api.onChanged.addListener((delta) => {
        try {
          if (!delta || typeof delta.id !== "number") return;
          const cur = downloadState.get(delta.id) || { id: delta.id };
          for (const k of Object.keys(delta)) {
            if (k === "id") continue;
            const change = delta[k];
            if (change && typeof change === "object" && "current" in change) cur[k] = change.current;
            else cur[k] = change;
          }
          trackDownload(cur);
        } catch (e) { /* tracking never throws */ }
      });
    }
    // Chrome only: synchronous suggest() decides the page download's fate.
    // Unarmed calls pass through untouched (bare suggest() proposes the
    // default filename and shows the picker when the browser wants one);
    // an armed, url-matching download is cancelled and re-downloaded into
    // the armed filename with saveAs:false, so no picker ever appears.
    if (typeof api.onDeterminingFilename === "object" && api.onDeterminingFilename && typeof api.onDeterminingFilename.addListener === "function") {
      api.onDeterminingFilename.addListener((item, suggest) => {
        try {
          // Never intercept our OWN downloads (the op's download() or the
          // re-download below): they already carry saveAs:false, and a
          // self-match would cancel the very download the op is polling.
          if (item && typeof item.id === "number" && ownDownloadIds.has(item.id)) { suggest(); return; }
          const armed = downloadInterceptArmed;
          // Tab-scoped: a download from a different tab than the arming op's
          // is not that op's page download — let it proceed untouched.
          if (armed && typeof armed.tabId === "number" && item && typeof item.tabId === "number" && item.tabId !== armed.tabId) { suggest(); return; }
          const matches = armed && item && typeof item.url === "string" && item.url === armed.url;
          if (!matches) { suggest(); return; }
          const filename = armed.filename || item.filename || "";
          suggest({ filename: filename, conflictAction: "uniquify" });
          disarmDownloadIntercept();
          const itemId = item.id;
          const itemUrl = item.url;
          (async () => {
            await downloadsCancel(itemId);
            const options = { url: itemUrl, saveAs: false, conflictAction: "uniquify" };
            if (filename) options.filename = filename;
            const newId = await downloadsDownload(options);
            if (typeof newId === "number") ownDownloadIds.add(newId);
            armed.resolve(newId);
          })().catch((e) => { try { armed.resolve(null); } catch (err) { /* op already settled */ } });
        } catch (e) {
          try { suggest(); } catch (err) { /* the page download proceeds */ }
        }
      });
    }
    // Hide the downloads UI so page downloads that do run stay quiet.
    // Chrome only (downloads.ui permission); Firefox has no setUiOptions —
    // feature-detect and never let this break load.
    if (typeof api.setUiOptions === "function") {
      try {
        const p = api.setUiOptions({ enabled: false });
        if (p && typeof p.catch === "function") p.catch(() => {});
      } catch (e) { /* no downloads.ui permission: page downloads keep their UI */ }
    }
  } catch (e) { /* no downloads API: the op degrades to a clear error */ }
})();

const OP_HANDLERS = {
  navigate: opNavigate,
  tab: opTab,
  snapshot: opSnapshot,
  content: opContent,
  read_text: opContent, // server may send either name; same handler
  click: opClick,
  hover: opHover,
  drag: opDrag,
  rect: opRect,
  select: opSelect,
  upload: opUpload,
  evaluate: opEvaluate,
  wait: opWait,
  dialog: opDialog,
  type: opType,
  key: opKey,
  scroll: opScroll,
  screenshot: opScreenshot,
  network: opNetwork,
  console: opConsole,
  download: opDownload,
};

function requireString(v, label) {
  if (typeof v !== "string" || !v) throw new Error(label);
  return v;
}

// Wait until the tab reports a FINISHED load of the document being navigated
// TO, or the timeout elapses. A tab already sitting on "complete" from its
// previous document must not satisfy the wait: when beforeUrl is given the
// wait also requires an observable navigation for this tab (a "loading"
// update, or a URL that differs from beforeUrl), so navigate() cannot return
// against the page it just left. Resolves with the tab (or null) rather than
// rejecting so a slow page does not fail the op.
function waitForTabLoaded(tabId, ms, beforeUrl) {
  return new Promise((resolve) => {
    let done = false;
    let sawLoading = false;
    const mustChange = typeof beforeUrl === "string";
    const navigated = (t) => !mustChange || sawLoading || !!(t && t.url && t.url !== beforeUrl);
    const finish = () => {
      if (done) return;
      done = true;
      chrome.tabs.onUpdated.removeListener(listener);
      clearTimeout(timer);
      chrome.tabs.get(tabId, (t) => {
        void chrome.runtime.lastError;
        resolve(t || null);
      });
    };
    const listener = (id, changeInfo, tab) => {
      if (id !== tabId) return;
      if (changeInfo && changeInfo.status === "loading") sawLoading = true;
      if (changeInfo && changeInfo.status === "complete" && navigated(tab)) finish();
    };
    const timer = setTimeout(finish, ms);
    chrome.tabs.onUpdated.addListener(listener);
    chrome.tabs.get(tabId, (t) => {
      if (chrome.runtime.lastError || !t) return;
      if (t.status === "complete" && navigated(t)) finish();
    });
  });
}

// ---------------------------------------------------------------------------
// hello: capability handshake + tab inventory, ONE per connected hub server.
// The body is the v1 hello (the hub forwards it verbatim to that project), but
// the tab inventory and the `granted` flags are that server's alone.
// ---------------------------------------------------------------------------
async function listTabsFor(serverId) {
  const allowed = grantsFor(serverId);
  const raw = await tabsQuery({});
  return raw
    .filter((t) => typeof t.id === "number")
    .map((t) => {
      const granted = allowed.has(t.id);
      // Privacy: a tab this server may not drive is announced by id + granted
      // only. Its url/title never leave the browser, and another project's
      // inventory is never put in this project's hello.
      const tab = { id: t.id, granted: granted };
      if (granted) {
        tab.url = t.url || "";
        tab.title = t.title || "";
      }
      return tab;
    });
}

async function sendHelloFor(serverId) {
  if (!wantConnected || !serverId) return;
  const info = servers.get(serverId);
  if (!info || info.status !== "connected") return;
  const sock = ws;
  if (!sock || sock.readyState !== 1) return;
  try {
    const tabs = await listTabsFor(serverId);
    // The socket can be replaced while the tab query runs: a hello for a dead
    // socket must not mark the server greeted on the live one.
    if (ws !== sock || !servers.has(serverId)) return;
    greeted.add(serverId);
    sendJson({
      type: "hello",
      server: serverId,
      version: EXT_VERSION,
      protocol: PROTOCOL_VERSION, // the project leg is still v1
      ops: Object.keys(OP_HANDLERS),
      tabs: tabs,
    });
  } catch (e) {
    console.warn("[ogcode] hello failed for " + serverId + ":", asMsg(e));
  }
}

// One debounce for every pending hello: a tab change moves every connected
// server's inventory, a grant change moves that one server's.
function scheduleHello(serverId) {
  if (!wantConnected || !(ws && ws.readyState === 1)) return;
  helloPending.add(serverId ? String(serverId) : "*");
  if (helloTimer) return;
  helloTimer = setTimeout(() => {
    helloTimer = null;
    const all = helloPending.has("*");
    const ids = all ? [...servers.keys()] : [...helloPending];
    helloPending.clear();
    for (const id of ids) void sendHelloFor(id);
  }, HELLO_DEBOUNCE_MS);
}

// ---------------------------------------------------------------------------
// chrome.tabs + chrome.storage event wiring
// ---------------------------------------------------------------------------
chrome.tabs.onCreated.addListener(() => {
  scheduleHello();
});

chrome.tabs.onUpdated.addListener((tabId, changeInfo) => {
  if (changeInfo && (changeInfo.url || changeInfo.title || changeInfo.status)) scheduleHello();
});

chrome.tabs.onRemoved.addListener((tabId) => {
  dropSnapshotsForTab(tabId);
  tabLocks.delete(tabId); // nothing queues behind a gone tab's lock tail
  orphanTabs.delete(tabId); // the memory dies with the tab
  if (watchedTabs.has(tabId)) dropWatch(tabId);
  deleteCaptureRing(tabId); // the persisted ring belongs to the tab, not the id
  dialogTabs.delete(tabId);
  if (activeTabId === tabId) activeTabId = 0;
  // A grant for a dead tab id is meaningless — and Chrome reuses ids: evict it
  // from EVERY server's set, or a fresh tab could inherit it.
  let changed = false;
  for (const set of grants.values()) if (set.delete(tabId)) changed = true;
  if (changed) {
    saveGrants();
    broadcastGrants();
  }
  scheduleHello();
});

// Prerender/instant swaps replace a tab id. The grant belongs to the tab, not
// the id: move it in every set that had it, drop the old id's state, and
// reschedule hello so each server sees the new id.
chrome.tabs.onReplaced.addListener((addedTabId, removedTabId) => {
  if (typeof addedTabId !== "number" || typeof removedTabId !== "number") return;
  let changed = false;
  for (const set of grants.values()) {
    if (!set.delete(removedTabId)) continue;
    set.add(addedTabId);
    changed = true;
  }
  if (changed) {
    saveGrants();
    broadcastGrants();
  }
  dropSnapshotsForTab(removedTabId);
  tabLocks.delete(removedTabId);
  orphanTabs.delete(removedTabId);
  attachAttempts.delete(removedTabId);
  netRings.delete(removedTabId);
  consoleRings.delete(removedTabId);
  deleteCaptureRing(removedTabId);
  dialogTabs.delete(removedTabId);
  if (activeTabId === removedTabId) activeTabId = 0;
  if (watchedTabs.has(removedTabId)) dropWatch(removedTabId);
  scheduleHello();
});

chrome.storage.onChanged.addListener((changes, area) => {
  if (area !== "local") return;
  if (changes[K_GRANTS]) {
    grants = parseGrants(changes[K_GRANTS].newValue);
    pruneWatches(); // a tab that left every grant set: detach its capture watch
    broadcastGrants();
    scheduleHello(); // granted flags changed -> tell every server
  }
  if (changes[K_CAPTURE]) {
    // Settings written outside the panel message path still apply immediately.
    applyCaptureSettings(changes[K_CAPTURE].newValue);
    broadcast({ type: "capture", settings: captureSettings });
  }
  if (changes[K_HUB] && changes[K_HUB].newValue !== undefined) {
    // A different hub (Re-pair, a moved hub, a rotated key): drop the socket so
    // the reconnect dials the stored one.
    const next = validHub(changes[K_HUB].newValue);
    if (!next) { hubConfig = null; return; }
    const moved = !hubConfig || hubConfig.origin !== next.origin || hubConfig.key !== next.key;
    hubConfig = next;
    if (moved) redialHub();
  }
});

// Replace the live socket after a hub config change. Handlers are detached so
// this close cannot arm a second reconnect behind the new socket.
function redialHub() {
  const sock = ws;
  ws = null;
  stopHeartbeat();
  greeted.clear();
  helloPending.clear();
  servers.clear();
  broadcastServers();
  if (sock) {
    sock.onopen = null;
    sock.onclose = null;
    sock.onmessage = null;
    sock.onerror = null;
    try { sock.close(); } catch (e) { /* already gone */ }
  }
  syncConnectAlarm();
  connect();
}

// ---------------------------------------------------------------------------
// Messages from the side panel
// ---------------------------------------------------------------------------
// Re-pair: drop the stored hub (grants belong to project ids, so they survive)
// and ask the ogcode app for the current port + key. The user's recovery path
// after `ogcode hub rotate-key`, or a hub that moved.
function repairHub() {
  nativeHubPromise = null;
  nativeHubRetryAt = 0;
  connectFailures = 0;
  lastRepairAt = 0;
  const epoch = ++connectEpoch; // a host reply begun against the old hub must not win
  const sock = ws;
  ws = null;
  hubConfig = null;
  greeted.clear();
  helloPending.clear();
  servers.clear();
  stopHeartbeat();
  broadcastServers();
  if (sock) {
    // Deliberate replacement, not a drop: detach the handlers so this close
    // cannot arm a second reconnect behind the hub we are about to fetch.
    sock.onopen = null;
    sock.onclose = null;
    sock.onmessage = null;
    sock.onerror = null;
    try { sock.close(); } catch (e) { /* already gone */ }
  }
  syncConnectAlarm();
  try {
    chrome.storage.local.set({ [K_HUB]: null }, () => {
      void chrome.runtime.lastError;
      if (connectEpoch !== epoch) return; // a later Re-pair wins
      connect(); // no hub -> loadHubConfig asks the host
    });
  } catch (e) {
    if (connectEpoch === epoch) connect();
  }
}

function hubPortOf(hub) {
  if (!hub) return 0;
  const m = /:(\d+)(?:[/?#]|$)/.exec(String(hub.origin || ""));
  return m ? Number(m[1]) : 0;
}

// The one state snapshot the side panel renders after load, a Re-pair, a grant
// change or a capture-settings change. `ops` is newest-first, as the panel
// logs it.
async function panelState() {
  const cs = await getCaptureSettings();
  return {
    type: "panel-state",
    state: status.state,
    detail: status.detail,
    version: EXT_VERSION,
    protocol: HUB_PROTOCOL_VERSION,
    hub: hubConfig ? { origin: hubConfig.origin, port: hubPortOf(hubConfig), mode: hubConfig.mode || "" } : null,
    hubPort: hubPort,
    hubVersion: hubVersion,
    servers: serverList(),
    grants: grantsObject(),
    capture: { enabled: cs.enabled, max: cs.max, network: cs.network, console: cs.console },
    activeTabId: activeTabId,
    ops: recentOps.slice().reverse(),
  };
}

// Apply settings in memory: a change to any of the three stream switches stops
// the persistent sessions so the next op re-arms exactly what is enabled.
function applyCaptureSettings(raw) {
  const prev = captureSettings;
  captureSettings = sanitizeCaptureSettings(raw);
  if (prev && (prev.enabled !== captureSettings.enabled ||
      prev.network !== captureSettings.network || prev.console !== captureSettings.console)) {
    for (const tabId of [...watchedTabs]) stopWatch(tabId);
  }
  return captureSettings;
}

// `server` scopes the clear to one project's card; omitted = every server.
async function revokeAllGrants(server) {
  if (server) grants.delete(String(server));
  else grants = new Map();
  // An armed page-download interceptor belongs to the grant that armed it:
  // revoking that grant (or every grant) disarms it at once.
  const armedNow = downloadInterceptArmed;
  if (armedNow && (!server || !armedNow.server || armedNow.server === String(server))) disarmDownloadIntercept();
  const live = grantedUnion();
  for (const tabId of [...watchedTabs]) if (!live.has(tabId)) dropWatch(tabId);
  for (const tabId of [...dialogTabs.keys()]) if (!live.has(tabId)) dialogTabs.delete(tabId);
  saveGrants();
  broadcastGrants();
  scheduleHello(server || undefined);
  return panelState();
}

// A panel tick names a (server, tab) pair, so the write lands in that project's
// set only. The union still feeds the badge and the watches.
function setGrant(server, tabId, allow) {
  const sid = String(server || "");
  const id = Number(tabId);
  if (!sid || !Number.isInteger(id) || id <= 0) return false;
  if (allow) grantsFor(sid).add(id);
  else grantsFor(sid).delete(id);
  saveGrants();
  broadcastGrants();
  scheduleHello(sid);
  return true;
}

async function captureFromPanel(raw) {
  await getCaptureSettings(); // keep the sanitizer's defaults authoritative
  const next = applyCaptureSettings(raw);
  try {
    chrome.storage.local.set({ [K_CAPTURE]: next }, () => { void chrome.runtime.lastError; });
  } catch (e) { /* the in-memory settings still apply */ }
  broadcast({ type: "capture", settings: next });
  return panelState();
}

chrome.runtime.onMessage.addListener((msg, _sender, sendResponse) => {
  try {
    if (!msg || typeof msg !== "object") return false;
    if (msg.type === "repair") {
      repairHub();
      sendResponse({ type: "status", state: "connecting", detail: "via the ogcode app", version: EXT_VERSION });
      return true;
    }
    if (msg.type === "get-status") {
      sendResponse({ type: "status", state: status.state, detail: status.detail, version: EXT_VERSION });
      return true;
    }
    if (msg.type === "panel-state") {
      panelState().then(sendResponse, () => sendResponse({ type: "panel-state", state: status.state }));
      return true;
    }
    if (msg.type === "grant") {
      setGrant(msg.server, msg.tab, msg.allow === true);
      panelState().then(sendResponse, () => sendResponse({ type: "panel-state", state: status.state }));
      return true;
    }
    if (msg.type === "revoke-server") {
      revokeAllGrants(msg.server).then(sendResponse, () => sendResponse({ type: "panel-state", state: status.state }));
      return true;
    }
    if (msg.type === "revoke-all") {
      revokeAllGrants().then(sendResponse, () => sendResponse({ type: "panel-state", state: status.state }));
      return true;
    }
    if (msg.type === "capture") {
      captureFromPanel(msg.settings).then(sendResponse, () => sendResponse({ type: "panel-state", state: status.state }));
      return true;
    }
  } catch (e) {
    console.warn("[ogcode] panel message handling error:", asMsg(e));
  }
  return false;
});

// ---------------------------------------------------------------------------
// Startup: storage v2 migration, side panel, self-heal.
// ---------------------------------------------------------------------------
// The action-click fallback that opens the side panel. Idempotent, so it runs
// on EVERY worker start, not just after an install — a reset worker must not
// leave the toolbar icon without a working fallback.
function enablePanelFallback() {
  try {
    // Guarded: the Firefox build has no chrome.sidePanel (sidebar_action instead).
    if (!chrome.sidePanel || typeof chrome.sidePanel.setPanelBehavior !== "function") return;
    const p = chrome.sidePanel.setPanelBehavior({ openPanelOnActionClick: true });
    if (p && typeof p.catch === "function") p.catch(() => {});
  } catch (e) { /* older Chrome: set via toolbar context menu */ }
}

// Grants must NOT survive a browser restart: Chrome renumbers tab ids from
// low numbers on every start, so a persisted grant would let an arbitrary
// fresh tab inherit last session's allowlist tick and be driven without the
// user ever granting it. Cleared at browser start; mid-session worker
// restarts keep the grants (those ids still name the same live tabs), and a
// boot-time seed that resolves after the clear is voided by the flag below.
let grantsCleared = false;
populateGrantsOnBoot();
async function populateGrantsOnBoot() {
  let rows;
  try {
    rows = await storageGet([K_GRANTS].concat(V1_KEYS).concat([K_CAPTURE]));
  } catch (e) {
    rows = {};
  }
  // Storage v2: a v1 install paired ONE project with an origin + token and a
  // flat tab list. A flat grant names no project, so it cannot be mapped onto a
  // hub server: the v1 keys are removed and the grants are dropped once (the
  // user re-ticks). PROTOCOL.md records the migration.
  const legacy = V1_KEYS.some((k) => rows[k] !== undefined);
  grants = grantsCleared ? new Map() : parseGrants(rows[K_GRANTS]);
  if (legacy) {
    grants = new Map();
    await storageRemove(V1_KEYS);
    saveGrants();
  }
  await hydrateRecentOps();
  updateBadge();
  void getCaptureSettings(); // sanitize once; no write on boot
  void selfHealConnect();
}

enablePanelFallback(); // every SW start

chrome.runtime.onInstalled.addListener(() => {
  enablePanelFallback();
  void selfHealConnect();
});

chrome.runtime.onStartup.addListener(() => {
  grantsCleared = true; // a boot-time seed that lands after this is void
  grants = new Map();
  saveGrants();
  snapshots.clear();
  disarmDownloadIntercept(); // an armed interceptor must not outlive the grants it served
  // tabLocks deliberately NOT cleared: dropping queued lock tails would let
  // two ops hold one tab at once (mutual exclusion is the map's whole point).
  orphanTabs.clear();
  watchedTabs.clear();
  netRings.clear();
  consoleRings.clear();
  servers.clear();
  greeted.clear();
  broadcastServers();
  void selfHealConnect();
});
