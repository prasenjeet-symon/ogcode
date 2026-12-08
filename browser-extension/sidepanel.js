// ogweb — side panel logic.
//
// Owns: the hub status line, one card per project from the worker's `servers`
// map (chrome.storage.local: `hub` / `grants`), the per-project tab allowlist,
// the capture controls (`captureSettings`, global to the extension) and the
// recent-op log feed. background.js owns the state and the messages; this file
// only renders the `panel-state` reply and the broadcasts.
"use strict";

const K_HUB = "hub";
const K_GRANTS = "grants";
const K_CAPTURE = "captureSettings";
// The worker contract this panel renders. A worker that answers panel-state
// without it is an older build still running from a previous extension load:
// it reports the v1 direct connection, stores no hub and knows no servers.
const HUB_PROTOCOL = 2;

// Capture is OPT-IN: a debugger that stays attached between ops is the
// clearest automation signal there is, so the extension never arms one unless
// the user ticks the card.
const CAPTURE_DEFAULT = { enabled: false, max: 300, network: false, console: false };
const CAPTURE_MIN = 20;
const CAPTURE_MAX = 300;

const $dot = document.getElementById("dot");
const $statusText = document.getElementById("statusText");
const $hubLine = document.getElementById("hubLine");
const $projects = document.getElementById("projects");
const $projectsEmpty = document.getElementById("projectsEmpty");
const $projectCount = document.getElementById("projectCount");
const $repair = document.getElementById("repairBtn");
const $ver = document.getElementById("ver");
const $capEnabled = document.getElementById("capEnabled");
const $capMax = document.getElementById("capMax");
const $capNetwork = document.getElementById("capNetwork");
const $capConsole = document.getElementById("capConsole");
const $oplog = document.getElementById("oplog");
const $oplogEmpty = document.getElementById("oplogEmpty");
const $oplogCount = document.getElementById("oplogCount");

let workerStale = false; // the answering worker predates this panel: reload ogweb
let hub = null;        // {origin, port, mode} — the one hub this extension dials
let servers = [];      // [{server, project, dir, port, status, version}] from hub_state
let grants = new Map(); // serverId -> Set<tabId> the user allow-listed
let statusState = "disconnected";
let statusDetail = "";
let captureSettings = Object.assign({}, CAPTURE_DEFAULT);
let activeTabId = 0;
let opEntries = [];
let lastTabs = []; // open tabs from the last chrome.tabs.query, sorted
const openServers = new Set(); // project ids whose <details> is expanded
const EMPTY = new Set();

// Coalesce bursts of tab events: the cards are rebuilt from one tab snapshot.
const RENDER_TABS_DEBOUNCE_MS = 150;
let renderTabsTimer = null;

init();

function init() {
  $ver.textContent = chrome.runtime.getManifest().version;

  chrome.storage.local.get([K_HUB, K_GRANTS, K_CAPTURE], (rows) => {
    if (chrome.runtime.lastError) return;
    hub = normalizeHub(rows[K_HUB]);
    grants = toGrantMap(rows[K_GRANTS]);
    if (rows[K_CAPTURE]) applyCaptureSettings(rows[K_CAPTURE]);
    renderProjects();
  });

  // Everything the background worker holds: hub, projects, grants, capture, the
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
    if (resp.type === "panel-state" && Number(resp.protocol) !== HUB_PROTOCOL) {
      workerStale = true; // the panel is newer than the worker answering it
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
      case "servers":
        servers = Array.isArray(msg.servers) ? msg.servers.slice() : [];
        renderProjects();
        break;
      case "grants":
        grants = toGrantMap(msg.grants);
        renderProjects();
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
    if (changes[K_GRANTS]) {
      grants = toGrantMap(changes[K_GRANTS].newValue);
      renderProjects();
    }
    if (changes[K_HUB] && changes[K_HUB].newValue !== undefined) {
      hub = normalizeHub(changes[K_HUB].newValue);
      renderProjects();
    }
    if (changes[K_CAPTURE] && changes[K_CAPTURE].newValue !== undefined) {
      applyCaptureSettings(changes[K_CAPTURE].newValue);
    }
  });

  // live tab list
  chrome.tabs.onCreated.addListener(() => renderTabs());
  chrome.tabs.onRemoved.addListener(() => renderTabs());
  chrome.tabs.onUpdated.addListener((tabId, changeInfo) => {
    if (!changeInfo || changeInfo.url || changeInfo.title || changeInfo.status) renderTabs();
  });

  $repair.addEventListener("click", onRepairClick);
  for (const el of [$capEnabled, $capMax, $capNetwork, $capConsole]) {
    el.addEventListener("change", onCaptureChange);
  }
  renderOps();
  renderProjects();
  renderTabs();
}

