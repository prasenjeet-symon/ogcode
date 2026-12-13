// firefox-driver.js — the Firefox drive layer for ogweb.
//
// Firefox has no chrome.debugger. This script loads AFTER background.js in the
// SAME global scope (manifest: background.scripts ["background.js",
// "firefox-driver.js"]) and replaces exactly the chrome.debugger seam:
//
//     dbgAttach, dbgDetach, withDebugger, evalIn, dbgSend, ensureWatch
//
// Everything else in background.js — the op dispatcher, the in-page expression
// strings, the capture rings, the dialog gate — is unchanged. Every new
// top-level identifier is ogfx-prefixed: background.js declares many
// unprefixed top-level names, and redeclaring one in this shared scope is a
// SyntaxError.
//
// Parity gaps this file knowingly leaves (also stated in FIREFOX.md):
//   * evaluation runs in the ISOLATED content-script world: the page's DOM and
//     standard globals are reachable; globals the page itself defined are not.
//   * synthetic input is untrusted. Page listeners see faithful events, but
//     default actions beyond the text insertion done here (backspace, arrow
//     movement, form submit, focus traversal) are not performed.
//   * screenshots are viewport-only (tabs.captureVisibleTab).
//   * response bodies have no Firefox equivalent. File upload works by
//     fetching the files' bytes from the native host ({type:"filedata"})
//     and assigning them in-page via DataTransfer (see the
//     DOM.setFileInputFiles case below).
//   * dialogs are auto-answered in the MAIN world and only tracked while
//     capture is enabled (that is when the page scripts are registered).
//   * whether an async `func` passed to chrome.scripting.executeScript is
//     awaited by Firefox is ASSUMED, not verified here; the page function is
//     async so wait()'s promise expression can resolve.
"use strict";

// ---------------------------------------------------------------------------
// In-page evaluation (evalIn / Runtime.evaluate).
//
// The injected function must be self-contained: Chrome/Firefox serialise it by
// source, so it can close over nothing. `(0, eval)` is an indirect eval, which
// runs at the isolated world's global scope. The {ok, value} envelope carries
// both success and page errors back through the injection result; a transport
// failure rejects instead.
// ---------------------------------------------------------------------------
// NOTE (unverified): Firefox is ASSUMED to await a promise returned by the
// injected func and expose its resolved value in InjectionResult.result, as
// Chrome does. If a Firefox release does not, promised expressions (wait())
// resolve to null instead of their value. The sync results every other op uses
// are unaffected.
async function ogfxPageEval(expression, awaitPromise) {
  try {
    var value = (0, eval)(String(expression));
    if (awaitPromise) value = await value;
    if (value === undefined) value = null;
    return { ok: true, value: value };
  } catch (e) {
    return { ok: false, error: String((e && e.message) || e) };
  }
}

// A strict page Content-Security-Policy refuses the injected `(0, eval)` in
// Firefox (Chrome's CDP path never evaluates in the page, so it is unaffected).
// Firefox reports it as the bare text "call to eval() blocked by CSP" — either
// through ogfxPageEval's catch or as a transport error — so name the way out.
// Every other error is left untouched, and the suffix is never added twice.
const OGFX_CSP_EVAL_HINT =
  " \u2014 the page's Content-Security-Policy refuses extension eval in Firefox; drive this page in Chrome " +
  "(browser_navigate it in a Chrome tab) or use ops that do not evaluate, such as browser_navigate and browser_screenshot.";

function ogfxCspGuidance(message) {
  const text = String(message === undefined || message === null ? "" : message);
  if (text.indexOf(OGFX_CSP_EVAL_HINT) !== -1) return text; // already annotated
  if (!/blocked by CSP|Content Security Policy/i.test(text)) return text;
  return text + OGFX_CSP_EVAL_HINT;
}

function ogfxExec(tabId, expression, opts) {
  const o = opts || {};
  return new Promise((resolve, reject) => {
    const scripting = chrome.scripting;
    if (!scripting || typeof scripting.executeScript !== "function") {
      reject(new Error("the Firefox build needs the chrome.scripting API (permission \"scripting\")"));
      return;
    }
    let settled = false;
    const fail = (message) => {
      if (settled) return;
      settled = true;
      reject(new Error("page evaluation failed: " + ogfxCspGuidance(message)));
    };
    const finish = (results) => {
      if (settled) return;
      const err = chrome.runtime.lastError;
      if (err) { fail(String(err.message || err)); return; } // fail() settles
      settled = true;
      const first = results && results[0];
      if (!first) { resolve({ ok: true, value: null }); return; }
      const r = first.result;
      if (r && typeof r === "object" && r.ok === true) {
        resolve({ ok: true, value: r.value === undefined ? null : r.value });
        return;
      }
      if (r && typeof r === "object" && r.ok === false) {
        resolve({ ok: false, error: ogfxCspGuidance(String(r.error || "evaluation failed")) });
        return;
      }
      // An injected function that did not return our envelope (should not
      // happen) still has a cloneable result of its own.
      resolve({ ok: true, value: r === undefined ? null : r });
    };
    try {
      const ret = scripting.executeScript({
        target: { tabId: tabId },
        func: ogfxPageEval,
        args: [String(expression), o.awaitPromise === true],
      }, finish);
      if (ret && typeof ret.then === "function") ret.then(finish, (e) => fail(String((e && e.message) || e)));
    } catch (e) {
      fail(String((e && e.message) || e));
    }
  });
}

