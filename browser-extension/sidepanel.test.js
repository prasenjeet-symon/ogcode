#!/usr/bin/env node
// Pin harness for the side panel (vanilla JS, no framework — run with:
// node sidepanel.test.js).
//
// sidepanel.js loads in a vm context with a minimal DOM + chrome.* stub. The
// pinned contract: the origin field accepts the ws(s):// URL the server hands
// out (README used to claim http://), a full pair URL fills the token from its
// ?token= query, only a normalized http(s) origin reaches storage, and the M9
// panel — search filter, window grouping, keyed rows, revoke-all, capture
// settings, the in-use marker, the op log and `panel-state` hydration — renders
// what background.js's §9 contract says it should.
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
  let s = typeof node.textContent === "string" ? node.textContent : "";
  for (const c of node.children || []) s += " " + textOf(c);
  return s;
}

const PANEL_IDS = [
  "origin", "token", "connectBtn", "repairBtn", "dot", "statusText", "tabs", "tabsEmpty",
  "search", "revokeAll", "ver",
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
  world.click = () => els.connectBtn.listeners.click();
  world.repair = () => els.repairBtn.listeners.click();
  world.broadcast = (msg) => {
    for (const fn of world.runtimeHandlers) fn(msg, {}, () => {});
  };
  world.row = (tabId) => els.tabs.children.find((c) => c.dataset && c.dataset.tabId === String(tabId)) || null;
  world.groups = () => els.tabs.children.filter((c) => String(c.className).indexOf("group") !== -1);
  world.filter = (text) => {
    els.search.value = text;
    els.search.listeners.input();
  };
  return world;
}

const TABS = [
  { id: 1, windowId: 1, index: 0, title: "Alpha docs", url: "https://a.example/docs" },
  { id: 2, windowId: 1, index: 1, title: "Beta app", url: "https://b.example/" },
  { id: 3, windowId: 2, index: 0, title: "Gamma", url: "https://c.example/" },
];

