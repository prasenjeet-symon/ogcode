#!/usr/bin/env node
// Pin harness for the side panel (vanilla JS, no framework — run with:
// node sidepanel.test.js).
//
// sidepanel.js loads in a vm context with a minimal DOM + chrome.* stub. The
// pinned contract (hub protocol v2): the panel shows "hub <port> · N projects",
// one expandable card per project driven by the worker's `servers` (hub_state),
// per-server tab ticks that never write storage directly (they message the
// background with {server, tab}), a per-project Revoke all, the global capture
// card, the op log with the asking project in each row, and Re-pair.
"use strict";

const fs = require("fs");
const path = require("path");
const vm = require("vm");

const SOURCE = fs.readFileSync(path.join(__dirname, "sidepanel.js"), "utf8");
const MANIFEST_VERSION = JSON.parse(fs.readFileSync(path.join(__dirname, "manifest.json"), "utf8")).version;

let checks = 0;
let failures = 0;

function check(label, cond, actual) {
  checks++;
  if (cond) {
    console.log("ok   - " + label);
  } else {
    failures++;
    console.log("FAIL - " + label + (actual !== undefined ? "   got: " + JSON.stringify(actual) : ""));
  }
}

function deepEqual(a, b) {
  try { return JSON.stringify(a) === JSON.stringify(b); } catch (e) { return false; }
}

// A DOM node good enough for sidepanel.js: children, textContent, dataset,
// form-control fields, listeners and remove(). classList is not used by the
// panel (it sets className directly), so tests read className.
function element(tag) {
  const el = {
    tagName: tag || "div",
    value: "",
    checked: false,
    disabled: false,
    hidden: false,
    open: false,
    title: "",
    className: "",
    dataset: {},
    listeners: {},
    children: [],
    parentNode: null,
    _text: "",
    addEventListener(type, fn) { this.listeners[type] = fn; },
    appendChild(child) {
      if (child.parentNode) child.parentNode.removeChild(child);
      child.parentNode = this;
      this.children.push(child);
      this._text = "";
      return child;
    },
    removeChild(child) {
      const i = this.children.indexOf(child);
      if (i >= 0) this.children.splice(i, 1);
      child.parentNode = null;
      return child;
    },
    remove() { if (this.parentNode) this.parentNode.removeChild(this); },
  };
  Object.defineProperty(el, "textContent", {
    get() { return this._text; },
    set(v) {
      this._text = String(v);
      for (const c of this.children) c.parentNode = null;
      this.children.length = 0;
    },
  });
  return el;
}

// Concatenate the text of a subtree (text-node stubs carry `.text`).
function textOf(node) {
  if (!node) return "";
  if (typeof node.text === "string") return node.text;
  let out = node._text || "";
  for (const child of node.children || []) out += textOf(child);
  return out;
}

const PANEL_IDS = [
  "dot", "statusText", "hubLine", "projects", "projectsEmpty", "projectCount", "repairBtn", "ver",
  "capEnabled", "capMax", "capNetwork", "capConsole",
  "oplog", "oplogEmpty", "oplogCount",
];

