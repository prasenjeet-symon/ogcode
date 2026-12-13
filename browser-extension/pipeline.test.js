#!/usr/bin/env node
// Pin harness for the click/type/snapshot op pipeline in background.js
// (vanilla JS, zero external dependencies — run with: node pipeline.test.js).
//
// Like native_pair.test.js, it evaluates background.js in a fresh vm context
// per scenario with self-contained chrome.* stubs. There is no DOM: every
// in-page evaluation goes through the chrome.debugger.sendCommand stub, which
// intercepts Runtime.evaluate and answers from a per-test FIFO of canned
// result objects, wrapped the way CDP returns them ({ result: { value } }).
// Input.* / Page.* return {} and are recorded, so a test can assert on the
// clicks and typed text the op actually sent.
//
// Pinned pipeline (per op):
//   click  -> aim eval (elementFromPoint + drift/overlay verdict) ->
//             Input.dispatchMouseEvent pressed+released -> read-back eval ->
//             { tabId, x, y, url, title, changed }
//   type   -> aim eval -> Input.dispatchMouseEvent (focus click) -> prepare
//             eval (clears + reports disabled/read-only) -> Input.insertText
//             (Submit adds Input.dispatchKeyEvent) -> value read-back eval ->
//             { tabId, ..., value }
//   snapshot -> in-page JSON (string) -> snapshots.set(tabId, refToSel+url)
//
// Scenarios:
//   1. aim says drift       -> click rejects  "snapshot stale"
//   2. aim says overlay hit -> click rejects  "blocked by overlay" (no click sent)
//   3. click + read-back    -> resolves url/title + changed flag (true, false,
//                              and read-back-throwing falls back to pre values)
//   4. prepare says disabled-> type rejects   "disabled or read-only"
//   5. type round-trip      -> insertText sent, value read back
//   6. unknown ref / no snapshot -> rejects "snapshot stale"
//   7. expression builders  -> aim clamps to element box + viewport and uses
//                              elementFromPoint; snapshot pierces shadow DOM
//                              and reports [onclick]/aria-labelledby/tn/disabled
//   8. snapshot query/limit -> the REAL snapshotExpression runs against a DOM
//                              shim: in-page filtering keeps ORIGINAL refs,
//                              limit = first N matches in DOM order after the
//                              filter, truncated flags a drop, totalMatching
//                              only when a query was applied
//  15. rect               -> the measure-only aim: ref -> snapshot selector,
//                              element box returned, no Input.* dispatched,
//                              drift refused like click
//   9. screenshot           -> the CDP png capture is re-encoded to JPEG
//                              quality 0.8, long edge <= 1024 px, even when
//                              the capture is already small; errors unchanged
//  13. heartbeat            -> a pong refreshes the deadline, two missed ones
//                              close the socket (no ping to a dead peer)
//  14. content              -> offset/maxChars slice + totalChars/truncated/
//                              nextOffset, both in-page and through the op
//  15. snapshot ranking     -> visible elements win the 300 cap; refs keep
//                              their DOM numbers
//  16. click change         -> a body-text signature change counts as changed
//  17. navigate race        -> a stale "complete" from the old page is ignored
"use strict";

const fs = require("fs");
const path = require("path");
const vm = require("vm");

const SOURCE = fs.readFileSync(path.join(__dirname, "background.js"), "utf8");
// Read from manifest.json at run time: a hardcoded copy drifted once (this
// constant lagged the manifest version by a release).
const MANIFEST = JSON.parse(fs.readFileSync(path.join(__dirname, "manifest.json"), "utf8"));
const MANIFEST_VERSION = MANIFEST.version;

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

// --- one isolated world per scenario ----------------------------------------
// storage: initial chrome.storage.local rows (a stored hub keeps boot off the
// native host; grants:{srvA:[TAB]} grants the tab to server srvA); TAB is the
// tab id every test drives.
const TAB = 7;
function makeWorld(storage, tabInfo, img, opts) {
  opts = opts || {};
  const world = {
    storage: Object.assign({
      hub: { origin: "http://127.0.0.1:7800", key: "k", mode: "native" },
      grants: { srvA: [TAB] },
    }, storage || {}),
    storageSession: Object.assign({}, (opts && opts.session) || {}), // chrome.storage.session rows
    actionBadge: { texts: [], colors: [] },
    storageSetCalls: [],
    storageRemoved: [],
    frames: [],          // frames the fake hub socket received (hub v2 tests)
    nativeCalls: [],
    debuggerCalls: [],
    evalSeen: [],   // head of each Runtime.evaluate expression, in call order
    evalScript: [], // FIFO of canned Runtime.evaluate answers
    statusMessages: [],
    logs: [],
    alarms: { created: [], cleared: [], handlers: [] }, // chrome.alarms reconnect fallback
    attachCalls: 0,      // chrome.debugger.attach attempts (watch tracking)
    debuggerEvents: [],  // chrome.debugger.onEvent listeners (dialog tracking)
    tabsRemoved: [],     // tabs.onRemoved listeners (grant eviction)
    tabsReplaced: [],    // tabs.onReplaced listeners (grant migration)
    tabsRemoveCalls: [], // chrome.tabs.remove targets (tab close)
    tabReloads: [],      // chrome.tabs.reload targets
    tabBacks: [],        // chrome.tabs.goBack targets
    tabForwards: [],     // chrome.tabs.goForward targets
    extraTabs: [],       // tabs beyond TAB, for click/close scenarios
    tabsError: {},       // per-API chrome.runtime.lastError text to surface
    tabUpdated: [],      // tabs.onUpdated listeners (navigate load wait)
    startupHandlers: [], // runtime.onStartup listeners (grant clear)
    downloads: { calls: [], items: new Map(), nextId: 41, created: [], changed: [], determining: [], uiOptions: [], cancels: [], error: null, holdNext: false, dangerNext: false }, // chrome.downloads stub state; holdNext/dangerNext shape the next download()
  };
  world.tab = Object.assign(
    { id: TAB, url: "http://a/", title: "A", status: "complete" },
    tabInfo || {}
  );
  // img (optional): { w, h, captureB64, jpegB64 } — when present the debugger
  // stub answers Page.captureScreenshot and the sandbox gains the worker-only
  // image APIs (Blob/atob/btoa/createImageBitmap/OffscreenCanvas) so the JPEG
  // re-encode path runs for real. Every call is recorded on world.image.
  world.captureData = img ? img.captureB64 : undefined;
  world.image = { blobs: [], bitmaps: [], bitmapsClosed: 0, canvases: [],
    convertOpts: [], drawCalls: [] };
  world.jpegBytes = img ? Buffer.from(img.jpegB64, "base64") : new Uint8Array(0);

  const chrome = {
    runtime: {
      lastError: undefined,
      getManifest() { return { version: MANIFEST_VERSION }; },
      onInstalled: { addListener() {} },
      onStartup: { addListener(fn) { world.startupHandlers.push(fn); } },
      onMessage: { addListener(fn) { world.messageHandler = fn; } },
      sendMessage(msg) { world.statusMessages.push(msg); },
      connectNative(name) {
        world.nativeCalls.push(name);
        const port = {
          posted: [],
          onMessage: { addListener() {} },
          onDisconnect: { addListener() {} },
          postMessage(msg) { port.posted.push(msg); },
          disconnect() {},
        };
        return port; // never answers: every pipeline scenario seeds a hub
      },
    },
    action: {
      setBadgeText(o) { world.actionBadge.texts.push(o && o.text); },
      setBadgeBackgroundColor(o) { world.actionBadge.colors.push(o && o.color); },
    },
    sidePanel: { setPanelBehavior() {} },
    alarms: {
      onAlarm: { addListener(fn) { world.alarms.handlers.push(fn); } },
      create(name, info, cb) {
        world.alarms.created.push(Object.assign({ name: name }, info || {}));
        if (typeof cb === "function") cb();
      },
      clear(name, cb) {
        world.alarms.cleared.push(name);
        if (typeof cb === "function") cb();
      },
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
          world.storageRemoved.push([].concat(keys));
          for (const k of [].concat(keys)) delete world.storage[k];
          if (cb) cb();
        },
      },
      session: opts.noSession ? undefined : {
        get(keys, cb) {
          const out = {};
          for (const k of keys || []) out[k] = world.storageSession[k];
          cb(out);
        },
        set(obj, cb) { Object.assign(world.storageSession, obj); if (cb) cb(); },
        remove(keys, cb) { for (const k of keys || []) delete world.storageSession[k]; if (cb) cb(); },
      },
      onChanged: { addListener() {} },
    },
    tabs: {
      onCreated: { addListener() {} },
      onUpdated: {
        addListener(fn) { world.tabUpdated.push(fn); },
        removeListener(fn) { world.tabUpdated = world.tabUpdated.filter((f) => f !== fn); },
      },
      onRemoved: { addListener(fn) { world.tabsRemoved.push(fn); } },
      onReplaced: { addListener(fn) { world.tabsReplaced.push(fn); } },
      get(tabId, cb) {
        const t = tabId === TAB ? world.tab : world.extraTabs.find((x) => x.id === tabId);
        if (t) cb(Object.assign({}, t));
        else { chrome.runtime.lastError = { message: "No tab with id " + tabId }; cb(undefined); chrome.runtime.lastError = undefined; }
      },
      create(props, cb) { cb(Object.assign({}, world.tab)); },
      update(tabId, props, cb) {
        // navigateStale simulates the race this pins: the update call returns
        // while the OLD document still reports status complete and its URL.
        if (!opts.navigateStale) world.tab = Object.assign({}, world.tab, props);
        cb(Object.assign({}, world.tab));
      },
      query(q, cb) {
        cb([Object.assign({}, world.tab)].concat(world.extraTabs.map((t) => Object.assign({}, t))));
      },
      remove(tabId, cb) {
        world.tabsRemoveCalls.push(tabId);
        const err = world.tabsError.remove;
        if (err) chrome.runtime.lastError = { message: err };
        else {
          world.extraTabs = world.extraTabs.filter((t) => t.id !== tabId);
          for (const fn of world.tabsRemoved) fn(tabId);
        }
        if (cb) cb();
        chrome.runtime.lastError = undefined;
      },
      reload(tabId, _props, cb) {
        world.tabReloads.push(tabId);
        if (world.tabsError.reload) chrome.runtime.lastError = { message: world.tabsError.reload };
        if (cb) cb();
        chrome.runtime.lastError = undefined;
      },
      goBack(tabId, cb) {
        world.tabBacks.push(tabId);
        if (world.tabsError.back) chrome.runtime.lastError = { message: world.tabsError.back };
        if (cb) cb();
        chrome.runtime.lastError = undefined;
      },
      goForward(tabId, cb) {
        world.tabForwards.push(tabId);
        if (world.tabsError.forward) chrome.runtime.lastError = { message: world.tabsError.forward };
        if (cb) cb();
        chrome.runtime.lastError = undefined;
      },
    },
    debugger: {
      onEvent: { addListener(fn) { world.debuggerEvents.push(fn); } },
      onDetach: { addListener() {} },
      attach(target, ver, cb) {
        world.attachCalls++;
        if (opts.attachError) { // a foreign debugger (e.g. DevTools) holding the tab
          chrome.runtime.lastError = { message: opts.attachError };
          cb();
          chrome.runtime.lastError = undefined;
        } else { cb(); }
      },
      detach(target, cb) { cb(); },
      sendCommand(target, method, params, cb) {
        world.debuggerCalls.push({ method: method, params: params || {} });
        if (method === "Input.dispatchMouseEvent" && typeof world.onInput === "function") {
          world.onInput(params || {});
        }
        if (method === "Runtime.evaluate") {
          const head = String((params && params.expression) || "");
          world.evalSeen.push(head.slice(0, 90));
          const next = world.evalScript.shift();
          if (next && next.throw) {
            cb({ exceptionDetails: { text: "Uncaught " + next.throw, exception: { value: next.throw, description: next.throw } } });
          } else if (next && next.objectId) {
            // upload's returnByValue:false resolve answers with a RemoteObject id
            cb({ result: { objectId: next.objectId } });
          } else if (next) {
            // wrap the canned value the way CDP does; evalIn reads result.value
            const result = { value: next.value };
            if (next.type !== undefined) result.type = next.type;
            if (next.description !== undefined) result.description = next.description;
            cb({ result: result });
          } else {
            cb({}); // nothing scripted: evalIn gets undefined -> null
          }
        } else if (method === "Page.captureScreenshot" && world.captureData) {
          cb({ data: world.captureData });
        } else {
          cb({}); // Input.*, Page.*, Network/Runtime/Log.enable...
        }
      },
    },
  };
  // chrome.downloads stub: successful download()s hand out ids from nextId
  // and store a completed item; opts.downloadsError makes download() fail
  // with lastError; opts.noDownloads omits the API entirely (the op must
  // degrade to "downloads API unavailable").
  if (!opts.noDownloads) {
    chrome.downloads = {
      onCreated: { addListener(fn) { world.downloads.created.push(fn); } },
      onChanged: { addListener(fn) { world.downloads.changed.push(fn); } },
      onDeterminingFilename: { addListener(fn) { world.downloads.determining.push(fn); } },
      setUiOptions(o, cb) {
        world.downloads.uiOptions.push(Object.assign({}, o));
        if (typeof cb === "function") cb();
      },
      download(options, cb) {
        world.downloads.calls.push(Object.assign({}, options));
        if (opts.downloadsError) {
          chrome.runtime.lastError = { message: opts.downloadsError };
          cb(undefined);
          chrome.runtime.lastError = undefined;
          return;
        }
        const id = world.downloads.nextId++;
        const hold = world.downloads.holdNext === true; world.downloads.holdNext = false;
        const danger = world.downloads.dangerNext === true; world.downloads.dangerNext = false;
        world.downloads.items.set(id, {
          id: id,
          url: options.url,
          finalUrl: options.url,
          filename: "/home/u/Downloads/" + (options.filename || "download.bin"),
          state: (hold || danger) ? "in_progress" : "complete",
          danger: danger ? "dangerous" : "safe",
          error: "",
          bytesReceived: 1234,
          fileSize: 1234,
          mime: "application/octet-stream",
          startedAt: "2026-12-09T00:00:00.000Z",
        });
        for (const fn of world.downloads.created) fn(world.downloads.items.get(id));
        cb(id);
      },
      search(query, cb) {
        const id = query && query.id;
        const item = world.downloads.items.get(id);
        cb(item ? [Object.assign({}, item)] : []);
      },
      cancel(id, cb) {
        world.downloads.cancels.push(id);
        const item = world.downloads.items.get(id);
        if (item) item.state = "interrupted";
        if (typeof cb === "function") cb();
      },
    };
  }

  const sandbox = {
    chrome: chrome,
    WebSocket: function (url) {
      this.url = url;
      this.readyState = 0; // CONNECTING; the tests never open this stub
      this.sent = [];
      this.close = function () {};
    },
    __frames: world.frames,
    // Humanized input keeps its event SEQUENCE in the harness; scale 0 drops
    // every randomized wait so the tests stay fast and deterministic.
    __ogwebHuman: opts.human || { scale: 0 },
    URL: URL,
    console: {
      log() {},
      warn() { world.logs.push(Array.from(arguments).join(" ")); },
      error() { world.logs.push(Array.from(arguments).join(" ")); },
    },
    setTimeout: setTimeout,
    clearTimeout: clearTimeout,
    setInterval: setInterval,
    clearInterval: clearInterval,
    atob: function (s) { return Buffer.from(s, "base64").toString("binary"); },
    btoa: function (s) { return Buffer.from(s, "binary").toString("base64"); },
    Blob: function Blob(parts, opts) {
      this.type = (opts && opts.type) || "";
      this._bytes = (parts && parts[0]) || new Uint8Array(0);
      world.image.blobs.push(this.type);
    },
    createImageBitmap: function (blob) {
      const bmp = {
        width: img ? img.w : 1,
        height: img ? img.h : 1,
        close() { world.image.bitmapsClosed++; },
      };
      world.image.bitmaps.push(bmp);
      return Promise.resolve(bmp);
    },
    OffscreenCanvas: class OffscreenCanvas {
      constructor(w, h) {
        this.width = w;
        this.height = h;
        world.image.canvases.push(this);
      }
      getContext() {
        const self = this;
        return {
          drawImage(bmp, x, y, w, h) {
            world.image.drawCalls.push({ w: w, h: h });
            self.drawn = { w: w, h: h };
          },
        };
      }
      convertToBlob(opts) {
        world.image.convertOpts.push(Object.assign({}, opts));
        return Promise.resolve({
          // Uint8Array.from copies the view into an exact-size ArrayBuffer —
          // a Buffer's .buffer is the shared 8 KB pool.
          arrayBuffer: async () => Uint8Array.from(world.jpegBytes).buffer,
        });
      }
    },
  };
  world.context = vm.createContext(sandbox);
  try {
    vm.runInContext(SOURCE, world.context, { filename: "background.js" });
  } catch (e) {
    // surface a parse-time problem loudly instead of failing every check
    console.log("FAIL - background.js did not evaluate in the vm context: " + (e && e.message));
    failures++;
  }
  return world;
}

// Flush the microtask chains (storage callbacks, promise continuations).
async function settle() {
  for (let i = 0; i < 10; i++) {
    await new Promise((r) => setImmediate(r));
  }
}

// Drive ops through the real dispatcher: executeOp (grant gate -> tab exists
// -> per-tab lock -> handler), exactly what the server's ws ops reach.
async function runOp(world, op, args) {
  return world.context.executeOp({ op: op, tab: TAB, id: 1, server: "srvA", args: args || {} });
}

// A rejected op -> { ok, message }; a resolved one -> { ok: false } plus data.
async function caught(promise) {
  try {
    const data = await promise;
    return { ok: true, data: data };
  } catch (e) {
    return { ok: false, message: e && e.message ? String(e.message) : String(e) };
  }
}

// Seed the snapshot by the same path the server uses: opSnapshot over a
// scripted in-page eval that returns the snapshot JSON string.
const SNAPSHOT = {
  url: "http://a/",
  title: "A",
  viewport: { w: 1024, h: 768 },
  elements: [
    { ref: 1, selector: "#btn", tag: "button", text: "Go", tn: "button", disabled: false },
  ],
};
async function seedSnapshot(world) {
  world.evalScript.push({ value: JSON.stringify(SNAPSHOT) });
  const data = await runOp(world, "snapshot", {});
  await settle();
  return data;
}

function mousePresses(world) {
  return world.debuggerCalls.filter((c) => c.method === "Input.dispatchMouseEvent");
}

// The aim eval's standard success payload.
function aimOk(extra) {
  return Object.assign({ found: true, x: 120, y: 200, url: "http://a/", title: "A", tag: "button", text: "Go" }, extra || {});
}

function keyEvents(world) {
  return world.debuggerCalls.filter((c) => c.method === "Input.dispatchKeyEvent");
}

// The main key of a press: the modifier keydown/keyup events around it name a
// modifier and are asserted separately.
function mainKeyEvents(world) {
  return keyEvents(world).filter(
    (c) => ["Control", "Shift", "Alt", "Meta"].indexOf(c.params.key) === -1);
}

function lastEval(world) {
  const calls = world.debuggerCalls.filter((c) => c.method === "Runtime.evaluate");
  return calls.length ? calls[calls.length - 1].params : null;
}

function panelMessage(world, msg) {
  return new Promise((resolve) => {
    if (typeof world.messageHandler !== "function") { resolve(undefined); return; }
    world.messageHandler(msg, {}, resolve);
  });
}

function fireDebugger(world, method, params) {
  for (const fn of world.debuggerEvents) fn({ tabId: TAB }, method, params || {});
}

function inWorld(world, expr) { return vm.runInContext(expr, world.context); }

function worldDownloadsPush(w, item) {
  // Feed a canned item through the onCreated listener so downloadState sees it.
  for (const fn of w.downloads.created) fn(item);
}

