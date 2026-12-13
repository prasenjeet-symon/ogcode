#!/usr/bin/env node
// Pin harness for the Firefox drive layer (vanilla JS, zero dependencies —
// run with: node firefox_driver.test.js).
//
// Loads background.js AND firefox-driver.js into ONE vm context — the same
// shared global scope the Firefox build's background.scripts get — with
// chrome.debugger ABSENT and chrome.scripting PRESENT. Everything is a
// self-contained stub; no Firefox is involved.
//
// Pinned surface (the spec's CDP -> Firefox mapping table):
//   evalIn            -> chrome.scripting.executeScript, {ok,value}/{ok,error}
//   Input.*           -> one in-page expression per dispatch (asserted on the
//                        recorded executeScript args)
//   insertText        -> execCommand("insertText") with a value-setter fallback
//   Page.captureScreenshot -> activate, captureVisibleTab, restore previous
//   DOM.setFileInputFiles / Network.getResponseBody -> documented rejections
//   Emulation.setDeviceMetricsOverride -> {unsupported:true} sentinel;
//   Emulation.clearDeviceMetricsOverride / *.enable -> resolve {}
//   Page.handleJavaScriptDialog -> reports the AUTO answer, never the request
//   ensureWatch       -> webRequest ring + page-script registration, idempotent,
//                        inert when capture is off
//   opSnapshot/opContent/opNetwork/opConsole/opDialog end-to-end through it.
"use strict";

const fs = require("fs");
const path = require("path");
const vm = require("vm");

const BACKGROUND = fs.readFileSync(path.join(__dirname, "background.js"), "utf8");
const DRIVER = fs.readFileSync(path.join(__dirname, "firefox-driver.js"), "utf8");
const MANIFEST = JSON.parse(fs.readFileSync(path.join(__dirname, "manifest.json"), "utf8"));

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

const TAB = 7;
const PREV_TAB = 9;
const CAPTURE_B64 = "iVBORw0KGgoAAAANSUhEUg=="; // tiny fake PNG payload
const SNAPSHOT = {
  url: "http://a/",
  title: "A",
  viewport: { w: 1024, h: 768, dpr: 1 },
  elements: [
    { ref: 1, selector: "#btn", tag: "button", text: "Go", tn: "button", disabled: false },
  ],
};

