---
title: Background model
description: "One machine-wide model for the behind-the-scenes calls: titles, summaries, compaction, recall and sub-agents."
---

Your conversation is not the only thing Ogcode asks a model to do. Titles get generated, long turns get summarised, unfamiliar commands get assessed, and recall questions get answered. These are all real LLM calls, and they do not have to run on the model you are talking to. The **background model** is a machine-wide choice of which model they use.

## What counts as background work

Everything that runs behind the scenes rather than in your transcript:

| Task | What it does |
| --- | --- |
| **Session titles** | Names a new session from its first message. |
| **Turn-memory summaries** | Writes the structured note kept after a turn and indexed for recall. |
| **Turn summaries & briefings** | The separate continuity writer whose short summary is injected into the next turn. |
| **Note sessions** | The agent behind `create_note`, resolved when the note session starts. |
| **Context compaction** | Summarises a long turn so the agent can continue from where things stand. |
| **Command risk assessment** | Decides whether an unfamiliar shell command is routine enough to run in Auto mode. |
| **Intent tool matching** | Picks which lazily loaded tools a plan step needs. |
| **Auto-index** | Describes files for the project index refreshed after a turn. |
| **Deep search** | Runs the research pipeline behind a deep search query. |
| **Memory recall** | Answers a recall question from past turn summaries. |
| **Task sub-agents** | The read-only `task` children, and background tasks started to keep working on their own. |
| **Note generation** | The NoteAgent that researches a topic into a wiki page, and the title and summary of each note it produces. |
| **Audio & video understanding** | The model that hears a recording or watches a video clip for the `analyze_audio` / `analyze_video` tools, including choosing between them when a question names neither. |
| **Image understanding** | The model that looks at a screenshot or photo for `analyze_image` / `view_image` — except this one has its own setting: the **Image model** row beside this one in Settings → General, wired separately headlessly as well. Audio analysis likewise keeps its own prefs (Settings → General → Audio), consulted for the native engine and the transcription fallback rather than through this row. |
| **Speech-to-text fallback** | When a recording is heard by transcription instead of a native audio model, the speech-to-text endpoint it is sent to. |

Smaller jobs such as the note text transform follow the same setting when they are not handed a model of their own.

## Where to set it

Open **Settings → General** and find the **Background tasks** group; the **Background model** row is its first setting. The choice is **machine-wide**: it is stored on the server and applies to every session, agent and project there, so you set it once rather than per session. On a remote deployment, set it through that server's Settings page; the same value is reachable at `GET`/`POST /api/models/background` if you script it.

Pick any model from any configured provider. Changing it affects the next background call; there is nothing to restart.

## Inherit from the active session

The default option, **Inherit from active session**, leaves the setting empty on purpose. With nothing chosen, each background call uses the model and provider of the session doing the work: exactly what Ogcode did before the setting existed.

Choosing a model pins it instead. The setting is honoured only while that model is actually being served; if you later remove it from the catalogue or disable its provider, background calls quietly fall back to inheriting the session's model rather than failing, and saving a model that is not being served is refused outright. Switching back to **Inherit from active session** clears the pinned model and provider.

## What it does not change

Your conversation always runs on the **session's** model: the one picked in the composer, or the one passed with `--model` to `ogcode run`. The background setting never redirects a turn, so a small, fast background model is a way to keep titles and summaries cheap without touching the model you actually work with. Two qualifications: a deliberately pinned sub-agent model — the complexity routing that sends a `task` child to a stronger or cheaper model — is an explicit choice and wins over the background setting; and a `0`-token or otherwise unusable background model makes background-routed calls fail visibly instead of quietly falling back (a malformed pin can never be saved in the first place).

One more boundary: capability probing is gone. Ogcode never sends canary requests to learn whether a model accepts images or audio; support resolves from your force-on setting, then the built-in catalogue, then the provider's own listing. The background model plays no part in that choice — a multimodal background model does not make a text-only session model see images.

The reverse direction has a limit worth knowing: the background model only replaces a model that would otherwise be **inherited** from the session. When a job names a model of its own — a manual index build with an explicit `model`, or a note text transform given one — that explicit choice wins and the background setting is not consulted.

## A sensible split

If you have a fast, inexpensive model available, set it here and keep the stronger one for sessions: titles and summaries are short, mechanical jobs where the smaller model is usually indistinguishable. If you have a single provider or are unsure, leave it on **Inherit from active session**; that is a perfectly good setup.

## Next

- [Memory & context](/docs/memory-and-context/): the summaries, compaction and recall this model powers.
- [Agents & teammates](/docs/agents-and-teammates/): task sub-agents in practice.
