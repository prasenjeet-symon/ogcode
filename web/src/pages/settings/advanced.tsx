import { Show, createEffect, createSignal, onMount } from 'solid-js';
import { useServer } from '../../context/server';
import { useDocIndex } from '../../context/docindex';
import { getProxyConfig, setProxyConfig } from '../../api/client';
import {
  Group,
  Row,
  Switch,
  Value,
  StatusChip,
  Spinner,
  CopyButton,
  TextField,
  matches,
  useShell,
} from './ui';
import type { Hide } from './model-pref';
import { CatalogueGroup } from './catalogue';

// ---------------------------------------------------------------------------
// Advanced — the install-level knobs: which workspace this is, what ogcode
// may index, how outbound traffic leaves, and the shared model catalogue.
// Split out of the old General page so the everyday appearance choices and
// the machine plumbing stop sharing one scroll.
// ---------------------------------------------------------------------------

const ICONS = {
  workspace: 'M2.25 12.75V12A2.25 2.25 0 014.5 9.75h15A2.25 2.25 0 0121.75 12v.75m-8.69-6.44l-2.12-2.12a1.5 1.5 0 00-1.061-.44H4.5A2.25 2.25 0 002.25 6v12a2.25 2.25 0 002.25 2.25h15A2.25 2.25 0 0021.75 18V9a2.25 2.25 0 00-2.25-2.25h-5.379a1.5 1.5 0 01-1.06-.44z',
  index: 'M21 21l-5.197-5.197m0 0A7.5 7.5 0 105.196 5.196a7.5 7.5 0 0010.607 10.607z',
  provider: 'M7.5 21L3 16.5m0 0L7.5 12M3 16.5h13.5m0-13.5L21 7.5m0 0L16.5 12M21 7.5H7.5',
};

const PROXY_KEYWORDS = [
  'Proxy',
  'Outbound proxy',
  'HTTP proxy',
  'HTTPS proxy',
  'SOCKS5 proxy',
  'ALL_PROXY',
  'region',
  'country',
  'tunnel',
  'privoxy',
  'ssh',
  'only these hosts',
  'only proxy',
];

/** Absolute paths are long and their tail is the informative half. */
function shortPath(dir: string): string {
  if (!dir) return '—';
  const home = dir.match(/^\/(Users|home)\/[^/]+/);
  return home ? `~${dir.slice(home[0].length)}` : dir;
}

export default function AdvancedSettings() {
  const server = useServer();
  const shell = useShell();
  const docIndex = useDocIndex();

  createEffect(() => shell.report({ noun: 'settings' }));

  /** A row shows when the query appears anywhere a reader would look for it. */
  const hide: Hide = (...text) => !matches(shell.query(), ...text);

  return (
    <>
      <Group id="workspace" title="Workspace" icon={ICONS.workspace}>
        <Row
          label="Directory"
          helper="Sessions, themes and indexes are scoped to this folder."
          hidden={hide('Directory', 'folder workspace path')}
        >
          <span class="min-w-0 max-w-[11rem] sm:max-w-none"><Value>{shortPath(server.directory())}</Value></span>
          <Show when={server.directory()}>
            <CopyButton text={server.directory()!} label="" />
          </Show>
        </Row>
        <Row label="Git branch" hidden={hide('Git branch', 'repository vcs')}>
          <Show when={server.branch()} fallback={<Value mono={false} tone="muted">Not a git repository</Value>}>
            <Value>{server.branch()}</Value>
          </Show>
        </Row>
        <Row label="Server" helper="This window's link to the ogcode process." hidden={hide('Server connection status')}>
          <Show when={server.connected()} fallback={<StatusChip tone="danger">Disconnected</StatusChip>}>
            <StatusChip tone="ok">Connected</StatusChip>
          </Show>
        </Row>
      </Group>

      <Group id="index" title="Source" icon={ICONS.index}>
        <Row
          label="Index large projects automatically"
          helper={`Projects with more than ${docIndex.consent()?.limit ?? 500} files wait for your say-so before ogcode indexes them automatically. The manual index button always runs.`}
          hidden={hide('Index large projects automatically', 'source index automatic', 'project index automatic', 'consent index')}
        >
          <Switch
            checked={docIndex.consent()?.allowed ?? false}
            onChange={(v) => docIndex.setConsent(v)}
            disabled={docIndex.consent()?.autoIndexEnabled === false}
            label="Index large projects automatically"
          />
        </Row>
      </Group>

      <ProxyGroup hide={hide} />

      <CatalogueGroup hide={hide} />
    </>
  );
}

/** Everything ogcode sends — model providers, the OGX/OpenCode gateways,
 *  web search — leaves through one resolver (internal/proxy). This row is
 *  that resolver's stored setting: one URL covers every scheme, a local
 *  tunnel does the rest, and the running process reroutes on save. The
 *  environment (HTTP_PROXY/HTTPS_PROXY/ALL_PROXY) still wins when set,
 *  and loopback is never proxied either way. */
