// Turn-complete chime: a short two-tone Web Audio ping a tab plays when a
// main session's agent loop exits (DesktopNotificationProvider is the only
// caller). No audio asset — the notes are synthesised from sine oscillators,
// so nothing new ships and nothing has to load before it can sound.
//
// Browsers only allow audio after the page has had a user gesture (autoplay
// policy): an AudioContext created before any interaction starts 'suspended'
// and resume() outside a gesture is refused. The listeners below run from
// module import and wait for the FIRST pointer/keyboard/touch interaction to
// resume the context — from then on chimes work even though loop.done
// arrives gestureless. A tab that never saw a gesture (e.g. reloaded in the
// background and never touched) skips quietly rather than throwing.
//
// A chime is best-effort by design: every failure path here is silent
// suppression, never an error — the desktop notification beside it carries
// the same message for setups where audio can't reach the user.

let ctx: AudioContext | undefined;
let unlockListeners: (() => void)[] | undefined;
let resumeInFlight: Promise<void> | undefined;

function audioContext(): AudioContext | undefined {
  if (ctx) return ctx;
  const Ctor =
    typeof window === 'undefined'
      ? undefined
      : window.AudioContext ??
        (window as unknown as { webkitAudioContext?: typeof AudioContext }).webkitAudioContext;
  if (!Ctor) return undefined;
  ctx = new Ctor();
  return ctx;
}

// Any real interaction unlocks the context. The listeners stay until the
// context is actually running — a resume that fails (throttled, interrupted,
// browser quirk) must not cost the rest of the tab's life: the next gesture
// retries. Only confirm success drops the safety net.
function unlock() {
  const ac = audioContext();
  if (!ac || ac.state === 'running') {
    dropUnlockListeners();
    return;
  }
  if (resumeInFlight) return;
  resumeInFlight = ac
    .resume()
    .then(() => {
      if (ac.state === 'running') dropUnlockListeners();
    })
    .catch(() => {
      // Refused — stay armed so the next gesture retries. Chimes stay
      // best-effort: playTurnDone() skips while suspended, no error surfaces.
    })
    .finally(() => {
      resumeInFlight = undefined;
    });
}

function dropUnlockListeners() {
  if (unlockListeners) {
    for (const off of unlockListeners) off();
    unlockListeners = undefined;
  }
}

if (typeof window !== 'undefined') {
  const events = ['pointerdown', 'keydown', 'touchstart'] as const;
  unlockListeners = events.map((type) => {
    window.addEventListener(type, unlock, { passive: true });
    return () => window.removeEventListener(type, unlock);
  });
}

// Master volume, deliberately low: the chime is a reminder, not an alarm.
const MASTER_GAIN = 0.16;

function note(
  ac: AudioContext,
  master: AudioNode,
  frequency: number,
  start: number,
  duration: number,
) {
  const osc = ac.createOscillator();
  osc.type = 'sine';
  osc.frequency.value = frequency;
  const gain = ac.createGain();
  // Exponential decay so each note fades to silence instead of clicking off.
  gain.gain.setValueAtTime(0.0001, start);
  gain.gain.exponentialRampToValueAtTime(1, start + 0.015);
  gain.gain.exponentialRampToValueAtTime(0.0001, start + duration);
  osc.connect(gain).connect(master);
  osc.start(start);
  osc.stop(start + duration + 0.05);
}

/**
 * Play the turn-done chime. Best effort: silently no-ops when it can't sound.
 * If the context is still suspended (no gesture ever landed, or every resume
 * so far was refused) it attempts one resume — e.g. loop.done arriving in
 * the same user gesture that started the turn — and only plays once running.
 */
export function playTurnDone(): void {
  const ac = audioContext();
  if (!ac) return;
  if (ac.state === 'suspended') {
    // Don't burn the chime yet: kick a resume and try once it settles.
    // If the tab never saw a gesture this stays suspended and we skip.
    (resumeInFlight ??= ac.resume().catch(() => {}))
      .then(() => {
        if (ac.state === 'running') playNotes(ac);
      })
      .finally(() => {
        resumeInFlight = undefined;
      });
    return;
  }
  if (ac.state !== 'running') return;
  playNotes(ac);
}

function playNotes(ac: AudioContext) {
  try {
    const master = ac.createGain();
    master.gain.value = MASTER_GAIN;
    master.connect(ac.destination);
    const t = ac.currentTime;
    // Classic doorbell "ding-dong": high E5 resolves DOWN to C5.
    note(ac, master, 659.26, t, 0.35); // E5 — the "ding"
    note(ac, master, 523.25, t + 0.3, 0.6); // C5 — the "dong"
  } catch {
    // Audio-graph construction can throw on odd platforms; never fatal.
  }
}