// ---------------------------------------------------------------------------
// In-page expression builders for Input.*. Each returns one JavaScript
// expression string evaluated through evalIn; the expression returns a small
// cloneable object.
// ---------------------------------------------------------------------------
const ogfxPageHelpers =
  "var ogfxActive = function () {" +
  "  var a = document.activeElement;" +
  "  while (a && a.shadowRoot && a.shadowRoot.activeElement) a = a.shadowRoot.activeElement;" +
  "  return a || document.body || document.documentElement;" +
  "};" +
  "var ogfxTarget = function (x, y) {" +
  "  try { return document.elementFromPoint(x, y) || document.body || document.documentElement; }" +
  "  catch (e) { return document.body || document.documentElement; }" +
  "};" +
  "var ogfxInsert = function (text) {" +
  "  var el = ogfxActive();" +
  "  try { if (el && el.focus) el.focus(); } catch (e) {}" +
  "  var ok = false;" +
  "  try { ok = document.execCommand('insertText', false, text); } catch (e) { ok = false; }" +
  "  if (ok) return true;" +
  "  if (!el) return false;" +
  "  var tag = el.tagName ? String(el.tagName).toUpperCase() : '';" +
  "  if (tag === 'INPUT' || tag === 'TEXTAREA') {" +
  "    var proto = tag === 'INPUT' ? window.HTMLInputElement.prototype : window.HTMLTextAreaElement.prototype;" +
  "    var setter = Object.getOwnPropertyDescriptor(proto, 'value');" +
  "    if (!setter || !setter.set) return false;" +
  "    try { setter.set.call(el, String(el.value || '') + text); } catch (e) { return false; }" +
  "    try { el.dispatchEvent(new InputEvent('input', { bubbles: true, composed: true, inputType: 'insertText', data: text })); } catch (e) {}" +
  "    return true;" +
  "  }" +
  "  if (el.isContentEditable) {" +
  "    try { el.textContent = String(el.textContent || '') + text; } catch (e) { return false; }" +
  "    try { el.dispatchEvent(new InputEvent('input', { bubbles: true, composed: true, inputType: 'insertText', data: text })); } catch (e) {}" +
  "    return true;" +
  "  }" +
  "  return false;" +
  "};" +
  "var ogfxScroll = function (el, dx, dy) {" +
  "  var node = el;" +
  "  while (node && node !== document.body && node !== document.documentElement) {" +
  "    try {" +
  "      var st = window.getComputedStyle(node);" +
  "      var canY = dy && node.scrollHeight > node.clientHeight && (st.overflowY === 'auto' || st.overflowY === 'scroll');" +
  "      var canX = dx && node.scrollWidth > node.clientWidth && (st.overflowX === 'auto' || st.overflowX === 'scroll');" +
  "      if (canY || canX) { node.scrollBy(dx, dy); return true; }" +
  "    } catch (e) {}" +
  "    node = node.parentElement;" +
  "  }" +
  "  window.scrollBy(dx, dy);" +
  "  return true;" +
  "};";

function ogfxNum(v) {
  const n = Number(v);
  return Number.isFinite(n) ? n : 0;
}

function ogfxMods(mask) {
  const m = ogfxNum(mask);
  return { alt: !!(m & 1), ctrl: !!(m & 2), meta: !!(m & 4), shift: !!(m & 8) };
}

function ogfxButtonCode(name) {
  const v = String(name || "left").toLowerCase();
  if (v === "middle") return 1;
  if (v === "right") return 2;
  if (v === "back") return 3;
  if (v === "forward") return 4;
  if (v === "none") return 0;
  return 0; // left
}

