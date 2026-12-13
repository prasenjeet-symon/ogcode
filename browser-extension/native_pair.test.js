// native_pair.test.js — the extension's ONE-SOCKET hub handshake harness.
//
// Runs background.js in a vm with a fake native messaging host and a fake hub
// WebSocket, and pins:
//   - storage v2 (hub + grants), the v1 storage migration, and the {type:"hub"}
//     native request (memoised while in flight, cooled down after a failure);
//   - the single /api/hub socket, its backoff + alarm reconnect, and the
//     recovery that re-asks the native host after repeated dead handshakes;
//   - hub v2 framing: per-server hello, result tagging, ping/pong, hub_state;
//   - the per-server grant gate (a tab granted to A is refused for B).
//
// The documented harness trap: every chrome.* API background.js touches at
// service-worker load needs a stub HERE (and in the other two harnesses).
// Run: node native_pair.test.js
"use strict";

const fs = require("fs");
const path = require("path");
const vm = require("vm");

const SOURCE = fs.readFileSync(path.join(__dirname, "background.js"), "utf8");
// Read from manifest.json at run time: a hardcoded copy drifts.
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

// --- one isolated world per scenario ---------------------------------------
function makeWorld(storage) {
  const world = {
    storage: Object.assign({}, storage || {}),
    storageSession: {}, // chrome.storage.session rows (op log)
    actionBadge: { texts: [], colors: [] },
    storageSetCalls: [],
    storageRemoved: [],
    nativeCalls: [],
    statusMessages: [],
    sockets: [],
    tabs: [], // tab inventory the chrome.tabs.query stub answers (hello tests)
    logs: [],
    alarms: { created: [], cleared: [], handlers: [] }, // chrome.alarms reconnect fallback
    downloads: { listeners: 0, uiOptions: [] }, // chrome.downloads stub state (loads must not throw)
  };

  // fake native messaging host; the test drives it after the worker loaded
  const port = {
    posted: [],
    disconnected: false,
    _message: [],
    _disconnect: [],
    onMessage: { addListener(fn) { port._message.push(fn); } },
    onDisconnect: { addListener(fn) { port._disconnect.push(fn); } },
    postMessage(msg) { port.posted.push(msg); },
    disconnect() { port.disconnected = true; },
  };
  world.port = port;
  world.host = {
    respond(reply) { for (const fn of port._message) fn(reply); },
    die(message) { // Chrome sets runtime.lastError around onDisconnect
      chrome.runtime.lastError = { message: message || "host died" };
      try { for (const fn of port._disconnect) fn(); } finally {
        chrome.runtime.lastError = undefined;
      }
    },
  };

  // manual clock: background.js schedules the native timeout and the reconnect
  // backoff through setTimeout, and reads Date.now() for its cooldowns.
  let now = 0;
  let nextId = 1;
  const timers = new Map();
  world.clock = {
    setTimeout(fn, ms) { const id = nextId++; timers.set(id, { fn, at: now + ms }); return id; },
    clearTimeout(id) { timers.delete(id); },
    setInterval(fn) { return world.clock.setTimeout(fn, 1e9); },
    clearInterval(id) { timers.delete(id); },
    pending() { return timers.size; },
    advance(ms) { // fire everything due, in schedule order
      now += ms;
      const due = [...timers.entries()].filter(([, t]) => t.at <= now).sort((a, b) => a[1].at - b[1].at);
      for (const [id, t] of due) { timers.delete(id); t.fn(); }
    },
  };

  const BASE_NOW = 1700000000000;
  const RealDate = Date;
  class FakeDate extends RealDate {
    static now() { return BASE_NOW + now; }
  }

  class WebSocket {
    constructor(url, protocols) {
      world.sockets.push(this);
      this.url = url;
      this.protocols = protocols;
      this.readyState = 0; // CONNECTING; never opens unless a test drives it
      this.sent = [];
      this.closed = false;
      this.onopen = null;
      this.onclose = null;
      this.onmessage = null;
      this.onerror = null;
    }
    addEventListener() {}
    send(data) { this.sent.push(String(data)); }
    close() { this.closed = true; }
    frames() { return this.sent.map((s) => JSON.parse(s)); }
    receive(obj) { this.onmessage({ data: JSON.stringify(obj) }); }
  }

  const chrome = {
    runtime: {
      lastError: undefined,
      getManifest() { return { version: MANIFEST_VERSION }; },
      onInstalled: { addListener() {} },
      onStartup: { addListener() {} },
      onMessage: { addListener(fn) { world.messageHandler = fn; } },
      connectNative(name) { world.nativeCalls.push(name); return port; },
      sendMessage(msg) { world.statusMessages.push(msg); },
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
          Object.assign(world.storage, obj); // value visible to the next get
          if (cb) cb();
        },
        remove(keys, cb) {
          world.storageRemoved.push([].concat(keys));
          for (const k of [].concat(keys)) delete world.storage[k];
          if (cb) cb();
        },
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
      onUpdated: { addListener() {} },
      onRemoved: { addListener() {} },
      onReplaced: { addListener() {} },
      query(q, cb) { cb((world.tabs || []).map((t) => Object.assign({}, t))); },
      get(tabId, cb) {
        const t = (world.tabs || []).find((x) => x.id === tabId);
        cb(t ? Object.assign({}, t) : undefined);
      },
    },
    debugger: {
      onEvent: { addListener() {} },
      onDetach: { addListener() {} },
      attach(target, ver, cb) { if (typeof cb === "function") cb(); },
      detach(target, cb) { if (typeof cb === "function") cb(); },
      sendCommand(target, method, params, cb) { if (typeof cb === "function") cb({}); },
    },
    // Minimal downloads surface: background.js registers tracking +
    // interceptor listeners and hides the downloads UI at load; every
    // method must exist so the guarded registration runs (and no-ops).
    downloads: {
      onCreated: { addListener() { world.downloads.listeners++; } },
      onChanged: { addListener() { world.downloads.listeners++; } },
      onDeterminingFilename: { addListener() { world.downloads.listeners++; } },
      setUiOptions(o, cb) { world.downloads.uiOptions.push(Object.assign({}, o)); if (typeof cb === "function") cb(); },
      download(o, cb) { cb(1); },
      search(q, cb) { cb([]); },
      cancel(id, cb) { if (typeof cb === "function") cb(); },
    },
  };

  const sandbox = {
    chrome: chrome,
    WebSocket: WebSocket,
    URL: URL,
    console: {
      log() {},
      warn() { world.logs.push(Array.from(arguments).join(" ")); },
      error() { world.logs.push(Array.from(arguments).join(" ")); },
    },
    setTimeout: world.clock.setTimeout,
    clearTimeout: world.clock.clearTimeout,
    setInterval: world.clock.setInterval,
    clearInterval: world.clock.clearInterval,
    Date: FakeDate,
  };
  world.context = vm.createContext(sandbox);
  vm.runInContext(SOURCE, world.context, { filename: "background.js" });
  return world;
}