function makeWorld(storage, opts) {
  opts = opts || {};
  const world = {
    storage: Object.assign({
      hub: { origin: "http://127.0.0.1:7800", key: "k", mode: "native" },
      grants: { srvA: [TAB] },
    }, storage || {}),
    storageSession: {},
    scriptCalls: [],        // every chrome.scripting.executeScript call
    scriptCalls_: [],       // every chrome.scripting.registerContentScripts call
    scriptUnregCalls: [],   // every chrome.scripting.unregisterContentScripts call (ids)
    scriptResults: [],      // FIFO of canned page-eval answers: {value}|{error}|{transport}
    webRequest: { onBeforeRequest: [], onHeadersReceived: [], onCompleted: [], onErrorOccurred: [] },
    downloads: { calls: [], items: new Map(), nextId: 61 }, // chrome.downloads stub state (Firefox has the API, no interceptor/UI)
    nativeFileData: [], // chrome.runtime.sendNativeMessage filedata requests
    nativeFileDataReply: null, // canned {type:"filedata"} reply; null = host unreachable
    tabsById: {},
    tabUpdates: [],         // {tabId, props} in call order
    captureVisible: [],     // {windowId, opts}
    activeTabId: PREV_TAB,
    runtimeMessages: [],
    logs: [],
    listeners: [],          // runtime.onMessage listeners (background + driver)
    loadError: null,
  };
  world.tabsById[TAB] = { id: TAB, url: "http://a/", title: "A", status: "complete", windowId: 1, active: false };
  world.tabsById[PREV_TAB] = { id: PREV_TAB, url: "http://b/", title: "B", status: "complete", windowId: 1, active: true };

  const chrome = {
    runtime: {
      lastError: undefined,
      getManifest() { return { version: MANIFEST.version }; },
      onInstalled: { addListener() {} },
      onStartup: { addListener() {} },
      onMessage: { addListener(fn) { world.listeners.push(fn); } },
      sendMessage(msg, cb) {
        world.runtimeMessages.push(msg);
        if (typeof cb === "function") cb();
      },
      sendNativeMessage(app, msg, cb) {
        if (msg && msg.type === "filedata") {
          world.nativeFileData.push({ app: app, msg: JSON.parse(JSON.stringify(msg)) });
          if (world.nativeFileDataReply === null) {
            chrome.runtime.lastError = { message: "Specified native messaging host not found" };
            if (typeof cb === "function") cb(undefined);
            chrome.runtime.lastError = undefined;
            return undefined;
          }
          if (typeof cb === "function") cb(JSON.parse(JSON.stringify(world.nativeFileDataReply)));
          return undefined;
        }
        if (typeof cb === "function") cb(undefined);
        return undefined;
      },
      connectNative() {
        return {
          posted: [],
          onMessage: { addListener() {} },
          onDisconnect: { addListener() {} },
          postMessage(msg) { this.posted.push(msg); },
          disconnect() {},
        };
      },
    },
    action: {
      setBadgeText() {},
      setBadgeBackgroundColor() {},
    },
    alarms: {
      onAlarm: { addListener() {} },
      create(name, info, cb) { if (typeof cb === "function") cb(); },
      clear(name, cb) { if (typeof cb === "function") cb(); },
    },
    storage: {
      local: {
        get(keys, cb) {
          const out = {};
          for (const k of keys || []) out[k] = world.storage[k];
          cb(out);
        },
        set(obj, cb) { Object.assign(world.storage, obj); if (cb) cb(); },
        remove(keys, cb) { for (const k of [].concat(keys)) delete world.storage[k]; if (cb) cb(); },
      },
      session: {
        get(keys, cb) {
          const out = {};
          for (const k of keys || []) out[k] = world.storageSession[k];
          cb(out);
        },
        set(obj, cb) { Object.assign(world.storageSession, obj); if (cb) cb(); },
        remove(keys, cb) { for (const k of [].concat(keys)) delete world.storageSession[k]; if (cb) cb(); },
      },
      onChanged: { addListener() {} },
    },
    tabs: {
      onCreated: { addListener() {} },
      onUpdated: { addListener() {}, removeListener() {} },
      onRemoved: { addListener() {} },
      onReplaced: { addListener() {} },
      get(tabId, cb) {
        const t = world.tabsById[tabId];
        if (t) { cb(Object.assign({}, t)); return; }
        chrome.runtime.lastError = { message: "No tab with id " + tabId };
        cb(undefined);
        chrome.runtime.lastError = undefined;
      },
      update(tabId, props, cb) {
        world.tabUpdates.push({ tabId: tabId, props: Object.assign({}, props) });
        const t = world.tabsById[tabId];
        if (t && props && props.active === true) {
          for (const id of Object.keys(world.tabsById)) world.tabsById[id].active = false;
          t.active = true;
          world.activeTabId = tabId;
        }
        if (typeof cb === "function") cb(t ? Object.assign({}, t) : undefined);
      },
      query(q, cb) {
        let list = Object.keys(world.tabsById).map((id) => world.tabsById[id]);
        if (q && q.active === true) list = list.filter((t) => t.active === true);
        if (q && typeof q.windowId === "number") list = list.filter((t) => t.windowId === q.windowId);
        cb(list.map((t) => Object.assign({}, t)));
      },
      create(props, cb) { cb({ id: TAB }); },
      remove(tabId, cb) { if (cb) cb(); },
      reload(tabId, props, cb) { if (typeof props === "function") cb = props; if (cb) cb(); },
      goBack(tabId, cb) { if (cb) cb(); },
      goForward(tabId, cb) { if (cb) cb(); },
      captureVisibleTab(windowId, opts, cb) {
        if (typeof windowId === "object") { cb = opts; opts = windowId; windowId = undefined; }
        if (typeof opts === "function") { cb = opts; opts = undefined; }
        world.captureVisible.push({ windowId: windowId, opts: opts || {} });
        cb("data:image/png;base64," + CAPTURE_B64);
      },
    },
    scripting: {
      executeScript(details, cb) {
        world.scriptCalls.push({
          target: details && details.target,
          args: details && details.args,
          files: details && details.files,
          world: details && details.world,
          funcType: typeof (details && details.func),
        });
        if (details && details.func && world.scriptResults.length) {
          const next = world.scriptResults.shift();
          if (next.transport) {
            chrome.runtime.lastError = { message: next.transport };
            cb([]);
            chrome.runtime.lastError = undefined;
            return undefined;
          }
          const result = next.error !== undefined
            ? { ok: false, error: next.error }
            : { ok: true, value: next.value === undefined ? null : next.value };
          cb([{ result: result }]);
          return undefined;
        }
        cb([{ result: null }]);
        return undefined;
      },
      registerContentScripts(defs, cb) {
        world.scriptCalls_.push(defs);
        if (typeof cb === "function") cb();
      },
      unregisterContentScripts(details, cb) {
        world.scriptUnregCalls.push(details && details.ids ? details.ids.slice() : details);
        if (typeof cb === "function") cb();
      },
    },
    downloads: {
      // Firefox shape: download/search exist; NO onDeterminingFilename and
      // NO setUiOptions (background.js must feature-detect both).
      download(options, cb) {
        world.downloads.calls.push(Object.assign({}, options));
        const id = world.downloads.nextId++;
        world.downloads.items.set(id, {
          id: id, url: options.url, finalUrl: options.url,
          filename: "/home/u/Downloads/" + (options.filename || "download.bin"),
          state: "complete", danger: "safe", error: "",
          bytesReceived: 42, fileSize: 42, mime: "text/plain",
        });
        cb(id);
      },
      search(query, cb) {
        const item = world.downloads.items.get(query && query.id);
        cb(item ? [Object.assign({}, item)] : []);
      },
      cancel(id, cb) { if (typeof cb === "function") cb(); },
      onCreated: { addListener() {} },
      onChanged: { addListener() {} },
    },
    webRequest: {
      onBeforeRequest: { addListener(fn) { world.webRequest.onBeforeRequest.push(fn); } },
      onHeadersReceived: { addListener(fn) { world.webRequest.onHeadersReceived.push(fn); } },
      onCompleted: { addListener(fn) { world.webRequest.onCompleted.push(fn); } },
      onErrorOccurred: { addListener(fn) { world.webRequest.onErrorOccurred.push(fn); } },
    },
  };

  const sandbox = {
    chrome: chrome,
    WebSocket: function (url) {
      this.url = url;
      this.readyState = 0;
      this.sent = [];
      this.close = function () {};
    },
    URL: URL,
    console: {
      log() {},
      warn() { world.logs.push(Array.prototype.join.call(arguments, " ")); },
      error() { world.logs.push(Array.prototype.join.call(arguments, " ")); },
    },
    setTimeout: setTimeout,
    clearTimeout: clearTimeout,
    setInterval: setInterval,
    clearInterval: clearInterval,
    atob: function (s) { return Buffer.from(s, "base64").toString("binary"); },
    btoa: function (s) { return Buffer.from(s, "binary").toString("base64"); },
  };
  world.context = vm.createContext(sandbox);
  try {
    vm.runInContext(BACKGROUND, world.context, { filename: "background.js" });
    vm.runInContext(DRIVER, world.context, { filename: "firefox-driver.js" });
  } catch (e) {
    world.loadError = e;
    console.log("FAIL - background.js + firefox-driver.js did not evaluate: " + (e && e.message));
    failures++;
  }
  return world;
}

async function settle() {
  for (let i = 0; i < 8; i++) await new Promise((r) => setImmediate(r));
}

function inWorld(world, expr) { return vm.runInContext(expr, world.context); }

async function caught(promise) {
  try { const data = await promise; return { ok: true, data: data }; }
  catch (e) { return { ok: false, message: e && e.message ? String(e.message) : String(e) }; }
}

function runOp(world, op, args) {
  return world.context.executeOp({ op: op, tab: TAB, id: 1, server: "srvA", args: args || {} });
}

