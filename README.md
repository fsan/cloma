# Cloma - Sandbox Manager

A Go CLI for managing sandboxes for running code agents in isolation, connecting to Ollama running on the host machine.

## Overview

This project creates a secure, isolated environment for code agents using Docker Sandboxes (microVMs), driven by the standalone `sbx` CLI. On older Docker Desktop installs it falls back to the legacy `docker sandbox` plugin. Agents run inside the sandbox while connecting to Ollama on your host machine for inference.

```
┌─────────────────────────────────────────────────────────────┐
│                        Host Machine                          │
│  ┌─────────────────┐    ┌─────────────────────────────────┐ │
│  │     Ollama      │    │          cloma CLI              │ │
│  │  (port 11434)   │    │   run, list, shell, stop, clean │ │
│  └────────┬────────┘    └─────────────────────────────────┘ │
│           │                        │                        │
│           │                        ▼                        │
│           │         ┌──────────────────────────────────┐   │
│           │         │     Docker Sandbox (microVM)     │   │
│           │         │  ┌────────────────────────────┐  │   │
│           └─────────┼──│  Network Proxy (host)      │  │   │
│                     │  │  (allows host:11434 access) │  │   │
│                     │  └────────────────────────────┘  │   │
│                     │              │                    │   │
│                     │              ▼                    │   │
│                     │  ┌────────────────────────────┐  │   │
│                     │  │       Code Agent           │  │   │
│                     │  │  (ANTHROPIC_BASE_URL set)  │  │   │
│                     │  └────────────────────────────┘  │   │
│                     │              │                    │   │
│                     │              ▼                    │   │
│                     │  ┌────────────────────────────┐  │   │
│                     │  │      Workspace             │  │   │
│                     │  │  (git clone repos here)    │  │   │
│                     │  └────────────────────────────┘  │   │
│                     └──────────────────────────────────┘   │
└─────────────────────────────────────────────────────────────┘
```

## Prerequisites

1. **Docker Sandboxes (`sbx`)** installed and on your `PATH`
   - Install from https://docs.docker.com/ai/sandboxes/
   - On older Docker Desktop installs (4.58+), the legacy `docker sandbox`
     plugin is used as a fallback
2. **Ollama** installed and running on host
   ```bash
   # Install Ollama (if not already installed)
   brew install ollama

   # Start Ollama
   ollama serve
   ```
3. **Model pulled** in Ollama (e.g., glm-5:cloud)
   ```bash
   ollama pull glm-5:cloud
   ```

## Installation

### From Source

```bash
# Clone the repository
git clone https://github.com/fsan/cloma.git
cd cloma

# Build
make build

# Install to /usr/local/bin (optional)
make install
```

### Using Go Install

```bash
go install github.com/fsan/cloma/cmd/cloma@latest
```

## Quick Start

```bash
# Run in current directory (workspace is auto-mounted)
cloma

# Run with specific workspace
cloma --workspace ~/myproject

# Run with specific model
cloma --model glm-5:cloud

# List all managed sandboxes
cloma list

# Show live CPU, memory and disk usage
cloma usage

# Restart a sandbox
cloma restart cloma-demo

# Resume an existing sandbox by name (reuses its recorded workspace,
# agent, model, port and extra flags)
cloma run --name cloma-demo

# Rename a sandbox (rebuilt under the new name; see `cloma rename` below)
cloma rename cloma-demo work

# Edit a sandbox network policy or publish a port
cloma policy set --name cloma-demo --allow-ports 3000
cloma ports publish --name cloma-demo --host 8080 --sandbox 3000

# Find and reclaim leftover folders from deleted sandboxes
cloma prune

# Run health checks
cloma doctor

# Inspect inbound and outbound sandbox traffic
cloma net serve        # web UI + HTTP API at http://127.0.0.1:8787
cloma net watch        # streaming console log

# Record full packets for Wireshark
cloma net capture start cloma-demo

# Update to the latest release
cloma update
```

## Menu Bar App (macOS)

cloma ships with an optional Electron app that lives in the macOS
menu bar. It shows all cloma-managed sandboxes and lets you manage them
without opening a terminal:

- **Overview** — running count plus live CPU, memory and disk usage sampled
  from inside each running sandbox, with sparklines of recent samples.
- **Search and filters** — quick status filters, full-text search across
  names, workspaces, agents, templates and network policy entries.
- **Sort and group** — by status, name, creation time, CPU usage or idle time;
  group by workspace, agent or template.
- **Bulk actions** — select several sandboxes (click, ⌘-click, shift-click for
  a range) and start, stop, restart or delete them in one step.
- **Quick actions** — start all stopped, stop all running, or restart all
  running sandboxes from the header menu.
- **Details** — expand a sandbox to see its workspace, agent, template hash,
  creation time, last-used time, network policy, published ports, load average,
  process count and usage history.
- **Usage alerts** — optional macOS notifications when a sandbox stays above
  85% CPU or 90% memory.
- **Idle prompt** — stopped sandboxes unused for 30+ days are summarized in a
  dismissible banner with a one-click Review action.
- **Network policy editor** — edit allowed/blocked host ports and domains; the
  previous rules are revoked before the new policy is applied.
- **Port publishing** — map a host loopback port to a sandbox port and remove
  mappings from the details panel.
- **Rename** — rename a sandbox from its context menu. The app exposes the
  default data-preserving snapshot and an explicit "rebuild from scratch"
  option, and refreshes the list when the new name is ready.
- **Lifecycle actions** — start, stop, restart, stream logs, open a shell,
  reveal the workspace in Finder, or delete safely through `cloma clean`.
- **Cleanup tab** — scan `~/.cloma` and Docker's sandbox VM state for orphaned
  metadata, scratch workspaces, `--tempfs` folders, network captures and VM
  directories. Expand any category to inspect its exact items, sizes, age,
  ownership evidence and reveal paths in Finder. A retention selector limits
  results to items untouched for 7, 30 or 90 days; the scan is always a dry run
  and deletion requires confirmation. Docker VM folders are only cleanable when
  cloma's registry or ownership tombstone proves they belong to cloma;
  unverified `cloma-*` VM folders are listed with their size but never deleted.
  Active network captures are not listed for deletion; completed/failed
  captures and stale temp files are.
- **Log window** — search and highlight, show only matching lines, cap the
  retained line count, copy, and export the visible log to a file.
- **Network monitor window** — opens the embedded `cloma net` web UI in a
  normal, resizable window with live flows, host policy decisions, packet
  captures and the Wireshark-style inspector. The app starts `cloma net serve`
  automatically (or reuses one already on `127.0.0.1:8787`) and stops a server
  it started when the window closes. Use the globe button, the header menu,
  the tray menu, or `⌘3`.
- **Menu bar counter** — the tray icon shows how many sandboxes are running.
- **Update check** — check the latest cloma release from the header menu and
  open the releases page when an update is available.

Everything delegates to the `cloma` CLI, so removal also clears cloma's
registry entry and any `--tempfs` workspace instead of leaving leftovers.

### Building and installing

From the repository root:

```bash
# Build the app (produces electron-app/dist/mac-arm64/Cloma.app)
make build-app

# Build and install it to /Applications (or ~/Applications)
make install-app

# Remove build artifacts (dist, generated icons)
make clean-app
```

Or via the cloma CLI:

```bash
# Build and install the app
cloma app install

# Rebuild and reinstall (always rebuilds)
cloma app update

# Remove the app from /Applications
cloma app uninstall

# Remove build artifacts (dist, generated icons)
cloma app clean
```

To remove both the CLI and the app from the system:

```bash
make uninstall
```

The build script downloads the official Electron release directly and assembles
the `.app` bundle by hand — no `npm` or `node_modules` required. The app
shells out to the `cloma` and `sbx` CLIs, so both must be on your `PATH`
(the legacy `docker` CLI is used when `sbx` is not installed).

### Running from the menu bar

Once installed, launch **Cloma** from Applications. A **“C”** icon
appears in the menu bar. Click it to see your sandboxes and act on them.

### macOS “cannot be opened” / “Launch failed” / Gatekeeper

The bundle is assembled from the official Electron release and then modified
(swapped `Info.plist`, app files, and icon), which invalidates Electron's
original code signature. On Apple Silicon the kernel kills unsigned or
invalidly-signed executables on launch, producing errors like `"Cloma" cannot
be opened` or `Launchd job spawn failed` (POSIX 111).

Two things are required for the bundle to launch:

1. **Intact framework symlinks.** macOS frameworks use a versioned directory
   layout with symlinks (`Versions/Current -> A`, top-level `Resources`,
   `Helpers`, etc. are symlinks into `Versions/Current/`). The build script
   extracts the Electron zip preserving these symlinks; if they are broken
   (e.g. extracted with a tool that writes symlinks as regular text files),
   `codesign` reports "embedded framework contains modified or invalid version"
   and macOS refuses to launch. Run `make clean-app` to clear the cache and
   rebuild if you ever see that error.

2. **Inside-out ad-hoc signing with JIT entitlements.** A simple
   `codesign --force --deep --sign -` is **not sufficient** for Electron on
   Apple Silicon: the V8 engine requires JIT entitlements, and nested
   frameworks/helpers must be signed individually (inside-out). `make install-app`
   and `cloma app install` handle this automatically when run on macOS. If you
   build inside the Linux sandbox and copy the bundle to the host manually, run
   on the host afterwards:

