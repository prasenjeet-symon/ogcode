import { For, Show, createEffect, createMemo, createSignal, onCleanup } from 'solid-js';
import type { MessageWithParts, Part, ToolPartData } from '../api/client';
import {
  AssistantMessage,
  TurnFooter,
  UserMessage,
  summarizeInput,
} from './message-item';
import FileDiff, { diffStat } from './file-diff';
import { editDiffTexts } from '../lib/edit-diff';

// A compact turn is one transcript row spanning a user message and every
// assistant message after it, up to the next user message. The tool calls fold
// into a single activity line; what stays visible is the plan, the final
// answer, the files the turn changed — and, at the very bottom, the same turn
// footer (latency, skills, MCP servers, copy) an ordinary answer carries.
//
// The plan is reconstructed from the turn's update_intent tool parts, which the
// append-only transcript persists, so scrolling back through history shows the
// to-do list each turn was working to. update_intent replaces the whole plan on
// every call; a step that disappears from a later revision was discarded, so it
// stays in place, struck through, instead of vanishing from the record.

type PlanStatus = 'pending' | 'active' | 'done' | 'dropped';

type PlanStep = {
  key: string;
  label: string;
  status: PlanStatus;
  /** True when the agent removed this step from a later revision of the plan. */
  superseded: boolean;
};

type ChangedFile = {
  path: string;
  adds: number;
  dels: number;
  oldText: string;
  newText: string;
  mode: 'create' | 'edit' | 'overwrite';
  omitted: boolean;
};

const normStatus = (raw: unknown): PlanStatus => {
  const v = String(raw ?? '').trim().toLowerCase();
  if (v === 'done' || v === 'complete' || v === 'completed' || v === 'finished' || v === 'closed' || v === 'resolved') return 'done';
  if (v === 'active' || v === 'in_progress' || v === 'in-progress' || v === 'inprogress' || v === 'started' || v === 'current' || v === 'working' || v === 'running') return 'active';
  if (v === 'dropped' || v === 'canceled' || v === 'cancelled' || v === 'skipped' || v === 'abandoned' || v === 'removed') return 'dropped';
  return 'pending';
};

const stepKey = (label: string) => label.toLowerCase().replace(/\s+/g, ' ').trim();

function toolData(part: Part): ToolPartData | null {
  const d = part.data as ToolPartData | undefined;
  return part.type === 'tool' && d && typeof d === 'object' ? d : null;
}

function partsOf(msgs: MessageWithParts[], tool: string): ToolPartData[] {
  const out: ToolPartData[] = [];
  for (const msg of msgs) {
    for (const part of msg.parts) {
      const d = toolData(part);
      if (d && d.tool === tool) out.push(d);
    }
  }
  return out;
}

// formatDuration renders a turn's span the way the tool rows do: whole seconds,
// rolling into minutes once it is long enough to be worth counting.
function formatDuration(ms: number): string {
  const sec = Math.max(0, ms) / 1000;
  if (sec < 60) return `${Math.floor(sec)}s`;
  const m = Math.floor(sec / 60);
  const s = Math.round(sec % 60);
  return `${m}m ${s < 10 ? '0' : ''}${s}s`;
}

function PlanGlyph(props: { status: PlanStatus }) {
  if (props.status === 'done') {
    return (
      <svg class="ct-glyph" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
        <path d="M5 12.5l4.2 4.2L19 6.8" />
      </svg>
    );
  }
  if (props.status === 'dropped') {
    return (
      <svg class="ct-glyph" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" aria-hidden="true">
        <path d="M6 12h12" />
      </svg>
    );
  }
  return (
    <svg class="ct-glyph" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" aria-hidden="true">
      <circle cx="12" cy="12" r="7" />
      <Show when={props.status === 'active'}>
        <circle class="ct-dot" cx="12" cy="12" r="3.2" fill="currentColor" stroke="none" />
      </Show>
    </svg>
  );
}

