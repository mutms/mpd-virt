# Security: the host-side trust model

The Mac is the trust origin; VMs are disposable.

| Asset | Lives on | Compromise impact |
|---|---|---|
| mpd root CA private key | Mac (`~/.mpd-virt/conf/caroot/`) | Can sign `*.mpd.test` certs (name-constrained) |
| SSH private key | Mac (`~/.ssh/`) | Root in any mpd VM (the dev user has passwordless sudo) |
| gw state | volume `mpd-gw-state` | gw's WireGuard key, the VM peer list, locks, proxies and VM logs |
| mpd-proxy state | volume `mpd-proxy-state` (optional) | mitmproxy's CA key, the mitmweb password |

A Mac compromise gives you everything.

A VM compromise (a malicious project, say) does not climb back to the Mac:
the root CA key is not on the VM (only its name-constrained per-VM CA is),
and SSH is one-way — the VM holds no key to reach the Mac. The few strings a
VM reports back (its hostname, file digests, its WireGuard public key) are
consumed inertly: external commands on the Mac go through `internal/exec`'s
allow-list with argument vectors (no shell), captured output is scrubbed of
terminal escape sequences, the key must be exactly a WireGuard key before
`gw peer add` sees it, and an address must parse as a literal IPv4 address
before it enters the registry or `~/.ssh/config`.

## Network boundary

VMs sit on `mpdnet`, an internal network: no route out but through
`mpd-gw`, over WireGuard. gw's firewall (`gateway/container/gw-init`):

- From a tunnel, gw forwards only to its NAT network (`mpdgw`) — the
  internet and, through the Mac's NAT, the LAN — and drops anything for
  `10.160.0.0/14` (`mpdgw`, `mpdnet`, the tunnel, the VM subnets): not the
  Mac, not gw, not another VM. Nothing is forwarded tunnel to tunnel, so VMs
  cannot reach each other's container subnets.
- Only the Mac (`10.160.0.1`) may open connections into a tunnel, to reach
  project URLs, databases and services in `10.163.<NNN>.0/24`.
- gw itself accepts WireGuard on `mpdnet`, DNS from tunnels, and DNS + HTTP
  from the Mac only. Its relay and logger (below) take only connections
  its own rules redirected there; a direct connection is dropped.
- `10.160.254.3` is reserved for future gateway management. A VM that
  tries to reach it is locked at once and the attempt logged
  (`mpd-virt log <NNN>`); unlock is manual.
- Names and addresses in gw's banned list (`gateway/container/banned`:
  messaging bots, webhooks, tunnels, paste sites, DNS loggers) are not
  resolved or reached; a VM that asks for one or sends to one is locked
  the same way. It catches careless exfiltration, not a determined one:
  a VM can still reach any other address, or resolve over HTTPS itself.

### Lock

`mpd-virt lock` (or the reserved-address rule) drops the VM's tunnel
traffic in gw before connection tracking can let anything through: no
egress, no DNS, no relay, and no connection from the Mac to its subnet.
gw keeps the lock across restarts. It is a network cut at gw only: the VM
keeps running, and what does not pass through gw stays — ssh from the Mac
over `mpdnet`, kept on purpose for a look inside, and the VM's link to the
Mac's own `mpdnet` address (below).

### Proxy

`mpd-virt proxy` sends a VM's outgoing TCP through mitmproxy, which is
not trusted: it parses whatever the VM sends. So it runs in its own
container, `mpd-proxy`, and only ever receives `CONNECT ip:port` from gw's
relay; it has no path to the tunnel, the VMs or gw's state. The relay
refuses destinations in `10.160.0.0/14`, as the forward rules do. Inside
`mpd-proxy` the firewall is set as root, then mitmweb runs as an
unprivileged user with no capabilities, so it cannot change it: in, only
gw (`:8080`) and the Mac (`:8081`, password on the volume); out, nothing
in `10.160.0.0/14` — no more reach than a VM has through gw. If mpd-proxy
is down, a proxied VM's connections fail rather than go direct; its UDP
(other than DNS to gw) is dropped while proxied. gw trusts whatever holds
`10.160.254.2`; only containers you run can be on `mpdgw`, and `proxy`
checks that `mpd-proxy` holds it. mitmproxy's CA has no name constraints:
a proxied VM trusts it in its system store while proxied (mpd-virt passes
exactly one CA certificate from `mpd-proxy`, never anything else, and
`unproxy` removes it); the Mac never trusts it. Anthropic's, Claude's and
JetBrains' domains pass through mitmproxy undecrypted, so account tokens in
a proxied VM never show up in its flows.