function makeWorld(storage, opts) {
  opts = opts || {};
  const els = {};
  for (const id of PANEL_IDS) els[id] = element();
  const world = {
    els: els,
    storage: Object.assign({}, storage || {}),
    sessionStorage: {},
    storageSetCalls: [],
    messages: [],
    replies: opts.replies || {},
    tabsList: (opts.tabs || []).slice(),
    storageChangedHandlers: [],
    runtimeHandlers: [],
  };
  const chrome = {
    runtime: {
      lastError: undefined,
      getManifest() { return { version: MANIFEST_VERSION }; },
      sendMessage(msg, cb) {
        world.messages.push(msg);
        if (!cb) return;
        const r = world.replies[msg.type];
        if (typeof r === "function") cb(r(msg));
        else if (r !== undefined) cb(JSON.parse(JSON.stringify(r)));
        else cb({ state: "disconnected", detail: "" });
      },
      onMessage: { addListener(fn) { world.runtimeHandlers.push(fn); } },
    },
    storage: {
      local: {
        get(keys, cb) {
          const out = {};
          for (const k of keys || []) out[k] = world.storage[k];
          cb(out);
        },
        set(obj, cb) {
          world.storageSetCalls.push(Object.assign({}, obj));
          Object.assign(world.storage, obj);
          if (cb) cb();
        },
        remove(keys, cb) {
          for (const k of [].concat(keys)) delete world.storage[k];
          if (cb) cb();
        },
      },
      session: {
        get(keys, cb) {
          const out = {};
          for (const k of keys || []) out[k] = world.sessionStorage[k];
          cb(out);
        },
        set(obj, cb) {
          Object.assign(world.sessionStorage, obj);
          if (cb) cb();
        },
        remove(keys, cb) {
          for (const k of [].concat(keys)) delete world.sessionStorage[k];
          if (cb) cb();
        },
      },
      onChanged: { addListener(fn) { world.storageChangedHandlers.push(fn); } },
    },
    tabs: {
      query(q, cb) { cb(world.tabsList.slice()); },
      onCreated: { addListener() {} },
      onRemoved: { addListener() {} },
      onUpdated: { addListener() {} },
      onReplaced: { addListener() {} },
    },
  };
  const sandbox = {
    chrome: chrome,
    document: {
      getElementById(id) { return els[id] || null; },
      createElement(tag) { return element(tag); },
      createTextNode(text) { return { text: text }; },
    },
    setTimeout(fn) { fn(); return 0; },
    clearTimeout() {},
  };
  world.context = vm.createContext(sandbox);
  vm.runInContext(SOURCE, world.context, { filename: "sidepanel.js" });
  world.repair = () => els.repairBtn.listeners.click();
  world.broadcast = (msg) => {
    for (const fn of world.runtimeHandlers) fn(msg, {}, () => {});
  };
  world.card = (server) => els.projects.children.find((c) => c.dataset && c.dataset.server === server) || null;
  world.cardBody = (server) => {
    const card = world.card(server);
    return card ? card.children.find((c) => c.className === "project-body") : null;
  };
  world.rowFor = (server, tabId) => {
    const body = world.cardBody(server);
    if (!body) return null;
    const list = body.children.find((c) => c.className === "tab-list");
    return list ? list.children.find((li) => li.dataset && li.dataset.tabId === String(tabId)) || null : null;
  };
  world.checkbox = (server, tabId) => {
    const row = world.rowFor(server, tabId);
    return row ? row.children.find((c) => c.className === "check").children[0] : null;
  };
  world.revokeOf = (server) => {
    const body = world.cardBody(server);
    return body ? body.children.find((c) => String(c.className).indexOf("revoke-server") !== -1) : null;
  };
  world.tick = (server, tabId) => {
    const box = world.checkbox(server, tabId);
    box.checked = !box.checked; // a real checkbox flips before the change event
    box.listeners.change();
  };
  return world;
}

const TABS = [
  { id: 1, windowId: 1, index: 0, title: "Alpha docs", url: "https://a.example/docs" },
  { id: 2, windowId: 1, index: 1, title: "Beta app", url: "https://b.example/" },
  { id: 3, windowId: 2, index: 0, title: "Gamma", url: "https://c.example/" },
];

const HUB = { origin: "http://127.0.0.1:7800", key: "k", mode: "native" };

const SERVERS = [
  { server: "srvA", project: "alpha", dir: "/work/alpha", port: 9595, status: "connected", version: "2.0.0" },
  { server: "srvB", project: "beta", dir: "/work/beta", port: 9596, status: "stopped", version: "" },
];

function panelState(extra) {
  return Object.assign({
    type: "panel-state", state: "connected", detail: "hub 127.0.0.1:7800",
    version: MANIFEST_VERSION, protocol: 2,
    hub: { origin: HUB.origin, port: 7800, mode: "native" },
    hubPort: 7800, hubVersion: "9.9.9",
    servers: SERVERS,
    grants: { srvA: [1] },
    capture: { enabled: true, max: 300, network: true, console: true },
    activeTabId: 0, ops: [],
  }, extra || {});
}