function ogfxMouseExpression(p) {
  const type = String(p.type || "mouseMoved");
  const x = ogfxNum(p.x);
  const y = ogfxNum(p.y);
  const code = ogfxButtonCode(p.button);
  const buttons = ogfxNum(p.buttons);
  const detail = ogfxNum(p.clickCount || 1) || 1;
  const mods = JSON.stringify(ogfxMods(p.modifiers));
  const dx = ogfxNum(p.deltaX);
  const dy = ogfxNum(p.deltaY);
  const head = "(function () {" + ogfxPageHelpers +
    "var mods = " + mods + ";" +
    "var x = " + x + ", y = " + y + ";" +
    "var el = ogfxTarget(x, y);" +
    "if (!el) return { dispatched: false };" +
    "var base = { bubbles: true, cancelable: true, composed: true, view: window," +
    "  clientX: x, clientY: y, screenX: x, screenY: y, detail: " + detail + "," +
    "  ctrlKey: mods.ctrl, altKey: mods.alt, shiftKey: mods.shift, metaKey: mods.meta };";
  if (type === "mouseMoved") {
    return head +
      "el.dispatchEvent(new MouseEvent('mousemove', Object.assign({}, base, { button: 0, buttons: " + buttons + ", detail: 0 })));" +
      "return { dispatched: true };" +
    "})()";
  }
  if (type === "mousePressed") {
    return head +
      "el.dispatchEvent(new MouseEvent('mousedown', Object.assign({}, base, { button: " + code + ", buttons: " + buttons + " })));" +
      "return { dispatched: true };" +
    "})()";
  }
  if (type === "mouseReleased") {
    // A released pointer also produces click (and a second clickCount a
    // dblclick), exactly the sequence Chrome's CDP input emits.
    return head +
      "el.dispatchEvent(new MouseEvent('mouseup', Object.assign({}, base, { button: " + code + ", buttons: " + buttons + " })));" +
      "el.dispatchEvent(new MouseEvent('click', Object.assign({}, base, { button: " + code + ", buttons: 0 })));" +
      "if (detail >= 2) el.dispatchEvent(new MouseEvent('dblclick', Object.assign({}, base, { button: " + code + ", buttons: 0 })));" +
      "return { dispatched: true };" +
    "})()";
  }
  if (type === "mouseWheel") {
    return head +
      "var dx = " + dx + ", dy = " + dy + ";" +
      "var ev = new WheelEvent('wheel', Object.assign({}, base, { detail: 0, deltaX: dx, deltaY: dy, deltaZ: 0, deltaMode: 0, button: 0, buttons: " + buttons + " }));" +
      "var prevented = false;" +
      "try { prevented = !el.dispatchEvent(ev); } catch (e) { prevented = false; }" +
      // An untrusted wheel event never triggers the browser's own scroll, so
      // scroll explicitly unless the page's handler cancelled it.
      "if (!prevented) ogfxScroll(el, dx, dy);" +
      "return { dispatched: true, scrolled: !prevented };" +
    "})()";
  }
  return null;
}

function ogfxInsertExpression(text) {
  return "(function () {" + ogfxPageHelpers +
    "return { inserted: ogfxInsert(" + JSON.stringify(String(text)) + ") };" +
  "})()";
}

function ogfxKeyExpression(p) {
  const type = String(p.type || "");
  const text = typeof p.text === "string" ? p.text : "";
  if (type === "char") return ogfxInsertExpression(text);
  const key = String(p.key || "");
  const code = String(p.code || "");
  const vk = ogfxNum(p.windowsVirtualKeyCode !== undefined ? p.windowsVirtualKeyCode : p.virtualKeyCode);
  const mods = ogfxMods(p.modifiers);
  // Printable characters insert text after keypress. Enter/Tab/Backspace are
  // control keys: no text insertion is attempted for them (see parity note).
  const charCode = text && text !== "\r" && text !== "\n" && text !== "\t" && text !== "\b"
    ? text.charCodeAt(0) : 0;
  const printable = charCode >= 32 && !(mods.ctrl || mods.meta);
  const base = "{ bubbles: true, cancelable: true, composed: true, view: window," +
    "key: " + JSON.stringify(key) + ", code: " + JSON.stringify(code) + ", location: 0," +
    "repeat: " + (p.autoRepeat === true) + ", isComposing: false," +
    "ctrlKey: " + mods.ctrl + ", altKey: " + mods.alt +
    ", shiftKey: " + mods.shift + ", metaKey: " + mods.meta + "}";
  const init = "Object.assign({}, " + base + ", { keyCode: " + vk + ", which: " + vk + ", charCode: 0 })";
  const head = "(function () {" + ogfxPageHelpers +
    "var el = ogfxActive();" +
    "var init = " + init + ";";
  if (type === "keyUp") {
    return head +
      "if (el && el.dispatchEvent) el.dispatchEvent(new KeyboardEvent('keyup', init));" +
      "return { dispatched: true };" +
    "})()";
  }
  const press = printable
    ? "try { el.dispatchEvent(new KeyboardEvent('keypress', Object.assign({}, init, { charCode: " +
      charCode + ", keyCode: " + charCode + ", which: " + charCode + " }))); } catch (e) {}" +
      "ogfxInsert(" + JSON.stringify(text) + ");"
    : "";
  return head +
    "var ok = true;" +
    "if (el && el.dispatchEvent) ok = el.dispatchEvent(new KeyboardEvent('keydown', init));" +
    "if (!ok) return { dispatched: true, prevented: true };" +
    press +
    "return { dispatched: true };" +
  "})()";
}

// ---------------------------------------------------------------------------
// Firefox file upload (DOM.setFileInputFiles has no Firefox equivalent).
// opUpload's dbgSend receives only {files, objectId}; the objectId is a
// CDP RemoteObject id this driver cannot mint a real one for, so the
// Runtime.evaluate returnByValue:false branch hands back a dummy truthy
// id and the DOM.setFileInputFiles case below does the real work: bytes
// come from the native host, then one in-page expression resolves the
// input by the SAME selector opUpload resolved (its expression is never
// handed to us — only the resolved object id was — so the case reuses
// evalIn with a selector the caller stashed via ogfxLastUploadSelector),
// builds File objects from the base64 payloads, fills a DataTransfer,
// assigns el.files and dispatches bubbling input + change events.
// ---------------------------------------------------------------------------
let ogfxLastUploadSelector = new Map(); // tabId -> selector from the last returnByValue:false evaluate

