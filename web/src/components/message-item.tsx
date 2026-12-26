import { Index, Show, createMemo, createSignal, onCleanup } from 'solid-js';
import { Dynamic } from 'solid-js/web';
import type { MessageWithParts, Part, TextPartData, ToolPartData, ToolState, ReasoningPartData, ImagePartData, AgentPartData, Interruption, InterruptReason } from '../api/client';
import AgentPart from './agent-part';
import MarkdownContent from './markdown-content';
import { diffStat } from './file-diff';
import { openDiffViewer } from '../lib/diff-viewer';
import { openDiffPanel } from '../lib/session-pane-state';
import { useNote } from '../context/note';
import { useSession } from '../context/session';
import { useServer } from '../context/server';
import DeliveryTicks, { formatLatency } from './delivery-ticks';
import IndexEntries from './index-entries';
import { taskLabel } from '../lib/task-label';
import { editDiffTexts } from '../lib/edit-diff';
import { AskUserPrompt, AskUserAnswers, askUserMeta } from './ask-user-card';
import { isBareReceipt } from '../lib/board-posts';
import { createElapsedTicker } from '../lib/elapsed-ticker';

function formatTime(ts: number): string {
  const d = new Date(ts);
  const now = new Date();
  const diffMs = now.getTime() - d.getTime();
  const diffMin = Math.floor(diffMs / 60000);
  if (diffMin < 1) return 'just now';
  if (diffMin < 60) return `${diffMin}m ago`;
  const diffHr = Math.floor(diffMin / 60);
  if (diffHr < 24) return `${diffHr}h ago`;
  return d.toLocaleDateString(undefined, { month: 'short', day: 'numeric' });
}

// formatDuration renders an elapsed span (ms) as "1.2s" / "27s" / "1m 05s".
// `precise` (used for a finished total) keeps one decimal under a minute; the
// live-ticking form uses whole seconds.
function formatDuration(ms: number, precise: boolean): string {
  // Clamped like the other elapsed renderers: a part stamped a hair ahead of
  // the caller's clock must read '0s', not '-1s'.
  const sec = Math.max(0, ms) / 1000;
  if (sec < 60) return precise ? `${sec.toFixed(1)}s` : `${Math.floor(sec)}s`;
  const m = Math.floor(sec / 60);
  const s = Math.round(sec % 60);
  return `${m}m ${s < 10 ? '0' : ''}${s}s`;
}

export function summarizeInput(tool: string, input: any): string | null {
  if (!input || typeof input !== 'object') return null;
  // Common shapes: file_path, path, command, pattern
  if (input.file_path) return String(input.file_path);
  if (input.path) return String(input.path);
  if (input.command) {
    const cmd = String(input.command);
    return cmd.length > 80 ? cmd.slice(0, 77) + '…' : cmd;
  }
  if (input.pattern) return String(input.pattern);
  if (input.query) return String(input.query);
  if (input.url) return String(input.url);
  // A delegation reads as what it investigates, not as the tool name: the call's
  // description, else the first line of the prompt it was handed.
  if (tool === 'task') return taskLabel(input) || null;
  if (tool === 'update_intent' && Array.isArray(input.steps) && input.steps.length > 0) {
    const steps = input.steps.filter((s: any) => s && typeof s.step === 'string');
    if (steps.length > 0) {
      const norm = (raw: any): 'pending' | 'active' | 'done' | 'dropped' | '' => {
        const v = String(raw ?? '').trim().toLowerCase();
        if (v === 'done' || v === 'complete' || v === 'completed' || v === 'finished' || v === 'closed' || v === 'resolved') return 'done';
        if (v === 'dropped' || v === 'canceled' || v === 'cancelled' || v === 'skipped' || v === 'abandoned' || v === 'removed') return 'dropped';
        if (v === 'active' || v === 'in_progress' || v === 'in-progress' || v === 'inprogress' || v === 'started' || v === 'current' || v === 'working' || v === 'running') return 'active';
        if (v === 'pending' || v === 'todo' || v === 'queued' || v === 'open' || v === 'planned' || v === 'next') return 'pending';
        return '';
      };
      const done = steps.filter((s: any) => norm(s.status) === 'done').length;
      const closed = steps.every((s: any) => {
        const st = norm(s.status);
        return st === 'done' || st === 'dropped';
      });
      const cur =
        steps.find((s: any) => norm(s.status) === 'active') ??
        steps.find((s: any) => norm(s.status) === 'pending');
      const label = closed ? 'Plan complete' : (cur ? String(cur.step).trim() : 'Plan updated');
      return `${label} (${done}/${steps.length})`;
    }
  }
  // The skill tool's only argument. Checked last so a tool with both a name and
  // a more specific field still summarizes by the specific one.
  if (input.name) return String(input.name);
  return null;
}

function TextPartDisplay(props: { data: TextPartData }) {
  return <MarkdownContent text={props.data.text} />;
}

// Fallback used when a tool part arrives with missing/malformed state — e.g.
// from an Ollama-compatible proxy that streams incomplete tool-call deltas.
// Without this, `props.data.state` is undefined and the component throws a
// TypeError that aborts the entire SolidJS render (blank screen).
const DEFAULT_TOOL_STATE: ToolState = {
  status: 'error',
  input: {},
  error: 'Malformed tool part: missing state',
};