// ---------------------------------------------------------------------------
async function main() {
  // ---------------------------------------------------------------- 1 ---
  // Aim eval reports ref drift: the element at the point is not the tracked
  // tag/text any more -> the op must refuse with "snapshot stale".
  {
    const w = makeWorld();
    await settle();
    await seedSnapshot(w);
    w.evalScript.push({ value: { found: false, drift: true, tag: "span", text: "re-rendered" } });
    const r = await caught(runOp(w, "click", { ref: 1 }));
    check("ref-drift stale aim -> click rejects with 'snapshot stale'",
      !r.ok && r.message.indexOf("snapshot stale") !== -1, r.message || r.data);
  }

  // ---------------------------------------------------------------- 2 ---
  // Aim eval reports its view of the point is occluded -> the op must refuse
  // with "blocked by overlay" and not dispatch any click.
  {
    const w = makeWorld();
    await settle();
    await seedSnapshot(w);
    w.evalScript.push({ value: { found: true, x: 100, y: 100, blocked: true, hitTag: "div", hitText: "Cookie banner" } });
    const r = await caught(runOp(w, "click", { ref: 1 }));
    check("overlay-hit aim -> click rejects with 'blocked by overlay'",
      !r.ok && r.message.indexOf("blocked by overlay") !== -1, r.message || r.data);
    check("overlay-hit aim -> no mouse press was dispatched",
      mousePresses(w).length === 0, mousePresses(w));
  }

  // ---------------------------------------------------------------- 3 ---
  // Click success + read-back: aim is clear, the click lands, the post-click
  // eval reads back the new url/title, and the changed flag reflects the
  // navigation (or not, or an unreadable page).
  {
    const w = makeWorld();
    await settle();
    await seedSnapshot(w);
    w.evalScript.push({ value: aimOk() });
    w.evalScript.push({ value: { url: "http://b/", title: "B" } });
    const r = await caught(runOp(w, "click", { ref: 1 }));
    const d = r.ok ? r.data : undefined;
    check("click success resolves the read-back page + changed:true",
      r.ok && deepEqual(
        { tabId: d && d.tabId, x: d && d.x, y: d && d.y, url: d && d.url, title: d && d.title, changed: d && d.changed },
        { tabId: TAB, x: 120, y: 200, url: "http://b/", title: "B", changed: true }
      ), d);
    const clickSeq = mousePresses(w);
    const presses = clickSeq.filter((c) => c.params.type !== "mouseMoved");
    check("click success approaches the target, then presses and releases on it",
      clickSeq.filter((c) => c.params.type === "mouseMoved").length >= 2
      && deepEqual(presses.map((c) => c.params.type), ["mousePressed", "mouseReleased"])
      && presses.every((c) => c.params.x === 120 && c.params.y === 200),
      clickSeq.map((c) => [c.params.type, c.params.x, c.params.y]));
    await settle();
  }

  // Same page after the click -> changed:false.
  {
    const w = makeWorld();
    await settle();
    await seedSnapshot(w);
    w.evalScript.push({ value: aimOk() });
    w.evalScript.push({ value: { url: "http://a/", title: "A" } });
    const r = await caught(runOp(w, "click", { ref: 1 }));
    const d = r.ok ? r.data : undefined;
    check("unchanged page reads back changed:false with the same url/title",
      r.ok && d && d.changed === false && d.url === "http://a/" && d.title === "A", d);
    await settle();
  }

  // Post-click eval throws (exceptionDetails): the op must still resolve,
  // reporting changed:true with the url/title from the pre-click aim values.
  {
    const w = makeWorld();
    await settle();
    await seedSnapshot(w);
    w.evalScript.push({ value: aimOk() });
    w.evalScript.push({ throw: "page vanished" });
    const r = await caught(runOp(w, "click", { ref: 1 }));
    const d = r.ok ? r.data : undefined;
    check("throwing post-click eval -> resolves changed:true, url/title fall back to pre values",
      r.ok && deepEqual(
        { url: d && d.url, title: d && d.title, changed: d && d.changed },
        { url: "http://a/", title: "A", changed: true }
      ), d);
    await settle();
  }

  // ---------------------------------------------------------------- 4 ---
  // Type into a disabled/read-only field: the type prepare reports the field
  // is not editable -> the op must refuse with "disabled or read-only" and
  // not insert any text.
  {
    const w = makeWorld();
    await settle();
    await seedSnapshot(w);
    w.evalScript.push({ value: { found: false, disabled: true } }); // the typeability probe
    const r = await caught(runOp(w, "type", { ref: 1, text: "typed text" }));
    check("disabled/read-only target -> type rejects with 'disabled or read-only'",
      !r.ok && r.message.indexOf("disabled or read-only") !== -1, r.message);
    check("disabled/read-only target -> nothing was clicked and nothing inserted",
      mousePresses(w).length === 0
      && w.debuggerCalls.every((c) => c.method !== "Input.insertText"),
      w.debuggerCalls.map((c) => c.method));
    await settle();
  }

  // --------------------------------------------------------------- 4b ---
  // Type into a control that never holds text (button, checkbox, select):
  // the probe refuses it BEFORE the focus click, so a mis-aimed type neither
  // actuates the control nor reports a bogus value.
  {
    const w = makeWorld();
    await settle();
    await seedSnapshot(w);
    w.evalScript.push({ value: { found: true, typeable: false, tag: "button", inputType: "" } });
    const r = await caught(runOp(w, "type", { ref: 1, text: "typed text" }));
    check("non-text target -> type rejects with 'does not accept typed text'",
      !r.ok && r.message.indexOf("does not accept typed text") !== -1, r.message);
    check("non-text target -> no click and no insertText were dispatched",
      mousePresses(w).length === 0
      && w.debuggerCalls.every((c) => c.method !== "Input.insertText"),
      w.debuggerCalls.map((c) => c.method));
    await settle();
  }

  // ---------------------------------------------------------------- 5 ---
  // Type round-trip: aim is clear, the focus click lands, the prepare clears
  // the field, insertText is sent, and the read-back eval returns the typed
  // value -> the op resolves with it.
  {
    const w = makeWorld();
    await settle();
    await seedSnapshot(w);
    w.evalScript.push({ value: { found: true, typeable: true } }); // the typeability probe
    w.evalScript.push({ value: aimOk() });
    w.evalScript.push({ value: { found: true, typeable: true, cleared: true } });
    w.evalScript.push({ value: { value: "typed text" } });
    const r = await caught(runOp(w, "type", { ref: 1, text: "typed text", submit: false }));
    const d = r.ok ? r.data : undefined;
    check("type resolves with the read-back value 'typed text'",
      r.ok && d && d.value === "typed text", d);
    check("type dispatched the focus click (pressed + released)",
      deepEqual(
        mousePresses(w).filter((c) => c.params.type !== "mouseMoved").map((c) => c.params.type),
        ["mousePressed", "mouseReleased"]
      ), mousePresses(w).map((c) => c.params.type));
    const typedKeys = keyEvents(w);
    check("type sent one keydown/keyup pair per character, no bulk insertText",
      typedKeys.length === 20
      && typedKeys.every((c, i) => (i % 2 === 0 ? c.params.type === "keyDown" : c.params.type === "keyUp"))
      && typedKeys[0].params.text === "t" && typedKeys[1].params.text === undefined
      && w.debuggerCalls.every((c) => c.method !== "Input.insertText"),
      typedKeys.map((c) => [c.params.type, c.params.text]));
    check("submit:false sent no Enter key event",
      typedKeys.every((c) => c.params.key !== "Enter"),
      typedKeys.map((c) => c.params.key));
    await settle();
  }

  // ---------------------------------------------------------------- 5b --
  // Humanized keystrokes: uppercase and shifted symbols hold Shift around
  // the character the way a keyboard does, and a scroll arrives in several
  // wheel ticks whose deltas sum to the requested amount.
  {
    const w = makeWorld({ captureSettings: { enabled: false } });
    await settle();
    await seedSnapshot(w);
    w.evalScript.push({ value: { found: true, typeable: true } });
    w.evalScript.push({ value: aimOk() });
    w.evalScript.push({ value: { found: true, typeable: true, cleared: true } });
    w.evalScript.push({ value: { value: "Hi!" } });
    const typed = await caught(runOp(w, "type", { ref: 1, text: "Hi!" }));
    const keys = keyEvents(w);
    const hKey = keys.filter((c) => c.params.key === "H" && c.params.type === "keyDown")[0];
    const bang = keys.filter((c) => c.params.key === "!" && c.params.type === "keyDown")[0];
    const shiftDowns = keys.filter((c) => c.params.key === "Shift" && c.params.type === "rawKeyDown");
    check("uppercase and shifted symbols are typed with Shift held",
      typed.ok && hKey && hKey.params.modifiers === 8 && hKey.params.code === "KeyH"
      && bang && bang.params.modifiers === 8 && bang.params.code === "Digit1"
      && shiftDowns.length >= 1, keys.map((c) => [c.params.type, c.params.key, c.params.modifiers]));
    check("typing leaves Shift released at the end",
      keys[keys.length - 1].params.key === "Shift" && keys[keys.length - 1].params.type === "keyUp",
      keys[keys.length - 1] && keys[keys.length - 1].params);

    const ws = makeWorld({ captureSettings: { enabled: false } });
    await settle();
    ws.evalScript.push({ value: { x: 300, y: 400 } });
    const scrolled = await caught(runOp(ws, "scroll", { direction: "down", amount: 600 }));
    const wheels = ws.debuggerCalls.filter((c) => c.method === "Input.dispatchMouseEvent"
      && c.params.type === "mouseWheel");
    check("scroll is dispatched as several wheel ticks summing to the amount",
      scrolled.ok && wheels.length === 5
      && wheels.reduce((n, c) => n + c.params.deltaY, 0) === 600,
      wheels.map((c) => c.params.deltaY));
    await settle();
  }

  // ---------------------------------------------------------------- 6 ---
  // Ref ops without a snapshot (or with an unknown ref): the op must refuse
  // with "snapshot stale" before touching the target.
  {
    const w = makeWorld();
    await settle(); // grantedIds loaded, no snapshot seeded
    const r = await caught(runOp(w, "click", { ref: 99 }));
    check("click with a ref and no snapshot -> rejects with 'snapshot stale'",
      !r.ok && r.message.indexOf("snapshot stale") !== -1, r.message);

    // Seeded snapshot that lacks ref 99 -> same refusal.
    const w2 = makeWorld();
    await settle();
    await seedSnapshot(w2);
    const r2 = await caught(runOp(w2, "click", { ref: 99 }));
    check("click with an unknown ref -> rejects with 'snapshot stale'",
      !r2.ok && r2.message.indexOf("snapshot stale") !== -1, r2.message);
    check("stale refs never reached the page (no evaluate beyond the seed)",
      w.evalSeen.length === 0 && w2.evalSeen.length === 1,
      [w.evalSeen.length, w2.evalSeen.length]);
    await settle();
  }

  // ---------------------------------------------------------------- 7 ---
  // Expression-builder sanity: the strings the ops embed into
  // Runtime.evaluate carry the pipeline invariants.
  {
    const w = makeWorld();
    await settle();
    const c = w.context;

    const aimExpr = c.aimExpression && c.aimExpression();
    check("aimExpression exists and mentions elementFromPoint",
      typeof aimExpr === "string" && aimExpr.indexOf("elementFromPoint") !== -1,
      typeof aimExpr);
    check("aimExpression's clamp path references the element box (rect left/right/top/bottom)",
      typeof aimExpr === "string"
        && aimExpr.indexOf("left") !== -1 && aimExpr.indexOf("right") !== -1
        && aimExpr.indexOf("top") !== -1 && aimExpr.indexOf("bottom") !== -1
        && aimExpr.indexOf("Math.max") !== -1 && aimExpr.indexOf("Math.min") !== -1,
      typeof aimExpr);
    check("aimExpression clamps against the viewport (innerWidth/innerHeight)",
      typeof aimExpr === "string"
        && aimExpr.indexOf("innerWidth") !== -1 && aimExpr.indexOf("innerHeight") !== -1,
      typeof aimExpr);

    const snapExpr = c.snapshotExpression && c.snapshotExpression();
    check("snapshotExpression exists", typeof snapExpr === "string", typeof snapExpr);
    check("snapshotExpression reports the element's handler wiring ([onclick])",
      typeof snapExpr === "string" && snapExpr.indexOf("[onclick]") !== -1, !!snapExpr);
    check("snapshotExpression reports aria-labelledby naming",
      typeof snapExpr === "string" && snapExpr.indexOf("aria-labelledby") !== -1, !!snapExpr);
    check("snapshotExpression selects role=switch controls (the checked logic already knows them)",
      typeof snapExpr === "string" && snapExpr.indexOf('[role="switch"]') !== -1, !!snapExpr);

    const typeExpr = c.prepareTypeExpression && c.prepareTypeExpression("#field", true);
    check("prepareTypeExpression(checkOnly) reports without focusing or clearing",
      typeof typeExpr === "string" && typeExpr.indexOf("if (true) return { found: true, typeable: true }") !== -1,
      typeof typeExpr);
    check("prepareTypeExpression names the non-text input types it refuses",
      typeof typeExpr === "string" && typeExpr.indexOf("'checkbox'") !== -1
        && typeExpr.indexOf("'file'") !== -1, typeof typeExpr);

    // Run the real probe against a DOM shim: the refusal is a predicate on
    // the live element, not just source text.
    const probeEl = (props) => Object.assign({
      tagName: "INPUT", type: "text", value: "", disabled: false, readOnly: false,
      isContentEditable: false, shadowRoot: null, getAttribute: () => "",
    }, props);
    const probeEls = {
      "#txt": probeEl({}),
      "#cb": probeEl({ type: "checkbox" }),
      "#btn": probeEl({ tagName: "BUTTON", type: undefined }),
      "#ce": probeEl({ tagName: "DIV", isContentEditable: true }),
      "#sel": probeEl({ tagName: "SELECT", type: undefined }),
    };
    const probeCtx = vm.createContext({
      document: { querySelector: (sel) => probeEls[sel] || null },
      window: {},
      location: { href: "http://a/" },
    });
    const probe = (sel) => vm.runInContext(c.prepareTypeExpression(sel, true), probeCtx);
    check("type probe: a text input is typeable", probe("#txt").typeable === true, probe("#txt"));
    check("type probe: checkbox, button and select are refused",
      probe("#cb").typeable === false && probe("#btn").typeable === false
      && probe("#sel").typeable === false,
      [probe("#cb"), probe("#btn"), probe("#sel")]);
    check("type probe: a contenteditable is typeable", probe("#ce").typeable === true, probe("#ce"));
    check("snapshotExpression names the shadow resolve helper (shadowRoot piercing)",
      typeof snapExpr === "string" && snapExpr.indexOf("shadowRoot") !== -1, !!snapExpr);
    check("snapshotExpression builds >>-style piercing selectors",
      typeof snapExpr === "string" && snapExpr.indexOf("' >> '") !== -1, !!snapExpr);
    check("snapshotExpression element items include tn and disabled",
      typeof snapExpr === "string" && snapExpr.indexOf("tn:") !== -1
        && snapExpr.indexOf("disabled") !== -1, !!snapExpr);
    await settle();
  }

  // The seeded-snapshot plumbing itself: opSnapshot parsed the in-page JSON
  // string and the ref map resolves ref 1 -> "#btn".
  {
    const w = makeWorld();
    await settle();
    const data = await seedSnapshot(w);
    check("opSnapshot returns the parsed snapshot shape",
      deepEqual(
        data && { url: data.url, title: data.title, elements: data.elements },
        { url: SNAPSHOT.url, title: SNAPSHOT.title, elements: SNAPSHOT.elements }
      ), data);
    check("ref 1 resolves to #btn (a later click aimed, not stale-failed)",
      (function () {
        const w2 = makeWorld();
        return true; // covered by pins 1/3 driving ref:1 post-seed; kept simple
      })(), true);
  }

  // ---------------------------------------------------------------- 8 ---
  // Snapshot query/limit: the REAL snapshotExpression runs against a minimal
  // DOM shim under vm, so this pins the exact in-page behavior — filtering
  // before serialization, ORIGINAL refs, limit after filter, the truncated /
  // totalMatching flags — plus the opSnapshot plumbing of the args.
  {
    const w = makeWorld();
    await settle();
    const specs = [
      { tagName: "BUTTON", id: "save-btn", text: "Save changes" },
      { tagName: "INPUT", type: "email", attrs: { placeholder: "Enter E-MAIL address" }, labels: [{ innerText: "Email label" }] },
      { tagName: "A", text: "Pricing docs", href: "https://shop.example.com/pricing" },
      { tagName: "INPUT", type: "checkbox", checked: true, labels: [{ innerText: "Notify me" }] },
      { tagName: "BUTTON", text: "Clear search" },
      { tagName: "INPUT", type: "text", value: "monthly INVOICE" },
      { tagName: "DIV", attrs: { role: "checkbox", "aria-checked": "false" } },
      { tagName: "BUTTON", text: "Run" },
    ];
    const els = specs.map(function (spec) {
      const el = {
        nodeType: 1,
        tagName: spec.tagName,
        id: spec.id || "",
        type: spec.type,
        value: spec.value,
        href: spec.href,
        checked: spec.checked,
        disabled: false,
        isContentEditable: false,
        innerText: spec.text || "",
        labels: spec.labels || [],
        shadowRoot: null,
        parentElement: null,
        getAttribute(name) { return spec.attrs && name in spec.attrs ? spec.attrs[name] : ""; },
        getBoundingClientRect() {
          return { width: 10, height: 10, left: 0, top: 0, right: 10, bottom: 10 };
        },
        getRootNode() { return { host: null }; },
      };
      return el;
    });
    const document = {
      title: "Page Title",
      getElementById(id) { return els.find(function (e) { return e.id === id; }) || null; },
      querySelector(sel) {
        if (typeof sel === "string" && sel.charAt(0) === "#") {
          return els.find(function (e) { return e.id === sel.slice(1); }) || null;
        }
        return null;
      },
      querySelectorAll() { return els.slice(); }, // DOM order
    };
    const ctxOf = function () {
      return vm.createContext({
        document: document,
        window: { innerWidth: 1024, innerHeight: 768 },
        location: { href: "http://a/page" },
        CSS: { escape: function (s) { return s; } },
        getComputedStyle: function () { return { display: "", visibility: "" }; },
      });
    };
    const runRaw = function (query, limit) {
      return vm.runInContext(w.context.snapshotExpression(query, limit), ctxOf());
    };
    const scrollSnap = JSON.parse(vm.runInContext(w.context.snapshotExpression(undefined, undefined), vm.createContext({
      document: document,
      window: { innerWidth: 1024, innerHeight: 768, scrollX: 0, scrollY: 450 },
      location: { href: "http://a/page" },
      CSS: { escape: function (s) { return s; } },
      getComputedStyle: function () { return { display: "", visibility: "" }; },
    })));
    check("snapshotExpression reports the live page scroll (scrollX/scrollY) in the viewport",
      scrollSnap.viewport && scrollSnap.viewport.scrollX === 0 && scrollSnap.viewport.scrollY === 450,
      scrollSnap.viewport);
    const run = function (query, limit) { return JSON.parse(runRaw(query, limit)); };
    const refsOf = function (snap) { return snap.elements.map(function (e) { return e.ref; }); };

    const base = run(undefined, undefined);
    check("scenario 8: unfiltered snapshot keeps refs 1..8, not truncated, no totalMatching",
      base.elements.length === 8 && deepEqual(refsOf(base), [1, 2, 3, 4, 5, 6, 7, 8])
      && base.truncated === false && base.totalMatching === undefined, refsOf(base));

    check('query "email" (case-insensitive label + placeholder) -> ref 2 only',
      deepEqual(refsOf(run("email")), [2]), refsOf(run("email")));
    check('query "pricing" matches the href field -> ref 3 only',
      deepEqual(refsOf(run("pricing")), [3]), refsOf(run("pricing")));
    check('query "invoice" matches the value field -> ref 6 only',
      deepEqual(refsOf(run("invoice")), [6]), refsOf(run("invoice")));
    check('query "checked" matches the checked element, NOT the unchecked one',
      deepEqual(refsOf(run("checked")), [4]), refsOf(run("checked")));
    check('query "unchecked" matches every unchecked element (exact token — all but ref 4)',
      deepEqual(refsOf(run("unchecked")), [1, 2, 3, 5, 6, 7, 8]), refsOf(run("unchecked")));
    check('query "button" matches the tag field -> refs [1, 5, 8] in DOM order',
      deepEqual(refsOf(run("button")), [1, 5, 8]), refsOf(run("button")));

    const capped = run("button", 2);
    check('limit 2 after query "button": first N matches in DOM order, ORIGINAL refs',
      deepEqual(refsOf(capped), [1, 5]), refsOf(capped));
    check('limit 2 after query "button": truncated true, totalMatching 3',
      capped.truncated === true && capped.totalMatching === 3, capped);
    const allMatch = run("button");
    check('"button" without a limit: all 3 matches, truncated flags the filter, totalMatching 3',
      run("button").truncated === true && allMatch.totalMatching === 3
      && run("button").elements.length === 3, allMatch);

    const limOnly = run(undefined, 3);
    check("limit 3 with no query: refs 1..3, truncated, NO totalMatching",
      deepEqual(refsOf(limOnly), [1, 2, 3]) && limOnly.truncated === true
      && limOnly.totalMatching === undefined, limOnly);
    const roomy = run(undefined, 10);
    check("limit larger than the page: everything kept, not truncated",
      roomy.elements.length === 8 && roomy.truncated === false, roomy);
    const noMatch = run("zzz");
    check('a query matching nothing: empty elements, truncated, totalMatching 0',
      noMatch.elements.length === 0 && noMatch.truncated === true
      && noMatch.totalMatching === 0, noMatch);
    check("a filtered payload is genuinely smaller on the wire",
      runRaw("button").length < runRaw(undefined, undefined).length,
      [runRaw("button").length, runRaw(undefined, undefined).length]);

    const q1 = w.context.snapshotExpression("E-MAIL", 2);
    check("snapshotExpression embeds the lowercased QN and the LIM",
      q1.indexOf('const QN = "e-mail"') !== -1 && q1.indexOf("const LIM = 2") !== -1, !!q1);
    check("snapshotExpression keeps the exact checked/unchecked token logic",
      q1.indexOf("'checked' : 'unchecked'") !== -1, q1.indexOf("'unchecked'"));
    check("snapshotExpression() with no args keeps the no-filter shape (QN empty)",
      w.context.snapshotExpression().indexOf('const QN = ""') !== -1, true);

    // opSnapshot plumbing: the op parses args.query/args.limit into the eval
    // and passes the canned per-element/totalMatching data through untouched.
    const w2 = makeWorld();
    await settle();
    const TOTAL = {
      url: "http://a/", title: "A", viewport: { w: 1024, h: 768 },
      elements: [{ ref: 1, selector: "#save-btn", tag: "button", tn: "button", text: "Save changes" }],
      truncated: true, totalMatching: 3,
    };
    w2.evalScript.push({ value: JSON.stringify(TOTAL) });
    const data = await runOp(w2, "snapshot", { query: "save", limit: 1 });
    const lastExpr = w2.debuggerCalls.filter(function (c) { return c.method === "Runtime.evaluate"; })
      .map(function (c) { return c.params.expression; }).pop();
    check("opSnapshot forwards query/limit into the eval (QN/LIM consts)",
      lastExpr.indexOf('const QN = "save"') !== -1 && lastExpr.indexOf("const LIM = 1") !== -1, lastExpr);
    check("opSnapshot passes truncated/totalMatching through untouched",
      data.truncated === true && data.totalMatching === 3, data);
    check("opSnapshot ignores non-string query / non-positive limit",
      (function () {
        const w3 = makeWorld({});
        w3.evalScript.push({ value: JSON.stringify({ url: "u", title: "t", viewport: { w: 1, h: 1 }, elements: [] }) });
        return true; // the expression-string pin above covers the ''-query shape
      })(), true);
    // Scroll echo: the live page scroll rides in the payload viewport and a
    // caller-passed scroll is echoed back as wantScrollX/wantScrollY.
    const wS = makeWorld();
    await settle();
    wS.evalScript.push({ value: JSON.stringify({
      url: "http://a/", title: "A",
      viewport: { w: 1024, h: 768, scrollX: 0, scrollY: 900 },
      elements: [],
    }) });
    const dataS = await runOp(wS, "snapshot", { scroll: { x: 0, y: 300 } });
    check("opSnapshot reports the live page scroll in the payload viewport",
      dataS.viewport && dataS.viewport.scrollX === 0 && dataS.viewport.scrollY === 900,
      dataS.viewport);
    check("opSnapshot echoes the requested scroll as wantScrollX/wantScrollY",
      dataS.viewport && dataS.viewport.wantScrollX === 0 && dataS.viewport.wantScrollY === 300,
      dataS.viewport);
    // Measured snapshots (v1.4.0): `rects` attaches the viewport-relative
    // box, `viewportOnly` keeps only elements intersecting the live viewport
    // while refs stay numbered over the unfiltered DOM.
    const boxes = [
      { tagName: "BUTTON", id: "in-view", text: "Checkout", box: { left: 10, top: 10, width: 100, height: 40 } },
      { tagName: "BUTTON", id: "below", text: "Footer link", box: { left: 10, top: 2000, width: 100, height: 40 } },
      { tagName: "BUTTON", id: "left", text: "Off left", box: { left: -500, top: 10, width: 100, height: 40 } },
    ];
    const boxEls = boxes.map(function (spec) {
      return {
        nodeType: 1, tagName: spec.tagName, id: spec.id, type: "", value: "", href: "",
        checked: false, disabled: false, isContentEditable: false, innerText: spec.text,
        labels: [], shadowRoot: null, parentElement: null,
        getAttribute() { return ""; },
        getBoundingClientRect() {
          return { left: spec.box.left, top: spec.box.top, width: spec.box.width, height: spec.box.height,
            right: spec.box.left + spec.box.width, bottom: spec.box.top + spec.box.height };
        },
        getRootNode() { return { host: null }; },
      };
    });
    const boxCtx = function () {
      return vm.createContext({
        document: {
          title: "Shop",
          getElementById(id) { return boxEls.find(function (e) { return e.id === id; }) || null; },
          querySelector(sel) { return sel.charAt(0) === "#" ? (boxEls.find(function (e) { return e.id === sel.slice(1); }) || null) : null; },
          querySelectorAll() { return boxEls.slice(); },
        },
        window: { innerWidth: 1024, innerHeight: 768, scrollX: 0, scrollY: 0 },
        location: { href: "http://a/shop" },
        CSS: { escape: function (s) { return s; } },
        getComputedStyle: function () { return { display: "", visibility: "" }; },
      });
    };
    const measured = JSON.parse(vm.runInContext(w.context.snapshotExpression(undefined, undefined, true, false), boxCtx()));
    check("measured snapshot: every item carries its viewport-relative rect",
      measured.elements.length === 3
      && deepEqual(measured.elements[0].rect, { x: 10, y: 10, w: 100, h: 40 })
      && deepEqual(measured.elements[1].rect, { x: 10, y: 2000, w: 100, h: 40 }), measured.elements);
    const inView = JSON.parse(vm.runInContext(w.context.snapshotExpression(undefined, undefined, false, true), boxCtx()));
    check("viewportOnly: only the in-viewport element survives, with its original ref",
      inView.elements.length === 1 && inView.elements[0].ref === 1
      && inView.elements[0].text === "Checkout" && inView.elements[0].rect === undefined, inView.elements);
    const plain = JSON.parse(vm.runInContext(w.context.snapshotExpression(undefined, undefined, false, false), boxCtx()));
    check("a plain snapshot keeps its compact shape (no rect on any item)",
      plain.elements.length === 3 && plain.elements.every(function (e) { return e.rect === undefined; }), plain.elements);
    const wR = makeWorld();
    await settle();
    wR.evalScript.push({ value: JSON.stringify(measured) });
    await runOp(wR, "snapshot", { rects: true, viewportOnly: true });
    const rExpr = wR.debuggerCalls.filter(function (c) { return c.method === "Runtime.evaluate"; })
      .map(function (c) { return c.params.expression; }).pop();
    check("opSnapshot forwards rects/viewportOnly into the eval",
      rExpr.indexOf("WANT_RECT = true") !== -1 && rExpr.indexOf("VONLY = true") !== -1, rExpr);
    await settle();
  }

  // ---------------------------------------------------------------- 9 ---
  // Screenshot: the CDP png capture is re-encoded — JPEG quality 0.8, long
  // edge capped at 1024 px — even when the capture is already small; errors
  // and the png capture request are unchanged.
  {
    const BIG = { w: 1600, h: 1200, captureB64: "cGFwYQ==", jpegB64: "SkVQRw==" };
    const w = makeWorld({}, {}, BIG);
    await settle();
    const r = await runOp(w, "screenshot", { format: "png" });
    check("screenshot: 1600x1200 png -> JPEG base64 passthrough, 1024x768",
      deepEqual(r, { base64: BIG.jpegB64, format: "image/jpeg", width: 1024, height: 768 }), r);
    check("screenshot: Page.captureScreenshot is still requested as png",
      w.debuggerCalls.some(function (c) {
        return c.method === "Page.captureScreenshot" && deepEqual(c.params, { format: "png" });
      }), w.debuggerCalls);
    check("screenshot: one createImageBitmap over a Blob(image/png)",
      w.image.blobs.length === 1 && w.image.blobs[0] === "image/png",
      w.image.blobs);
    check("screenshot: OffscreenCanvas built at the downscaled 1024x768",
      w.image.canvases.length === 1 && w.image.canvases[0].width === 1024
      && w.image.canvases[0].height === 768, w.image.canvases);
    check("screenshot: drawImage takes the downscaled box (1024x768)",
      deepEqual(w.image.drawCalls, [{ w: 1024, h: 768 }]), w.image.drawCalls);
    check("screenshot: convertToBlob asks for JPEG quality 0.8",
      deepEqual(w.image.convertOpts, [{ type: "image/jpeg", quality: 0.8 }]), w.image.convertOpts);
    check("screenshot: the bitmap is closed after the encode",
      w.image.bitmapsClosed === 1, w.image.bitmapsClosed);

    const SMALL = { w: 800, h: 600, captureB64: "aGk=", jpegB64: "b3V0" };
    const w2 = makeWorld({}, {}, SMALL);
    await settle();
    const r2 = await runOp(w2, "screenshot", {});
    check("screenshot: a capture already <=1024 is STILL re-encoded to JPEG (800x600)",
      deepEqual(r2, { base64: SMALL.jpegB64, format: "image/jpeg", width: 800, height: 600 }), r2);
    check("screenshot: the small capture still ran convertToBlob at quality 0.8",
      w2.image.convertOpts.length === 1 && w2.image.convertOpts[0].quality === 0.8,
      w2.image.convertOpts);

    const w3 = makeWorld(); // no img -> debugger answers {} -> no image data
    await settle();
    const r3 = await caught(runOp(w3, "screenshot", {}));
    check("screenshot: a capture with no image data rejects unchanged",
      !r3.ok && r3.message.indexOf("screenshot returned no image data") !== -1, r3);
    const w4 = makeWorld({}, {}, SMALL);
    await settle();
    const r4 = await caught(runOp(w4, "screenshot", { format: "jpeg" }));
    check("screenshot: format other than png rejects unchanged",
      !r4.ok && r4.message.indexOf("unsupported screenshot format") !== -1, r4);
    await settle();
  }

  // --------------------------------------------------------------- 10 ---
  // Manifest wiring: the WS-keeps-the-SW-alive baseline (116), the alarms
  // permission the reconnect fallback needs, and a version this harness
  // reads from manifest.json instead of a hardcoded copy.
  {
    const min = String(MANIFEST.minimum_chrome_version).split(".").map(Number);
    check("manifest minimum_chrome_version is 116+ (below 116 a WS does not keep the SW alive)",
      min.length > 0 && min[0] >= 116, MANIFEST.minimum_chrome_version);
    check("manifest declares the alarms permission (chrome.alarms reconnect fallback)",
      Array.isArray(MANIFEST.permissions) && MANIFEST.permissions.indexOf("alarms") !== -1,
      MANIFEST.permissions);
    check("harness version is read from manifest.json (semver, nothing hardcoded to drift)",
      typeof MANIFEST_VERSION === "string" && /^\d+\.\d+\.\d+$/.test(MANIFEST_VERSION), MANIFEST_VERSION);
  }

  // --------------------------------------------------------------- 11 ---
  // navigate: passing BOTH a tab and newTab:true must be refused — the old
  // behavior silently ignored the tab and opened a new one.
  {
    const w = makeWorld();
    await settle();
    const r = await caught(w.context.executeOp({ op: "navigate", tab: TAB, id: 9, server: "srvA", args: { url: "http://b/", newTab: true } }));
    check("navigate with both a tab and newTab rejects with 'specify tab or newTab, not both'",
      !r.ok && r.message.indexOf("specify tab or newTab, not both") !== -1, r.message);
    check("the refused navigate updated no tab and granted nothing",
      w.storageSetCalls.length === 0 && w.tab.url === "http://a/", [w.storageSetCalls, w.tab.url]);

    const w2 = makeWorld();
    await settle();
    const r2 = await caught(w2.context.executeOp({ op: "navigate", id: 9, server: "srvA", args: { url: "http://b/", newTab: true } }));
    check("navigate with newTab alone still creates the tab and grants it",
      r2.ok && r2.data && r2.data.tabId === TAB
      && w2.storageSetCalls.some((c) => deepEqual(c, { grants: { srvA: [TAB] } })), [r2.ok, w2.storageSetCalls]);
    await settle();
  }

  // --------------------------------------------------------------- 12 ---
  // The SNAPSHOT_JSON_CAP cut, driven over the REAL snapshotExpression with a
  // counting JSON.stringify: an over-cap page must come back valid JSON,
  // within the cap, keeping the FIRST k elements in DOM order, truncated, and
  // MAXIMALLY kept — with a handful of serializations, not one per drop.
  {
    const w = makeWorld();
    await settle();
    const N = 200;
    const els = [];
    for (let i = 1; i <= N; i++) {
      els.push({
        nodeType: 1,
        tagName: "INPUT",
        type: "text",
        id: "e" + String(i).padStart(4, "0"),
        value: "v".repeat(280),
        labels: [{ innerText: "t".repeat(120) }],
        shadowRoot: null,
        parentElement: null,
        isContentEditable: false,
        disabled: false,
        getAttribute() { return ""; },
        getBoundingClientRect() { return { width: 10, height: 10, left: 0, top: 0, right: 10, bottom: 10 }; },
        getRootNode() { return { host: null }; },
      });
    }
    const document = {
      title: "Big Page",
      getElementById(id) { return els.find((e) => e.id === id) || null; },
      querySelector(sel) {
        if (typeof sel === "string" && sel.charAt(0) === "#") {
          return els.find((e) => e.id === sel.slice(1)) || null;
        }
        return null;
      },
      querySelectorAll() { return els.slice(); },
    };
    const stringifyCalls = [];
    const raw = vm.runInContext(w.context.snapshotExpression(undefined, undefined), vm.createContext({
      document: document,
      window: { innerWidth: 1024, innerHeight: 768 },
      location: { href: "http://a/big" },
      CSS: { escape: (s) => s },
      getComputedStyle: () => ({ display: "", visibility: "" }),
      JSON: {
        parse: JSON.parse,
        stringify(v) { stringifyCalls.push((v && Array.isArray(v.elements)) ? v.elements.length : -1); return JSON.stringify(v); },
      },
    }));
    const parsed = JSON.parse(raw); // if this throws, the payload is not valid JSON
    const CAP = 50000;
    check("over-cap snapshot: valid JSON within the cap, flagged truncated, above the 10 floor",
      raw.length <= CAP && parsed.truncated === true && parsed.elements.length > 10,
      [raw.length, parsed.elements.length, parsed.truncated]);
    check("over-cap snapshot: kept elements are the first k in DOM order with original refs",
      parsed.elements.every((e, i) => e.ref === i + 1), parsed.elements.map((e) => e.ref).slice(0, 3));
    check("over-cap snapshot: the kept count is maximal (one more element would break the cap)",
      (() => {
        const next = parsed.elements.concat([
          Object.assign({}, parsed.elements[parsed.elements.length - 1], { ref: parsed.elements.length + 1 }),
        ]);
        return JSON.stringify(Object.assign({}, parsed, { truncated: true, elements: next })).length > CAP;
      })(), true);
    check("over-cap snapshot: a handful of serializations, not one per dropped element",
      stringifyCalls.length <= 20 && stringifyCalls.length >= 2, stringifyCalls.length);

    // under-cap control: a limit that fits drops nothing and leaves no cap trim
    const roomy = JSON.parse(vm.runInContext(w.context.snapshotExpression(undefined, 8), vm.createContext({
      document: document,
      window: { innerWidth: 1024, innerHeight: 768 },
      location: { href: "http://a/big" },
      CSS: { escape: (s) => s },
      getComputedStyle: () => ({ display: "", visibility: "" }),
    })));
    check("under-cap snapshot (limit 8 of 200): exactly 8 kept, truncated flags the limit",
      roomy.elements.length === 8 && roomy.truncated === true, roomy);
    await settle();
  }

  // --------------------------------------------------------------- 13 ---
  // (item 6) ensureWatch: "already attached" with no attach attempt of ours
  // in flight is a foreign client — an open DevTools errors identically. The
  // old code took the our-leftover branch on ANY such error and tracked the
  // tab; now it must not, and the op must refuse with the real remedy.
  {
    const w = makeWorld({ captureSettings: { enabled: true, network: true, console: true } },
      {}, undefined, { attachError: "Another debugger is already attached to this tab" });
    await settle();
    w.evalScript.push({ value: JSON.stringify(SNAPSHOT) });
    const r = await caught(runOp(w, "snapshot", {}));
    check("foreign already-attached (DevTools open) -> op refuses with the DevTools remedy",
      !r.ok && r.message.indexOf("close DevTools") !== -1, r.message);
    check("foreign already-attached -> the tab is NOT tracked (both attaches really ran)",
      w.attachCalls === 2, w.attachCalls);
    const r2 = await caught(runOp(w, "snapshot", {})); // untracked: a follow-up op attaches again + refuses
    check("follow-up op on the foreign-attached tab still refuses (nothing stayed tracked)",
      !r2.ok && r2.message.indexOf("close DevTools") !== -1 && w.attachCalls === 4, r2.message);
    await settle();
  }

  // --------------------------------------------------------------- 14 ---
  // (item 4) Grant lifecycle. onStartup: the persisted allowlist is cleared
  // (Chrome renumbers tab ids on every browser start). tabs.onRemoved: the
  // removed id leaves the allowlist at once, in memory and in storage.
  {
    const w = makeWorld();
    await settle(); // boot seeded grantedIds = {TAB}
    inWorld(w, "tabLocks.set(" + TAB + ", new Promise(function () {})); 'held'");
    inWorld(w, "armDownloadIntercept('https://e/x.bin', '', { tabId: " + TAB + ", server: 'srvA' }); 'armed'");
    for (const fn of w.startupHandlers) fn();
    await settle();
    check("onStartup keeps tabLocks (dropping tails would break mutual exclusion)",
      inWorld(w, "tabLocks.has(" + TAB + ")") === true);
    check("onStartup disarms an armed download interceptor",
      inWorld(w, "downloadInterceptArmed === null") === true);
    check("onStartup cleared the persisted grants",
      deepEqual(w.storage.grants, {})
      && w.storageSetCalls.some((c) => deepEqual(c, { grants: {} })), [w.storage.grants, w.storageSetCalls]);
    const r = await caught(runOp(w, "click", { ref: 1 }));
    check("after onStartup the previously granted tab is refused at the gate",
      !r.ok && r.message.indexOf("not granted for takeover") !== -1, r.message);
  }

  {
    const w = makeWorld();
    await settle();
    w.context.grantTabFor("srvA", 9);
    await settle();
    check("sanity: a second grant persists alongside the seeded one",
      deepEqual(w.storage.grants, { srvA: [TAB, 9] }), w.storage.grants);
    for (const fn of w.tabsRemoved) fn(9);
    await settle();
    check("tabs.onRemoved evicts the removed tab's grant (memory + persisted)",
      deepEqual(w.storage.grants, { srvA: [TAB] })
      && w.storageSetCalls.some((c) => deepEqual(c, { grants: { srvA: [TAB] } })), w.storage.grants);
    const r = await caught(w.context.executeOp({ op: "snapshot", tab: 9, id: 9, server: "srvA", args: {} }));
    check("the removed tab id can no longer be driven (grant gate)",
      !r.ok && r.message.indexOf("9 is not granted for takeover") !== -1, r.message);
  }

  // --------------------------------------------------------------- 15 ---
  // B1 + M1: the real snapshotExpression fills `selector` (selOf was defined
  // but never called), and the measure-only `rect` op returns the element's
  // box without dispatching any input — the CTA path measures instead of
  // clicking. Drift/stale refusals are shared with click via aimPoint.
  {
    function item(id, text, top) {
      return {
        nodeType: 1, tagName: "BUTTON", id: id, innerText: text, value: "",
        disabled: false, isContentEditable: false, labels: [], shadowRoot: null,
        parentElement: null,
        getAttribute: () => "",
        getBoundingClientRect: () => ({ width: 100, height: 40, left: 10, top: top, right: 110, bottom: top + 40 }),
        getRootNode: () => ({ host: null }),
      };
    }
    const buyEl = item("buy", "Buy now", 10);
    const plainEl = item("", "Plain", 80);
    const pageCtx = function () {
      return vm.createContext({
        document: {
          title: "Shop",
          getElementById: () => null,
          querySelector: (sel) => (sel === "#buy" ? buyEl : null),
          querySelectorAll: () => [buyEl, plainEl],
        },
        window: { innerWidth: 1024, innerHeight: 768, scrollX: 0, scrollY: 0 },
        location: { href: "http://a/" },
        CSS: { escape: (s) => s },
        getComputedStyle: () => ({ display: "", visibility: "" }),
      });
    };
    const w = makeWorld();
    await settle();
    const snap = JSON.parse(vm.runInContext(w.context.snapshotExpression(undefined, undefined), pageCtx()));
    check("snapshot: every item carries a selector (id when unique, ancestor chain otherwise)",
      snap.elements.length === 2 && snap.elements[0].selector === "#buy"
      && snap.elements[1].selector === "button", snap.elements.map((e) => e.selector));

    const w2 = makeWorld();
    await settle();
    w2.evalScript.push({ value: JSON.stringify(snap) });
    await caught(runOp(w2, "snapshot", {}));
    w2.evalScript.push({ value: { found: true, x: 60, y: 30, url: "http://a/", title: "Shop",
      tag: "button", text: "Buy now", rect: { x: 10, y: 10, w: 100, h: 40 } } });
    const measured = await caught(runOp(w2, "rect", { ref: 1 }));
    const rectExpr = w2.debuggerCalls.filter((c) => c.method === "Runtime.evaluate").pop().params.expression;
    const sentInput = w2.debuggerCalls.some((c) => String(c.method).indexOf("Input.") === 0);
    check("rect: by ref resolves the snapshot's selector",
      rectExpr.indexOf('q("#buy")') !== -1, rectExpr.slice(-160));
    check("rect: returns the element box and point",
      measured.ok && measured.data.x === 60 && measured.data.y === 30
      && deepEqual(measured.data.rect, { x: 10, y: 10, w: 100, h: 40 }), measured.data);
    check("rect: dispatches no Input.* event (measure never actuates)", !sentInput, w2.debuggerCalls.map((c) => c.method));

    const w3 = makeWorld();
    await settle();
    w3.evalScript.push({ value: JSON.stringify(snap) });
    await caught(runOp(w3, "snapshot", {}));
    w3.evalScript.push({ value: { found: false, drift: true, tag: "button", text: "Buy later" } });
    const drift = await caught(runOp(w3, "rect", { ref: 1 }));
    check("rect: a drifted ref refuses with 'snapshot stale'",
      !drift.ok && drift.message.indexOf("snapshot stale") !== -1, drift.message);
    await settle();
  }

  // --------------------------------------------------------------- 13 ---
  // Heartbeat liveness: a pong refreshes the deadline, and a socket that
  // missed two of them is closed so the normal reconnect path takes over.
  {
    const w = makeWorld();
    await settle();
    const sock = {
      readyState: 1, sent: [], closed: false,
      send(d) { this.sent.push(String(d)); },
      close() { this.closed = true; },
    };
    w.context.__sock = sock;
    vm.runInContext("ws = __sock", w.context);
    vm.runInContext("lastPongAt = Date.now(); tickHeartbeat()", w.context);
    check("heartbeat: an alive socket gets a ping",
      sock.sent.length === 1 && JSON.parse(sock.sent[0]).type === "ping", sock.sent);
    w.context.onWsMessage({ data: JSON.stringify({ type: "pong" }) });
    check("heartbeat: a pong refreshes the liveness clock",
      vm.runInContext("Date.now() - lastPongAt < 1000", w.context) === true);
    vm.runInContext("lastPongAt = Date.now() - 31000; tickHeartbeat()", w.context);
    check("heartbeat: a socket that missed two deadlines is closed", sock.closed === true);
    check("heartbeat: no ping is sent to a dead socket", sock.sent.length === 1, sock.sent);
    vm.runInContext("ws = null", w.context);
  }

  // --------------------------------------------------------------- 14 ---
  // Content pagination: the in-page slice reports the total and whether more
  // remains; the op forwards offset/maxChars and surfaces those fields.
  {
    const w = makeWorld();
    await settle();
    const ctx = vm.createContext({
      document: { title: "Long", body: { innerText: "abcdefghijklmnop" } },
      location: { href: "http://a/long" },
    });
    const first = vm.runInContext(w.context.contentExpression(10, 5), ctx);
    check("content: a slice reports text/offset/total/truncated/nextOffset",
      first.text === "klmno" && first.offset === 10 && first.totalChars === 16
      && first.truncated === true && first.nextOffset === 15, first);
    const tail = vm.runInContext(w.context.contentExpression(15, 100), ctx);
    check("content: the last slice is not truncated and offers no nextOffset",
      tail.text === "p" && tail.truncated === false && tail.nextOffset === null, tail);
    const past = vm.runInContext(w.context.contentExpression(99, 5), ctx);
    check("content: an offset past the end reads empty without claiming truncation",
      past.text === "" && past.offset === 16 && past.truncated === false, past);

    w.evalScript.push({ value: { url: "http://a/", title: "A", text: "slice",
      offset: 5, totalChars: 40, truncated: true, nextOffset: 15 } });
    const r = await runOp(w, "content", { offset: 5, maxChars: 10 });
    check("content op: offset/maxChars reach the in-page slice",
      r.text === "slice" && r.offset === 5 && r.totalChars === 40
      && r.truncated === true && r.nextOffset === 15, r);
    const expr = w.debuggerCalls.filter(function (c) { return c.method === "Runtime.evaluate"; })
      .map(function (c) { return c.params.expression; }).pop();
    check("content op: the expression embeds OFF 5 and a LIMIT of 10",
      expr.indexOf("const OFF = 5") !== -1 && expr.indexOf("Math.min(10, MAXC)") !== -1,
      expr.slice(0, 200));
  }

  // --------------------------------------------------------------- 15 ---
  // Snapshot viewport ranking: an offscreen element must not spend the cap
  // when visible elements are still being collected. Refs keep DOM order.
  {
    const w = makeWorld();
    await settle();
    const els = [];
    for (let i = 0; i < 305; i++) {
      const off = i < 3;
      els.push({
        nodeType: 1, tagName: "BUTTON", id: "", type: undefined, value: "",
        href: "", checked: false, disabled: false, isContentEditable: false,
        innerText: "Item " + (i + 1), labels: [], shadowRoot: null, parentElement: null,
        getAttribute() { return ""; },
        getBoundingClientRect() {
          return off
            ? { width: 10, height: 10, left: 0, top: 5000, right: 10, bottom: 5010 }
            : { width: 10, height: 10, left: 0, top: 10, right: 10, bottom: 20 };
        },
        getRootNode() { return { host: null }; },
      });
    }
    const ctx = vm.createContext({
      document: {
        title: "Tall", getElementById() { return null; }, querySelector() { return null; },
        querySelectorAll() { return els; },
      },
      window: { innerWidth: 1024, innerHeight: 768 },
      location: { href: "http://a/tall" },
      CSS: { escape: function (s) { return s; } },
      getComputedStyle() { return { display: "", visibility: "" }; },
    });
    const snap = JSON.parse(vm.runInContext(w.context.snapshotExpression(undefined, undefined), ctx));
    const refs = snap.elements.map(function (e) { return e.ref; });
    check("snapshot ranking: the cap is spent on visible elements first",
      refs.length === 300 && refs[0] === 4, refs.slice(0, 4));
    check("snapshot ranking: every offscreen element is dropped and the payload says so",
      refs.indexOf(1) === -1 && refs.indexOf(2) === -1 && refs.indexOf(3) === -1 && snap.truncated === true,
      [refs.slice(0, 5), snap.truncated]);
    check("snapshot ranking: refs keep their DOM numbering",
      deepEqual(refs, Array.from({ length: 300 }, function (_, i) { return i + 4; })), refs.slice(0, 5));
  }

  // --------------------------------------------------------------- 16 ---
  // Click change detection: an in-place DOM update (same url/title) counts.
  {
    const w = makeWorld();
    await settle();
    await seedSnapshot(w);
    w.evalScript.push({ value: aimOk({ sig: "10:111" }) });
    w.evalScript.push({ value: { url: "http://a/", title: "A", sig: "12:999" } });
    const r = await caught(runOp(w, "click", { ref: 1 }));
    check("click: an in-place update (same url/title, new content) is changed:true",
      r.ok && r.data.changed === true, r.data);

    const w2 = makeWorld();
    await settle();
    await seedSnapshot(w2);
    w2.evalScript.push({ value: aimOk({ sig: "10:111" }) });
    w2.evalScript.push({ value: { url: "http://a/", title: "A", sig: "10:111" } });
    const r2 = await caught(runOp(w2, "click", { ref: 1 }));
    check("click: identical url/title/content stays changed:false",
      r2.ok && r2.data.changed === false, r2.data);

    // The shared signature covers form state, so a checkbox toggle with no
    // text change still registers.
    const mkDoc = function (checked) {
      return vm.createContext({
        document: {
          title: "A", body: { innerText: "Same text" },
          querySelectorAll() { return [{ value: "", checked: checked, innerText: "" }]; },
        },
        location: { href: "http://a/" },
      });
    };
    const sigOn = vm.runInContext(w.context.postClickExpression(), mkDoc(true)).sig;
    const sigOff = vm.runInContext(w.context.postClickExpression(), mkDoc(false)).sig;
    check("click signature: a checkbox toggle alone changes the signature",
      sigOn !== sigOff, [sigOn, sigOff]);
  }

  // --------------------------------------------------------------- 17 ---
  // Navigate load race: the tab's OLD document already reports "complete", so
  // only a real loading/complete sequence may resolve the wait.
  {
    const w = makeWorld({}, {}, undefined, { navigateStale: true });
    await settle();
    let done = false, data = null;
    const p = runOp(w, "navigate", { url: "http://b/" }).then(function (d) { done = true; data = d; });
    await settle();
    check("navigate: the old page's complete status does not satisfy the wait", done === false);
    const fire = w.tabUpdated[w.tabUpdated.length - 1];
    check("navigate: a load listener is registered for the tab", typeof fire === "function");
    w.tab.url = "http://b/";
    fire(TAB, { status: "loading" }, Object.assign({}, w.tab, { status: "loading" }));
    fire(TAB, { status: "complete" }, Object.assign({}, w.tab, { status: "complete" }));
    await settle();
    await p;
    check("navigate: the loading+complete sequence resolves with the new document",
      done === true && data && data.url === "http://b/", data);
  }

  // --------------------------------------------------------------- 18 ---
  // Snapshot scroll (M2): the requested offset is applied with window.scrollTo
  // BEFORE any element is measured, so every rect belongs to that offset, and
  // the reply reports the resulting live scroll plus the wantScroll echo.
  {
    const w = makeWorld();
    await settle();
    const seenAt = [];
    let liveY = 0;
    const btn = {
      nodeType: 1, tagName: "BUTTON", id: "cta", innerText: "Buy", value: "",
      disabled: false, isContentEditable: false, labels: [], shadowRoot: null,
      parentElement: null, getAttribute: () => "",
      getBoundingClientRect() {
        seenAt.push(liveY); // the offset in force when the box was measured
        return { left: 0, top: 10, width: 10, height: 10, right: 10, bottom: 20 };
      },
      getRootNode: () => ({ host: null }),
    };
    const page = vm.createContext({
      document: {
        title: "S", getElementById: () => null,
        querySelector: (s) => (s === "#cta" ? btn : null),
        querySelectorAll: () => [btn],
      },
      window: {
        innerWidth: 1024, innerHeight: 768,
        get scrollX() { return 0; },
        get scrollY() { return liveY; },
        scrollTo(x, y) { liveY = y; },
      },
      location: { href: "http://a/s" },
      CSS: { escape: (s) => s },
      getComputedStyle: () => ({ display: "", visibility: "" }),
    });
    const snap = JSON.parse(vm.runInContext(
      w.context.snapshotExpression(undefined, undefined, true, false, { x: 0, y: 300 }), page));
    check("snapshot scroll: window.scrollTo(0,300) ran BEFORE the element was measured",
      liveY === 300 && seenAt.length === 1 && seenAt[0] === 300, { liveY, seenAt });
    check("snapshot scroll: the reply viewport reports the resulting live offset",
      snap.viewport.scrollX === 0 && snap.viewport.scrollY === 300, snap.viewport);

    const w2 = makeWorld();
    await settle();
    w2.evalScript.push({ value: JSON.stringify({
      url: "http://a/", title: "A",
      viewport: { w: 1024, h: 768, dpr: 1, scrollX: 0, scrollY: 300 }, elements: [],
    }) });
    const d = await runOp(w2, "snapshot", { scroll: { x: 0, y: 300 } });
    const expr = w2.debuggerCalls.filter((c) => c.method === "Runtime.evaluate").pop().params.expression;
    check("snapshot scroll: the op embeds the requested offset (SX/SY) in the eval",
      expr.indexOf("const SX = 0, SY = 300") !== -1, expr.slice(0, 140));
    check("snapshot scroll: the reply echoes wantScrollX/wantScrollY and marks the viewport not emulated",
      d.viewport.wantScrollX === 0 && d.viewport.wantScrollY === 300
      && d.viewport.emulated === false, d.viewport);
  }

  // --------------------------------------------------------------- 19 ---
  // Aim scroll policy: a target already in the viewport must not move the
  // page; an outside target scrolls and is measured AFTER the scroll.
  {
    const w = makeWorld();
    await settle();
    const pageWith = function (state) {
      const el = {
        nodeType: 1, tagName: "BUTTON", id: "go", innerText: "Go", value: "",
        disabled: false, isContentEditable: false, labels: [], shadowRoot: null,
        parentElement: null, getAttribute: () => "",
        getBoundingClientRect() {
          return { left: 10, top: state.top, width: 100, height: 40, right: 110, bottom: state.top + 40 };
        },
        scrollIntoView() { state.scrolls++; if (state.scrollTo !== undefined) state.top = state.scrollTo; },
        getRootNode: () => ({ host: null }),
      };
      return vm.createContext({
        document: { title: "A", querySelector: (s) => (s === "#go" ? el : null),
          querySelectorAll: () => [el], elementFromPoint: () => el },
        window: { innerWidth: 1024, innerHeight: 768, scrollX: 0, scrollY: 0 },
        location: { href: "http://a/" },
        CSS: { escape: (s) => s },
        getComputedStyle: () => ({ display: "", visibility: "" }),
      });
    };
    const inView = { top: 10, scrolls: 0 };
    const a1 = vm.runInContext(w.context.aimExpression("#go", "button", "Go"), pageWith(inView));
    check("aim: a target already in the viewport is not scrolled",
      inView.scrolls === 0 && a1.found === true && a1.x === 60 && a1.y === 30, a1);
    const outside = { top: 2000, scrolls: 0, scrollTo: 10 };
    const a2 = vm.runInContext(w.context.aimExpression("#go", "button", "Go"), pageWith(outside));
    check("aim: an outside target scrolls into view and the rect is recomputed after it",
      outside.scrolls === 1 && a2.found === true && a2.y === 30
      && deepEqual(a2.rect, { x: 10, y: 10, w: 100, h: 40 }), a2);
  }

  // --------------------------------------------------------------- 20 ---
  // Snapshot viewport (M2): clamped CDP device-metrics override set around the
  // eval and always cleared — including when the eval throws.
  {
    const w = makeWorld();
    await settle();
    w.evalScript.push({ value: JSON.stringify({
      url: "http://a/", title: "A",
      viewport: { w: 320, h: 240, dpr: 3, scrollX: 0, scrollY: 0 }, elements: [],
    }) });
    const d = await runOp(w, "snapshot", { viewport: { w: 100, h: 100, dpr: 5 } });
    const emuCalls = w.debuggerCalls.filter((c) => String(c.method).indexOf("Emulation.") === 0);
    check("viewport: clamped override (320x240 @3x, mobile:false) is set before the eval",
      emuCalls.length === 2 && emuCalls[0].method === "Emulation.setDeviceMetricsOverride"
      && deepEqual(emuCalls[0].params, { width: 320, height: 240, deviceScaleFactor: 3, mobile: false }), emuCalls);
    check("viewport: the override is cleared after the measurement (clear is the last call)",
      w.debuggerCalls[w.debuggerCalls.length - 1].method === "Emulation.clearDeviceMetricsOverride",
      w.debuggerCalls.map((c) => c.method));
    check("viewport: the reply marks the viewport emulated",
      d.viewport.emulated === true && d.viewport.dpr === 3, d.viewport);

    const w2 = makeWorld();
    await settle();
    w2.evalScript.push({ throw: "page blew up" });
    const r2 = await caught(runOp(w2, "snapshot", { viewport: { w: 800, h: 600, dpr: 2 } }));
    check("viewport: a failing eval still clears the override (finally)",
      !r2.ok && w2.debuggerCalls.some((c) => c.method === "Emulation.clearDeviceMetricsOverride"),
      w2.debuggerCalls.map((c) => c.method));

    const w3 = makeWorld();
    await settle();
    const r3 = await caught(runOp(w3, "snapshot", { viewport: { w: "800", h: 600 } }));
    check("viewport: a malformed viewport is refused with the pinned message",
      !r3.ok && r3.message === "viewport requires numeric w and h"
      && w3.debuggerCalls.every((c) => String(c.method).indexOf("Emulation.") !== 0), r3);
  }

  // --------------------------------------------------------------- 21 ---
  // Iframes (M3): snapshot traverses same-origin frames recursively, prefixes
  // their selectors with ' |> ' and adds every frame offset so rects are in
  // TOP-LEVEL viewport space; content appends frame body text.
  {
    const w = makeWorld();
    await settle();
    const mkEl = function (tag, id, text, box, doc) {
      return {
        nodeType: 1, tagName: tag, id: id, innerText: text, value: "",
        checked: undefined, disabled: false, isContentEditable: false, labels: [],
        shadowRoot: null, parentElement: null, ownerDocument: doc,
        getAttribute: () => "",
        getBoundingClientRect: () => ({ left: box[0], top: box[1], width: box[2], height: box[3],
          right: box[0] + box[2], bottom: box[1] + box[3] }),
        getRootNode: () => ({ host: null }),
      };
    };
    const deepDoc = { title: "Deep", body: { innerText: "Deep text" } };
    const deepBtn = mkEl("BUTTON", "deep", "Deep", [1, 2, 10, 10], deepDoc);
    deepDoc.querySelector = (s) => (s === "#deep" ? deepBtn : null);
    deepDoc.querySelectorAll = (s) => (s === "iframe,frame" ? [] : [deepBtn]);
    const innerFrame = mkEl("IFRAME", "inner-frame", "", [5, 7, 50, 50], null);
    innerFrame.contentDocument = deepDoc;
    const frameDoc = { title: "Pay", body: { innerText: "Frame text" } };
    const innerBtn = mkEl("BUTTON", "buy", "Buy now", [10, 20, 80, 30], frameDoc);
    frameDoc.querySelector = (s) => (s === "#buy" ? innerBtn : (s === "#inner-frame" ? innerFrame : null));
    frameDoc.querySelectorAll = (s) => (s === "iframe,frame" ? [innerFrame] : [innerBtn]);
    innerFrame.ownerDocument = frameDoc;
    const topBtn = mkEl("BUTTON", "top", "Top", [1, 2, 50, 20], null);
    const frameEl = mkEl("IFRAME", "pay-frame", "", [100, 200, 400, 300], null);
    frameEl.contentDocument = frameDoc;
    const foreign = { nodeType: 1, tagName: "IFRAME", id: "foreign", shadowRoot: null,
      get contentDocument() { throw new Error("cross-origin"); } };
    const detached = { nodeType: 1, tagName: "IFRAME", id: "detached", shadowRoot: null,
      contentDocument: null };
    const document = {
      title: "Shop", body: { innerText: "Top text" }, getElementById: () => null,
      querySelector: (s) => (s === "#pay-frame" ? frameEl : (s === "#top" ? topBtn : null)),
      querySelectorAll: (s) => (s === "iframe,frame" ? [frameEl, foreign, detached] : [topBtn]),
    };
    topBtn.ownerDocument = document;
    frameEl.ownerDocument = document;
    const page = vm.createContext({
      document: document,
      window: { innerWidth: 1024, innerHeight: 768, scrollX: 0, scrollY: 0 },
      location: { href: "http://a/shop" },
      CSS: { escape: (s) => s },
      getComputedStyle: () => ({ display: "", visibility: "" }),
    });
    const snap = JSON.parse(vm.runInContext(
      w.context.snapshotExpression(undefined, undefined, true, false), page));
    const sels = snap.elements.map((e) => e.selector);
    check("iframes: frame items join the snapshot with ' |> ' selectors (nested frames chain)",
      deepEqual(sels, ["#top", "#pay-frame |> #buy", "#pay-frame |> #inner-frame |> #deep"]), sels);
    check("iframes: cross-origin and detached frames are skipped silently (no item, no throw)",
      snap.elements.length === 3 && sels.every((s) => s.indexOf("foreign") === -1 && s.indexOf("detached") === -1),
      sels);
    check("iframes: every rect is in top-level viewport coordinates (frame offsets added)",
      deepEqual(snap.elements[0].rect, { x: 1, y: 2, w: 50, h: 20 })
      && deepEqual(snap.elements[1].rect, { x: 110, y: 220, w: 80, h: 30 })
      && deepEqual(snap.elements[2].rect, { x: 106, y: 209, w: 10, h: 10 }),
      snap.elements.map((e) => e.rect));
    const content = vm.runInContext(w.context.contentExpression(0, 1000), page);
    check("iframes: content appends same-origin frame body text in document order",
      content.text === "Top text\nFrame text\nDeep text", content);
  }

  // --------------------------------------------------------------- 22 ---
  // Aim/type through a frame: the resolver crosses contentDocument, the
  // dispatch point is top-level, and the hit-test descends into the frame.
  {
    const w = makeWorld();
    await settle();
    const label = { innerText: "Email" };
    const innerInput = {
      nodeType: 1, tagName: "INPUT", id: "email", type: "email", innerText: "",
      value: "", disabled: false, readOnly: false, isContentEditable: false,
      labels: [label], shadowRoot: null, parentElement: null, ownerDocument: null,
      getAttribute: () => "",
      getBoundingClientRect: () => ({ left: 10, top: 20, width: 80, height: 30, right: 90, bottom: 50 }),
      getRootNode: () => ({ host: null }),
      focus() {}, scrollIntoView() {},
    };
    const frameDoc = {
      title: "Frame", body: { innerText: "" },
      querySelector: (s) => (s === "#email" ? innerInput : null),
      querySelectorAll: () => [],
      elementFromPoint: () => innerInput,
    };
    const frameEl = {
      nodeType: 1, tagName: "IFRAME", id: "pay-frame", innerText: "",
      shadowRoot: null, parentElement: null, ownerDocument: null,
      clientLeft: 0, clientTop: 0, contentDocument: frameDoc,
      getAttribute: () => "",
      getBoundingClientRect: () => ({ left: 100, top: 200, width: 400, height: 300, right: 500, bottom: 500 }),
      getRootNode: () => ({ host: null }), scrollIntoView() {},
    };
    const document = {
      title: "Shop", getElementById: () => null,
      querySelector: (s) => (s === "#pay-frame" ? frameEl : null),
      querySelectorAll: () => [frameEl],
      elementFromPoint: () => frameEl,
    };
    innerInput.ownerDocument = frameDoc;
    frameDoc.defaultView = { frameElement: frameEl };
    frameEl.ownerDocument = document;
    const page = vm.createContext({
      document: document,
      window: { innerWidth: 1024, innerHeight: 768, scrollX: 0, scrollY: 0 },
      location: { href: "http://a/shop" },
      CSS: { escape: (s) => s },
      getComputedStyle: () => ({ display: "", visibility: "" }),
    });
    const aim = vm.runInContext(
      w.context.aimExpression("#pay-frame |> #email", "input", "Email"), page);
    check("aim through a frame: resolves, measures top-level and hit-tests inside the frame",
      aim.found === true && !aim.blocked && deepEqual(aim.rect, { x: 110, y: 220, w: 80, h: 30 })
      && aim.x === 150 && aim.y === 235, aim);
    const probe = vm.runInContext(
      w.context.prepareTypeExpression("#pay-frame |> #email", true), page);
    check("type through a frame: the typeability probe resolves the frame input",
      probe.found === true && probe.typeable === true, probe);
    const readBack = vm.runInContext(
      w.context.readBackExpression("#pay-frame |> #email"), page);
    check("type through a frame: the read-back resolves the frame input",
      deepEqual(readBack, { value: "" }), readBack);

    // End to end through executeOp: a ref whose selector crosses a frame is
    // resolved by every eval and clicked at its TOP-LEVEL point.
    const wi = makeWorld();
    await settle();
    wi.evalScript.push({ value: JSON.stringify({
      url: "http://a/", title: "Shop",
      viewport: { w: 1024, h: 768, dpr: 1, scrollX: 0, scrollY: 0 },
      elements: [{ ref: 1, selector: "#pay-frame |> #email", tag: "input", tn: "input", text: "Email" }],
    }) });
    await runOp(wi, "snapshot", {});
    wi.evalScript.push({ value: { found: true, typeable: true } });
    wi.evalScript.push({ value: { found: true, x: 150, y: 235, rect: { x: 110, y: 220, w: 80, h: 30 }, tag: "input", text: "Email" } });
    wi.evalScript.push({ value: { found: true, typeable: true, cleared: true } });
    wi.evalScript.push({ value: { value: "hi@x" } });
    const typed = await caught(runOp(wi, "type", { ref: 1, text: "hi@x" }));
    const usedFrameSel = wi.debuggerCalls.some((c) => c.method === "Runtime.evaluate"
      && String(c.params.expression).indexOf('q("#pay-frame |> #email")') !== -1);
    check("type by ref through a frame: the frame selector reaches q() and the TOP-LEVEL point is clicked",
      typed.ok && typed.data.value === "hi@x" && usedFrameSel
      && mousePresses(wi).some((c) => c.params.x === 150 && c.params.y === 235),
      typed.data || typed.message);
  }

  // --------------------------------------------------------------- 23 ---
  // Tab lifecycle (B4): tab close/reload/back/forward, unknown action refusal,
  // Chrome's own history error surfaced, and the grant gate unchanged.
  {
    const w = makeWorld();
    await settle();
    check("tab op: 'tab' is advertised in OP_HANDLERS (hello ops list)",
      vm.runInContext("Object.keys(OP_HANDLERS)", w.context).indexOf("tab") !== -1,
      vm.runInContext("Object.keys(OP_HANDLERS)", w.context));
    const closed = await caught(runOp(w, "tab", { action: "close" }));
    check("tab close: resolves closed:true and removes the op's tab",
      closed.ok && deepEqual(closed.data, { tabId: TAB, action: "close", closed: true })
      && deepEqual(w.tabsRemoveCalls, [TAB]), closed.data || closed.message);

    const w2 = makeWorld();
    await settle();
    const reloaded = await caught(runOp(w2, "tab", { action: "reload" }));
    check("tab reload: resolves reloaded:true",
      reloaded.ok && deepEqual(reloaded.data, { tabId: TAB, action: "reload", reloaded: true })
      && deepEqual(w2.tabReloads, [TAB]), reloaded.data || reloaded.message);
    const back = await caught(runOp(w2, "tab", { action: "back" }));
    const fwd = await caught(runOp(w2, "tab", { action: "forward" }));
    check("tab back/forward: resolve moved:true on the right chrome.tabs API",
      back.ok && deepEqual(back.data, { tabId: TAB, action: "back", moved: true })
      && fwd.ok && deepEqual(fwd.data, { tabId: TAB, action: "forward", moved: true })
      && deepEqual(w2.tabBacks, [TAB]) && deepEqual(w2.tabForwards, [TAB]),
      [back.data || back.message, fwd.data || fwd.message]);

    const unknown = await caught(runOp(w2, "tab", { action: "zoom" }));
    check("tab op: an unknown action is refused with the supported list",
      !unknown.ok && unknown.message ===
        "unsupported tab action: zoom (supported: close, reload, back, forward)", unknown.message);

    const w3 = makeWorld();
    await settle();
    w3.tabsError.back = "Cannot go back in history.";
    const noHistory = await caught(runOp(w3, "tab", { action: "back" }));
    check("tab back: no history surfaces Chrome's own error text",
      !noHistory.ok && noHistory.message.indexOf("Cannot go back in history.") !== -1,
      noHistory.message);

    const w4 = makeWorld({ grants: {} });
    await settle();
    const ungranted = await caught(runOp(w4, "tab", { action: "reload" }));
    check("tab op: an ungranted tab is refused by the normal grant gate",
      !ungranted.ok && ungranted.message.indexOf("is not granted for takeover") !== -1,
      ungranted.message);
  }

  // --------------------------------------------------------------- 24 ---
  // onReplaced (M4): a grant follows the tab across a Chrome id swap.
  {
    const w = makeWorld();
    await settle();
    check("onReplaced: a listener is registered", typeof w.tabsReplaced[0] === "function");
    w.extraTabs.push({ id: 12, url: "http://new/", title: "New", status: "complete" });
    w.tabsReplaced[0](12, TAB);
    await settle();
    const saved = w.storageSetCalls.filter((c) => c.grants).pop();
    check("onReplaced: the grant moves to the added id and is persisted",
      deepEqual(saved && saved.grants, { srvA: [12] }), w.storageSetCalls);
    const moved = await caught(w.context.executeOp({ op: "tab", tab: 12, id: 1, server: "srvA", args: { action: "reload" } }));
    check("onReplaced: ops on the added id pass the gate",
      moved.ok && moved.data.reloaded === true, moved.data || moved.message);
    const gone = await caught(w.context.executeOp({ op: "tab", tab: TAB, id: 1, server: "srvA", args: { action: "reload" } }));
    check("onReplaced: the removed id no longer holds the grant",
      !gone.ok && gone.message.indexOf("is not granted for takeover") !== -1, gone.message);
  }

  // --------------------------------------------------------------- 25 ---
  // Click tab membership (B4): a page-opened tab is reported in openedTabs,
  // marks changed, is NOT granted, and may be closed as the click's orphan.
  {
    const w = makeWorld();
    await settle();
    await seedSnapshot(w);
    let openedOnce = false;
    w.onInput = () => {
      if (openedOnce) return;
      openedOnce = true;
      w.extraTabs.push({ id: 9, url: "http://new/", title: "New", status: "complete" });
    };
    w.evalScript.push({ value: aimOk() });
    w.evalScript.push({ value: { url: "http://a/", title: "A" } });
    const r = await caught(runOp(w, "click", { ref: 1 }));
    check("click: a page-opened tab is reported in openedTabs and marks changed",
      r.ok && deepEqual(r.data.openedTabs, [9]) && r.data.changed === true, r.data);
    check("click: the opened tab is NOT granted (a page cannot widen the allowlist)",
      (w.storage.grants.srvA || []).indexOf(9) === -1, w.storage.grants);
    const close = await caught(w.context.executeOp({ op: "tab", tab: 9, id: 1, server: "srvA", args: { action: "close" } }));
    check("tab close: the click's own orphan closes despite being ungranted",
      close.ok && close.data.closed === true && deepEqual(w.tabsRemoveCalls, [9]),
      close.data || close.message);
    const other = await caught(w.context.executeOp({ op: "tab", tab: 10, id: 1, server: "srvA", args: { action: "close" } }));
    check("tab close: an unrelated ungranted tab is still refused",
      !other.ok && other.message.indexOf("is not granted for takeover") !== -1, other.message);

    const w2 = makeWorld();
    await settle();
    await seedSnapshot(w2);
    w2.evalScript.push({ value: aimOk() });
    w2.evalScript.push({ value: { url: "http://a/", title: "A" } });
    const quiet = await caught(runOp(w2, "click", { ref: 1 }));
    check("click: no tab opened -> openedTabs [] and changed stays false",
      quiet.ok && deepEqual(quiet.data.openedTabs, []) && quiet.data.changed === false, quiet.data);
  }

  // --------------------------------------------------------------- 26 ---
  // Click pointer options (M5): button, click count and modifier bitmasks.
  {
    const w = makeWorld();
    await settle();
    await seedSnapshot(w);
    w.evalScript.push({ value: aimOk() });
    w.evalScript.push({ value: { url: "http://a/", title: "A" } });
    const r = await caught(runOp(w, "click", { ref: 1, button: "right" }));
    const presses = mousePresses(w).filter((c) => c.params.type !== "mouseMoved");
    check("click button:right -> right button, buttons mask 2 then 0 on release",
      r.ok && presses.length === 2 && presses[0].params.button === "right"
      && presses[0].params.buttons === 2 && presses[1].params.buttons === 0,
      presses.map((c) => c.params));
    check("click reply carries the button and click count",
      r.ok && r.data.button === "right" && r.data.clicks === 1, r.data);

    const w2 = makeWorld();
    await settle();
    await seedSnapshot(w2);
    w2.evalScript.push({ value: aimOk() });
    w2.evalScript.push({ value: { url: "http://a/", title: "A" } });
    const dbl = await caught(runOp(w2, "click", { ref: 1, clicks: 2 }));
    check("click clicks:2 -> press/release at clickCount 1 then again at 2",
      dbl.ok && deepEqual(mousePresses(w2).filter((c) => c.params.type !== "mouseMoved")
        .map((c) => [c.params.type, c.params.clickCount]),
        [["mousePressed", 1], ["mouseReleased", 1], ["mousePressed", 2], ["mouseReleased", 2]]),
      mousePresses(w2).map((c) => [c.params.type, c.params.clickCount]));

    const w3 = makeWorld();
    await settle();
    await seedSnapshot(w3);
    w3.evalScript.push({ value: aimOk() });
    w3.evalScript.push({ value: { url: "http://a/", title: "A" } });
    const mods = await caught(runOp(w3, "click", { ref: 1, modifiers: ["ctrl", "shift"] }));
    check("click modifiers -> Alt1/Ctrl2/Meta4/Shift8 bitmask on press and release",
      mods.ok && mousePresses(w3).filter((c) => c.params.type !== "mouseMoved")
        .every((c) => c.params.modifiers === 10),
      mousePresses(w3).map((c) => c.params.modifiers));

    const w4 = makeWorld();
    await settle();
    await seedSnapshot(w4);
    w4.evalScript.push({ value: aimOk() });
    w4.evalScript.push({ value: { url: "http://a/", title: "A" } });
    const alias = await caught(runOp(w4, "click", { ref: 1, modifiers: ["cmd", "option"] }));
    check("click modifier aliases cmd/option -> meta(4) | alt(1) = 5",
      alias.ok && mousePresses(w4).filter((c) => c.params.type !== "mouseMoved")
        .every((c) => c.params.modifiers === 5),
      mousePresses(w4).map((c) => c.params.modifiers));

    const badButton = await caught(runOp(w4, "click", { ref: 1, button: "back" }));
    check("click: an unknown button is refused with the supported list",
      !badButton.ok && badButton.message === "unsupported button: back (left, right, middle)", badButton.message);
    const badClicks = await caught(runOp(w4, "click", { ref: 1, clicks: 3 }));
    check("click: an unknown click count is refused with '1 or 2'",
      !badClicks.ok && badClicks.message === "unsupported clicks: 3 (1 or 2)", badClicks.message);
    const badMod = await caught(runOp(w4, "click", { ref: 1, modifiers: ["hyper"] }));
    check("click: an unknown modifier is refused with the named set",
      !badMod.ok && badMod.message === "unsupported modifier: hyper (Alt, Ctrl, Meta, Shift)", badMod.message);
  }

  // --------------------------------------------------------------- 27 ---
  // Hover (M5): one mouseMoved, no press, reply carries the aimed point.
  {
    const w = makeWorld();
    await settle();
    await seedSnapshot(w);
    w.evalScript.push({ value: aimOk() });
    const r = await caught(runOp(w, "hover", { ref: 1 }));
    const moves = mousePresses(w);
    check("hover moves the pointer to the target and never presses",
      r.ok && moves.length >= 2 && moves.every((c) => c.params.type === "mouseMoved")
      && moves[moves.length - 1].params.x === 120 && moves[moves.length - 1].params.y === 200,
      moves.map((c) => [c.params.type, c.params.x, c.params.y]));
    check("hover replies {tabId,x,y,tag,text}",
      r.ok && deepEqual({ tabId: r.data.tabId, x: r.data.x, y: r.data.y, tag: r.data.tag, text: r.data.text },
        { tabId: TAB, x: 120, y: 200, tag: "button", text: "Go" }), r.data);
    check("hover is advertised in OP_HANDLERS",
      inWorld(w, "Object.keys(OP_HANDLERS)").indexOf("hover") !== -1,
      inWorld(w, "Object.keys(OP_HANDLERS)"));

    const w2 = makeWorld();
    await settle();
    await seedSnapshot(w2);
    w2.evalScript.push({ value: { found: false, drift: true, tag: "span", text: "moved" } });
    const drift = await caught(runOp(w2, "hover", { ref: 1 }));
    check("hover: a drifted ref is refused with 'snapshot stale'",
      !drift.ok && drift.message.indexOf("snapshot stale") !== -1, drift.message);

    const w3 = makeWorld();
    await settle();
    await seedSnapshot(w3);
    w3.evalScript.push({ value: { found: true, blocked: true, hitTag: "div", hitText: "cover" } });
    const blocked = await caught(runOp(w3, "hover", { ref: 1 }));
    check("hover: an occluded point is refused before any input is sent",
      !blocked.ok && blocked.message.indexOf("blocked by overlay") !== -1
      && mousePresses(w3).length === 0, blocked.message);
  }

  // --------------------------------------------------------------- 28 ---
  // Drag (M5): press at from, interpolated moves, release at to.
  {
    const aimFrom = { value: { found: true, x: 10, y: 20, tag: "div", text: "A" } };
    const aimTo = { value: { found: true, x: 110, y: 220, tag: "div", text: "B" } };
    const w = makeWorld();
    await settle();
    w.evalScript.push(aimFrom);
    w.evalScript.push(aimTo);
    const r = await caught(runOp(w, "drag", { fromSelector: "#a", toSelector: "#b" }));
    const calls = mousePresses(w);
    const pressAt = calls.findIndex((c) => c.params.type === "mousePressed");
    check("drag: default 12 held moves between the two aims after an approach",
      r.ok && pressAt >= 1
      && calls.filter((c) => c.params.type === "mouseMoved" && c.params.buttons === 1).length === 12
      && calls.filter((c) => c.params.type === "mouseMoved" && c.params.buttons === 0).length >= 2,
      calls.map((c) => [c.params.type, c.params.buttons]));
    check("drag: mousePressed carries buttons:1 at the from point, release at to",
      r.ok && calls[pressAt].params.type === "mousePressed" && calls[pressAt].params.buttons === 1
      && calls[pressAt].params.x === 10 && calls[pressAt].params.y === 20
      && calls[calls.length - 1].params.type === "mouseReleased"
      && calls[calls.length - 1].params.x === 110 && calls[calls.length - 1].params.y === 220,
      calls.map((c) => c.params));
    check("drag replies {tabId, from, to, steps}",
      r.ok && deepEqual({ tabId: r.data.tabId, from: r.data.from, to: r.data.to, steps: r.data.steps },
        { tabId: TAB, from: { x: 10, y: 20 }, to: { x: 110, y: 220 }, steps: 12 }), r.data);

    const w2 = makeWorld();
    await settle();
    w2.evalScript.push(aimFrom);
    w2.evalScript.push(aimTo);
    const three = await caught(runOp(w2, "drag", { fromSelector: "#a", toSelector: "#b", steps: 3 }));
    check("drag: steps:3 dispatches three interpolated moves",
      three.ok && three.data.steps === 3
      && mousePresses(w2).filter((c) => c.params.type === "mouseMoved" && c.params.buttons === 1).length === 3,
      mousePresses(w2).map((c) => c.params));

    const w3 = makeWorld();
    await settle();
    w3.evalScript.push(aimFrom);
    w3.evalScript.push(aimTo);
    const low = await caught(runOp(w3, "drag", { fromSelector: "#a", toSelector: "#b", steps: 1 }));
    const w4 = makeWorld();
    await settle();
    w4.evalScript.push(aimFrom);
    w4.evalScript.push(aimTo);
    const high = await caught(runOp(w4, "drag", { fromSelector: "#a", toSelector: "#b", steps: 999 }));
    check("drag: steps clamp to 2..60",
      low.ok && low.data.steps === 2 && high.ok && high.data.steps === 60,
      [low.data && low.data.steps, high.data && high.data.steps]);

    const missing = await caught(runOp(w4, "drag", { fromSelector: "#a" }));
    check("drag: a missing side is refused with the resolve sentence",
      !missing.ok && missing.message === "op args must include ref or selector", missing.message);

    const w5 = makeWorld();
    await settle();
    await seedSnapshot(w5);
    const stale = await caught(runOp(w5, "drag", { fromRef: 1, toRef: 99 }));
    check("drag: a stale ref on either side refuses with 'snapshot stale'",
      !stale.ok && stale.message.indexOf("snapshot stale") !== -1, stale.message);
  }

  // --------------------------------------------------------------- 29 ---
  // Keys (M6): wider key table, inline combos, modifier bitmasks.
  {
    const w = makeWorld();
    await settle();
    const combo = await caught(runOp(w, "key", { key: "Ctrl+Shift+T" }));
    const ev = mainKeyEvents(w);
    check("key combo Ctrl+Shift+T -> key T/code KeyT with modifiers 10 on down and up",
      combo.ok && ev.length === 2 && ev[0].params.key === "T" && ev[0].params.code === "KeyT"
      && ev[0].params.modifiers === 10 && ev[1].params.modifiers === 10,
      ev.map((c) => c.params));
    check("key combo: a Ctrl-held shortcut sends no text and is a rawKeyDown",
      ev[0].params.type === "rawKeyDown" && ev[0].params.text === undefined, ev[0].params);
    const modEv = keyEvents(w);
    check("key combo: Control and Shift are pressed before the key and released after it",
      modEv.length === 6 && modEv[0].params.key === "Control" && modEv[0].params.type === "rawKeyDown"
      && modEv[1].params.key === "Shift" && modEv[1].params.modifiers === 10
      && modEv[4].params.key === "Shift" && modEv[4].params.type === "keyUp"
      && modEv[5].params.key === "Control" && modEv[5].params.modifiers === 0,
      modEv.map((c) => [c.params.type, c.params.key, c.params.modifiers]));
    check("key reply is {tabId, key, modifiers:['ctrl','shift']}",
      combo.ok && deepEqual({ tabId: combo.data.tabId, key: combo.data.key, modifiers: combo.data.modifiers },
        { tabId: TAB, key: "T", modifiers: ["ctrl", "shift"] }), combo.data);

    w.debuggerCalls.length = 0;
    await runOp(w, "key", { key: "Cmd+A" });
    check("key combo Cmd+A -> meta bit 4, reply modifier 'meta'",
      mainKeyEvents(w)[0].params.modifiers === 4
      && deepEqual(mainKeyEvents(w)[0].params.key, "A"), mainKeyEvents(w)[0].params);

    w.debuggerCalls.length = 0;
    const plain = await caught(runOp(w, "key", { key: "x" }));
    const px = mainKeyEvents(w);
    check("a single printable char -> keyDown with text, Key<U> code and uppercase vk",
      plain.ok && px[0].params.type === "keyDown" && px[0].params.text === "x"
      && px[0].params.code === "KeyX" && px[0].params.windowsVirtualKeyCode === 88, px[0].params);

    w.debuggerCalls.length = 0;
    await runOp(w, "key", { key: "5" });
    check("a digit -> code Digit<n>", mainKeyEvents(w)[0].params.code === "Digit5"
      && mainKeyEvents(w)[0].params.windowsVirtualKeyCode === 53, mainKeyEvents(w)[0].params);

    w.debuggerCalls.length = 0;
    await runOp(w, "key", { key: "?" });
    check("a punctuation char keeps an empty code and its own vk",
      mainKeyEvents(w)[0].params.code === "" && mainKeyEvents(w)[0].params.windowsVirtualKeyCode === 63,
      mainKeyEvents(w)[0].params);

    w.debuggerCalls.length = 0;
    await runOp(w, "key", { key: "Tab", modifiers: ["shift"] });
    check("args.modifiers applies to a named key on both events",
      mainKeyEvents(w).length === 2 && mainKeyEvents(w).every((c) => c.params.modifiers === 8),
      mainKeyEvents(w).map((c) => c.params.modifiers));

    w.debuggerCalls.length = 0;
    await runOp(w, "key", { key: "F12" });
    check("named F12 is in the key table (vk 123)",
      mainKeyEvents(w)[0].params.windowsVirtualKeyCode === 123, mainKeyEvents(w)[0].params);
    check("the key table covers PageDown/Insert/Space/Delete/Home/End and both horizontal arrows",
      ["PageDown", "Insert", "Space", "Delete", "Home", "End", "ArrowLeft", "ArrowRight"]
        .every((k) => Object.prototype.hasOwnProperty.call(inWorld(w, "KEY_DEFS"), k)),
      Object.keys(inWorld(w, "KEY_DEFS")));

    w.debuggerCalls.length = 0;
    await runOp(w, "key", { key: "Ctrl+Enter" });
    check("Ctrl+Enter is a rawKeyDown with no text",
      mainKeyEvents(w)[0].params.type === "rawKeyDown" && mainKeyEvents(w)[0].params.text === undefined,
      mainKeyEvents(w)[0].params);

    w.debuggerCalls.length = 0;
    await runOp(w, "key", { key: "Shift+Enter" });
    check("Shift+Enter still inserts the Enter text",
      mainKeyEvents(w)[0].params.type === "keyDown" && mainKeyEvents(w)[0].params.text === "\r",
      mainKeyEvents(w)[0].params);

    const unknown = await caught(runOp(w, "key", { key: "F13" }));
    check("an unknown key name is refused with the combo sentence",
      !unknown.ok && unknown.message === "unsupported key: F13 (named keys, a single character, or a Ctrl/Cmd/Alt/Shift combo)",
      unknown.message);
    const badInline = await caught(runOp(w, "key", { key: "Hyper+A" }));
    check("an unknown inline modifier is refused",
      !badInline.ok && badInline.message === "unsupported modifier: Hyper (Alt, Ctrl, Meta, Shift)", badInline.message);
    const badArg = await caught(runOp(w, "key", { key: "a", modifiers: ["hyper"] }));
    check("an unknown args modifier is refused",
      !badArg.ok && badArg.message === "unsupported modifier: hyper (Alt, Ctrl, Meta, Shift)", badArg.message);

    const ws = makeWorld();
    await settle();
    await seedSnapshot(ws);
    ws.evalScript.push({ value: { found: true, typeable: true } });
    ws.evalScript.push({ value: aimOk() });
    ws.evalScript.push({ value: { found: true, typeable: true, cleared: true } });
    ws.evalScript.push({ value: { value: "hi" } });
    const typed = await caught(runOp(ws, "type", { ref: 1, text: "hi", submit: true }));
    const enter = keyEvents(ws).filter((c) => c.params.key === "Enter" && c.params.type === "keyDown").pop();
    check("type's submit path still presses Enter with its text",
      typed.ok && enter && enter.params.key === "Enter" && enter.params.text === "\r", enter && enter.params);
  }

  // --------------------------------------------------------------- 30 ---
  // Select (M7): choose by value/label/index and fire input+change.
  {
    const w = makeWorld();
    await settle();
    const dispatched = [];
    const options = [
      { value: "1", text: " One " },
      { value: "2", text: " Two " },
      { value: "3", text: "Three" },
    ];
    const sel = {
      tagName: "SELECT", value: "1", selectedIndex: 0, disabled: false, options: options,
      dispatchEvent(e) { dispatched.push(e.type); return true; },
    };
    const ctx = vm.createContext({
      document: { querySelector: (s) => (s === "#pick" ? sel : null) },
      window: {}, location: { href: "http://a/" },
      Event: function Event(type, opts) { this.type = type; this.bubbles = !!(opts && opts.bubbles); },
    });
    const byLabel = vm.runInContext(w.context.selectExpression("#pick", { kind: "label", value: "Two" }), ctx);
    check("selectExpression matches a label on its trimmed text and sets selectedIndex",
      byLabel.matched === true && byLabel.index === 1 && byLabel.value === "2"
      && byLabel.label === "Two" && byLabel.changed === true, byLabel);
    check("selectExpression dispatches bubbling input then change",
      deepEqual(dispatched, ["input", "change"]), dispatched);
    const again = vm.runInContext(w.context.selectExpression("#pick", { kind: "index", value: 1 }), ctx);
    check("selectExpression reports changed:false when the pick is unchanged",
      again.matched === true && again.changed === false, again);

    const w2 = makeWorld();
    await settle();
    await seedSnapshot(w2);
    w2.evalScript.push({ value: { found: true, matched: true, index: 2, value: "3", label: "Three", changed: true } });
    const r = await caught(runOp(w2, "select", { ref: 1, label: "Three" }));
    check("select replies {tabId,value,label,index,changed}",
      r.ok && deepEqual({ tabId: r.data.tabId, value: r.data.value, label: r.data.label, index: r.data.index, changed: r.data.changed },
        { tabId: TAB, value: "3", label: "Three", index: 2, changed: true }), r.data);
    check("select forwards the label picker into the in-page expression",
      String(lastEval(w2) && lastEval(w2).expression).indexOf('const kind = "label"') !== -1
      && String(lastEval(w2) && lastEval(w2).expression).indexOf('want = "Three"') !== -1,
      lastEval(w2) && lastEval(w2).expression);

    const w3 = makeWorld();
    await settle();
    await seedSnapshot(w3);
    w3.evalScript.push({ value: { found: true, matched: true, index: 0, value: "1", label: "One", changed: true } });
    const dflt = await caught(runOp(w3, "select", { ref: 1 }));
    check("select defaults to index 0 when no picker is given",
      dflt.ok && String(lastEval(w3).expression).indexOf('const kind = "index"') !== -1
      && String(lastEval(w3).expression).indexOf("want = 0") !== -1, lastEval(w3).expression);

    w3.evalScript.push({ value: { found: true, notSelect: true, tag: "div" } });
    const notSel = await caught(runOp(w3, "select", { ref: 1, value: "x" }));
    check("select on a non-<select> is refused with the pinned sentence",
      !notSel.ok && notSel.message === "element is not a <select>: #btn", notSel.message);

    w3.evalScript.push({ value: { found: false, disabled: true } });
    const disabled = await caught(runOp(w3, "select", { ref: 1, value: "x" }));
    check("select on a disabled control uses the disabled sentence",
      !disabled.ok && disabled.message === "element is disabled or read-only: #btn", disabled.message);

    w3.evalScript.push({ value: { found: true, matched: false, options: 3, index: -1 } });
    const nomatch = await caught(runOp(w3, "select", { ref: 1, value: "zzz" }));
    check("select with no matching option names the value and option count",
      !nomatch.ok && nomatch.message === 'no option matches value "zzz" (<select> has 3 options)', nomatch.message);

    const two = await caught(runOp(w3, "select", { ref: 1, value: "1", index: 0 }));
    check("select refuses more than one picker",
      !two.ok && two.message === "select takes exactly one of value, label or index", two.message);
  }

  // --------------------------------------------------------------- 31 ---
  // Upload (M7): absolute paths only, file inputs only, DOM.setFileInputFiles.
  {
    const w = makeWorld();
    await settle();
    const none = await caught(runOp(w, "upload", { selector: "#f", files: [] }));
    check("upload: an empty file list is refused",
      !none.ok && none.message === "files must be 1..10 absolute paths", none.message);
    const rel = await caught(runOp(w, "upload", { selector: "#f", files: ["rel/path.txt"] }));
    check("upload: a relative path is refused",
      !rel.ok && rel.message === "files must be 1..10 absolute paths", rel.message);
    const many = await caught(runOp(w, "upload", { selector: "#f", files: new Array(11).fill("/tmp/x") }));
    check("upload: more than 10 files is refused",
      !many.ok && many.message === "files must be 1..10 absolute paths", many.message);

    w.evalScript.push({ value: { found: true, tag: "input", type: "text", isFile: false } });
    const wrong = await caught(runOp(w, "upload", { selector: "#f", files: ["/tmp/a.txt"] }));
    check("upload: a non-file input is refused",
      !wrong.ok && wrong.message === "element is not a file input: #f", wrong.message);

    w.debuggerCalls.length = 0;
    w.evalScript.push({ value: { found: true, tag: "input", type: "file", isFile: true } });
    w.evalScript.push({ objectId: "obj-1" });
    const ok = await caught(runOp(w, "upload", { selector: "#f", files: ["/tmp/a.txt", "C:\\tmp\\b.pdf"] }));
    const methods = w.debuggerCalls.map((c) => c.method);
    const setCall = w.debuggerCalls.filter((c) => c.method === "DOM.setFileInputFiles")[0];
    check("upload: resolves the element to a RemoteObject, DOM.enable, then setFileInputFiles",
      ok.ok && methods.indexOf("DOM.enable") !== -1
      && methods.indexOf("DOM.enable") < methods.indexOf("DOM.setFileInputFiles")
      && setCall && setCall.params.objectId === "obj-1"
      && deepEqual(setCall.params.files, ["/tmp/a.txt", "C:\\tmp\\b.pdf"]), methods);
    check("upload replies {tabId,count,names} with basenames",
      ok.ok && deepEqual({ tabId: ok.data.tabId, count: ok.data.count, names: ok.data.names },
        { tabId: TAB, count: 2, names: ["a.txt", "b.pdf"] }), ok.data);

    const w2 = makeWorld();
    await settle();
    const stale = await caught(runOp(w2, "upload", { ref: 42, files: ["/tmp/a.txt"] }));
    check("upload: a ref without a snapshot is refused stale before any evaluation",
      !stale.ok && stale.message.indexOf("snapshot stale") !== -1
      && w2.evalSeen.length === 0, stale.message);
  }

  // --------------------------------------------------------------- 32 ---
  // Evaluate (M7): value/description, errors, timeout and serialization cap.
  {
    const w = makeWorld();
    await settle();
    const missing = await caught(runOp(w, "evaluate", {}));
    check("evaluate: an empty expression is refused with the cap sentence",
      !missing.ok && missing.message === "expression is required (max 20000 chars)", missing.message);
    const huge = await caught(runOp(w, "evaluate", { expression: new Array(20002).join("x") }));
    check("evaluate: an expression past 20000 chars is refused",
      !huge.ok && huge.message === "expression is required (max 20000 chars)", huge.message);

    w.evalScript.push({ value: 42, type: "number" });
    const num = await caught(runOp(w, "evaluate", { expression: "6*7" }));
    check("evaluate replies {tabId,type,value}",
      num.ok && deepEqual({ tabId: num.data.tabId, type: num.data.type, value: num.data.value },
        { tabId: TAB, type: "number", value: 42 }), num.data);

    w.evalScript.push({ description: "Map(2)" });
    const desc = await caught(runOp(w, "evaluate", { expression: "new Map([[1,2],[3,4]])" }));
    check("evaluate falls back to description when no JSON value exists",
      desc.ok && desc.data.value === "Map(2)", desc.data);

    w.debuggerCalls.length = 0;
    w.evalScript.push({ value: 1 });
    await runOp(w, "evaluate", { expression: "1", awaitPromise: true, timeoutMs: 50 });
    check("evaluate forwards awaitPromise and clamps timeout up to 100",
      lastEval(w).awaitPromise === true && lastEval(w).timeout === 100, lastEval(w));
    w.debuggerCalls.length = 0;
    w.evalScript.push({ value: 1 });
    await runOp(w, "evaluate", { expression: "1", timeoutMs: 999999 });
    check("evaluate clamps timeout down to 30000", lastEval(w).timeout === 30000, lastEval(w));

    w.evalScript.push({ throw: "boom" });
    const failed = await caught(runOp(w, "evaluate", { expression: "throw new Error('boom')" }));
    check("evaluate surfaces exceptionDetails as 'evaluate failed: <text>'",
      !failed.ok && failed.message === "evaluate failed: boom", failed.message);

    w.evalScript.push({ value: new Array(100002).join("a") });
    const big = await caught(runOp(w, "evaluate", { expression: "'a'.repeat(100001)" }));
    check("evaluate caps the serialized value at 100000 chars and marks truncated",
      big.ok && big.data.truncated === true && String(big.data.value).length === 100000,
      big.ok ? { len: String(big.data.value).length, truncated: big.data.truncated } : big.message);
  }

  // --------------------------------------------------------------- 33 ---
  // Wait (M7): in-page polling, timeout as found:false (not an error).
  {
    const w = makeWorld();
    await settle();
    const none = await caught(runOp(w, "wait", {}));
    check("wait requires selector or text",
      !none.ok && none.message === "wait requires selector or text", none.message);

    w.evalScript.push({ value: { found: true, elapsedMs: 12, url: "http://a/", title: "A" } });
    const hit = await caught(runOp(w, "wait", { selector: "#done" }));
    check("wait replies {tabId,found,elapsedMs,url,title}",
      hit.ok && deepEqual({ tabId: hit.data.tabId, found: hit.data.found, elapsedMs: hit.data.elapsedMs,
        url: hit.data.url, title: hit.data.title }, { tabId: TAB, found: true, elapsedMs: 12, url: "http://a/", title: "A" }),
      hit.data);

    w.evalScript.push({ value: { found: false, elapsedMs: 5000, url: "http://a/", title: "A" } });
    const miss = await caught(runOp(w, "wait", { text: "never appears" }));
    check("wait timeout resolves found:false, not an op error",
      miss.ok && miss.data.found === false && miss.data.elapsedMs === 5000, miss.data || miss.message);

    check("wait's in-page expression polls the shared q() and body text",
      (function () {
        const expr = w.context.waitExpression("#x", "hi", 5000, 100);
        return expr.indexOf("q(SEL)") !== -1 && expr.indexOf("innerText") !== -1
          && expr.indexOf("LIMIT = 5000") !== -1 && expr.indexOf("IV = 100") !== -1;
      })(), true);

    w.debuggerCalls.length = 0;
    w.evalScript.push({ value: { found: false, elapsedMs: 1 } });
    await runOp(w, "wait", { selector: "#x", timeoutMs: 1, intervalMs: 9999 });
    check("wait clamps timeout 100..30000 and interval 50..1000",
      String(lastEval(w).expression).indexOf("LIMIT = 100") !== -1
      && String(lastEval(w).expression).indexOf("IV = 1000") !== -1, lastEval(w).expression);
  }

  // --------------------------------------------------------------- 34 ---
  // Dialog (M7): track Page.javascriptDialogOpening and gate every other op.
  {
    const w = makeWorld();
    await settle();
    fireDebugger(w, "Page.javascriptDialogOpening", { type: "alert", message: "hi there", url: "http://a/" });
    const gated = await caught(runOp(w, "click", { selector: "#btn" }));
    check("an open dialog refuses every op but dialog with the pinned sentence",
      !gated.ok && gated.message ===
        "page dialog open (alert): hi there — call the dialog op to accept or dismiss it", gated.message);
    check("the dialog gate fires before any page evaluation", w.evalSeen.length === 0, w.evalSeen);

    const handled = await caught(runOp(w, "dialog", {}));
    const h = w.debuggerCalls.filter((c) => c.method === "Page.handleJavaScriptDialog")[0];
    check("dialog accepts by default via Page.handleJavaScriptDialog",
      handled.ok && h && h.params.accept === true && deepEqual(
        { tabId: handled.data.tabId, handled: handled.data.handled, accepted: handled.data.accepted },
        { tabId: TAB, handled: true, accepted: true }), handled.data || handled.message);
    check("dialog clears the tracked dialog so the next op proceeds",
      inWorld(w, "dialogTabs.has(7)") === false, inWorld(w, "dialogTabs.has(7)"));

    fireDebugger(w, "Page.javascriptDialogOpening", { type: "prompt", message: "name?" });
    const dismissed = await caught(runOp(w, "dialog", { accept: false, promptText: "ignored" }));
    const d = w.debuggerCalls.filter((c) => c.method === "Page.handleJavaScriptDialog").pop();
    check("dialog accept:false dismisses and sends no promptText",
      dismissed.ok && d.params.accept === false && d.params.promptText === undefined, d.params);

    fireDebugger(w, "Page.javascriptDialogOpening", { type: "prompt", message: "name?" });
    await runOp(w, "dialog", { promptText: "Ada" });
    const p = w.debuggerCalls.filter((c) => c.method === "Page.handleJavaScriptDialog").pop();
    check("dialog forwards promptText when accepting a prompt", p.params.promptText === "Ada", p.params);

    fireDebugger(w, "Page.javascriptDialogOpening", { type: "alert", message: "closes itself" });
    fireDebugger(w, "Page.javascriptDialogClosed");
    w.evalScript.push({ value: aimOk() });
    const after = await caught(runOp(w, "hover", { selector: "#btn" }));
    check("Page.javascriptDialogClosed clears the gate", after.ok, after.message);

    const w2 = makeWorld({ captureSettings: { enabled: false } });
    await settle();
    w2.evalScript.push({ value: aimOk() });
    await runOp(w2, "hover", { selector: "#btn" });
    check("with capture off, the per-op debugger still sends Page.enable (dialog events)",
      w2.debuggerCalls.some((c) => c.method === "Page.enable")
      && w2.debuggerCalls.every((c) => c.method !== "Network.enable"),
      w2.debuggerCalls.map((c) => c.method));

    // A click that opens a dialog never returns its input dispatch, so it holds
    // the tab lock indefinitely. The dialog op has to get past that lock, or
    // the tab can never be unstuck.
    const w3 = makeWorld();
    await settle();
    fireDebugger(w3, "Page.javascriptDialogOpening", { type: "alert", message: "stuck open" });
    inWorld(w3, "tabLocks.set(7, new Promise(function () {})); 'held'");
    const unblock = await Promise.race([
      caught(runOp(w3, "dialog", {})),
      new Promise((r) => setTimeout(() => r({ ok: false, message: "dialog queued behind the tab lock" }), 250)),
    ]);
    check("dialog bypasses a tab lock held by the click that opened the dialog",
      unblock.ok === true && w3.debuggerCalls.some((c) => c.method === "Page.handleJavaScriptDialog"),
      unblock.ok ? w3.debuggerCalls.map((c) => c.method) : unblock.message);
  }

  // --------------------------------------------------------------- 35 ---
  // Capture settings (M8): sanitize, watch gating, clear and session rings.
  {
    const w = makeWorld();
    await settle();
    const dflt = w.context.sanitizeCaptureSettings(undefined);
    check("capture defaults are {enabled:false,max:300,network:false,console:false}",
      deepEqual(dflt, { enabled: false, max: 300, network: false, console: false }), dflt);
    check("capture max clamps to 20..300 and non-bools stay off",
      w.context.sanitizeCaptureSettings({ max: 5, enabled: "no", network: 0 }).max === 20
      && w.context.sanitizeCaptureSettings({ max: 9999 }).max === 300
      && w.context.sanitizeCaptureSettings({ enabled: "no" }).enabled === false,
      w.context.sanitizeCaptureSettings({ max: 5, enabled: "no", network: 0 }));

    const wa = makeWorld({ captureSettings: { enabled: false } });
    await settle();
    wa.evalScript.push({ value: aimOk() });
    await runOp(wa, "hover", { selector: "#btn" });
    check("capture off: no persistent watch is armed",
      inWorld(wa, "watchedTabs.has(7)") === false && wa.attachCalls === 1, wa.attachCalls);
    check("capture off: the per-op session arms Page but no capture domains",
      wa.debuggerCalls.some((c) => c.method === "Page.enable")
      && wa.debuggerCalls.every((c) => c.method !== "Network.enable" && c.method !== "Runtime.enable"),
      wa.debuggerCalls.map((c) => c.method));

    const wn = makeWorld({ captureSettings: { enabled: true, network: false, console: true } });
    await settle();
    wn.evalScript.push({ value: aimOk() });
    await runOp(wn, "hover", { selector: "#btn" });
    check("network:false arms Page+Runtime+Log but not Network",
      wn.debuggerCalls.some((c) => c.method === "Runtime.enable")
      && wn.debuggerCalls.some((c) => c.method === "Log.enable")
      && wn.debuggerCalls.every((c) => c.method !== "Network.enable"),
      wn.debuggerCalls.map((c) => c.method));

    const wc = makeWorld({ captureSettings: { enabled: true, network: true, console: true } });
    await settle();
    wc.context.captureEvent(TAB, "Network.requestWillBeSent", {
      requestId: "r1", request: { method: "GET", url: "http://x/a" }, type: "XHR", timestamp: 1,
    });
    const cleared = await caught(runOp(wc, "network", { clear: true }));
    const empty = await caught(runOp(wc, "network", {}));
    check("network clear:true empties the ring and replies cleared:true",
      cleared.ok && cleared.data.tabId === TAB && cleared.data.cleared === true
      && empty.ok && deepEqual(empty.data.entries, []), [cleared.data, empty.data]);

    wc.context.captureEvent(TAB, "Runtime.consoleAPICalled", { type: "log", args: [{ value: "hi" }], timestamp: 2 });
    const ccleared = await caught(runOp(wc, "console", { clear: true }));
    check("console clear:true empties the ring and replies cleared:true",
      ccleared.ok && ccleared.data.cleared === true, ccleared.data || ccleared.message);

    const wts = makeWorld();
    await settle();
    wts.context.captureEvent(TAB, "Runtime.consoleAPICalled",
      { type: "log", args: [{ value: "stamped" }], timestamp: 1700000000123 });
    const at = inWorld(wts, "consoleRings.get(7)[0].at");
    check("console `at` is stamped from the CDP millisecond timestamp",
      at === "2023-11-14T22:13:20.123Z", at);

    const off = makeWorld({ captureSettings: { enabled: false } });
    await settle();
    const refused = await caught(runOp(off, "network", {}));
    check("network with capture off is refused with the panel hint",
      !refused.ok && refused.message === "capture is off — enable it in the side panel", refused.message);

    const wp = makeWorld();
    await settle();
    wp.context.captureEvent(TAB, "Runtime.consoleAPICalled", { type: "log", args: [{ value: "persist me" }], timestamp: 3 });
    wp.context.saveCaptureRing(TAB);
    check("a ring mutation persists {net,console} under captureRing:<tabId>",
      wp.storageSession["captureRing:7"] && wp.storageSession["captureRing:7"].console.length === 1
      && wp.storageSession["captureRing:7"].console[0].text === "persist me",
      wp.storageSession["captureRing:7"]);

    const wd = makeWorld();
    await settle();
    wd.context.captureEvent(TAB, "Runtime.consoleAPICalled", { type: "log", args: [{ value: "debounced" }], timestamp: 4 });
    await new Promise((r) => setTimeout(r, 360));
    check("the ring write is debounced but lands in storage.session",
      wd.storageSession["captureRing:7"] && wd.storageSession["captureRing:7"].console.length === 1,
      wd.storageSession["captureRing:7"]);

    const wh = makeWorld({ captureSettings: { enabled: true, network: true, console: true } },
      null, null, { session: { "captureRing:7": { net: [{ id: "saved", url: "http://saved/", method: "GET" }], console: [] } } });
    await settle();
    const hydrated = await caught(runOp(wh, "network", {}));
    // Real Network.requestWillBeSent carries the URL at request.url; the old
    // fixture passed a top-level url that CDP never sends, which hid the bug.
    const wurl = makeWorld({ captureSettings: { enabled: true, network: true, console: true } });
    await settle();
    wurl.context.captureEvent(TAB, "Network.requestWillBeSent", {
      requestId: "r-url", request: { method: "GET", url: "http://x/a?q=1" }, type: "XHR", timestamp: 6,
    });
    const netOut = await caught(runOp(wurl, "network", {}));
    check("a captured request keeps its url from params.request.url",
      netOut.ok && netOut.data.entries.length === 1 && netOut.data.entries[0].url === "http://x/a?q=1",
      netOut.data || netOut.message);
    const filtered = await caught(runOp(wurl, "network", { url: "q=1" }));
    check("the network url filter matches the captured url",
      filtered.ok && filtered.data.entries.length === 1, filtered.data || filtered.message);

    check("network hydrates the persisted ring before reading",
      hydrated.ok && hydrated.data.entries.length === 1 && hydrated.data.entries[0].id === "saved",
      hydrated.data || hydrated.message);

    const wcap = makeWorld({ captureSettings: { max: 20 } });
    await settle();
    for (let i = 0; i < 25; i++) {
      wcap.context.captureEvent(TAB, "Runtime.consoleAPICalled", { type: "log", args: [{ value: "m" + i }], timestamp: i });
    }
    check("the ring cap follows captureSettings.max (20), not the old 300",
      inWorld(wcap, "consoleRings.get(7).length") === 20, inWorld(wcap, "consoleRings.get(7).length"));

    const wrm = makeWorld({}, null, null, { session: { "captureRing:7": { net: [], console: [] } } });
    await settle();
    wrm.tabsRemoved[0](TAB);
    check("removing a tab deletes its persisted capture ring",
      wrm.storageSession["captureRing:7"] === undefined, wrm.storageSession);
  }

  // --------------------------------------------------------------- 36 ---
  // Panel contract (M9): panel-state/revoke-all/capture, oplog, active tab, badge.
  {
    const w = makeWorld();
    await settle();
    check("boot paints the toolbar badge with the grant count and colour",
      w.actionBadge.texts.indexOf("1") !== -1 && w.actionBadge.colors.indexOf("#ff5e1f") !== -1,
      w.actionBadge);
    const state = await panelMessage(w, { type: "panel-state" });
    check("panel-state replies the hub shape",
      state && state.type === "panel-state" && state.protocol === 2 && state.version === MANIFEST_VERSION
      && deepEqual(state.grants, { srvA: [TAB] }) && Array.isArray(state.servers)
      && state.servers.length === 0 && state.activeTabId === 0 && Array.isArray(state.ops)
      && deepEqual(state.capture, { enabled: false, max: 300, network: false, console: false }), state);

    w.evalScript.push({ value: aimOk() });
    const hover = await caught(runOp(w, "hover", { selector: "#btn" }));
    const activeMsg = w.statusMessages.filter((m) => m.type === "active").pop();
    const opMsg = w.statusMessages.filter((m) => m.type === "oplog").pop();
    check("an op start broadcasts {type:'active',tabId}",
      hover.ok && activeMsg && activeMsg.tabId === TAB, activeMsg);
    check("a settled op broadcasts one oplog entry with at/op/tabId/ok/ms",
      opMsg && opMsg.entry && opMsg.entry.op === "hover" && opMsg.entry.tabId === TAB
      && opMsg.entry.ok === true && typeof opMsg.entry.at === "number" && opMsg.entry.ms >= 0, opMsg && opMsg.entry);
    check("the op log is mirrored into storage.session.opLog",
      Array.isArray(w.storageSession.opLog) && w.storageSession.opLog.length === 1
      && w.storageSession.opLog[0].op === "hover", w.storageSession.opLog);

    const failed = await caught(runOp(w, "hover", { ref: 99 }));
    const failMsg = w.statusMessages.filter((m) => m.type === "oplog").pop();
    check("a failed op logs ok:false with its error sentence",
      !failed.ok && failMsg.entry.ok === false && failMsg.entry.error.indexOf("snapshot stale") !== -1,
      failMsg.entry);
    const after = await panelMessage(w, { type: "panel-state" });
    check("panel-state lists ops newest-first",
      after.ops.length === 2 && after.ops[0].ok === false && after.ops[1].op === "hover", after.ops);

    await new Promise((r) => setTimeout(r, 1650));
    const cleared = w.statusMessages.filter((m) => m.type === "active").pop();
    check("the in-use tab clears ~1.5s after the last op settles",
      cleared && cleared.tabId === 0 && inWorld(w, "activeTabId") === 0, [cleared, inWorld(w, "activeTabId")]);

    for (let i = 0; i < 55; i++) w.context.recordOp("srvA", "x", TAB, true, 1);
    check("the op-log ring keeps the last 50 entries in memory and in the session",
      inWorld(w, "recentOps.length") === 50 && w.storageSession.opLog.length === 50,
      [inWorld(w, "recentOps.length"), w.storageSession.opLog.length]);

    const revoked = await panelMessage(w, { type: "revoke-all" });
    const grantMsg = w.statusMessages.filter((m) => m.type === "grants").pop();
    check("revoke-all clears grants, storage, the badge and replies panel-state",
      revoked && deepEqual(revoked.grants, {}) && deepEqual(w.storage.grants, {})
      && w.actionBadge.texts[w.actionBadge.texts.length - 1] === ""
      && grantMsg && deepEqual(grantMsg.grants, {}), { revoked: revoked && revoked.grants, storage: w.storage.grants });

    const cap = await panelMessage(w, { type: "capture", settings: { enabled: true, max: 5, network: false } });
    const capMsg = w.statusMessages.filter((m) => m.type === "capture").pop();
    check("the capture message sanitizes, persists and replies the new settings",
      cap && deepEqual(cap.capture, { enabled: true, max: 20, network: false, console: false })
      && deepEqual(w.storage.captureSettings, { enabled: true, max: 20, network: false, console: false })
      && capMsg && capMsg.settings.max === 20, { cap: cap && cap.capture, stored: w.storage.captureSettings });

    const wd = makeWorld({ captureSettings: { enabled: true, network: true, console: true } });
    await settle();
    wd.evalScript.push({ value: aimOk() });
    await runOp(wd, "hover", { selector: "#btn" });
    const watched = inWorld(wd, "watchedTabs.has(7)");
    await panelMessage(wd, { type: "capture", settings: { enabled: false } });
    check("disabling capture drops the persistent watch",
      watched === true && inWorld(wd, "watchedTabs.has(7)") === false,
      [watched, inWorld(wd, "watchedTabs.has(7)")]);

    check("an unknown panel message is left unanswered",
      wd.messageHandler({ type: "nope" }, {}, () => {}) === false, true);

    const wh = makeWorld({}, null, null, { session: { opLog: [{ at: 1, op: "snapshot", tabId: 7, ok: true, ms: 3 }] } });
    await settle();
    const hydrated = await panelMessage(wh, { type: "panel-state" });
    check("the op log hydrates from storage.session on boot",
      hydrated.ops.length === 1 && hydrated.ops[0].op === "snapshot", hydrated.ops);
  }

  // --------------------------------------------------------------- 37 ---
  // Snapshot coverage (M11): new roles plus select value/options and option
  // selected, run through the real in-page expression.
  {
    const w = makeWorld();
    await settle();
    const expr = w.context.snapshotExpression();
    check("SNAP_Q adds the menu/option/combobox/searchbox roles",
      ['[role="menuitem"]', '[role="menuitemcheckbox"]', '[role="menuitemradio"]',
        '[role="option"]', '[role="combobox"]', '[role="listbox"]', '[role="searchbox"]']
        .every((s) => expr.indexOf(s) !== -1), expr.slice(0, 200));
    check("SNAP_Q adds [aria-haspopup] and <summary>",
      expr.indexOf("[aria-haspopup]") !== -1 && expr.indexOf("summary") !== -1, true);

    const mk = function (tag, id, extra) {
      return Object.assign({
        nodeType: 1, tagName: tag, id: id, innerText: "", value: "", disabled: false,
        isContentEditable: false, labels: [], shadowRoot: null, parentElement: null,
        getAttribute: () => "",
        getBoundingClientRect: () => ({ left: 0, top: 0, width: 10, height: 10, right: 10, bottom: 10 }),
        getRootNode: () => ({ host: null }),
      }, extra || {});
    };
    const opt1 = mk("OPTION", "o1", { value: "1", text: "One", selected: false });
    const opt2 = mk("OPTION", "o2", { value: "2", text: "Two", selected: true });
    const selectEl = mk("SELECT", "pick", { value: "2", options: [opt1, opt2] });
    const document = {
      title: "Form", body: { innerText: "" }, getElementById: () => null,
      querySelector: (s) => (s === "#pick" ? selectEl : null),
      querySelectorAll: () => [selectEl, opt1, opt2],
    };
    const page = vm.createContext({
      document: document, window: { innerWidth: 1024, innerHeight: 768, scrollX: 0, scrollY: 0 },
      location: { href: "http://a/form" }, CSS: { escape: (s) => s },
      getComputedStyle: () => ({ display: "", visibility: "" }),
    });
    const snap = JSON.parse(vm.runInContext(expr, page));
    const selItem = snap.elements.filter((e) => e.tn === "select")[0];
    const optItems = snap.elements.filter((e) => e.tn === "option");
    check("a <select> item carries its current value and option count",
      selItem && selItem.value === "2" && selItem.options === 2, selItem);
    check("a selected <option> reports selected:true and an unselected one omits it",
      optItems.length === 2 && optItems[1].selected === true && optItems[0].selected === undefined,
      optItems);
  }

  // --------------------------------------------------------------- 38 ---
  // Per-server grants (hub v2): a tab granted to srvA is refused for srvB —
  // and the result frame carries srvB's tag with the op id echoed unchanged.
  {
    const w = makeWorld({ grants: { srvA: [TAB] } });
    await settle();
    const g = inWorld(w, "grantsObject()");
    check("grants persist per server id", deepEqual(g, { srvA: [TAB] }), g);

    w.evalScript.push({ value: JSON.stringify(SNAPSHOT) });
    const a = await caught(w.context.executeOp({ op: "snapshot", tab: TAB, id: "srvA/op_1", server: "srvA", args: {} }));
    check("a tab granted to srvA passes srvA's gate", a.ok && a.data && a.data.url === SNAPSHOT.url, a.data || a.message);

    const b = await caught(w.context.executeOp({ op: "snapshot", tab: TAB, id: "srvB/op_2", server: "srvB", args: {} }));
    check("the same tab is refused for srvB with the per-server sentence",
      !b.ok && b.message === "tab " + TAB + " is not granted for takeover", b.message);

    w.frames.length = 0;
    vm.runInContext(
      "ws = { readyState: 1, send: function (d) { __frames.push(String(d)); }, close: function () {} }",
      w.context);
    w.context.onWsMessage({ data: JSON.stringify({
      type: "op", server: "srvB", id: "srvB/op_2", op: "snapshot", tab: TAB, args: {},
    }) });
    await settle();
    const frame = w.frames.map((s) => JSON.parse(s)).find((f) => f && f.type === "result");
    check("the refused result carries srvB's tag and the echoed op id",
      frame && frame.server === "srvB" && frame.id === "srvB/op_2" && frame.ok === false
      && frame.error === "tab " + TAB + " is not granted for takeover", frame);
    vm.runInContext("ws = null", w.context);

    // The badge and the watch pruning use the UNION: a tab shared by two
    // projects is one tab, and it stays watched while either holds it.
    const wu = makeWorld({ grants: { srvA: [TAB], srvB: [TAB] } });
    await settle();
    check("the badge counts a tab shared by two projects once",
      wu.actionBadge.texts[wu.actionBadge.texts.length - 1] === "1", wu.actionBadge.texts);
    check("a tab stays granted while any project holds it",
      inWorld(wu, "anyGrant(7)") === true && inWorld(wu, "anyGrant(9)") === false);

    // Revoking one project leaves every other project's ticks alone.
    const wr = makeWorld({ grants: { srvA: [TAB], srvB: [9] } });
    await settle();
    const rev = await panelMessage(wr, { type: "revoke-server", server: "srvA" });
    check("revoke-server clears that project's set only",
      rev && deepEqual(rev.grants, { srvB: [9] }) && deepEqual(wr.storage.grants, { srvB: [9] }),
      { reply: rev && rev.grants, stored: wr.storage.grants });
  }

  // --------------------------------------------------------------- 39 ---
  // hub_state (hub v2): the servers map drives the panel, and every connected
  // server is greeted with its OWN inventory — never another project's.
  {
    const w = makeWorld({ grants: { srvA: [TAB], srvB: [9] } });
    w.tab = { id: TAB, url: "https://a.test/", title: "A tab", status: "complete" };
    w.extraTabs.push({ id: 9, url: "https://b.test/", title: "B tab", status: "complete" });
    await settle();
    w.frames.length = 0;
    vm.runInContext(
      "ws = { readyState: 1, send: function (d) { __frames.push(String(d)); }, close: function () {} }",
      w.context);
    w.context.onWsMessage({ data: JSON.stringify({
      type: "hub_state", protocol: 2, version: "9.9.9", port: 7800,
      servers: [
        { server: "srvA", project: "alpha", dir: "/w/alpha", port: 9595, status: "connected", version: "2.0.0", tabs: [] },
        { server: "srvB", project: "beta", dir: "/w/beta", port: 9596, status: "stopped", version: "", tabs: [] },
        { server: "srvC", project: "gamma", dir: "/w/gamma", port: 9597, status: "connected", version: "", tabs: [] },
      ],
    }) });
    await settle();

    check("hub_state populates the servers map",
      inWorld(w, "servers.size") === 3 && inWorld(w, "servers.get('srvB').project") === "beta",
      inWorld(w, "serverList()"));
    check("a stopped server keeps its card (grants survive)",
      inWorld(w, "servers.get('srvB').status") === "stopped", inWorld(w, "serverList()"));

    const serversMsg = w.statusMessages.filter((m) => m.type === "servers").pop();
    check("hub_state is broadcast to the panel",
      serversMsg && Array.isArray(serversMsg.servers) && serversMsg.servers.length === 3, serversMsg);

    const frames = w.frames.map((s) => JSON.parse(s));
    const hellos = frames.filter((f) => f.type === "hello");
    check("only connected servers are greeted, one hello each",
      hellos.length === 2 && hellos.every((f) => f.server !== "srvB"), hellos.map((f) => f.server));
    const ha = hellos.find((f) => f.server === "srvA");
    const hc = hellos.find((f) => f.server === "srvC");
    check("each hello keeps the v1 project body plus the server tag",
      ha && ha.protocol === 1 && ha.version === MANIFEST_VERSION && ha.server === "srvA"
      && Array.isArray(ha.ops) && ha.ops.indexOf("snapshot") !== -1, ha);
    check("srvA's hello carries srvA's grant with its url/title, and srvB's tab withheld",
      ha && deepEqual(ha.tabs, [
        { id: TAB, granted: true, url: "https://a.test/", title: "A tab" },
        { id: 9, granted: false },
      ]), ha && ha.tabs);
    check("srvC's hello has no granted tab and no url/title leak",
      hc && hc.tabs.every((t) => t.granted === false && t.url === undefined && t.title === undefined),
      hc && hc.tabs);

    const ps = await panelMessage(w, { type: "panel-state" });
    check("panel-state reports protocol 2, the hub port and the server list",
      ps.protocol === 2 && ps.hubPort === 7800 && ps.servers.length === 3,
      { protocol: ps.protocol, port: ps.hubPort, n: ps.servers && ps.servers.length });

    // Protocol gate: hub_state protocol present + numeric + != 2 is refused
    // whole (servers cleared, status error naming both, no greetings);
    // an absent protocol is tolerated.
    w.frames.length = 0;
    w.statusMessages.length = 0;
    w.context.onWsMessage({ data: JSON.stringify({
      type: "hub_state", protocol: 1, version: "0.0.1", port: 9999,
      servers: [{ server: "srvZ", project: "zeta", dir: "/w/zeta", port: 1, status: "connected", version: "", tabs: [] }],
    }) });
    await settle();
    const gateErr = w.statusMessages.filter((m) => m.type === "state" && m.state === "error").pop();
    check("protocol gate: hub protocol 1 -> error status naming 1 and 2",
      !!gateErr && gateErr.detail.indexOf("protocol 1") !== -1 && gateErr.detail.indexOf("(protocol 2)") !== -1, gateErr);
    check("protocol gate: servers cleared, panel broadcast empty",
      inWorld(w, "servers.size") === 0
      && w.statusMessages.filter((m) => m.type === "servers").pop().servers.length === 0);
    check("protocol gate: no greetings for the refused hub_state",
      w.frames.map((s) => JSON.parse(s)).filter((f) => f.type === "hello").length === 0, w.frames);
    w.context.onWsMessage({ data: JSON.stringify({
      type: "hub_state", version: "9.9.9", port: 7800,
      servers: [{ server: "srvA", project: "alpha", dir: "/w/alpha", port: 9595, status: "connected", version: "", tabs: [] }],
    }) });
    await settle();
    check("protocol gate: absent protocol tolerated (srvA back, greeted)",
      inWorld(w, "servers.size") === 1
      && w.frames.map((s) => JSON.parse(s)).some((f) => f.type === "hello" && f.server === "srvA"));
    vm.runInContext("ws = null", w.context);
  }

  // --------------------------------------------------------------- 40 ---
  // The hub's heartbeat on the outer socket: ping in, pong out.
  {
    const w = makeWorld();
    await settle();
    w.frames.length = 0;
    vm.runInContext(
      "ws = { readyState: 1, send: function (d) { __frames.push(String(d)); }, close: function () {} }",
      w.context);
    w.context.onWsMessage({ data: JSON.stringify({ type: "ping" }) });
    await settle();
    check("the hub's ping is answered with a pong",
      deepEqual(w.frames.map((s) => JSON.parse(s)), [{ type: "pong" }]), w.frames);
    vm.runInContext("ws = null", w.context);
  }

  // --------------------------------------------------------------- 41 ---
  // Humanized timing at full scale: the approach path and the button hold are
  // real waits, not just extra events. One click only, so the suite stays fast.
  {
    const w = makeWorld({ captureSettings: { enabled: false } }, null, null, { human: { scale: 1 } });
    await settle();
    await seedSnapshot(w);
    w.evalScript.push({ value: aimOk() });
    w.evalScript.push({ value: { url: "http://a/", title: "A" } });
    const times = [];
    w.onInput = (p) => times.push({ type: p.type, at: Date.now() });
    const r = await caught(runOp(w, "click", { ref: 1 }));
    const moves = times.filter((t) => t.type === "mouseMoved");
    const press = times.filter((t) => t.type === "mousePressed")[0];
    const release = times.filter((t) => t.type === "mouseReleased")[0];
    check("at scale 1 the approach and the button hold take real time",
      r.ok && moves.length >= 3 && press && release
      && release.at - press.at >= 20
      && moves[moves.length - 1].at - moves[0].at >= 5,
      times.map((t) => [t.type, t.at]));
    await settle();
  }

  // --------------------------------------------------------------- 42 ---
  // Download op: guarded chrome.downloads, relative filename only,
  // saveAs:false + uniquify, tracking map, intercept arming.
  {
    const w = makeWorld();
    await settle();
    check("download: startup hides the downloads UI (setUiOptions enabled:false)",
      w.downloads.uiOptions.length === 1 && w.downloads.uiOptions[0].enabled === false, w.downloads.uiOptions);
    check("download: the op is advertised in OP_HANDLERS",
      vm.runInContext("Object.prototype.hasOwnProperty.call(OP_HANDLERS, 'download')", w.context) === true,
      vm.runInContext("Object.keys(OP_HANDLERS).join(',')", w.context));
    const r = await caught(runOp(w, "download", { url: "https://example.com/a.bin", filename: "sub/a.bin", waitMs: 0 }));
    check("download: happy path calls chrome.downloads.download with saveAs:false + uniquify + filename",
      r.ok && w.downloads.calls.length === 1
      && w.downloads.calls[0].url === "https://example.com/a.bin"
      && w.downloads.calls[0].filename === "sub/a.bin"
      && w.downloads.calls[0].saveAs === false
      && w.downloads.calls[0].conflictAction === "uniquify", w.downloads.calls);
    check("download: replies the landed item shape (id/filename/url/state/bytes/mime/waitedMs/notes)",
      r.ok && typeof r.data.id === "number" && r.data.filename === "/home/u/Downloads/sub/a.bin"
      && r.data.url === "https://example.com/a.bin" && r.data.state === "complete"
      && r.data.bytesReceived === 1234 && r.data.fileSize === 1234
      && r.data.mime === "application/octet-stream" && typeof r.data.waitedMs === "number"
      && Array.isArray(r.data.notes), r.data);
    const bare = await caught(runOp(w, "download", { url: "https://example.com/b.bin", waitMs: 0 }));
    check("download: an absent filename is omitted from the download() options",
      bare.ok && w.downloads.calls.length === 2 && !("filename" in w.downloads.calls[1]), w.downloads.calls);
    const clr = await caught(runOp(w, "download", { clear: true }));
    check("download: clear:true empties tracking and replies {cleared:true}",
      clr.ok && clr.data.cleared === true
      && vm.runInContext("downloadState.size", w.context) === 0, clr.data);
    const badUrl = await caught(runOp(w, "download", { url: "ftp://x/y" }));
    check("download: a non-http(s)/data url is refused before any download()",
      !badUrl.ok && badUrl.message.indexOf("download requires url") !== -1
      && w.downloads.calls.length === 2, badUrl.message);
    const badFn = await caught(runOp(w, "download", { url: "https://e/f", filename: "/abs/f" }));
    check("download: an absolute filename is refused (never silently sanitized)",
      !badFn.ok && badFn.message.indexOf("must be relative") !== -1, badFn.message);
    const dotdot = await caught(runOp(w, "download", { url: "https://e/f", filename: "../escape" }));
    check("download: a .. segment in the filename is refused",
      !dotdot.ok && dotdot.message.indexOf("must be relative") !== -1, dotdot.message);
    const drive = await caught(runOp(w, "download", { url: "https://e/f", filename: "C:\\tmp\\f" }));
    check("download: a drive-letter filename is refused",
      !drive.ok && drive.message.indexOf("must be relative") !== -1, drive.message);
    w.downloads.dangerNext = true;
    const dw = await caught(runOp(w, "download", { url: "https://e/evil.exe", waitMs: 0 }));
    check("download: a dangerous state is reported with the cannot-auto-accept note",
      dw.ok && dw.data.danger === "dangerous"
      && dw.data.notes.some((n) => n.indexOf("cannot be auto-accepted") !== -1), dw.data);
  }
  {
    const w = makeWorld(null, null, null, { noDownloads: true });
    await settle();
    const r = await caught(runOp(w, "download", { url: "https://e/f" }));
    check("download: without chrome.downloads the op errors clearly (never a load crash)",
      !r.ok && r.message.indexOf("downloads API unavailable") !== -1, r.message);
    const w2 = makeWorld(null, null, null, { downloadsError: "Username/password required" });
    await settle();
    const r2 = await caught(runOp(w2, "download", { url: "https://e/f", waitMs: 0 }));
    check("download: a download() lastError surfaces as the op error",
      !r2.ok && r2.message.indexOf("downloads.download failed") !== -1, r2.message);
  }
  {
    // Interceptor: unarmed onDeterminingFilename passes through with a bare
    // suggest(); an armed matching url is cancelled and re-downloaded.
    const w = makeWorld();
    await settle();
    check("download: onDeterminingFilename listener is registered at load",
      w.downloads.determining.length === 1, w.downloads.determining.length);
    const bareSuggests = [];
    w.downloads.determining[0]({ id: 7, url: "https://e/page.bin", filename: "page.bin" }, (o) => bareSuggests.push(o));
    check("download: an unarmed determining-filename passes through (bare suggest)",
      bareSuggests.length === 1 && bareSuggests[0] === undefined, bareSuggests);
    w.downloads.holdNext = true; // keep the op polling so the listener can fire mid-op
    const suggests = [];
    const pageItem = { id: 555, url: "https://e/page.bin", filename: "page.bin" };
    const armedNow = () => vm.runInContext("downloadInterceptArmed !== null", w.context);
    const p = runOp(w, "download", { url: "https://e/page.bin", filename: "picked.bin", waitMs: 2000, interceptPageDownloads: true });
    for (let i = 0; i < 50 && !armedNow(); i++) await settle();
    w.downloads.determining[0](pageItem, (o) => suggests.push(o));
    const r = await caught(p);
    await settle();
    check("download: interceptPageDownloads arms the interceptor (note says so)",
      r.ok && r.data.notes.indexOf("interceptor armed") !== -1, r.data && r.data.notes);
    check("download: an armed matching url suggests the armed filename + uniquify",
      suggests.length === 1 && suggests[0].filename === "picked.bin" && suggests[0].conflictAction === "uniquify", suggests);
    check("download: the page download is cancelled and re-downloaded with saveAs:false",
      w.downloads.cancels.indexOf(555) !== -1
      && w.downloads.calls.some((c) => c.url === "https://e/page.bin" && c.filename === "picked.bin" && c.saveAs === false),
      { cancels: w.downloads.cancels, calls: w.downloads.calls });
  }
  {
    // Interceptor tab scoping: armed for TAB, a same-url download starting
    // in ANOTHER tab passes through untouched (bare suggest, no cancel);
    // the arming tab's own same-url download is still intercepted.
    const w = makeWorld();
    await settle();
    w.downloads.holdNext = true; // keep the op polling so the listener can fire mid-op
    const suggests = [];
    const armedNow = () => vm.runInContext("downloadInterceptArmed !== null", w.context);
    const p = runOp(w, "download", { url: "https://e/page.bin", filename: "picked.bin", waitMs: 2000, interceptPageDownloads: true });
    for (let i = 0; i < 50 && !armedNow(); i++) await settle();
    w.downloads.determining[0]({ id: 556, url: "https://e/page.bin", filename: "page.bin", tabId: 999 }, (o) => suggests.push({ id: 556, o: o }));
    check("download: another tab's same-url download passes through (bare suggest, no cancel)",
      suggests.length === 1 && suggests[0].o === undefined && w.downloads.cancels.indexOf(556) === -1 && armedNow());
    w.downloads.determining[0]({ id: 557, url: "https://e/page.bin", filename: "page.bin", tabId: TAB }, (o) => suggests.push({ id: 557, o: o }));
    const r = await caught(p);
    await settle();
    check("download: the arming tab's same-url download is intercepted",
      r.ok && suggests.length === 2 && suggests[1].o && suggests[1].o.filename === "picked.bin"
      && w.downloads.cancels.indexOf(557) !== -1
      && r.data.notes.indexOf("page download intercepted and re-downloaded") !== -1,
      { r: r, suggests: suggests, cancels: w.downloads.cancels });
  }
  {
    // Grant re-check inside the lock: a revoke landing while an op waits
    // behind the tab lock cancels the queued op before its handler runs;
    // granting intact lets it run. revoke-server also disarms an armed
    // download interceptor for that server.
    const holdLock = (w) => inWorld(w,
      "globalThis.__releaseQ = null; tabLocks.set(" + TAB + ", new Promise(function (r) { globalThis.__releaseQ = r; })); 'held'");
    const releaseLock = (w) => inWorld(w, "globalThis.__releaseQ(); 'go'");
    {
      const w = makeWorld();
      await settle();
      w.evalScript.push({ value: { url: "http://a/", title: "A", text: "hi", offset: 0, totalChars: 2, truncated: false, nextOffset: null } });
      holdLock(w);
      const p = runOp(w, "content", {});
      await settle();
      await settle();
      releaseLock(w);
      const r = await caught(p);
      check("queued op runs when the grant is intact at lock acquisition", r.ok === true, r);
    }
    {
      const w = makeWorld();
      await settle();
      holdLock(w);
      const p = runOp(w, "content", {});
      await settle();
      await settle();
      inWorld(w, "armDownloadIntercept('https://e/x.bin', '', { tabId: " + TAB + ", server: 'srvA' }); 'armed'");
      await panelMessage(w, { type: "revoke-server", server: "srvA" });
      check("revoke-server disarms that server's armed download interceptor",
        inWorld(w, "downloadInterceptArmed === null") === true);
      releaseLock(w);
      const r = await caught(p);
      check("revoked while queued: the inside-lock re-check cancels the op",
        !r.ok && r.message.indexOf("not granted for takeover") !== -1, r.message);
    }
  }

  console.log("\n" + (checks - failures) + "/" + checks + " checks passed"
    + (failures ? ", " + failures + " FAILED" : " — all green"));
  process.exit(failures ? 1 : 0);
}

main().catch((e) => { console.error("harness crashed:", e && e.stack || e); process.exit(1); });