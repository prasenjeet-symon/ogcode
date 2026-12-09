# Stable per-project URLs with `ogcode tunnel`

Every local ogcode project gets one stable public URL —
`https://<slug>.<domain>/` — that survives server restarts, port changes
and tunnel-daemon restarts. Quick tunnels (`trycloudflare.com`) rotate on
every run; this uses a **named** Cloudflare tunnel: one tunnel per
machine/domain, DNS routed once per hostname, all projects as ingress
rules in one generated config.

## Setup (once per machine, bring your own Cloudflare account)

You need: a free Cloudflare account and a domain whose DNS is on
Cloudflare (add the domain to Cloudflare and point its nameservers there
first). ogcode downloads `cloudflared` itself — or uses yours if one is
already on PATH. No package manager, no sudo, no API token to mint or
paste anywhere.

```sh
ogcode tunnel install             # download cloudflared for this OS/arch
                                # (macOS/Linux/Windows) into
                                # ~/.ogcode/tunnel/bin; a system
                                # cloudflared on PATH is used as-is
                                # instead. `--version <tag>` pins a
                                # release, `--force` re-downloads.
                                # Manual alternative: brew/winget/apt
                                # install cloudflared yourself.
ogcode tunnel login               # one-click: opens dash.cloudflare.com in
                                # your browser; sign in (or create an
                                # account), pick your domain, done.
                                # Installs ~/.cloudflared/cert.pem once.
ogcode tunnel init --domain example.com   # creates/adopts the tunnel,
                                # routes DNS, allocates this project's URL
ogcode tunnel access              # print the Access recipe (see below)
ogcode tunnel start
```

`init` reuses an existing tunnel of the same name (`--name`, default
`ogcode`) or creates one; `--tunnel-id` pins a specific tunnel. State
lives at `~/.ogcode/tunnel/` (`state.json` settings, `hosts.json`
hostname allocations, generated `config.yml`); hostname allocation is
persisted per canonical project dir, so the URL never changes — a second
dir with the same folder name gets `-2`, `-3`, …

Per project, in its directory (once its port is recorded):

```sh
ogcode tunnel url        # allocate (if needed) and print https://<slug>.<domain>/
ogcode tunnel sync       # re-render ingress from every project's recorded port
```

## Keeping the daemon up

`ogcode tunnel start` spawns cloudflared detached (`~/.ogcode/logs/tunnel.log`,
health via its `:20241/ready` metrics endpoint). For boot persistence,
point a launchd/systemd unit at the generated config
`~/.ogcode/tunnel/config.yml` instead, e.g.:

```sh
cloudflared tunnel --config ~/.ogcode/tunnel/config.yml run <tunnel-id>
```

Only **one** cloudflared may run per tunnel — two instances fight over
connections and the metrics port, and `ogcode tunnel start` refuses
while one is already answering `/ready`.

## Security: Cloudflare Access in front

ogcode has shell/file tools; a public hostname is a public shell unless
gated. Put **one wildcard Access application** (`*.<domain>`) in front
so every current and future project is covered — `ogcode tunnel access`
prints the exact dashboard steps. Access must be enabled on the
account first (dashboard → Access → Enable Access); the API cannot
enable it. ogcode's own auth still applies behind Access.

Notes:

- DNS routing needs an authenticated `cloudflared` (`ogcode tunnel login`)
  or a `CLOUDFLARE_API_TOKEN` with zone DNS edit rights (`route dns` uses the
  origin cert; an invalid/expired one fails with code 10000 — re-run
  `ogcode tunnel login`, or route DNS headlessly with the token:
  `CLOUDFLARE_API_TOKEN=… ogcode tunnel sync --route-dns`). HTTPS tunnelling
  itself never needs the token.
- Tunnel domain/id can also come from `ogcode.json`
  (`tunnelDomain`/`tunnelId`, project file wins) or the env vars
  `OGCODE_TUNNEL_DOMAIN`/`OGCODE_TUNNEL_ID` (env wins), mirroring
  `previewDomain`.
- A hostname only answers once that project's server is running on its
  recorded port; otherwise the tunnel returns 502.