export function ToolPartDisplay(props: { data: ToolPartData }) {
  // Defensively normalize the incoming data so downstream code never touches
  // an undefined `state`. Malformed proxies can send parts whose `data` field
  // parses to an object with no `state` property.
  const state = (): ToolState => props.data.state ?? DEFAULT_TOOL_STATE;
  const tool = (): string => props.data.tool || 'unknown';
  const session = useSession();

  // An ask_user batch is rendered as its own row, not beside it. While the batch
  // is pending the prompt *is* the row's body — the question belongs in the
  // transcript where the agent asked it, and the loop stays blocked on it. Once
  // answered the row returns with the batch it asked, read back as a card, so
  // the decision stays part of the record instead of shrinking to a tool line.
  const pendingAsk = () => {
    if (tool() !== 'ask_user') return undefined;
    const id = props.data.callId;
    if (!id) return undefined;
    return session.pendingQuestions().find((q) => q.callId === id);
  };
  // The resolved batch, from the metadata the tool now writes on its result —
  // the raw output only ever held the answers as prose for the model to read.
  const askMeta = createMemo(() => (tool() === 'ask_user' ? askUserMeta(state().metadata) : null));

  // Agent housekeeping tools (codebase_map, file_map, compact_context,
  // update_intent, deep_search, create_note): the maps' dense labeled tree/outline output is
  // how the agent orients itself in the codebase, compact_context's is the
  // agent's note to itself about what it condensed, update_intent's is the
  // echoed plan + closing nudge, and deep_search's is the research answer the
  // agent reads and then reports in its own words. None of that is a result the
  // user asked for as a card, so the row is a flat one-line record rather than a
  // disclosure: it has nothing to open, is not clickable and not focusable, and
  // stays shut even while the tool runs. The rows carry a magic-wand glyph
  // instead of the usual checkmark for the same reason — what the tool did was
  // quietly maintain the agent's own state, not hand back something to read.
  const isAgentNavTool = () =>
    tool() === 'codebase_map' ||
    tool() === 'file_map' ||
    tool() === 'compact_context' ||
    tool() === 'update_intent' ||
    tool() === 'deep_search' ||
    tool() === 'create_note';

  // Every row starts shut, running or not: the transcript opens with nothing
  // expanded, and a disclosure only opens when the user clicks it. A running
  // tool still reads as working from its status glyph, sweep, summary and
  // elapsed clock, so it has no reason to unfold itself over what the agent
  // is actually saying.
  const [expanded, setExpanded] = createSignal(false);
  const status = () => state().status;
  // bash, grep and glob hand back Result.Title = their own input, so the
  // collapsed row would print the command/pattern twice — once as the title
  // (never truncated, shoving the other chips out) and again as the summary.
  // When the title duplicates what the summary already shows, fall back to the
  // tool name and let the summary span carry the command itself.
  const title = () => {
    const t = state().title || tool();
    const s = summaryInput();
    if (s) {
      const stem = s.replace(/…$/, '');
      if (t === stem || t.startsWith(stem)) return tool();
    }
    return t;
  };
  const summaryInput = () => summarizeInput(tool(), state().input);
  const hasOutput = () => !!state().output;
  const outputLineCount = () => (state().output || '').split('\n').length;

  // deep_search is slow by design (a research pipeline), so its flat row
  // keeps the exact total once it finishes (see showDuration) and says so
  // on hover. create_note is deliberately NOT here: it is asynchronous, so
  // the call's own duration is just the launch — the note loop keeps
  // writing in the background and its progress belongs to the Wiki, not to
  // this row.
  const isDeepSearch = () => tool() === 'deep_search';

  // File-editing tools: the row itself is the file list entry — its path is
  // the summary, +n −n the counts — and the diff lives only in the side
  // panel viewer. Expanding a row shows the call's raw input/output, never
  // an inline diff.
  const isFileEdit = () => tool() === 'edit' || tool() === 'write';
  const filePath = () => {
    if (!isFileEdit()) return '';
    const input = state().input || {} as Record<string, any>;
    return String(input.path ?? input.file_path ?? '').trim();
  };
  const viewThisDiff = (e: MouseEvent) => {
    e.stopPropagation();
    const sessionId = session.activeSession()?.id || '';
    const d = fileDiff();
    const path = filePath();
    if (!sessionId || !path || !d) return;
    openDiffViewer({ sessionId, path, oldText: d.oldText, newText: d.newText, mode: d.mode, omitted: d.omitted });
    openDiffPanel(sessionId);
  };

  // pdf_index / docx_index answer with a page -> labels JSON array. That shape
  // reads as a wall of quoted strings in a code block; the page list is what
  // the user actually wants. Anything else — the plain-text "no index found …
  // run `ogcode index` first" reply, a failure — falls back to the raw block.
  const isDocIndex = () => tool() === 'pdf_index' || tool() === 'docx_index';
  const docIndexEntries = createMemo((): { page: number; labels: string[] }[] | null => {
    if (!isDocIndex()) return null;
    const s = state();
    if (s.status === 'error' || s.status === 'denied') return null;
    const text = s.output || '';
    if (!text) return null;
    let parsed: unknown;
    try {
      parsed = JSON.parse(text);
    } catch {
      return null;
    }
    if (!Array.isArray(parsed)) return null;
    const entries: { page: number; labels: string[] }[] = [];
    for (const raw of parsed) {
      const page = (raw as { page?: unknown })?.page;
      const labels = (raw as { labels?: unknown })?.labels;
      if (typeof page !== 'number' || !Array.isArray(labels) || !labels.every((l) => typeof l === 'string')) {
        return null;
      }
      entries.push({ page, labels });
    }
    return entries;
  });
  const fileDiff = createMemo((): { oldText: string; newText: string; mode: 'create' | 'edit' | 'overwrite'; omitted: boolean } | null => {
    if (!isFileEdit()) return null;
    const input = state().input || {};
    const meta = state().metadata || {};
    if (tool() === 'edit') {
      // The edit tool carries its changes in an "edits" array — one entry per
      // hunk, in either the positioned (at/find/replace) or the anchored
      // (old_string/new_string) shape. editDiffTexts reads both and joins them
      // in order, which is what the call did to the file.
      //
      // Reading only the anchored keys is what made every positioned edit
      // render +0 −0 with an empty body while the file changed correctly
      // underneath; the flat fallback covers history written before the tool
      // took an array at all.
      const { oldText, newText } = editDiffTexts(input);
      return { oldText, newText, mode: 'edit', omitted: false };
    }
    const created = !!meta.created;
    return {
      oldText: created ? '' : String(meta.oldContent ?? ''),
      newText: String(input.content ?? ''),
      mode: created ? 'create' : 'overwrite',
      omitted: !!meta.diffOmitted,
    };
  });
  const diffStats = createMemo(() => {
    const d = fileDiff();
    if (!d || d.omitted) return null;
    return diffStat(d.oldText, d.newText);
  });

  // write and edit parse what they wrote and tell the agent when the file no
  // longer parses. The diff replaces their output in this row, so without this
  // the user never learns the agent broke a file — or that it was already
  // broken, which is not the agent's doing and reads amber, not red.
  const syntaxIssue = createMemo(() => {
    if (!isFileEdit()) return null;
    const meta = state().metadata || {};
    if (meta.syntaxOK !== false) return null;
    const count = Number(meta.syntaxErrors) || 0;
    const label = `${count}${meta.syntaxErrorsTruncated ? '+' : ''} syntax error${count === 1 && !meta.syntaxErrorsTruncated ? '' : 's'}`;
    const output = state().output || '';
    const at = output.indexOf('SYNTAX ');
    return {
      label,
      preexisting: !!meta.syntaxPreexisting,
      note: at >= 0 ? output.slice(at).trim() : '',
    };
  });

  // Elapsed-time readout. Any tool that is still running ticks a signal every
  // second so the time climbs live: a slow command with a clock beside it reads
  // as working, where a bare spinner reads as stuck. deep_search (the one tool
  // that is slow by design) also keeps its exact total once it finishes, from
  // the persisted start/end timestamps.
  // The tick is the shared transcript clock (lib/elapsed-ticker): one
  // ref-counted interval for every running row instead of one per row.
  // Subscribing is unconditional — elapsedMs only reads it while running, so
  // a settled row costs a refcount, not a timer.
  const ticker = createElapsedTicker();
  const elapsedMs = (): number | null => {
    const t = state().time;
    if (!t?.start) return null;
    if (t.end) return t.end - t.start;
    if (status() === 'running') return ticker.now() - t.start;
    return null;
  };
  const durationLabel = (): string => {
    const ms = elapsedMs();
    if (ms == null || ms < 0) return '';
    return formatDuration(ms, status() === 'completed');
  };
  // Other tools show the clock only while running, and only once they have
  // been at it long enough to wonder about: a sub-second read flashing "0s"
  // is noise, and a finished call's duration is not something the user asked.
  const showDuration = (): boolean => {
    if (isDeepSearch()) return !!durationLabel();
    if (status() !== 'running') return false;
    const ms = elapsedMs();
    return ms != null && ms >= 2000;
  };

  // The row's chrome: an open row sits on the raised surface, a closed one on
  // the plain surface and lifts only on hover — and only when the row can be
  // clicked at all.
  const rowClass = () => {
    if (expanded()) return 'bg-secondary border-border';
    if (isAgentNavTool()) return 'bg-card border-[color:var(--border-subtle)]';
    return 'bg-card border-[color:var(--border-subtle)] hover:bg-secondary hover:border-border';
  };

  const statusColor = () => {
    switch (status()) {
      case 'running':   return 'text-[color:var(--accent-ink)]';
      case 'completed': return 'text-emerald-400';
      case 'error':     return 'text-red-400';
      case 'denied':    return 'text-amber-400';
      default:          return 'text-zinc-500';
    }
  };

  // Detect if this tool was cancelled (error message contains cancellation text)
  const isCancelled = () => {
    const s = state();
    return s.status === 'error' &&
      s.error &&
      s.error.toLowerCase().includes('cancel');
  };

  // The ordinary row. An answered ask_user adds its card under the row, always
  // visible: the question and the answer given are the reader's own turn, not
  // tool output, so they do not wait behind a disclosure. The raw input and
  // output stay one click down, as on every other tool.
  const row = () => (
    <div class="my-1.5">
      <Dynamic
        component={isAgentNavTool() ? 'div' : 'button'}
        type={isAgentNavTool() ? undefined : 'button'}
        aria-expanded={isAgentNavTool() ? undefined : expanded()}
        onClick={isAgentNavTool() ? undefined : () => setExpanded(!expanded())}
        class={`flex items-center gap-2 w-full text-left text-meta h-7 pointer-coarse:h-10 px-2 rounded-md border
               transition-colors ${rowClass()}`}
      >
        {/* The chevron promises a disclosure. A housekeeping row has none, so
            it keeps only the space, and every title stays on the same line. */}
        <Show
          when={!isAgentNavTool()}
          fallback={<span class="w-2.5 h-2.5 shrink-0" aria-hidden="true" />}
        >
          <svg
            class={`w-2.5 h-2.5 shrink-0 text-[color:var(--text-muted)] transition-transform duration-200 ${expanded() ? 'rotate-90' : ''}`}
            fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="3"
          >
            <path stroke-linecap="round" stroke-linejoin="round" d="M9 5l7 7-7 7" />
          </svg>
        </Show>
        <div class={`flex-shrink-0 ${statusColor()}`}>
          <Show when={status() === 'running'}>
            <div class="w-3 h-3 border-[1.5px] border-current border-t-transparent rounded-full animate-spin" />
          </Show>
          <Show when={status() === 'completed'}>
            <Show
              when={isAgentNavTool()}
              fallback={
                <svg class="w-3 h-3" fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="3">
                  <path stroke-linecap="round" stroke-linejoin="round" d="M5 13l4 4L19 7" />
                </svg>
              }
            >
              {/* A magic wand with sparkles: the tools that quietly tidy the
                  agent's context rather than hand back something to read. */}
              <svg class="w-3 h-3" fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="2.4">
                <path stroke-linecap="round" stroke-linejoin="round" d="M3.5 20.5 15 9" />
                <path stroke-linecap="round" stroke-linejoin="round" d="M18 2.5v4.5M15.75 4.75h4.5" />
                <path stroke-linecap="round" stroke-linejoin="round" d="M9.5 2.5v2M8.5 3.5h2" />
              </svg>
            </Show>
          </Show>
          <Show when={status() === 'error' && isCancelled()}>
            <svg class="w-3 h-3" fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="2.4">
              <path stroke-linecap="round" stroke-linejoin="round" d="M18.364 18.364A9 9 0 005.636 5.636m12.728 12.728A9 9 0 015.636 5.636m12.728 12.728L5.636 5.636" />
            </svg>
          </Show>
          <Show when={status() === 'error' && !isCancelled()}>
            <svg class="w-3 h-3" fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="2.6">
              <path stroke-linecap="round" stroke-linejoin="round" d="M12 9v2m0 4h.01M4.93 19h14.14c1.54 0 2.5-1.67 1.73-3L13.73 4.99c-.77-1.33-2.69-1.33-3.46 0L3.2 16c-.77 1.33.19 3 1.73 3z" />
            </svg>
          </Show>
          <Show when={status() === 'denied'}>
            <svg class="w-3 h-3" fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="2.4">
              <circle cx="12" cy="12" r="9" stroke-linecap="round" stroke-linejoin="round" />
              <path stroke-linecap="round" stroke-linejoin="round" d="M5.64 5.64l12.72 12.72" />
            </svg>
          </Show>
          <Show when={status() === 'pending'}>
            <div class="w-3 h-3 border-[1.5px] border-current rounded-full opacity-60" />
          </Show>
        </div>
        <span
          class={`min-w-0 truncate font-medium ${status() === 'running' ? 'sweep-text' : 'text-muted-foreground'}`}
          title={title()}
        >
          {title()}
        </span>
        <Show when={isCancelled()}>
          <span class="text-micro text-amber-400 font-medium shrink-0">cancelled</span>
        </Show>
        <Show when={status() === 'denied'}>
          <span class="text-micro text-amber-400 font-medium shrink-0">denied</span>
        </Show>
        <Show when={summaryInput()} fallback={<span class="flex-1" />}>
          <span class="text-[color:var(--text-muted)] font-mono text-micro truncate flex-1 min-w-0">
            {summaryInput()}
          </span>
        </Show>
        <Show when={diffStats()}>
          <span class="flex items-center gap-1.5 shrink-0 text-micro font-mono tabular-nums">
            <span style={{ color: 'var(--success)' }}>+{diffStats()!.adds}</span>
            <span style={{ color: 'var(--danger)' }}>−{diffStats()!.dels}</span>
          </span>
        </Show>
        <Show when={syntaxIssue()}>
          {(issue) => (
            <span
              class={`shrink-0 text-micro font-medium px-1.5 py-px rounded tabular-nums ${
                issue().preexisting ? 'text-amber-400 bg-amber-500/10' : 'text-red-400 bg-red-500/10'
              }`}
              title={issue().preexisting
                ? 'The file already had syntax errors before this change'
                : 'This change left the file with syntax errors; the agent was told to fix them'}
            >
              {issue().label}
            </span>
          )}
        </Show>
        <Show when={showDuration()}>
          <span
            class={`flex items-center gap-1 shrink-0 text-micro font-mono tabular-nums ${
              status() === 'running' ? 'text-[color:var(--accent-ink)]' : 'text-[color:var(--text-muted)]'
            }`}
            title={isDeepSearch() ? 'Total time for this deep search' : 'Running for this long so far'}
          >
            <svg class="w-2.5 h-2.5" fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="2">
              <path stroke-linecap="round" stroke-linejoin="round" d="M12 8v4l3 3m6-3a9 9 0 11-18 0 9 9 0 0118 0z" />
            </svg>
            {durationLabel()}
          </span>
        </Show>
        <Show when={hasOutput() && !expanded() && !isFileEdit()}>
          <span class="text-micro text-[color:var(--text-muted)] font-mono shrink-0 tabular-nums">
            {outputLineCount()} {outputLineCount() === 1 ? 'line' : 'lines'}
          </span>
        </Show>
      </Dynamic>

      <Show when={askMeta()}>
        {(meta) => (
          <div class="mt-1.5 ml-[1.15rem]">
            <AskUserAnswers {...meta()} />
          </div>
        )}
      </Show>

      <Show when={!isAgentNavTool() && expanded()}>
        {/* .reveal animates the disclosure open from zero height without a
            magic max-height, so long outputs and one-liners open alike. */}
        <div class="reveal">
          <div>
            <div class="mt-1.5 ml-[1.15rem] space-y-1.5 min-w-0 overflow-hidden">
              {/* No inline diff: the expanded row offers the side-panel viewer
                  (the header row above is the file-list entry, with its
                  +n −n counts). The raw input/output stay below it for
                  anyone who opened the disclosure. */}
              <Show when={isFileEdit() && filePath()}>
                <button
                  type="button"
                  class="self-start flex items-center gap-1.5 h-7 px-2 rounded-md border border-[color:var(--border-subtle)] text-meta text-foreground hover:bg-accent-surface focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
                  title="View diff in the side panel"
                  onClick={viewThisDiff}
                >
                  <svg class="w-3.5 h-3.5" fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="2" aria-hidden="true"><rect x="3" y="3" width="18" height="18" rx="2" /><path stroke-linecap="round" d="M3 9h18M12 9v12" /></svg>
                  View diff in side panel
                </button>
              </Show>
              <Show when={syntaxIssue()?.note}>
                <CodeBlock label="syntax" maxHeight={200} text={syntaxIssue()!.note} />
              </Show>
              <Show when={state().input && Object.keys(state().input).length > 0}>
                <CodeBlock label="input" maxHeight={160} text={safeStringify(state().input)} />
              </Show>
              <Show when={state().output}>
                <Show
                  when={docIndexEntries()}
                  fallback={<CodeBlock label="output" maxHeight={280} text={state().output || ''} />}
                >
                  {(entries) => <IndexEntries entries={entries()} />}
                </Show>
              </Show>
              <Show when={state().error}>
                <CodeBlock label="error" maxHeight={160} text={state().error || ''} />
              </Show>
            </div>
          </div>
        </div>
      </Show>
    </div>
  );

  return (
    <Show when={pendingAsk()} fallback={row()}>
      {(batch) => (
        <div class="my-1.5">
          <AskUserPrompt batch={batch()} variant="inline" />
        </div>
      )}
    </Show>
  );
}