```bash
# Inside-out ad-hoc signing with Electron JIT entitlements:
electron-app/scripts/sign-app.sh "/Applications/Cloma.app"
# Clear the quarantine attribute:
xattr -cr "/Applications/Cloma.app"
```

## Commands

### `cloma run` (default)

Run an agent in an isolated Docker sandbox.

```bash
# Basic usage - uses current directory as workspace
cloma

# Specify workspace
cloma --workspace /path/to/project

# Specify model
cloma --model glm-4.7-flash

# Pass additional flags to the agent
cloma --flags '--allow-dangerously-skip-permissions'

# Combine options
cloma -w ~/myproject -m glm-4.7-flash --flags '--verbose'

# Apply a template layer (see Templates below)
cloma --template my-claude
cloma -t ./team-setup.zip
cloma --no-template    # ignore a template recorded for an existing sandbox
```

### Choosing the code agent

By default `cloma run` launches **Claude Code** inside the sandbox. Pass
`--agent grok` to launch **Grok Build** (`grok`), `--agent kimi` to launch
**Kimi Code** (`kimi`), `--agent openclaw` to launch **OpenClaw** (`openclaw`),
`--agent junie` to launch **Junie CLI** (`junie`), `--agent pi` to launch
the **Pi coding agent** (`pi`), or `--agent dsh` to launch **DeepSeek Harness**
(`dsh`) instead. All agents are driven by the same Ollama instance running on
your host.

```bash
# Launch Grok Build (default model)
cloma --agent grok

# Launch Grok Build with a specific model and workspace
cloma --agent grok -w ~/myproject -m glm-4.7-flash

# Launch Kimi Code
cloma --agent kimi

# Launch Kimi Code with a specific model and workspace
cloma --agent kimi -w ~/myproject -m glm-4.7-flash

# Launch OpenClaw
cloma --agent openclaw

# Launch OpenClaw with a specific model and workspace
cloma --agent openclaw -w ~/myproject -m glm-4.7-flash

# Launch Junie CLI
cloma --agent junie

# Launch Junie CLI with a specific model and workspace
cloma --agent junie -w ~/myproject -m glm-4.7-flash

# Launch Pi coding agent
cloma --agent pi

# Launch Pi coding agent with a specific model and workspace
cloma --agent pi -w ~/myproject -m glm-4.7-flash

# Launch DeepSeek Harness (web UI forwarded to http://localhost:3080)
cloma --agent dsh

# Launch DeepSeek Harness with a specific model and workspace
cloma --agent dsh -w ~/myproject -m glm-4.7-flash
```

### Interactive mode (`--interactive` / `-i`)

Pass `--interactive` (or `-i`) to `cloma` / `cloma run` to fill in the options
through a wizard instead of flags. Required parameters are asked one at a
time, then the optional ones, and a final confirmation shows the resolved
configuration before anything is created:

```bash
cloma -i
```

```text
=== Cloma interactive setup ===
Press Enter to accept the [default]. Ctrl-C aborts.

Workspace directory [~/myproject]:            ← existing dir, or offer to create
Ollama port [11434]:
Model:                                       ← numbered list of what Ollama
   1) glm-5:cloud (default)                     actually reports on that port
   2) glm-4.7-flash
   3) other (enter a model name)
Select [1-3, default 1]:
Code agent:
   1) Claude Code (default)
   ...
   6) Pi coding agent
   7) DeepSeek Harness
Select [1-7, default 1]:

Optional settings (press Enter to accept the default):
Instance name (empty = auto-derived from workspace):
Extra agent flags (empty = none):
Add env var (empty = done):                  ← repeat KEY=VALUE until empty
Use an ephemeral in-memory (tmpfs) workspace instead? [y/N]:

=== Configuration ===
  Agent:     Claude Code (claude)
  ...
Proceed [Y/n]:
```

Details:

- **Flags and config act as defaults** — `-i` combines with them, so
  `cloma -i -m glm-4.7-flash --agent pi` only prompts for what you did not
  already provide.
- **The model list is live** — it is fetched from the Ollama instance on the
  chosen port; a model name entered manually is verified against it. If
  Ollama is not reachable, the model is entered as free text and checked
  later during the preflight.
- **Workspace paths** accept `.`, `~` and relative paths; a path that does
  not exist triggers an offer to create it.
- **Empty input accepts the default** everywhere; Ctrl-C (or declining the
  final `Proceed`) aborts without creating anything.

### Setting environment variables in the sandbox

Pass `--env` (repeatable, `-e` for short) to inject environment variables into
the agent process running inside the sandbox. Each value must be `KEY=VALUE`:

```bash
cloma --flags '--yolo' --model 'kimi-k3:cloud' \
  --env 'KIMI_CODE_EXPERIMENTAL_FLAG=1' \
  --env 'KIMI_CODE_EXPERIMENTAL_SECONDARY_MODEL=1' \
  --env 'KIMI_SECONDARY_MODEL=kimi-k2.7-code:cloud' \
  --agent kimi --name kimi-agent
```

User-supplied variables are applied last, so they can override the cloma-managed
defaults (e.g. `CLOMA_MODEL`) when needed.

### Network policy (`--network-policy` / `-N`)

Sandbox network access to the host is default-deny: everything is blocked
except the ports cloma registers at launch — by default only the Ollama port
(reachable inside the sandbox as `host.docker.internal:<port>`). That's why
`curl http://host.docker.internal:8881` from inside the sandbox fails. Host
access is granted from the host with a sandbox-scoped rule
(`sbx policy allow network --sandbox <name> host.docker.internal:<port>`);
running `sbx policy allow` from inside the sandbox does not help.

Pass `--network-policy` (short `-N`) with a YAML file to declare additional
host ports the sandbox may reach, plus external domains to allow or block:

```yaml
# policy.yaml
allow:
  # Host ports reachable as host.docker.internal:<port> inside the sandbox
  host_ports: [8881, 3000]
  # External internet domains the sandbox may reach
  domains: [api.github.com, registry.npmjs.org]
block:
  # Host ports that must NOT be reachable. Blocking the Ollama port
  # revokes cloma's automatic allow — the agent will lose its model backend.
  host_ports: []
  # External domains the sandbox may not reach (otherwise reachable via
  # the sandbox microVM's outbound egress)
  domains: [example.com]
```

```bash
cloma -N policy.yaml
```

Semantics:

- **Host ports are default-deny**: `block.host_ports` simply means "do not
  allow" — useful only to revoke cloma's automatic Ollama allow (which
  produces a loud warning, since the agent can no longer reach its model).
- **Domains are default-allow** (the sandbox has direct internet egress),
  so `allow.domains` mostly matters on restricted setups, while
  `block.domains` actively denies egress with an sbx deny rule.
- Block entries win: the same port or domain in both sections is rejected
  at load time as a likely mistake.
- The file is validated before anything is created — typos (strict YAML
  keys), out-of-range ports, and host-style entries in `domains` (use
  `host_ports` for `localhost`/`host.docker.internal` targets) fail fast.
- Entries that cannot be applied (e.g. the installed sandbox CLI does not
  support denying a domain) are reported as warnings at launch instead of
  aborting.

Host ports and domains are both sandbox-scoped sbx network rules. On the
legacy `docker sandbox` plugin, host ports go through the sandbox proxy while
domain deny falls back to a best-effort in-sandbox `sbx policy` call, warning
if neither mechanism works.

### Network inspection (`cloma net`)

`cloma net` is cloma's network inspection layer. It merges two complementary
sources into one live stream:

- **Live sockets** read inside each running sandbox (`ss`, or `/proc/net` as a
  fallback), showing each connection's direction, local and peer addresses,
  owning process, socket state and byte counters.
- **The sandbox proxy policy log** (`sbx policy log --json`), showing the
  external hosts a sandbox contacted, whether the request was allowed or
  blocked, the matching rule and reason, and the request count.

Inspection is read-only. It never changes sandbox network rules or host
networking, and it only samples sandboxes the CLI reports as running (so it
cannot wake a stopped sandbox).

#### Streaming console

```bash
# Every cloma-managed sandbox
cloma net watch

# One sandbox, outbound only
cloma net watch cloma-demo --direction outbound

# Filter by host, process, address or rule; machine-readable output
cloma net watch --q anthropic
cloma net watch --json

# Attach to a running `cloma net serve` instead of capturing locally
cloma net watch --api http://127.0.0.1:8787
```

Example output:

```text
14:02:11 cloma-demo OUT    tcp 192.168.64.2:52134 -> 104.18.32.7:443 node(214) https ↑1.2kB ↓9.0kB
14:02:11 cloma-demo ALLOW  api.anthropic.com forward ×1 (8 total) rule=domain-allowed
14:02:12 cloma-demo IN     tcp 192.168.64.1:50122 -> 192.168.64.2:3080 node(214) dsh
14:02:12 cloma-demo BLOCK  blocked.example.com transparent ×1 (3 total) rule=domain-blocked policy
14:02:14 cloma-demo CLOSE  tcp 192.168.64.2:52134 -> 104.18.32.7:443 node(214) https ↑1.2kB ↓9.0kB closed
```

Colors are used only on a terminal; `--json` emits one JSON event per line,
and `NO_COLOR=1` or `--no-color` disables ANSI colors.

