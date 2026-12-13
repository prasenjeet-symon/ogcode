#!/usr/bin/env node
// hub_wire.test.js — the REAL-hub wire harness (Stream D item 8).
//
// Vm-loads background.js with chrome stubs but the REAL global WebSocket,
// spawns `$OGCODE_BIN hub --port <free>` under a TEMP home, seeds the
// extension storage with the hub config from the hub's own hub.json, and
// pins the wire behavior against the live daemon:
//   - the extension connects (key presented as the ogcode-key- subprotocol,
//     hub answers hub_state protocol 2) and panel-state reaches connected;
//   - the hub's ping is answered with a pong (visible on the hub side as a
//     healthy /api/hub/health) — and the extension's own ping gets a pong;
//   - killing the hub flips the panel state to reconnecting.
//
// Skips gracefully (exit 0 with a note) when OGCODE_BIN is unset or the
// runtime has no global WebSocket: `node -p "typeof WebSocket"` is "undefined"
// on Node < 22, and CI without a built binary must stay green.
// Run: OGCODE_BIN=/path/to/ogcode node hub_wire.test.js
"use strict";

const childProcess = require("child_process");
const fs = require("fs");
const net = require("net");
const os = require("os");
const path = require("path");
const vm = require("vm");

// --- first check (spec item 8): does this runtime even have WebSocket? ---
const HAS_WS = typeof WebSocket === "function";
const BIN = process.env.OGCODE_BIN || "";
if (!HAS_WS || !BIN) {
  console.log("SKIP hub_wire: " +
    (!HAS_WS ? "no global WebSocket in this runtime (node " + process.version + "; need >= 22)" : "OGCODE_BIN unset") +
    " — wire checks not run");
  process.exit(0);
}

const SOURCE = fs.readFileSync(path.join(__dirname, "background.js"), "utf8");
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

function sleep(ms) { return new Promise((r) => setTimeout(r, ms)); }

function freePort() {
  return new Promise((resolve, reject) => {
    const srv = net.createServer();
    srv.once("error", reject);
    srv.listen(0, "127.0.0.1", () => {
      const port = srv.address().port;
      srv.close(() => resolve(port));
    });
  });
}

async function waitFor(label, pred, timeoutMs) {
  const t0 = Date.now();
  for (;;) {
    let v = null;
    try { v = await pred(); } catch (e) { v = null; }
    if (v) return v;
    if (Date.now() - t0 >= timeoutMs) throw new Error("timed out waiting for " + label);
    await sleep(50);
  }
}

// One isolated world: chrome stubs everywhere background.js touches at load
// (the documented trap — all three harness worlds stub the same surface),
// but the REAL WebSocket and the REAL timers.
function makeWorld(storage) {
  const world = {
    storage: Object.assign({}, storage || {}),
    storageSession: {},
    statusMessages: [],
    tabs: [{ id: 3, url: "https://wire.example/", title: "Wire", status: "complete" }],
    logs: [],
  };
  const chrome = {
    runtime: {
      lastError: undefined,
      getManifest() { return { version: MANIFEST_VERSION }; },
      onInstalled: { addListener() {} },
      onStartup: { addListener() {} },
      onMessage: { addListener(fn) { world.messageHandler = fn; } },
      sendMessage(msg) {
        world.statusMessages.push(msg);
        return Promise.resolve();
      },
      connectNative() {
        return {
          posted: [],
          onMessage: { addListener() {} },
          onDisconnect: { addListener() {} },
          postMessage() {},
          disconnect() {},
        };
      },
    },
    action: { setBadgeText() {}, setBadgeBackgroundColor() {} },
    sidePanel: { setPanelBehavior() {} },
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
        set(obj, cb) { Object.assign(world.storage, obj); if (typeof cb === "function") cb(); },
        remove(keys, cb) { for (const k of [].concat(keys)) delete world.storage[k]; if (typeof cb === "function") cb(); },
      },
      session: {
        get(keys, cb) {
          const out = {};
          for (const k of keys || []) out[k] = world.storageSession[k];
          cb(out);
        },
        set(obj, cb) { Object.assign(world.storageSession, obj); if (typeof cb === "function") cb(); },
        remove(keys, cb) { for (const k of [].concat(keys)) delete world.storageSession[k]; if (typeof cb === "function") cb(); },
      },
      onChanged: { addListener() {} },
    },
    tabs: {
      onCreated: { addListener() {} },
      onUpdated: { addListener() {}, removeListener() {} },
      onRemoved: { addListener() {} },
      onReplaced: { addListener() {} },
      query(q, cb) { cb(world.tabs.map((t) => Object.assign({}, t))); },
      get(tabId, cb) {
        const t = world.tabs.find((x) => x.id === tabId);
        cb(t ? Object.assign({}, t) : undefined);
      },
      create(props, cb) { cb(Object.assign({}, world.tabs[0])); },
      update(tabId, props, cb) { if (typeof cb === "function") cb(Object.assign({}, world.tabs[0])); },
      remove(tabId, cb) { if (typeof cb === "function") cb(); },
      reload(tabId, props, cb) { if (typeof props === "function") cb = props; if (typeof cb === "function") cb(); },
      goBack(tabId, cb) { if (typeof cb === "function") cb(); },
      goForward(tabId, cb) { if (typeof cb === "function") cb(); },
    },
    debugger: {
      onEvent: { addListener() {} },
      onDetach: { addListener() {} },
      attach(target, ver, cb) { if (typeof cb === "function") cb(); },
      detach(target, cb) { if (typeof cb === "function") cb(); },
      sendCommand(target, method, params, cb) { if (typeof cb === "function") cb({}); },
    },
    downloads: {
      onCreated: { addListener() {} },
      onChanged: { addListener() {} },
      onDeterminingFilename: { addListener() {} },
      setUiOptions(o, cb) { if (typeof cb === "function") cb(); },
      download(o, cb) { cb(1); },
      search(q, cb) { cb([]); },
      cancel(id, cb) { if (typeof cb === "function") cb(); },
    },
  };
  const sandbox = {
    chrome: chrome,
    WebSocket: WebSocket, // REAL (Node >= 22 global)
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
    __ogwebHuman: { scale: 0 },
  };
  world.context = vm.createContext(sandbox);
  vm.runInContext(SOURCE, world.context, { filename: "background.js" });
  return world;
}