// One pane line's settled shape, computed from the tool part it came from.
type PaneLine = {
  status: ToolState['status'];
  op: string;
  target: string;
  arg: string;
  ledClass: string;
  stateClass: string;
  stateLabel: string;
  state: ToolState;
};

type PaneSegment =
  | { kind: 'part'; part: Part }
  | { kind: 'teammates'; parts: Part[] };

// The message's parts as render segments: runs of consecutive teammate tool
// calls collapse into one pane segment, every other part renders on its own.
// "Consecutive" means adjacent in the parts list — a note between two spawns
// splits the panes, which reads as one pane per fan-out beat.
function teammateSegments(parts: Part[]): PaneSegment[] {
  const out: PaneSegment[] = [];
  for (const part of parts) {
    if (part.type === 'tool' && parsePartData<ToolPartData>(part.data)?.tool === 'teammate') {
      const last = out[out.length - 1];
      if (last && last.kind === 'teammates') last.parts.push(part);
      else out.push({ kind: 'teammates', parts: [part] });
    } else {
      out.push({ kind: 'part', part });
    }
  }
  return out;
}

// A segment and its previous version cover the same run when the kind matches
// and every part reference is the same at the same position. The transcript's
// merge (lib/transcript.ts) replaces only the parts that changed and keeps
// the rest by reference, so reference equality is the whole comparison.
function samePaneSegment(a: PaneSegment, b: PaneSegment): boolean {
  if (a.kind !== b.kind) return false;
  if (a.kind === 'part') {
    return b.kind === 'part' && a.part === b.part;
  }
  return b.kind === 'teammates' && a.parts.length === b.parts.length &&
    a.parts.every((p, i) => p === b.parts[i]);
}