function ogfxUploadError(detail) {
  return new Error("upload needs file bytes from the native host ({type:filedata}) — " + detail);
}

// Guarded chrome.runtime.sendNativeMessage, callback style with lastError
// read exactly once. Rejects with the upload gap sentence so a missing or
// unresponsive host surfaces honestly instead of a misleading resolve miss.
function ogfxNativeFileData(paths) {
  return new Promise((resolve, reject) => {
    const rt = (typeof chrome !== "undefined" && chrome.runtime) ? chrome.runtime : null;
    if (!rt || typeof rt.sendNativeMessage !== "function") {
      reject(ogfxUploadError("the native messaging API is unavailable in this build"));
      return;
    }
    let done = false;
    const finish = (err, reply) => {
      if (done) return;
      done = true;
      if (err) reject(err);
      else resolve(reply);
    };
    try {
      const ret = rt.sendNativeMessage("com.ogcode", { type: "filedata", paths: paths.slice() }, (reply) => {
        const err = rt.lastError;
        if (err) { finish(ogfxUploadError("the native host refused the filedata request: " + (err.message || String(err)))); return; }
        finish(null, reply);
      });
      // Firefox's chrome.runtime.sendNativeMessage returns a promise and
      // takes no callback; handle whichever shape the browser offers.
      if (ret && typeof ret.then === "function") {
        ret.then(
          (reply) => finish(null, reply),
          (e) => finish(ogfxUploadError("the native host refused the filedata request: " + String((e && e.message) || e)))
        );
      }
    } catch (e) {
      finish(ogfxUploadError("the native host refused the filedata request: " + String((e && e.message) || e)));
    }
  });
}

// One in-page expression: resolve the input with the shared q() helper
// (embedded via Q_SOURCE, the same resolver uploadProbe uses), decode each
// base64 payload, build File objects, assign through DataTransfer, then
// dispatch bubbling input + change — the sequence a real picker produces.
function ogfxUploadAttachExpression(selector, files) {
  const payload = JSON.stringify((files || []).map((f) => ({
    name: String((f && f.name) || ""),
    type: String((f && f.type) || "application/octet-stream"),
    dataB64: String((f && f.dataB64) || ""),
  })));
  return ("(() => {" + Q_SOURCE +
    "const el = q(" + JSON.stringify(String(selector || "")) + ");" +
    "if (!el) return { found: false };" +
    "const tn = el.tagName ? el.tagName.toLowerCase() : '';" +
    "const type = tn === 'input' ? String(el.type || 'text').toLowerCase() : '';" +
    "if (!(tn === 'input' && type === 'file')) return { found: true, isFile: false };" +
    "const payload = " + payload + ";" +
    "const dt = new DataTransfer();" +
    "const names = [];" +
    "for (const f of payload) {" +
    "  const bin = atob(f.dataB64);" +
    "  const bytes = new Uint8Array(bin.length);" +
    "  for (let i = 0; i < bin.length; i++) bytes[i] = bin.charCodeAt(i);" +
    "  const file = new File([bytes], f.name, { type: f.type });" +
    "  dt.items.add(file);" +
    "  names.push(f.name);" +
    "}" +
    "el.files = dt.files;" +
    "el.dispatchEvent(new Event('input', { bubbles: true, composed: true }));" +
    "el.dispatchEvent(new Event('change', { bubbles: true, composed: true }));" +
    "return { found: true, isFile: true, count: dt.files.length, names: names };" +
  "})()");
}

// ---------------------------------------------------------------------------
// Tab/screenshot helpers (callback style: it works in Chrome and in
// Firefox's chrome.* compatibility namespace).
// ---------------------------------------------------------------------------
function ogfxTabsGet(tabId) {
  return new Promise((resolve, reject) => {
    chrome.tabs.get(tabId, (tab) => {
      const err = chrome.runtime.lastError;
      if (err) reject(new Error(String(err.message || err)));
      else resolve(tab || null);
    });
  });
}

function ogfxTabsUpdate(tabId, props) {
  return new Promise((resolve, reject) => {
    chrome.tabs.update(tabId, props, (tab) => {
      const err = chrome.runtime.lastError;
      if (err) reject(new Error(String(err.message || err)));
      else resolve(tab || null);
    });
  });
}

function ogfxDelay(ms) {
  return new Promise((resolve) => setTimeout(resolve, ms));
}

function ogfxActiveTabId(windowId) {
  return new Promise((resolve) => {
    const query = { active: true };
    if (typeof windowId === "number") query.windowId = windowId;
    chrome.tabs.query(query, (tabs) => {
      void chrome.runtime.lastError;
      const t = tabs && tabs[0];
      resolve(t && typeof t.id === "number" ? t.id : 0);
    });
  });
}

function ogfxCaptureVisible(windowId) {
  return new Promise((resolve, reject) => {
    const opts = { format: "png" };
    const done = (dataUrl) => {
      const err = chrome.runtime.lastError;
      if (err) reject(new Error("screenshot failed: " + String(err.message || err)));
      else resolve(dataUrl);
    };
    try {
      if (typeof windowId === "number") chrome.tabs.captureVisibleTab(windowId, opts, done);
      else chrome.tabs.captureVisibleTab(opts, done);
    } catch (e) {
      reject(new Error("screenshot failed: " + String((e && e.message) || e)));
    }
  });
}

