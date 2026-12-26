'use strict';

// ogcode desktop shell — preload for the main UI window.
// Exposes window.ogcodeDesktop.browser over contextBridge; no Node APIs leak
// into the page. Contract: .ogcode/specs/desktop-shell.md.

const { contextBridge, ipcRenderer } = require('electron');

const IPC_BROWSER_CHANNEL = 'ogdesktop:browser';
const EVENT_BROWSER_STATE = 'ogdesktop:browser-state';
const EVENT_FOCUS_ADDRESS = 'ogdesktop:focus-address';

function call(method, payload) {
  return ipcRenderer.invoke(IPC_BROWSER_CHANNEL, method, payload);
}

function subscribe(channel, callback) {
  if (typeof callback !== 'function') return () => {};
  const listener = (_event, ...args) => callback(...args);
  ipcRenderer.on(channel, listener);
  return () => {
    ipcRenderer.removeListener(channel, listener);
  };
}

contextBridge.exposeInMainWorld('ogcodeDesktop', {
  browser: {
    attach(sessionId) {
      return call('attach', { sessionId });
    },
    detach(sessionId) {
      return call('detach', { sessionId });
    },
    setBounds(rect) {
      const box = rect && typeof rect === 'object' ? rect : {};
      return call('setBounds', {
        x: box.x,
        y: box.y,
        width: box.width,
        height: box.height,
      });
    },
    navigate(url) {
      return call('navigate', { url });
    },
    newTab(url) {
      return call('newTab', url === undefined ? {} : { url });
    },
    selectTab(id) {
      return call('selectTab', { id });
    },
    closeTab(id) {
      return call('closeTab', { id });
    },
    back() {
      return call('back');
    },
    forward() {
      return call('forward');
    },
    reload() {
      return call('reload');
    },
    getState(sessionId) {
      return call('getState', { sessionId });
    },
    onState(callback) {
      return subscribe(EVENT_BROWSER_STATE, callback);
    },
    onFocusAddress(callback) {
      return subscribe(EVENT_FOCUS_ADDRESS, () => callback());
    },
  },
});