Inside each VM, mpd's firewall restricts the VM's link to ssh from the Mac,
WireGuard to gw and `mpd-llm` on the Mac (`10.161.0.1:11234`). That rule lives in the VM, so a VM with root can
lift it; what then remains between it and the Mac's own `mpdnet` address
(`.1`) is the macOS Application Firewall — keep it on, and keep Mac
listeners on `127.0.0.1`. `mpd-llm`, while it runs, is the one deliberate
exception: it forwards only an allow-list of endpoints (`GET /health`,
`/metrics`, `/metrics.json`, `/v1/models`, `/v1/loras`, `/v1/load-progress`; `POST /v1/models/rescan`, `/v1/chat/completions`,
`/v1/completions`, `/v1/embeddings`, `/v1/images/generations`, `/v1/images/edits`,
`/v1/video/generations`, `/v1/audio/speech`, `/v1/audio/music-generations`,
`/v1/audio/sound-generations`), only from
`10.161.0.0/16`, to a server on the Mac's loopback. It refuses the Mac's own
address and any request with an `Origin` header, so a web page cannot use it. With
`~/.mpd-virt/llm-token` it adds that server's API key itself, in place of
what a VM sends as `Authorization` — the key never enters a VM; without
it, a server with no key of its own is open to every VM. mlx-serve takes
LoRA paths only from its own machine, which `mpd-llm` is on: without a `loras`
section in `~/.mpd-virt/llm.json` a VM can probe which files exist on the Mac;
with one, VMs use names, and a path that is not listed as a name is refused. See [`llm.md`](llm.md). Any VM can use it while
it runs; a VM can still spend the model's time. A pf anchor would close this, but any custom pf
rule turns off iCloud Private Relay.

An agent or IDE is only inside the boundary when it runs inside the VM: an
agent on the Mac that merely SSHes in keeps its Mac-side tools, and a prompt
injection in hostile project code walks straight back out through them.

## Host key continuity

The image ships no ssh host key: `container/Containerfile` removes the set
`openssh-server` generates, and a systemd drop-in generates an RSA 4096
host key before sshd on first boot, so each VM has its own. sshd offers
that key alone (`HostKey`); no elliptic-curve host key, for the same
reason `mpd_key` is RSA.

The host key proves the machine at an address is the VM that was created —
key auth cannot stand in for it (a rogue endpoint can accept an
authentication it never verified), and `create` pushes CA material to
whatever answers. So it is pinned: first contact records it into
`~/.mpd-virt/known_hosts/mpd-<NNN>` under `mpd-<NNN>.mpdvm.test` and prints
the fingerprint, and every later connection — mpd-virt's own verbs and
`ssh mpd-<NNN>` through the static ssh-config block alike — refuses a
changed key. `create` and `start` copy the pin to
`known_hosts/vscode.vm.<NNN>.mpd.test`, the name the VS Code block uses:
the same sshd, reached through gw. The pin is keyed by name, not address, so a VM that comes
back on a new address keeps it.

Those per-VM files are the only place host keys are recorded: the block's
`UserKnownHostsFile` points at them, so your own `~/.ssh/known_hosts` is
never written. `create` deletes a pin left by an earlier VM at the same
number and `remove` deletes the VM's own, so a new VM is a clean first
contact rather than a host-key-changed warning.

`~/.ssh/mpd_key` logs in to every VM. With
`ssh -A vscode.vm.<NNN>` its agent is forwarded, so while that
session runs anything on the VM can use the key: on your git hosts, and
to log in to your other VMs. Register it only where VS Code needs it, and
keep your other keys off it: that is what the separate agent is for.

## Supply chain

Nothing is pulled from a registry but `debian:trixie`. The images are built
on the Mac: `mpd-gw` from `gateway/` (Go pinned by version and SHA-256 in
its Containerfile), the optional `mpd-proxy` from `proxy/` (mitmproxy's
standalone build, pinned the same way), `mpd-vm` from `container/` with mpd copied from the
sibling `../mpd` checkout, or cloned from `mutms/mpd` main without one.
`update` runs mpd's bootstrap step 20 from GitHub (`bootstrapRef` in
`internal/cli/setup.go`, tracking `main` while mpd is in active
development) and `mpd --vm-upgrade`, which pulls `mutms/mpd` main.

Everything under `~/.mpd-virt` is owner-only (0700/0600, re-asserted on
every run).

## Why two CAs

The root's private key never leaves the Mac. Each VM gets its own
intermediate, name-constrained to its zone (`permitted;DNS:<NNN>.mpd.test`,
`pathlen:0`), which mpd inside the VM uses to sign its certificates:

```
mpd Root CA                        key: this Mac, and only this Mac
└── mpd VM 200 CA                  key: pushed to VM 200
      permitted;DNS:200.mpd.test, excluded;IP:all
      └── 200.mpd.test, moodle.200.mpd.test, …   signed inside the VM
```

A compromised VM can forge names in its own zone and nowhere else. The
root's own `permitted;DNS:mpd.test` means trusting it vouches for nothing
outside `*.mpd.test`, which is what makes System-Keychain trust safe. Both
CAs also exclude every IP address (`0.0.0.0/0`, `::/0`): mpd signs names
only, so no certificate under the root can vouch for an IP. A root made
before that constraint is refused with the steps to replace it. The
VM CA lives in `~/.mpd-virt/<NNN>/` because that is its lifetime: `remove`
takes it, and a VM created again at the same number gets a fresh one.

## Backing up the CA

Losing `~/.mpd-virt/conf/caroot/` means a new CA, trusting it again on the
Mac, and new certificates in every VM. Time Machine catches `~/.mpd-virt/conf/` by
default; that is the backup.

## Known gaps

- **No CA rotation.** The root is valid for 365 days (macOS caps
  user-trusted roots). Expiry means a new root, trusting it again, and a
  new CA for each VM — the VMs themselves stay: `mpd --vm-setup` reissues
  every certificate when its CA changes. What is missing is a verb that
  pushes the new CA into an existing VM.
