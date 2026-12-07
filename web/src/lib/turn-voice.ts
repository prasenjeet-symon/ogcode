// Spoken turn summary: a voice announcement for a finished turn
// (DesktopNotificationProvider is the only caller, beside the turn chime).
// The configured Settings → Voice engine speaks first: an OpenAI-compatible
// /audio/speech endpoint (Ollama, OpenAI, ElevenLabs) via the server proxy,
// else the browser's built-in speechSynthesis. Endpoint failures fall back to
// the browser voice silently.
//
// Successful turns are announced from the LLM-written briefing the summary
// job publishes as turn.briefing seconds after loop.done (see
// queueTurnAnnouncement/deliverTurnBriefing): a spoken rundown of every key
// point beats a transcript excerpt. Failed turns never get a briefing, so they speak
// immediately; a briefing that never arrives falls back to the excerpt after
// BRIEFING_WAIT_MS — the announcement is late, never lost.
//
// Off by default: `isTurnVoiceEnabled()` reads a localStorage flag the
// Settings → Voice toggle writes. Per-browser storage is deliberate — speech
// is an output-device concern like sidebar width, not a machine-wide theme —
// and it keeps this feature client-only: no API, no config file, no backend.
//
// Best-effort like the chime: every failure path here is silent suppression,
// never an error — the desktop notification beside it carries the same event
// for setups where speech can't reach the user.

import { getMessagesPage, getVoiceTTS, type MessageWithParts, type TextPartData } from '../api/client';

const STORAGE_KEY = 'ogcode-turn-voice-enabled';

// Spoken excerpts and briefings stay bounded: a turn's last message can be a
// full report, so the excerpt is trimmed to a few sentences, and the briefing
// (already a bounded rundown) passes through untouched when it fits — enough
// to carry every key point without reading the transcript aloud.
const MAX_SPEECH_CHARS = 1400;

export function isTurnVoiceEnabled(): boolean {
  try {
    return typeof localStorage !== 'undefined' && localStorage.getItem(STORAGE_KEY) === '1';
  } catch {
    return false;
  }
}

export function setTurnVoiceEnabled(on: boolean): void {
  try {
    if (on) localStorage.setItem(STORAGE_KEY, '1');
    else localStorage.removeItem(STORAGE_KEY);
  } catch {
    /* private mode or storage disabled — voice just stays off */
  }
}

function speechSupported(): boolean {
  return typeof window !== 'undefined' && 'speechSynthesis' in window;
}