export default function CompactTurn(props: {
  /** Every message of the turn, in order. The first may be the user's prompt. */
  turn: MessageWithParts[];
  /** The loop is still working on this turn. */
  live: boolean;
}) {
  const user = () => (props.turn[0]?.info.role === 'user' ? props.turn[0] : null);
  const assistants = () => (user() ? props.turn.slice(1) : props.turn);
  const lastAssistant = () => assistants()[assistants().length - 1];

  // The plan, rebuilt revision by revision. A later update_intent is a full
  // replacement: matching labels keep their place and take the new status,
  // unseen ones are appended, and anything the new revision omitted is kept as
  // a struck-through record of what the agent discarded.
  const plan = createMemo<PlanStep[]>(() => {
    const out: PlanStep[] = [];
    const byKey = new Map<string, PlanStep>();
    for (const d of partsOf(assistants(), 'update_intent')) {
      const raw = (d.state?.input as any)?.steps;
      if (!Array.isArray(raw) || raw.length === 0) continue;
      const seen = new Set<string>();
      for (const s of raw) {
        const label = String(s?.step ?? '').trim();
        if (!label) continue;
        const key = stepKey(label);
        seen.add(key);
        const status = normStatus(s?.status);
        const existing = byKey.get(key);
        if (existing) {
          existing.status = status;
          existing.superseded = false;
        } else {
          const step: PlanStep = { key, label, status, superseded: false };
          byKey.set(key, step);
          out.push(step);
        }
      }
      for (const s of out) {
        if (!seen.has(s.key)) {
          s.superseded = true;
          if (s.status === 'active' || s.status === 'pending') s.status = 'dropped';
        }
      }
    }
    return out;
  });

  const doneCount = () => plan().filter((s) => s.status === 'done').length;

  // The single line that stands in for every tool call: the newest call that is
  // still in flight, or a plain "Thinking" while the model writes the next one.
  const activity = createMemo((): { verb: string; name: string; detail: string | null } => {
    if (!props.live) return { verb: 'Worked for', name: '', detail: null };
    const calls = assistants()
      .flatMap((m) => m.parts)
      .map(toolData)
      .filter((d): d is ToolPartData => !!d);
    const pending = calls.filter((d) => d.state?.status === 'running' || d.state?.status === 'pending');
    const tail = pending[pending.length - 1];
    if (!tail) return { verb: 'Thinking', name: '', detail: null };
    const preparing = tail.state?.status === 'pending' && pending.every((d) => d.state?.status === 'pending');
    return {
      verb: preparing ? 'Preparing' : 'Running',
      name: tail.state?.title || tail.tool || 'tool',
      detail: summarizeInput(tail.tool, tail.state?.input),
    };
  });

  // The clock: ticks while the turn runs, settles to the turn's own span once
  // its last part lands. Part timestamps are the persisted truth, so a turn
  // read back from history shows the same figure it showed while it ran.
  const [now, setNow] = createSignal(Date.now());
  createEffect(() => {
    if (!props.live) return;
    const id = setInterval(() => setNow(Date.now()), 1000);
    onCleanup(() => clearInterval(id));
  });
  const startedAt = () => user()?.info.createdAt ?? props.turn[0]?.info.createdAt ?? 0;
  const endedAt = () => {
    let end = 0;
    for (const msg of props.turn) {
      for (const part of msg.parts) {
        if (part.updatedAt > end) end = part.updatedAt;
      }
    }
    return end || startedAt();
  };
  const clock = () => formatDuration((props.live ? now() : endedAt()) - startedAt());

  // The files this turn wrote or edited, one row per path. A file changed more
  // than once shows the turn's net change: the first text it replaced and the
  // last text it left behind.
  const files = createMemo<ChangedFile[]>(() => {
    const byPath = new Map<string, ChangedFile>();
    for (const msg of assistants()) {
      for (const part of msg.parts) {
        const d = toolData(part);
        if (!d || (d.tool !== 'edit' && d.tool !== 'write')) continue;
        const input = (d.state?.input && typeof d.state.input === 'object' ? d.state.input : {}) as Record<string, any>;
        const path = String(input.path ?? input.file_path ?? '').trim();
        if (!path) continue;
        let oldText = '';
        let newText = '';
        let mode: ChangedFile['mode'] = 'edit';
        let omitted = false;
        if (d.tool === 'edit') {
          const texts = editDiffTexts(input);
          oldText = texts.oldText;
          newText = texts.newText;
        } else {
          const meta = d.state?.metadata || {};
          const created = !!meta.created;
          oldText = created ? '' : String(meta.oldContent ?? '');
          newText = String(input.content ?? '');
          mode = created ? 'create' : 'overwrite';
          omitted = !!meta.diffOmitted;
        }
        const stat = omitted ? { adds: 0, dels: 0 } : diffStat(oldText, newText);
        const prev = byPath.get(path);
        if (prev) {
          prev.adds += stat.adds;
          prev.dels += stat.dels;
          prev.newText = newText;
          prev.omitted = prev.omitted && omitted;
        } else {
          byPath.set(path, { path, adds: stat.adds, dels: stat.dels, oldText, newText, mode, omitted });
        }
      }
    }
    return [...byPath.values()];
  });
  const totalAdds = () => files().reduce((n, f) => n + f.adds, 0);
  const totalDels = () => files().reduce((n, f) => n + f.dels, 0);

  const [filesOpen, setFilesOpen] = createSignal(false);
  const [openPath, setOpenPath] = createSignal<string | null>(null);
  const baseName = (p: string) => p.split('/').pop() || p;

  // Assistant messages worth rendering in compact form: the ones carrying a
  // question the agent blocked on, a teammate pane, an image, an error or an
  // interruption. Prose rides only on the turn's final message, so interstitial
  // narration folds away with the tool calls.
  const rendered = createMemo(() => {
    const final = lastAssistant();
    return assistants().filter((msg) => {
      if (msg === final) return true;
      if (msg.info.error || msg.info.interrupted) return true;
      return msg.parts.some((part) => {
        if (part.type === 'image' || part.type === 'agent') return true;
        const d = toolData(part);
        return !!d && (d.tool === 'ask_user' || d.tool === 'teammate');
      });
    });
  });

  return (
    <div class="ct-turn group">
      <Show when={user()}>
        {(msg) => (
          <div class="ct-user">
            <UserMessage msg={msg()} />
          </div>
        )}
      </Show>

      <div class="ct-head">
        <div class="ct-activity">
          <Show
            when={props.live}
            fallback={
              <Show
                when={plan().length > 0 && plan().every((s) => s.status === 'done' || s.status === 'dropped')}
                fallback={<span class="ct-verb">{activity().verb}</span>}
              >
                <svg class="ct-check" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.4" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
                  <path d="M5 12.5l4.2 4.2L19 6.8" />
                </svg>
                <span class="ct-verb">Worked for</span>
              </Show>
            }
          >
            <span class="ct-pulse" aria-hidden="true" />
            <span class={props.live ? 'ct-verb sweep-text' : 'ct-verb'}>{activity().verb}</span>
            <Show when={activity().name}>
              <span class="ct-name">{activity().name}</span>
            </Show>
            <Show when={activity().detail}>
              <span class="ct-detail">{activity().detail}</span>
            </Show>
          </Show>
        </div>
        <span class="ct-clock" classList={{ 'is-live': props.live }}>{clock()}</span>
      </div>

      <Show when={plan().length > 0}>
        <ol class="ct-steps" aria-label="Turn plan">
          <For each={plan()}>
            {(s) => (
              <li class="ct-step" classList={{ [`is-${s.status}`]: true, 'is-superseded': s.superseded }}>
                <span class="ct-node"><PlanGlyph status={s.status} /></span>
                <span class="ct-label">{s.label}</span>
              </li>
            )}
          </For>
        </ol>
      </Show>

      <For each={rendered()}>
        {(msg) => (
          <AssistantMessage msg={msg} compact final={msg === lastAssistant()} />
        )}
      </For>

      <Show when={files().length > 0}>
        <div class="ct-files">
          <button
            type="button"
            class="ct-file-chip"
            aria-expanded={filesOpen()}
            onClick={() => setFilesOpen((v) => !v)}
          >
            <svg class="ct-ico" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
              <path d="M14 3v5h5M6 3h9l4 4v14H6z" />
            </svg>
            <span class="ct-fname">{files().length === 1 ? baseName(files()[0].path) : `${files().length} files`}</span>
            <span class="ct-adds">+{totalAdds()}</span>
            <span class="ct-dels">−{totalDels()}</span>
            <svg class="ct-chev" classList={{ 'is-open': filesOpen() }} viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.4" stroke-linecap="round" aria-hidden="true">
              <path d="M6 9l6 6 6-6" />
            </svg>
          </button>
          <span class="ct-file-note">
            {files().length} file{files().length === 1 ? '' : 's'} changed
          </span>
        </div>
        <Show when={filesOpen()}>
          <div class="ct-filelist">
            <For each={files()}>
              {(f) => (
                <div class="ct-file-row">
                  <button
                    type="button"
                    class="ct-file-toggle"
                    aria-expanded={openPath() === f.path}
                    onClick={() => setOpenPath((p) => (p === f.path ? null : f.path))}
                  >
                    <span class="ct-dot-add" aria-hidden="true" />
                    <span class="ct-fpath">{f.path}</span>
                    <span class="ct-adds">+{f.adds}</span>
                    <span class="ct-dels">−{f.dels}</span>
                    <svg class="ct-chev" classList={{ 'is-open': openPath() === f.path }} viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.4" stroke-linecap="round" aria-hidden="true">
                      <path d="M6 9l6 6 6-6" />
                    </svg>
                  </button>
                  <Show when={openPath() === f.path}>
                    <div class="ct-file-diff">
                      <FileDiff oldText={f.oldText} newText={f.newText} mode={f.mode} omitted={f.omitted} />
                    </div>
                  </Show>
                </div>
              )}
            </For>
          </div>
        </Show>
      </Show>

      <Show when={lastAssistant()}>
        {(msg) => <TurnFooter msg={msg()} />}
      </Show>
    </div>
  );
}
