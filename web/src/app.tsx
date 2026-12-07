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
import DocIndexPage from './pages/docindex';
import DevicePage from './pages/device';
import AgentsPage from './pages/agents';
import PreviewPage from './pages/preview';
import SettingsLayout from './pages/settings/layout';
import GeneralSettings from './pages/settings/general';
import ModelsSettings from './pages/settings/models';
import SearchSettings from './pages/settings/search';
import VoiceSettings from './pages/settings/voice';
import UsageSettings from './pages/settings/usage';
import SkillsSettings from './pages/settings/skills';
import MCPSettings from './pages/settings/mcp';
import AboutSettings from './pages/settings/about';
import Onboarding from './pages/onboarding';
import NotFound from './pages/not-found';

export default function App() {
  const notesOn = () => useServer().notesEnabled();
  const deviceOn = () => useServer().devicePanelEnabled();
  return (
    <Router root={AppWrapper}>
      <Route path="/onboarding" component={Onboarding} />
      <Route path="/" component={Home} />
      <Route path="/session/:id" component={Chat} />
      {/* Notes routes exist only while the notes flag is on; otherwise the
          wildcard below renders the 404 page for these paths. */}
      <Show when={notesOn()}>
        <Route path="/notes" component={NotesPage} />
        <Route path="/notes/:id" component={NoteDetailPage} />
      </Show>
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
      <Route path="/skills" component={() => <Navigate href="/settings/skills" />} />
      <Route path="/settings" component={SettingsLayout}>
        <Route path="/" component={GeneralSettings} />
        <Route path="/models" component={ModelsSettings} />
        <Route path="/voice" component={VoiceSettings} />
        <Route path="/search" component={SearchSettings} />
        <Route path="/usage" component={UsageSettings} />
        <Route path="/skills" component={SkillsSettings} />
        <Route path="/mcp" component={MCPSettings} />
        <Route path="/about" component={AboutSettings} />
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
                        <div class="flex h-dvh bg-[color:var(--bg-base)] text-zinc-100 antialiased">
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