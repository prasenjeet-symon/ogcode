<p>
<a href="https://ogcode.in">
<picture>
  <source media="(max-width: 640px) and (prefers-color-scheme: dark)" srcset="assets/readme/hero-dark-phone.svg">
  <source media="(max-width: 640px)" srcset="assets/readme/hero-light-phone.svg">
  <source media="(prefers-color-scheme: dark)" srcset="assets/readme/hero-dark.svg">
  <img src="assets/readme/hero-light.svg" alt="Ogcode. Does more with fewer tokens. On the same task, ogcode used 1.02M tokens in 2 min 53 s and opencode used 2.80M tokens in 4 min 58 s." width="100%">
</picture>
</a>
</p>

**Ogcode is an open-source coding agent that remembers your project and sends only what each turn needs.** It runs on your machine, opens in your browser and works with your own model keys.

[![Latest release](https://img.shields.io/github/v/release/prasenjeet-symon/ogcode?style=flat-square&labelColor=0f2b25&color=3d5952&label=release)](https://github.com/prasenjeet-symon/ogcode/releases)
[![License: AGPL-3.0](https://img.shields.io/badge/license-AGPL--3.0-3d5952?style=flat-square&labelColor=0f2b25)](#license)
[![GitHub stars](https://img.shields.io/github/stars/prasenjeet-symon/ogcode?style=flat-square&labelColor=0f2b25&color=3d5952&label=stars)](https://github.com/prasenjeet-symon/ogcode/stargazers)

[Website](https://ogcode.in) &nbsp; [Documentation](https://ogcode.in/docs/) &nbsp; [Blog](https://ogcode.in/blog/) &nbsp; [Benchmark](#measured-against-opencode)

## Installation

On macOS or Linux:

```bash
curl -fsSL https://ogcode.in/install.sh | sh
```

On Windows, in PowerShell:

```powershell
irm https://ogcode.in/install.ps1 | iex
```

Then start it inside your project and open <http://localhost:9595>:

```bash
cd your-project
ogcode
```

Add a model key in Settings, or [set one in the environment](#configuration). If [Ollama](https://ollama.com) is running on your machine, you don't need a key at all.

<details>
<summary><b>Homebrew, winget, Go or Docker</b></summary>

<br>

```bash
# macOS and Linux
brew tap prasenjeet-symon/tap && brew install ogcode

# Windows
winget install prasenjeet-symon.ogcode

# Any system with Go and a C compiler (CGO is required)
go install github.com/prasenjeet-symon/ogcode@latest
```

With Docker, published only to your own machine:

```bash
docker run -p 127.0.0.1:9595:9595 \
  -v ~/.ogcode:/root/.ogcode \
  -v "$(pwd):/workspace" -w /workspace \
  ghcr.io/prasenjeet-symon/ogcode:latest
```

The same image is on Docker Hub as `prasenjeetsimon/ogcode:latest`.

</details>

<img src="docs/media/ogcode-demo.gif" alt="Ogcode in the browser: a session, the permission picker, the project index and a reply" width="100%">

## What it does

<picture>
  <source media="(max-width: 640px)" srcset="assets/readme/edit-phone.svg">
  <source media="(prefers-color-scheme: dark)" srcset="assets/readme/edit-dark.svg">
  <img src="assets/readme/edit-light.svg" alt="" align="left" width="60">
</picture>

**Edits your real repository**<br>
Every change lands as a normal edit in your working tree, with a git diff to review.

<picture>
  <source media="(max-width: 640px)" srcset="assets/readme/run-phone.svg">
  <source media="(prefers-color-scheme: dark)" srcset="assets/readme/run-dark.svg">
  <img src="assets/readme/run-light.svg" alt="" align="left" width="60">
</picture>

**Runs commands and tests**<br>
Builds, tests and linters run for real. When something breaks, it reads the error and goes again.

<picture>
  <source media="(max-width: 640px)" srcset="assets/readme/book-phone.svg">
  <source media="(prefers-color-scheme: dark)" srcset="assets/readme/book-dark.svg">
  <img src="assets/readme/book-light.svg" alt="" align="left" width="60">
</picture>

**Reads more than code**<br>
It opens PDF, Word and Excel files itself, so there is nothing to export or paste.

<picture>
  <source media="(max-width: 640px)" srcset="assets/readme/browse-phone.svg">
  <source media="(prefers-color-scheme: dark)" srcset="assets/readme/browse-dark.svg">
  <img src="assets/readme/browse-light.svg" alt="" align="left" width="60">
</picture>

**Drives your own browser**<br>
With the Ogweb extension it clicks, types and checks results in the Chrome tabs you allow.

<picture>
  <source media="(max-width: 640px)" srcset="assets/readme/media-phone.svg">
  <source media="(prefers-color-scheme: dark)" srcset="assets/readme/media-dark.svg">
  <img src="assets/readme/media-light.svg" alt="" align="left" width="60">
</picture>

**Hears audio, watches video**<br>
It reasons over a meeting and studies a screen recording frame by frame. Needs `ffmpeg`.

<picture>
  <source media="(max-width: 640px)" srcset="assets/readme/plug-phone.svg">
  <source media="(prefers-color-scheme: dark)" srcset="assets/readme/plug-dark.svg">
  <img src="assets/readme/plug-light.svg" alt="" align="left" width="60">
</picture>

**Follows your skills and tools**<br>
Markdown skills teach it your workflows, and MCP connects the tools you use. [Skills and MCP](https://ogcode.in/docs/search-and-skills/)

<picture>
  <source media="(max-width: 640px)" srcset="assets/readme/remember-phone.svg">
  <source media="(prefers-color-scheme: dark)" srcset="assets/readme/remember-dark.svg">
  <img src="assets/readme/remember-light.svg" alt="" align="left" width="60">
</picture>

**Works with any model**<br>
Use Anthropic, OpenAI, xAI, a local Ollama and more. Switching keeps what it learned.

<picture>
  <source media="(max-width: 640px)" srcset="assets/readme/laptop-phone.svg">
  <source media="(prefers-color-scheme: dark)" srcset="assets/readme/laptop-dark.svg">
  <img src="assets/readme/laptop-light.svg" alt="" align="left" width="60">
</picture>

**Runs on your machine or server**<br>
One Go binary with a web UI and no account. Keep it local, or host it [behind a login](#remote-deployment-and-security).

## Measured against opencode

| | ogcode | opencode | Saved |
| :-- | --: | --: | --: |
| Cost | $0.070 | $0.125 | **44%** |
| Time | 173.3 s | 298.4 s | **42%** |
| Thinking | 11,049 | 33,541 | **67%** |
| Tokens | 1.02M | 2.80M | **63%** |
| Memory | 1.1 GiB | 2.7 GiB | **60%** |
| Turns | 23 | 40 | **42%** |

Ogcode v0.66.0 and opencode 1.19.6 each ran the same real task three times on Muse Ember 1.1 at medium effort, on 16 December 2026, and solved it every time. A proxy between the agents and the model provider counted the tokens, so neither one marked its own work. Cost is the total for three runs; everything else is the median run. Thinking is the model's hidden reasoning, in tokens, and memory is the peak.

Ogcode's project index was built before the runs, and building it is not counted here. It is also one task in one repository, so read it as a sample: the [full report](benchmark/examples/ollama-quant-policy/report.md) has every number, and you can [run it yourself](benchmark/README.md).

## It never loses the thread

<p>
<picture>
  <source media="(max-width: 640px)" srcset="assets/readme/memory-phone.svg">
  <img src="assets/readme/memory.svg" alt="One session, turn by turn. Most agents send everything so far, so their cords hang longer every turn. Ogcode sends this turn and the notes it recalls, so its cords stay short." width="100%">
</picture>
</p>

Most agents re-send the whole conversation every turn: every file, every failed attempt, every aside. Ogcode keeps what matters as short notes and brings back only the ones this turn needs. Long sessions stay focused, the bill stays level, and small or local models keep up. [How memory works](https://ogcode.in/docs/memory-and-context/)

## Straight to the right file, even in a monorepo

<p>
<picture>
  <source media="(max-width: 640px)" srcset="assets/readme/monorepo-phone.svg">
  <img src="assets/readme/monorepo.svg" alt="A route through the Go source tree: from 12,745 files to 392 in src/net, 114 in net/http, then server.go with 4,073 lines, and finally the 57 lines of Server.Shutdown." width="100%">
</picture>
</p>

Ogcode keeps a map of your codebase and goes folder by folder to the exact lines. Above is Go's own source tree, one stitch for every file.

- **The map stays short.** Every folder is one line, whatever it holds. The first look took 28 lines for a project of 271 files and 24 lines for one of 2,668.
- **The line numbers are right.** Checked against Go's own parser, all 79,387 functions in 6,356 files had the exact first and last line.
- **Each package keeps its rules.** Put shared rules in an `AGENTS.md` at the top and local ones in a package. Ogcode follows both, and the closest one wins.

Build the map from the Source page or with `ogcode index`. It uses your model to label each file, then re-reads only what changes. [How indexing works](https://ogcode.in/docs/memory-and-context/#indexing-a-project)

## You decide what it may do

| Mode | What happens |
| :-- | :-- |
| **Ask** | The default. Commands and file changes wait for your approval; reading and searching don't. |
| **Auto** | A risk check lets safe calls through, such as reads, builds and tests, and asks you about the rest. |
| **Yolo** | No prompts. Your deny rules still apply, and catastrophic commands stay blocked. |

You pick the mode per session. [How permissions work](https://ogcode.in/docs/permissions/)

## From the terminal

```bash
ogcode run "fix the failing test"               # one task, printed to stdout
git diff | ogcode run "review these changes"    # or pipe the context in
```

Add `--output-format json` for scripts and `--max-turns` to cap the steps. [All flags](https://ogcode.in/docs/quick-start/#work-without-the-browser)

## Configuration

Keys saved in Settings are enough for most people. Ogcode also reads these from the environment:

| Variable | Provider |
| :-- | :-- |
| `ANTHROPIC_API_KEY` | Anthropic |
| `OPENAI_API_KEY` | OpenAI |
| `OPENROUTER_API_KEY` | OpenRouter |
| `XAI_API_KEY` | xAI |
| `OPENCODE_API_KEY` | OpenCode Go and OpenCode Zen |
| `OLLAMA_BASE_URL` | Ollama on another address |

<details>
<summary><b>Using a config file</b></summary>

<br>

Project settings live in `ogcode.json` at the project root, and global ones in `~/.config/ogcode/config.json`. Environment variables win over both.

```json
{
  "providers": {
    "ollama": { "baseUrl": "http://localhost:11434" },
    "anthropic": { "apiKey": "sk-ant-..." }
  },
  "skills": {
    "paths": ["./team-skills"],
    "permissions": { "deploy-prod": "ask" }
  }
}
```

Set `previewDomain` (or `OGCODE_PREVIEW_DOMAIN`) to serve live previews under your own wildcard domain. The [deployment guide](https://ogcode.in/docs/deployment/) shows how.

</details>

**OGX** is a subscription plan from OG Lab. Connect it in Settings and its models run through OG Lab's gateway, with no environment variable needed.

## Remote deployment and security

> [!WARNING]
> Ogcode can change files and run commands, it listens on every network interface, and it has no login of its own. Never expose its port to the internet.

To use it from another machine, pick one of these:

1. Keep port 9595 behind the firewall and reach it through an SSH tunnel.
2. Put a reverse proxy with HTTPS and a login in front of it.
3. Use a VPN such as WireGuard or Tailscale.

```bash
ssh -L 9595:localhost:9595 user@your-server
```

Run untrusted code in Docker or a virtual machine, and keep keys and secrets out of prompts and repositories. Working setups are in the [deployment guide](https://ogcode.in/docs/deployment/). For a hosted, multi-user install, see the [control plane](controlplane/docs/deploy.md).

## Privacy

Your code, sessions and memory stay on your machine. What a turn needs goes to the model provider you choose.

Ogcode also sends usage events and redacted error logs to its maintainers by default, such as model names, counts, timings and your machine's hostname. Usage events never include prompts, file contents, code or model responses, and logs are stripped of anything that looks like a secret. You can turn the logs off, but not yet the usage events. The [privacy page](https://ogcode.in/docs/privacy/) lists everything that is sent.

## Contributing

Start with [CONTRIBUTING.md](CONTRIBUTING.md). Build with `make build` and test with `CGO_ENABLED=1 go test ./...`. Report bugs and vulnerabilities by [opening an issue](https://github.com/prasenjeet-symon/ogcode/issues).

## License

Ogcode is free and open source under the [GNU AGPL v3.0](LICENSE). If you run a modified version over a network, its users are entitled to your source. To embed Ogcode in a proprietary product, or host it without publishing your changes, there is a [commercial license](LICENSING.md).

Releases up to v0.36.1 remain MIT; v0.37.0 and later are AGPL-3.0-only. Bundled third-party code is listed in [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md).
