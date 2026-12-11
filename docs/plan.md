# nextgen plan

Working plan for the `nextgen` branch (Apple `container` only + gw container).
`v0.1` is the last multi-backend release. Test runbook and results:
[`redesign.md`](redesign.md).

## Networks and addresses

| What | Value |
|---|---|
| `mpdgw` | `10.160.0.0/16`, NAT, gw only; attached first, so gw's default route |
| `mpdnet` | `10.161.0.0/16`, `--internal`; VMs + gw |
| Mac | `.0.1` on both (vmnet gateway) |
| gw | automatic address + fixed secondary `.254.1` on each network (`.254.0/24` is for fixed addresses; the allocator counts up from `.0.2`), added by gw's entrypoint, interface found by subnet |
| WireGuard endpoint | `10.161.254.1:51820`; VMs dial in with keepalive |
| WireGuard tunnel | `10.162.0.0/24`: gw `10.162.0.1`, VM NNN `10.162.0.<NNN>` |
| Mac route | `10.163.0.0/16 via 10.160.254.1` |
| Mac DNS for `mpd.test` | `10.160.254.1` (dnsmasq in gw) |
| gw status page | `10.160.254.1:80` |
| Mac → VM ssh | `mpd-<NNN>.mpdvm.test` (Apple container DNS) |

VMs see only gw's mpdnet `.254.1` (WireGuard); Mac-facing gw services listen
on mpdgw `.254.1` only.

## Gateway

`gateway/` is independent of the rest of the repo (own Go module, nothing
copied in), like mdl-demo:

- `gateway/bin/start.sh`: builds image `mpd-gw` if missing (`--rebuild` to
  force), creates `mpdgw`, `mpdnet` and volume `mpd-gw-state` if missing,
  runs `mpd-dummy` and `mpd-gw`, prints the host commands.
- `gateway/container/`: multi-stage Containerfile (pinned upstream Go) and
  `gw-init`, which applies `.254.1`, sysctls, nftables, wireguard-go (key on
  the volume) and dnsmasq on every start, then execs `gw`.
- `gateway/go/`: the `gw` daemon. VM registration, run by
  mpd-virt via `container exec mpd-gw`: `gw pubkey`, `gw peer add NNN
  PUBKEY`, `gw peer remove NNN`, `gw peer list`; `gw server add NAME IP`
  (and `remove`, `list`) names a LAN machine under `mpd.test`. A peer is a file on the
  volume; gw puts it on wg0 (allowed-ips `10.162.0.NNN/32` +
  `10.163.NNN.0/24`, no endpoint), routes the subnet into wg0 and forwards
  `NNN.mpd.test` to the VM's dnsmasq at `10.163.NNN.1`. Re-applied on start.
- After a gw restart gw has no sessions and no VM endpoints; an idle VM
  re-handshakes only at its 2-minute rekey. `mpd-virt start` on a running
  VM restarts its tunnel unit (`container exec`), which handshakes at once.
- A network's bridge exists only while a container is on it, and the Mac's
  `10.163.0.0/16` route goes with the bridge. `start.sh` keeps `mpd-dummy`
  (`debian:trixie` running `sleep`) on mpdgw, so the route survives gw
  restarts. `start.sh` prints the host commands on macOS (no sudo in
  scripts); on Linux it runs `dev/podman-configure.sh`, which uses sudo.

The developer starts the gateway first. mpd-virt lists running containers
and stops with a pointer to `start.sh` if `mpd-gw` is not among them; it
never builds, starts or configures the gateway itself (`uninstall` deletes
it).

## lock, proxy, log (done)

- `lock`/`unlock`: gw drops a VM's tunnel traffic both ways (nft sets
  from flag files on the volume). ssh over `mpdnet` stays.
- `proxy`/`unproxy`: gw relays a VM's TCP to the optional `mpd-proxy`
  (mitmproxy, `10.160.254.2`) as `CONNECT`; UDP dropped; fail closed.
- `10.160.254.3`: reserved for future gateway management, off-limits to
  VMs; contact locks the VM.
