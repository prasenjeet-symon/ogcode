import { Navigate, Route, Router, useNavigate, useLocation } from '@solidjs/router';
import { createEffect, onCleanup, Show } from 'solid-js';
import { closeDrawer } from './lib/mobile-drawer';
import { capturePageview } from './lib/posthog';
import { useServer } from './context/server';
import { OnboardingProvider, useOnboarding } from './context/onboarding';
import { SessionProvider } from './context/session';
import { NoteProvider } from './context/note';
import { DocIndexProvider } from './context/docindex';
import { NotificationProvider } from './context/notification';
import { DesktopNotificationProvider } from './context/desktop-notification';
import { ThemeProvider } from './context/theme';
import UpdateNotification from './components/update-notification';
import DesktopNotificationBanner from './components/desktop-notification-banner';
import ModelSwitchPopup from './components/model-switch-popup';
import SessionPalette from './components/session-palette';
import IndexConsentDialog from './components/index-consent-dialog';
import Home from './pages/home';
import Chat from './pages/session';
import NotesPage from './pages/notes';
import NoteDetailPage from './pages/note-detail';
import WikiPage from './pages/wiki';
import DocIndexPage from './pages/docindex';
import DevicePage from './pages/device';
import AgentsPage from './pages/agents';
import PreviewPage from './pages/preview';
import SettingsLayout from './pages/settings/layout';
import AppearanceSettings from './pages/settings/appearance';
import KeyboardSettings from './pages/settings/keyboard';
import AudioSettings from './pages/settings/audio';
import DefaultsSettings from './pages/settings/defaults';
import AdvancedSettings from './pages/settings/advanced';
import CapabilitiesSettings from './pages/settings/capabilities';
import ModelsSettings from './pages/settings/models';
import SearchSettings from './pages/settings/search';
import UsageSettings from './pages/settings/usage';
import AboutSettings from './pages/settings/about';
import Onboarding from './pages/onboarding';
import NotFound from './pages/not-found';

export default function App() {
  const deviceOn = () => useServer().devicePanelEnabled();
  return (
    <Router root={AppWrapper}>
      <Route path="/onboarding" component={Onboarding} />
      <Route path="/" component={Home} />
      <Route path="/session/:id" component={Chat} />
      <Route path="/notes" component={NotesPage} />
      <Route path="/notes/:id" component={NoteDetailPage} />
      <Route path="/wiki" component={WikiPage} />
      <Route path="/docindex" component={DocIndexPage} />
      {/* The device panel (scrcpy screen + input) is gated behind its flag;
          otherwise the wildcard renders the 404 page for /device. */}
      <Show when={deviceOn()}>
        <Route path="/device" component={DevicePage} />
      </Show>
      {/* The agent roster is public to the workspace — the drawer it replaces
          in the session header needed no gate, and neither does its page. */}
      <Route path="/agents" component={AgentsPage} />
      <Route path="/preview" component={PreviewPage} />
      {/* A legacy /preview/<port>/ link is a client-side navigation that lands
          here with the port in the path. The page normalizes it to
          /preview?port=<port>. */}
      <Route path="/preview/:port" component={PreviewPage} />
      {/* Skills moved under Settings, where the rest of "what this agent can
          reach for" lives. The old path still resolves so bookmarks and links
          from earlier sessions do not dead-end on the 404 page. */}
      <Route path="/skills" component={() => <Navigate href="/settings/capabilities" />} />
      <Route path="/settings" component={SettingsLayout}>
        <Route path="/" component={AppearanceSettings} />
        <Route path="/keyboard" component={KeyboardSettings} />
        <Route path="/audio" component={AudioSettings} />
        <Route path="/models" component={ModelsSettings} />
        <Route path="/defaults" component={DefaultsSettings} />
        <Route path="/capabilities" component={CapabilitiesSettings} />
        <Route path="/search" component={SearchSettings} />
        <Route path="/usage" component={UsageSettings} />
        <Route path="/advanced" component={AdvancedSettings} />
        <Route path="/about" component={AboutSettings} />
        {/* Pages that were folded into another screen keep resolving, so old
            bookmarks land on the screen that now holds their controls. */}
        <Route path="/voice" component={() => <Navigate href="/settings/audio" />} />
        <Route path="/skills" component={() => <Navigate href="/settings/capabilities" />} />
        <Route path="/mcp" component={() => <Navigate href="/settings/capabilities" />} />
      </Route>
      {/* Catch-all: without it the router matches nothing and renders a blank
          page, leaving no way back from a typo'd or stale URL. */}
      <Route path="*404" component={NotFound} />
    </Router>
  );
}

function AppWrapper(props: { children?: any }) {
  return (
    <OnboardingProvider>
        <ThemeProvider>
          <SessionProvider>
              <NoteProvider>
                  <DocIndexProvider>
                    <NotificationProvider>
                      <DesktopNotificationProvider>
                        <OnboardingGate />
                        {/* Close any open mobile drawer whenever the route
                            changes. Lives here — not in SidebarShell — because
                            every page renders its own shell: the shell that
                            saw the navigation unmounts mid-route, and the next
                            page's shell initializes lastPath AFTER the route
                            changed, so it would never see a "navigation".
                            AppWrapper mounts once and observes every change. */}
                        <DrawerNavCloser />
                        <PageviewTracker />
                        <div class="flex h-dvh bg-background text-zinc-100 antialiased">
                          {props.children}
                        </div>
                        <UpdateNotification />
                        <DesktopNotificationBanner />
                        <ModelSwitchPopup />
                        {/* ⌘K lives here, not in a page: the palette has to open
                            from every route, including the ones with no sidebar. */}
                        <SessionPalette />
                        <IndexConsentDialog />
                      </DesktopNotificationProvider>
                    </NotificationProvider>
                  </DocIndexProvider>
              </NoteProvider>
          </SessionProvider>
        </ThemeProvider>
      </OnboardingProvider>
  );
}

// OnboardingGate redirects first-run users (no provider configured) to the
// onboarding wizard. It renders nothing; it only runs the redirect effect.
function OnboardingGate() {
  const onboarding = useOnboarding();
  const navigate = useNavigate();
  const location = useLocation();
  createEffect(() => {
    if (!onboarding.loaded()) return;
    if (onboarding.dismissed()) return;
    if (onboarding.needsOnboarding() && location.pathname !== '/onboarding') {
      navigate('/onboarding', { replace: true });
    }
  });
  return null;
}

// Reports each client-side navigation to PostHog. PostHog captures the page a
// document load lands on itself; a router swap is invisible to it. The first
// run only records the current path, which the load already counted.
function PageviewTracker() {
  const location = useLocation();
  let lastPath = location.pathname;
  createEffect(() => {
    const p = location.pathname;
    if (p !== lastPath) capturePageview(p);
    lastPath = p;
  });
  return null;
}

// Closes the mobile navigation drawer on any route change. Rendered once in
// AppWrapper (inside the Router, so useLocation works) and never unmounts.
// Tracks the pathname across runs; on the very first run it just records the
// current path — there is nothing to close yet, and treating mount as
// navigation would close a drawer the user just opened.
function DrawerNavCloser() {
  const location = useLocation();
  let lastPath = location.pathname;
  createEffect(() => {
    const p = location.pathname;
    if (p !== lastPath) closeDrawer();
    lastPath = p;
  });
  onCleanup(() => { closeDrawer(); });
  return null;
}