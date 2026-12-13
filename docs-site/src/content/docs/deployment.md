---
title: "Remote deployment"
description: "Reach a remote server safely: run it directly, an SSH tunnel, a reverse proxy with HTTPS, or Docker."
---

ogcode runs as a normal web server: one Go binary with the UI embedded, listening on a port (9595 by default). Running it on the machine where your code lives and reaching it from a browser elsewhere is a supported setup, but the agent can read and modify files and execute shell commands, so the way you expose it matters.

This guide covers the most common ways to reach a remote ogcode safely:

1. [Run it directly on a remote machine](#1-run-it-directly-on-a-remote-machine): reach it at the host's address; only behind a firewall or on a private network, since there is no authentication.
2. [SSH tunnel](#2-ssh-tunnel): nothing exposed; reach it as if it were local.
3. [Reverse proxy with HTTPS and authentication](#3-reverse-proxy-with-https-and-authentication): a public URL, gated by a password.
4. [Docker](#4-docker): run it in a container, compose with either of the above.
5. [Stable public URL with Cloudflare Tunnel](#5-stable-public-url-with-cloudflare-tunnel): your own domain, one stable URL per project, gated by Cloudflare Access.

It is about the **standalone server only**. If you are hosting ogcode for several people, with per-user accounts, workspace allowlists, and isolated workers, that is the control plane — built from source, with its own [deploy guide](https://github.com/prasenjeet-symon/ogcode/blob/main/controlplane/docs/deploy.md) (note: its login currently has no rate limiting, so front it with a VPN, Tailscale or an IP allowlist). The two are different things: the control plane authenticates and scopes users itself; the standalone server does not.


## Before you start: what ogcode exposes

**It binds all interfaces by default.** `ogcode serve` listens on `0.0.0.0:<port>` (or `::`); there is no `--host` or `--bind` flag. The only option is the port:

```bash
ogcode serve --port 9595      # or: ogcode -p 9595
```

If the port is busy the server tries the next one, up to 50 times, and prints `port in use, trying next`. On a remote host you want a **fixed, known port** so your tunnel or proxy points at the right place: pass `--port` explicitly and make sure it is free. The server also remembers the port it used for each project; an explicit `--port` overrides and is saved.

**There is no built-in authentication.** No login page, no basic auth, no bearer token. Anyone who can reach the port can drive the agent: read and write files, run shell commands, and change settings. **Never expose the port directly to the public internet.** Authentication has to come from something in front of it: an SSH tunnel, or a reverse proxy with a password.

The startup banner prints `ogcode is running at http://localhost:<port>`; on a headless host the attempt to open a browser fails harmlessly.


## 1. Run it directly on a remote machine

Install ogcode on the host and start the server there. The agent works on the files on that machine, and you reach the UI at the host's address:

```bash
ogcode serve --port 9595
```

Then browse to `http://your-server:9595` from a machine that can reach that port.

**This is only safe on a private network.** As above, the standalone server has no authentication, so anyone who can reach the port has full control of the agent: the files it can read, the shell it can run, and the settings it can change. Use this when the host is on a private LAN, or when a cloud firewall or security group restricts the port to your own IP. **Never open the port to the public internet.** For that, use an SSH tunnel or a reverse proxy with a password.


## 2. SSH tunnel

The simplest and safest option: nothing needs to be exposed to the network at all — only SSH is reachable, and the ogcode port stays behind it.

On the remote host, start the server. It still binds all interfaces, so keep the port firewalled off everything except SSH (or run it behind a proxy), and forward from your machine:

```bash
# On the remote host
ogcode serve --port 9595

# On your local machine: forward local 9595 to the remote 9595
ssh -N -L 9595:localhost:9595 user@your-server
```

Then open <http://localhost:9595> in your local browser. All traffic is encrypted by SSH; there is no public port and no password to manage.

Keep the tunnel running while you work. Add `-N` so the SSH session only forwards and does not open a shell, and drop it into `~/.ssh/config` if you use it often:

```
Host ogcode-server
    HostName your-server
    User user
    LocalForward 9595 localhost:9595
```

The one limitation is reach: it works from the machine you run `ssh` on. For a browser on a different machine, use a reverse proxy.


## 3. Reverse proxy with HTTPS and authentication

Put nginx or Caddy in front: it terminates TLS and asks for a password before anything reaches ogcode. (ogcode itself still binds all interfaces — keep its port reachable only from the proxy, per the next steps.)

### Start ogcode

```bash
ogcode serve --port 9595
```

Keep it reachable only from the proxy. Since the server binds all interfaces, use the host firewall / security group to allow only the proxy and SSH ports, or run it in Docker with a loopback-only publish (see [Docker](#4-docker)).

### nginx

Create a password file (install `apache2-utils` for `htpasswd`), then a site:

```bash
sudo htpasswd -c /etc/nginx/.htpasswd yourname
```

```nginx
# Lets nginx forward WebSocket upgrades only when the client asked for one.
map $http_upgrade $connection_upgrade {
    default upgrade;
    ''      close;
}

server {
    listen 443 ssl;
    server_name ogcode.example.com;

    ssl_certificate     /etc/letsencrypt/live/ogcode.example.com/fullchain.pem;
    ssl_certificate_key /etc/letsencrypt/live/ogcode.example.com/privkey.pem;

    # Everything behind the proxy needs a password.
    auth_basic           "ogcode";
    auth_basic_user_file /etc/nginx/.htpasswd;

    location / {
        proxy_pass http://127.0.0.1:9595;
        proxy_http_version 1.1;
        proxy_set_header Host              $host;
        proxy_set_header X-Real-IP         $remote_addr;
        proxy_set_header X-Forwarded-For   $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
        proxy_set_header Upgrade           $http_upgrade;
        proxy_set_header Connection        $connection_upgrade;  # see map below

        # The UI streams live updates over Server-Sent Events. Buffering holds
        # those messages until the buffer fills, so the UI appears frozen.
        proxy_buffering off;
        proxy_read_timeout 3600s;
    }
}

server {
    listen 80;
    server_name ogcode.example.com;
    return 301 https://$host$request_uri;
}
```

### Caddy

Caddy obtains and renews the certificate automatically and does not buffer `text/event-stream` responses, so the config is much shorter:

```caddyfile
ogcode.example.com {
    basic_auth {
        yourname $2a$14$<bcrypt-hash>
    }
    reverse_proxy 127.0.0.1:9595 {
        flush_interval -1
    }
}
```

Generate the hash with `caddy hash-password`. `flush_interval -1` forces streaming for the SSE endpoint (Caddy would auto-detect it, but being explicit is harmless). `Host` and the forwarded headers are set for you.

### If it feels frozen

The symptom is a UI that loads but never updates: no new messages, no tool output. That is Server-Sent Events being buffered. ogcode streams progress over SSE (`text/event-stream`); make sure the proxy does not buffer that response (`proxy_buffering off` in nginx, `flush_interval -1` in Caddy) and that the read timeout is generous (`proxy_read_timeout 3600s`). Once buffering is off it recovers on its own.

### Stronger than a password

Basic auth over HTTPS is the minimum. Because the agent can execute commands, consider one more layer if the URL is broadly reachable:

- **Restrict by IP**: `allow`/`deny` in nginx, or a security-group rule.
- **An identity-aware proxy**: [oauth2-proxy](https://oauth2-proxy.github.io/oauth2-proxy/), [Cloudflare Access](https://developers.cloudflare.com/cloudflare-one/applications/), or Tailscale Serve, so access is tied to your SSO rather than a shared password.


## 4. Docker

The published image runs the server with the UI and git baked in. Reach it directly by publishing a port, or combine it with a tunnel or proxy.

```bash
docker run -d --name ogcode \
  -p 127.0.0.1:9595:9595 \
  -v ~/.ogcode:/root/.ogcode \
  -v /path/to/your/project:/workspace \
  -w /workspace \
  ghcr.io/prasenjeet-symon/ogcode:latest
```

- `-p 127.0.0.1:9595:9595` publishes on the host's **loopback only**; pair this with an SSH tunnel or a reverse proxy on the host. Use `-p 9595:9595` only if you intend the port to be reachable on the network directly (which, again, has no authentication).
- `-v ~/.ogcode:/root/.ogcode` persists machine-wide state (providers, model preferences, theme, logs, and MCP tokens) across container restarts. If you keep provider keys in the global file config instead, also mount `-v ~/.config/ogcode:/root/.config/ogcode` — that path is not under the first volume, and DB-stored keys do not need it.
- `-v /path/to/your/project:/workspace` mounts the code the agent will work on, and `-w /workspace` starts it there. git is installed in the image, so diffs and status work.
- The image is also mirrored to Docker Hub as `prasenjeetsimon/ogcode:latest`; either reference works.
- The container runs as root; `~/.ogcode` inside it is `/root/.ogcode`.

Health: the image ships a `HEALTHCHECK` that probes the running server and expects a `200`. A running container with `(healthy)` is serving. The image also defaults the terminal log level to `info` (`OGCODE_LOG_CONSOLE=info`), so `docker logs` shows more than the bare-metal default of warnings and errors.

### Compose

```yaml
services:
  ogcode:
    image: ghcr.io/prasenjeet-symon/ogcode:latest
    restart: unless-stopped
    ports:
      - "127.0.0.1:9595:9595"
    volumes:
      - ~/.ogcode:/root/.ogcode
      - /path/to/your/project:/workspace
    working_dir: /workspace
```

### Persistence matters

ogcode keeps machine-wide state in `~/.ogcode` and **per-project** state in `<project>/.ogcode/` (sessions, memory, notes). Mount both consistently: if the workspace path changes between runs, the project state moves with it and previously-created sessions and notes appear to vanish. Bind-mount the same host paths every time.


## 5. Stable public URL with Cloudflare Tunnel

For a **stable `https://<project>.<your-domain>/` URL per project** that survives restarts and port changes, publish the server through a [Cloudflare Tunnel](https://developers.cloudflare.com/cloudflare-one/connections/connect-apps/) instead of a reverse proxy. This uses **your own** free Cloudflare account and domain — nothing to buy from ogcode, and no API token to mint or paste.

**You need:** a Cloudflare account and a domain whose DNS is on Cloudflare (add it in the Cloudflare dashboard and point its nameservers there). [`cloudflared`](https://developers.cloudflare.com/cloudflare-one/connections/connect-networks/downloads/) itself is fetched by `ogcode tunnel install` below — no package manager or sudo needed. Resolution order is `$OGCODE_CLOUDFLARED` first, then a system `cloudflared` on PATH (used unchanged), then the managed copy.

```bash
ogcode tunnel install             # download cloudflared for this OS/arch
                                  # into ~/.ogcode/tunnel/bin (verified
                                  # SHA-256; --version pins, --force
                                  # re-downloads). A system cloudflared
                                  # on PATH always wins resolution.
ogcode tunnel login               # one-click: opens dash.cloudflare.com in your
                                  # browser — sign in (or create an account),
                                  # pick your domain. Runs once per machine.
ogcode tunnel init --domain example.com
                                  # creates the tunnel, routes DNS, and
                                  # allocates this project's URL
ogcode tunnel access              # print the dashboard steps for gating the
                                  # URLs with Cloudflare Access (do this!)
ogcode tunnel start               # start the tunnel in the background
```

Then in each project directory, once its server has run there once (`ogcode serve` records its port):

```bash
ogcode tunnel url                 # print (allocating if needed) https://<project>.example.com/
ogcode tunnel sync                # refresh the tunnel config when ports change
```

**Gate it before you share the URL.** ogcode has file and shell tools, so a public hostname is a public shell unless something authenticates in front — and the standalone server has **no login of its own**, so Cloudflare Access is the *only* gate: anyone Access admits has full agent control. `ogcode tunnel access` prints the steps for one wildcard Cloudflare Access application (`*.<your-domain>`) that covers every current and future project — enable Access on the account first (dashboard → Zero Trust → Access), then add the application with an Allow policy for your email or identity provider.

Notes:

- If DNS routing fails with an authentication error, re-run `ogcode tunnel login` (a stale origin certificate fails with code 10000). Headless DNS routing runs through the `cloudflared` binary itself (`ogcode tunnel sync --route-dns` execs it and inherits your environment), so a `CLOUDFLARE_API_TOKEN` with zone DNS edit rights in that environment is the binary's business — ogcode does not read the token, and the tunnel itself never needs one.
- A hostname answers only while that project's server is running on its recorded port; otherwise the tunnel returns 502.
- `ogcode tunnel` (status), `ogcode tunnel list`, `ogcode tunnel logs` and `ogcode tunnel stop` manage the daemon; its log is at `~/.ogcode/logs/tunnel.log`.
- The domain and tunnel ID can also come from `ogcode.json` (`tunnelDomain` / `tunnelId`) or the environment (`OGCODE_TUNNEL_DOMAIN` / `OGCODE_TUNNEL_ID`), mirroring `previewDomain` below.


## Live service preview, remotely

When the agent starts a local server while working (a dev server, a dashboard), ogcode can hand you a URL for it. Locally those URLs look like `http://3000.preview.localhost:9595/`. That works because a browser resolves `*.localhost` to the machine the browser runs on, which is why it reaches the server only from its own machine or through an SSH tunnel.

To open previews from a browser on a **different** machine, give ogcode a real domain: with the `--preview-domain` flag, as an environment variable, or the matching `previewDomain` key in `ogcode.json` (in that precedence order — an explicit flag wins over both the environment and the file):

```bash
ogcode serve --port 9595 --preview-domain preview.example.com
# equivalently: OGCODE_PREVIEW_DOMAIN=preview.example.com ogcode serve --port 9595
```

```json
{ "previewDomain": "preview.example.com" }
```

Use a **wildcard DNS record** `*.preview.example.com` pointing at the host, and a wildcard TLS certificate for `*.preview.example.com` if the proxy serves HTTPS. Your reverse proxy must forward the original `Host` header to ogcode so it can route `3000.preview.example.com` to the service on port 3000, and it must pass WebSocket upgrades for apps that use them.

Pick a **dedicated** domain for this: everything under it is treated as preview-only and never routes to the ogcode UI. Keeping it off the UI's own domain (not `ogcode.example.com`'s subtree) also keeps a previewed app from reading or setting cookies on the UI's origin.


## Logs and diagnostics

By default the terminal shows warnings and errors; full logs go to a rotated file:

- `<project>` server: `~/.ogcode/logs/<project>-<hash>/ogcode.log`

Directories are `0700`, files `0600`, and secrets are redacted. Useful environment variables:

| Variable | Default | Purpose |
|----------|---------|---------|
| `OGCODE_LOG_LEVEL` | `info` | `debug`, `info`, `warn`, `error`, `off` (also stops log shipping) |
| `OGCODE_LOG_CONSOLE` | `warn` | What also prints to the terminal |
| `OGCODE_LOG_FORMAT` | `text` | `text` or `json` |
| `OGCODE_LOG_DIR` | `~/.ogcode/logs` | Where logs are written |
| `OGCODE_LOG_MAX_SIZE_MB` | `10` | Rotation size |
| `OGCODE_LOG_MAX_FILES` | `5` | Files kept |
| `OGCODE_LOG_MAX_AGE_DAYS` | `14` | Age limit |
| `OGCODE_LOG_COMPRESS` | `on` | Compress rotated files |
| `OGCODE_LOG_PROJECT_MAX_AGE_DAYS` | `90` | Prune per-project log directories this old (`0` keeps them forever) |
| `OGCODE_POSTHOG_LOGS` | `on` | Opt out of shipping logs to PostHog |
| `OGCODE_POSTHOG_LOGS_LEVEL` | `warn` | Severity floor for shipped logs |

To watch what the server is doing, run with `OGCODE_LOG_CONSOLE=info`.

Log shipping is **on by default**. Records at or above `OGCODE_POSTHOG_LOGS_LEVEL` are sent (redacted) to PostHog Logs, so the ogcode maintainers can see crashes and errors across installs; set `OGCODE_POSTHOG_LOGS` to `off`, or set `DO_NOT_TRACK` to anything other than `0`, `false`, `no`, or `off`, to turn it off. Setting `OGCODE_LOG_LEVEL` to `off` stops log shipping as well as file logging.


## Checklist

- [ ] ogcode is **not** reachable on its port from the public internet.
- [ ] Access is through an SSH tunnel, **or** a reverse proxy with HTTPS **and** a password, **or** a Cloudflare Tunnel gated by a wildcard Access application (`ogcode tunnel access`).
- [ ] The proxy does not buffer the SSE progress stream: verified by the UI updating live.
- [ ] The global config volume (`~/.ogcode`) and the workspace are mounted at **stable paths**.
- [ ] For remotely-viewable service previews, `OGCODE_PREVIEW_DOMAIN` is set with matching wildcard DNS and TLS.
- [ ] For more than one user, you are using the [control plane](https://github.com/prasenjeet-symon/ogcode/blob/main/controlplane/docs/deploy.md) instead of the standalone server — fronted by a VPN/Tailscale or IP allowlist, since its login has no rate limiting yet.


## See also

- [Remote deployment and security in the README](https://github.com/prasenjeet-symon/ogcode/blob/main/README.md#remote-deployment-and-security): the short version.
- [controlplane/docs/deploy.md](https://github.com/prasenjeet-symon/ogcode/blob/main/controlplane/docs/deploy.md): the hosted, multi-user control plane.