// A run of consecutive teammate tool calls (spawn / wait / stop / status),
// folded into one terminal-style pane instead of a row of generic tool rows:
// a tmux-flavoured title bar carrying the working/finished counts and the
// group's elapsed clock, one monospace line per call with a status LED and a
// rail swept by the running flow, and the call's outcome on the right. The
// pane reads tool-part data alone (status, input, timestamps) — the same data
// a generic tool row had — so nothing new is fetched. Like the housekeeping
// tool rows (codebase_map, file_map, …), a line is a flat record with nothing
// to open: not clickable, not focusable, no disclosure panel.
export function TeammatePane(props: { parts: Part[] }) {
  // Component-scope subscription to the shared clock. It must live here, not
  // in an effect: the lines memo below re-runs whenever a part settles, and
  // an effect keyed on it would tear down and rebuild the subscription (and
  // its interval) on every chunk. The memo and the bar clock simply read
  // ticker.now() while a line runs, so they re-run with the tick and with
  // part changes alike — no effect, and no read/write loop to guard against.
  const ticker = createElapsedTicker();

  // Re-read every second while any line is running so its elapsed read ticks
  // (the same clock every tool row shows, one interval for the whole pane).
  const lines = createMemo<PaneLine[]>(() => {
    return props.parts.map((p) => {
      // parsePartData takes the part's DATA (as ToolPartDisplay does), not the
      // part itself — parsing the whole part yields an object with no `state`
      // and every line falls into the malformed-part default (✗ with no op).
      const data = parsePartData<ToolPartData>(p.data);
      const st: ToolState = data?.state ?? DEFAULT_TOOL_STATE;
      const input = (st.input && typeof st.input === 'object' ? st.input : {}) as Record<string, unknown>;
      // op comes from the input; history before the field existed falls back
      // to the Result title, which the tool set to "teammate: <op>" (or bare
      // "teammate" on a run-level error, where no op ever resolved).
      const op = String(input.op ?? '').trim() ||
        ((st.title ?? '').match(/^teammate:\s*(\w+)/)?.[1] ?? '');
      const target = op === 'spawn'
        ? String(input.name ?? '')
        : op === 'wait'
          ? (Array.isArray(input.handles) && input.handles.length > 0
            ? (input.handles as unknown[]).filter(Boolean).join(', ')
            : 'all spawned')
          : String(input.handle ?? '');
      let arg = '';
      if (op === 'spawn' && typeof input.prompt === 'string' && input.prompt.trim()) {
        const pr = input.prompt.trim().replace(/\s+/g, ' ');
        arg = pr.length > 56 ? pr.slice(0, 53) + '…' : pr;
      } else if (op === 'wait' && Number(input.timeout) > 0) {
        arg = `${input.timeout}s cap`;
      }
      const t = st.time;
      // A settled line's span from its own timestamps; a running one reads the
      // shared ticker. No clock where the tool never stamped a start.
      const ms = t?.start != null
        ? (t.end ?? (st.status === 'running' ? ticker.now() : undefined) ?? 0) - t.start
        : null;
      let ledClass = '';
      let stateClass = '';
      let stateLabel = '';
      switch (st.status) {
        case 'running':
          ledClass = 'run'; stateClass = 'run';
          stateLabel = ms != null && ms >= 0 ? `${formatDuration(ms, false)} ▸ running` : 'running';
          break;
        case 'completed':
          ledClass = 'done'; stateClass = 'done';
          stateLabel = ms != null && ms >= 0 ? `${formatDuration(ms, false)} ✓` : '✓';
          break;
        case 'error':
          ledClass = 'err'; stateClass = 'err';
          stateLabel = ms != null && ms >= 0 ? `${formatDuration(ms, false)} ✗` : '✗';
          break;
        case 'denied':
          ledClass = 'warn'; stateClass = 'warn';
          stateLabel = 'denied';
          break;
        default:
          ledClass = ''; stateClass = 'pend';
          stateLabel = 'queued';
      }
      return { status: st.status, op, target, arg, ledClass, stateClass, stateLabel, state: st };
    });
  });


  const barLabel = () => {
    const l = lines();
    const seg: string[] = [];
    const running = l.filter((x) => x.status === 'running').length;
    const pending = l.filter((x) => x.status === 'pending').length;
    const done = l.filter((x) => x.status === 'completed').length;
    const err = l.filter((x) => x.status === 'error').length;
    const denied = l.filter((x) => x.status === 'denied').length;
    if (running > 0) seg.push(`${running} working`);
    if (done > 0) seg.push(`${done} done`);
    if (pending > 0) seg.push(`${pending} queued`);
    if (err > 0) seg.push(`${err} error${err === 1 ? '' : 's'}`);
    if (denied > 0) seg.push(`${denied} denied`);
    return seg.length > 0 ? `teammates · ${seg.join(' · ')}` : 'teammates';
  };

  // The bar's right-hand clock: the pane's span, start of the earliest line to
  // the latest settled end — or now, while any line still runs.
  const clockLabel = () => {
    let min = Infinity;
    let max = 0;
    for (const l of lines()) {
      const t = l.state.time;
      if (t?.start == null) continue;
      min = Math.min(min, t.start);
      if (l.status === 'running') max = Math.max(max, ticker.now());
      else if (t.end != null) max = Math.max(max, t.end);
    }
    if (min === Infinity || max <= min) return '';
    return formatDuration(max - min, false);
  };

  return (
    <div class="teammate-pane my-1.5">
      <div class="tp-bar">
        <span class="tp-btn on" />
        <span class="tp-btn" />
        <span class="tp-btn" />
        <span class="tp-title">{barLabel()}</span>
        <Show when={clockLabel()}>
          <span class="tp-clock">{clockLabel()}</span>
        </Show>
      </div>
      <Index each={lines()}>
        {(l, i) => (
          <div class="tp-line">
            <span class={`tp-led ${l().ledClass}`} />
            <span class="tp-cmd">{l().op ? `teammate:${l().op}` : 'teammate'}</span>
            <Show when={l().target}>
              <span class="tp-arrow" aria-hidden="true">→</span>
              <span class="tp-name">{l().target}</span>
            </Show>
            <Show when={l().arg}>
              <span class="tp-arg">· {l().arg}</span>
            </Show>
            <span class="tp-rail">
              <Show when={l().status === 'running'}>
                <i style={{ 'animation-delay': `${(-i * 0.45).toFixed(2)}s` }} />
              </Show>
            </span>
            <span class={`tp-state ${l().stateClass}`}>{l().stateLabel}</span>
          </div>
        )}
      </Index>
    </div>
  );
}

function CodeBlock(props: { label: string; text: string; maxHeight: number }) {
  const [wrap, setWrap] = createSignal(true);
  const [copied, setCopied] = createSignal(false);
  const [expanded, setExpanded] = createSignal(false);
  let copyTimer: ReturnType<typeof setTimeout>;

  // Approximate overflow test: the clamp only earns a toggle when the text
  // really spills past it. The line count catches dense output, the byte floor
  // catches a few very long lines that wrap past the visible box.
  const canExpand = () => props.text.split('\n').length > 12 || props.text.length > 1200;

  const handleCopy = (e: MouseEvent) => {
    e.stopPropagation();
    if (!props.text) return;
    navigator.clipboard.writeText(props.text).then(() => {
      setCopied(true);
      clearTimeout(copyTimer);
      copyTimer = setTimeout(() => setCopied(false), 1500);
    }).catch(() => {});
  };

  return (
    <div class="relative group/code rounded-md border border-[color:var(--border-subtle)] bg-card overflow-hidden w-full min-w-0">
      <div class="flex items-center justify-between px-2 py-0.5 border-b border-[color:var(--border-subtle)] bg-background/40">
        <span class="text-micro uppercase tracking-[0.08em] text-[color:var(--text-muted)] font-medium">{props.label}</span>
        <div class="flex items-center gap-1">
          <button
            type="button"
            onClick={(e) => { e.stopPropagation(); setWrap(!wrap()); }}
            title={wrap() ? 'Disable word wrap' : 'Enable word wrap'}
            class={`h-6 pointer-coarse:h-10 px-1.5 rounded text-micro font-medium transition flex items-center gap-1
              ${wrap()
                ? 'text-[color:var(--accent-ink)] bg-[color:var(--accent-soft)] hover:bg-[color:var(--accent-soft)]'
                : 'text-[color:var(--text-tertiary)] hover:text-foreground hover:bg-accent-surface'
              }`}
          >
            <svg class="w-3 h-3" fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="2">
              <path stroke-linecap="round" stroke-linejoin="round" d="M3 6h18M3 12h12a3 3 0 010 6h-3m0 0l3-3m-3 3l3 3M3 18h6" />
            </svg>
            {wrap() ? 'Wrapped' : 'Wrap'}
          </button>
          <button
            type="button"
            onClick={handleCopy}
            title="Copy"
            class={`h-6 pointer-coarse:h-10 px-1.5 rounded text-micro font-medium transition flex items-center gap-1
              ${copied()
                ? 'text-emerald-300 bg-emerald-500/10'
                : 'text-[color:var(--text-tertiary)] hover:text-foreground hover:bg-accent-surface'
              }`}
          >
            <Show
              when={copied()}
              fallback={
                <svg class="w-3 h-3" fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="2">
                  <path stroke-linecap="round" stroke-linejoin="round" d="M9 5H7a2 2 0 00-2 2v12a2 2 0 002 2h10a2 2 0 002-2V7a2 2 0 00-2-2h-2M9 5a2 2 0 002 2h2a2 2 0 002-2M9 5a2 2 0 012-2h2a2 2 0 012 2" />
                </svg>
              }
            >
              <svg class="w-3 h-3" fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="2.5">
                <path stroke-linecap="round" stroke-linejoin="round" d="M5 13l4 4L19 7" />
              </svg>
            </Show>
            {copied() ? 'Copied' : 'Copy'}
          </button>
          <Show when={canExpand()}>
            <button
              type="button"
              onClick={(e) => { e.stopPropagation(); setExpanded(!expanded()); }}
              title={expanded() ? 'Collapse block' : 'Expand block'}
              aria-label={expanded() ? 'Collapse block' : 'Expand block'}
              class="h-6 pointer-coarse:h-10 px-1.5 rounded text-micro font-medium transition flex items-center gap-1 text-[color:var(--text-tertiary)] hover:text-foreground hover:bg-accent-surface"
            >
              <svg class="w-3 h-3" fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="2">
                <path stroke-linecap="round" stroke-linejoin="round" d={expanded() ? 'M18 15l-6-6-6 6' : 'M6 9l6 6 6-6'} />
              </svg>
              {expanded() ? 'Collapse' : 'Expand'}
            </button>
          </Show>
        </div>
      </div>
      <pre
        tabindex="0"
        aria-label={`${props.label} block`}
        class={`text-micro text-muted-foreground font-mono leading-[1.6] p-2.5 overflow-y-auto
          focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-[-2px] focus-visible:outline-[color:var(--accent-ring)]
          ${wrap() ? 'whitespace-pre-wrap break-words overflow-x-hidden' : 'whitespace-pre overflow-x-auto'}`}
        style={{ 'max-height': expanded() ? '70vh' : `${props.maxHeight}px` }}
      >
        {props.text}
      </pre>
    </div>
  );
}