// Strip markdown down to speakable prose: code, links and emphasis markers
// sound like garbage through a voice, so they go before the utterance.
function cleanForSpeech(raw: string): string {
  let s = raw.replace(/```[\s\S]*?```/g, ' ');
  s = s.replace(/`([^`]*)`/g, '$1');
  s = s.replace(/!\[([^\]]*)\]\([^)]*\)/g, '$1');
  s = s.replace(/\[([^\]]+)\]\([^)]*\)/g, '$1');
  s = s.replace(/https?:\/\/\S+/g, ' ');
  s = s.replace(/\b[\w.\-]+(?:\/[\w.\-]+)+\b/g, ' ');
  s = s.replace(/(?::\d+(?::\d+)?|\bline \d+\b)/gi, ' ');
  s = s.replace(/^#{1,6}\s+/gm, '');
  s = s.replace(/(\*\*|__)(.*?)\1/g, '$2');
  s = s.replace(/(^|[\s(])[*_~]([^*_~\s][^*_~]*?)__(?=[\s).,;:!?]|$)/g, '$1$2');
  s = s.replace(/(^|[\s(])[*_]([^*_\s][^*_]*?)[*_](?=[\s).,;:!?]|$)/g, '$1$2');
  s = s.replace(/\s+/g, ' ').trim();
  if (s.length <= MAX_SPEECH_CHARS) return s;
  // Prefer a sentence boundary so the summary doesn't stop mid-thought; fall
  // back to a hard cut with an ellipsis when the first sentence runs long.
  const cut = s.slice(0, MAX_SPEECH_CHARS);
  const boundary = Math.max(cut.lastIndexOf('. '), cut.lastIndexOf('! '), cut.lastIndexOf('? '));
  return boundary > MAX_SPEECH_CHARS / 3 ? cut.slice(0, boundary + 1) : `${cut.trimEnd()}…`;
}

// The newest assistant message with real text, oldest-first page walked back
// to front. displayOnly rows are mid-loop guidance already folded into the
// turn — not something to announce.
function lastAssistantText(messages: MessageWithParts[]): string {
  for (let i = messages.length - 1; i >= 0; i--) {
    const m = messages[i];
    if (m.info.role !== 'assistant' || m.info.displayOnly) continue;
    const text = m.parts
      .filter((p) => p.type === 'text')
      .map((p) => (p.data as TextPartData).text ?? '')
      .join('\n')
      .trim();
    if (text) return text;
  }
  return '';
}

// How long a finished turn waits for its LLM briefing before falling back
// to the transcript excerpt. The briefing arrives with the turn summary, which
// has taken about 12 s at the median and 33 s at the 90th percentile; past
// this the excerpt beats holding the line open for a slow model.
const BRIEFING_WAIT_MS = 35_000;

type PendingAnnouncement = {
  title: string;
  timer: ReturnType<typeof setTimeout>;
};

// Turns whose loop.done fired but whose turn.briefing hasn't landed yet.
// Keyed by session: a new turn retires the previous wait — its moment
// passed once the user is already onto the next thing.
const pendingBySession = new Map<string, PendingAnnouncement>();

/**
 * Park a finished turn's announcement until its briefing arrives. The caller
 * keeps owning the event gates (active session, leader tab, teammate check);
 * canSpeak re-checks the cheap ones at delivery time, since leadership and
 * the open session can change during the wait. Best effort throughout.
 */
export function queueTurnAnnouncement(
  sessionId: string,
  opts: { title?: string; canSpeak: () => boolean },
): void {
  cancelTurnAnnouncement(sessionId);
  if (typeof setTimeout === 'undefined') return;
  const timer = setTimeout(() => {
    pendingBySession.delete(sessionId);
    // Fallback: the briefing never landed — today's excerpt announcement.
    if (!opts.canSpeak()) return;
    void speakTurnSummary(sessionId, { title: opts.title });
  }, BRIEFING_WAIT_MS);
  pendingBySession.set(sessionId, { title: opts.title ?? '', timer });
}

/**
 * Deliver a turn.briefing to its parked announcement. Returns true when a
 * wait was settled (speak it or drop it per the gates), false for a stray
 * briefing with no turn behind it — ignored, never spoken cold.
 */
export function deliverTurnBriefing(
  sessionId: string,
  briefing: string,
  canSpeak: () => boolean,
): boolean {
  const pending = pendingBySession.get(sessionId);
  if (!pending) return false;
  pendingBySession.delete(sessionId);
  clearTimeout(pending.timer);
  if (!isTurnVoiceEnabled() || !speechSupported() || !canSpeak()) return true;
  const cleaned = cleanForSpeech(briefing);
  const name = pending.title.trim();
  const line = name ? `Finished ${name}.` : 'Done.';
  speak(cleaned ? `${line} ${cleaned}` : line);
  return true;
}

export function cancelTurnAnnouncement(sessionId: string): void {
  const pending = pendingBySession.get(sessionId);
  if (!pending) return;
  clearTimeout(pending.timer);
  pendingBySession.delete(sessionId);
}

/**
 * Speak a summary of a finished turn. Best effort: silently no-ops
 * when voice is off, speech is unsupported, or anything along the way fails.
 */
export async function speakTurnSummary(
  sessionId: string,
  opts: { title?: string; failed?: boolean },
): Promise<void> {
  if (!isTurnVoiceEnabled() || !speechSupported()) return;
  let excerpt = '';
  try {
    // Newest page, small limit: only the tail of the transcript is needed to
    // find the last assistant message of the turn that just ended.
    const page = await getMessagesPage(sessionId, undefined, 10);
    excerpt = cleanForSpeech(lastAssistantText(page.messages));
  } catch {
    // Transcript unreadable — still announce the outcome, just without detail.
  }
  const name = (opts.title ?? '').trim();
  let line = opts.failed
    ? name
      ? `Task ${name} failed.`
      : 'The task failed.'
    : name
      ? `Finished ${name}.`
      : 'Done.';
  if (excerpt) line += ` ${excerpt}`;
  speak(line);
}

// True when the configured engine spoke the text; false when the caller
// should fall back to the browser voice (unconfigured engine, unreachable
// endpoint, bad response). Best-effort: every failure is silent.
export async function speakVoiceTTSConfigured(text: string): Promise<boolean> {
  try {
    const pref = await getVoiceTTS();
    if (pref.engine !== 'openai' || !pref.baseUrl?.trim() || !pref.model?.trim()) return false;
    const res = await fetch('/api/voice/speech', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ text }),
    });
    if (!res.ok) return false;
    const blob = await res.blob();
    if (!blob.size) return false;
    const url = URL.createObjectURL(blob);
    try {
      await new Promise<void>((resolve, reject) => {
        const audio = new Audio(url);
        audio.onended = () => resolve();
        audio.onerror = () => reject(new Error('audio playback failed'));
        void audio.play().catch(reject);
      });
    } finally {
      URL.revokeObjectURL(url);
    }
    return true;
  } catch {
    return false;
  }
}

function speak(text: string): void {
  // Prefer the configured endpoint; fall back to the browser voice without
  // blocking the caller — speak() stays sync for its existing callers.
  void speakVoiceTTSConfigured(text).then((served) => {
    if (!served) speakBrowser(text);
  });
}

function speakBrowser(text: string): void {
  try {
    const synth = window.speechSynthesis;
    // Flush any stale utterance (a rapid follow-up turn ending on the heels of
    // the first) so summaries never queue up and speak over each other.
    synth.cancel();
    const utterance = new SpeechSynthesisUtterance(text);
    const voices = synth.getVoices();
    // The browser default first (the voice the user already chose in OS
    // settings), then any English voice, then whatever exists.
    const voice =
      voices.find((v) => v.default) ??
      voices.find((v) => /^en([-_]|$)/i.test(v.lang)) ??
      voices[0];
    if (voice) utterance.voice = voice;
    synth.speak(utterance);
  } catch {
    // Speech construction can throw on odd platforms; never fatal.
  }
}
