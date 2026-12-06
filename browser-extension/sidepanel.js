// ogweb — side panel logic.
//
// Owns: pairing inputs (persisted to chrome.storage.local as serverOrigin /
// pairToken), the connect/disconnect button (talks to background.js over
// runtime messages), the live status line, the per-tab allowlist (persisted as
// grantedTabs: [tabId, ...]), the capture controls (captureSettings) and the
// recent-op log feed. background.js owns the state and the messages; this file
// only renders the `panel-state` reply and the §9 broadcasts.
"use strict";

const K_ORIGIN = "serverOrigin";
const K_TOKEN = "pairToken";
const K_GRANTED = "grantedTabs";
const K_PAIR_MODE = "pairMode";
const K_CAPTURE = "captureSettings";

const CAPTURE_DEFAULT = { enabled: true, max: 300, network: true, console: true };
const CAPTURE_MIN = 20;
const CAPTURE_MAX = 300;

const $origin = document.getElementById("origin");
const $token = document.getElementById("token");
const $connect = document.getElementById("connectBtn");
const $dot = document.getElementById("dot");
const $statusText = document.getElementById("statusText");
const $tabs = document.getElementById("tabs");
const $tabsEmpty = document.getElementById("tabsEmpty");
const $search = document.getElementById("search");
const $revokeAll = document.getElementById("revokeAll");
const $ver = document.getElementById("ver");
const $repair = document.getElementById("repairBtn");
const $capEnabled = document.getElementById("capEnabled");
const $capMax = document.getElementById("capMax");
const $capNetwork = document.getElementById("capNetwork");
const $capConsole = document.getElementById("capConsole");
const $oplog = document.getElementById("oplog");
const $oplogEmpty = document.getElementById("oplogEmpty");
const $oplogCount = document.getElementById("oplogCount");

let granted = new Set();
let statusState = "disconnected";
let statusDetail = "";
let captureSettings = Object.assign({}, CAPTURE_DEFAULT);
let activeTabId = 0;
let opEntries = [];
let lastTabs = []; // open tabs from the last chrome.tabs.query, sorted
let searchText = "";

const CONNECTING_STATES = new Set(["connected", "connecting", "reconnecting"]);

// Keyed rows: a tabs event updates these in place instead of rebuilding every
// row; the debounce coalesces bursts of events from the same tabs update.
const RENDER_TABS_DEBOUNCE_MS = 150; // coalesce tabs-event rebuilds (see renderTabs)
let renderTabsTimer = null;
const tabRows = new Map(); // tabId -> {li, box, title, url, driving}
const groupHeaders = new Map(); // windowId -> li

init();

function init() {
  $ver.textContent = chrome.runtime.getManifest().version;

  chrome.storage.local.get([K_ORIGIN, K_TOKEN, K_GRANTED, K_CAPTURE], (rows) => {
    if (chrome.runtime.lastError) return;
    if (rows[K_ORIGIN]) $origin.value = String(rows[K_ORIGIN]);
    if (rows[K_TOKEN]) $token.value = String(rows[K_TOKEN]);
    granted = toIdSet(rows[K_GRANTED]);
    if (rows[K_CAPTURE]) applyCaptureSettings(rows[K_CAPTURE]);
    updateRevokeAll();
    renderTabs();
  });

  // Everything the background worker holds: status, grants, capture, the
  // driving tab and the recent-op log, in one round trip.
  sendMessage({ type: "panel-state" }, (resp) => {
    if (chrome.runtime.lastError || !resp) {
      // Older worker without panel-state: fall back to the status reply.
      sendMessage({ type: "get-status" }, (s) => {
        if (chrome.runtime.lastError || !s) return;
        applyStatus(s.state, s.detail);
      });
      return;
    }
    applyPanelState(resp);
  });

  chrome.runtime.onMessage.addListener((msg) => {
    if (!msg || typeof msg !== "object") return false;
    switch (msg.type) {
      case "status":
      case "state":
        if (msg.state) applyStatus(msg.state, msg.detail);
        break;
      case "grants":
        granted = toIdSet(msg.granted);
        paintTabs();
        break;
      case "active":
        setActiveTab(msg.tabId);
        break;
      case "oplog":
        addOp(msg.entry);
        break;
      case "capture":
        applyCaptureSettings(msg.settings);
        break;
    }
    // tabs events come straight from the chrome.tabs listeners below
    return false;
  });

  chrome.storage.onChanged.addListener((changes, area) => {
    if (area !== "local") return;
    if (changes[K_GRANTED]) {
      granted = toIdSet(changes[K_GRANTED].newValue);
      paintTabs();
    }
    if (changes[K_CAPTURE] && changes[K_CAPTURE].newValue !== undefined) {
      applyCaptureSettings(changes[K_CAPTURE].newValue);
    }
    // The background worker can pair by itself (native host, or a refreshed
    // token): keep the fields showing what is actually stored.
    if (changes[K_ORIGIN] && changes[K_ORIGIN].newValue !== undefined) {
      $origin.value = String(changes[K_ORIGIN].newValue || "");
    }
    if (changes[K_TOKEN] && changes[K_TOKEN].newValue !== undefined) {
      $token.value = String(changes[K_TOKEN].newValue || "");
    }
  });

  // live tab list
  chrome.tabs.onCreated.addListener(() => renderTabs());
  chrome.tabs.onRemoved.addListener(() => renderTabs());
  chrome.tabs.onUpdated.addListener((tabId, changeInfo) => {
    if (!changeInfo || changeInfo.url || changeInfo.title || changeInfo.status) renderTabs();
  });

  $search.addEventListener("input", () => {
    searchText = String($search.value || "").trim().toLowerCase();
    renderTabs();
  });
  $revokeAll.addEventListener("click", onRevokeAllClick);
  $connect.addEventListener("click", onConnectClick);
  $repair.addEventListener("click", onRepairClick);
  for (const el of [$capEnabled, $capMax, $capNetwork, $capConsole]) {
    el.addEventListener("change", onCaptureChange);
  }
  updateRevokeAll();
  renderOps();
  renderTabs();
}