function ImagePartDisplay(props: { data: ImagePartData }) {
  const [expanded, setExpanded] = createSignal(false);
  const src = () => `data:${props.data.mediaType};base64,${props.data.data}`;
  const name = () => props.data.name || 'image';

  return (
    <div class="my-2">
      <button
        type="button"
        onClick={() => setExpanded(!expanded())}
        class="block rounded-lg overflow-hidden border border-[color:var(--border-subtle)] transition-all"
      >
        <img
          src={src()}
          alt={name()}
          class={`object-contain bg-black/20 ${expanded() ? 'max-h-[500px] w-auto max-w-full' : 'h-24 w-auto max-w-full'}`}
        />
      </button>
    </div>
  );
}

function ReasoningPartDisplay(props: { data: ReasoningPartData }) {
  const [expanded, setExpanded] = createSignal(false);
  // A block can legitimately carry no text: safety-redacted reasoning, or a
  // model whose thinking display is withheld. There is nothing to reveal, so
  // the row says so rather than offering a drawer that opens on nothing.
  const text = () => props.data.text ?? '';
  const hasText = () => text().length > 0;
  const charCount = () => text().length;
  const isLong = () => charCount() > 500;

  return (
    <div class="my-1.5">
      <button
        type="button"
        disabled={!hasText()}
        aria-expanded={hasText() ? expanded() : undefined}
        onClick={() => hasText() && setExpanded(!expanded())}
        class="reasoning-toggle flex items-center gap-1.5 text-meta h-7 pointer-coarse:h-10 px-2 rounded-md transition-colors"
      >
        <Show when={hasText()}>
          <svg
            class={`w-2.5 h-2.5 transition-transform duration-200 ${expanded() ? 'rotate-90' : ''}`}
            fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="3"
          >
            <path stroke-linecap="round" stroke-linejoin="round" d="M9 5l7 7-7 7" />
          </svg>
        </Show>
        <svg class="w-3 h-3" fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="1.8">
          <path stroke-linecap="round" stroke-linejoin="round" d="M12 3v1m0 16v1m9-9h-1M4 12H3m15.364-6.364l-.707.707M6.343 17.657l-.707.707m12.728 0l-.707-.707M6.343 6.343l-.707-.707M16 12a4 4 0 11-8 0 4 4 0 018 0z" />
        </svg>
        <span class="font-medium">Thought</span>
        <Show when={isLong()}>
          <span class="reasoning-count text-micro font-mono tabular-nums ml-0.5">
            {charCount().toLocaleString()} chars
          </span>
        </Show>
        <Show when={!hasText()}>
          <span class="reasoning-count text-micro ml-0.5">not shown</span>
        </Show>
      </button>
      <Show when={expanded() && hasText()}>
        <div class="reveal">
          <div>
            <div class="reasoning-body ml-[1.15rem] mt-1.5 pl-3 text-meta text-[color:var(--text-tertiary)] whitespace-pre-wrap break-words leading-[1.65] max-h-[400px] overflow-y-auto">
              {text()}
            </div>
          </div>
        </div>
      </Show>
    </div>
  );
}

function parsePartData<T>(raw: unknown): T {
  if (typeof raw === 'string') {
    try { return JSON.parse(raw) as T; } catch { return {} as T; }
  }
  return (raw ?? {}) as T;
}

const MAX_STRINGIFY_LEN = 200_000;

function safeStringify(obj: any): string {
  try {
    const s = JSON.stringify(obj, null, 2);
    return s.length > MAX_STRINGIFY_LEN ? s.slice(0, MAX_STRINGIFY_LEN) + '\n… (truncated)' : s;
  } catch {
    return '[unable to display]';
  }
}

function PartDisplay(props: { part: Part }) {
  return (
    <>
      <Show when={props.part.type === 'text'}>
        <TextPartDisplay data={parsePartData<TextPartData>(props.part.data)} />
      </Show>
      <Show when={props.part.type === 'image'}>
        <ImagePartDisplay data={parsePartData<ImagePartData>(props.part.data)} />
      </Show>
      <Show when={props.part.type === 'tool'}>
        <ToolPartDisplay data={parsePartData<ToolPartData>(props.part.data)} />
      </Show>
      <Show when={props.part.type === 'reasoning'}>
        <ReasoningPartDisplay data={parsePartData<ReasoningPartData>(props.part.data)} />
      </Show>
      <Show when={props.part.type === 'agent'}>
        <AgentPart data={parsePartData<AgentPartData>(props.part.data)} createdAt={props.part.createdAt} />
      </Show>
    </>
  );
}

// A board receipt (display-only, agent parts only) is a quiet quoted block on
// the transcript, not something the user said: no accent bubble, no copy/notes
// actions, no "steered mid-turn" label. It keeps data-role="user" and the
// entrance animation so the virtualized row is measured and spaced exactly as
// before; only the block inside differs.
function ReceiptMessage(props: { msg: MessageWithParts }) {
  return (
    <div data-role="user" data-receipt class="animate-msg-in min-w-0">
      <Index each={props.msg.parts}>
        {(part) => <PartDisplay part={part()} />}
      </Index>
    </div>
  );
}

export function UserMessage(props: { msg: MessageWithParts }) {
  return (
    <Show when={!isBareReceipt(props.msg.info.displayOnly, props.msg.parts)} fallback={<ReceiptMessage msg={props.msg} />}>
      <UserBubble msg={props.msg} />
    </Show>
  );
}

