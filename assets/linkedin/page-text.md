# LinkedIn page kit

Everything to paste or upload. The pictures come from `docs-site/scripts/linkedin-art.py`.

## Upload

| Where | File |
| :-- | :-- |
| Page logo | `logo.png` |
| Page cover | `cover.png` |
| First post, as a document | `carousel.pdf` |
| Later posts, one image each | `post-*.png` |
| Cover of your own profile, if you want it to match | `profile-banner.png` |

## Page details

**Name**

```text
Ogcode
```

**Tagline**

```text
The open-source coding agent powered by agentic loop memory. Any model, your own keys, on your machine.
```

**Website**

```text
https://ogcode.in
```

**Industry:** Software Development

**Button:** Visit website

**About**

```text
Ogcode is an open-source coding agent powered by agentic loop memory. It runs on your machine, opens in your browser and works with your own model keys.

Most agents re-send the whole conversation every turn. Ogcode keeps what matters as short notes and brings back only the ones the current turn needs. Long sessions stay focused, and the bill stays level.

What it does:
• Edits your real repository, runs the commands and tests, and shows you the diff
• Finds its way through large codebases with a map, down to the exact lines
• Reads PDF, Word and Excel files itself
• Works in your own Chrome tabs, and takes in audio and screen recordings
• Follows your Markdown skills, and connects to your tools through MCP
• Runs on Anthropic, OpenAI, OpenRouter, xAI, a local Ollama or any OpenAI-compatible endpoint

In our published benchmark, Ogcode and opencode each ran the same real task three times, and both solved it every time. Ogcode used 63% fewer tokens, cost 44% less and finished in 42% less time. That is one task, run on 16 December 2026, and Ogcode's project index was built beforehand and isn't counted. The full report is on GitHub, so you can run it yourself.

Ogcode is one Go binary for macOS, Linux and Windows, and it needs no account. The code is public under AGPL-3.0, with a commercial license for embedding and hosted use.

Install it: https://ogcode.in
Read the code: https://github.com/prasenjeet-symon/ogcode
```

**Specialties** (add one at a time)

```text
AI coding agents, Developer tools, Open source, Agentic memory, Context engineering, Self-hosted software, Large codebases, Monorepos, Model Context Protocol (MCP), Code automation, Go
```

## Posts

Start with the carousel, pin it to the top of the page, then space out the rest.

### 1. Introduction

Upload `carousel.pdf` as a document, titled "Ogcode in seven pages".

```text
Meet Ogcode, an open-source coding agent powered by agentic loop memory.

Most agents re-send the whole conversation every turn. Ogcode keeps what matters as short notes and brings back only the ones this turn needs.

It edits your repository, runs the tests, reads your PDFs and spreadsheets, and finds the right file in a monorepo. It is one Go binary, on your machine, with your own model keys.

Seven pages on how it works. Then try it: https://ogcode.in

#opensource #codingagents #developertools
```

### 2. Memory

Image: `post-2-memory.png`

```text
Why do long sessions with a coding agent get slow and expensive?

Because most agents send everything so far, every turn. Every file, every failed attempt, every aside.

Ogcode writes short notes instead. Each turn sends what is new, plus the notes it needs. In the picture, each loop is one recalled note.

Month three feels like day one, and switching models keeps what it learned.

How the memory works: https://ogcode.in/docs/memory-and-context/

#opensource #codingagents
```

Image description:

```text
Pairs of hanging cords, one pair per turn. The grey-green cords, for agents that send everything so far, hang longer every turn. The orange cords, for Ogcode, stay short, with a loop for each note recalled.
```

### 3. Benchmark

Image: `post-6-benchmark.png`

```text
We gave Ogcode and opencode the same real task on the same model, three runs each. Both solved it every time.

The difference was what it took:
• 63% fewer tokens
• 44% lower cost
• 42% less time
• 60% less memory

A proxy between the agents and the provider counted every token, so neither one marked its own work.

The fine print: it is one task in one repository, run on 16 December 2026 on Muse Ember 1.1, with Ogcode v0.66.0 and opencode 1.19.6. Cost is the total for all three runs and the rest are medians. Ogcode's project index was built beforehand and isn't counted.

The report and the raw data are public, so please check our numbers.

https://github.com/prasenjeet-symon/ogcode/blob/main/benchmark/examples/ollama-quant-policy/report.md

#opensource #benchmarks #codingagents
```

Image description:

```text
A table comparing ogcode and opencode on one task. Total cost $0.0700 against $0.1251. Task time 173.3 s against 298.4 s. All tokens 1.02M against 2.80M. Reasoning tokens 11,049 against 33,541. Peak memory 1,111 MiB against 2,793 MiB. Turns 23 against 40.
```

### 4. Monorepos

Image: `post-4-monorepo.png`

```text
How does a server shut down without dropping requests?

In Go's own source tree, the answer is 57 lines long. It sits in one file among 12,745.

Ogcode goes there through a map: the whole tree, then src/net, then net/http, then server.go, then the lines of Server.Shutdown. In the picture, every stitch in the tree is a real file.

We also checked the line numbers against Go's own parser. All 79,387 functions had the exact first and last line.

https://ogcode.in/#monorepos

#golang #monorepo #codingagents
```

Image description:

```text
An orange cord finds a route through the Go source tree: from 12,745 files to 392 in src/net, 114 in net/http, the 4,073 lines of server.go, and finally the 57 lines of Server.Shutdown.
```

### 5. Documents

Image: `post-3-documents.png`

```text
The spec is a PDF. The contract is a Word file. The numbers are in a spreadsheet.

Ogcode reads all three itself. A PDF one page at a time, so tables stay with their page. A Word file with its structure intact. A spreadsheet by querying it, so it answers from the real rows.

Nothing to export, and nothing to paste into a chat.

https://ogcode.in/#documents

#opensource #developertools
```

Image description:

```text
Three drawings. An orange cord pulls page 7 from a row of PDF pages, circles one section of a Word file, and runs down one column of a spreadsheet.
```

### 6. The work

Image: `post-5-work.png`

```text
A coding agent should finish the job, not hand you a to-do list.

Ogcode edits your real repository, runs the commands, reads the errors and tries again. Then it shows you the diff.

You choose how much it may do on its own. In Ask mode, commands and file changes wait for your approval. In Auto, a risk check lets safe calls through and asks you about the rest.

https://ogcode.in

#opensource #codingagents
```

Image description:

```text
Six icons, each drawn with one orange cord: edits your real repository, runs commands and tests, drives your own browser, hears audio and watches video, follows your skills and tools, and runs on your machine or server.
```

`post-1-introduction.png` and `post-7-install.png` are the first and last pages of the carousel. They also work alone, for a release or an announcement. The first one shows benchmark numbers, so link the report when you use it alone.