// A pasted pair URL — the ws://…/api/browser/bridge?token=… the server hands
// out — fills the token too. A bare origin may be http(s):// or ws(s):// and
// is stored as the http(s) form the background worker dials from.
function normalizePair(rawOrigin, rawToken) {
  const m = /^(wss?|https?):\/\/([^/?#]+)[^?#]*(?:\?([^#]*))?/i.exec(String(rawOrigin || "").trim());
  if (!m) return null;
  let token = String(rawToken || "").trim();
  if (m[3]) {
    for (const part of m[3].split("&")) {
      const eq = part.indexOf("=");
      if (eq <= 0) continue;
      try {
        if (decodeURIComponent(part.slice(0, eq)) === "token") {
          token = decodeURIComponent(part.slice(eq + 1));
        }
      } catch (e) { /* malformed escape: keep the typed token */ }
    }
  }
  const scheme = m[1].toLowerCase();
  const origin = (scheme === "https" || scheme === "wss" ? "https://" : "http://") + m[2];
  return { origin: origin, token: token };
}

function onConnectClick() {
  if (CONNECTING_STATES.has(statusState)) {
    chrome.storage.local.set({ bgConnected: false }, () => {
      void chrome.runtime.lastError;
      sendMessage({ type: "disconnect" });
    });
    applyStatus("disconnected", "");
    return;
  }
  const pair = normalizePair($origin.value, $token.value);
  if (!pair) {
    applyStatus("error", "origin must start with http://, https://, ws:// or wss://");
    return;
  }
  if (!pair.token) {
    applyStatus("error", "pair token is required");
    return;
  }
  $origin.value = pair.origin;
  $token.value = pair.token;
  applyStatus("connecting", pair.origin);
  chrome.storage.local.set({
    [K_ORIGIN]: pair.origin,
    [K_TOKEN]: pair.token,
    [K_PAIR_MODE]: "manual",
    bgConnected: true,
  }, () => {
    void chrome.runtime.lastError;
    sendMessage({ type: "connect" });
  });
}

// Forget the stored pair and let the ogcode app hand out a fresh one. Grants
// (which tabs ogcode may drive) survive on purpose — only the credentials are
// replaced.
function onRepairClick() {
  $origin.value = "";
  $token.value = "";
  applyStatus("connecting", "via the ogcode app");
  sendMessage({ type: "repair" });
}

// ---------------------------------------------------------------------------
// Tab list: search filter + window grouping + keyed rows
// ---------------------------------------------------------------------------
function renderTabs() {
  if (renderTabsTimer) clearTimeout(renderTabsTimer);
  renderTabsTimer = setTimeout(() => {
    renderTabsTimer = null;
    renderTabsNow();
  }, RENDER_TABS_DEBOUNCE_MS);
}

function renderTabsNow() {
  chrome.tabs.query({}, (tabs) => {
    if (chrome.runtime.lastError) return;
    lastTabs = (tabs || [])
      .filter((t) => typeof t.id === "number")
      .sort((a, b) => (a.windowId - b.windowId) || (a.index - b.index));
    paintTabs();
  });
}

// Repaint from `lastTabs` without another query: reuses every row element,
// updating text and classes in place.
function paintTabs() {
  const groups = new Map(); // windowId -> {rows: [], visible: 0}
  const alive = new Set();

  for (const tab of lastTabs) {
    alive.add(tab.id);
    const row = ensureRow(tab);
    updateRow(row, tab);
    const haystack = (String(tab.title || "") + " " + String(tab.url || "")).toLowerCase();
    row.li.hidden = searchText !== "" && haystack.indexOf(searchText) === -1;
    if (!groups.has(tab.windowId)) groups.set(tab.windowId, { rows: [], visible: 0 });
    const group = groups.get(tab.windowId);
    group.rows.push(row);
    if (!row.li.hidden) group.visible++;
  }

  // Drop rows for tabs that closed, and headers for empty windows.
  for (const id of [...tabRows.keys()]) {
    if (alive.has(id)) continue;
    const row = tabRows.get(id);
    if (row) row.li.remove();
    tabRows.delete(id);
  }
  for (const wid of [...groupHeaders.keys()]) {
    if (groups.has(wid)) continue;
    groupHeaders.get(wid).remove();
    groupHeaders.delete(wid);
  }

  // Re-append the (reused) rows in window/index order.
  $tabs.textContent = "";
  let shown = 0;
  for (const [wid, group] of groups) {
    const header = groupHeader(wid, group.visible);
    header.hidden = group.visible === 0;
    $tabs.appendChild(header);
    for (const row of group.rows) $tabs.appendChild(row.li);
    shown += group.visible;
  }
  $tabsEmpty.hidden = shown > 0;
  updateRevokeAll();
}

function groupHeader(windowId, count) {
  let li = groupHeaders.get(windowId);
  if (!li) {
    li = document.createElement("li");
    li.className = "group";
    li.dataset.windowId = String(windowId);
    groupHeaders.set(windowId, li);
  }
  li.textContent = "Window " + windowId + " · " + count + (count === 1 ? " tab" : " tabs");
  return li;
}

function ensureRow(tab) {
  let row = tabRows.get(tab.id);
  if (row) return row;

  const li = document.createElement("li");
  li.dataset.tabId = String(tab.id);

  const check = document.createElement("label");
  check.className = "check";
  const box = document.createElement("input");
  box.type = "checkbox";
  box.title = "Allow ogcode to view and drive this tab";
  box.addEventListener("change", () => onGrantToggle(tab.id, box.checked));
  check.appendChild(box);
  check.appendChild(document.createTextNode(" allow"));

  const meta = document.createElement("div");
  meta.className = "meta";
  const title = document.createElement("div");
  title.className = "title";
  const url = document.createElement("div");
  url.className = "url";
  meta.appendChild(title);
  meta.appendChild(url);

  const driving = document.createElement("span");
  driving.className = "driving";
  driving.textContent = "driving";
  driving.hidden = true;

  li.appendChild(check);
  li.appendChild(meta);
  li.appendChild(driving);

  row = { li: li, box: box, title: title, url: url, driving: driving };
  tabRows.set(tab.id, row);
  return row;
}

function updateRow(row, tab) {
  const isGranted = granted.has(tab.id);
  const inUse = tab.id === activeTabId;
  row.box.checked = isGranted;
  row.title.textContent = tab.title || tab.url || "(untitled)";
  row.title.title = row.title.textContent;
  row.url.textContent = tab.url || "";
  row.url.title = row.url.textContent;
  row.driving.hidden = !inUse;
  let cls = "";
  if (isGranted) cls = "granted";
  if (inUse) cls += (cls ? " " : "") + "in-use";
  row.li.className = cls;
}

function onGrantToggle(tabId, allow) {
  if (allow) granted.add(tabId);
  else granted.delete(tabId);
  chrome.storage.local.set({ [K_GRANTED]: [...granted].sort((a, b) => a - b) }, () => {
    void chrome.runtime.lastError;
    paintTabs();
  });
}

function onRevokeAllClick() {
  if (granted.size === 0) return;
  granted = new Set();
  paintTabs();
  sendMessage({ type: "revoke-all" }, (resp) => {
    if (chrome.runtime.lastError || !resp) return;
    applyPanelState(resp);
  });
}

function updateRevokeAll() {
  $revokeAll.disabled = granted.size === 0;
}

function setActiveTab(tabId) {
  const n = Number(tabId);
  activeTabId = Number.isInteger(n) && n > 0 ? n : 0;
  paintTabs();
}

// ---------------------------------------------------------------------------
// Capture controls (§6 / §9)
// ---------------------------------------------------------------------------
function normalizeCapture(raw) {
  const o = raw && typeof raw === "object" ? raw : {};
  const max = Number(o.max);
  return {
    enabled: o.enabled !== false,
    max: Number.isFinite(max) ? Math.min(CAPTURE_MAX, Math.max(CAPTURE_MIN, Math.round(max))) : CAPTURE_DEFAULT.max,
    network: o.network !== false,
    console: o.console !== false,
  };
}

function applyCaptureSettings(raw) {
  captureSettings = normalizeCapture(raw);
  $capEnabled.checked = captureSettings.enabled;
  $capMax.value = String(captureSettings.max);
  $capNetwork.checked = captureSettings.network;
  $capConsole.checked = captureSettings.console;
}

function onCaptureChange() {
  captureSettings = normalizeCapture({
    enabled: $capEnabled.checked,
    max: $capMax.value,
    network: $capNetwork.checked,
    console: $capConsole.checked,
  });
  // Reflect the clamp back into the number input.
  $capMax.value = String(captureSettings.max);
  sendMessage({ type: "capture", settings: captureSettings });
}

// ---------------------------------------------------------------------------
// Op log: newest first, `time · op · tab · ok/fail · ms` + the error text
// ---------------------------------------------------------------------------
function setOps(list) {
  opEntries = Array.isArray(list) ? list.slice(0, 50) : [];
  renderOps();
}

function addOp(entry) {
  if (!entry || typeof entry !== "object") return;
  opEntries.unshift(entry);
  if (opEntries.length > 50) opEntries.length = 50;
  renderOps();
}

function renderOps() {
  $oplog.textContent = "";
  if ($oplogCount) $oplogCount.textContent = opEntries.length ? String(opEntries.length) : "";
  for (const entry of opEntries) {
    const li = document.createElement("li");
    const ok = entry.ok !== false;
    li.className = ok ? "ok" : "fail";
    const at = Number(entry.at);
    const when = new Date(Number.isFinite(at) && at > 0 ? at : Date.now());
    li.appendChild(document.createTextNode(clockText(when) + " · " + (entry.op || "?") + " · "
      + (entry.tabId ? "tab " + entry.tabId : "—") + " · " + (ok ? "ok" : "fail") + " · "
      + Math.max(0, Math.round(Number(entry.ms) || 0)) + " ms"));
    if (entry.error) {
      const err = document.createElement("div");
      err.className = "error";
      err.textContent = String(entry.error);
      li.appendChild(err);
    }
    $oplog.appendChild(li);
  }
  if ($oplogEmpty) $oplogEmpty.hidden = opEntries.length > 0;
}

function clockText(d) {
  const p = (n) => (n < 10 ? "0" + n : String(n));
  return p(d.getHours()) + ":" + p(d.getMinutes()) + ":" + p(d.getSeconds());
}

// ---------------------------------------------------------------------------
// Status + panel state
// ---------------------------------------------------------------------------
function applyPanelState(resp) {
  if (!resp || typeof resp !== "object") return;
  if (resp.state) applyStatus(resp.state, resp.detail);
  if (Array.isArray(resp.granted)) {
    granted = toIdSet(resp.granted);
    updateRevokeAll();
  }
  if (resp.capture) applyCaptureSettings(resp.capture);
  if (resp.activeTabId !== undefined) {
    const n = Number(resp.activeTabId);
    activeTabId = Number.isInteger(n) && n > 0 ? n : 0;
  }
  if (Array.isArray(resp.ops)) setOps(resp.ops);
  paintTabs();
}

function applyStatus(state, detail) {
  statusState = String(state || "disconnected");
  statusDetail = String(detail || "");
  $dot.className = "state-" + statusState;
  let text;
  switch (statusState) {
    case "connected": text = "Connected" + (statusDetail ? " — " + statusDetail : ""); break;
    case "connecting": text = "Connecting…" + (statusDetail ? " (" + statusDetail + ")" : ""); break;
    case "reconnecting": text = "Reconnecting" + (statusDetail ? " — " + statusDetail : ""); break;
    case "unconfigured": text = "Enter server origin + pair token" + (statusDetail ? " — " + statusDetail : ""); break;
    case "error": text = "Error: " + (statusDetail || "unknown"); break;
    default: text = "Disconnected"; break;
  }
  $statusText.textContent = text;
  $statusText.title = text;
  $connect.textContent = CONNECTING_STATES.has(statusState) ? "Disconnect" : "Connect";
}

function sendMessage(msg, cb) {
  try {
    chrome.runtime.sendMessage(msg, (resp) => {
      void chrome.runtime.lastError;
      if (cb) cb(resp);
    });
  } catch (e) {
    // background worker may be asleep; it will pick settings up on wake
    if (cb) cb(undefined);
  }
}

function toIdSet(raw) {
  const s = new Set();
  if (Array.isArray(raw)) {
    for (const v of raw) {
      const n = Number(v);
      if (Number.isInteger(n) && n > 0) s.add(n);
    }
  }
  return s;
}