function UserBubble(props: { msg: MessageWithParts }) {
  const timestamp = () => formatTime(props.msg.info.createdAt);
  const [expanded, setExpanded] = createSignal(false);
  // Seeded below from likelyOverflow() once it exists; the ResizeObserver
  // corrects it on first observation (and on every later resize).
  const [overflow, setOverflow] = createSignal(false);
  const [sendingToNote, setSendingToNote] = createSignal(false);
  const [noteSaved, setNoteSaved] = createSignal(false);
  const [copied, setCopied] = createSignal(false);
  let copyTimer: ReturnType<typeof setTimeout>;
  const noteCtx = useNote();
  const sessionCtx = useSession();
  let contentRef: HTMLDivElement | undefined;

  const userText = () => {
    for (const p of props.msg.parts) {
      if (p.type === 'text') {
        const d = parsePartData<TextPartData>(p.data);
        if (d.text) return d.text;
      }
    }
    return '';
  };

  const handleSendToNotes = async (e: MouseEvent) => {
    e.stopPropagation();
    const text = userText();
    if (!text || sendingToNote()) return;
    setSendingToNote(true);
    try {
      const model = sessionCtx.selectedModel();
      const sessionId = sessionCtx.activeSession()?.id;
      await noteCtx.createNote(text, model, sessionId, window.innerWidth, window.innerHeight, sessionCtx.selectedProvider());
      setNoteSaved(true);
      setTimeout(() => setNoteSaved(false), 2000);
    } catch (err) {
      console.error('send to notes failed:', err);
    } finally {
      setSendingToNote(false);
    }
  };

  const handleCopy = (e: MouseEvent) => {
    e.stopPropagation();
    const text = userText();
    if (!text) return;
    navigator.clipboard.writeText(text).then(() => {
      setCopied(true);
      clearTimeout(copyTimer);
      copyTimer = setTimeout(() => setCopied(false), 2000);
    }).catch(() => {});
  };

  // Clamp height for ~5 lines of chat text (5 × 1.65 line-height × 15px ≈ 124px
  // + vertical padding). Long pastes collapse; ordinary prompts never do.
  const CLAMP_HEIGHT = 140;

  // Cheap first-paint guess at overflow, from characters alone: ~5 lines are
  // visible and a chat line averages ~70 chars at this width, so 600 chars is
  // safely over the clamp. Seeding the signal with it puts the Show more
  // button in place from the first paint for long prompts (instead of it
  // popping in a frame later and changing the row height), and the observer
  // below only has to correct the edge cases — a prompt with long unbreakable
  // words, a narrow phone column, an image part.
  const likelyOverflow = createMemo(() => {
    let chars = 0;
    for (const p of props.msg.parts) {
      if (p.type !== 'text') continue;
      const d = parsePartData<TextPartData>(p.data);
      if (d.text) chars += d.text.length;
    }
    return chars > 600;
  });
  setOverflow(likelyOverflow());

  // A ResizeObserver replaces the old double-rAF scrollHeight measurement:
  // the callback fires once per mount and per size change, never per flick
  // through the virtual list (scrolling does not resize bubble content).
  // Reading scrollHeight in it is same-frame layout, but only on those rare
  // deliveries. Wired in the ref callback — the element exists there, before
  // first paint — and disconnected on unmount.
  const measureOverflow = () => {
    if (!contentRef) return;
    // While expanded the clamp is lifted, so a measurement now would always say
    // "no overflow" and hide the very button that restores the clamp. Keep the
    // last result measured while collapsed.
    if (expanded()) return;
    setOverflow(contentRef.scrollHeight > CLAMP_HEIGHT + 1);
  };

  let overflowObserver: ResizeObserver | undefined;
  const observeContent = (el: HTMLDivElement) => {
    contentRef = el;
    overflowObserver?.disconnect();
    overflowObserver = undefined;
    if (!window.ResizeObserver) {
      // No observer (ancient engine): one deferred measurement, as before.
      requestAnimationFrame(measureOverflow);
      return;
    }
    overflowObserver = new ResizeObserver(measureOverflow);
    overflowObserver.observe(el);
  };
  onCleanup(() => overflowObserver?.disconnect());

  return (
    <div data-role="user" class="flex justify-end animate-msg-in group">
      <div class="max-w-[92%] sm:max-w-[82%] flex flex-col items-end min-w-0">
        <div class="relative min-w-0 max-w-full">
          <div
            ref={observeContent}
            classList={{
              // border-default rather than -subtle: with a neutral custom accent
              // the tint alone is nearly invisible, and the bubble still has to
              // read as a bubble.
              'rounded-2xl px-3.5 py-2 border border-border min-w-0 max-w-full break-words': true,
              'overflow-hidden': !expanded(),
            }}
            style={{
              // The accent tint is layered over the elevated surface rather than
              // painted as a stripe, so a re-themed accent recolours the whole
              // bubble instead of leaving a mismatched edge.
              background: 'linear-gradient(var(--accent-soft), var(--accent-soft)) var(--bg-elevated)',
              ...(!expanded() ? { 'max-height': `${CLAMP_HEIGHT}px` } : {}),
            }}
          >
            <Index each={props.msg.parts}>
              {(part) => <PartDisplay part={part()} />}
            </Index>
          </div>
          {/* Bottom fade to indicate truncated content */}
          <Show when={!expanded() && overflow()}>
            <div class="absolute bottom-0 left-0 right-0 h-9 pointer-events-none rounded-b-2xl"
              style={{ background: 'linear-gradient(to top, var(--bg-elevated) 15%, transparent 100%)' }}
            />
          </Show>
        </div>
        <Show when={overflow() || expanded()}>
          <button
            type="button"
            onClick={() => setExpanded(!expanded())}
            class="text-micro text-[color:var(--text-tertiary)] hover:text-muted-foreground mt-1 mr-1 inline-flex items-center pointer-coarse:min-h-10 transition-colors"
          >
            {expanded() ? 'Show less' : 'Show more'}
          </button>
        </Show>

        {/* Receipt line. The delivery state and the time stay visible — a
            receipt you have to hover to read is not a receipt — while the
            actions beside them still appear only on hover, so a turn is never
            framed by a row of buttons competing with the message itself. */}
        <div class="flex items-center justify-end gap-0.5 mt-0.5 -mr-1 h-7">
          <div class="flex items-center gap-0.5
                      opacity-0 group-hover:opacity-100 focus-within:opacity-100
                      pointer-coarse:opacity-100 transition-opacity duration-200">
          <Show when={userText()}>
            <button
              type="button"
              onClick={handleCopy}
              title={copied() ? 'Copied' : 'Copy message'}
              aria-label="Copy message"
              class="icon-btn"
              classList={{ 'text-emerald-400': copied() }}
            >
              <Show when={copied()} fallback={
                <svg class="w-3.5 h-3.5" fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="1.8">
                  <path stroke-linecap="round" stroke-linejoin="round" d="M8 16H6a2 2 0 01-2-2V6a2 2 0 012-2h8a2 2 0 012 2v2m-6 12h8a2 2 0 002-2v-8a2 2 0 00-2-2h-8a2 2 0 00-2 2v8a2 2 0 002 2z" />
                </svg>
              }>
                <svg class="w-3.5 h-3.5" fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="2.4">
                  <path stroke-linecap="round" stroke-linejoin="round" d="M5 13l4 4L19 7" />
                </svg>
              </Show>
            </button>
          </Show>
          <Show when={userText()}>
            <button
              type="button"
              onClick={handleSendToNotes}
              disabled={sendingToNote()}
              title={noteSaved() ? 'Saved to Notes' : 'Save to Notes'}
              aria-label="Save to Notes"
              class="icon-btn"
              classList={{ 'text-emerald-400': noteSaved(), 'opacity-60': sendingToNote() }}
            >
              <Show when={noteSaved()} fallback={
                <svg class="w-3.5 h-3.5" fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="1.8">
                  <path stroke-linecap="round" stroke-linejoin="round" d="M19.5 14.25v-2.625a3.375 3.375 0 00-3.375-3.375h-1.5A1.125 1.125 0 0113.5 7.125v-1.5a3.375 3.375 0 00-3.375-3.375H8.25m0 12.75h7.5m-7.5 3H12M10.5 2.25H5.625c-.621 0-1.125.504-1.125 1.125v17.25c0 .621.504 1.125 1.125 1.125h12.75c.621 0 1.125-.504 1.125-1.125V11.25a9 9 0 00-9-9z" />
                </svg>
              }>
                <svg class="w-3.5 h-3.5" fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="2.4">
                  <path stroke-linecap="round" stroke-linejoin="round" d="M5 13l4 4L19 7" />
                </svg>
              </Show>
            </button>
          </Show>
          </div>
          <span class="text-micro text-[color:var(--text-muted)] tabular-nums ml-1 mr-1">{timestamp()}</span>
          {/* Guidance reads as an ordinary message otherwise, and it is not one:
              it was injected into a turn already in flight rather than starting
              its own, and it is deliberately absent from what the model is sent
              on later turns. Saying so is what stops the transcript implying a
              request-and-reply that never happened. */}
          <Show when={props.msg.info.displayOnly}>
            <span
              class="text-micro text-[color:var(--text-muted)] ml-1 mr-1 italic"
              title="Sent while the agent was working. It was delivered to the model as part of the turn already running, so it is not a turn of its own."
            >
              steered mid-turn
            </span>
          </Show>
          <DeliveryTicks msg={props.msg} />
        </div>
      </div>
    </div>
  );
}

