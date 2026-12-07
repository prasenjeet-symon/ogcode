import { onCleanup } from 'solid-js';

export interface SSEEvent {
  type: string;
  // Monotonic per-connection sequence stamped by the bus on every event (absent
  // on control frames like server.connected/heartbeat). A gap means the server
  // dropped events to a full buffer and the client should resync.
  seq?: number;
  properties?: any;
}

// The wait before opening a replacement stream, doubling while each one is
// turned away too, up to the cap, and jittered so every tab (and every client)
// that lost the same server does not come back in the same instant. The browser's
// own reconnect, driven by the server's `retry:` field, is a fixed interval with
// no growth, so an outage kept every tab knocking five times a second.
const RETRY_BASE_MS = 500;
const RETRY_MAX_MS = 15_000;
// A stream that stayed up this long was healthy; its end starts a new outage
// from the shortest wait rather than continuing the last one.
const STABLE_MS = 10_000;

// The server writes a heartbeat every 5 s (handleEvent in event_routes.go), so
// an open stream that stays silent this long is dead without the browser
// having been told — a laptop that slept, a proxy that kept its side open
// after the server went away — and is replaced. Four missed heartbeats, so a
// slow frame or a busy tab never trips it.
const SILENCE_LIMIT_MS = 20_000;
const SILENCE_CHECK_MS = 5000;

export function createSSE(url: string, onEvent: (event: SSEEvent) => void, onDrop?: () => void) {
  const BASE_URL = import.meta.env.VITE_API_URL || '';
  let es: EventSource | undefined;
  let retryTimer: ReturnType<typeof setTimeout> | undefined;
  let retryDelay = RETRY_BASE_MS;
  let openedAt = 0;
  let disposed = false;
  // When the open stream last delivered anything. Wall-clock time on purpose:
  // it keeps counting while the machine sleeps, which is when streams die.
  let lastHeard = Date.now();

  const open = () => {
    retryTimer = undefined;
    if (disposed) return;
    const source = new EventSource(`${BASE_URL}/api${url}`);
    es = source;

    source.onmessage = (e) => {
      lastHeard = Date.now();
      try {
        const event = JSON.parse(e.data) as SSEEvent;
        onEvent(event);
      } catch (_err) {
        if (e.data && e.data.trim()) {
          console.warn('SSE: failed to parse event data:', e.data.slice(0, 200));
        }
      }
    };

    // Connected: a later give-up starts again from the shortest wait.
    source.onopen = () => {
      lastHeard = Date.now();
      openedAt = Date.now();
    };

    // Every error ends this source and schedules its replacement ourselves, so
    // the wait grows and is jittered; left to the browser it would redial at the
    // server's fixed `retry:` interval forever. The caller is told the stream
    // dropped, both to show it and to tell the reconnect that follows from the
    // first connection.
    source.onerror = () => {
      if (source !== es) return;
      onDrop?.();
      source.close();
      if (disposed || retryTimer) return;
      if (openedAt && Date.now() - openedAt >= STABLE_MS) retryDelay = RETRY_BASE_MS;
      openedAt = 0;
      const wait = retryDelay * (0.5 + Math.random() * 0.5);
      retryDelay = Math.min(retryDelay * 2, RETRY_MAX_MS);
      retryTimer = setTimeout(open, wait);
    };
  };

  open();

  // Replace an open stream that has gone silent. Closing it fires no error, so
  // the drop is reported here; the new stream's server.connected reports the
  // reconnect as usual. A stream the browser is still reconnecting is left to
  // it.
  const watchdog = setInterval(() => {
    if (!es || es.readyState !== EventSource.OPEN) return;
    if (Date.now() - lastHeard < SILENCE_LIMIT_MS) return;
    es.close();
    onDrop?.();
    open();
  }, SILENCE_CHECK_MS);

  // Only close when the component tree is torn down (app exit / hot-reload).
  onCleanup(() => {
    disposed = true;
    clearInterval(watchdog);
    if (retryTimer) clearTimeout(retryTimer);
    es?.close();
  });
}
