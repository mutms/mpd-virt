# AI Agent Starting Point

Neutral bootstrap document for AI agents working in this repository — and the
detailed reference the terse `README.md` points at.

## What mpd-virt is

`mpd-virt` runs [mpd](https://github.com/mutms/mpd) VMs as Apple containers
on a Mac with Apple silicon, behind a gateway container. A Go binary
built from `go/` (and the optional `mpd-llm`), plus two images built from this repo:

- `gateway/` — the `mpd-gw` image and `gateway/bin/start.sh`, which builds
  it and starts the gateway with its networks. Independent of the rest of
  the repo: its own Go module (`gateway/go`), nothing copied from outside.
- `container/` — the `mpd-vm` image (`container/bin/build.sh`): Debian Trixie
  with systemd, mpd's packages, and mpd built at `/opt/mpd`.

- `proxy/` — optional: the `mpd-proxy` image (mitmproxy) and
  `proxy/bin/start.sh`, for `mpd-virt proxy`.

Nothing is published to a registry; the images are built on the Mac.

The family: **mpd** runs inside each VM (projects, the dev stack, DNS,
TLS); **mpd-virt** (this repo) is the host side, owns the root CA and the
gateway; [mudev](https://github.com/mutms/mudev) is the recipe library `mpd`
builds projects from. v0.1 was the last release with other backends
(Proxmox, UTM, Parallels, adopted VMs) and mpd-proxy; anywhere else, mpd's
sandbox mode runs in any Debian VM on its own.

## VM identity

`NNN` is the VM's id: `100`–`254`, always exactly three digits
(`go/internal/vmid` is the single source of truth). It keys the name
`mpd-<NNN>` (container name and hostname), the registry dir
`~/.mpd-virt/<NNN>/`, the container subnet `10.163.<NNN>.0/24` with its
gateway `10.163.<NNN>.1`, the tunnel address `10.162.0.<NNN>`, and the DNS
zone `<NNN>.mpd.test`. Several VMs run at once — the bare `mpd.test` apex
deliberately does not resolve.

## Networks

| Network | Subnet | Members |
|---|---|---|
| `mpdgw` | `10.160.0.0/16`, NAT | the Mac `.0.1`, gw (`.254.1` fixed), `mpd-dummy`, optional `mpd-proxy` (`.254.2` fixed) |
| `mpdnet` | `10.161.0.0/16`, `--internal` | the Mac `.0.1`, gw (`.254.1` fixed), the VMs |
| tunnel | `10.162.0.0/24`, WireGuard | gw `.1`, VM `NNN` at `.NNN` |
| VM `NNN` | `10.163.<NNN>.0/24` | the VM's podman containers |

- gw is attached to `mpdgw` first, so its default route goes out to the
  internet. Its automatic addresses are unpredictable; `gw-init` adds `.254.1`
  on both networks, finding each interface by subnet, not name.
- VMs have no way out but the tunnel: `wg0` dials `10.161.254.1:51820`
  (keepalive 25) and routes everything through it; DNS is gw's dnsmasq at
  `10.162.0.1`. Their own firewall (mpd) limits their link to ssh from the Mac
  and WireGuard to gw.
- The Mac reaches a VM's ssh as `mpd-<NNN>.mpdvm.test`, from Apple's
  container DNS: a VM is created with `--dns-domain mpdvm.test`. The Mac
  setup is printed by `gateway/bin/start.sh`; findings in
  [`docs/redesign.md`](docs/redesign.md) §16.
- The Mac reaches project URLs through gw: a route `10.163.0.0/16 via
  10.160.254.1` and `/etc/resolver/mpd.test` → `10.160.254.1`. gw's dnsmasq
  forwards `<NNN>.mpd.test` to `10.163.<NNN>.1` through the tunnel.
- A network's bridge disappears when its last container stops, taking the
  Mac's route with it; `mpd-dummy` (`debian:trixie`, `sleep infinity`) keeps
  `mpdgw` alive across gw restarts.

- `10.160.254.3` is reserved for future gateway management and
  off-limits to VMs. A VM that tries to reach it, on any port, is locked at once and the attempt
  logged.

What gw forwards and drops is in [`docs/security.md`](docs/security.md).

## Gateway

`gateway/bin/start.sh` — the developer runs it first; mpd-virt only checks
that `mpd-gw` is running and stops with a pointer to the script otherwise
(`uninstall` deletes the gateway).
It builds `mpd-gw` if missing (`--rebuild` to force), creates the networks
and the volume `mpd-gw-state` if missing, starts `mpd-dummy` and `mpd-gw`
(2 CPUs, 1G), and prints the Mac's `sudo` commands (route after every boot and `container system` restart,
resolver once). It never runs `sudo` on macOS.

`gw-init` (the entrypoint) applies everything on every start: `.254.1`
addresses, sysctls, the nft ruleset (static: gw only changes its sets), `wireguard-go wg0` (no kernel
WireGuard on Apple) with its key on the volume, dnsmasq, then execs `gw`.

`gw` (Go, `gateway/go`): with no arguments it applies the registered peers
and serves a status page on `10.160.254.1:80`. Commands, run through
`container exec mpd-gw gw …`: `version`, `pubkey`, `peer add NNN KEY`,
`peer remove NNN`, `peer list`, `server add NAME IP`, `server remove NAME`,
`server list`, `lock NNN`, `unlock NNN`, `proxy NNN`, `unproxy NNN`,
`status`, `log NNN`. A peer is a file in `/var/lib/gw/peers/` holding the VM's
key; applying it sets allowed-ips `10.162.0.<NNN>/32,10.163.<NNN>.0/24`,
routes the subnet into `wg0` and rewrites dnsmasq's per-zone servers.

Locked and proxied VMs are files in `/var/lib/gw/locked/` and
`/var/lib/gw/proxied/`, mirrored into the nft sets `locked` and `proxied`
(the VM's tunnel address and subnet) on every change and every start.
`peer remove` clears both. Each VM has an event log,
`/var/lib/gw/log/<NNN>.log` (registration, locks and why, proxy changes;
1 MiB, one rotated copy), kept until `uninstall`.

- **Lock**: the VM's tunnel traffic is dropped both ways — egress, DNS,
  the proxy relay, and the Mac's connections to its subnet. The VM keeps
  running; `ssh mpd-<NNN>` goes over `mpdnet`, not through gw, and still
  works.
- **Proxy**: the VM's outgoing TCP (outside `10.160.0.0/14`) is redirected
  to gw's relay (`10.162.0.1:9002`), which reads the original destination
  and opens `CONNECT ip:port` on `mpd-proxy` (`10.160.254.2:8080`). Its UDP
  is dropped, except DNS to gw. No proxy, no connection: never direct.
  At most 128 relayed connections per source address.
- **Reserved address**: every packet from a VM to `10.160.254.3` is
  dropped and its source address locked in the kernel at once; gw locks
  the whole VM within a second and logs protocol and port. TCP 80 is
  redirected to gw's logger (`10.162.0.1:9080`), which logs the request
  line and Host as well, then closes without an answer. This holds for
  a VM that is already locked: its attempts are still logged.
- **Banned names and addresses**: `gateway/container/banned` (in the
  image at `/etc/gw/banned`) lists the usual channels for stolen data —
  messaging bots, webhooks, tunnels, paste sites, DNS loggers — and
  Telegram's address ranges. gw's dnsmasq answers a banned name, and
  every name under it, with NXDOMAIN; gw reads its query log and locks a
  VM that asked. A packet to a banned address is dropped and locks the VM
  as the reserved address does. Edit the list and rebuild `mpd-gw`.

## mpd-proxy

Optional; nothing but `mpd-virt proxy` needs it. `proxy/bin/start.sh` builds
`mpd-proxy` if missing (`--rebuild` to force): debian trixie-slim with
mitmproxy's standalone build, pinned by version and SHA-256. It runs on
`mpdgw` only, with the volume `mpd-proxy-state` (mitmproxy's CA, the web
password). `proxy-init` adds `10.160.254.2`, a firewall (in: `:8080` from gw
`.254.1`, `:8081` from the Mac; out: nothing in `10.160.0.0/14`), then runs
`mitmweb` as the unprivileged `mitm` user with no capabilities.
`anthropic.com`, `claude.com`, `claude.ai` and `jetbrains.com` (and their
subdomains) pass through undecrypted, matched by TLS SNI: they carry the
Claude login token and the IDE account. Each flow's comment names its VM
(`mpd-<NNN>`) and, for a connection to an address, the name the VM
resolved to it through gw: gw's dnsmasq logs its answers
(`/run/gw/dnsmasq.log`, truncated at 8 MiB), gw keeps VM + address → name
for a day, and the relay sends both as `X-Mpd-VM` / `X-Mpd-Name` on its
`CONNECT`; the addon `proxy/container/mpd_labels.py` puts them in the
comment. The relay also sends the VM's address and port as `X-Mpd-Src`,
which the addon shows as the flow's client in place of gw's. mitmweb is at
`http://10.160.254.2:8081/`; its password:
`container exec mpd-proxy cat /var/lib/mitm/web-password`.
While a VM is proxied it trusts mitmproxy's CA in its system store,
`/usr/local/share/ca-certificates/mpd-proxy.crt` (apt, curl, git, PHP, Go):
`proxy` pushes it, `unproxy` removes it, and `start`/`update` converge it
to gw's switch (a VM that was off gets it then). mpd-virt accepts exactly
one CA certificate from `mpd-proxy`, nothing else. Node.js keeps its own
store; the image's `/etc/environment` points `NODE_EXTRA_CA_CERTS` at the
system bundle for every ssh login.

gw's dnsmasq answers all of `mpd.test` itself (never forwarded: the Mac
would send it straight back). VM zones go to the VM; other names come from
servers, files in `/var/lib/gw/servers/` — a name under `mpd.test` outside
any VM zone, holding an IPv4 address, for machines like a git server on the
LAN (`mpd-virt gw server add git.mpd.test 10.1.10.101`). Anything else is
NXDOMAIN. Servers are names only: VMs reach the LAN through gw anyway.

## mpd-llm

Optional, a second binary (`go/cmd/mpd-llm`, built and installed with
mpd-virt): lets the VMs use an LLM server on the Mac, such as mlx-serve, that
listens on loopback only. Run `mpd-llm` on the Mac; it serves until Ctrl-C.
It listens on `10.161.0.1:11234` (`--listen`), the Mac's `mpdnet` address,
which exists while gw runs; mpd's firewall in a managed VM allows exactly
that port. It forwards to `http://127.0.0.1:11234` (`--upstream`):

- only `GET /health`, `GET /metrics`, `GET /metrics.json`, `GET /v1/models`,
  `POST /v1/chat/completions`, `POST /v1/completions`, `POST /v1/embeddings`,
  `POST /v1/images/generations`, `POST /v1/images/edits`,
  `POST /v1/video/generations` — exact paths; anything else gets 403, a wrong
  method 405; only from `10.161.0.0/16`; bodies up to 16 MiB;
- with `~/.mpd-virt/llm-token` (one line, 0600), `Authorization: Bearer
  <key>` replaces whatever the VM sent, so the key stays on the Mac; without
  it, requests pass through as they are. `--token-file` names another file,
  which must then exist;
- one log line per request on stderr: the VM (`mpd-<NNN>` from the
  registry's `ip`, else the address), method, path, `model=` and `stream=`
  from a POST body, status, time, response size; refused requests start
  with `DENY`, upstream failures add the error, `client-gone` marks a
  client that left before the answer ended;
- `--debug` also prints each request (headers, body) as it arrives and the
  response (status, headers, body) when it ends, credentials redacted, with
  a note on which Authorization upstream gets.

In a VM: `curl http://10.161.0.1:11234/v1/models`, with no key; point an
OpenAI-compatible client at `http://10.161.0.1:11234/v1`.

## Verbs

| Verb | Args | Role |
|---|---|---|
| `create <NNN> [description]` | `--image= --memory= --cpus=` | Stops unless `mpd-gw` runs and the image exists. Adds missing ssh-config blocks first (so `ssh mpd-<NNN>` works if a later step fails), then runs `mpd-<NNN>` from `mpd-vm` (default) on `mpdnet` with `--dns-domain mpdvm.test`, `--memory 12g --cpus 8` by default. Over `container exec`: the dev user (passwordless sudo, `~/.ssh/mpd_key.pub`), `/opt/mpd` and `/var/lib/mpd` handed to it, `/etc/mpd/gw.json` (gw's key — this makes the VM managed for mpd), the VM's WireGuard key, then `gw peer add` — before `mpd --vm-setup`, which needs the tunnel. Then over SSH: pins the host key, pushes the per-VM CA, assets, installers, env, OCI mirror, runs `mpd --vm-setup`, writes the registry, and checks DNS, CA trust and the `exttests` site through gw. |
| `start <NNN>` | — | Refuses a locked VM. Starts the VM (a no-op if running), records its address, refreshes env and authorized keys, re-runs `gw peer add` and restarts `wg-quick@wg0` — so after a gw restart, `start` reconnects a running VM at once — then checks as `create` does. |
| `stop <NNN>` | — | `sudo systemctl poweroff` in the guest and waits until the container is stopped; `container stop --time 30` if the guest is unreachable. Stays registered with gw. |
| `update <NNN>` | — | Refuses a locked VM. Refreshes assets, installers, env, OCI mirror, authorized keys; runs mpd's bootstrap step 20 from GitHub and `mpd --vm-upgrade`; reconnects to gw and checks. |
| `remove <NNN>` | `--yes` | `gw peer remove`, stops and deletes the container, deletes `~/.mpd-virt/<NNN>/` and the VM's pinned host key. Keeps the root CA. |
| `list` (`ls`) | `--json` | Registered VMs: STATUS is the container's state (`up`, `down`, `missing`), then `[locked]` and `[proxied]` from gw; and the description. Green when up and registered with gw; red when locked. |
| `lock <NNN>` / `unlock <NNN>` | — | Cuts the VM's traffic through gw both ways, or lifts that (whoever locked it). `start` and `update` refuse a locked VM. |
| `proxy <NNN>` / `unproxy <NNN>` | — | Sends the VM's outgoing TCP through `mpd-proxy` (it must be running) and trusts mitmproxy's CA in the VM, or back direct and drops that trust. |
| `log <NNN>` | — | Prints the VM's event log from gw. |
| `ca [export]` | `--path=` | Print the root CA's certificate. |
| `cert <name>…` | — | A certificate for a LAN server (names under `mpd.test`, outside VM zones) from the root CA: `~/.mpd-virt/certs/<name>.pem` and `<name>-key.pem`. A new key every run; installing it is yours. |
| `gw <command…>` | — | Runs `gw <command…>` in `mpd-gw`, e.g. `mpd-virt gw server add git.mpd.test 10.1.10.101`, `gw server list`, `gw peer list`. |
| `uninstall` | — | Typing `uninstall` is the only confirmation. Deletes every VM as `remove` does and the gateway (`mpd-gw`, `mpd-dummy`, `mpd-gw-state`, `mpd-proxy` and `mpd-proxy-state` when present, the networks; images stay), wipes the rest of `~/.mpd-virt` except the root CA and your own files (`vm.env`, `config.json`, `llm-token`, `assets/`, `installers/`), leaves `~/.ssh/config` as is, lists the follow-ups (Keychain, `/etc/resolver/mpd.test`, the `mpdvm.test` container DNS domain, `container image prune`, binary). |

After `create`, the Mac trusts the root CA once:
`sudo security add-trusted-cert -d -r trustRoot -k /Library/Keychains/System.keychain ~/.mpd-virt/conf/caroot/rootCA.pem`
(`create` and `start` print it while it is missing).

## ssh-config

`create` and `start` add two static blocks to `~/.ssh/config`, each only
when its `Host` line is missing. After that the file is yours: mpd-virt
never edits or removes them, `uninstall` included. Nothing in
them is per VM:

```
Host mpd-???
    HostName %h.mpdvm.test
    UserKnownHostsFile "~/.mpd-virt/known_hosts/%n"
    IdentityFile "~/.ssh/mpd_key"
    IdentitiesOnly yes
    IdentityAgent "~/.mpd-virt/mpd-agent.sock"
    AddKeysToAgent yes

Host vscode.vm.???
    HostName %h.mpd.test
    UserKnownHostsFile "~/.mpd-virt/known_hosts/%h"
    (the same four mpd_key lines)
    ForwardAgent no
    RemoteCommand /opt/mpd/assets/vm/bin/vscode-start
    RequestTTY yes
```

`ssh mpd-<NNN>` reaches the VM by its container DNS name,
`mpd-<NNN>.mpdvm.test`, wherever the runtime put it. `create` and `start`
warn when that name does not resolve to the VM's address. A block written
by an older mpd-virt says `HostName %h.local`: change it to
`%h.mpdvm.test` by hand. The VM is where `mpd`, podman, PHP and the tools
are; your IDE and agent work there.

`ssh vscode.vm.<NNN>` starts VS Code for the browser on the VM
(mpd's `vscode-start`) and runs until Ctrl-C. The name is mpd's, published
only on managed VMs at the VM's gateway address, so the session goes
through gw. Without `-A` nothing is forwarded; with `-A`, git in the
browser editor can push.

`~/.ssh/mpd_key` is required: your key for mpd VMs, and for whichever git
hosts you register it with (how to create it is in the README). `create`
authorizes it, and every verb that reaches a VM uses it alone, through an
agent of its own (`~/.mpd-virt/mpd-agent.sock`). The verb starts that
agent when none answers and adds the key. You type the passphrase once
per Mac login; it is not stored in the Keychain.
Both blocks use the same key and agent, so a forwarded agent (`-A`, an
IDE relay) carries that key and none of your others.

## Registry

`~/.mpd-virt/<NNN>/vm.json`, a pretty-printed mirror of `registry.Entry`:

```json
{
  "id": "141",
  "name": "mpd-141",
  "ip": "10.161.0.20",
  "description": "moodle 5.0 plugins",
  "authorized_keys": [
    "ssh-ed25519 AAAAC3Nz… second-device"
  ]
}
```

The directory name is the authoritative id; an `id` that disagrees is
refused. The dev user is always the Mac's own. `description` is the note
given to `create`, shown by `list`; edit it here. `authorized_keys` is yours: extra public keys (plain
`type base64 [comment]`) that `start`/`update` converge into a delimited
managed block of the dev user's `~/.ssh/authorized_keys`; the key you reach
the VM with lives outside the block and is never touched.

## State layout (on the Mac)

```
~/.mpd-virt/
├── conf/caroot/
│   ├── rootCA.pem               trust anchor; pushed to VMs, trusted in the Keychain
│   └── rootCA-key.pem           0600, never leaves this Mac — survives remove/uninstall
├── config.json                  OPTIONAL: {"oci_mirror_location": "host:port"}
├── assets/                      OPTIONAL: your tools and dotfiles (vm/bin, vm/home)
├── installers/arm64/            OPTIONAL: large payloads (IDE backends)
├── vm.env                       OPTIONAL: your env for the VM's shells
├── llm-token                    OPTIONAL: the LLM server's API key, added by mpd-llm
├── certs/<name>.pem, -key.pem   LAN server certificates from `mpd-virt cert`
├── mpd-agent.sock               the agent holding ~/.ssh/mpd_key alone
├── known_hosts/mpd-<NNN>        a VM's pinned host key, removed by `remove`
├── known_hosts/vscode.vm.<NNN>.mpd.test  the same pin under the VS Code name
└── <NNN>/                       removed by `remove`
    ├── vm.json                  registry record
    └── ca/vmCA.pem, vmCA-key.pem  this VM's CA, signed by the root; the key is pushed to the VM
```

The tree is owner-only; every invocation re-asserts 0700/0600. Two test-only
overrides exist: `MPD_VIRT_TEST_ROOT` relocates `~/.mpd-virt`,
`MPD_VIRT_TEST_SSH_CONFIG` redirects the ssh-config blocks. The root CA is kept
across `remove` and `uninstall` so you never re-trust a new one; delete
`caroot/` by hand only when you want that. `~/.mpd` is never created on the
Mac — that path is mpd's state directory inside a VM. The CA design is in
[`docs/security.md`](docs/security.md).

## What the Mac pushes into VMs

All four are optional, carried as-is (mpd-virt never runs or reads them),
and best-effort: a failure warns and never fails a verb. No file on the Mac
means no action.

- **Assets** — `~/.mpd-virt/assets/` mirrors mpd's asset layout and is
  overlaid onto `/opt/mpd/assets/` by `create` and `update` (not `start`;
  it survives reboots). `vm/bin` lands on the VM's PATH; `vm/home/default/`
  is seeded into the dev user's home only where a file is missing,
  `vm/home/forced/` overwritten on every `mpd --vm-setup`. `vm/sbin/mpd-sync`,
  when present, is run as root by the image's `mpd-sync` service (a
  root-owned copy in `/run`, restarted when it exits). Files mpd-virt
  drops are recorded in `/opt/mpd/.git/info/exclude`, so they stay out of
  `git status` and a file deleted on the Mac is removed from the VM. An
  empty `assets/` clears the overlay. A digest at
  `/opt/mpd/.git/info/mpd-virt-assets.manifest` skips an unchanged push.
  Don't shadow mpd's own files; edit on the Mac, never in the VM.
- **Installers** — `~/.mpd-virt/installers/arm64/` (Apple silicon VMs are
  arm64) is copied flat to `/opt/mpd/assets/installers/` by `create` and
  `update`, only files the VM lacks, with scp's progress meter. mpd's
  `goland-archive-app` / `goland-install-app` produce and consume them.
- **Env** — `~/.mpd-virt/vm.env`, pushed to `/var/lib/mpd/env/` on every
  lifecycle verb (digest-guarded) and plain-sourced by the dev user's
  shells. Ambient variables, not mpd's `mpd.env` layering.
- **OCI mirror** — `oci_mirror_location` in `config.json`
  writes a `/etc/containers/registries.conf.d` drop-in mirroring docker.io
  and ghcr.io to a pull-through cache you run; cleared when unset. Pulls
  fall back upstream when the cache is down.

## Developing on Linux

The `dev/` setup emulates the Mac on a Debian Trixie arm64 VM with rootful
podman, to develop mpd-virt and gw without a Mac:

- `dev/podman-setup.sh` — one-time packages, and `container` →
  `dev/container`, a wrapper that translates Apple's `container` CLI (flags,
  `inspect`/`ls` JSON, networks) to `sudo podman`. The Go code has no Linux
  variant.
- `dev/podman-configure.sh` — the Mac's route, split DNS
  (systemd-resolved) and CA trust (system, Chromium's NSS store, a Firefox
  policy), with `sudo`; `gateway/bin/start.sh` runs
  it. Rerun after the first `create` (the root CA is new then).
- Pass lower `--memory`/`--cpus` to `create`.
- Mac-only output is expected here: the Keychain trust hints from `create`,
  `start` and `uninstall`, `/etc/resolver`, `sudo route`. VM names come
  from a managed block in this host's `/etc/hosts`, which `dev/container`
  rewrites on run, start, stop and delete. Intended, not a
  bug: mpd-virt targets the Mac and has no Linux variant.

## Code layout

- `go/cmd/mpd-virt/` — main; version stamped via `-ldflags`
- `go/cmd/mpd-llm/` — the LLM proxy for VMs (stdlib, plus `paths`,
  `registry`)
- `go/internal/cli/` — the cobra command tree; one file per verb
- `go/internal/vm/` — VM lifecycle (create/start/stop/delete/state) over
  the `container` CLI
- `go/internal/gw/` — `container exec mpd-gw gw …`: running check, peers,
  deleting the gateway on `uninstall`
- `go/internal/ca/` — the root CA and per-VM intermediates
- `go/internal/registry/` — `~/.mpd-virt/<NNN>/vm.json`
- `go/internal/config/` — `~/.mpd-virt` settings files
- `go/internal/sshconfig/` — the managed `~/.ssh/config` block
- `go/internal/host/` — drives a VM over SSH
- `go/internal/paths/` — host-side locations
- `go/internal/vmid/` — id parsing and everything derived from `NNN`
- `go/internal/exec/` — the ONLY package that runs external commands
  (allow-listed)
- `gateway/` — gw: `go/` (module: `peers`, `servers`, `vmstate` locks and
  proxies, `vmlog`, `relay`, `mgmt`, `dnsnames`, `banned`), `container/` (Containerfile,
  `gw-init`), `bin/start.sh`
- `proxy/` — mpd-proxy: `container/` (Containerfile, `proxy-init`),
  `bin/start.sh`
- `container/` — the `mpd-vm` image
- `dev/` — the Linux emulation

## Documentation map

- `README.md` — terse: what it is, quickstart
- this file — the reference
- `docs/security.md` — trust model, network boundary, CAs, known gaps
- `container/README.md` — the VM image
- `docs/plan.md` — the working plan
- `docs/redesign.md` — how Apple `container` behaves (addresses, DNS names,
  firewall, bridges) and the Mac runbooks; rerun the relevant sections
  after a `container` upgrade
- `docs/panel.md` — the web panel plan (`https://www.mpd.test/`, not built yet)

## Validation

- `make build test vet fmt-check lint-shell`
- `make test vet` cover gw's module (`gateway/go`) too.
- End to end (Mac, or the Linux emulation): `gateway/bin/start.sh`,
  `container/bin/build.sh`, `mpd-virt create <NNN>`, then `list`, `stop`,
  `start`, `lock`/`unlock`, `remove`; with `proxy/bin/start.sh`,
  `proxy`/`unproxy`.
- Keep changes scoped; update the owning doc when behavior moves.
