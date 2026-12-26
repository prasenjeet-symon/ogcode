import { For, Show, createEffect, createMemo, createSignal, onCleanup } from 'solid-js';
import type { MessageWithParts, Part, ToolPartData } from '../api/client';
import {
  AssistantMessage,
  TurnFooter,
  UserMessage,
  summarizeInput,
} from './message-item';
import { diffStat } from './file-diff';
import { openDiffViewer } from '../lib/diff-viewer';
import { openDiffPanel } from '../lib/session-pane-state';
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
//
// Display-only user messages (mid-turn guidance, board receipts) belong to the
// running turn, not to a new one: the loop folds them into the step they
// steered, so compact mode keeps them inside the turn they landed in rather
// than splitting it at an arbitrary point.

type PlanStatus = 'pending' | 'active' | 'done' | 'dropped';

type PlanStep = {
  key: string;
  label: string;
  status: PlanStatus;
  /** True when the agent removed this step from a later revision of the plan. */
  superseded: boolean;
};

type FileCall = {
  oldText: string;
  newText: string;
  mode: 'create' | 'edit' | 'overwrite' | 'delete';
  omitted: boolean;
};

type ChangedFile = {
  path: string;
  /** Every completed edit/write of this path, in order. An edit's before/after
   *  is a fragment of the file, so calls cannot be merged into one honest
   *  diff — each renders as its own, and the counts are their sum. */
  calls: FileCall[];
  adds: number;
  dels: number;
  /** True when at least one call's diff was too large to carry; the counts
   *  then cover only the calls that could be diffed and say so. */
  anyOmitted: boolean;
  syntaxErr: number;
  syntaxPre: boolean;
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
  let m = Math.floor(sec / 60);
  let s = Math.round(sec % 60);
  if (s === 60) { s = 0; m++; }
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

  // Mid-turn guidance and board receipts: user-role rows the loop delivered
  // into this turn without starting a new one. They render under the prompt
  // they steered, not as the head of a turn of their own.
  const guidanceMsgs = () =>
    assistants().filter((m) => m.info.role === 'user' && m.info.displayOnly);

  // Prose belongs to the turn's answer, not to the narration between steps.
  // A step that ended asking for tools ('tool_calls') only narrated its way to
  // the next call; its text is interstitial and folds away. The answer is the
  // last message that actually finished — gated on the finish reason, not on
  // being last, because while the next step streams the previous step is
  // briefly the tail and its narration would otherwise pose as the answer and
  // then blink out when the new step's first part lands.
  const proseCarrier = (): MessageWithParts | undefined => {
    const list = assistants();
    for (let i = list.length - 1; i >= 0; i--) {
      const m = list[i];
      if (m.info.error || m.info.interrupted) continue;
      if (m.info.finish && m.info.finish !== 'tool_calls') return m;
    }
    return undefined;
  };

  // The plan, rebuilt revision by revision. A later update_intent is a full
  // replacement: matching labels keep their place and take the new status,
  // unseen ones are appended, and anything the new revision omitted is kept as
  // a struck-through record of what the agent discarded. Only revisions the
  // tool accepted count — a rejected list comes back as a completed result
  // whose output says the plan was NOT updated, and replaying it would show
  // phantom steps and strike through the real plan.
  const plan = createMemo<PlanStep[]>(() => {
    const out: PlanStep[] = [];
    const byKey = new Map<string, PlanStep>();
    for (const d of partsOf(assistants(), 'update_intent')) {
      if (d.state?.status !== 'completed') continue;
      // Accepted revisions say so (intentSet metadata, or the "Plan updated"
      // echo); rejected ones say "The plan was NOT updated". Older parts
      // carry neither signal \u2014 they predate the metadata \u2014 so absence of the
      // rejection is accepted, presence of it is not.
      const output = String(d.state?.output ?? '');
      if (output.startsWith('The plan was NOT updated')) continue;
      const raw = (d.state?.input as any)?.steps;
      if (!Array.isArray(raw)) continue;
      const seen = new Set<string>();
      let labeled = 0;
      for (const s of raw) {
        const label = String(s?.step ?? '').trim();
        if (!label) continue;
        labeled++;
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
      // A revision carrying no readable steps supersedes nothing.
      if (labeled === 0) continue;
      for (const s of out) {
        if (!seen.has(s.key)) {
          s.superseded = true;
          if (s.status === 'active' || s.status === 'pending') s.status = 'dropped';
        }
      }
    }
    return out;
  });

  // The single line that stands in for every tool call: the newest call that is
  // still in flight, or a plain "Thinking" while the model writes the next one.
  // Only the turn's last assistant message can hold a call in flight — the
  // loop is sequential, so a pending/running part further back is a stale
  // terminal write that history left behind, not work in progress.
  const activity = createMemo((): { verb: string; name: string; detail: string | null } => {
    if (!props.live) return { verb: 'Worked for', name: '', detail: null };
    const last = lastAssistant();
    const calls = (last?.parts ?? [])
      .map(toolData)
      .filter((d): d is ToolPartData => !!d);
    const pending = calls.filter((d) => d.state?.status === 'running' || d.state?.status === 'pending');
    const tail = pending[pending.length - 1];
    if (!tail) return { verb: 'Thinking', name: '', detail: null };
    const preparing = pending.every((d) => d.state?.status === 'pending');
    let name = tail.state?.title || tail.tool || 'tool';
    const detail = summarizeInput(tail.tool, tail.state?.input);
    // bash/grep/glob hand back their input as the title, so name and detail
    // would print the command twice — the same dedup the tool rows apply.
    if (detail) {
      const stem = detail.replace(/…$/, '');
      if (name === stem || name.startsWith(stem)) name = tail.tool;
    }
    return {
      verb: preparing ? 'Preparing' : 'Running',
      name,
      detail,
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
  const startedAt = () => {
    const u = user();
    if (u?.info.createdAt) return u.info.createdAt;
    return props.turn[0]?.info.createdAt ?? 0;
  };
  const endedAt = () => {
    let end = 0;
    for (const msg of props.turn) {
      // The message stamps bound the turn even when a part's own stamps are
      // missing (older transcripts), and the delivery stamp covers a turn
      // that died before its last part was stamped at all.
      if (msg.info.createdAt > end) end = msg.info.createdAt;
      const dispatched = msg.info.delivery?.dispatchedAt;
      if (dispatched && dispatched > end) end = dispatched;
      for (const part of msg.parts) {
        if (part.updatedAt > end) end = part.updatedAt;
        else if (!part.updatedAt && part.createdAt > end) end = part.createdAt;
      }
    }
    return end || startedAt();
  };
  const clock = () => formatDuration((props.live ? now() : endedAt()) - startedAt());

  // Steps taken for this user turn: the loop creates one assistant message
  // per step, so the turn's assistant messages are its step count — the same
  // measure turnStepCount() reports in the session header while live,
  // bounded here to this turn alone. Display-only guidance rows carry the
  // user role and are not steps.
  const stepCount = () =>
    assistants().filter((m) => m.info.role === 'assistant').length;

  // The files this turn wrote or edited, one row per path. Only completed
  // calls count: a failed, denied, cancelled or still-streaming edit changed
  // nothing on disk, and presenting its intended hunks as changed lines would
  // be a confident lie. Each completed call keeps its own before/after — an
  // edit's texts are fragments of the file, so merging calls first-old →
  // last-new fabricates a diff that never happened; the row sums their counts
  // and renders each call's diff in turn, the way the ordinary rows do.
  const files = createMemo<ChangedFile[]>(() => {
    const byPath = new Map<string, ChangedFile>();
    for (const msg of assistants()) {
      for (const part of msg.parts) {
        const d = toolData(part);
        if (!d || (d.tool !== 'edit' && d.tool !== 'write')) continue;
        if (d.state?.status !== 'completed') continue;
        const input = (d.state?.input && typeof d.state.input === 'object' ? d.state.input : {}) as Record<string, any>;
        const path = String(input.path ?? input.file_path ?? '').trim();
        if (!path) continue;
        let oldText = '';
        let newText = '';
        let mode: FileCall['mode'] = 'edit';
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
        const meta = d.state?.metadata || {};
        const synErr = meta.syntaxOK === false ? Number(meta.syntaxErrors) || 0 : 0;
        const prev = byPath.get(path);
        if (prev) {
          prev.calls.push({ oldText, newText, mode, omitted });
          if (!omitted) {
            const stat = diffStat(oldText, newText);
            prev.adds += stat.adds;
            prev.dels += stat.dels;
          }
          prev.anyOmitted = prev.anyOmitted || omitted;
          if (synErr) {
            if (prev.syntaxErr === 0) prev.syntaxPre = !!meta.syntaxPreexisting;
            prev.syntaxErr += synErr;
          }
        } else {
          const stat = omitted ? { adds: 0, dels: 0 } : diffStat(oldText, newText);
          byPath.set(path, {
            path,
            calls: [{ oldText, newText, mode, omitted }],
            adds: stat.adds,
            dels: stat.dels,
            anyOmitted: omitted,
            syntaxErr: synErr,
            syntaxPre: !!meta.syntaxPreexisting,
          });
        }
      }
    }
    return [...byPath.values()];
  });
  const totalAdds = () => files().reduce((n, f) => n + f.adds, 0);
  const totalDels = () => files().reduce((n, f) => n + f.dels, 0);

  const [filesOpen, setFilesOpen] = createSignal(false);
  // A file row never expands its diff inline: it asks the side-panel viewer
  // to show the file. The request carries only the LAST call's texts — the
  // viewer prefers the cumulative session diff and falls back to these;
  // concatenating every call's fragments would fabricate one big text.
  const viewFile = (f: ChangedFile) => {
    const sessionId = assistants()[0]?.info.sessionId || props.turn[0]?.info.sessionId || '';
    if (!sessionId) return;
    const lastCall = f.calls[f.calls.length - 1];
    openDiffViewer({
      sessionId,
      path: f.path,
      oldText: lastCall.oldText,
      newText: lastCall.newText,
      mode: lastCall.mode,
      omitted: f.anyOmitted,
    });
    openDiffPanel(sessionId);
  };
  const baseName = (p: string) => p.split('/').pop() || p;

  // Assistant messages worth rendering in compact form: the one carrying the
  // answer, plus any message holding a question the agent blocked on, a
  // teammate pane, an image, an error or an interruption. Everything else —
  // the tool steps and their interstitial narration — folds into the activity
  // line above.
  const rendered = createMemo(() => {
    const carrier = proseCarrier();
    return assistants().filter((msg) => {
      if (msg === carrier) return true;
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

      <For each={guidanceMsgs()}>
        {(msg) => (
          <div class="ct-user">
            <UserMessage msg={msg} />
          </div>
        )}
      </For>

      {/* An orphan user row — a prompt history left unanswered, with no
          assistant after it — has no work to head; "Worked for 0s" over an
          empty turn would only confuse. The live tail still shows the head
          while the first reply is on its way. */}
      <Show when={assistants().length > 0 || props.live}>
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
          <span class="ct-clock" classList={{ 'is-live': props.live }}>
            {clock()}
            <Show when={stepCount() > 0}>
              <span class="ct-steps-count" title={`${stepCount()} step${stepCount() === 1 ? '' : 's'} taken for this turn`}>
                · {stepCount()} step{stepCount() === 1 ? '' : 's'}
              </span>
            </Show>
          </span>
        </div>
      </Show>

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
          <AssistantMessage msg={msg} compact final={msg === proseCarrier()} />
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
            {/* When a call's diff was too large to carry, the totals cover
                only the diffable calls — printing them as the file's totals
                would understate the change, so the counts step aside. */}
            <Show when={!files().some((f) => f.anyOmitted)}>
              <span class="ct-adds">+{totalAdds()}</span>
              <span class="ct-dels">−{totalDels()}</span>
            </Show>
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
                    aria-haspopup="dialog"
                    title="View diff in the side panel"
                    onClick={() => viewFile(f)}
                  >
                    <span class="ct-dot-add" aria-hidden="true" />
                    <span class="ct-fpath">{f.path}</span>
                    <Show when={f.syntaxErr > 0}>
                      <span
                        class={f.syntaxPre ? 'ct-synpre' : 'ct-synbad'}
                        title={f.syntaxPre
                          ? 'The file already had syntax errors before this change'
                          : 'This change left the file with syntax errors; the agent was told to fix them'}
                      >
                        {f.syntaxErr} syntax error{f.syntaxErr === 1 ? '' : 's'}
                      </span>
                    </Show>
                    <Show when={!f.anyOmitted}>
                      <span class="ct-adds">+{f.adds}</span>
                      <span class="ct-dels">−{f.dels}</span>
                    </Show>
                    <span class="ct-file-view" aria-hidden="true">View diff</span>
                  </button>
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