async function ogfxCaptureScreenshot(tabId) {
  const tab = await ogfxTabsGet(tabId);
  const windowId = tab && typeof tab.windowId === "number" ? tab.windowId : undefined;
  const previous = await ogfxActiveTabId(windowId);
  let dataUrl = "";
  try {
    // captureVisibleTab can only see the active tab, so bring this one forward
    // and put the user's tab back afterwards no matter what happens.
    await ogfxTabsUpdate(tabId, { active: true });
    await ogfxDelay(60);
    dataUrl = await ogfxCaptureVisible(windowId);
  } finally {
    if (previous && previous !== tabId) {
      try { await ogfxTabsUpdate(previous, { active: true }); } catch (e) { /* best effort */ }
    }
  }
  const b64 = String(dataUrl || "").replace(/^data:[^,]*,/, "");
  if (!b64) throw new Error("screenshot returned no image data");
  return { data: b64 };
}

// ---------------------------------------------------------------------------
// Network ring from chrome.webRequest.
//
// Entries are built with CDP-shaped params and fed through the existing
// captureEvent, so netRings keeps exactly the shape opNetwork reads. Timestamps
// are converted from webRequest's ms-since-epoch to CDP's monotonic SECONDS,
// which is what captureEvent's duration arithmetic expects.
// ---------------------------------------------------------------------------
let ogfxWebRequestArmed = false;

function ogfxSeconds(ts) {
  const n = Number(ts);
  return Number.isFinite(n) && n > 0 ? n / 1000 : Date.now() / 1000;
}

function ogfxHeader(headers, name) {
  const want = String(name || "").toLowerCase();
  const list = Array.isArray(headers) ? headers : [];
  for (let i = 0; i < list.length; i++) {
    const h = list[i];
    if (!h) continue;
    const n = String(h.name || h.key || "").toLowerCase();
    if (n !== want) continue;
    return String(h.value !== undefined ? h.value : "").split(";")[0].trim();
  }
  return "";
}

const ogfxStatusTexts = {
  200: "OK", 201: "Created", 202: "Accepted", 204: "No Content", 206: "Partial Content",
  301: "Moved Permanently", 302: "Found", 303: "See Other", 304: "Not Modified",
  307: "Temporary Redirect", 308: "Permanent Redirect",
  400: "Bad Request", 401: "Unauthorized", 403: "Forbidden", 404: "Not Found",
  405: "Method Not Allowed", 408: "Request Timeout", 409: "Conflict", 410: "Gone",
  422: "Unprocessable Entity", 429: "Too Many Requests",
  500: "Internal Server Error", 502: "Bad Gateway", 503: "Service Unavailable",
  504: "Gateway Timeout",
};

function ogfxStatusText(code) {
  return ogfxStatusTexts[ogfxNum(code)] || "";
}

// webRequest resource types -> the CDP ResourceType names captureEvent stores.
const ogfxResourceTypes = {
  main_frame: "Document", sub_frame: "Document", stylesheet: "Stylesheet",
  script: "Script", image: "Image", font: "Font", object: "Other",
  object_subrequest: "Other", xmlhttprequest: "XHR", xslt: "Other",
  ping: "Ping", beacon: "Ping", csp_report: "CSPViolationReport",
  media: "Media", websocket: "WebSocket", webbundle: "Other", other: "Other",
};

function ogfxResourceType(type) {
  return ogfxResourceTypes[String(type || "").toLowerCase()] || "Other";
}

function ogfxWebRequestEvent(kind, d) {
  try {
    if (!d || typeof d.tabId !== "number" || d.tabId < 0) return; // not a tab (browser/extension traffic)
    const tabId = d.tabId;
    if (!watchedTabs.has(tabId) || !anyGrant(tabId)) return;
    if (d.requestId === undefined || d.requestId === null) return;
    const requestId = String(d.requestId);
    const timestamp = ogfxSeconds(d.timeStamp);
    if (kind === "request") {
      captureEvent(tabId, "Network.requestWillBeSent", {
        requestId: requestId,
        request: { url: String(d.url || ""), method: String(d.method || "GET") },
        type: ogfxResourceType(d.type),
        timestamp: timestamp,
      });
      return;
    }
    if (kind === "response") {
      captureEvent(tabId, "Network.responseReceived", {
        requestId: requestId,
        response: {
          status: typeof d.statusCode === "number" ? d.statusCode : 0,
          statusText: ogfxStatusText(d.statusCode),
          mimeType: ogfxHeader(d.responseHeaders, "content-type"),
          fromDiskCache: d.fromCache === true,
        },
        timestamp: timestamp,
      });
      return;
    }
    if (kind === "finished") {
      // webRequest has no transferred-bytes field; encodedSize stays unset
      // rather than reporting a made-up number.
      captureEvent(tabId, "Network.loadingFinished", {
        requestId: requestId,
        timestamp: timestamp,
      });
      return;
    }
    if (kind === "failed") {
      const text = String(d.error || "network error");
      captureEvent(tabId, "Network.loadingFailed", {
        requestId: requestId,
        timestamp: timestamp,
        errorText: text,
        canceled: /abort|cancel/i.test(text),
      });
    }
  } catch (e) { /* capture errors never throw */ }
}

