// firefox-page-bridge.js — isolated-world content script for the Firefox
// build. Registered at document_start next to firefox-page-main.js.
//
// It is the only content script allowed to talk to the background: it listens
// for the MAIN world's __ogfxPageEvent CustomEvent (detail is a JSON string,
// see firefox-page-main.js) and forwards each record with
// chrome.runtime.sendMessage({ type: "ogfx-page", record }). The background
// driver (firefox-driver.js) consumes these into the existing capture rings
// and the dialog gate.
//
// Idempotent: window.__ogfxBridge guards double injection.
(function () {
  if (window.__ogfxBridge) return;
  window.__ogfxBridge = true;

  var EVENT = "__ogfxPageEvent";

  window.addEventListener(EVENT, function (ev) {
    var raw = ev && ev.detail;
    if (typeof raw !== "string" || !raw) return;
    var record;
    try { record = JSON.parse(raw); } catch (e) { return; }
    if (!record || typeof record !== "object") return;
    try {
      var ret = chrome.runtime.sendMessage({ type: "ogfx-page", record: record }, function () {
        void chrome.runtime.lastError; // no receiver (background asleep / page unloaded): drop
      });
      // Firefox's promise form rejects when nothing is listening; swallow it.
      if (ret && typeof ret.catch === "function") ret.catch(function () {});
    } catch (e) { /* the page must never see a bridge failure */ }
  }, true);
})();