#### Web UI and HTTP API

```bash
cloma net serve                       # http://127.0.0.1:8787
cloma net serve --open                # also open the browser
cloma net serve --interval 1s         # sample sockets more often
cloma net serve --no-policy           # sockets only (no policy log)
cloma net serve --sandbox cloma-demo  # observe one sandbox
```

The server binds to `127.0.0.1` by default. Binding to any other interface
requires `--token`, which clients pass as `Authorization: Bearer <token>` or a
`?token=` query parameter (`--open` adds it to the URL it opens). The embedded
UI assets are public; everything under `/api/` requires the token. When
exposing the server beyond loopback, put it behind a TLS tunnel or a trusted
network — the token travels in clear text otherwise.

| Endpoint | Description |
|----------|-------------|
| `GET /api/health` | Version, uptime, store and subscriber counts |
| `GET /api/sandboxes` | Per-sandbox connection, listener and host counts |
| `GET /api/flows` | Active connections |
| `GET /api/hosts` | Proxy decisions per host (allowed and blocked) |
| `GET /api/events` | Retained events (`since`, `limit`) |
| `GET /api/stream` | Server-Sent Events stream of new events |
| `GET /api/captures` | List packet captures (`sandbox`, `status`, `limit`) |
| `POST /api/captures/start` | Start captures (`{"sandboxes": [...], "filter": "...", "interface": "any"}`) |
| `POST /api/captures/stop` | Stop captures (`{"ids": [...]}`, `{"sandboxes": [...]}`, or `{"all": true}`) |
| `GET /api/captures/{id}` | One capture's metadata |
| `GET /api/captures/{id}/pcap` | Download the pcap (Wireshark-ready) |
| `GET /api/captures/{id}/packets` | Decoded packet summaries (`limit`, `filter`) |
| `GET /api/captures/{id}/packets/{number}` | Full packet detail: protocol tree and hex bytes |
| `DELETE /api/captures/{id}` | Stop (if needed) and delete a capture |
| `GET /` | Embedded web UI (live log, connections, hosts and captures) |

Capture mutation endpoints require `Content-Type: application/json`.

`/api/flows`, `/api/hosts`, `/api/events` and `/api/stream` accept `sandbox=`
and `q=` filters. The flow endpoints also accept `direction=` (`inbound`,
`outbound`, `listen`, `loopback`), the host endpoints accept `verdict=`
(`allowed`, `blocked`), and `/api/events`/`/api/stream` accept `kind=`. Values
may be repeated or comma-separated. The SSE stream honours `Last-Event-ID`, so
a reconnecting client resumes without gaps; add `since=0` to replay the
retained history before streaming live (otherwise it starts at the current
end):

```bash
# Watch one sandbox's outbound traffic from a script
curl -N 'http://127.0.0.1:8787/api/stream?sandbox=cloma-demo&direction=outbound'

# Recent blocked host decisions
curl 'http://127.0.0.1:8787/api/hosts?verdict=blocked'
```

#### One-shot tables

```bash
# Active connections in running sandboxes
cloma net flows
cloma net flows --listeners           # include listening sockets
cloma net flows cloma-demo --json

# Hosts contacted, according to the proxy policy log
cloma net hosts
cloma net hosts --verdict blocked
cloma net hosts --json
```

#### Packet captures (Wireshark-ready)

`cloma net capture` records full packets with `tcpdump`, one pcap per sandbox.
Captures run detached inside the sandbox, so they keep recording after the
command that started them exits. Stopping a capture downloads its pcap to the
host and records the packet count.

```bash
# Start in one or more running sandboxes
cloma net capture start cloma-demo
cloma net capture start cloma-a cloma-b --filter 'tcp port 443'
cloma net capture start --all --filter 'udp port 53'

# List, stop, and inspect
cloma net capture list
cloma net capture stop cap-1700000000-aa11bb22
cloma net capture stop --all
cloma net capture packets cap-1700000000-aa11bb22 --limit 200
cloma net capture packets cap-1700000000-aa11bb22 \
  --filter 'tcp.port == 443 and ip.addr == 10.0.0.1'

# Open in Wireshark
cloma net capture download cap-1700000000-aa11bb22 -o demo.pcap
wireshark demo.pcap

# Remove the capture and its pcap
cloma net capture rm cap-1700000000-aa11bb22
```

Options:

- `--filter` / `-f` is a standard BPF expression.
- `--interface` / `-i` defaults to `any` (all VM interfaces, including
  loopback); use `eth0` for Ethernet framing instead of Linux cooked capture.
- `--snaplen` limits bytes captured per packet (default: full packets).

The web UI adds a **Captures** tab with sandbox checkboxes, a filter field,
Start/Stop buttons, pcap download, a decoded packet list, and Delete. Starting
from the UI with several sandboxes selected creates one capture per sandbox.

Completed/failed captures and stale capture temp files can also be inspected
and removed from the Cleanup tab or with:

```bash
cloma prune --captures            # dry run
cloma prune --force --captures    # delete completed/failed captures
```

Active captures are never deleted by cleanup; stop them first in the network
monitor or with `cloma net capture stop`.

#### Packet inspector

Use the **Packet inspector** button in the top bar (or **Inspect** on a
completed capture) to open the Wireshark-style view. It has:

- a capture selector;
- a **display filter** bar (server-side, Wireshark syntax subset);
- a packet list with a selected row and up/down keyboard navigation;
- a collapsible protocol tree for the selected frame — Frame, Ethernet/SLL,
  VLAN, IPv4/IPv6, TCP/UDP/ICMP/ARP, HTTP, DNS and TLS fields;
- a hex + ASCII dump. Clicking a field highlights its bytes in the dump;
  copy buttons copy the raw hex, the decoded ASCII, or the whole protocol tree.

Display filters support comparisons, `contains`, `matches` (regular
expressions), parentheses, and `and` / `or` / `not`:

```text
tcp.port == 443
ip.addr == 10.0.0.0/8
ip.addr != 172.17.0.*
http.request.method == "GET" and http.host contains "example"
dns.qry.name contains "example.com"
tls.handshake.extensions_server_name contains "example"
tcp.flags.syn == 1 and not arp
frame.len > 100
```

Useful fields include `ip.src`/`ip.dst`/`ip.addr`, `ipv6.*`, `tcp.port` /
`tcp.srcport` / `tcp.dstport`, `udp.port`, `tcp.len`, `tcp.flags.*`,
`http.request.method` / `http.request.uri` / `http.host` / `http.response.code`,
`dns.qry.name` / `dns.a` / `dns.cname`, and
`tls.handshake.extensions_server_name`. Bare protocol names (`tcp`, `udp`,
`http`, `dns`, `tls`, `arp`, `ip`, `ipv6`, `icmp`, `icmpv6`) test for a layer;
`tcp contains "GET"` searches the TCP payload. IP fields accept CIDR blocks
(`ip.addr != 172.17.0.0/24`) and octet wildcards (`ip.addr != 172.17.0.*`).

Captures are stored under `~/.cloma/net/captures` (override with
`CLOMA_NET_CAPTURE_DIR`, or set `CLOMA_STATE_DIR` for the whole state tree) as
mode-0600 pcap and metadata files. New sandboxes get `tcpdump` during
provisioning; existing sandboxes install it on demand at capture start (the
sandbox needs apt/network access for that).

#### What it can and cannot see

- The flow/log views report **flow metadata, not payloads**: addresses, ports,
  processes, states, byte totals and policy verdicts. There is no TLS
  interception. Full packets are available only through `cloma net capture`.
- Hostnames for proxied HTTP(S) traffic come from `sbx policy log`. Other
  egress (for example non-HTTP TCP or UDP shown as proxy type `network`) may
  appear as IP addresses.
- The policy log requires the standalone `sbx` CLI. On the legacy
  `docker sandbox` backend, `cloma net` still shows live connections and
  reports that host decisions are unavailable.
- The preferred in-sandbox collector is `ss` from iproute2. If it is missing,
  the `/proc/net` fallback still reports connections and states, but byte
  counters are absent and process names come from a `/proc/<pid>/fd` scan.
- Sampling uses one `exec` per running sandbox per interval; raise `--interval`
  on hosts with many sandboxes or busy CLIs.
- The event history is kept in memory (10,000 events) and resets when the
  server restarts. Use `--json`, `/api/events`, or the SSE stream to retain it
  externally.
- Packet captures are full pcap files (unlike the flow metadata above) and can
  be opened in Wireshark. A capture must be running before you can stop it,
  and must be stopped before its pcap or packet list is available. Captures
  run detached in the sandbox, so they survive a CLI/server restart; stop them
  explicitly (or delete them) to end recording. pcap files stay on the host
  until deleted.
- The inspector decodes application protocols from a single transport segment
  (HTTP headers/body, DNS questions/answers, TLS ClientHello SNI). It does not
  reassemble TCP streams, decrypt TLS, decompress bodies, or decode HTTP/2.
  Application decoding is best-effort; unknown payloads appear as `Data`.
- The browser hex view renders at most 8 KiB and the packet list at most 5,000
  matches; the downloaded pcap is the authoritative full capture. Display
  filters are applied server-side over the whole capture, while the list shows
  the first matches.

### Agent-specific configuration