function ogfxArmWebRequest() {
  if (ogfxWebRequestArmed) return;
  ogfxWebRequestArmed = true;
  const wr = chrome.webRequest;
  if (!wr || !wr.onBeforeRequest) return;
  const filter = { urls: ["<all_urls>"] };
  wr.onBeforeRequest.addListener((d) => ogfxWebRequestEvent("request", d), filter);
  if (wr.onHeadersReceived) wr.onHeadersReceived.addListener((d) => ogfxWebRequestEvent("response", d), filter);
  if (wr.onCompleted) wr.onCompleted.addListener((d) => ogfxWebRequestEvent("finished", d), filter);
  if (wr.onErrorOccurred) wr.onErrorOccurred.addListener((d) => ogfxWebRequestEvent("failed", d), filter);
}

// ---------------------------------------------------------------------------
// Page scripts: console/dialog capture. Registered once, globally; the driver
// filters records by watchedTabs/anyGrant, so an ungranted page's chatter is
// ignored. world:"MAIN" for the dialog/console patch (an isolated world cannot
// see the page's own alert/console calls); the bridge stays isolated.
// ---------------------------------------------------------------------------
let ogfxPageScriptsInstalled = false;
let ogfxPageScriptsPending = null;

function ogfxScriptCall(opts) {
  return new Promise((resolve) => {
    let settled = false;
    const finish = (ok) => {
      if (settled) return;
      settled = true;
      resolve(ok === true);
    };
    try {
      const ret = chrome.scripting.executeScript(opts, () => {
        const err = chrome.runtime.lastError;
        finish(!err);
      });
      if (ret && typeof ret.then === "function") ret.then(() => finish(true), () => finish(false));
    } catch (e) {
      finish(false);
    }
  });
}

// The registered script ids, shared by registration and unregistration.
const OGFX_PAGE_SCRIPT_IDS = ["ogfx-page-main", "ogfx-page-bridge"];

function ogfxRegisterPageScripts() {
  if (ogfxPageScriptsInstalled) return Promise.resolve(true);
  if (ogfxPageScriptsPending) return ogfxPageScriptsPending;
  const scripting = chrome.scripting;
  if (!scripting || typeof scripting.registerContentScripts !== "function") {
    return Promise.resolve(false);
  }
  const defs = [
    {
      id: OGFX_PAGE_SCRIPT_IDS[0],
      js: ["firefox-page-main.js"],
      matches: ["<all_urls>"],
      runAt: "document_start",
      allFrames: false,
      world: "MAIN",
    },
    {
      id: OGFX_PAGE_SCRIPT_IDS[1],
      js: ["firefox-page-bridge.js"],
      matches: ["<all_urls>"],
      runAt: "document_start",
      allFrames: false,
    },
  ];
  ogfxPageScriptsPending = new Promise((resolve) => {
    let settled = false;
    const finish = (ok) => {
      if (settled) return;
      settled = true;
      resolve(ok === true);
    };
    try {
      const ret = scripting.registerContentScripts(defs, () => {
        const err = chrome.runtime.lastError;
        // Already registered (background restarted, scripts persisted) is fine.
        finish(!err || /already registered|duplicate/i.test(String(err.message || err)));
      });
      if (ret && typeof ret.then === "function") ret.then(() => finish(true), () => finish(false));
    } catch (e) {
      finish(false);
    }
  }).then((ok) => {
    ogfxPageScriptsInstalled = ok;
    ogfxPageScriptsPending = null;
    return ok;
  });
  return ogfxPageScriptsPending;
}

// Unregister the page scripts (capture turned off). Documents ALREADY
// injected keep the MAIN-world patch until they navigate/reload — an
// in-place patch cannot be un-done — but new documents are clean. Guarded
// exactly like registration: no API (or a failed call) leaves the scripts
// registered and the installed flag honest.
function ogfxUnregisterPageScripts() {
  if (!ogfxPageScriptsInstalled) return Promise.resolve(false);
  const scripting = chrome.scripting;
  if (!scripting || typeof scripting.unregisterContentScripts !== "function") {
    return Promise.resolve(false);
  }
  return new Promise((resolve) => {
    let settled = false;
    const finish = (ok) => {
      if (settled) return;
      settled = true;
      if (ok === true) ogfxPageScriptsInstalled = false;
      resolve(ok === true);
    };
    try {
      const ret = scripting.unregisterContentScripts({ ids: OGFX_PAGE_SCRIPT_IDS.slice() }, () => {
        const err = chrome.runtime.lastError;
        finish(!err);
      });
      if (ret && typeof ret.then === "function") ret.then(() => finish(true), () => finish(false));
    } catch (e) {
      finish(false);
    }
  });
}

async function ogfxInjectPageScripts(tabId) {
  const scripting = chrome.scripting;
  if (!scripting || typeof scripting.executeScript !== "function") return false;
  const results = await Promise.all([
    ogfxScriptCall({ target: { tabId: tabId }, files: ["firefox-page-main.js"], world: "MAIN" }),
    ogfxScriptCall({ target: { tabId: tabId }, files: ["firefox-page-bridge.js"] }),
  ]);
  return results[0] === true || results[1] === true;
}