- `log`: gw's per-VM event log.
- `proxy` trusts mitmproxy's CA in the VM's system store, `unproxy`
  removes it; `start`/`update` converge.

## mpd-virt gw, mpd-virt cert

- `mpd-virt gw <command…>` (done): runs gw in `mpd-gw`, e.g.
  `mpd-virt gw server add git.mpd.test 10.1.10.101`.
- `mpd-virt cert <name>…` (done): a leaf certificate for names under
  `mpd.test` outside VM zones, from the root CA (which stays on the Mac),
  written to `~/.mpd-virt/certs/`. No IP SANs: the root excludes them.

## VMs

`mpd-virt create` defaults: `--memory 12g --cpus 8` (macOS). Linux tests
pass lower values (`--memory 4g --cpus 4`).

- `create`: stops unless `mpd-gw` runs and `mpd-vm` exists; runs the VM on
  `mpdnet`; over `container exec` seeds the dev user, hands `/opt/mpd` and
  `/var/lib/mpd` to it, writes `/etc/mpd/gw.json` (gw's key) and the VM's
  WireGuard key, and runs `gw peer add` — before `mpd --vm-setup`, which
  needs the tunnel. Then over SSH: CA, assets, env, `mpd --vm-setup`.
- `start`: re-runs `gw peer add` and restarts `wg-quick@wg0` (immediate
  handshake after a gw restart).
- `stop`: shutdown only; the peer stays registered.
- `remove`: `gw peer remove`.
- `list`: green rows = registered with gw (`gw peer list`).

## Images

No published images; no registry account needed. Both are built by scripts
the developer runs:

- `gateway/bin/start.sh` builds `mpd-gw`.
- `container/bin/build.sh` builds `mpd-vm`: mpd's packages plus mpd built
  at `/opt/mpd`, taken from the sibling `../mpd` working tree as is
  (uncommitted changes included) or GitHub `main` without one.
  `mpd-virt create` runs `mpd-vm` and stops with a pointer to the script
  if it is missing.

## Host integration (route, DNS, CA trust)

mpd-virt prints the macOS commands (`route`, `/etc/resolver/mpd.test`,
Keychain trust) and tells the developer to run them with sudo. Later: a
launchd helper + plist. On the Linux dev VM `dev/podman-configure.sh` sets
the equivalents (`ip route`, systemd-resolved per-link `~mpd.test`, the
system store, Chromium's `~/.pki/nssdb`, a Firefox `Certificates.Install`
policy in `/etc/firefox/policies/`); rerun after gw (re)creates mpdgw or a
reboot.

## Linux dev environment

This Debian VM emulates the Mac with rootful podman; mpd-virt's Go code has
no Linux variant. `container` is `dev/container`, a `sudo podman` wrapper
that accepts Apple's flags and prints Apple's output:

- `run`: `--network name,k=v`, `--read-only-path NONE` (writable
  `/proc/sys/net` only), `/dev/net/tun` and hostname = name, as on a VM.
- `network create`: a `/16` gets `--ip-range .0.2-.253.254`, keeping
  `.254.0/24` free; `--internal` gets a default route via `.0.1`, as vmnet
  does.
- `inspect`, `ls -q`, `ls --format json`, `system version --format json`:
  Apple's JSON shape and "container not found" error, checked against
  mpd-virt's own parsers.

Fresh Trixie VM: run `dev/podman-setup.sh`.

## Verified on the Mac

Section 10 of `redesign.md`: the whole layout above works end to end.
Findings that shape the code:

- Primary IPv4 addresses are never predictable (not reused across network
  recreation or container restart) — only `.254.1` and the tunnel are fixed.
- Interface order follows `--network` order and survives restart.
- A restart loses `.254.1`, sysctls and nft rules: gw's entrypoint applies
  everything on every start. Interface lookup by subnet takes the first
  match (`.254.1` adds a second).
- VMs on mpdnet reach the Mac (`.0.1`) but not mpdgw `.254.1`.