When `--agent grok` is used, cloma writes a `~/.grok/config.toml` inside the
sandbox pointing Grok Build at the host Ollama instance (OpenAI-compatible
`/v1` endpoint) and selects the model via `grok -m ollama`. No `grok login` is
required — a dummy API key is written into the model config so Grok Build
runs against the local Ollama without browser authentication.

When `--agent kimi` is used, cloma writes a `~/.kimi-code/config.toml` inside
the sandbox pointing Kimi Code at the host Ollama instance (OpenAI-compatible
`/v1` endpoint, `type = "openai"`) and selects the model via `kimi -m ollama`.
No `kimi login` is required — a dummy API key is embedded in the provider
entry so Kimi Code runs against the local Ollama without OAuth authentication.

By default Kimi Code's subagents use the same Ollama model as the main agent.
Set `KIMI_SECONDARY_MODEL` (via `--env`) to a different Ollama model tag so
spawned subagents use it instead; cloma verifies it exists in Ollama and
registers it in the config. Pull it on the host first
(e.g. `ollama pull kimi-k2.7-code:cloud`).

Kimi Code's OpenAI client (Node `fetch`) cannot use cloma's network proxy,
which accepts only non-tunneling requests (curl-style), while `fetch` ignores
`HTTP_PROXY` and tunnels when forced — the proxy rejects that. cloma
therefore starts a tiny local relay (`~/.ollama-relay/relay.py`, needs
`python3`, installed automatically during provisioning) that Kimi's `fetch`
talks to on `127.0.0.1:18999` and which forwards to the host Ollama through
the proxy the way curl does. The relay is started automatically at launch.
The relay is shared with OpenClaw and can be tuned via `--env`:

| Env var | Default | Description |
|---------|---------|-------------|
| `OLLAMA_RELAY_PORT` | `18999` | Local port the relay listens on (`KIMI_RELAY_PORT` is honored as a legacy fallback) |
| `OLLAMA_RELAY_UPSTREAM` | `http://host.docker.internal:11434` | Where the relay forwards to (`KIMI_RELAY_UPSTREAM` is honored as a legacy fallback) |

When `--agent openclaw` is used, cloma writes a `~/.openclaw/openclaw.json`
inside the sandbox pointing OpenClaw at the host Ollama instance (native
`ollama` API, no `/v1`) and selects the model via the `ollama/<model>` model
ref. No `openclaw onboard` wizard is required. OpenClaw is a Node.js
application and requires Node.js 22+; cloma installs it automatically during
provisioning when missing or outdated. Like Kimi Code, OpenClaw is Node-based
and so uses the same local relay to bridge its `fetch` to the host Ollama
through the non-tunneling proxy.

Because the agent runs in an isolated sandbox, the generated config enables a
permissive, coding-focused toolset:

- **`coding` tool profile** — fs (read/write/edit/apply_patch), shell exec,
  sessions/subagents, memory, web, agents and plugin tools.