export function AssistantMessage(props: { msg: MessageWithParts; compact?: boolean; final?: boolean }) {

  // A compact turn keeps only what the reader asked for: the answer's own text
  // on the turn's final message, the questions the agent blocked on, teammate
  // panes and images. Tool calls and reasoning fold into the activity line.
  const visibleParts = createMemo(() => {
    if (!props.compact) return props.msg.parts;
    return props.msg.parts.filter((part) => {
      if (part.type === 'reasoning') return false;
      if (part.type === 'tool') {
        const data = parsePartData<ToolPartData>(part.data);
        return data?.tool === 'ask_user' || data?.tool === 'teammate';
      }
      if (part.type === 'text') return !!props.final;
      return true;
    });
  });

  // A turn with no finish reason and no error is still being written. When its
  // trailing part is text we mark the container so a caret rides the end of the
  // prose — the one signal that separates "still writing" from "answered in one
  // short line", which a spinner somewhere else on screen cannot give.
  const isStreaming = () => !props.msg.info.finish && !props.msg.info.error;
  const streamingText = () => {
    if (!isStreaming()) return false;
    const parts = props.msg.parts;
    return parts.length > 0 && parts[parts.length - 1].type === 'text';
  };


  // The segment list re-runs on every fresh message object — once per streamed
  // token batch, since the transcript's merge replaces the whole message —
  // while the fold depends only on which parts are teammate calls and in what
  // runs. Stitch the fresh segments to the previous ones wherever every part
  // reference inside still matches (samePaneSegment), the same
  // identity-preserving trick mergeTranscript plays, so Solid's Index
  // re-renders only the segment whose parts actually changed and TeammatePane
  // does not re-read every tool part on each tick.
  const segments = createMemo<PaneSegment[]>((prev) => {
    const fresh = teammateSegments(visibleParts());
    if (!prev) return fresh;
    const out: PaneSegment[] = [];
    let reused = 0;
    for (let i = 0; i < fresh.length; i++) {
      const prior = prev[i];
      if (prior && samePaneSegment(prior, fresh[i])) {
        out.push(prior);
        reused++;
      } else {
        out.push(fresh[i]);
      }
    }
    return reused === prev.length && reused === out.length ? prev : out;
  });

  return (
    // The assistant answer runs the full width of the reading column with no
    // avatar or name plate. Repeating a badge on every turn costs a line of
    // vertical space and ~2rem of horizontal space per message and tells the
    // reader nothing they cannot see from the alignment of the user's bubble.
    <div data-role="assistant" class="animate-msg-in group">
      <div class="min-w-0">
        <div class="space-y-1 min-w-0 overflow-hidden" classList={{ 'msg-streaming': streamingText() }}>
          <Index each={segments()}>
            {(seg) => (
              <>
                <Show when={seg().kind === 'teammates'}>
                  <TeammatePane parts={(seg() as { kind: 'teammates'; parts: Part[] }).parts} />
                </Show>
                <Show when={seg().kind === 'part'}>
                  <PartDisplay part={(seg() as { kind: 'part'; part: Part }).part} />
                </Show>
              </>
            )}
          </Index>

          <Show when={props.msg.parts.length === 0 && props.msg.info.finish && !props.msg.info.error}>
            <div class="text-ui text-[color:var(--text-tertiary)] italic">No response</div>
          </Show>
        </div>

        <Show when={props.msg.info.error}>
          <div class="mt-2 text-meta text-red-300 bg-red-950/30 border border-red-800/40 rounded-md px-3 py-2 break-words">
            <span class="font-medium">Error:</span> {props.msg.info.error}
          </div>
        </Show>

        <Show when={props.msg.info.interrupted}>
          {(interrupted) => <ResumeBanner interruption={interrupted()} />}
        </Show>

        {/* The model hit its output ceiling mid-answer. The loop treats this as
            a terminal state and stops, which without a notice reads as the
            answer simply ending — the reply is truncated, not complete. */}
        <Show when={props.msg.info.finish === 'length' || props.msg.info.finish === 'max_tokens'}>
          <div class="mt-2 text-meta text-amber-300 bg-amber-950/30 border border-amber-700/40 rounded-md px-3 py-1.5 flex items-center gap-1.5">
            <svg class="w-3.5 h-3.5 shrink-0" fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="2">
              <path stroke-linecap="round" stroke-linejoin="round" d="M12 9v3.75m-9.303 3.376c-.866 1.5.217 3.374 1.948 3.374h14.71c1.73 0 2.813-1.874 1.948-3.374L13.949 3.378c-.866-1.5-3.032-1.5-3.898 0L2.697 16.126zM12 15.75h.007v.008H12v-.008z" />
            </svg>
            <span>Response truncated — the model hit its output token limit. Ask it to continue.</span>
          </div>
        </Show>

        <Show when={props.msg.info.finish === 'aborted'}>
          <div class="mt-2 text-meta text-amber-300 bg-amber-950/30 border border-amber-700/40 rounded-md px-3 py-1.5 flex items-center gap-1.5">
            <svg class="w-3.5 h-3.5 shrink-0" fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="2">
              <path stroke-linecap="round" stroke-linejoin="round" d="M18.364 18.364A9 9 0 005.636 5.636m12.728 12.728A9 9 0 015.636 5.636m12.728 12.728L5.636 5.636" />
            </svg>
            <span>Generation cancelled</span>
          </div>
        </Show>

        <Show when={!props.compact}>
          <TurnFooter msg={props.msg} />
        </Show>
      </div>
    </div>
  );
}

