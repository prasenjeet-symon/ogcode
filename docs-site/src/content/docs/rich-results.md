---
title: Rich results & preview
description: Diagrams, math, charts, and opening your local services in the browser.
---

Answers are not always prose. Ogcode renders the formats a technical answer actually needs, and it can hand you a link to anything running locally so you can open it in a browser.

## Rich answers

The agent can reply with, and you can write in the composer:

- **Diagrams**: Mermaid flowcharts, sequence and entity-relationship diagrams.
- **Math**: inline and display LaTeX.
- **Documents**: a complete LaTeX document, compiled and shown as pages (with a PDF to download) in chat; a saved note shows the same fence as source code in the Wiki.
- **Charts**: Plotly bar, line, scatter, pie and heatmap plots.
- **Sketches**: hand-drawn-style diagrams for quick layouts.
- **Sandboxed pages**: interactive HTML, CSS and JavaScript rendered in an isolated frame, on an opaque origin with scripts only.
- **Media files**: the agent can *look* at images and screenshots (`analyze_image`, `view_image`), *watch* a video's key frames and timeline (`analyze_video`), and *hear* a recording (a meeting `.mp3`, a voice note, a lecture, or a video's audio track), returning a timestamped transcript, a summary, or an answer about what was said and heard (`analyze_audio`, new in v0.65.0).

Each diagram has a button to open it larger. Mermaid, math, Plotly, sketches and sandboxed HTML render in the chat with nothing to install. LaTeX documents are the exception: they are compiled **on the server** with `pdflatex`, so a TeX distribution (MacTeX or TeX Live) must be installed there; without one, the block shows the compiler's error instead of pages.

## Files you can open

Drop any file into your workspace's **`public/`** folder and it is served by Ogcode at a URL the UI can link to:

```
/public/<filename>
```

Use it for a generated report, a chart export, or a built site. HTML and SVG served from here are sandboxed. Files left in `public/` also appear on the **Artifacts** page's Files tab (renderable files open in a tab; the rest download). In an interactive session the agent can write there itself and hand you the link, so anything it produces that is better viewed as a file than read as text becomes a clickable link; a headless `ogcode run` is not pointed at the folder. A renderable file the turn produced (an HTML report, a PDF, an image) is also staged there and opened for you in a new tab of the session's Browser panel when the turn ends, in the desktop app (`ogcode app`); see [Desktop app & browser](/docs/desktop-app/#generated-files-open-in-the-panel).

## Your local services, in the browser

When the agent starts a service while it works (a dev server, a dashboard, a preview build) you do not need to find a port and paste it into a new tab. Ogcode serves each **published** service at its own hostname and lists it on the **Artifacts** page's **Live previews** tab, one row per service, each opening in a new tab. A service becomes published when the agent hands you its preview URL in a reply, or when you add its port on that page; nothing is served at a preview hostname until one of those happens.

Those preview URLs look like:

```
http://3000.preview.localhost:9595/
```

The first number is the service's port; the trailing number is the port your Ogcode server is running on. The path after the host is passed through unchanged, so apps that read their own address work as they normally would.

> **Browser note.** A `*.localhost` address resolves to your own machine only in Chromium-based browsers (Chrome, Edge, Brave). If a preview link does not open, try one of those. Safari and Firefox do not resolve these hostnames on their own.

## Opening previews from another machine

By default a preview reaches only the machine the browser is on. To open previews from a browser elsewhere, give Ogcode a real domain: the `--preview-domain` flag, the `OGCODE_PREVIEW_DOMAIN` environment variable, or the `previewDomain` key in `ogcode.json` (an explicit flag wins over both):

```bash
ogcode serve --port 9595 --preview-domain preview.example.com
```

```json
{ "previewDomain": "preview.example.com" }
```

That needs a wildcard DNS record and, if you serve over HTTPS, a wildcard certificate. A malformed value falls back to `preview.localhost` with a warning. See [Remote deployment](/docs/deployment/) for putting it behind a proxy.

## Notes and the Wiki

Ask the agent to write something up (a research brief, a plan, a summary of this project), and it can save it as a **note**: an asynchronous NoteAgent researches the topic and the page lands in the project Wiki (`/wiki`, linked from the sidebar), where you can read, search and hand-edit it. The Wiki renders Markdown, diagrams, math, charts, sketches and sandboxed HTML; compiled LaTeX pages are a chat-only rendering, so a note shows a `latex` fence as source.