- **Web search + web fetch** — see [Web search providers](#web-search-providers)
  below for the provider options, key requirements, and network paths.
- **Memory + planning + loop safety** — `update_plan` (on by default),
  `memory_search/get`, and `tools.loopDetection` enabled.
- **Forced code mode** and **`sessions.visibility: "tree"`** for multi-step
  coding with visible subagents.
- **Subagent file attachments** (`tools.sessions_spawn.attachments`) so spawned
  subagents receive inline file context for multi-file tasks.
- **Shell/exec tuning** (`tools.exec`) — 1800s command timeout, notify on
  background-command exit, command highlighting, and `applyPatch` enabled.
- **Image understanding** via an Ollama vision model (default `llava`; pull it
  on the host with `ollama pull llava`), and an empty **MCP server map** ready
  for servers you define later.
- **Optional Telegram bot** — see [Telegram bot channel](#telegram-bot-channel)
  below; enabled only when you pass a bot token.

> **Skills:** OpenClaw has no non-interactive "install recommended skills"
> command (recommendations come from the interactive onboarding/bootstrap flow),
> so cloma does not auto-install any. The `skill_workshop` tool is available via
> the coding profile; install specific skills with
> `openclaw skills install @owner/<slug>`.

Tune OpenClaw from cloma with `--env` (each `KEY=VALUE`):

| Env var | Default | Description |
|---------|---------|-------------|
| `OPENCLAW_VISION_MODEL` | `llava` | Ollama vision model for image understanding (must be pulled on the host) |
| `OPENCLAW_WEB_SEARCH_PROVIDER` | `ollama` | Web search provider (`ollama`, `duckduckgo`, `brave`, …) |
| `TELEGRAM_BOT_TOKEN` | (unset) | Telegram bot token from @BotFather. When set, enables the Telegram channel and cloma launches the OpenClaw gateway instead of the TUI |
| `TELEGRAM_ALLOW_FROM` | (unset) | Comma-separated numeric Telegram user IDs allowed to DM the bot |
| `TELEGRAM_DM_POLICY` | `pairing` | DM policy: `pairing` \| `allowlist` \| `open` \| `disabled` |
| `TELEGRAM_GROUP_POLICY` | `allowlist` | Group policy: `allowlist` \| `open` \| `disabled` |
| `TELEGRAM_GROUP_ALLOW_FROM` | (unset) | Comma-separated numeric user IDs allowed to trigger the bot in groups |

```bash
# OpenClaw with a different vision model and keyless DuckDuckGo web search
cloma --agent openclaw \
  --env 'OPENCLAW_VISION_MODEL=llama3.2-vision' \
  --env 'OPENCLAW_WEB_SEARCH_PROVIDER=duckduckgo'
```

When `--agent junie` is used, cloma installs the **Junie CLI** (JetBrains) —
specifically the Early Access Program (EAP) build, because pointing Junie at a
local model requires custom model profiles, an EAP-only feature — and writes a
custom model profile to `~/.junie/models/ollama.json` inside the sandbox. The
profile targets the local relay (which forwards to the host Ollama using the
OpenAI-compatible `/v1/chat/completions` endpoint) and is selected with
`junie --model custom:ollama`. Junie has no documented flag or environment
variable for a custom OpenAI-compatible base URL, so a custom model profile is
the only way to drive it from a local Ollama instance; a dummy API key
(`ollama`) satisfies the credential field since Ollama ignores it. Like Kimi
Code and OpenClaw, Junie uses the shared local relay to bridge its HTTP client
to the host Ollama through the non-tunneling proxy, so `python3` is installed
during provisioning.

Tune Junie from cloma with `--env` (each `KEY=VALUE`):

| Env var | Default | Description |
|---------|---------|-------------|
| `JUNIE_FASTER_MODEL` | (unset) | Optional lighter Ollama model for quick tasks (summarization, autocomplete); must be pulled on the host |
| `JUNIE_TEMPERATURE` | `0.3` | Sampling temperature written into the model profile |
| `JUNIE_THEME` | `Dark` | Terminal theme written to `~/.junie/settings.json` (`selectedTheme`): `Dark`, `Light`, `Auto` or `Code` (case-insensitive). cloma defaults to dark because Junie's `Auto` probes the OS/GTK theme and `COLORFGBG`, none of which exist in a headless sandbox, so `Auto` falls back to light. An existing `selectedTheme` (e.g. set via the TUI's `/settings`) is preserved |
| `OLLAMA_RELAY_PORT` | `18999` | Local relay port (`KIMI_RELAY_PORT` is honored as a legacy fallback) |
| `OLLAMA_RELAY_UPSTREAM` | `http://host.docker.internal:11434` | Where the relay forwards to |

```bash
# Junie CLI with a faster sidekick model for quick tasks
cloma --agent junie \
  --env 'JUNIE_FASTER_MODEL=qwen2.5-coder:1.5b'
```

When `--agent pi` is used, cloma installs the **Pi coding agent**
([pi.dev](https://pi.dev)) — a minimal terminal coding harness — via its
official installer (`curl -fsSL https://pi.dev/install.sh | sh`, which runs
non-interactively inside the sandbox) and writes a custom provider to
`~/.pi/agent/models.json` inside the sandbox. The provider targets the local
relay (which forwards to the host Ollama using the OpenAI-compatible `/v1`
chat-completions endpoint) and is selected with `pi --model ollama/<model>`.
Pi has no documented flag or environment variable for a custom base URL, so
`models.json` is the supported way to drive it from a local Ollama instance; a
dummy API key (`ollama`) satisfies Pi's auth-presence requirement since Ollama
ignores it, and the `compat` flags disable the `developer` role and
`reasoning_effort` request fields that Ollama's OpenAI-compatible server
rejects. Pi is a Node.js application (requires Node.js 22.19+ and npm), so
like Kimi Code, OpenClaw and Junie it uses the shared local relay to bridge
its Node fetch to the host Ollama through the non-tunneling proxy; Node.js 22
and `python3` are installed during provisioning. cloma also merges safe
defaults into `~/.pi/agent/settings.json` (`defaultProjectTrust: always` so
the interactive project-trust prompt does not block startup, the Ollama
provider as the default model, install telemetry off) without overwriting
values you set via `/settings`.

Tune Pi from cloma with `--env` (each `KEY=VALUE`):

| Env var | Default | Description |
|---------|---------|-------------|
| `OLLAMA_RELAY_PORT` | `18999` | Local relay port (`KIMI_RELAY_PORT` is honored as a legacy fallback) |
| `OLLAMA_RELAY_UPSTREAM` | `http://host.docker.internal:11434` | Where the relay forwards to |
| `PI_SKIP_VERSION_CHECK` | `1` | Set `0` to let Pi probe pi.dev for updates at startup |

```bash
# Pi coding agent against a specific Ollama model
cloma --agent pi -m glm-4.7-flash
```

When `--agent dsh` is used, cloma installs **DeepSeek Harness**
([github.com/deepseek-ai/deepseek-harness](https://github.com/deepseek-ai/deepseek-harness))
— DeepSeek's "everything-is-a-plugin" agent harness — from npm
(`npm install -g @deepseek-ai/dsh`) and writes its settings to
`~/.dsh/settings.yaml` inside the sandbox. An OpenAI-compatible `ollama`
provider is declared under `llm-pi-ai.providers` pointing at the local relay
(which forwards to the host Ollama's `/v1` endpoint), and
`agent-default-model` selects it by default. A dummy API key (referenced via
`apiKeyEnv`) satisfies dsh's credential check; Ollama ignores it. dsh is a
Node.js application (requires Node.js `^22.19 || >=24` and npm), so like the
other Node agents it uses the shared local relay to bridge its Node fetch to
the host Ollama through the non-tunneling proxy; Node.js 22 and `python3` are
installed during provisioning.

**dsh has no terminal UI.** Its only interactive surface is the web UI served
by `dsh web` (default `http://127.0.0.1:3080`, loopback-only — dsh rejects
binding `0.0.0.0`). Because `sbx port publish` requires a service bound to all
interfaces, cloma instead forwards the port to your host over the **sandbox
SSH integration** (`ssh -N -L`) and prints the URL (`http://localhost:3080`,
or the next free port if 3080 is taken). This needs a one-time
`sbx setup ssh` so `~/.ssh/config` has the managed `Host *.sbx` block; if the
forward cannot be established, cloma warns and prints the manual command to
run yourself. In the web UI, pick the workspace directory from the in-UI
picker (`/home/agent`-style paths inside the sandbox; your mounted workspace
is the path shown by cloma at launch).

Tune dsh from cloma with `--env` (each `KEY=VALUE`):

| Env var | Default | Description |
|---------|---------|-------------|
| `OLLAMA_RELAY_PORT` | `18999` | Local relay port (`KIMI_RELAY_PORT` is honored as a legacy fallback) |
| `OLLAMA_RELAY_UPSTREAM` | `http://host.docker.internal:11434` | Where the relay forwards to |
| `DSH_WEB_PORT` | `3080` | Port the web UI listens on inside the sandbox; cloma forwards this same port, so change it only if you also forward manually |
| `DSH_PERMISSION_MODE` | `danger-full-access` | dsh tool permission mode; the default lets the autonomous agent edit/run without approval prompts (the sandbox is disposable) |
| `DSH_TELEMETRY_DISABLED` | `1` | dsh telemetry off so the agent makes no outbound calls beyond the relay |

```bash
# DeepSeek Harness against a specific Ollama model
cloma --agent dsh -m glm-4.7-flash
```

> **Preview software.** DeepSeek Harness is a developer preview (currently
> `0.1.x`/`0.2.0-rc.x`) and ships compatibility-breaking changes, so the
> `settings.yaml` schema and CLI flags above may shift.

#### Web search providers

Web search is enabled by default with `OPENCLAW_WEB_SEARCH_PROVIDER=ollama`.
The provider decides where queries go and whether an API key is required:

| Provider | API key? | Network path from the sandbox | Notes |
|----------|----------|--------------------------------|-------|
| `ollama` (default) | No | sandbox → relay (`127.0.0.1:18999`) → host Ollama → Ollama Cloud | Reuses the existing relay, so no new sandbox egress. Requires `ollama signin` on the host so Ollama can reach Ollama Cloud. |
| `duckduckgo` | **No** | sandbox → `duckduckgo.com` directly | Keyless. Needs the Docker Desktop microVM to have outbound internet egress (cloma's proxy only covers `localhost:11434` → host Ollama). |
| `brave` | Yes (`BRAVE_API_KEY`) | sandbox → Brave API directly | Needs a Brave API key; otherwise set via `--env 'BRAVE_API_KEY=...'`. Same egress caveat as `duckduckgo`. |
| others (`gemini`, `grok`, `kimi`, `perplexity`, `tavily`, `exa`, `searxng`, …) | Varies | sandbox → provider API directly | See the OpenClaw [web search docs](https://docs.openclaw.ai/tools/web); most need a key. |

Keyless providers (`ollama`, `duckduckgo`, `parallel-free`, `codex`) are never
auto-selected by OpenClaw — they must be named explicitly via
`OPENCLAW_WEB_SEARCH_PROVIDER`, which is what the `--env` override does.

```bash
# Keyless, no host setup — DuckDuckGo reaches the internet from the sandbox
cloma --agent openclaw --env 'OPENCLAW_WEB_SEARCH_PROVIDER=duckduckgo'

# Brave with an API key
cloma --agent openclaw \
  --env 'OPENCLAW_WEB_SEARCH_PROVIDER=brave' \
  --env 'BRAVE_API_KEY=YOUR_KEY'
```

> **Note on `ollama` web search:** the relay forwards the request to the host
> Ollama's `/api/web_search` endpoint, which in turn calls Ollama Cloud. If
> the host Ollama isn't signed in (`ollama signin`) or can't reach the
> internet, `ollama` web search fails — in that case switch to `duckduckgo`,
> which needs no host-side credentials.

#### Telegram bot channel

You can drive the sandboxed OpenClaw agent from Telegram by passing a bot
token. When `TELEGRAM_BOT_TOKEN` is set, cloma enables the `channels.telegram`
block in the config and launches the OpenClaw **gateway** (which hosts the bot
via long-polling) instead of the local TUI — so you chat with the agent from
Telegram rather than the terminal.

```bash
# Minimal: just the bot token (DM policy defaults to "pairing" — you approve
# the first user who pairs with the bot)
cloma --agent openclaw --env 'TELEGRAM_BOT_TOKEN=123:abc'

# Lock the bot to specific Telegram users
cloma --agent openclaw \
  --env 'TELEGRAM_BOT_TOKEN=123:abc' \
  --env 'TELEGRAM_ALLOW_FROM=11111111,22222222' \
  --env 'TELEGRAM_DM_POLICY=allowlist'
```

Get a token from [@BotFather](https://t.me/BotFather) (`/newbot`). Find your
numeric user ID via a bot like @userinfobot, or from `openclaw logs --follow`
after messaging the bot. The token resolves in OpenClaw's default account from
the `TELEGRAM_BOT_TOKEN` env var (config would override env; cloma only sets
the env var, so it stays out of the on-disk config).

> **Network:** the bot long-polls `api.telegram.org`, so the sandbox needs
> outbound internet to that host (same egress caveat as `duckduckgo` web
> search — cloma's proxy only covers `localhost:11434` → host Ollama). Only one
> process may poll a given bot token at a time; a `409` conflict means another
> gateway is using the same token.

| Flag | Short | Default | Description |
|------|-------|---------|-------------|
| `--workspace` | `-w` | `.` (current dir) | Workspace directory |
| `--model` | `-m` | `glm-5:cloud` | AI model to use |
| `--port` | `-p` | `11434` | Ollama port |
| `--flags` | `-f` | (empty) | Additional agent flags |
| `--agent` | | `claude` | Code agent: `claude` (Claude Code), `grok` (Grok Build), `kimi` (Kimi Code), `openclaw` (OpenClaw), `junie` (Junie CLI), `pi` (Pi coding agent) or `dsh` (DeepSeek Harness) |
| `--name` | `-n` | (auto) | Name this cloma instance (overrides the workspace-derived sandbox name). Running an existing name resumes it and reuses its recorded workspace, agent, model, port and flags |
| `--env` | `-e` | (empty) | Environment variable to set in the sandbox (`KEY=VALUE`); repeatable |
| `--interactive` | `-i` | off | Fill in options interactively: prompt for required parameters (workspace, port, model, agent), then optional ones |
| `--tempfs` | | off | Use an ephemeral in-memory (tmpfs) workspace on the host instead of the local directory (falls back to a `/tmp` dir on macOS) |
| `--tempfs-size` | | `1g` | Size of the tmpfs workspace (e.g. `1g`, `512m`); Linux tmpfs only |

### Running multiple instances from the same folder

By default the sandbox name is derived from the workspace path, so a given
folder maps to a single sandbox. Pass `--name` (or `-n`) to give an instance
an explicit name, letting you run several agents against the same workspace
without colliding:

```bash
# Two independent instances sharing ~/myproject
cloma --name one   -w ~/myproject --agent claude
cloma --name two   -w ~/myproject --agent kimi

# When --name is set and --workspace is omitted, an existing sandbox is
# resumed with its recorded workspace (from any directory). A new named
# sandbox defaults to the current directory instead of a random workspace:
cloma --name one
cloma --name two
```

The value is treated as a **label**: cloma slugifies it (lowercase, hyphens
for special chars) and ensures the `cloma-` prefix, so `--name one` becomes
the sandbox `cloma-one`. Passing an already-prefixed name (e.g. one copied
from `cloma list`) is idempotent. A label with no alphanumeric characters is
rejected.

### Resuming a sandbox by name

`cloma run --name <sandbox>` resumes an existing sandbox and reuses what was
recorded at its last launch:

- **Workspace** — when `--workspace` is omitted, the workspace recorded when
  the sandbox was created is used, so the command works from any directory.
  An explicit `--workspace` still wins (and recreates the sandbox if it points
  somewhere else).
- **Agent, model, Ollama port and extra agent flags** — reused unless you pass
  the corresponding flag again. For example, after
  `cloma run --name learning-pi --agent pi --model deepseek-v4.1-flash:1017-cloud`
  once, `cloma run --name learning-pi` launches the same agent and model.
- **Template and network policy** — carried forward from the sandbox record.
- **Environment variables** — deliberately *not* recorded, because they often
  contain secrets. Pass `--env` again on each launch that needs them.

If the recorded workspace no longer exists, cloma stops with an actionable
error instead of silently creating a new sandbox in the current folder. If no
sandbox has the requested name but another cloma sandbox already uses the
current folder, cloma warns and prints the name to resume instead.

Use the same `--name` with the other commands to target a specific instance:

```bash
cloma shell  --name one
cloma stop   --name one
cloma clean  --name one   # or: cloma clean one
```

Named instances show up in `cloma list` like any other (`cloma-one`,
`cloma-two`, ...).

### Using an in-memory workspace (`--tempfs`)

Pass `--tempfs` to run the agent against an ephemeral workspace instead of a
local directory, so the agent's file operations never touch your real
filesystem — anything written is lost when the sandbox is removed.

On **Linux** (with root or passwordless `sudo`), cloma mounts a real in-memory
**tmpfs** on the host (under `~/.cloma/tmpfs/<sandbox>`) and bind-mounts that
into the sandbox. On **macOS** (or Linux without the privileges needed to
mount), cloma falls back to a plain empty directory under `/tmp`
(`/tmp/cloma-<sandbox>`) — still ephemeral and isolated from your project
folders, just backed by disk instead of RAM.

```bash
# Run Claude Code in a 1g in-memory workspace (default size; tmpfs on Linux)
cloma --tempfs

# Run OpenClaw in a 512m in-memory workspace, named for easy cleanup
cloma --tempfs --tempfs-size 512m --agent openclaw --name scratch
```

When `--tempfs` is set, `--workspace` is ignored. The sandbox name is taken
from `--name` when given, otherwise a random `cloma-<hash>` name is generated.
`cloma clean` (or a workspace-driven rebuild) unmounts the tmpfs / removes the
temp directory automatically. `--tempfs-size` only applies to the real tmpfs
mount on Linux; it is ignored by the `/tmp` fallback.

### `cloma list`

List all cloma-managed sandboxes. The output includes the sandbox name,
status, agent, template layer, creation time, last-used time, network policy,
workspace path, and (in JSON) published ports.

```bash
# Human-readable output
cloma list

# JSON output for scripting
cloma list --json

# Example output:
# NAME                            STATUS    AGENT    TEMPLATE    CREATED               POLICY        WORKSPACE
# ----------------------------------------------------------------------------------------------------------------------------
# cloma-myproject-a1b2c3d4        running   claude   my-claude   2026-08-18 15:04:05   :11434        myproject
# cloma-another-project-e5f6g7h8  stopped   grok     -           2026-08-18 14:22:10   :11434 :8881   another-project
```

### `cloma shell`

Open an interactive shell in the sandbox.

```bash
# Open shell in current workspace's sandbox
cloma shell

# Open shell in specific workspace's sandbox
cloma shell --workspace ~/myproject
```

### `cloma stop`

Stop one or more running sandboxes.

```bash
# Stop current workspace's sandbox
cloma stop

# Stop specific workspace's sandbox
cloma stop --workspace ~/myproject

# Stop several sandboxes by name
cloma stop cloma-a cloma-b

# Stop every running cloma-managed sandbox
cloma stop --all
```

### `cloma clean`

Remove one or more sandboxes completely (stops and removes them, clears cloma
metadata, and unmounts any `--tempfs` workspace). Before dropping the registry
entry, `cloma clean` writes a small ownership tombstone to
`~/.cloma/tombstones/<name>.json`; `cloma prune` uses it to prove that leftover
Docker VM state belongs to cloma.

```bash
# Remove with confirmation
cloma clean

# Force removal without confirmation
cloma clean --force

# Remove specific workspace's sandbox
cloma clean --workspace ~/myproject

# Remove by sandbox name directly (bypasses name generation from workspace)
cloma clean --name cloma-myproject-a1b2c3d4

# Remove several sandboxes in sequence
cloma clean --force cloma-a cloma-b
```

### `cloma rename`

Rename an existing cloma-managed sandbox.

```bash
# Rename by label (the cloma- prefix is added automatically)
cloma rename old-name work

# Rename a full name copied from cloma list
cloma rename cloma-myproject-a1b2c3d4 cloma-work

# Equivalent: target the current sandbox with --name
cloma rename --name cloma-myproject-a1b2c3d4 cloma-work

# Discard the in-sandbox filesystem and rebuild from scratch
cloma rename cloma-old cloma-new --rebuild

# Skip the confirmation prompt (for scripts)
cloma rename cloma-old cloma-new --force

# Machine-readable result
cloma rename cloma-old cloma-new --force --json
```

Both arguments are treated like `--name` labels: cloma slugifies them and
ensures the `cloma-` prefix, so `cloma rename old work` is the same as
`cloma rename cloma-old cloma-work`.

**How it works.** Docker Sandboxes has no rename operation — a sandbox's name
is fixed when it is created, for both the standalone `sbx` CLI and the legacy
`docker sandbox` plugin. `cloma rename` therefore recreates the sandbox under
the new name.

On the **sbx** backend the default preserves the sandbox filesystem:

1. Stop the old sandbox (a local `sbx template save` requires it).
2. Snapshot it with `sbx template save`.
3. Create the replacement with `sbx create --pull never -t <snapshot>`.
4. Remove the temporary snapshot and the old sandbox.

This carries over installed packages and files inside the sandbox. The
snapshot covers the container filesystem; it excludes host workspace bind
mounts (cloma remounts the same host workspace path) and mounted filesystems
such as `/var/lib/docker`. Agent configuration is regenerated by the launch
script, and cloma's recorded template layer is staged again.

The **legacy `docker sandbox` backend** has no snapshot primitive, so it
requires `--rebuild`. `--rebuild` also works on sbx to skip the snapshot and
provision a fresh sandbox (faster, but in-sandbox files are lost).

In both modes cloma carries over everything it records:

- the workspace (unchanged for a normal workspace; a `--tempfs` mount point is
  moved from `~/.cloma/tmpfs/<old>` to `~/.cloma/tmpfs/<new>`, or the `/tmp`
  fallback directory is renamed);
- the agent and creation time (the last-used time is refreshed, since the
  rename counts as activity);
- the effective network policy, which is re-applied to the new sandbox;
- the template record, and the template is staged again when its source is
  still available;
- published port mappings, which are re-created after the old sandbox is gone
  so the host ports are free.

**What is not preserved.** Running processes and agent/terminal sessions always
end when the sandbox is stopped. With `--rebuild`, anything stored only inside
the old microVM is lost: extra packages installed by hand, shell history, and
agent session state kept outside the workspace. With the default snapshot path,
those filesystem contents are carried over, but host-mounted workspaces are
remounted by path rather than copied, and mounted filesystems such as
`/var/lib/docker` are excluded. The temporary snapshot is deleted after the
new sandbox is created; if deletion fails, cloma warns and prints the tag so
you can remove it with `sbx template rm --force <tag>`.

**Safety and interactions with other features:**

- A running sandbox is stopped first; its agent/shell session ends and is not
  restarted. The replacement keeps the old run state: a running sandbox is left
  running, a stopped one is left stopped.
- An active `cloma net capture` on the sandbox is refused, because the pcap
  lives in the old microVM. Stop the capture first (`cloma net capture stop
  <id>`) so it is downloaded.
- Completed captures are historical records and keep the sandbox name they
  were recorded under.
- The old name's cloma metadata is removed and an ownership tombstone is
  written, so `cloma prune` can still reclaim legacy Docker VM state left
  under the old name.
- After renaming a sandbox that originally had a path-derived name, the
  workspace no longer maps to that name. `cloma run` (and `shell`, `stop`,
  `clean` and `doctor`) fall back to the registry and use the renamed sandbox
  when it is the only cloma sandbox recorded for that workspace. Passing
  `--name <new>` is always unambiguous.
- The menu bar app picks up the new name on its next refresh.

### `cloma start`

Start one or more stopped sandboxes without launching an agent.

```bash
# Start a sandbox by name or label
cloma start cloma-myproject-a1b2c3d4
cloma start instance1

# Start every cloma-managed sandbox
cloma start --all
```

### `cloma usage`

Show live resource usage for running sandboxes. CPU is sampled from
`/proc/stat`, memory from `/proc/meminfo`, and disk usage from `df` inside
each sandbox. Stopped sandboxes are listed without measurements because
sampling them would start them.

```bash
# Every cloma-managed sandbox
cloma usage

# Specific sandboxes
cloma usage cloma-myproject-a1b2c3d4 cloma-demo

# JSON for the menu bar app or scripts
cloma usage --json
```

`cloma usage` is aliased as `cloma stats`.

### `cloma restart`

Restart sandboxes without launching an agent. Running sandboxes are stopped and
started again; stopped sandboxes are simply started. Published ports and
network policy rules are preserved by the backend.

```bash
cloma restart cloma-myproject-a1b2c3d4
cloma restart cloma-a cloma-b
cloma restart --all
```

### `cloma policy`

Inspect or replace a sandbox's effective network policy. Changes are applied to
the sandbox immediately and recorded so the next launch reuses them. Rules that
are removed from the policy are revoked before the new set is applied; the sbx
backend supports this, while the legacy plugin may require recreating the
sandbox for a removal to take full effect (warnings are printed).

```bash
# Show the recorded policy
cloma policy show --name cloma-demo

# Allow host ports 3000 and 8080 and one domain, and block a domain
cloma policy set --name cloma-demo \
  --allow-ports 3000,8080 \
  --allow-domains api.github.com \
  --block-domains ads.example.com

# Reset to the default policy (only the Ollama host port)
cloma policy set --name cloma-demo

# Record without contacting the sandbox; additions apply on the next launch
cloma policy set --name cloma-demo --allow-ports 3000 --no-apply
```

`--no-apply` is for storing a policy when the sandbox CLI is unavailable or the
sandbox does not exist yet. Additions apply on the next launch; because a run
cannot know which rules were removed, a removal may require recreating the
sandbox to take full effect.

### `cloma ports`

Publish host loopback ports for a sandbox using `sbx port publish`, list the
recorded mappings, and remove them. The service inside the sandbox must listen
on `0.0.0.0` (not `127.0.0.1`). Mappings persist across restarts and are cleared
when the sandbox is removed.

```bash
cloma ports list
cloma ports list --name cloma-demo --json

# 127.0.0.1:8080 -> sandbox port 3000/tcp4
cloma ports publish --name cloma-demo --host 8080 --sandbox 3000
cloma ports publish --name cloma-demo --host 5353 --sandbox 53 --protocol udp

cloma ports unpublish --name cloma-demo --host 8080 --sandbox 3000
```

### `cloma prune`

Find data that belongs to sandboxes which no longer exist, then optionally
remove it. `cloma prune` inspects only; pass `--force` with one or more
categories (or `--all`) to delete.

| Category | Location | What it is |
| --- | --- | --- |
| `registry` | `~/.cloma/sandboxes` | Sandbox metadata for a sandbox that is gone |
| `workspaces` | `~/.cloma/workspaces` | Scratch workspaces created by runs without `--workspace` |
| `tmpfs` | `~/.cloma/tmpfs`, `/tmp/cloma-*` | `--tempfs` mounts and fallback directories |
| `capture` | `~/.cloma/net/captures` | Completed/failed pcap captures and their metadata (active captures are skipped) |
| `vm` | `~/.docker/sandboxes/vm` | Docker VM state **proven cloma-owned** by a registry entry or tombstone |
| `vm-unverified` | `~/.docker/sandboxes/vm` | `cloma-*` VM directories with no cloma ownership record — reported but **never deleted** |

```bash
# Inspect everything and show reclaimable space
cloma prune

# Machine-readable report (the menu bar app uses this)
cloma prune --json

# Remove every leftover category
cloma prune --force --all

# Remove only scratch workspaces and ephemeral workspaces
cloma prune --force --workspaces --tmpfs

# Retention policy: only items untouched for 30+ days (dry run first)
cloma prune --older-than 30d
cloma prune --force --workspaces --older-than 30d
```

Safety rules:

- A path is only flagged when no sandbox reported by the sandbox CLI
  references it.
- Only cloma-managed paths (`cloma-*` entries inside cloma's own
  directories) are considered.
- If the sandbox CLI cannot be listed, `cloma prune` refuses to guess and
  exits with an error.
- Workspaces are never deleted without an explicit `--force` and category
  selection. They may still contain files created inside a sandbox.
- `--older-than` compares against the newest modification time found under the
  item (or the registry file's mtime). Items with no usable timestamp are
  excluded when a retention filter is set, so an unknown age is never deleted.
- Reported sizes are **allocated disk blocks**, not logical file length.
  Docker's `Docker.raw` VM images are sparse, so this avoids overstating the
  space that deleting an item would actually return.
- Network captures are grouped per capture: the `.json` metadata and `.pcap`
  are removed together. Captures still in `starting`, `running` or `stopping`
  state are never reported or deleted. Orphaned pcap files and temp files older
  than one hour are cleanable. `CLOMA_NET_CAPTURE_DIR` and
  `CLOMA_STATE_DIR/net/captures` are honored.

#### How Docker VM state ownership is proven

`cloma-` in a Docker VM directory name is not proof that cloma created it, so
VM cleanup requires one of these records:

1. **A cloma registry entry** for the name (`~/.cloma/sandboxes/<name>`), even
   if the sandbox itself no longer exists. This survives a removal performed
   with `sbx rm` outside cloma.
2. **A cloma ownership tombstone** (`~/.cloma/tombstones/<name>.json`), written
   by `cloma clean` before it drops the registry entry. It records the
   workspace, agent, creation time and removal time. If the tombstone cannot be
   written, cloma keeps the registry entry instead as the fallback proof.

A `cloma-*` VM directory with neither record is reported as
`vm-unverified` with its path and size, but it is excluded from
`reclaimable_bytes` (and counted separately in `unverified_bytes`), and is
**never deleted** — not by `--vm`, `--all`, `--force`, or the menu bar app's
Clean action. Inspect those directories with Docker's sandbox tooling before
removing them manually.

Only the legacy Docker Desktop path `~/.docker/sandboxes/vm` is scanned. The
newer standalone `sbx` CLI stores state elsewhere and is not touched.

### `cloma doctor`

Run health checks on the system.

```bash
# Human-readable output
cloma doctor

# JSON output
cloma doctor --json

# Example output:
# === Cloma Sandbox Doctor ===
#
# Checking sandbox CLI... OK
# Checking Ollama connectivity... OK
# Checking model glm-5:cloud... OK
# Checking workspace directory... OK
#   /Users/you/myproject
# Checking warm base image... WARN
#   Warm base image not found: cloma-sandbox-template:warm
#   First run will be slower. Warm base images are optional.
# Checking sandbox... OK
#   cloma-myproject-a1b2c3d4 (stopped)
#
# === Summary ===
# 1 warning(s), 0 error(s)
# Setup is functional but could be improved.
```

### `cloma version`

Print version information.

```bash
cloma version

# JSON output
cloma version --json
```

### `cloma update`

Update cloma to the latest tagged release. Discovers the latest `vX.Y.Z` tag
from the upstream repository, downloads the source, builds it, and installs
the binary to `/usr/local/bin`. Installing there usually requires root, so the
install step is run with `sudo` automatically when `/usr/local/bin` is not
writable by the current user.

```bash
# Update to the latest release
cloma update

# Only report the latest available tag without installing
cloma update --check

# Machine-readable check (the menu bar app uses this)
cloma update --check --json

# Install a specific tag instead of the latest
cloma update --version v0.1.0

# Reinstall even when already up to date (or running a dev build)
cloma update --force

# Use a different repository (e.g. a fork)
cloma update --repo https://github.com/yourname/cloma.git
```

### `cloma app`

Manage the macOS menu bar app.

```bash
# Build and install the app
cloma app install

# Rebuild and reinstall (always rebuilds, alias for install --force)
cloma app update

# Rebuild even when already installed
cloma app install --force

# Remove the app from /Applications
cloma app uninstall

# Remove build artifacts (dist, generated icons)
cloma app clean
```

See the [Menu Bar App](#menu-bar-app-macos) section for details.

## Global Flags

| Flag | Description |
|------|-------------|
| `--config` | Config file (default: `~/.cloma/config.yaml`) |
| `-v, --verbose` | Verbose output (stackable: `-v`, `-vv`) |
| `--json` | Output in JSON format |

## Workspace Management

### Automatic Workspace Resolution

`cloma` intelligently resolves workspace paths:

1. **No workspace specified**: Creates a random workspace in `~/.cloma/workspaces/`
   ```bash
   cloma
   # Creates: ~/.cloma/workspaces/cloma-a1b2c3d4/
   # Output: Created new workspace: /Users/you/.cloma/workspaces/cloma-a1b2c3d4
   ```

2. **Current directory (`.`)**: Resolves to absolute path
   ```bash
   cloma --workspace .
   # Uses: /Users/you/current/directory
   ```

3. **Home directory expansion**: Supports `~` and `~/`
   ```bash
   cloma --workspace ~/myproject
   # Uses: /Users/you/myproject
   ```

### Sandbox Naming

Sandboxes are named using the pattern: `cloma-{slug}-{hash}`

- **slug**: Lowercase basename of workspace (special chars replaced with hyphens)
- **hash**: First 8 characters of SHA256 hash of workspace path

Example:
- Workspace: `/Users/fox/myproject`
- Sandbox: `cloma-myproject-bade6fe0`

## Configuration

### Environment Variables

These configure cloma itself (set on the host before running `cloma`, or in
`~/.cloma/config.yaml`). They are distinct from the **agent passthrough**
variables you inject into the sandbox with `--env` — those are documented in
each agent's section:

- OpenClaw: `OPENCLAW_*`, `TELEGRAM_*` — see
  [Tune OpenClaw from cloma](#setting-environment-variables-in-the-sandbox).
- Kimi: `KIMI_SECONDARY_MODEL`, `OLLAMA_RELAY_PORT`, `OLLAMA_RELAY_UPSTREAM` —
  see [the Kimi section](#setting-environment-variables-in-the-sandbox).
- Junie: `JUNIE_FASTER_MODEL`, `JUNIE_TEMPERATURE`, `JUNIE_THEME`,
  `OLLAMA_RELAY_PORT`, `OLLAMA_RELAY_UPSTREAM` — see
  [the Junie section](#setting-environment-variables-in-the-sandbox).
- Pi: `OLLAMA_RELAY_PORT`, `OLLAMA_RELAY_UPSTREAM`, `PI_SKIP_VERSION_CHECK` —
  see [the Pi section](#setting-environment-variables-in-the-sandbox).

| Variable | Description |
|----------|-------------|
| `CLOMA_AGENT` | Code agent to run: `claude` (default), `grok`, `kimi`, `openclaw`, `junie`, `pi` or `dsh` |
| `CLOMA_MODEL` | AI model to use (default: `glm-5:cloud`) |
| `OLLAMA_PORT` | Host Ollama port (default: `11434`) |
| `OLLAMA_URL` | Ollama base URL (default: `http://localhost:11434`) |
| `CLOMA_TEMPLATE` | Default template layer: a registry name, directory, or `.zip` (default: none) |
| `CLOMA_BASE_IMAGE` | Warm base-image tag (default: `cloma-sandbox-template:warm`; `CLOMA_TEMPLATE_TAG` is a deprecated alias) |
| `CLOMA_STATE_DIR` | State directory (default: `~/.cloma`) |
| `CLOMA_WORKSPACES_DIR` | Workspaces directory (default: `~/.cloma/workspaces`) |
| `CLOMA_NET_CAPTURE_DIR` | Packet capture directory (default: `<state dir>/net/captures`) |

### Example Usage

```bash
# Use a different model
CLOMA_MODEL=glm-4.7-flash cloma

# Use a different Ollama port
OLLAMA_PORT=11435 cloma

# Combine multiple options
CLOMA_MODEL=glm-4.7-flash cloma --workspace ~/myproject

# Pick the agent via env var instead of --agent
CLOMA_AGENT=openclaw cloma --env 'OPENCLAW_WEB_SEARCH_PROVIDER=duckduckgo'
```

## State Directory

All state is stored in `~/.cloma/`:

```
~/.cloma/
├── config.yaml           # Configuration (optional)
├── net/
│   └── captures/         # Packet captures (pcap + metadata)
├── sandboxes/           # Per-sandbox metadata (workspace, agent, policy, template)
├── templates/           # User template layers, one directory per template
│   └── my-claude/
└── workspaces/          # Random workspaces created by `cloma`
    ├── cloma-a1b2c3d4/
    └── cloma-e5f6g7h8/
```

## Templates

A **template** is a user-provided content layer that cloma expands inside the
sandbox before it hands control to the agent. Use it to ship a preconfigured
Claude Code setup, a Pi agent profile, shared skills, or any other files that
mirror the agent user's home directory.

Two ready-to-import examples live in [`templates/`](templates/):
`pi-learning` (learning-focused Pi skills and a spaced-repetition tool) and
`openclaw-flights` (privacy-conscious flight-price research). Import them with
`cloma template import ./templates/<name> --name <name>`.

This is a different layer from the **warm base image** below: the base image
pre-installs OS dependencies and speeds up sandbox creation; the template adds
your files on top on every launch.

### Layout

A template's contents mirror `/home/agent` in the sandbox. For example:

```
~/.cloma/templates/my-claude/
├── template.yaml          # optional manifest
└── .claude/
    ├── settings.json
    ├── CLAUDE.md
    └── skills/
```

`template.yaml` is optional:

```yaml
name: my-claude              # display name for path/zip templates
description: Team Claude Code setup
version: "1"
agents: [claude, pi]         # optional: restrict which agents may use it
```

For a template in `~/.cloma/templates`, the registry directory name — the name
you import it under — is the name used by `--template`, `cloma list`, and
`cloma template rm`; the manifest `name` is used only for directory and zip
templates passed by path.

`template.yaml`, `.git`, `.DS_Store`, and symlinks are never copied into the
sandbox.

### Resolution and lifecycle

Templates are resolved from, in order:

1. A path passed explicitly (a directory, or a `.zip`).
2. A name in `~/.cloma/templates/<name>`.

There is deliberately **no automatic discovery from the workspace**, so a
repository cannot inject configuration without being named explicitly.

On every launch cloma stages the template in the sandbox and
`start-agent.sh` overlays it onto `$HOME` immediately before starting the
agent — after the agent's generated configuration has been written. Template
files therefore win over generated config, and changes to the template on the
host take effect on the next `cloma run`.

Each launch stages into a fresh writable directory under `/tmp` inside the
sandbox. That keeps resuming an existing sandbox working even when
`$HOME/.cloma` is a read-only mount, and means a previous payload never has to
be removed before the new one is unpacked.

When a sandbox already has a template recorded, later runs without
`--template` keep using it. Pass `--no-template` to clear it.

### Managing templates

```bash
# Scaffold an empty template in the registry
cloma template new my-claude

# List and inspect templates
cloma template list
cloma template show my-claude

# Import an existing directory or .zip
cloma template import ./team-setup.zip --name team-setup

# Apply a changed template to a running/stopped sandbox without relaunching
cloma template apply cloma-demo my-claude

# Remove from the registry
cloma template rm my-claude --force
```

`cloma list` shows a `TEMPLATE` column, and `cloma list --json` includes a
`template` object (`name`, `source`, `hash`, `applied_at`). The menu bar app
shows a `template: <name>` tag on each sandbox card and can group by template.

### Exporting a template from a sandbox

```bash
cloma template export cloma-demo --name my-claude
```

This works for running or stopped sandboxes (exec wakes a stopped one). By
default it captures the agent's config directory (for example `~/.claude` for
Claude Code) with a curated allowlist and filters out credential-like files,
caches, logs, and session transcripts:

```bash
# Add an in-sandbox path
cloma template export cloma-demo --name my-claude --path ~/.claude/skills

# Disable the secret filter (review the result before sharing!)
cloma template export cloma-demo --name my-claude --include-secrets
```

The export can include configuration that cloma generated for a specific run
(for example a provider `baseUrl`). Since template files win on every launch,
review those files and delete them if you want cloma to regenerate them.

## Warm Base Images (Optional)

Warm base images pre-install dependencies for faster sandbox startup.

Base images live in the sandbox runtime's own store. Create one from a
provisioned sandbox with `sbx template save`, then list it with
`sbx template ls`; cloma detects it with `sbx template ls -q` and passes it as
`sbx create -t <tag>`. On the legacy `docker sandbox` plugin, base images come
from Docker's image store instead:

```bash
# Legacy plugin only: build a base image with Docker
docker build -t cloma-sandbox-template:warm -f Dockerfile.template .
```

## Troubleshooting

### Ollama Not Reachable

```bash
# Check if Ollama is running
curl http://localhost:11434/api/tags

# Start Ollama if not running
ollama serve
```

### Model Not Found

```bash
# List available models
ollama list

# Pull the model
ollama pull glm-5:cloud
```

### Sandbox CLI Not Available

Ensure Docker Sandboxes (`sbx`) is installed and on your `PATH`; see
https://docs.docker.com/ai/sandboxes/. On older Docker Desktop installs,
`cloma` falls back to the `docker sandbox` plugin, which requires Docker
Desktop 4.58+ with the sandbox plugin enabled in settings. Run
`sbx diagnose` to check the installation.

### Connection Issues

```bash
# Run doctor to diagnose
cloma doctor
```

## Development

### Project Structure

```
cloma/
├── cmd/cloma/main.go          # Entry point
├── internal/
│   ├── cmd/                   # Cobra commands (run, net, clean, list, doctor, app, ...)
│   ├── netmon/                # Network inspection: collectors, policy log, HTTP API, web UI
│   ├── sandbox/               # sbx/docker sandbox ops + embedded start-agent.sh
│   ├── workspace/             # Workspace resolution, naming, random, tmpfs
│   ├── ollama/                # Ollama connectivity
│   └── config/                # Configuration
├── electron-app/             # macOS menu bar app (Electron)
│   ├── main.js                # Electron main process (tray, IPC, lifecycle)
│   ├── preload.js             # Context-isolated IPC bridge
│   ├── renderer/              # UI (index.html, logs.html, styles, JS)
│   ├── build-app.sh           # Build + install script
│   └── scripts/generate_icon.py  # Tray/app icon generator
├── image/
│   └── start-agent.sh         # Mirror of internal/sandbox/start-agent.sh
├── go.mod
├── Makefile
└── README.md
```

`internal/sandbox/start-agent.sh` is the agent entry script, embedded into
the binary via `go:embed` and provisioned into each sandbox. `image/start-agent.sh`
is kept as an identical mirror (used when building the warm base image) —
the two must stay in sync.

### Building

```bash
# Build binary
make build

# Run tests
go test ./...

# Install locally
make install
```

## License

GPL v3 - see [LICENSE](LICENSE) for details.
