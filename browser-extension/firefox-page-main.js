// firefox-page-main.js — MAIN-world content script for the Firefox build.
//
// Runs at document_start (registered by firefox-driver.js via
// chrome.scripting.registerContentScripts with world:"MAIN", and injected into
// an already-open document on the first watched op). It patches the page's
// own globals — dialogs, console and uncaught errors — because an isolated
// content-script world cannot see the page's console/alert calls.
//
// Dialogs are AUTO-ANSWERED here (alert -> OK, confirm -> false,
// prompt -> null): Firefox has no Page.handleJavaScriptDialog, and a real
// dialog would block the page with nobody to answer it. Every record is
// forwarded to the isolated-world bridge as a CustomEvent whose detail is a
// JSON STRING — object cloning across worlds is not reliable, strings are.
//
// Idempotent: a document can be injected more than once (first watch, later
// watch re-arm); window.__ogfxPageMain guards the second run.
(function () {
  if (window.__ogfxPageMain) return;
  window.__ogfxPageMain = true;

  var EVENT = "__ogfxPageEvent";
  var SELF = "firefox-page-main.js";

  function send(rec) {
    try {
      if (!rec.at) rec.at = new Date().toISOString();
      window.dispatchEvent(new CustomEvent(EVENT, { detail: JSON.stringify(rec) }));
    } catch (e) { /* a page record must never break the page */ }
  }

  // Best-effort caller site: skip our own wrapper frames and return the first
  // page URL + line the stack names. Line numbers are 0-based, as CDP reports.
  function site() {
    var url = String(location.href || "");
    try {
      var lines = String((new Error()).stack || "").split("\n");
      for (var i = 0; i < lines.length; i++) {
        var line = lines[i] || "";
        if (!line || line.indexOf(SELF) !== -1 || line.indexOf("ogfx") !== -1) continue;
        var m = /((?:https?|file|moz-extension):\/\/[^\s)]+|\/\/[^\s)]+):(\d+):(\d+)/.exec(line);
        if (m) return { url: m[1], line: Math.max(0, Number(m[2]) - 1) };
      }
    } catch (e) { /* fall through */ }
    return { url: url, line: 0 };
  }

  function fmtArg(v) {
    try {
      var t = typeof v;
      if (v === null) return "null";
      if (t === "undefined") return "undefined";
      if (t === "string") return v;
      if (t === "number" || t === "boolean") return String(v);
      if (t === "symbol") return String(v);
      if (t === "function") return "[function " + (v.name || "anonymous") + "]";
      if (v instanceof Error) return String(v.stack || v.message || v);
      if (t === "object") {
        try {
          var s = JSON.stringify(v);
          if (typeof s === "string" && s.length <= 4000) return s;
        } catch (e) { /* cyclic / non-serializable */ }
        return Object.prototype.toString.call(v);
      }
      return String(v);
    } catch (e) { return "?"; }
  }

  function patchConsole() {
    var levels = {
      log: "log", debug: "debug", info: "info", warn: "warning",
      error: "error", trace: "trace", dir: "dir",
    };
    Object.keys(levels).forEach(function (name) {
      var orig = console[name];
      if (typeof orig !== "function") return;
      console[name] = function () {
        try {
          var args = [];
          for (var i = 0; i < arguments.length; i++) args.push(fmtArg(arguments[i]));
          var at = site();
          send({ kind: "console", level: levels[name], args: args, url: at.url, line: at.line });
        } catch (e) { /* never break console */ }
        try { return orig.apply(console, arguments); } catch (e) { return undefined; }
      };
    });
  }

  function patchErrors() {
    var prev = window.onerror;
    window.onerror = function (message, source, lineno, colno, error) {
      try {
        var text = error && error.stack ? String(error.stack) : String(message || "Uncaught error");
        send({
          kind: "exception",
          text: text,
          url: source ? String(source) : String(location.href || ""),
          line: typeof lineno === "number" ? Math.max(0, lineno - 1) : 0,
        });
      } catch (e) { /* never break error handling */ }
      if (typeof prev === "function") {
        try { return prev.apply(this, arguments); } catch (e) { /* ignore */ }
      }
      return false;
    };
    window.addEventListener("unhandledrejection", function (ev) {
      try {
        send({
          kind: "exception",
          text: "Unhandled promise rejection: " + fmtArg(ev && ev.reason),
          url: String(location.href || ""),
          line: 0,
        });
      } catch (e) { /* ignore */ }
    }, true);
  }

  function patchDialogs() {
    // The originals are kept for reference/debugging only: calling them here
    // would open a real modal that nothing can answer.
    window.__ogfxOriginalDialogs = {
      alert: window.alert,
      confirm: window.confirm,
      prompt: window.prompt,
    };
    window.alert = function (message) {
      send({
        kind: "dialog",
        type: "alert",
        message: message === undefined || message === null ? "" : String(message),
        url: String(location.href || ""),
      });
      // auto-answered OK
    };
    window.confirm = function (message) {
      send({
        kind: "dialog",
        type: "confirm",
        message: message === undefined || message === null ? "" : String(message),
        url: String(location.href || ""),
      });
      return false; // auto-dismissed
    };
    window.prompt = function (message, defaultValue) {
      send({
        kind: "dialog",
        type: "prompt",
        message: message === undefined || message === null ? "" : String(message),
        defaultPrompt: defaultValue === undefined || defaultValue === null ? "" : String(defaultValue),
        url: String(location.href || ""),
      });
      return null; // auto-cancelled
    };
  }

  patchConsole();
  patchErrors();
  patchDialogs();
})();
