import { render } from 'solid-js/web';
import PromptInput from './components/prompt-input';
import './styles/index.css';
import { __sessionId, __switchSession } from './verify/composer-history-session-mock';

// Harness for shell-style composer history: the REAL PromptInput over a
// mocked session (vite.history-verify.config.ts aliases the contexts). The
// checker drives real key presses over CDP and reads the textarea back.
function Harness() {
  return (
    <div class="flex h-dvh w-full">
      <main class="flex-1 flex flex-col min-w-0 justify-end bg-[color:var(--bg-base)]">
        <PromptInput />
      </main>
    </div>
  );
}

(window as unknown as Record<string, unknown>).__switchSession = __switchSession;
(window as unknown as Record<string, unknown>).__sessionId = __sessionId;

render(() => <Harness />, document.getElementById('root')!);