function lastScript(world) {
  return world.scriptCalls[world.scriptCalls.length - 1];
}

function lastExpression(world) {
  const call = lastScript(world);
  return call && call.args && typeof call.args[0] === "string" ? call.args[0] : "";
}

function fireWebRequest(world, event, details) {
  for (const fn of world.webRequest[event]) fn(Object.assign({ tabId: TAB }, details));
}

function firePage(world, record) {
  for (const fn of world.listeners) fn({ type: "ogfx-page", record: record }, { tab: { id: TAB } }, function () {});
}

function consoleEntries(world) { return inWorld(world, "consoleRings.get(" + TAB + ") || []"); }
function netEntries(world) { return inWorld(world, "netRings.get(" + TAB + ") || []"); }

const CAPTURE_ON = { captureSettings: { enabled: true, max: 300, network: true, console: true } };

// ---------------------------------------------------------------------------
async function main() {
  // ---------------------------------------------------------------- 1 ---
  // The pair loads in one shared global scope with no chrome.debugger.
  {
    const world = makeWorld();
    await settle();
    check("background.js + firefox-driver.js load together (no chrome.debugger)", world.loadError === null,
      world.loadError && world.loadError.message);
    check("dbgSend/dbgAttach/evalIn/withDebugger/ensureWatch are functions after the pair loads",
      ["dbgSend", "dbgAttach", "dbgDetach", "evalIn", "withDebugger", "ensureWatch"].every(
        (n) => typeof world.context[n] === "function"));
  }

  // ---------------------------------------------------------------- 2 ---
  // evalIn routes through chrome.scripting.executeScript and translates the
  // {ok,value}/{ok:false,error} envelope.
  {
    const world = makeWorld();
    await settle();
    world.scriptResults.push({ value: 42 });
    const v = await world.context.evalIn(TAB, "1+1");
    const call = lastScript(world);
    check("evalIn resolves the executeScript value", v === 42, v);
    check("evalIn targets the requested tab", !!call && call.target && call.target.tabId === TAB, call && call.target);
    check("evalIn passes the expression as the func's first arg",
      !!call && call.args && call.args[0] === "1+1", call && call.args);
    check("evalIn passes a serialisable function, not an eval'd string",
      !!call && call.funcType === "function", call && call.funcType);

    world.scriptResults.push({ error: "boom" });
    const bad = await caught(world.context.evalIn(TAB, "throw new Error('boom')"));
    check("evalIn turns a page error into Error('page evaluation failed: ...')",
      bad.ok === false && bad.message === "page evaluation failed: boom", bad);

    const empty = await world.context.evalIn(TAB, "void 0");
    check("evalIn returns null for undefined", empty === null, empty);

    world.scriptResults.push({ transport: "Cannot access contents of the page" });
    const transport = await caught(world.context.evalIn(TAB, "1"));
    check("evalIn rejects when executeScript itself fails",
      transport.ok === false && /page evaluation failed: Cannot access/.test(transport.message), transport);
  }
  // --------------------------------------------------------------- 2b ---
  // A strict page CSP refuses the injected eval in Firefox. The bare
  // "blocked by CSP" text gains the way out exactly once on both paths; an
  // ordinary page error is left exactly as it was.
  {
    const world = makeWorld();
    await settle();
    const HINT = " \u2014 the page's Content-Security-Policy refuses extension eval in Firefox; " +
      "drive this page in Chrome (browser_navigate it in a Chrome tab) or use ops that do not " +
      "evaluate, such as browser_navigate and browser_screenshot.";

    world.scriptResults.push({ error: "call to eval() blocked by CSP" });
    const blocked = await caught(world.context.evalIn(TAB, "document.title"));
    check("a CSP-blocked in-page eval gains the Chrome/ops guidance exactly once",
      blocked.ok === false &&
      blocked.message === "page evaluation failed: call to eval() blocked by CSP" + HINT &&
      blocked.message.split("Content-Security-Policy").length === 2, blocked);

    world.scriptResults.push({ transport: "call to eval() blocked by CSP" });
    const viaTransport = await caught(world.context.evalIn(TAB, "document.title"));
    check("the runtime.lastError/transport path gains the same guidance exactly once",
      viaTransport.ok === false &&
      viaTransport.message === "page evaluation failed: call to eval() blocked by CSP" + HINT &&
      viaTransport.message.split("Content-Security-Policy").length === 2, viaTransport);

    world.scriptResults.push({ transport: "Content Security Policy: call to eval() blocked by CSP" + HINT });
    const twice = await caught(world.context.evalIn(TAB, "document.title"));
    check("an already-annotated CSP error is not given the guidance a second time",
      twice.ok === false && twice.message.split("Content-Security-Policy").length === 2, twice);

    world.scriptResults.push({ error: "element not found" });
    const plain = await caught(world.context.evalIn(TAB, "document.title"));
    check("an ordinary page error is unchanged by the CSP guidance",
      plain.ok === false && plain.message === "page evaluation failed: element not found", plain);
  }

  // ---------------------------------------------------------------- 3 ---
  // Input.* -> one in-page expression per dispatch, with faithful fields.
  {
    const world = makeWorld();
    await settle();
    await world.context.dbgSend(TAB, "Input.dispatchMouseEvent", {
      type: "mousePressed", x: 120, y: 200, button: "left", buttons: 1,
      clickCount: 1, modifiers: 2 /* Ctrl */,
    });
    let expr = lastExpression(world);
    check("mousePressed -> mousedown MouseEvent", /MouseEvent\('mousedown'/.test(expr), expr.slice(0, 120));
    check("mouse event carries clientX/clientY and view:window",
      /clientX: x/.test(expr) && /clientY: y/.test(expr) && /view: window/.test(expr), expr);
    check("mouse event carries button/buttons and the Ctrl modifier",
      /button: 0/.test(expr) && /buttons: 1/.test(expr) && /ctrlKey: mods.ctrl/.test(expr), expr);
    check("mouse event is bubbles+cancelable+composed",
      /bubbles: true/.test(expr) && /cancelable: true/.test(expr) && /composed: true/.test(expr), expr);
    check("mouse target is resolved with elementFromPoint",
      /document\.elementFromPoint\(x, y\)/.test(expr), expr);

    await world.context.dbgSend(TAB, "Input.dispatchMouseEvent", {
      type: "mouseReleased", x: 120, y: 200, button: "left", buttons: 0, clickCount: 2,
    });
    expr = lastExpression(world);
    check("mouseReleased -> mouseup + click", /MouseEvent\('mouseup'/.test(expr) && /MouseEvent\('click'/.test(expr), expr);
    check("a second clickCount also emits dblclick", /MouseEvent\('dblclick'/.test(expr), expr);

    await world.context.dbgSend(TAB, "Input.dispatchMouseEvent", {
      type: "mouseWheel", x: 10, y: 20, deltaX: 0, deltaY: 600,
    });
    expr = lastExpression(world);
    check("mouseWheel -> WheelEvent with delta + an explicit scroll",
      /WheelEvent\('wheel'/.test(expr) && /deltaY: dy/.test(expr) && /scrollBy/.test(expr), expr);

    await world.context.dbgSend(TAB, "Input.dispatchKeyEvent", {
      type: "keyDown", key: "Enter", code: "Enter", windowsVirtualKeyCode: 13, text: "\r", modifiers: 0,
    });
    expr = lastExpression(world);
    check("keyDown -> KeyboardEvent('keydown')", /KeyboardEvent\('keydown'/.test(expr), expr);
    check("KeyboardEvent carries key/code/modifiers",
      /key: "Enter"/.test(expr) && /code: "Enter"/.test(expr) &&
      /ctrlKey: (?:true|false)/.test(expr) && /altKey: (?:true|false)/.test(expr) &&
      /shiftKey: (?:true|false)/.test(expr) && /metaKey: (?:true|false)/.test(expr), expr);
    check("Enter is not treated as a printable (no keypress/insertion)",
      !/keypress/.test(expr) && !/ogfxInsert\(/.test(expr), expr);

    await world.context.dbgSend(TAB, "Input.dispatchKeyEvent", {
      type: "keyDown", key: "a", code: "KeyA", windowsVirtualKeyCode: 65, text: "a", modifiers: 0,
    });
    expr = lastExpression(world);
    check("a printable keyDown also fires keypress and inserts the text",
      /KeyboardEvent\('keypress'/.test(expr) && /ogfxInsert\("a"\)/.test(expr), expr);

    await world.context.dbgSend(TAB, "Input.dispatchKeyEvent", {
      type: "keyUp", key: "a", code: "KeyA", windowsVirtualKeyCode: 65, modifiers: 0,
    });
    check("keyUp -> KeyboardEvent('keyup')", /KeyboardEvent\('keyup'/.test(lastExpression(world)));

    await world.context.dbgSend(TAB, "Input.insertText", { text: "héllo" });
    expr = lastExpression(world);
    check("insertText prefers execCommand('insertText')",
      /execCommand\('insertText', false, text\)/.test(expr), expr);
    check("insertText has a native value-setter + input-event fallback",
      /HTMLInputElement\.prototype/.test(expr) && /InputEvent\('input'/.test(expr), expr);
    check("insertText carries the text as a JSON literal", /"héllo"/.test(expr), expr);
  }

  // ---------------------------------------------------------------- 4 ---
  // Screenshot: activate -> captureVisibleTab -> restore the previous tab.
  {
    const world = makeWorld();
    await settle();
    const res = await world.context.dbgSend(TAB, "Page.captureScreenshot", { format: "png" });
    check("captureScreenshot returns base64 without the data: prefix", res.data === CAPTURE_B64, res);
    check("captureScreenshot activates the target tab first",
      world.tabUpdates[0] && world.tabUpdates[0].tabId === TAB && world.tabUpdates[0].props.active === true,
      world.tabUpdates);
    check("captureScreenshot captures the tab's window",
      world.captureVisible.length === 1 && world.captureVisible[0].windowId === 1,
      world.captureVisible);
    const last = world.tabUpdates[world.tabUpdates.length - 1];
    check("captureScreenshot restores the previously active tab",
      last && last.tabId === PREV_TAB && last.props.active === true, world.tabUpdates);
  }
  {
    // No previous tab to restore: no dangling update, still captures.
    const world = makeWorld();
    await settle();
    world.tabsById[PREV_TAB].active = false;
    world.tabsById[TAB].active = true;
    const res = await world.context.dbgSend(TAB, "Page.captureScreenshot", {});
    check("captureScreenshot with the tab already active does not restore itself",
      res.data === CAPTURE_B64 && world.tabUpdates.filter((u) => u.tabId === TAB).length === 1,
      world.tabUpdates);
  }

  // ---------------------------------------------------------------- 5 ---
  // Firefox upload bytes path: Runtime.evaluate returnByValue:false hands
  // opUpload a dummy objectId; DOM.setFileInputFiles fetches bytes from
  // the native host ({type:"filedata"}) and attaches them in-page via
  // DataTransfer. Without host bytes it refuses with the filedata sentence.
  {
    const world = makeWorld();
    await settle();
    const objExpr = "(() => {function q(s){return null}return q(\"#f\"); })()";
    const res = await world.context.dbgSend(TAB, "Runtime.evaluate", { expression: objExpr, returnByValue: false });
    check("Runtime.evaluate returnByValue:false returns the dummy ogfx-file-input objectId",
      res && res.result && res.result.objectId === "ogfx-file-input", res);
    world.nativeFileDataReply = {
      ok: true,
      files: [{ name: "a.txt", type: "text/plain", dataB64: Buffer.from("hello").toString("base64") }],
    };
    world.scriptResults.push({ value: { found: true, isFile: true, count: 1, names: ["a.txt"] } });
    const up = await caught(world.context.dbgSend(TAB, "DOM.setFileInputFiles", { files: ["/tmp/a.txt"], objectId: "ogfx-file-input" }));
    check("DOM.setFileInputFiles fetches bytes via sendNativeMessage filedata",
      up.ok && world.nativeFileData.length === 1
      && world.nativeFileData[0].app === "com.ogcode"
      && world.nativeFileData[0].msg.type === "filedata"
      && JSON.stringify(world.nativeFileData[0].msg.paths) === JSON.stringify(["/tmp/a.txt"]), world.nativeFileData);
    const expr = lastExpression(world);
    check("DOM.setFileInputFiles attaches in-page via DataTransfer (File + input/change dispatch)",
      up.ok && expr.indexOf("DataTransfer") !== -1 && expr.indexOf("new File") !== -1
      && expr.indexOf("atob") !== -1 && expr.indexOf("\"#f\"") !== -1
      && expr.indexOf("'input'") !== -1 && expr.indexOf("'change'") !== -1, expr.slice(0, 200));
    check("DOM.setFileInputFiles returns the in-page attach result",
      up.ok && up.data && up.data.count === 1 && up.data.names && up.data.names[0] === "a.txt", up);
    // No host bytes: the honest refusal, not a silent no-op.
    world.nativeFileDataReply = null;
    await world.context.dbgSend(TAB, "Runtime.evaluate", { expression: objExpr, returnByValue: false });
    const refused = await caught(world.context.dbgSend(TAB, "DOM.setFileInputFiles", { files: ["/tmp/a.txt"], objectId: "ogfx-file-input" }));
    check("DOM.setFileInputFiles without host bytes refuses with the filedata sentence",
      refused.ok === false && refused.message.indexOf("upload needs file bytes from the native host") !== -1, refused);
    world.nativeFileDataReply = { ok: true, files: [{ error: "cannot read /tmp/a.txt: permission denied" }] };
    await world.context.dbgSend(TAB, "Runtime.evaluate", { expression: objExpr, returnByValue: false });
    const badFile = await caught(world.context.dbgSend(TAB, "DOM.setFileInputFiles", { files: ["/tmp/a.txt"], objectId: "ogfx-file-input" }));
    check("DOM.setFileInputFiles with a per-file host error refuses honestly",
      badFile.ok === false && badFile.message.indexOf("upload needs file bytes from the native host") !== -1
      && badFile.message.indexOf("permission denied") !== -1, badFile);
  }

  // ---------------------------------------------------------------- 5b --
  // The download op in the Firefox build: chrome.downloads exists but
  // there is no onDeterminingFilename / setUiOptions — the op runs without
  // them and says so in its notes.
  {
    const world = makeWorld();
    await settle();
    const r = await caught(runOp(world, "download", { url: "https://example.com/f.txt", filename: "f.txt", waitMs: 0 }));
    check("download (Firefox): calls chrome.downloads.download with saveAs:false",
      r.ok && world.downloads.calls.length === 1
      && world.downloads.calls[0].filename === "f.txt" && world.downloads.calls[0].saveAs === false, world.downloads.calls);
    check("download (Firefox): replies the landed item with the no-interceptor note",
      r.ok && r.data.state === "complete" && r.data.filename === "/home/u/Downloads/f.txt"
      && Array.isArray(r.data.notes)
      && r.data.notes.some((n) => n.indexOf("Firefox") !== -1 && n.indexOf("onDeterminingFilename") !== -1), r.data);
  }

  // ---------------------------------------------------------------- 5c --
  // Documented rejections and the no-emulation / enable resolves.
  {
    const world = makeWorld();
    await settle();
    await world.context.dbgSend(TAB, "Runtime.evaluate", { expression: "q(\"#f\")", returnByValue: false });
    const up = await caught(world.context.dbgSend(TAB, "DOM.setFileInputFiles", { files: ["/tmp/a"], objectId: "ogfx-file-input" }));
    check("DOM.setFileInputFiles without host bytes rejects with the filedata sentence",
      up.ok === false && up.message.indexOf("upload needs file bytes from the native host") !== -1, up);
    const body = await caught(world.context.dbgSend(TAB, "Network.getResponseBody", { requestId: "r1" }));
    check("Network.getResponseBody rejects with the documented message",
      body.ok === false && body.message === "response bodies are not available in the Firefox build", body);
    const unknown = await caught(world.context.dbgSend(TAB, "Bogus.command", {}));
    check("an unknown CDP method rejects clearly",
      unknown.ok === false && /unsupported command in the Firefox build: Bogus\.command/.test(unknown.message), unknown);

    const set = await world.context.dbgSend(TAB, "Emulation.setDeviceMetricsOverride", { width: 800, height: 600 });
    const clear = await world.context.dbgSend(TAB, "Emulation.clearDeviceMetricsOverride", {});
    const page = await world.context.dbgSend(TAB, "Page.enable", {});
    const net = await world.context.dbgSend(TAB, "Network.enable", {});
    check("Emulation.setDeviceMetricsOverride resolves the {unsupported:true} sentinel (never a fake {})",
      set && set.unsupported === true, set);
    check("Emulation.clearDeviceMetricsOverride resolves {}", JSON.stringify(clear) === "{}", clear);
    check("Page.enable / Network.enable resolve {}", JSON.stringify(page) === "{}" && JSON.stringify(net) === "{}");
  }

  // ---------------------------------------------------------------- 6 ---
  // Runtime.evaluate maps onto the scripting envelope for opEvaluate, and
  // returnByValue:false (opUpload's live-object resolve) carries the upload gap.
  {
    const world = makeWorld();
    await settle();
    world.scriptResults.push({ value: "hi" });
    const ok = await world.context.dbgSend(TAB, "Runtime.evaluate", { expression: "'hi'", returnByValue: true });
    check("Runtime.evaluate returns a CDP-shaped result", ok.result && ok.result.value === "hi", ok);
    world.scriptResults.push({ error: "nope" });
    const bad = await world.context.dbgSend(TAB, "Runtime.evaluate", { expression: "x", returnByValue: true });
    check("Runtime.evaluate reports a page error as exceptionDetails",
      bad.exceptionDetails && /page evaluation failed|Uncaught/.test(bad.exceptionDetails.text), bad);
    const upload = await world.context.dbgSend(TAB, "Runtime.evaluate", { expression: "el", returnByValue: false });
    check("Runtime.evaluate returnByValue:false hands back the dummy objectId (upload proceeds)",
      upload && upload.result && upload.result.objectId === "ogfx-file-input", upload);
  }

  // ---------------------------------------------------------------- 7 ---
  // opSnapshot / opContent end-to-end through the driver.
  {
    const world = makeWorld();
    await settle();
    world.scriptResults.push({ value: JSON.stringify(SNAPSHOT) });
    const snap = await caught(runOp(world, "snapshot", {}));
    check("opSnapshot parses the scripting result", snap.ok && snap.data.elements[0].ref === 1, snap);
    check("opSnapshot reuses the existing emulated:false path", snap.ok && snap.data.viewport.emulated === false, snap.data && snap.data.viewport);
    world.scriptResults.push({ value: JSON.stringify(SNAPSHOT) });
    const emuSnap = await caught(runOp(world, "snapshot", { viewport: { w: 800, h: 600, dpr: 2 } }));
    check("a viewport snapshot on Firefox reports emulated:false with the live dpr (never claims the override)",
      emuSnap.ok && emuSnap.data.viewport.emulated === false && emuSnap.data.viewport.dpr === 1,
      emuSnap.data && emuSnap.data.viewport);

    world.scriptResults.push({ value: { url: "http://a/", title: "A", text: "hello", offset: 0, totalChars: 5, truncated: false, nextOffset: null } });
    const content = await caught(runOp(world, "content", {}));
    check("opContent returns the scripting value", content.ok && content.data.text === "hello", content);
  }

  // ---------------------------------------------------------------- 8 ---
  // ensureWatch: capture off is a no-op; capture on is idempotent and arms
  // webRequest + page scripts.
  {
    const world = makeWorld();
    await settle();
    await world.context.ensureWatch(TAB);
    check("ensureWatch does nothing while capture is off (and unregisters nothing never installed)",
      inWorld(world, "watchedTabs.has(" + TAB + ")") === false &&
      world.webRequest.onBeforeRequest.length === 0 &&
      world.scriptCalls_.length === 0 &&
      world.scriptUnregCalls.length === 0 &&
      world.scriptCalls.length === 0,
      { watched: inWorld(world, "watchedTabs.has(" + TAB + ")"), regs: world.scriptCalls_.length, injects: world.scriptCalls.length });
  }
  {
    const world = makeWorld(CAPTURE_ON);
    await settle();
    await world.context.ensureWatch(TAB);
    const armed = {
      watched: inWorld(world, "watchedTabs.has(" + TAB + ")"),
      be: world.webRequest.onBeforeRequest.length,
      res: world.webRequest.onHeadersReceived.length,
      done: world.webRequest.onCompleted.length,
      err: world.webRequest.onErrorOccurred.length,
      regs: world.scriptCalls_.length,
      injects: world.scriptCalls.length,
    };
    check("ensureWatch arms the webRequest ring and page scripts once",
      armed.watched === true && armed.be === 1 && armed.res === 1 && armed.done === 1 && armed.err === 1 &&
      armed.regs === 1 && armed.injects === 2, armed);
    check("ensureWatch registers the MAIN-world page patch and the isolated bridge",
      world.scriptCalls_[0].length === 2 &&
      world.scriptCalls_[0][0].world === "MAIN" &&
      world.scriptCalls_[0][0].js[0] === "firefox-page-main.js" &&
      world.scriptCalls_[0][1].js[0] === "firefox-page-bridge.js",
      world.scriptCalls_[0]);
    check("ensureWatch injects MAIN + isolated into the current document",
      world.scriptCalls[0].files[0] === "firefox-page-main.js" && world.scriptCalls[0].world === "MAIN" &&
      world.scriptCalls[1].files[0] === "firefox-page-bridge.js" && world.scriptCalls[1].world === undefined,
      world.scriptCalls);

    await world.context.ensureWatch(TAB);
    check("ensureWatch is idempotent (second call adds nothing)",
      world.scriptCalls_.length === 1 && world.scriptCalls.length === 2 &&
      world.webRequest.onBeforeRequest.length === 1,
      { regs: world.scriptCalls_.length, injects: world.scriptCalls.length, be: world.webRequest.onBeforeRequest.length });
  }
  {
    // Capture toggled back off: the next ensureWatch must UNREGISTER the
    // page scripts (previously they stayed registered forever). Documents
    // already injected keep the patch until navigation — only registration
    // for NEW documents is revoked.
    const world = makeWorld(CAPTURE_ON);
    await settle();
    await world.context.ensureWatch(TAB);
    check("capture on: page scripts registered",
      world.scriptCalls_.length === 1 && inWorld(world, "ogfxPageScriptsInstalled") === true);
    inWorld(world, "applyCaptureSettings({ enabled: false, max: 300, network: false, console: false }); 'off'");
    await world.context.ensureWatch(TAB);
    check("capture off: ensureWatch unregisters both page scripts and clears the installed flag",
      world.scriptUnregCalls.length === 1
      && JSON.stringify(world.scriptUnregCalls[0]) === JSON.stringify(["ogfx-page-main", "ogfx-page-bridge"])
      && inWorld(world, "ogfxPageScriptsInstalled") === false,
      world.scriptUnregCalls);
    inWorld(world, "applyCaptureSettings({ enabled: true, max: 300, network: true, console: true }); 'on'");
    await world.context.ensureWatch(TAB);
    check("capture back on: page scripts re-register",
      world.scriptCalls_.length === 2 && inWorld(world, "ogfxPageScriptsInstalled") === true,
      { regs: world.scriptCalls_.length, unregs: world.scriptUnregCalls.length });
  }

  // ---------------------------------------------------------------- 9 ---
  // The webRequest ring feeds exactly what opNetwork reads back.
  {
    const world = makeWorld(CAPTURE_ON);
    await settle();
    await world.context.ensureWatch(TAB);
    fireWebRequest(world, "onBeforeRequest", {
      requestId: "r1", url: "http://a/app.js", method: "GET", type: "script", timeStamp: 1000000,
    });
    fireWebRequest(world, "onHeadersReceived", {
      requestId: "r1", statusCode: 200, fromCache: false, timeStamp: 1000500,
      responseHeaders: [{ name: "Content-Type", value: "application/javascript; charset=utf-8" }],
    });
    fireWebRequest(world, "onCompleted", { requestId: "r1", timeStamp: 1001000 });
    const entries = netEntries(world);
    check("webRequest fills one network ring entry", entries.length === 1, entries);
    check("ring entry keeps the URL/method and a CDP resource type",
      entries[0].url === "http://a/app.js" && entries[0].method === "GET" && entries[0].type === "Script", entries[0]);
    check("response status + mime ride on the same entry",
      entries[0].status === 200 && entries[0].statusText === "OK" &&
      entries[0].mimeType === "application/javascript", entries[0]);
    check("duration is computed in the units captureEvent expects", entries[0].durationMs === 1000, entries[0]);

    const net = await caught(runOp(world, "network", {}));
    check("opNetwork returns the webRequest entry", net.ok && net.data.entries.length === 1 &&
      net.data.entries[0].url === "http://a/app.js", net);
    const body = await caught(runOp(world, "network", { requestId: "r1" }));
    check("opNetwork requestId rejects with the documented body gap",
      body.ok === false && body.message === "response bodies are not available in the Firefox build", body);

    // request r2 has no requestWillBeSent entry: ignored, like CDP
    fireWebRequest(world, "onErrorOccurred", { requestId: "r2", error: "NS_ERROR_ABORT", timeStamp: 1002000 });
    check("an error for an unseen request adds no ring entry", netEntries(world).length === 1, netEntries(world));
  }

  // --------------------------------------------------------------- 10 ---
  // Console / exception records from the MAIN-world patch land in the ring.
  {
    const world = makeWorld(CAPTURE_ON);
    await settle();
    await world.context.ensureWatch(TAB);
    firePage(world, { kind: "console", level: "log", args: ["hello", 5], url: "http://a/", line: 3, at: new Date(0).toISOString() });
    firePage(world, { kind: "exception", text: "TypeError: boom", url: "http://a/app.js", line: 7, at: new Date(0).toISOString() });
    const entries = consoleEntries(world);
    check("console record becomes a Runtime.consoleAPICalled ring entry",
      entries.length === 2 && entries[0].level === "log" && entries[0].source === "console" &&
      entries[0].text === "hello 5" && entries[0].url === "http://a/", entries);
    check("exception record becomes a Runtime.exceptionThrown ring entry",
      entries[1].level === "error" && entries[1].source === "exception" &&
      entries[1].text === "TypeError: boom" && entries[1].line === 7, entries[1]);

    const con = await caught(runOp(world, "console", {}));
    check("opConsole returns the bridged entries", con.ok && con.data.entries.length === 2, con);
    const filtered = await caught(runOp(world, "console", { level: "error" }));
    check("opConsole level filter still works", filtered.ok && filtered.data.entries.length === 1, filtered);

    // An ungranted tab's records are ignored.
    const before = consoleEntries(world).length;
    for (const fn of world.listeners) fn({ type: "ogfx-page", record: { kind: "console", level: "log", args: ["x"] } }, { tab: { id: 12345 } }, function () {});
    check("page records from an ungranted tab are ignored", consoleEntries(world).length === before);
  }

  // --------------------------------------------------------------- 11 ---
  // Dialog gate + honest auto-answer reporting.
  {
    const world = makeWorld(CAPTURE_ON);
    await settle();
    await world.context.ensureWatch(TAB);
    firePage(world, { kind: "dialog", type: "confirm", message: "sure?" });
    check("a page dialog is recorded in dialogTabs",
      inWorld(world, "dialogTabs.has(" + TAB + ")") === true &&
      inWorld(world, "dialogTabs.get(" + TAB + ").type") === "confirm");

    const blocked = await caught(runOp(world, "snapshot", {}));
    check("the dialog gate still blocks other ops",
      blocked.ok === false && /page dialog open \(confirm\): sure\?/.test(blocked.message), blocked);

    const accepted = await caught(runOp(world, "dialog", { accept: true }));
    check("the dialog op reports what actually happened, not the request",
      accepted.ok && accepted.data.accepted === false, accepted);
    check("the dialog op carries a note that accepting a confirm is unsupported",
      accepted.ok && /auto-answered/.test(accepted.data.note) && /not supported/.test(accepted.data.note), accepted.data && accepted.data.note);
    check("answering clears the dialog gate", inWorld(world, "dialogTabs.has(" + TAB + ")") === false);

    // alert: OK matches the request; the note no longer calls it unsupported.
    firePage(world, { kind: "dialog", type: "alert", message: "hi" });
    const alert = await caught(runOp(world, "dialog", { accept: true }));
    check("an alert auto-answer reports accepted:true", alert.ok && alert.data.accepted === true, alert);
    check("the alert note does not claim a gap", alert.ok && !/not supported/.test(alert.data.note), alert.data && alert.data.note);

    // prompt: auto-cancelled (null) even when acceptance was requested.
    firePage(world, { kind: "dialog", type: "prompt", message: "name?", defaultPrompt: "x" });
    const prompt = await caught(runOp(world, "dialog", { accept: true, promptText: "bob" }));
    check("a prompt auto-answer reports accepted:null and the gap",
      prompt.ok && prompt.data.accepted === null && /not supported/.test(prompt.data.note), prompt);

    // A dialog op with nothing recorded must not invent an answer.
    const none = await caught(runOp(world, "dialog", { accept: false }));
    check("a dialog op with no recorded dialog says so instead of claiming success",
      none.ok && none.data.accepted === null && /no page dialog was recorded/.test(none.data.note), none);
  }

  // --------------------------------------------------------------- 12 ---
  // The dialog patch never leaks onto ordinary op results.
  {
    const world = makeWorld(CAPTURE_ON);
    await settle();
    await world.context.ensureWatch(TAB);
    world.scriptResults.push({ value: JSON.stringify(SNAPSHOT) });
    const snap = await caught(runOp(world, "snapshot", {}));
    check("non-dialog op results carry no dialog note", snap.ok && snap.data.note === undefined, snap.data && snap.data.note);
  }

  // -------------------------------------------------------------- 12b ---
  // Dialogs still work when only the NETWORK stream is on; console records
  // are gated by the console toggle.
  {
    const world = makeWorld({ captureSettings: { enabled: true, max: 300, network: true, console: false } });
    await settle();
    await world.context.ensureWatch(TAB);
    firePage(world, { kind: "dialog", type: "confirm", message: "x" });
    check("dialogs are tracked when only the network stream is on",
      inWorld(world, "dialogTabs.has(" + TAB + ")") === true);
    firePage(world, { kind: "console", level: "log", args: ["x"] });
    check("console records are ignored when the console stream is off", consoleEntries(world).length === 0);
  }

  // -------------------------------------------------------------- 12c ---
  // Every generated expression must parse: a syntax error in an in-page
  // expression would only ever surface inside a real browser.
  {
    const world = makeWorld();
    await settle();
    const exprs = [];
    for (const type of ["mouseMoved", "mousePressed", "mouseReleased", "mouseWheel"]) {
      exprs.push(vm.runInContext("ogfxMouseExpression(" +
        JSON.stringify({ type: type, x: 1, y: 2, buttons: 1, clickCount: 2, deltaY: 10 }) + ")", world.context));
    }
    exprs.push(vm.runInContext("ogfxKeyExpression(" +
      JSON.stringify({ type: "keyDown", key: "a", code: "KeyA", windowsVirtualKeyCode: 65, text: "a" }) + ")", world.context));
    exprs.push(vm.runInContext("ogfxKeyExpression(" +
      JSON.stringify({ type: "keyUp", key: "Enter", code: "Enter", windowsVirtualKeyCode: 13 }) + ")", world.context));
    exprs.push(vm.runInContext("ogfxInsertExpression(" + JSON.stringify("hi") + ")", world.context));
    let parseError = "";
    for (const expr of exprs) {
      try { new vm.Script(expr); } catch (e) { parseError = String(e && e.message); }
    }
    check("every generated in-page expression parses as JavaScript",
      parseError === "" && exprs.length === 7 && exprs.every((e) => typeof e === "string" && e.length > 100),
      parseError || exprs.length);
  }

  // --------------------------------------------------------------- 13 ---
  // The two page scripts themselves: MAIN-world patch -> CustomEvent (JSON
  // string) -> isolated bridge -> chrome.runtime.sendMessage. Run in a tiny
  // shared-window shim; this catches a typo the driver-only tests would miss.
  {
    const sent = [];
    const listeners = {};
    const win = {
      addEventListener(name, fn) { (listeners[name] || (listeners[name] = [])).push(fn); },
      dispatchEvent(ev) {
        for (const fn of (listeners[ev && ev.type] || [])) fn(ev);
        return true;
      },
    };
    class FakeCustomEvent {
      constructor(type, init) { this.type = type; this.detail = init && init.detail; }
    }
    const pageSandbox = {
      window: win,
      location: { href: "http://a/page" },
      console: { log() {}, warn() {}, error() {}, info() {}, debug() {}, trace() {}, dir() {} },
      chrome: { runtime: { sendMessage(msg, cb) { sent.push(msg); if (typeof cb === "function") cb(); } } },
      CustomEvent: FakeCustomEvent,
      Date: Date, Error: Error, JSON: JSON, Object: Object, String: String,
      Number: Number, Array: Array, Math: Math,
      setTimeout: setTimeout, clearTimeout: clearTimeout,
    };
    const pageCtx = vm.createContext(pageSandbox);
    const MAIN = fs.readFileSync(path.join(__dirname, "firefox-page-main.js"), "utf8");
    const BRIDGE = fs.readFileSync(path.join(__dirname, "firefox-page-bridge.js"), "utf8");
    vm.runInContext(MAIN, pageCtx, { filename: "firefox-page-main.js" });
    vm.runInContext(BRIDGE, pageCtx, { filename: "firefox-page-bridge.js" });

    const confirmAnswer = vm.runInContext("window.confirm('sure?')", pageCtx);
    const promptAnswer = vm.runInContext("window.prompt('name?', 'x')", pageCtx);
    vm.runInContext("window.alert('hi'); console.log('hello', 5);", pageCtx);
    vm.runInContext("window.onerror('boom', 'http://a/x.js', 12, 1, new Error('boom'))", pageCtx);

    check("page script: confirm is auto-dismissed (false)", confirmAnswer === false, confirmAnswer);
    check("page script: prompt is auto-cancelled (null)", promptAnswer === null, promptAnswer);
    const recs = sent.map((m) => m.record).filter(Boolean);
    check("page script: the bridge forwards records to the background", recs.length === 5, recs.length);
    check("page script: alert/confirm/prompt records carry type + message",
      recs[0].kind === "dialog" && recs[0].type === "confirm" && recs[0].message === "sure?" &&
      recs[1].type === "prompt" && recs[1].defaultPrompt === "x" &&
      recs[2].type === "alert" && recs[2].message === "hi", recs.slice(0, 3));
    check("page script: console.log becomes a console record with stringified args",
      recs[3].kind === "console" && recs[3].level === "log" &&
      JSON.stringify(recs[3].args) === JSON.stringify(["hello", "5"]), recs[3]);
    check("page script: onerror becomes an exception record",
      recs[4].kind === "exception" && /boom/.test(recs[4].text) && recs[4].url === "http://a/x.js", recs[4]);

    // Re-running the MAIN script must not double-patch.
    vm.runInContext(MAIN, pageCtx, { filename: "firefox-page-main.js" });
    const before = sent.length;
    vm.runInContext("console.warn('once')", pageCtx);
    check("page script: re-injection is guarded (one record per console call)",
      sent.length === before + 1, sent.length - before);
  }

  // --------------------------------------------------------------- summary
  console.log("\n" + (checks - failures) + "/" + checks + " checks passed — " +
    (failures === 0 ? "all green" : failures + " FAILED"));
  process.exit(failures === 0 ? 0 : 1);
}

main().catch((e) => {
  console.log("FAIL - harness crashed: " + (e && e.stack ? e.stack : e));
  process.exit(1);
});