function ProxyGroup(props: { hide: Hide }) {
  const [all, setAll] = createSignal('');
  const [noProxy, setNoProxy] = createSignal('');
  const [onlyProxy, setOnlyProxy] = createSignal('');
  const [savedAll, setSavedAll] = createSignal('');
  const [savedNoProxy, setSavedNoProxy] = createSignal('');
  const [savedOnlyProxy, setSavedOnlyProxy] = createSignal('');
  const [envSet, setEnvSet] = createSignal(false);
  const [saving, setSaving] = createSignal(false);
  const [error, setError] = createSignal<string | null>(null);

  const apply = (state: { all: string; noProxy: string; onlyProxy?: string; envSet: boolean }) => {
    setSavedAll(state.all);
    setAll(state.all);
    setSavedNoProxy(state.noProxy);
    setNoProxy(state.noProxy);
    setSavedOnlyProxy(state.onlyProxy ?? '');
    setOnlyProxy(state.onlyProxy ?? '');
    setEnvSet(state.envSet);
  };

  onMount(() => {
    getProxyConfig()
      .then(apply)
      .catch(() => {
        // Leave the fields empty on a failed initial load.
      });
  });

  const save = async () => {
    if (saving()) return;
    const nextAll = all().trim();
    const nextNoProxy = noProxy().trim();
    const nextOnlyProxy = onlyProxy().trim();
    if (nextAll === savedAll() && nextNoProxy === savedNoProxy() && nextOnlyProxy === savedOnlyProxy()) return;
    setSaving(true);
    setError(null);
    try {
      const state = await setProxyConfig({
        http: '',
        https: '',
        all: nextAll,
        noProxy: nextNoProxy,
        onlyProxy: nextOnlyProxy,
      });
      apply(state);
    } catch (e: any) {
      setAll(savedAll());
      setNoProxy(savedNoProxy());
      setOnlyProxy(savedOnlyProxy());
      setError(e?.message || 'Failed to save proxy settings');
    } finally {
      setSaving(false);
    }
  };

  return (
    <Group id="proxy" title="Proxy" icon={ICONS.provider}>
      <Row
        stackOnMobile
        label="Route everything through a proxy"
        helper="One proxy for every provider, gateway and search request — for example socks5://127.0.0.1:1089 (ssh -D) or http://127.0.0.1:8118 (privoxy). Leave empty to connect directly. Applies immediately, no restart."
        hidden={props.hide(...PROXY_KEYWORDS)}
      >
        <div class="flex items-center gap-2 min-w-0 max-sm:w-full">
          <Show when={saving()}>
            <Spinner class="w-4 h-4 text-[color:var(--text-muted)]" />
          </Show>
          <TextField
            grow
            value={all()}
            onInput={setAll}
            onEnter={save}
            onBlur={save}
            disabled={saving()}
            ariaLabel="Proxy URL"
            placeholder="socks5://127.0.0.1:1089"
          />
        </div>
        <Show when={envSet()}>
          <p class="mt-2 text-meta text-[color:var(--text-muted)]">
            The environment (<span class="font-mono">HTTP_PROXY</span> /{' '}
            <span class="font-mono">HTTPS_PROXY</span> / <span class="font-mono">ALL_PROXY</span>) overrides
            this setting while it is set.
          </p>
        </Show>
        <Show when={error()}>
          <p class="mt-2 text-meta" style={{ color: 'var(--danger)' }}>{error()}</p>
        </Show>
      </Row>
      <Row
        stackOnMobile
        label="Never proxy these hosts"
        helper="Comma-separated hosts that always connect directly. Loopback (localhost, 127.*) is always direct; add a local model or internal host here."
        hidden={props.hide(...PROXY_KEYWORDS)}
      >
        <div class="flex items-center gap-2 min-w-0 max-sm:w-full">
          <TextField
            grow
            value={noProxy()}
            onInput={setNoProxy}
            onEnter={save}
            onBlur={save}
            disabled={saving()}
            ariaLabel="Hosts that bypass the proxy"
            placeholder="localhost, ollama.local"
          />
        </div>
      </Row>
      <Row
        stackOnMobile
        label="Proxy only these hosts"
        helper="Leave empty to proxy everything above. Otherwise only these hosts use the proxy and everything else connects directly — for example opencode.ai, to tunnel just the opencode-go lane. Loopback stays direct either way; an HTTP_PROXY / HTTPS_PROXY / ALL_PROXY variable in the environment still routes everything."
        hidden={props.hide(...PROXY_KEYWORDS)}
      >
        <div class="flex items-center gap-2 min-w-0 max-sm:w-full">
          <TextField
            grow
            value={onlyProxy()}
            onInput={setOnlyProxy}
            onEnter={save}
            onBlur={save}
            disabled={saving()}
            ariaLabel="Hosts to proxy"
            placeholder="opencode.ai"
          />
        </div>
      </Row>
    </Group>
  );
}