// Flush the microtask chains (storage callbacks, promise continuations).
async function settle() {
  for (let i = 0; i < 10; i++) {
    await new Promise((r) => setImmediate(r));
  }
}

function lastStatus(world) {
  return world.statusMessages[world.statusMessages.length - 1];
}

function hubReply(port, key) {
  return { ok: true, port: port, key: key, version: "9.9.9" };
}

const HUB = { origin: "http://127.0.0.1:7800", key: "hub-key", mode: "native" };
const HUB_URL = "ws://127.0.0.1:7800/api/hub";
const HUB_PROTO = ["ogcode-key-hub-key"]; // the key rides as a subprotocol, never the URL

// ---------------------------------------------------------------------------
async function main() {
  // ------------------------------------------------------------------ 1 ---
  // No stored hub + a good native reply: the hub is stored and ONE /api/hub
  // socket opens with the key; the host port is released.
  {
    const w = makeWorld({});
    await settle();
    check("boot with no hub asks the native host once",
      w.nativeCalls.length === 1 && w.nativeCalls[0] === "com.ogcode", w.nativeCalls);
    check("the native request is {type:\"hub\"}", deepEqual(w.port.posted, [{ type: "hub" }]), w.port.posted);
    check("in-flight status is 'connecting' via the ogcode app",
      w.statusMessages.length >= 1
      && w.statusMessages[0].state === "connecting"
      && w.statusMessages[0].detail === "via the ogcode app", w.statusMessages);

    w.host.respond(hubReply(7800, "hub-key"));
    await settle();

    check("storage gets hub {origin,key,mode:native}",
      w.storageSetCalls.length === 1
      && deepEqual(w.storageSetCalls[0], { hub: HUB }), w.storageSetCalls);
    check("the hub and its key are readable back from storage",
      deepEqual(w.storage.hub, HUB), w.storage);
    check("one socket opens to ws://<hub>/api/hub (no ?key= in the URL)",
      w.sockets.length === 1 && w.sockets[0].url === HUB_URL, w.sockets.map((s) => s.url));
    check("the hub key is presented as the ogcode-key- subprotocol",
      w.sockets.length === 1 && deepEqual(w.sockets[0].protocols, HUB_PROTO), w.sockets.map((s) => s.protocols));
    check("the native port is disconnected after the reply", w.port.disconnected === true);
    check("exactly one native attempt (no retry)", w.nativeCalls.length === 1);
  }

  // ------------------------------------------------------------------ 2 ---
  // Host refuses -> unconfigured, nothing stored, no socket.
  {
    const w = makeWorld({});
    await settle();
    w.host.respond({ ok: false, error: "no running ogcode hub" });
    await settle();
    check("ok:false lands on the no-ogcode-app status",
      lastStatus(w).state === "unconfigured"
      && lastStatus(w).detail === "no ogcode app — open the ogcode app once", lastStatus(w));
    check("ok:false writes NO storage", w.storageSetCalls.length === 0, w.storageSetCalls);
    check("ok:false opens no socket", w.sockets.length === 0, w.sockets.length);
    check("ok:false disconnects the port; no second attempt before the cooldown",
      w.port.disconnected === true && w.nativeCalls.length === 1);
  }

  // Host dies with lastError (the real "host not installed" shape).
  {
    const w = makeWorld({});
    await settle();
    w.host.die("Specified native messaging host not found");
    await settle();
    check("host-missing lands on the no-ogcode-app status",
      lastStatus(w).state === "unconfigured"
      && lastStatus(w).detail === "no ogcode app — open the ogcode app once", lastStatus(w));
    check("host-missing writes nothing and opens no socket",
      w.storageSetCalls.length === 0 && w.sockets.length === 0);
    check("the failure reason is logged, not hidden",
      w.logs.some((line) => line.indexOf("native hub request") !== -1), w.logs);
  }

  // A reply without a usable port + key is refused like any other failure.
  {
    const w = makeWorld({});
    await settle();
    w.host.respond({ ok: true, port: 0, key: "" });
    await settle();
    check("an unusable hub reply (no port/key) is refused",
      lastStatus(w).state === "unconfigured" && w.storageSetCalls.length === 0
      && w.sockets.length === 0, { status: lastStatus(w), writes: w.storageSetCalls });
  }

  // Hung host -> the 8s budget gives up; nothing blocks, nothing retries.
  {
    const w = makeWorld({});
    await settle();
    check("timeout: the native timer is armed for 8s", w.clock.pending() === 1, w.clock.pending());
    w.clock.advance(9000);
    await settle();
    check("timeout falls back to the no-ogcode-app status",
      lastStatus(w).state === "unconfigured"
      && lastStatus(w).detail === "no ogcode app — open the ogcode app once", lastStatus(w));
    check("timeout writes nothing and opens no socket",
      w.storageSetCalls.length === 0 && w.sockets.length === 0);
    check("timeout disconnects the port", w.port.disconnected === true);
    w.clock.advance(60000);
    await settle();
    check("after the cooldown a fresh hub attempt is made (no hub config retries)",
      w.nativeCalls.length === 2, w.nativeCalls);
    check("a retry that has not been answered still stores nothing and dials nothing",
      w.storageSetCalls.length === 0 && w.sockets.length === 0,
      { writes: w.storageSetCalls, sockets: w.sockets.length });
  }

  // A trigger during the cooldown waits; after it, a new trigger asks again.
  {
    const w = makeWorld({});
    await settle();
    w.host.die("host busy");
    await settle();
    w.context.connect();
    await settle();
    check("the cooldown blocks an immediate second host launch", w.nativeCalls.length === 1, w.nativeCalls);
    w.clock.advance(6000);
    w.context.connect();
    await settle();
    check("after the cooldown a new trigger asks the host again", w.nativeCalls.length === 2, w.nativeCalls);
    w.host.respond(hubReply(7800, "hub-key"));
    await settle();
    check("the second attempt recovers the hub and opens the socket",
      deepEqual(w.storage.hub, HUB) && w.sockets.length === 1 && w.sockets[0].url === HUB_URL
      && deepEqual(w.sockets[0].protocols, HUB_PROTO),
      { storage: w.storage, sockets: w.sockets.map((s) => s.url) });
  }

  // An overlapping trigger shares the live attempt: no second native launch,
  // no second in-flight status, one shared resolution.
  {
    const w = makeWorld({});
    await settle();
    w.context.connect(); // the boot attempt is already in flight
    w.host.respond(hubReply(7800, "hub-key"));
    await settle();
    check("an overlapping trigger does not launch the host twice",
      w.nativeCalls.length === 1, w.nativeCalls);
    check("an overlapping trigger adds no second in-flight status",
      w.statusMessages.filter((m) => m.state === "connecting"
        && m.detail === "via the ogcode app").length === 1, w.statusMessages);
    check("the shared attempt still lands the hub + the socket",
      deepEqual(w.storageSetCalls[0], { hub: HUB }) && w.sockets.length === 1
      && w.sockets[0].url === HUB_URL && deepEqual(w.sockets[0].protocols, HUB_PROTO),
      { set: w.storageSetCalls, sockets: w.sockets.map((s) => s.url) });
  }

  // ------------------------------------------------------------------ 3 ---
  // Stored hub: the native host is never contacted, nothing is rewritten.
  {
    const w = makeWorld({ hub: HUB });
    await settle();
    check("stored hub: the native host is never contacted", w.nativeCalls.length === 0, w.nativeCalls);
    check("stored hub: nothing is rewritten", w.storageSetCalls.length === 0, w.storageSetCalls);
    check("stored hub: the regular connect dials it (key as subprotocol)",
      w.sockets.length === 1 && w.sockets[0].url === HUB_URL && deepEqual(w.sockets[0].protocols, HUB_PROTO),
      w.sockets.map((s) => s.url));
  }

  // A stored hub with an unusable shape is ignored: the host is asked.
  {
    const w = makeWorld({ hub: { origin: "ftp://nope", key: "x" } });
    await settle();
    check("an unusable stored hub falls back to the native host",
      w.nativeCalls.length === 1 && w.sockets.length === 0, w.nativeCalls);
  }

  // ------------------------------------------------------------------ 4 ---
  // The chrome.alarms reconnect fallback (SW-suspend resilience), one socket.
  {
    const w = makeWorld({ hub: HUB });
    await settle();
    check("stored hub: boot opens one socket", w.sockets.length === 1, w.sockets.length);
    check("the reconnect alarm is armed from boot (suspend insurance, socket or not)",
      w.alarms.created.length >= 1
      && w.alarms.created.every((a) => a.name === "ogweb-reconnect" && a.periodInMinutes === 1),
      w.alarms.created);
    const sock = w.sockets[0];
    sock.readyState = 1; // CONNECTING -> open
    await settle();
    sock.onopen();
    await settle();
    check("socket open: the alarm stays armed (Firefox suspends the page even with the socket open; the handler no-ops while it is up)",
      w.alarms.cleared.length === 0 && w.alarms.created.length >= 1,
      { created: w.alarms.created, cleared: w.alarms.cleared });
    sock.readyState = 3; // CLOSED
    sock.onclose();
    await settle();
    check("socket lost with pending intent: the repeating ~60s alarm is armed under the single name",
      w.alarms.created.length >= 1
      && w.alarms.created.every((a) => a.name === "ogweb-reconnect" && a.periodInMinutes === 1), w.alarms.created);
    w.alarms.handlers.forEach((fn) => fn({ name: "ogweb-reconnect" }));
    await settle();
    check("the alarm handler re-enters the connect path (one more socket attempt)",
      w.sockets.length === 2, w.sockets.length);
    const sock2 = w.sockets[1];
    sock2.readyState = 1;
    sock2.onopen();
    await settle();
    w.alarms.handlers.forEach((fn) => fn({ name: "ogweb-reconnect" }));
    await settle();
    check("an alarm firing while a socket is open constructs nothing (socket guard)",
      w.sockets.length === 2, w.sockets.length);
    w.alarms.handlers.forEach((fn) => fn({ name: "something-else" }));
    await settle();
    check("a foreign alarm name is ignored", w.sockets.length === 2, w.sockets.length);
    check("the socket is the /api/hub one on every attempt",
      w.sockets.every((s) => s.url === HUB_URL && deepEqual(s.protocols, HUB_PROTO)), w.sockets.map((s) => s.url));
  }

  // ------------------------------------------------------------------ 5 ---
  // Repeated dead handshakes (hub down / moved / key rotated): after the
  // threshold the host is asked again and the fresh config is dialled.
  {
    const w = makeWorld({ hub: HUB });
    await settle();
    const fail = async (s, wait) => { s.readyState = 3; s.onclose(); await settle(); w.clock.advance(wait); await settle(); };
    await fail(w.sockets[0], 2000); // 1 failure -> backoff retry
    await fail(w.sockets[1], 3000); // 2 failures -> backoff retry
    check("two dead handshakes have not asked the host yet",
      w.nativeCalls.length === 0 && w.sockets.length === 3, { native: w.nativeCalls, n: w.sockets.length });
    w.sockets[2].readyState = 3;
    w.sockets[2].onclose();
    await settle();
    check("the third dead handshake asks the native host for a fresh hub",
      w.nativeCalls.length === 1 && deepEqual(w.port.posted, [{ type: "hub" }]),
      { native: w.nativeCalls, posted: w.port.posted });
    w.host.respond(hubReply(7900, "rotated"));
    await settle();
    check("the fresh port + key are stored and dialled",
      deepEqual(w.storage.hub, { origin: "http://127.0.0.1:7900", key: "rotated", mode: "native" })
      && w.sockets.length === 4
      && w.sockets[3].url === "ws://127.0.0.1:7900/api/hub"
      && deepEqual(w.sockets[3].protocols, ["ogcode-key-rotated"]),
      { storage: w.storage, sockets: w.sockets.map((s) => s.url) });
    check("the refused hub's config was replaced, not kept",
      w.storage.hub.key !== HUB.key, w.storage.hub);
  }

  // ------------------------------------------------------------------ 6 ---
  // Re-pair: clear the stored hub (grants survive) and ask the host again.
  {
    const w = makeWorld({ hub: HUB, grants: { srvA: [3] } });
    await settle();
    w.context.repairHub();
    await settle();
    check("re-pair clears the stored hub and writes a null placeholder",
      w.storage.hub === null || w.storage.hub === undefined, w.storage.hub);
    check("re-pair asks the native host for the hub",
      w.nativeCalls.length === 1 && deepEqual(w.port.posted, [{ type: "hub" }]), w.port.posted);
    w.host.respond(hubReply(7800, "fresh-key"));
    await settle();
    check("re-pair stores the fresh hub and dials it",
      deepEqual(w.storage.hub, { origin: "http://127.0.0.1:7800", key: "fresh-key", mode: "native" })
      && w.sockets[w.sockets.length - 1].url === "ws://127.0.0.1:7800/api/hub"
      && deepEqual(w.sockets[w.sockets.length - 1].protocols, ["ogcode-key-fresh-key"]),
      { storage: w.storage, sockets: w.sockets.map((s) => s.url) });
    check("re-pair leaves the project grants alone", deepEqual(w.storage.grants, { srvA: [3] }), w.storage.grants);
  }

  // ------------------------------------------------------------------ 7 ---
  // hub_state: the server map reaches the panel, and every connected server is
  // greeted with its OWN inventory and grant set.
  {
    const w = makeWorld({ hub: HUB, grants: { srvA: [1], srvB: [2] } });
    w.tabs = [
      { id: 1, url: "https://a.example/", title: "A" },
      { id: 2, url: "https://b.example/", title: "B" },
      { id: 3, url: "https://secret.example/", title: "Secret" },
    ];
    await settle();
    const sock = w.sockets[0];
    sock.readyState = 1;
    sock.onopen();
    await settle();
    sock.receive({
      type: "hub_state", protocol: 2, version: "9.9.9", port: 7800,
      servers: [
        { server: "srvA", project: "alpha", dir: "/work/alpha", port: 9595, status: "connected", version: "", tabs: [] },
        { server: "srvB", project: "beta", dir: "/work/beta", port: 9596, status: "stopped", version: "", tabs: [] },
        { server: "srvC", project: "gamma", dir: "/work/gamma", port: 9597, status: "connected", version: "2.0.0", tabs: [] },
      ],
    });
    await settle();

    const serversMsg = w.statusMessages.filter((m) => m.type === "servers").pop();
    check("hub_state is broadcast to the panel (3 projects)",
      serversMsg && serversMsg.servers.length === 3
      && serversMsg.servers.some((s) => s.project === "alpha" && s.dir === "/work/alpha" && s.status === "connected")
      && serversMsg.servers.some((s) => s.project === "beta" && s.status === "stopped"),
      serversMsg);

    const hellos = sock.frames().filter((f) => f.type === "hello");
    check("one hello per CONNECTED server, none for the stopped one",
      hellos.length === 2 && hellos.map((h) => h.server).sort().join(",") === "srvA,srvC",
      hellos.map((h) => h.server));
    const ha = hellos.find((h) => h.server === "srvA");
    check("hello keeps the v1 body, the extension version and the server tag",
      ha && ha.protocol === 1 && ha.version === MANIFEST_VERSION && ha.server === "srvA"
      && Array.isArray(ha.ops), ha);
    check("srvA's hello exposes only srvA's granted tab url/title",
      ha && deepEqual(ha.tabs, [
        { id: 1, granted: true, url: "https://a.example/", title: "A" },
        { id: 2, granted: false },
        { id: 3, granted: false },
      ]), ha && ha.tabs);
    const hc = hellos.find((h) => h.server === "srvC");
    check("srvC's hello carries no granted tab and no url/title at all",
      hc && hc.tabs.every((t) => t.granted === false && t.url === undefined && t.title === undefined),
      hc && hc.tabs);

    // A new server connecting later is greeted on the same socket.
    sock.sent.length = 0;
    sock.receive({
      type: "hub_state", protocol: 2, version: "9.9.9", port: 7800,
      servers: [
        { server: "srvA", project: "alpha", dir: "/work/alpha", port: 9595, status: "connected", version: "2.0.0", tabs: [] },
        { server: "srvB", project: "beta", dir: "/work/beta", port: 9596, status: "connected", version: "", tabs: [] },
      ],
    });
    await settle();
    const later = sock.frames().filter((f) => f.type === "hello");
    check("a project that flips to connected is greeted, an already-greeted one is not re-greeted",
      later.length === 1 && later[0].server === "srvB", later.map((f) => f.server));
  }

  // ------------------------------------------------------------------ 8 ---
  // Result tagging + the per-server grant gate on the wire: an op for srvB on
  // a tab granted only to srvA is refused, and the result carries srvB's tag
  // with the hub-rewritten id echoed verbatim.
  {
    const w = makeWorld({ hub: HUB, grants: { srvA: [7] } });
    w.tabs = [{ id: 7, url: "https://a.example/", title: "A" }];
    await settle();
    const sock = w.sockets[0];
    sock.readyState = 1;
    sock.onopen();
    await settle();
    sock.receive({
      type: "hub_state", protocol: 2, version: "9.9.9", port: 7800,
      servers: [
        { server: "srvA", project: "alpha", dir: "/w/a", port: 1, status: "connected", version: "", tabs: [] },
        { server: "srvB", project: "beta", dir: "/w/b", port: 2, status: "connected", version: "", tabs: [] },
      ],
    });
    await settle();
    sock.sent.length = 0;
    sock.receive({ type: "op", server: "srvB", id: "srvB/op_9", op: "snapshot", tab: 7, args: {} });
    await settle();
    const result = sock.frames().find((f) => f.type === "result");
    check("a tab granted to srvA is refused for srvB, tagged srvB, id echoed",
      result && result.server === "srvB" && result.id === "srvB/op_9" && result.ok === false
      && result.error === "tab 7 is not granted for takeover", result);
    check("the refusal is logged in the op log with the server tag",
      (w.storageSession.opLog || []).some((e) => e.server === "srvB" && e.ok === false), w.storageSession.opLog);
  }

  // ------------------------------------------------------------------ 9 ---
  // ping/pong on the outer socket: the extension pings every 15s and answers
  // the hub's ping.
  {
    const w = makeWorld({ hub: HUB });
    await settle();
    const sock = w.sockets[0];
    sock.readyState = 1;
    sock.onopen();
    await settle();
    sock.sent.length = 0;
    w.clock.advance(15000); // one heartbeat period
    w.context.tickHeartbeat();
    await settle();
    check("the extension pings the hub every 15s",
      deepEqual(sock.frames(), [{ type: "ping" }]), sock.frames());
    sock.sent.length = 0;
    sock.receive({ type: "ping" });
    await settle();
    check("the hub's ping is answered with a pong", deepEqual(sock.frames(), [{ type: "pong" }]), sock.frames());
    sock.sent.length = 0;
    sock.receive({ type: "pong" }); // the ping above was answered
    w.clock.advance(35000); // two missed pong deadlines
    w.context.tickHeartbeat();
    await settle();
    check("two missed pongs drop the socket instead of looking connected forever",
      sock.closed === true && sock.sent.length === 0, { closed: sock.closed, sent: sock.sent });
  }

  // ----------------------------------------------------------------- 10 ---
  // Migration: a v1 install (serverOrigin/pairToken/pairMode/grantedTabs) has
  // its keys removed, its flat grants dropped once, and starts through the hub.
  {
    const w = makeWorld({
      serverOrigin: "http://127.0.0.1:7801",
      pairToken: "old-token",
      pairMode: "manual",
      grantedTabs: [1, 2],
    });
    await settle();
    check("the v1 keys are removed once",
      deepEqual(w.storageRemoved, [["serverOrigin", "pairToken", "pairMode", "grantedTabs"]]),
      w.storageRemoved);
    check("the v1 keys are gone from storage",
      ["serverOrigin", "pairToken", "pairMode", "grantedTabs"].every((k) => w.storage[k] === undefined),
      w.storage);
    check("the unmappable v1 grants are dropped and storage v2 is written",
      deepEqual(w.storage.grants, {}) && w.storageSetCalls.some((c) => deepEqual(c, { grants: {} })),
      { grants: w.storage.grants, writes: w.storageSetCalls });
    check("the migrated install still connects through the hub (host asked)",
      w.nativeCalls.length === 1 && w.port.posted[0].type === "hub", w.port.posted);
    w.host.respond(hubReply(7800, "hub-key"));
    await settle();
    check("the migrated install dials /api/hub, never the old bridge",
      w.sockets.length === 1 && w.sockets[0].url === HUB_URL, w.sockets.map((s) => s.url));
  }

  // ------------------------------------------------------------ unit bits ---
  {
    const w = makeWorld({ hub: HUB });
    const url = w.context.buildHubUrl;
    check("buildHubUrl: http -> ws, /api/hub, and NO key in the query",
      url({ origin: "http://127.0.0.1:7800", key: "abc" }) === "ws://127.0.0.1:7800/api/hub");
    check("buildHubUrl: https -> wss and a path in the origin is dropped",
      url({ origin: "https://hub.example:8443/", key: "a b" }) === "wss://hub.example:8443/api/hub",
      url({ origin: "https://hub.example:8443/", key: "a b" }));
    check("buildHubUrl: junk is refused",
      url({ origin: "ftp://x", key: "k" }) === null && url({ origin: "http://127.0.0.1:1", key: "" }) === null);
    const valid = w.context.validHub;
    check("validHub: needs an http(s) origin and a non-empty key",
      valid({ origin: "http://127.0.0.1:7800", key: "k" }) !== null
      && valid({ origin: "ws://127.0.0.1:7800", key: "k" }) === null
      && valid({ origin: "http://127.0.0.1:7800" }) === null);
  }

  // ---------------------------------------------------- downloads boot ---
  {
    const w = makeWorld({ hub: HUB });
    await settle();
    check("downloads: tracking + interceptor listeners register at load (guarded)",
      w.downloads.listeners === 3, w.downloads.listeners);
    check("downloads: startup hides the downloads UI (setUiOptions enabled:false)",
      w.downloads.uiOptions.length === 1 && w.downloads.uiOptions[0].enabled === false,
      w.downloads.uiOptions);
    check("download op is advertised in hello ops",
      (() => { try { return vm.runInContext("Object.prototype.hasOwnProperty.call(OP_HANDLERS, 'download')", w.context) === true; } catch (e) { return false; } })(),
      "OP_HANDLERS lookup");
  }

  // ------------------------------------------------- protocol gate (D1) ---
  // A hub_state whose protocol is present, numeric and != 2 is refused
  // whole: status error naming both numbers, servers cleared, no greetings.
  // Absent or non-numeric protocol is tolerated (older hub).
  {
    const w = makeWorld({ hub: HUB });
    await settle();
    const sock = w.sockets[0];
    sock.readyState = 1;
    sock.onopen();
    await settle();
    const state = (protocol, server) => ({
      type: "hub_state", protocol: protocol, version: "9.9.9", port: 7800,
      servers: [{ server: server, project: "p-" + server, dir: "/w/" + server, port: 1, status: "connected", version: "", tabs: [] }],
    });
    sock.receive(state(2, "srvA"));
    await settle();
    check("protocol gate sanity: protocol 2 populates servers and greets",
      vm.runInContext("servers.size", w.context) === 1
      && sock.frames().filter((f) => f.type === "hello" && f.server === "srvA").length === 1);
    sock.sent.length = 0;
    sock.receive(state(99, "srvZ"));
    await settle();
    const errStatus = w.statusMessages.filter((m) => m.type === "state").pop();
    check("protocol 99: status error names both numbers (99, not 2)",
      errStatus.state === "error" && errStatus.detail.indexOf("99") !== -1 && errStatus.detail.indexOf("(protocol 2)") !== -1,
      errStatus);
    check("protocol 99: servers cleared (broadcast empty), srvZ never stored",
      vm.runInContext("servers.size", w.context) === 0
      && w.statusMessages.filter((m) => m.type === "servers").pop().servers.length === 0);
    check("protocol 99: no greetings sent",
      sock.frames().filter((f) => f.type === "hello").length === 0, sock.frames());
    sock.receive(state(undefined, "srvB"));
    await settle();
    check("absent protocol is tolerated: servers populate, srvB greeted",
      vm.runInContext("servers.size", w.context) === 1
      && sock.frames().filter((f) => f.type === "hello" && f.server === "srvB").length === 1);
    sock.receive(state("x", "srvC"));
    await settle();
    check("non-numeric protocol is tolerated: srvC greeted",
      sock.frames().filter((f) => f.type === "hello" && f.server === "srvC").length === 1);
    sock.receive(state("99", "srvD"));
    await settle();
    check("numeric-string protocol 99 is refused too (servers cleared, no hello)",
      vm.runInContext("servers.size", w.context) === 0
      && sock.frames().filter((f) => f.type === "hello" && f.server === "srvD").length === 0
      && w.statusMessages.filter((m) => m.type === "state").pop().state === "error",
      w.statusMessages.filter((m) => m.type === "state").pop());
  }

  // ------------------------------------------- grant re-check in lock (D3) -
  // A revoke landing while an op waits behind the tab lock cancels the
  // queued op: the inside-lock re-check fires before the handler runs.
  {
    const holdLock = (w) => vm.runInContext(
      "globalThis.__releaseLock = null; tabLocks.set(7, new Promise(function (r) { globalThis.__releaseLock = r; })); 'held'", w.context);
    const mk = async () => {
      const w = makeWorld({ hub: HUB, grants: { srvA: [7] } });
      w.tabs = [{ id: 7, url: "https://a.example/", title: "A" }];
      await settle();
      const sock = w.sockets[0];
      sock.readyState = 1;
      sock.onopen();
      await settle();
      return { w: w, sock: sock };
    };
    {
      const { w, sock } = await mk();
      holdLock(w);
      sock.receive({ type: "op", server: "srvA", id: "keep-1", op: "content", tab: 7, args: {} });
      await settle();
      vm.runInContext("globalThis.__releaseLock()", w.context);
      await settle();
      const result = sock.frames().find((f) => f.type === "result" && f.id === "keep-1");
      check("grant intact: the queued op runs when the lock frees",
        result && result.ok === true, result);
    }
    {
      const { w, sock } = await mk();
      holdLock(w);
      sock.receive({ type: "op", server: "srvA", id: "revoke-while-queued", op: "content", tab: 7, args: {} });
      await settle();
      w.context.setGrant("srvA", 7, false); // revoked while queued behind the lock
      vm.runInContext("globalThis.__releaseLock()", w.context);
      await settle();
      const result = sock.frames().find((f) => f.type === "result" && f.id === "revoke-while-queued");
      check("revoked while queued: the op is cancelled by the inside-lock re-check",
        result && result.ok === false && result.error.indexOf("not granted for takeover") !== -1, result);
    }
  }

  // ------------------------------------- download intercept scope (D4) ---
  // The armed interceptor carries its tab + server; revoking that server's
  // grants disarms it, revoking another server's does not.
  {
    const w = makeWorld({ hub: HUB, grants: { srvA: [7] } });
    await settle();
    vm.runInContext("armDownloadIntercept('https://e/f.bin', 'x.bin', { tabId: 7, server: 'srvA' })", w.context);
    check("armed interceptor carries the arming tabId + server",
      vm.runInContext("downloadInterceptArmed && downloadInterceptArmed.tabId", w.context) === 7
      && vm.runInContext("downloadInterceptArmed && downloadInterceptArmed.server", w.context) === "srvA");
    await w.context.revokeAllGrants("srvB");
    check("revoking srvB does not disarm srvA's interceptor",
      vm.runInContext("downloadInterceptArmed !== null", w.context) === true);
    await w.context.revokeAllGrants("srvA");
    check("revokeAllGrants(srvA) disarms srvA's interceptor",
      vm.runInContext("downloadInterceptArmed === null", w.context) === true);
    vm.runInContext("armDownloadIntercept('https://e/f.bin', 'x.bin', { tabId: 7, server: 'srvA' })", w.context);
    await w.context.revokeAllGrants();
    check("revoke-all disarms any armed interceptor",
      vm.runInContext("downloadInterceptArmed === null", w.context) === true);
  }

  console.log("\n" + (checks - failures) + "/" + checks + " checks passed" + (failures ? ", " + failures + " FAILED" : " — all green"));
  process.exit(failures ? 1 : 0);
}

main().catch((e) => { console.error("harness crashed:", e && e.stack || e); process.exit(1); });