function panelState(world) {
  return new Promise((resolve) => {
    world.messageHandler({ type: "panel-state" }, {}, (reply) => resolve(reply));
  });
}

async function main() {
  const home = fs.mkdtempSync(path.join(os.tmpdir(), "ogcode-hub-wire-"));
  const port = await freePort();
  const hubDir = path.join(home, ".ogcode");
  const hub = childProcess.spawn(BIN, ["hub", "--port", String(port), "--quiet"], {
    env: Object.assign({}, process.env, { HOME: home }),
    stdio: ["ignore", "pipe", "pipe"],
  });
  let hubLog = "";
  hub.stdout.on("data", (d) => { hubLog += String(d); });
  hub.stderr.on("data", (d) => { hubLog += String(d); });
  const cleanup = () => {
    try { hub.kill("SIGKILL"); } catch (e) { /* already gone */ }
    try { fs.rmSync(home, { recursive: true, force: true }); } catch (e) { /* best effort */ }
  };

  try {
    // The hub publishes hub.json {port, key, pid} once it is listening.
    const infoPath = path.join(hubDir, "hub.json");
    await waitFor("hub.json from the spawned hub", () => {
      if (!fs.existsSync(infoPath)) return null;
      try {
        const info = JSON.parse(fs.readFileSync(infoPath, "utf8"));
        return info && info.port && info.key ? info : null;
      } catch (e) { return null; }
    }, 15000);
    const info = JSON.parse(fs.readFileSync(infoPath, "utf8"));
    check("the spawned hub bound the requested port and wrote hub.json (port+key)",
      info.port === port && typeof info.key === "string" && info.key.length === 64, info);

    // Seed the extension storage with the hub config (origin + key), the
    // same shape the native host reply produces.
    const world = makeWorld({
      hub: { origin: "http://127.0.0.1:" + port, key: info.key, mode: "native" },
    });
    await sleep(150);

    // Connected: socket open, hub_state protocol 2 applied (no projects
    // registered, so the server list is empty but the port is recorded).
    const connected = await waitFor("panel-state connected", async () => {
      const ps = await panelState(world);
      return ps && ps.state === "connected" ? ps : null;
    }, 15000);
    check("panel-state reaches connected against the REAL hub",
      connected.state === "connected" && connected.hubPort === port, connected.state);
    check("hub_state protocol 2 was applied (hub port recorded, no protocol error)",
      vm.runInContext("hubPort", world.context) === port
      && !world.statusMessages.some((m) => m.type === "state" && m.state === "error"),
      world.statusMessages.filter((m) => m.state === "error"));

    // The extension's own ping gets a pong back from the hub (Stream C's
    // gate accepts the subprotocol; the frame loop answers ping). Force a
    // fresh round directly instead of waiting out the 15s heartbeat, and
    // retry the tick until lastPongAt visibly advances (ms-resolution safe).
    const t0 = vm.runInContext("lastPongAt", world.context);
    const t1 = await waitFor("pong round-trip", async () => {
      vm.runInContext("tickHeartbeat()", world.context);
      await sleep(120);
      const v = vm.runInContext("lastPongAt", world.context);
      return v > t0 ? v : null;
    }, 10000);
    check("a hub pong round-trip updates lastPongAt", t1 > t0, { before: t0, after: t1 });

    // The hub side agrees the extension is healthy.
    const healthRes = await fetch("http://127.0.0.1:" + port + "/api/hub/health");
    check("hub /api/hub/health is ok while the extension is attached", healthRes.ok === true, healthRes.status);

    // Kill the hub: the socket drops and the panel flips to reconnecting.
    hub.kill("SIGTERM");
    const reconnecting = await waitFor("panel-state reconnecting after hub kill", async () => {
      const ps = await panelState(world);
      return ps && ps.state === "reconnecting" ? ps : null;
    }, 15000);
    check("killing the hub flips panel-state to reconnecting",
      reconnecting.state === "reconnecting", reconnecting && reconnecting.state);
  } catch (e) {
    check("hub_wire scenario completed without a harness error", false,
      String((e && e.stack) || e) + "\n--- hub output ---\n" + hubLog.slice(-2000));
  } finally {
    cleanup();
  }

  console.log("\n" + (checks - failures) + "/" + checks + " checks passed" +
    (failures ? ", " + failures + " FAILED" : " — all green"));
  process.exit(failures ? 1 : 0);
}

main().catch((e) => { console.error("harness crashed:", e && e.stack || e); process.exit(1); });