// The turn's closing row: the latency reading, the skills and MCP servers the
// turn reached for, the continuity pills (memory written, summary generated),
// the copy action and the time it landed. Shared by the
// ordinary assistant message and by the compact turn, where it must stay at the
// very bottom — below the changed-files footer.
export function TurnFooter(props: { msg: MessageWithParts }) {
  const timestamp = () => formatTime(props.msg.info.createdAt);
  const [copied, setCopied] = createSignal(false);
  let copyTimer: ReturnType<typeof setTimeout>;

  // The visible figure is the model's latency alone. Everything that explains a
  // slow one — ogcode's prompt building and compaction, a stream that had to be
  // reopened, whether the model thought before it wrote — lives in the tooltip,
  // because those are questions asked after the fact.
  const ttftTitle = () => {
    const d = props.msg.info.delivery;
    if (!d?.ttftMs) return '';
    const parts = [`Model answered in ${formatLatency(d.ttftMs)}`];
    if (d.firstTokenKind && d.firstTokenKind !== 'text') parts.push(`starting with ${d.firstTokenKind}`);
    if (d.queuedMs) parts.push(`${formatLatency(d.queuedMs)} spent before the request left`);
    if (d.attempts && d.attempts > 1) parts.push(`${d.attempts} connection attempts`);
    return parts.join(' · ');
  };
  // What the turn actually reached for — the skills it loaded and the MCP
  // servers it called — named the way the agent names them. Empty on a turn
  // that used neither and on messages written before the fields existed.
  const skillsUsed = () => props.msg.info.skills ?? [];
  const mcpServersUsed = () => props.msg.info.mcpServers ?? [];
  const skillTitle = () => `Skills loaded: ${skillsUsed().join(', ')}`;
  const mcpTitle = () => `MCP servers called: ${mcpServersUsed().join(', ')}`;
  // What the turn's background continuity writers left on disk, stamped by
  // each writer as it landed (MessageInfo.continuity). Absent on turns
  // written before the stamps existed and — per half — until that writer
  // lands, so each pill appears the moment its record does and stays.
  const continuity = () => props.msg.info.continuity;
  // continuityLanded rides only on a writer's message.updated frame and
  // carries both halves: whichever frame survives a burst drop teaches the
  // footer both landings.
  const landed = () => props.msg.info.continuityLanded;
  const memoryStamp = () => continuity()?.memoryAt ?? landed()?.memoryAt ?? 0;
  const summaryStamp = () => continuity()?.summarizedAt ?? landed()?.summarizedAt ?? 0;
  const memoryTitle = () => `Turn memory written ${formatTime(memoryStamp())}`;
  const summaryTitle = () => `Turn summary generated ${formatTime(summaryStamp())}`;

  // Most assistant turns in a long run are a single tool call with no prose.
  // Reserving the hover action bar under those added ~28px of dead space per
  // turn — the main reason a run of tool calls looked so airy — and offered a
  // Copy button with nothing to copy.
  const hasText = () => props.msg.parts.some(
    (p) => p.type === 'text' && (parsePartData<TextPartData>(p.data).text || '').trim().length > 0
  );

  const handleCopy = () => {
    const text = props.msg.parts
      .filter((p) => p.type === 'text')
      .map((p) => parsePartData<TextPartData>(p.data).text || '')
      .join('\n\n');
    if (!text) return;
    navigator.clipboard.writeText(text).then(() => {
      setCopied(true);
      clearTimeout(copyTimer);
      copyTimer = setTimeout(() => setCopied(false), 2000);
    }).catch(() => {});
  };

  return (
    <Show when={props.msg.info.finish && hasText()}>
      <div class="mt-1 flex flex-wrap items-center gap-x-0.5 gap-y-1 -ml-1.5 min-h-7">
        {/* Time to first token: how long the model took to start answering,
            measured from when the request left for the provider. Rendered
            only once the turn has finished, so the figure never ticks.
            Leads the row so it never sits behind the hover-only copy
            button's reserved width. The row's -ml-1.5 aligns the copy
            button's glyph, which carries the icon-btn's own inline padding;
            the reading is bare text, so it compensates with a matching
            ml-1.5 to sit on the message's text edge like every paragraph. */}
        <Show when={props.msg.info.delivery?.ttftMs}>
          {(ttft) => (
            <span
              class="text-micro text-[color:var(--text-tertiary)] tabular-nums ml-1.5"
              title={ttftTitle()}
            >
              {formatLatency(ttft())} to first token
            </span>
          )}
        </Show>
        <Show when={skillsUsed().length > 0 || mcpServersUsed().length > 0 || memoryStamp() > 0 || summaryStamp() > 0}>
          <span class="turn-usage ml-2">
            <Show when={skillsUsed().length > 0}>
              <span class="tu-chip tu-skills" title={skillTitle()}>
                <svg class="tu-ico" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" aria-hidden="true">
                  <path stroke-linecap="round" stroke-linejoin="round" d="M9.813 15.904L9 18.75l-.813-2.846a4.5 4.5 0 00-3.09-3.09L2.25 12l2.846-.813a4.5 4.5 0 003.09-3.09L9 5.25l.813 2.846a4.5 4.5 0 003.09 3.09L15.75 12l-2.846.813a4.5 4.5 0 00-3.09 3.09zM18.259 8.715L18 9.75l-.259-1.035a3.375 3.375 0 00-2.455-2.456L14.25 6l1.036-.259a3.375 3.375 0 002.455-2.456L18 2.25l.259 1.035a3.375 3.375 0 002.456 2.456L21.75 6l-1.035.259a3.375 3.375 0 00-2.456 2.456z" />
                </svg>
                <span class="tu-kind">{skillsUsed().length === 1 ? 'skill' : 'skills'}</span>
                <span class="tu-names">{skillsUsed().join(', ')}</span>
              </span>
            </Show>
            <Show when={mcpServersUsed().length > 0}>
              <span class="tu-chip tu-mcp" title={mcpTitle()}>
                <svg class="tu-ico" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" aria-hidden="true">
                  <path stroke-linecap="round" stroke-linejoin="round" d="M2.25 15a4.5 4.5 0 004.5 4.5H18a3.75 3.75 0 001.332-7.257 3 3 0 00-3.758-3.848 5.25 5.25 0 00-10.233 2.33A4.502 4.502 0 002.25 15z" />
                </svg>
                <span class="tu-kind">MCP</span>
                <span class="tu-names">{mcpServersUsed().join(', ')}</span>
              </span>
            </Show>
            <Show when={memoryStamp() > 0}>
              <span class="tu-chip tu-memory" title={memoryTitle()}>
                <svg class="tu-ico" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" aria-hidden="true">
                  <path stroke-linecap="round" stroke-linejoin="round" d="M12 6.042A8.967 8.967 0 006 3.75c-1.052 0-2.062.18-3 .512v14.25A8.987 8.987 0 016 18c2.305 0 4.408.867 6 2.292m0-14.25a8.966 8.966 0 016-2.292c1.052 0 2.062.18 3-.512v14.25A8.987 8.987 0 0018 18a8.966 8.966 0 00-6-2.292m0-14.25v14.25" />
                </svg>
                <span class="tu-kind">memory</span>
                <span class="tu-names">written</span>
              </span>
            </Show>
            <Show when={summaryStamp() > 0}>
              <span class="tu-chip tu-summary" title={summaryTitle()}>
                <svg class="tu-ico" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" aria-hidden="true">
                  <path stroke-linecap="round" stroke-linejoin="round" d="M9 12h3.75M9 15h3.75M9 18h3.75m3 .75H18a2.25 2.25 0 002.25-2.25V6.108c0-1.135-.845-2.098-1.976-2.192a48.424 48.424 0 00-1.123-.08m-5.801 0c-.065.21-.1.433-.1.664 0 .414.336.75.75.75h4.5a.75.75 0 00.75-.75 2.25 2.25 0 00-.1-.664m-5.8 0A2.251 2.251 0 0113.5 2.25H15c1.012 0 1.867.668 2.15 1.586m-5.8 0c-.376.023-.75.05-1.124.08C9.095 4.01 8.25 4.973 8.25 6.108V8.25m0 0H4.875c-.621 0-1.125.504-1.125 1.125v11.25c0 .621.504 1.125 1.125 1.125h9.75c.621 0 1.125-.504 1.125-1.125V9.375c0-.621-.504-1.125-1.125-1.125H8.25zM6.75 12h.008v.008H6.75v-.008zm0 2.25h.008v.008H6.75v-.008zm0 2.25h.008v.008H6.75v-.008z" />
                </svg>
                <span class="tu-kind">summary</span>
                <span class="tu-names">generated</span>
              </span>
            </Show>
          </span>
        </Show>
        <div class="flex items-center gap-0.5
                    opacity-0 group-hover:opacity-100 focus-within:opacity-100
                    pointer-coarse:opacity-100 transition-opacity duration-200">
          <button
            type="button"
            onClick={handleCopy}
            class="icon-btn"
            classList={{ 'text-emerald-400': copied() }}
            title={copied() ? 'Copied' : 'Copy response'}
            aria-label="Copy response"
          >
            <Show
              when={copied()}
              fallback={
                <svg class="w-3.5 h-3.5" fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="1.8">
                  <path stroke-linecap="round" stroke-linejoin="round" d="M9 5H7a2 2 0 00-2 2v12a2 2 0 002 2h10a2 2 0 002-2V7a2 2 0 00-2-2h-2M9 5a2 2 0 002 2h2a2 2 0 002-2M9 5a2 2 0 012-2h2a2 2 0 012 2" />
                </svg>
              }
            >
              <svg class="w-3.5 h-3.5" fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="2.4">
                <path stroke-linecap="round" stroke-linejoin="round" d="M5 13l4 4L19 7" />
              </svg>
            </Show>
          </button>
          <span class="text-micro text-[color:var(--text-muted)] tabular-nums ml-1">{timestamp()}</span>
        </div>
      </div>
    </Show>
  );
}

// INTERRUPT_LABEL names each failure in the words a user would use, so the
// banner leads with what happened rather than with a status code.
const INTERRUPT_LABEL: Record<InterruptReason, string> = {
  rate_limit: 'Rate limit or quota reached',
  server_error: 'The provider failed',
  network: 'The connection dropped',
  auth: 'The provider rejected the credentials',
  context: 'The conversation outgrew the context window',
  crashed: 'The server stopped mid-turn',
  stalled: 'This turn never finished',
  fatal: 'The request was rejected',
};

// formatWait renders the gap to a unix second as a short phrase, or '' once the
// moment has passed — at which point saying "resume in -3s" would be worse than
// saying nothing.
function formatWait(retryAfter?: number): string {
  if (!retryAfter) return '';
  const sec = Math.round(retryAfter - Date.now() / 1000);
  if (sec <= 0) return '';
  if (sec < 60) return `${sec}s`;
  return `${Math.ceil(sec / 60)}m`;
}

// ResumeBanner offers to pick a broken turn back up.
//
// It is shown for every interruption, not only the resumable ones. A turn that
// cannot be resumed still needs to say so — otherwise the user is left with a
// bare error and no idea whether waiting would have helped, which is the exact
// confusion this feature exists to remove.
function ResumeBanner(props: { interruption: Interruption }) {
  const session = useSession();
  const [busy, setBusy] = createSignal(false);
  const [note, setNote] = createSignal('');
  // Ticks once a second so a countdown does not sit frozen at its initial value.
  const [now, setNow] = createSignal(Date.now());
  const timer = setInterval(() => setNow(Date.now()), 1000);
  onCleanup(() => clearInterval(timer));

  const wait = () => {
    now();
    return formatWait(props.interruption.retryAfter);
  };

  async function onResume() {
    setBusy(true);
    setNote('');
    const result = await session.resume();
    if (!result.resumed) setNote(result.message || 'Nothing to resume.');
    setBusy(false);
  }

  return (
    <div class="mt-2 text-meta text-amber-200 bg-amber-950/30 border border-amber-700/40 rounded-md px-3 py-2">
      <div class="flex items-start gap-2">
        <svg class="w-3.5 h-3.5 shrink-0 mt-0.5" fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="2">
          <path stroke-linecap="round" stroke-linejoin="round" d="M12 9v3.75m9-.75a9 9 0 11-18 0 9 9 0 0118 0zm-9 3.75h.008v.008H12v-.008z" />
        </svg>
        <div class="min-w-0 flex-1">
          <div class="font-medium">{INTERRUPT_LABEL[props.interruption.reason] || 'The turn was interrupted'}</div>
          <Show when={props.interruption.detail}>
            <div class="mt-0.5 text-amber-200 break-words">{props.interruption.detail}</div>
          </Show>
          <Show when={props.interruption.resumable}>
            <div class="mt-2 flex items-center gap-2">
              <button
                type="button"
                class="px-2 py-1 pointer-coarse:min-h-10 pointer-coarse:px-3 inline-flex items-center rounded border border-amber-600/50 bg-amber-900/30 hover:bg-amber-900/50 disabled:opacity-50 disabled:cursor-not-allowed"
                disabled={busy()}
                onClick={onResume}
              >
                {busy() ? 'Resuming…' : 'Resume'}
              </button>
              <Show when={wait()}>
                <span class="text-amber-200">provider asked to wait {wait()}</span>
              </Show>
            </div>
          </Show>
          <Show when={note()}>
            <div class="mt-1.5 text-amber-200">{note()}</div>
          </Show>
        </div>
      </div>
    </div>
  );
}

export default function MessageItem(props: { msg: MessageWithParts }) {
  const isUser = () => props.msg.info.role === 'user';

  return (
    <Show when={isUser()} fallback={<AssistantMessage msg={props.msg} />}>
      <UserMessage msg={props.msg} />
    </Show>
  );
}
