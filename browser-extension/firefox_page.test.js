#!/usr/bin/env node
// firefox_page.test.js — pin harness for the Firefox PAGE scripts
// (firefox-page-main.js + firefox-page-bridge.js), run for real in one
// shared-window vm (vanilla JS, zero dependencies — run: node firefox_page.test.js).
//
// The two scripts run in DIFFERENT worlds in a real Firefox (MAIN vs
// isolated); here one shimmed window plays both, exactly like the section
// inside firefox_driver.test.js, but pinned in depth:
//   - dialog auto-answer: alert -> OK, confirm -> false, prompt -> null,
//     each forwarded as a {kind:"dialog"} record with type/message(/defaultPrompt);
//   - console forwarding shape: level mapping (warn -> warning), args
//     stringified, url/line from the caller site, `at` stamped;
//   - exception records: window.onerror + unhandledrejection;
//   - the bridge: only well-formed JSON-string details reach sendMessage;
//     junk details are dropped silently;
//   - double-inject guards: re-running either script changes nothing.
"use strict";

const fs = require("fs");
const path = require("path");
const vm = require("vm");

const MAIN = fs.readFileSync(path.join(__dirname, "firefox-page-main.js"), "utf8");
const BRIDGE = fs.readFileSync(path.join(__dirname, "firefox-page-bridge.js"), "utf8");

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

// --- one shimmed page: window + event registry + captured bridge sends ---
function makePage() {
  const sent = [];
  const listeners = {};
  const win = {
    addEventListener(name, fn) { (listeners[name] || (listeners[name] = [])).push(fn); },
    dispatchEvent(ev) {
      for (const fn of (listeners[ev && ev.type] || [])) fn(ev);
      return true;
    },
  };
  win.window = win;
  class FakeCustomEvent {
    constructor(type, init) { this.type = type; this.detail = init && init.detail; }
  }
  // The page's own console: the patch wraps these and must call through.
  const origCalls = [];
  const pageConsole = {};
  for (const name of ["log", "debug", "info", "warn", "error", "trace", "dir"]) {
    pageConsole[name] = function () { origCalls.push({ name: name, args: Array.prototype.slice.call(arguments) }); };
  }
  const sandbox = {
    window: win,
    location: { href: "http://a/page" },
    console: pageConsole,
    chrome: {
      runtime: {
        sendMessage(msg, cb) {
          sent.push(msg);
          if (typeof cb === "function") cb();
        },
      },
    },
    CustomEvent: FakeCustomEvent,
    Date: Date, Error: Error, JSON: JSON, Object: Object, String: String,
    Number: Number, Array: Array, Math: Math,
    setTimeout: setTimeout, clearTimeout: clearTimeout,
  };
  const ctx = vm.createContext(sandbox);
  return {
    ctx: ctx,
    sent: sent,
    listeners: listeners,
    origCalls: origCalls,
    run(code) { return vm.runInContext(code, ctx); },
    loadMain() { vm.runInContext(MAIN, ctx, { filename: "firefox-page-main.js" }); },
    loadBridge() { vm.runInContext(BRIDGE, ctx, { filename: "firefox-page-bridge.js" }); },
    records() { return sent.map((m) => m.record).filter(Boolean); },
  };
}