// The worker stores the hub; the panel only reads it back for display.
function normalizeHub(raw) {
  if (!raw || typeof raw !== "object") return null;
  const origin = typeof raw.origin === "string" ? raw.origin : "";
  if (!origin) return null;
  let port = Number(raw.port);
  if (!Number.isInteger(port) || port <= 0) {
    const m = /:(\d+)(?:[/?#]|$)/.exec(origin);
    port = m ? Number(m[1]) : 0;
  }
  return { origin: origin, port: port, mode: typeof raw.mode === "string" ? raw.mode : "" };
}

function toGrantMap(raw) {
  const out = new Map();
  if (!raw || typeof raw !== "object" || Array.isArray(raw)) return out;
  for (const [server, ids] of Object.entries(raw)) {
    const set = toIdSet(ids);
    if (server && set.size) out.set(String(server), set);
  }
  return out;
}

function grantSet(serverId) {
  return grants.get(String(serverId || "")) || EMPTY;
}

// Forget the stored hub and let the ogcode app hand out the current port + key.
// Grants belong to project ids, so they survive on purpose.
function onRepairClick() {
  applyStatus("connecting", "via the ogcode app");
  sendMessage({ type: "repair" });
}

// ---------------------------------------------------------------------------
// Project cards: one per hub server, from hub_state
// ---------------------------------------------------------------------------
function renderProjects() {
  $projects.textContent = "";
  for (const info of servers) $projects.appendChild(projectCard(info));
  updateHubLine();
}

function updateHubLine() {
  if (workerStale) {
    $hubLine.textContent = "an older worker is answering — reload ogweb";
    return;
  }
  const n = servers.length;
  $hubLine.textContent = hub
    ? "hub " + (hub.port || "—") + " · " + n + (n === 1 ? " project" : " projects")
    : "hub unavailable";
  if ($projectCount) $projectCount.textContent = n ? String(n) : "";
  $projectsEmpty.hidden = n > 0;
}

function projectCard(info) {
  const details = document.createElement("details");
  details.className = "project";
  details.dataset.server = info.server;
  details.open = openServers.has(info.server);
  details.addEventListener("toggle", () => {
    if (details.open) openServers.add(info.server);
    else openServers.delete(info.server);
  });

  const summary = document.createElement("summary");
  summary.className = "project-head";
  const name = document.createElement("span");
  name.className = "project-name";
  name.textContent = info.project || info.server;
  const dir = document.createElement("span");
  dir.className = "project-dir";
  dir.textContent = info.dir || "";
  dir.title = info.dir || "";
  const state = document.createElement("span");
  state.className = "project-state state-" + (info.status === "connected" ? "connected" : "stopped");
  state.textContent = info.status === "connected" ? "connected" : "stopped";
  summary.appendChild(name);
  summary.appendChild(dir);
  summary.appendChild(state);

  const body = document.createElement("div");
  body.className = "project-body";
  const meta = document.createElement("p");
  meta.className = "project-meta";
  meta.textContent = "protocol 1 · " + (info.version ? "v" + info.version : "no hello yet");
  body.appendChild(meta);

  const list = document.createElement("ul");
  list.className = "tab-list";
  for (const tab of lastTabs) list.appendChild(tabRow(info.server, tab));
  body.appendChild(list);
  if (lastTabs.length === 0) {
    const none = document.createElement("p");
    none.className = "hint";
    none.textContent = "No tabs open.";
    body.appendChild(none);
  }

  const revoke = document.createElement("button");
  revoke.type = "button";
  revoke.className = "ghost small revoke-server";
  revoke.textContent = "Revoke all";
  revoke.disabled = grantSet(info.server).size === 0;
  revoke.addEventListener("click", () => {
    sendMessage({ type: "revoke-server", server: info.server }, (resp) => {
      if (resp) applyPanelState(resp);
    });
  });
  body.appendChild(revoke);

  details.appendChild(summary);
  details.appendChild(body);
  return details;
}

function tabRow(serverId, tab) {
  const li = document.createElement("li");
  li.dataset.tabId = String(tab.id);
  li.dataset.server = serverId;

  const check = document.createElement("label");
  check.className = "check";
  const box = document.createElement("input");
  box.type = "checkbox";
  box.checked = grantSet(serverId).has(tab.id);
  box.title = "Allow this project to view and drive this tab";
  box.addEventListener("change", () => onGrantToggle(serverId, tab.id, box.checked));
  check.appendChild(box);
  check.appendChild(document.createTextNode(" allow"));

  const meta = document.createElement("div");
  meta.className = "meta";
  const title = document.createElement("div");
  title.className = "title";
  title.textContent = tab.title || tab.url || "(untitled)";
  title.title = title.textContent;
  const url = document.createElement("div");
  url.className = "url";
  url.textContent = tab.url || "";
  url.title = url.textContent;
  meta.appendChild(title);
  meta.appendChild(url);

  const driving = document.createElement("span");
  driving.className = "driving";
  driving.textContent = "driving";
  driving.hidden = tab.id !== activeTabId;

  const granted = box.checked;
  let cls = granted ? "granted" : "";
  if (tab.id === activeTabId) cls += (cls ? " " : "") + "in-use";
  li.className = cls;

  li.appendChild(check);
  li.appendChild(meta);
  li.appendChild(driving);
  return li;
}

function onGrantToggle(serverId, tabId, allow) {
  let set = grants.get(serverId);
  if (!set) { set = new Set(); grants.set(serverId, set); }
  if (allow) set.add(tabId);
  else set.delete(tabId);
  renderProjects(); // the tick lands now; the background persists + broadcasts
  sendMessage({ type: "grant", server: serverId, tab: tabId, allow: allow });
}

function setActiveTab(tabId) {
  const n = Number(tabId);
  activeTabId = Number.isInteger(n) && n > 0 ? n : 0;
  renderProjects();
}

// ---------------------------------------------------------------------------
// Tab snapshot: every open tab, shown inside each project's card
// ---------------------------------------------------------------------------
function renderTabs() {
  if (renderTabsTimer) clearTimeout(renderTabsTimer);
  renderTabsTimer = setTimeout(() => {
    renderTabsTimer = null;
    chrome.tabs.query({}, (tabs) => {
      if (chrome.runtime.lastError) return;
      lastTabs = (tabs || [])
        .filter((t) => typeof t.id === "number")
        .sort((a, b) => (a.windowId - b.windowId) || (a.index - b.index));
      renderProjects();
    });
  }, RENDER_TABS_DEBOUNCE_MS);
}

// ---------------------------------------------------------------------------
// Capture controls (settings are global to the extension)
// ---------------------------------------------------------------------------
function normalizeCapture(raw) {
  const o = raw && typeof raw === "object" ? raw : {};
  const max = Number(o.max);
  return {
    enabled: o.enabled === true,
    max: Number.isFinite(max) ? Math.min(CAPTURE_MAX, Math.max(CAPTURE_MIN, Math.round(max))) : CAPTURE_DEFAULT.max,
    network: o.network === true,
    console: o.console === true,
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
// Op log: newest first, `time · op · project · tab · ok/fail · ms` + the error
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
      + (entry.project || entry.server || "?") + " · "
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
  if (resp.hub !== undefined) hub = normalizeHub(resp.hub);
  if (!hub && Number(resp.hubPort) > 0) {
    hub = normalizeHub({ origin: "http://127.0.0.1:" + Number(resp.hubPort), port: Number(resp.hubPort) });
  }
  if (Array.isArray(resp.servers)) servers = resp.servers.slice();
  if (resp.grants) grants = toGrantMap(resp.grants);
  if (resp.capture) applyCaptureSettings(resp.capture);
  if (resp.activeTabId !== undefined) {
    const n = Number(resp.activeTabId);
    activeTabId = Number.isInteger(n) && n > 0 ? n : 0;
  }
  if (Array.isArray(resp.ops)) setOps(resp.ops);
  renderProjects();
}

function staleWorkerText() {
  return "ogweb is running an older build — reload it in chrome://extensions";
}

function applyStatus(state, detail) {
  statusState = String(state || "disconnected");
  statusDetail = String(detail || "");
  let text;
  if (workerStale) {
    // The worker's own state describes a v1 direct pairing, not the hub this
    // panel renders; calling that "connected" here would be a lie.
    $dot.className = "state-reconnecting";
    text = staleWorkerText();
  } else {
    $dot.className = "state-" + statusState;
    switch (statusState) {
      case "connected": text = "Hub connected"; break;
      case "connecting": text = "Connecting…" + (statusDetail ? " (" + statusDetail + ")" : ""); break;
      case "reconnecting": text = "Hub unreachable" + (statusDetail ? " — " + statusDetail : ""); break;
      case "unconfigured": text = "No ogcode app found" + (statusDetail ? " — " + statusDetail : ""); break;
      case "error": text = "Error: " + (statusDetail || "unknown"); break;
      default: text = "Disconnected"; break;
    }
  }
  $statusText.textContent = text;
  $statusText.title = text;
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
