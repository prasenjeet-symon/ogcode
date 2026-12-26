import { useSession } from '../context/session';

// Shazam mode toggle in the composer toolbar, beside the approval-mode
// control — the model's counterpart to Claude Code's Ultra mode: a mode you
// switch from the input box, per session, that changes how the turn runs.
//
//   On  — Shazam: the agent-callable compact_context tool is withheld for
//         this session; earlier steps stay in context and are only ever
//         reclaimed by automatic overflow compaction.
//   Off — normal mode (default): compact_context is offered automatically,
//         so the agent can shed finished work mid-turn itself.
//
// Active state carries the accent tokens plus a soft glow (see
// .shazam-toggle.is-on in index.css) so the engaged mode is visible without
// reading the label; the composer box itself picks up .is-shazam while on.
export default function ShazamToggle() {
  const session = useSession();
  const on = () => session.shazam();

  return (
    <button
      type="button"
      onClick={() => session.setShazam(!on())}
      aria-pressed={on()}
      aria-label={on() ? 'Shazam on' : 'Shazam off'}
      class={`shazam-toggle inline-flex h-8 pointer-coarse:h-12 shrink-0 items-center gap-1.5 rounded-lg border px-2 @min-[640px]:px-2.5 text-meta font-medium transition-all ${
        on()
          ? 'is-on border-[color:var(--accent-fg)] bg-[color:var(--accent-soft)] text-[color:var(--accent-ink)]'
          : 'border-border bg-background text-[color:var(--text-tertiary)] hover:text-muted-foreground'
      }`}
      title={
        on()
          ? 'Shazam on — increases accuracy and consumes slightly more tokens'
          : 'Shazam off — normal mode (turn Shazam on for higher accuracy at slightly higher token cost)'
      }
    >
      <svg class="w-[13px] h-[13px]" fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="1.8" aria-hidden="true">
        <path stroke-linecap="round" stroke-linejoin="round" d="M3.75 13.5l10.5-11.25L12 10.5h8.25L9.75 21.75 12 13.5H3.75z" />
      </svg>
      {/* Icon-only when the composer itself is tight (<640px of container
          width — level with the permission chooser's threshold, so at
          460–640px the chooser is already compact and this label is the one
          thing that yields to keep the toolbar on one row): the bolt +
          on-tint carry the state, and the label lives on the button's
          aria-label/title above. */}
      <span class="hidden @min-[640px]:inline">Shazam</span>
    </button>
  );
}
