import { For, Show, createSignal } from 'solid-js';
import { useShell } from './ui';
import SkillsSettings from './skills';
import MCPSettings from './mcp';

// ---------------------------------------------------------------------------
// Capabilities — what the agent can reach for: skills (instructions it can
// load) and MCP servers (tools it can call). They were two separate nav rows
// answering the same question; one screen with a tab strip keeps both whole
// without splitting the question in two.
// ---------------------------------------------------------------------------

type Tab = 'skills' | 'mcp';

const TABS: { id: Tab; label: string }[] = [
  { id: 'skills', label: 'Skills' },
  { id: 'mcp', label: 'MCP Servers' },
];

export default function CapabilitiesSettings() {
  const shell = useShell();
  const [tab, setTab] = createSignal<Tab>('skills');
  // Each tab's own page reports the noun its search box uses; the placeholder
  // starts as skills before the first child's effect runs.
  void shell;

  return (
    <>
      <div class="sticky top-0 z-10 -mx-3 sm:-mx-6 px-3 sm:px-6 pt-1 pb-3 bg-background">
        <div
          role="tablist"
          aria-label="Capabilities"
          class="flex gap-1 overflow-x-auto hide-scrollbar border-b border-[color:var(--border-subtle)]"
        >
          <For each={TABS}>
            {(t) => {
              const on = () => t.id === tab();
              return (
                <button
                  type="button"
                  role="tab"
                  aria-selected={on() ? 'true' : 'false'}
                  onClick={() => setTab(t.id)}
                  class={`relative flex items-center gap-1.5 h-8 pointer-coarse:h-10 px-2.5 rounded-md text-ui whitespace-nowrap shrink-0
                          transition-colors duration-150
                    ${
                      on()
                        ? 'text-foreground font-medium'
                        : 'text-muted-foreground hover:text-foreground hover:bg-accent-surface/50'
                    }`}
                >
                  <span
                    class={`w-1.5 h-1.5 rounded-full shrink-0 ${
                      on() ? 'bg-primary' : 'bg-[color:var(--border-strong)]'
                    }`}
                  />
                  {t.label}
                  <Show when={on()}>
                    {/* The accent underline rides the bottom border, the same
                        marker the Models provider strip uses. */}
                    <span class="absolute left-2 right-2 -bottom-px h-0.5 rounded-full bg-primary" />
                  </Show>
                </button>
              );
            }}
          </For>
        </div>
      </div>

      <Show when={tab() === 'skills'} fallback={<MCPSettings />}>
        <SkillsSettings />
      </Show>
    </>
  );
}
