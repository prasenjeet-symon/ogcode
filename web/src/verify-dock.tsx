import { render } from 'solid-js/web';
import SubagentIndicator from './components/subagent-indicator';
import './styles/index.css';

function Harness() {
  return (
    <div class="flex h-dvh w-full">
      <main class="relative flex-1 flex flex-col min-w-0 bg-background">
        <header class="h-11 shrink-0 border-b border-[color:var(--border-subtle)] flex items-center px-3.5 gap-2">
          <h1 class="text-ui font-medium truncate">PostHog usage audit</h1>
        </header>
        <div class="flex-1 min-h-0 overflow-hidden px-8 py-6 text-meta text-[color:var(--text-muted)]">
          transcript area
        </div>
        <div class="relative">
          <SubagentIndicator />
          <div class="shrink-0 bg-gradient-to-t from-background via-background to-transparent pt-3">
            <div class="px-4 md:px-8 pb-3">
              <div class="composer rounded-[13px] border bg-card h-24 px-4 py-3 text-meta text-[color:var(--text-muted)]">
                composer
              </div>
            </div>
          </div>
        </div>
      </main>
    </div>
  );
}

render(() => <Harness />, document.getElementById('root')!);