function main() {
  // ---- A pre-v2 worker behind the new panel -------------------------------
  // Chrome keeps the old service worker until the extension is reloaded, while
  // the panel document is read fresh from disk. Such a worker answers
  // panel-state without the hub contract; the panel says so instead of
  // rendering "Hub connected" over an empty hub.
  {
    const old = panelState({ protocol: 1, hub: null, servers: [], grants: {}, detail: "http://localhost:57332" });
    const w = makeWorld({}, { tabs: TABS, replies: { "panel-state": old } });
    check("stale worker: the status line asks for a reload",
      w.els.statusText.textContent.indexOf("older build") !== -1, w.els.statusText.textContent);
    check("stale worker: the dot is not the green connected dot",
      w.els.dot.className === "state-reconnecting", w.els.dot.className);
    check("stale worker: the hub line asks for a reload",
      w.els.hubLine.textContent.indexOf("reload") !== -1, w.els.hubLine.textContent);
    check("stale worker: no project cards are invented",
      w.els.projects.children.length === 0, w.els.projects.children.length);
  }

  // ---- Hub status + project cards from panel-state (hub_state render) ----
  {
    const w = makeWorld({ hub: HUB }, { tabs: TABS, replies: { "panel-state": panelState() } });
    check("hub: the status line reads connected", w.els.statusText.textContent === "Hub connected",
      w.els.statusText.textContent);
    check("hub: the hub line names its port and project count",
      w.els.hubLine.textContent === "hub 7800 · 2 projects", w.els.hubLine.textContent);
    check("hub: one expandable card per project",
      w.els.projects.children.length === 2
      && w.card("srvA") && w.card("srvB")
      && w.card("srvA").tagName === "details", w.els.projects.children.map((c) => c.dataset && c.dataset.server));
    check("hub: a card shows the project name and directory",
      textOf(w.card("srvA")).indexOf("alpha") !== -1
      && textOf(w.card("srvA")).indexOf("/work/alpha") !== -1, textOf(w.card("srvA")));
    check("hub: connected and stopped projects are labelled",
      textOf(w.card("srvA")).indexOf("connected") !== -1
      && textOf(w.card("srvB")).indexOf("stopped") !== -1,
      [textOf(w.card("srvA")), textOf(w.card("srvB"))]);
    check("hub: a greeted project shows its extension version",
      textOf(w.card("srvA")).indexOf("v2.0.0") !== -1
      && textOf(w.card("srvB")).indexOf("no hello yet") !== -1,
      [textOf(w.cardBody("srvA")), textOf(w.cardBody("srvB"))]);
    check("hub: the project count is shown", w.els.projectCount.textContent === "2", w.els.projectCount.textContent);
    check("hub: the empty hint is hidden", w.els.projectsEmpty.hidden === true);
    check("hub: no origin/token form and no scan button remain",
      !w.els.origin && !w.els.token && !w.els.connectBtn && !w.els.search && !w.els.revokeAll);
    check("hub: the footer names the extension version and hub protocol",
      w.els.ver.textContent === MANIFEST_VERSION, w.els.ver.textContent);
  }

  // ---- Per-server ticks: each project's card is its own allowlist --------
  {
    const w = makeWorld({ hub: HUB }, {
      tabs: TABS,
      replies: { "panel-state": panelState({ grants: { srvA: [1] } }) },
    });
    check("grants: srvA's card ticks its own grant and nothing else",
      w.checkbox("srvA", 1).checked === true && w.checkbox("srvA", 2).checked === false);
    check("grants: srvB does NOT see srvA's tick (per-server isolation)",
      w.checkbox("srvB", 1).checked === false, w.checkbox("srvB", 1).checked);
    check("grants: the per-project Revoke all is enabled only where grants exist",
      w.revokeOf("srvA").disabled === false && w.revokeOf("srvB").disabled === true);

    w.els.projects.children.length = 0; // no-op guard, cards are rebuilt below
    w.broadcast({ type: "grants", grants: { srvA: [1], srvB: [3] } });
    check("grants: a grants broadcast re-ticks both cards",
      w.checkbox("srvA", 1).checked === true && w.checkbox("srvB", 3).checked === true
      && w.checkbox("srvA", 3).checked === false,
      [w.checkbox("srvA", 1).checked, w.checkbox("srvB", 3).checked, w.checkbox("srvA", 3).checked]);

    const before = w.storageSetCalls.length;
    w.tick("srvA", 2);
    const grantMsg = w.messages.filter((m) => m && m.type === "grant").pop();
    check("grants: a tick messages the background with the server + tab",
      grantMsg && grantMsg.server === "srvA" && grantMsg.tab === 2 && grantMsg.allow === true, grantMsg);
    check("grants: the panel writes no storage itself (the background owns grants)",
      w.storageSetCalls.length === before, w.storageSetCalls);
    check("grants: the tick lands immediately in that server's card only",
      w.checkbox("srvA", 2).checked === true && w.checkbox("srvB", 2).checked === false);
  }

  // ---- Revoke all for one project ----------------------------------------
  {
    const w = makeWorld({ hub: HUB }, {
      tabs: TABS,
      replies: {
        "panel-state": panelState(),
        "revoke-server": panelState({ grants: {} }),
      },
    });
    w.revokeOf("srvA").listeners.click();
    const msg = w.messages.filter((m) => m && m.type === "revoke-server").pop();
    check("revoke: the project's Revoke all sends {type:'revoke-server',server}",
      msg && msg.server === "srvA", msg);
    check("revoke: the reply re-renders with that project's grants gone",
      w.checkbox("srvA", 1).checked === false && w.revokeOf("srvA").disabled === true);
  }

  // ---- hub_state broadcast (servers) renders the cards -------------------
  {
    const w = makeWorld({ hub: HUB }, { tabs: TABS });
    check("hub_state: no projects yet -> the empty hint shows",
      w.els.projects.children.length === 0 && w.els.projectsEmpty.hidden === false
      && w.els.hubLine.textContent === "hub 7800 · 0 projects", w.els.hubLine.textContent);
    w.broadcast({ type: "servers", servers: SERVERS });
    check("hub_state: a servers broadcast creates the project cards",
      w.els.projects.children.length === 2 && w.card("srvA") && w.card("srvB"));
    check("hub_state: the hub line follows the new project count",
      w.els.hubLine.textContent === "hub 7800 · 2 projects", w.els.hubLine.textContent);
    check("hub_state: the empty hint is hidden again", w.els.projectsEmpty.hidden === true);
    check("hub_state: a card carries the project's own tab list",
      w.rowFor("srvA", 1) !== null && w.rowFor("srvA", 3) !== null
      && w.rowFor("srvB", 2) !== null);

    w.broadcast({ type: "servers", servers: [SERVERS[0]] });
    check("hub_state: a vanished project's card goes away",
      w.card("srvA") !== null && w.card("srvB") === null && w.els.projectCount.textContent === "1",
      w.els.projects.children.map((c) => c.dataset && c.dataset.server));
  }

  // ---- Hub unavailable / re-pair -----------------------------------------
  {
    const w = makeWorld({}, { tabs: TABS });
    check("hub: with no hub the line says unavailable",
      w.els.hubLine.textContent === "hub unavailable", w.els.hubLine.textContent);
    w.repair();
    check("re-pair: tells the background worker to fetch the hub again",
      w.messages.some((m) => m && m.type === "repair"), w.messages);
    check("re-pair: says it is asking the ogcode app",
      w.els.statusText.textContent.indexOf("ogcode app") !== -1, w.els.statusText.textContent);
    check("re-pair: writes no storage itself (the background owns the hub)",
      w.storageSetCalls.length === 0, w.storageSetCalls);
  }

  // ---- Capture card (global) ---------------------------------------------
  {
    const w = makeWorld({ hub: HUB }, {
      tabs: TABS,
      replies: {
        "panel-state": panelState({ capture: { enabled: false, max: 50, network: true, console: false } }),
      },
    });
    check("capture: panel-state settings hydrate the checkboxes",
      w.els.capEnabled.checked === false && w.els.capNetwork.checked === true
      && w.els.capConsole.checked === false,
      [w.els.capEnabled.checked, w.els.capNetwork.checked, w.els.capConsole.checked]);
    check("capture: panel-state settings hydrate the max input",
      w.els.capMax.value === "50", w.els.capMax.value);

    w.els.capMax.value = "999";
    w.els.capMax.listeners.change();
    let msg = w.messages.filter((m) => m && m.type === "capture").pop();
    check("capture: a change sends {type:'capture'} with all four settings",
      msg && deepEqual(Object.keys(msg.settings).sort(), ["console", "enabled", "max", "network"]),
      msg);
    check("capture: max is clamped to 300", msg && msg.settings.max === 300, msg && msg.settings);

    w.els.capMax.value = "5";
    w.els.capMax.listeners.change();
    msg = w.messages.filter((m) => m && m.type === "capture").pop();
    check("capture: max is clamped up to 20", msg && msg.settings.max === 20, msg && msg.settings);
    check("capture: the clamped value is reflected back into the input",
      w.els.capMax.value === "20", w.els.capMax.value);

    w.broadcast({ type: "capture", settings: { enabled: true, max: 75, network: false, console: true } });
    check("capture: a capture broadcast updates the controls without resending",
      w.els.capMax.value === "75" && w.els.capNetwork.checked === false
      && w.els.capConsole.checked === true,
      [w.els.capMax.value, w.els.capNetwork.checked, w.els.capConsole.checked]);
  }

  // ---- In-use marker (tab-global) across project cards -------------------
  {
    const w = makeWorld({ hub: HUB }, {
      tabs: TABS,
      replies: { "panel-state": panelState({ grants: { srvA: [1], srvB: [1] }, activeTabId: 2 }) },
    });
    check("in-use: panel-state activeTabId marks that tab in every card",
      String(w.rowFor("srvA", 2).className).indexOf("in-use") !== -1
      && String(w.rowFor("srvB", 2).className).indexOf("in-use") !== -1,
      [w.rowFor("srvA", 2).className, w.rowFor("srvB", 2).className]);
    w.broadcast({ type: "active", tabId: 1 });
    check("in-use: an active broadcast moves the marker",
      String(w.rowFor("srvA", 1).className).indexOf("in-use") !== -1
      && String(w.rowFor("srvA", 2).className).indexOf("in-use") === -1);
    w.broadcast({ type: "active", tabId: 0 });
    check("in-use: active 0 clears every marker",
      [1, 2, 3].every((id) => String(w.rowFor("srvA", id).className).indexOf("in-use") === -1));
  }

  // ---- Op log: rows name the asking project ------------------------------
  {
    const w = makeWorld({ hub: HUB }, {
      tabs: TABS,
      replies: {
        "panel-state": panelState({
          ops: [
            { at: 1700000000000, op: "click", tabId: 5, server: "srvA", project: "alpha", ok: true, ms: 12 },
            { at: 1699999999000, op: "snapshot", tabId: 5, server: "srvB", project: "beta", ok: false, ms: 60, error: "tab is not granted" },
          ],
        }),
      },
    });
    const items = w.els.oplog.children;
    check("oplog: panel-state ops are rendered", items.length === 2, items.length);
    check("oplog: an entry reads time · op · project · tab · ok · ms",
      textOf(items[0]).indexOf("click") !== -1 && textOf(items[0]).indexOf("alpha") !== -1
      && textOf(items[0]).indexOf("tab 5") !== -1 && textOf(items[0]).indexOf(" ok ") !== -1
      && textOf(items[0]).indexOf("12 ms") !== -1, textOf(items[0]));
    check("oplog: a failed entry says fail, names the project and carries its error",
      textOf(items[1]).indexOf("fail") !== -1 && textOf(items[1]).indexOf("beta") !== -1
      && textOf(items[1]).indexOf("tab is not granted") !== -1, textOf(items[1]));
    check("oplog: the count is shown", w.els.oplogCount.textContent === "2", w.els.oplogCount.textContent);
    w.broadcast({ type: "oplog", entry: { at: 1700000001000, op: "type", tabId: 7, project: "alpha", ok: true, ms: 3 } });
    check("oplog: newest first — a broadcast entry is prepended and counts",
      w.els.oplog.children.length === 3 && textOf(w.els.oplog.children[0]).indexOf("type") !== -1
      && textOf(w.els.oplog.children[0]).indexOf("alpha") !== -1
      && w.els.oplogCount.textContent === "3", textOf(w.els.oplog.children[0]));
  }

  // ---- Status states ------------------------------------------------------
  {
    const w = makeWorld({ hub: HUB }, { tabs: TABS, replies: { "panel-state": panelState() } });
    w.broadcast({ type: "state", state: "reconnecting", detail: "hub unreachable — retrying in 4s" });
    check("status: reconnecting reads as hub unreachable",
      w.els.statusText.textContent.indexOf("Hub unreachable") === 0, w.els.statusText.textContent);
    w.broadcast({ type: "state", state: "unconfigured", detail: "no ogcode app" });
    check("status: no hub reads as no ogcode app found",
      w.els.statusText.textContent.indexOf("No ogcode app found") === 0, w.els.statusText.textContent);
    w.broadcast({ type: "status", state: "connected", detail: "hub 127.0.0.1:7800" });
    check("status: the legacy `status` broadcast still works",
      w.els.statusText.textContent.indexOf("Hub connected") === 0, w.els.statusText.textContent);
    check("panel-state: requested on load",
      w.messages.some((m) => m && m.type === "panel-state"), w.messages.map((m) => m && m.type));
  }

  console.log("\n" + (checks - failures) + "/" + checks + " checks passed"
    + (failures ? ", " + failures + " FAILED" : " — all green"));
  process.exit(failures ? 1 : 0);
}

main();
