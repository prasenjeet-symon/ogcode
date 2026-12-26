// Bridge to the ogcode desktop shell's embedded browser (desktop/preload.js).
// The Electron preload exposes window.ogcodeDesktop.browser with a real native
// WebContentsView per tab; in a plain browser tab the bridge is absent and the
// Browser panel shows the "open the desktop app" hint instead.

export interface DesktopBrowserTab {
  id: string;
  url: string;
  title: string;
}

export interface DesktopBrowserState {
  sessionId: string;
  tabs: DesktopBrowserTab[];
  activeTab: string;
  url: string;
  title: string;
  loading: boolean;
  error: string;
}

export interface DesktopBounds {
  x: number;
  y: number;
  width: number;
  height: number;
}

export interface DesktopBrowser {
  attach(sessionId: string): Promise<DesktopBrowserState>;
  detach(sessionId: string): Promise<void>;
  setBounds(bounds: DesktopBounds): Promise<void>;
  navigate(url: string): Promise<DesktopBrowserState>;
  newTab(url?: string): Promise<DesktopBrowserState>;
  selectTab(id: string): Promise<DesktopBrowserState>;
  closeTab(id: string): Promise<DesktopBrowserState>;
  back(): Promise<DesktopBrowserState>;
  forward(): Promise<DesktopBrowserState>;
  reload(): Promise<DesktopBrowserState>;
  getState(sessionId: string): Promise<DesktopBrowserState>;
  onState(cb: (state: DesktopBrowserState) => void): () => void;
  onFocusAddress(cb: () => void): () => void;
}

declare global {
  interface Window {
    ogcodeDesktop?: { browser?: DesktopBrowser };
  }
}

export function desktopBrowser(): DesktopBrowser | undefined {
  return typeof window === 'undefined' ? undefined : window.ogcodeDesktop?.browser;
}

const SEARCH_URL = 'https://www.google.com/search?q=';

// normalizeOmnibox turns what the user typed into a URL: trim; localhost[:port],
// 127.* and [::1] get http://; a value with a scheme is kept as-is; whitespace
// or no dot becomes a Google search; anything else gets https://.
export function normalizeOmnibox(raw: string): string {
  const url = raw.trim();
  if (!url) return '';
  // Checked before the scheme test: "localhost:3000" looks like a scheme.
  if (/^localhost(:\d+)?([/?#]|$)/i.test(url) || /^127\./.test(url) || /^\[::1\](:\d+)?([/?#]|$)/i.test(url)) {
    return `http://${url}`;
  }
  if (/^[a-z][a-z0-9+.-]*:/i.test(url)) return url;
  if (/\s/.test(url) || !url.includes('.')) return `${SEARCH_URL}${encodeURIComponent(url)}`;
  return `https://${url}`;
}