async function main() {
  // ---------------------------------------------------------- dialogs ---
  {
    const page = makePage();
    page.loadMain();
    page.loadBridge();

    page.run("window.alert('hi there')");
    const alertRecs = page.records().filter((r) => r.kind === "dialog" && r.type === "alert");
    check("alert auto-answer: the call returns (OK) and forwards one dialog record",
      alertRecs.length === 1 && alertRecs[0].message === "hi there" && alertRecs[0].url === "http://a/page",
      alertRecs);

    const confirmAnswer = page.run("window.confirm('sure?')");
    const confirmRecs = page.records().filter((r) => r.kind === "dialog" && r.type === "confirm");
    check("confirm auto-answer: returns false, record carries the message",
      confirmAnswer === false && confirmRecs.length === 1 && confirmRecs[0].message === "sure?",
      { answer: confirmAnswer, recs: confirmRecs });

    const promptAnswer = page.run("window.prompt('name?', 'bob')");
    const promptRecs = page.records().filter((r) => r.kind === "dialog" && r.type === "prompt");
    check("prompt auto-answer: returns null, record carries message + defaultPrompt",
      promptAnswer === null && promptRecs.length === 1 && promptRecs[0].message === "name?" && promptRecs[0].defaultPrompt === "bob",
      { answer: promptAnswer, recs: promptRecs });

    page.run("window.alert(); window.confirm(null); window.prompt('p')");
    const tail = page.records().slice(-3);
    check("dialog records: missing/null messages become '', prompt default ''",
      tail[0].message === "" && tail[1].message === "" && tail[2].defaultPrompt === "", tail);

    check("every dialog record is stamped with an `at` and the page url",
      page.records().filter((r) => r.kind === "dialog").every((r) => typeof r.at === "string" && !isNaN(Date.parse(r.at)) && r.url === "http://a/page"));

    check("the bridge wraps every record as {type:'ogfx-page', record}",
      page.sent.length > 0 && page.sent.every((m) => m.type === "ogfx-page" && m.record && typeof m.record === "object"));
  }

  // ---------------------------------------------------------- console ---
  {
    const page = makePage();
    page.loadMain();
    page.loadBridge();

    page.run("console.warn('careful', 5, true, null); console.dir({ a: 1 });");
    const recs = page.records().filter((r) => r.kind === "console");
    check("console.warn forwards with level 'warning' and stringified args",
      recs.length === 2 && recs[0].level === "warning"
      && JSON.stringify(recs[0].args) === JSON.stringify(["careful", "5", "true", "null"]),
      recs[0]);
    check("console.dir forwards the object arg as JSON text",
      recs[1].level === "dir" && recs[1].args[0] === "{\"a\":1}", recs[1]);
    check("console records carry a url and a numeric line",
      recs.every((r) => typeof r.url === "string" && typeof r.line === "number"), recs);
    check("the original console methods still run (patch calls through)",
      page.origCalls.length === 2 && page.origCalls[0].name === "warn" && page.origCalls[0].args[0] === "careful",
      page.origCalls);

    const cyclic = page.run("(function () { var o = {}; o.self = o; console.log(o); return o; })()");
    const cycRec = page.records().filter((r) => r.kind === "console").pop();
    check("a cyclic arg degrades to its toString tag, never throws",
      cycRec && cycRec.args[0] === "[object Object]", cycRec);
    check("the page call itself was unaffected by the cyclic record",
      !!cyclic && page.origCalls.length === 3);

    page.run("console.error(new Error('kapow'))");
    const errRec = page.records().filter((r) => r.kind === "console").pop();
    check("an Error arg forwards its stack text",
      errRec && typeof errRec.args[0] === "string" && errRec.args[0].indexOf("kapow") !== -1, errRec && errRec.args[0]);
  }

  // ------------------------------------------------------- exceptions ---
  {
    const page = makePage();
    page.loadMain();
    page.loadBridge();

    page.run("window.onerror('boom', 'http://a/x.js', 12, 1, new Error('boom'))");
    let recs = page.records().filter((r) => r.kind === "exception");
    check("onerror forwards an exception record (stack text, source url, 0-based line)",
      recs.length === 1 && /boom/.test(recs[0].text) && recs[0].url === "http://a/x.js" && recs[0].line === 11,
      recs[0]);

    const rejListeners = page.listeners["unhandledrejection"] || [];
    check("an unhandledrejection listener is armed", rejListeners.length === 1, rejListeners.length);
    if (rejListeners.length) rejListeners[0]({ reason: "nope" });
    recs = page.records().filter((r) => r.kind === "exception");
    check("unhandledrejection forwards an exception record naming the reason",
      recs.length === 2 && /Unhandled promise rejection: nope/.test(recs[1].text) && recs[1].url === "http://a/page",
      recs[1]);
  }

  // ------------------------------------------------- bridge robustness ---
  {
    const page = makePage();
    page.loadMain();
    page.loadBridge();

    // Non-string, empty, malformed-JSON and non-object details never reach
    // the background and never throw into the page.
    const junk = [
      "window.dispatchEvent(new CustomEvent('__ogfxPageEvent', { detail: 42 })); 'ok1'",
      "window.dispatchEvent(new CustomEvent('__ogfxPageEvent', { detail: '' })); 'ok2'",
      "window.dispatchEvent(new CustomEvent('__ogfxPageEvent', { detail: '{not json' })); 'ok3'",
      "window.dispatchEvent(new CustomEvent('__ogfxPageEvent', { detail: '\"just a string\"' })); 'ok4'",
      "window.dispatchEvent(new CustomEvent('__ogfxPageEvent', {})); 'ok5'",
    ];
    const results = junk.map((code) => page.run(code));
    check("bridge drops non-string/empty/malformed/non-object details silently",
      results.every((r) => typeof r === "string" && r.indexOf("ok") === 0) && page.sent.length === 0,
      { results: results, sent: page.sent.length });
  }

  // -------------------------------------------------- double-injection ---
  {
    const page = makePage();
    page.loadMain();
    page.loadBridge();
    page.loadMain();   // second MAIN injection
    page.loadBridge(); // second bridge injection
    page.run("console.log('once'); window.alert('once'); window.confirm('once?');");
    const recs = page.records();
    check("double-inject guard: one record per page action after re-running both scripts",
      recs.length === 3
      && recs.filter((r) => r.kind === "console").length === 1
      && recs.filter((r) => r.kind === "dialog" && r.type === "alert").length === 1
      && recs.filter((r) => r.kind === "dialog" && r.type === "confirm").length === 1,
      recs);
    check("guards are visible on window (__ogfxPageMain / __ogfxBridge)",
      page.run("window.__ogfxPageMain === true && window.__ogfxBridge === true") === true);
  }

  console.log("\n" + (checks - failures) + "/" + checks + " checks passed" +
    (failures ? ", " + failures + " FAILED" : " — all green"));
  process.exit(failures ? 1 : 0);
}

main().catch((e) => { console.error("harness crashed:", e && e.stack || e); process.exit(1); });