// ---------------------------------------------------------------------------
// Page records from firefox-page-bridge.js: console, uncaught errors, dialogs.
// Console/exception shapes match what Runtime.consoleAPICalled and
// Runtime.exceptionThrown carry on Chrome, so captureEvent's ring entries (and
// therefore opConsole) stay identical.
// ---------------------------------------------------------------------------
function ogfxPageRecord(tabId, rec) {
  if (!rec || typeof rec !== "object") return;
  if (rec.kind === "dialog") {
    // Mirrors Page.javascriptDialogOpening: dialogs are tracked on every
    // granted tab so the gate in executeOpInner can see one and block ops
    // until the dialog op acknowledges it.
    if (!anyGrant(tabId)) return;
    dialogTabs.set(tabId, {
      type: String(rec.type || "dialog"),
      message: String(rec.message || ""),
      defaultPrompt: String(rec.defaultPrompt || ""),
      url: String(rec.url || ""),
    });
    return;
  }
  if (!watchedTabs.has(tabId) || !anyGrant(tabId)) return;
  // The console stream can be off while capture (and dialog tracking) is on.
  if (!ogfxCaptureSettings || !ogfxCaptureSettings.console) return;
  const parsed = Date.parse(String(rec.at || ""));
  const timestamp = Number.isFinite(parsed) ? parsed : Date.now();
  const url = String(rec.url || "");
  const line = ogfxNum(rec.line);
  if (rec.kind === "console") {
    captureEvent(tabId, "Runtime.consoleAPICalled", {
      type: String(rec.level || "log"),
      args: Array.isArray(rec.args) ? rec.args : [],
      timestamp: timestamp,
      stackTrace: { callFrames: [{ url: url, lineNumber: line }] },
    });
    return;
  }
  if (rec.kind === "exception") {
    const text = String(rec.text || "Uncaught error");
    captureEvent(tabId, "Runtime.exceptionThrown", {
      timestamp: timestamp,
      exceptionDetails: {
        text: text,
        exception: { description: text },
        url: url,
        lineNumber: line,
        stackTrace: { callFrames: [{ url: url, lineNumber: line }] },
      },
    });
  }
}

if (chrome.runtime && chrome.runtime.onMessage) {
  chrome.runtime.onMessage.addListener((msg, sender) => {
    try {
      if (!msg || msg.type !== "ogfx-page") return false;
      const tabId = sender && sender.tab && typeof sender.tab.id === "number" ? sender.tab.id : 0;
      if (!tabId) return false;
      ogfxPageRecord(tabId, msg.record);
    } catch (e) { /* page records never throw */ }
    return false;
  });
}

// ---------------------------------------------------------------------------
// The seam: reassign the six chrome.debugger functions.
// ---------------------------------------------------------------------------
dbgAttach = function (tabId) {
  // No debugger to attach. Resolution keeps withDebugger's and ensureWatch's
  // error handling identical in shape.
  return Promise.resolve();
};

dbgDetach = function (tabId) {
  return Promise.resolve();
};

// No persistent session to reuse and no banner to dismiss — every op runs
// directly. Dialog result patching lives here because opDialog's own return
// object is fixed in background.js (which this build must not change).
let ogfxLastDialog = new Map();

function ogfxPatchDialogResult(tabId, out) {
  const last = ogfxLastDialog.get(tabId);
  if (!last) return out;
  if (!out || typeof out !== "object" || out.handled !== true || !("accepted" in out)) return out;
  out.accepted = last.actual;
  out.note = last.note;
  return out;
}

withDebugger = async function (tabId, fn) {
  try {
    const out = await fn();
    return ogfxPatchDialogResult(tabId, out);
  } finally {
    ogfxLastDialog.delete(tabId);
  }
};

let ogfxCaptureSettings = null;

ensureWatch = async function (tabId) {
  if (watchedTabs.has(tabId)) return; // idempotent
  const settings = await getCaptureSettings();
  // Capture off (or both streams off): nothing to arm — and drop any page
  // scripts an earlier capture-on session registered, so documents loaded
  // from now on get no dialog/console patch. Documents already injected
  // keep the patch until navigation/reload (see ogfxUnregisterPageScripts).
  // The op itself still runs through withDebugger.
  if (!settings.enabled || (!settings.network && !settings.console)) {
    ogfxCaptureSettings = null;
    await ogfxUnregisterPageScripts();
    return;
  }
  ogfxCaptureSettings = settings;
  // The ring always needs its webRequest listeners once capture is on; the
  // page scripts carry console AND dialog tracking, so they are registered
  // whenever capture is enabled (console records are gated separately below).
  ogfxArmWebRequest();
  await ogfxRegisterPageScripts();
  await ogfxInjectPageScripts(tabId); // the current document predates registration
  watchedTabs.add(tabId);
};

evalIn = async function (tabId, expression) {
  const res = await ogfxExec(tabId, expression, { awaitPromise: true });
  if (!res.ok) throw new Error("page evaluation failed: " + res.error);
  return res.value === undefined ? null : res.value;
};