function main() {
  // ---- normalizePair unit checks -----------------------------------------
  {
    const w = makeWorld({});
    const f = w.context.normalizePair;
    check("normalizePair: a bare ws:// origin is stored as its http:// form",
      deepEqual(f("ws://127.0.0.1:7801", ""), { origin: "http://127.0.0.1:7801", token: "" }));
    check("normalizePair: a bare wss:// origin is stored as https://",
      deepEqual(f("wss://bridge.example:8443", ""), { origin: "https://bridge.example:8443", token: "" }));
    check("normalizePair: http:// is unchanged and a trailing path is dropped",
      deepEqual(f("http://localhost:7801/", "typed"), { origin: "http://localhost:7801", token: "typed" }));
    check("normalizePair: a full pair URL fills the token and drops path+query",
      deepEqual(f("ws://127.0.0.1:7801/api/browser/bridge?token=abc123", ""),
        { origin: "http://127.0.0.1:7801", token: "abc123" }));
    check("normalizePair: the URL's token wins over a stale typed one",
      deepEqual(f("ws://127.0.0.1:7801/api/browser/bridge?token=fresh", "stale"),
        { origin: "http://127.0.0.1:7801", token: "fresh" }));
    check("normalizePair: a non-URL origin is refused",
      f("ftp://x", "") === null && f("localhost:7801", "") === null);
  }

  // ---- Connect with the pair URL the server actually hands out ------------
  {
    const w = makeWorld({});
    w.els.origin.value = "ws://127.0.0.1:7801/api/browser/bridge?token=abc123";
    w.els.token.value = "";
    w.click();
    check("pair URL: the connect write stores the normalized http origin + token",
      deepEqual(w.storage, {
        serverOrigin: "http://127.0.0.1:7801",
        pairToken: "abc123",
        pairMode: "manual",
        bgConnected: true,
      }), w.storage);
    check("pair URL: the fields are normalized in place",
      w.els.origin.value === "http://127.0.0.1:7801" && w.els.token.value === "abc123",
      [w.els.origin.value, w.els.token.value]);
    check("pair URL: the background worker is told to connect",
      w.messages.some((m) => m && m.type === "connect"), w.messages);
    check("pair URL: the status line is connecting",
      w.els.statusText.textContent.indexOf("Connecting") === 0, w.els.statusText.textContent);
  }

  // ---- A ws:// origin alone keeps the typed token -------------------------
  {
    const w = makeWorld({});
    w.els.origin.value = "ws://127.0.0.1:7801";
    w.els.token.value = "typed-token";
    w.click();
    check("ws origin: stored as http:// and keeps the typed token",
      deepEqual(w.storage, {
        serverOrigin: "http://127.0.0.1:7801",
        pairToken: "typed-token",
        pairMode: "manual",
        bgConnected: true,
      }), w.storage);
  }

  // ---- Invalid origin: refused before anything is stored ------------------
  {
    const w = makeWorld({});
    w.els.origin.value = "ftp://nope";
    w.els.token.value = "tok";
    w.click();
    check("invalid origin: nothing is stored and no connect is sent",
      w.storageSetCalls.length === 0 && w.messages.every((m) => m.type !== "connect"),
      [w.storageSetCalls, w.messages]);
    check("invalid origin: the error names the accepted schemes",
      w.els.statusText.textContent.indexOf("ws://") !== -1, w.els.statusText.textContent);
  }

  // ---- Missing token ------------------------------------------------------
  {
    const w = makeWorld({});
    w.els.origin.value = "http://localhost:7801";
    w.els.token.value = "";
    w.click();
    check("missing token: refused with the token error, nothing stored",
      w.storageSetCalls.length === 0
      && w.els.statusText.textContent.indexOf("pair token is required") !== -1,
      w.els.statusText.textContent);
  }

  // ---- Re-pair: clear the pair and ask the ogcode app again ---------------
  {
    const w = makeWorld({ serverOrigin: "http://127.0.0.1:7801", pairToken: "stale", grantedTabs: [4] });
    w.els.origin.value = "http://127.0.0.1:7801";
    w.els.token.value = "stale";
    w.repair();
    check("re-pair: clears the pair fields",
      w.els.origin.value === "" && w.els.token.value === "", [w.els.origin.value, w.els.token.value]);
    check("re-pair: tells the background worker to pair again",
      w.messages.some((m) => m && m.type === "repair"), w.messages);
    check("re-pair: says it is pairing via the ogcode app",
      w.els.statusText.textContent.indexOf("ogcode app") !== -1, w.els.statusText.textContent);
    check("re-pair: writes no storage itself (the background owns the pair write)",
      w.storageSetCalls.length === 0, w.storageSetCalls);
    check("re-pair: leaves the tab grants alone", deepEqual(w.storage.grantedTabs, [4]), w.storage);
  }

  // ---- Credentials the background pairs by itself appear in the fields ----
  {
    const w = makeWorld({});
    check("credentials: the panel subscribed to storage changes",
      w.storageChangedHandlers.length === 1, w.storageChangedHandlers.length);
    w.storageChangedHandlers.forEach((fn) => fn({
      serverOrigin: { newValue: "http://127.0.0.1:7900" },
      pairToken: { newValue: "fresh-token" },
    }, "local"));
    check("credentials: a background pair is mirrored into the fields",
      w.els.origin.value === "http://127.0.0.1:7900" && w.els.token.value === "fresh-token",
      [w.els.origin.value, w.els.token.value]);
  }

  // ---- Window grouping ----------------------------------------------------
  {
    const w = makeWorld({}, { tabs: TABS });
    const groups = w.groups();
    check("grouping: one header per window", groups.length === 2, groups.map((g) => g.textContent));
    check("grouping: window 1 header reads `Window 1 · 2 tabs`",
      groups[0].textContent === "Window 1 · 2 tabs", groups[0].textContent);
    check("grouping: window 2 header reads `Window 2 · 1 tab`",
      groups[1].textContent === "Window 2 · 1 tab", groups[1].textContent);
    check("grouping: every open tab has a keyed row",
      [1, 2, 3].every((id) => w.row(id)), w.els.tabs.children.map((c) => c.dataset && c.dataset.tabId));
    check("grouping: rows follow the window/index order",
      w.els.tabs.children.filter((c) => c.dataset && c.dataset.tabId).map((c) => c.dataset.tabId)
        .join(",") === "1,2,3",
      w.els.tabs.children.filter((c) => c.dataset && c.dataset.tabId).map((c) => c.dataset.tabId));
    check("grouping: the empty hint is hidden when rows exist", w.els.tabsEmpty.hidden === true);
  }

  // ---- Search filter ------------------------------------------------------
  {
    const w = makeWorld({}, { tabs: TABS });
    w.filter("beta");
    check("search: filters by title, hiding the other tabs",
      textOf(w.row(2)) !== "" && w.row(1).hidden === true && w.row(3).hidden === true,
      [w.row(1) && w.row(1).hidden, w.row(3) && w.row(3).hidden]);
    check("search: the matching row stays visible", w.row(2).hidden === false);
    check("search: the group header counts only visible rows",
      w.groups()[0].textContent === "Window 1 · 1 tab", w.groups()[0].textContent);
    w.filter("C.EXAMPLE");
    check("search: matches the URL and is case-insensitive",
      w.row(3).hidden === false && w.row(1).hidden === true, [w.row(3).hidden, w.row(1).hidden]);
    w.filter("");
    check("search: clearing restores every row",
      w.row(1).hidden === false && w.row(2).hidden === false && w.row(3).hidden === false);
  }

  // ---- Keyed row updates --------------------------------------------------
  {
    const w = makeWorld({}, { tabs: TABS });
    const row1 = w.row(1);
    const titleEl = row1.children.find((c) => c.className === "meta")
      .children.find((c) => c.className === "title");
    check("keyed: the row shows the tab title", titleEl.textContent === "Alpha docs", titleEl.textContent);
    w.tabsList[0] = Object.assign({}, TABS[0], { title: "Alpha docs v2" });
    w.context.renderTabsNow();
    check("keyed: the same row element is reused after a tab event", w.row(1) === row1);
    check("keyed: the reused row's title is updated in place",
      titleEl.textContent === "Alpha docs v2", titleEl.textContent);
    const urlEl = row1.children.find((c) => c.className === "meta")
      .children.find((c) => c.className === "url");
    check("keyed: the row's url is rendered", urlEl.textContent === "https://a.example/docs", urlEl.textContent);
    check("keyed: an ungranted row carries no granted class",
      String(row1.className).indexOf("granted") === -1, row1.className);
  }

  // ---- Revoke all ---------------------------------------------------------
  {
    const w = makeWorld({ grantedTabs: [1, 2] }, { tabs: TABS });
    check("revoke: disabled when there are no grants",
      makeWorld({}, { tabs: TABS }).els.revokeAll.disabled === true);
    check("revoke: enabled when grants exist", w.els.revokeAll.disabled === false);
    check("revoke: a granted row is marked", String(w.row(1).className).indexOf("granted") !== -1,
      w.row(1).className);
    w.els.revokeAll.listeners.click();
    const sent = w.messages.filter((m) => m && m.type === "revoke-all");
    check("revoke: clicking sends {type:'revoke-all'}", sent.length === 1, w.messages);
    check("revoke: the panel clears its grants and disables the button",
      w.els.revokeAll.disabled === true, w.els.revokeAll.disabled);
    check("revoke: the panel does not write storage itself (the background clears it)",
      w.storageSetCalls.length === 0, w.storageSetCalls);
    check("revoke: the rows lose their granted class",
      String(w.row(1).className).indexOf("granted") === -1, w.row(1).className);
  }

  // ---- Capture card -------------------------------------------------------
  {
    const w = makeWorld({}, {
      tabs: TABS,
      replies: {
        "panel-state": {
          type: "panel-state", state: "connected", detail: "http://127.0.0.1:7801",
          granted: [], capture: { enabled: false, max: 50, network: true, console: false },
          activeTabId: 0, ops: [],
        },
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

    w.els.capEnabled.checked = true;
    w.els.capEnabled.listeners.change();
    msg = w.messages.filter((m) => m && m.type === "capture").pop();
    check("capture: ticking enabled sends enabled:true", msg && msg.settings.enabled === true, msg);

    w.broadcast({ type: "capture", settings: { enabled: true, max: 75, network: false, console: true } });
    check("capture: a capture broadcast updates the controls without resending",
      w.els.capMax.value === "75" && w.els.capNetwork.checked === false
      && w.els.capConsole.checked === true,
      [w.els.capMax.value, w.els.capNetwork.checked, w.els.capConsole.checked]);
  }

  // ---- In-use marker + grants broadcast -----------------------------------
  {
    const w = makeWorld({}, {
      tabs: TABS,
      replies: {
        "panel-state": { type: "panel-state", state: "connected", granted: [3], activeTabId: 2, ops: [] },
      },
    });
    check("in-use: panel-state activeTabId marks the row",
      String(w.row(2).className).indexOf("in-use") !== -1, w.row(2).className);
    check("in-use: the driving label is shown on that row only",
      w.row(2).children.some((c) => c.className === "driving" && c.hidden === false)
      && w.row(1).children.every((c) => c.className !== "driving" || c.hidden === true));
    check("grants: panel-state granted ids tick the row checkbox",
      w.row(3).children.find((c) => c.className === "check").children[0].checked === true);

    w.broadcast({ type: "active", tabId: 1 });
    check("in-use: an active broadcast moves the marker",
      String(w.row(1).className).indexOf("in-use") !== -1
      && String(w.row(2).className).indexOf("in-use") === -1,
      [w.row(1).className, w.row(2).className]);
    w.broadcast({ type: "active", tabId: 0 });
    check("in-use: active 0 clears every marker",
      [1, 2, 3].every((id) => String(w.row(id).className).indexOf("in-use") === -1));

    w.broadcast({ type: "grants", granted: [2] });
    check("grants: a grants broadcast re-ticks the rows and enables revoke",
      w.row(2).children.find((c) => c.className === "check").children[0].checked === true
      && w.row(3).children.find((c) => c.className === "check").children[0].checked === false
      && w.els.revokeAll.disabled === false);
  }

  // ---- Op log -------------------------------------------------------------
  {
    const w = makeWorld({}, {
      tabs: TABS,
      replies: {
        "panel-state": {
          type: "panel-state", state: "connected", granted: [], activeTabId: 0,
          ops: [
            { at: 1700000000000, op: "click", tabId: 5, ok: true, ms: 12 },
            { at: 1699999999000, op: "snapshot", tabId: 5, ok: false, ms: 60, error: "tab is not granted" },
          ],
        },
      },
    });
    const items = w.els.oplog.children;
    check("oplog: panel-state ops are rendered", items.length === 2, items.length);
    check("oplog: an entry reads time · op · tab · ok · ms",
      textOf(items[0]).indexOf("click") !== -1 && textOf(items[0]).indexOf("tab 5") !== -1
      && textOf(items[0]).indexOf(" ok ") !== -1 && textOf(items[0]).indexOf("12 ms") !== -1,
      textOf(items[0]));
    check("oplog: a failed entry says fail and carries its error text",
      textOf(items[1]).indexOf("fail") !== -1 && textOf(items[1]).indexOf("tab is not granted") !== -1,
      textOf(items[1]));
    check("oplog: the count is shown", w.els.oplogCount.textContent === "2", w.els.oplogCount.textContent);
    check("oplog: newest first — a broadcast entry is prepended",
      (w.broadcast({ type: "oplog", entry: { at: 1700000001000, op: "type", tabId: 7, ok: true, ms: 3 } }),
        w.els.oplog.children.length === 3 && textOf(w.els.oplog.children[0]).indexOf("type") !== -1),
      textOf(w.els.oplog.children[0]));
    check("oplog: a new entry bumps the count", w.els.oplogCount.textContent === "3",
      w.els.oplogCount.textContent);
  }

  // ---- panel-state hydration ---------------------------------------------
  {
    const w = makeWorld({}, {
      tabs: TABS,
      replies: {
        "panel-state": { type: "panel-state", state: "connected", detail: "http://127.0.0.1:7801", granted: [], ops: [] },
      },
    });
    check("panel-state: requested on load", w.messages.some((m) => m && m.type === "panel-state"),
      w.messages.map((m) => m && m.type));
    check("panel-state: the status line is hydrated",
      w.els.statusText.textContent.indexOf("Connected") === 0, w.els.statusText.textContent);
    const w2 = makeWorld({}, { tabs: TABS });
    w2.broadcast({ type: "state", state: "error", detail: "boom" });
    check("panel-state: a `state` broadcast updates the status line",
      w2.els.statusText.textContent.indexOf("boom") !== -1, w2.els.statusText.textContent);
    w2.broadcast({ type: "status", state: "connected", detail: "legacy" });
    check("panel-state: the legacy `status` broadcast still works",
      w2.els.statusText.textContent.indexOf("legacy") !== -1, w2.els.statusText.textContent);
  }

  console.log("\n" + (checks - failures) + "/" + checks + " checks passed"
    + (failures ? ", " + failures + " FAILED" : " — all green"));
  process.exit(failures ? 1 : 0);
}

main();