dbgSend = async function (tabId, method, params) {
  const p = params || {};
  switch (method) {
    // Enabling a CDP domain is a no-op: webRequest listeners and the page
    // scripts are armed by ensureWatch instead.
    case "Page.enable":
    case "Network.enable":
    case "Runtime.enable":
    case "Log.enable":
    case "DOM.enable":
    case "Emulation.clearDeviceMetricsOverride":
      return {};
    case "Emulation.setDeviceMetricsOverride":
      // Honest no-op: report unsupported so background.js marks the snapshot
      // viewport emulated:false instead of claiming an override that never ran.
      return { unsupported: true };

    case "Runtime.evaluate": {
      if (p.returnByValue === false) {
        // opUpload's resolve-to-object step. scripting cannot hand back a
        // live CDP objectId, but opUpload only needs a truthy objectId to
        // proceed to DOM.setFileInputFiles — which this driver implements
        // for real below (native-host bytes + in-page DataTransfer). Stash
        // the selector this expression resolved so the attach step can
        // resolve the same element in-page; hand back a dummy id.
        const m = /q\(("(?:[^"\\]|\\.)*")\)/.exec(String(p.expression || ""));
        let sel = "";
        if (m) { try { sel = JSON.parse(m[1]); } catch (e) { sel = ""; } }
        ogfxLastUploadSelector.set(tabId, sel);
        return { result: { objectId: "ogfx-file-input" } };
      }
      const res = await ogfxExec(tabId, p.expression, { awaitPromise: p.awaitPromise === true });
      if (!res.ok) {
        return {
          exceptionDetails: {
            text: "Uncaught " + res.error,
            exception: { value: res.error, description: res.error },
          },
        };
      }
      return { result: { value: res.value === undefined ? null : res.value, type: typeof res.value } };
    }

    case "Input.dispatchMouseEvent": {
      const expression = ogfxMouseExpression(p);
      if (!expression) throw new Error("unsupported mouse event type: " + String(p.type));
      return await evalIn(tabId, expression);
    }

    case "Input.dispatchKeyEvent":
      return await evalIn(tabId, ogfxKeyExpression(p));

    case "Input.insertText":
      return await evalIn(tabId, ogfxInsertExpression(typeof p.text === "string" ? p.text : ""));

    case "Page.captureScreenshot":
      return await ogfxCaptureScreenshot(tabId);

    case "Page.handleJavaScriptDialog": {
      const dialog = dialogTabs.get(tabId) || null;
      const requested = typeof p.accept === "boolean" ? p.accept : true;
      // What the MAIN-world patch actually did.
      const actual = dialog
        ? (dialog.type === "alert" ? true : dialog.type === "confirm" ? false : null)
        : null;
      let note;
      if (!dialog) {
        note = "no page dialog was recorded for this tab (the Firefox build auto-answers dialogs in the page, " +
          "only while capture is enabled)";
      } else {
        const gap = dialog.type === "alert"
          ? (requested === true ? "" : "; dismissing an alert is not supported")
          : (requested === false ? "" : "; accepting a confirm/prompt is not supported");
        note = "dialogs are auto-answered in the Firefox build (alert\u2192OK, confirm\u2192false, prompt\u2192null)" + gap;
      }
      ogfxLastDialog.set(tabId, { actual: actual, note: note });
      return { handled: true, accepted: actual };
    }

    case "DOM.setFileInputFiles": {
      // Firefox has no DOM.setFileInputFiles. opUpload sends only
      // {files, objectId} — the objectId is useless here — so the bytes
      // come from the native host ({type:"filedata"}) and the attach runs
      // in-page (see ogfxUploadAttachExpression). The selector is the one
      // stashed by the preceding returnByValue:false resolve; without it
      // there is no safe way to know which input to fill.
      const files = Array.isArray(p.files) ? p.files.slice() : [];
      if (!files.length) throw ogfxUploadError("no files were given to attach");
      const selector = ogfxLastUploadSelector.get(tabId) || "";
      if (!selector) throw ogfxUploadError("could not remember which file input to fill (upload needs a preceding resolve)");
      let reply;
      try {
        reply = await ogfxNativeFileData(files);
      } catch (e) {
        throw e;
      }
      if (!reply || typeof reply !== "object" || reply.ok === false || !Array.isArray(reply.files) || !reply.files.length) {
        const detail = reply && typeof reply.error === "string" && reply.error ? reply.error : "the native host sent no file bytes";
        throw ogfxUploadError(detail);
      }
      const bad = reply.files.find((f) => !f || typeof f !== "object" || typeof f.error === "string");
      if (bad) {
        throw ogfxUploadError("the native host could not read a file: " + String(bad.error || "unreadable file"));
      }
      const res = await evalIn(tabId, ogfxUploadAttachExpression(selector, reply.files));
      if (!res || res.found !== true) throw new Error("could not resolve the file input: " + selector);
      if (res.isFile !== true) throw new Error("element is not a file input: " + selector);
      ogfxLastUploadSelector.delete(tabId);
      return res;
    }

    case "Network.getResponseBody":
      throw new Error("response bodies are not available in the Firefox build");

    default:
      throw new Error("unsupported command in the Firefox build: " + String(method));
  }
};
