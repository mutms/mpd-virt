# Web panel plan

One place to drive every VM from a browser: create projects, check out
code, see what runs where. It lives at `https://www.mpd.test/`, served by
its own container, `mpd-panel`. Not built yet; this is the plan.

## Why a container of its own

gw stays a router. Every VM talks to gw (WireGuard, dnsmasq), so gw must
hold nothing that opens the other VMs. The panel holds an ssh key that
reaches all of them, so it sits where no VM can open a connection to it.

The panel restarts and rebuilds on its own: VMs, their tunnels, DNS and
sites keep working while it is down, and gw is never restarted for it.

## Placement

| What | Value |
|---|---|
| Container | `mpd-panel`, image `localhost/mpd-panel`, volume `mpd-panel-state` |
| `mpdgw` | fixed `10.160.254.3` (the browser's way in); replaces `mpd-dummy` as the member that keeps the bridge alive |
| `mpdnet` | fixed `10.161.254.3` (its way to the VMs' ssh) |
| DNS | gw's dnsmasq: exact `host-record=www.mpd.test,10.160.254.3`; `www` never clashes with a 3-digit VM zone, the bare `mpd.test` still does not resolve |
| TLS | cert for `www.mpd.test` signed on the Mac by the root CA, copied in by mpd-virt; the root key never leaves the Mac |
| Started by | `gateway/bin/start.sh`, where it starts `mpd-dummy` today |

The panel adds its fixed addresses itself on start, as gw adds `.254.1`, so
gw's host-record never changes.

## Inside the container

- PID 1 runs as root to apply the panel's firewall (see Network boundary)
  and to report VMs that try to connect over `mpdnet`; nothing else.
- The Go web UI runs as the non-root `panel` account. It owns the ssh key
  (`~/.ssh/id_ed25519` on the volume), generated on first start. A web
  bug is not root in the container, so it cannot drop that firewall.
- `container exec mpd-panel panel …` commands for mpd-virt: `pubkey`,
  `password`, `vm add NNN IP`, `vm remove NNN`, `gw-token TOKEN`.

## Network boundary

Nothing may open a connection to the panel but the Mac.

| From | To the panel | Enforced by |
|---|---|---|
| The Mac `10.160.0.1` | `10.160.254.3:443` (and `:80`, a redirect to https) | panel firewall: the only new connection it accepts |
| A VM, through the tunnel | `10.160.254.3`, any port | gw: dropped before routing, and the VM is locked (`.254.3` is reserved for gateway management, see AGENTS.md); gw's relay also refuses `10.160.0.0/14` |
| A VM, over `mpdnet` | `10.161.254.3`, any port | panel firewall: dropped, the VM locked (below) |
| mpd-proxy `10.160.254.2` | anything | mpd-proxy's output firewall drops `10.160.0.0/14`; the panel firewall drops it too |
| gw `10.160.254.1` | anything | panel firewall; gw never connects to the panel, the panel pulls from gw |

The panel's own outgoing connections are ssh to `10.161.0.0/16` and gw's
API on `10.160.254.1:80`; their replies are the only other traffic its
firewall lets in.

A VM reaches `10.161.254.3` directly over `mpdnet`, not through gw, so gw
cannot see it. The panel treats that the way gw treats `10.160.254.3`:

- Its firewall records every new connection from `10.161.0.0/16` in a
  dynamic set and drops it (the same pattern as gw's `hits`).
- PID 1 stays root for this alone: it polls that set, maps the source
  address to NNN from the VM list mpd-virt pushes (`panel vm add NNN IP`,
  refreshed on every `start`, since `mpdnet` addresses change), and asks
  gw to lock the VM.
- gw grows one write endpoint for it: `POST /api/lock` with NNN and a
  reason, bearer token, accepted from `10.160.254.3` only. Lock only, never
  unlock: a compromised panel can cut VMs off, not let one back in. The
  reason lands in the VM's log as any lock does.
- An address the panel cannot map is logged in the panel and dropped, never
  guessed: a stale VM list must not lock the wrong VM.

## Into the VMs

- mpd-virt reads `panel pubkey` and puts it in the managed block of the
  dev user's `authorized_keys`, like any extra key, so `start`/`update`
  rotate it after the panel's volume is recreated.
- The panel sshes in as the dev user (sudo where mpd needs it), never
  root, and runs `mpd …` there. mpd does the work; the panel orchestrates.
- mpd's managed VM firewall gains ssh from `10.161.254.3` beside the Mac.

## Login and browser defences

The password guards against other programs on the Mac and pages in the
browser, not secrets: there are none in the VMs. Saving it in the browser
is fine.

- Long random password generated on first start; `panel password` shows
  it. Login form is autocomplete-friendly.
- Login starts a long-lived session in a `__Host-` cookie (Secure,
  HttpOnly, host-only).
- Every POST carries the session's CSRF token (form field or
  `X-CSRF-Token`) **and** `Origin: https://www.mpd.test`. Project sites
  are same-site under `mpd.test`, so SameSite alone protects nothing.
- GET never changes state. `Host` must be `www.mpd.test` (DNS rebinding).
- Strict CSP, nothing inline.

## Live data

- gw grows a read-only API on its status server (`10.160.254.1:80`):
  `GET /api/status` (peers, handshakes, traffic) and `GET /api/events`,
  a server-sent-event stream: full snapshot on connect, then changes.
  gw reads wireguard-go's state in-process every second and pushes only
  diffs; peer add/remove go out at once.
- Bearer token generated by gw on its volume (`gw token`), copied to the
  panel by mpd-virt. gw's port 80 accepts only the Mac and `10.160.254.3`,
  never the tunnel or `mpdnet`. The one write call is `POST /api/lock`
  (Network boundary).
- The panel holds one subscription (reconnect with backoff) and fans it
  out through its own `/events` hub; browsers never poll.
- Facts only the Mac knows (the VM list) are pushed by mpd-virt on every
  lifecycle verb: `panel vm add|remove`.

Handshakes renew about every 2 minutes, so "connected" means a handshake
in the last ~3 minutes; traffic and VM up/down show within seconds.

## UI

The mdl-demo console's style and code: stdlib HTTP, embedded
`html/template`, vendored htmx 2 and Pico CSS, the `events.go` SSE hub,
single-flight jobs with streamed logs, `data-*` handlers in one `app.js`.

- Dashboard: one card per VM (state, tunnel, projects with links).
- Per VM: projects (create from a mudev recipe, check out, start, stop,
  reset), job log.
- Links to other servers on the home LAN: plain links the browser opens.
  The panel never probes or proxies them; it has no business on the LAN.

## Compromise

Purge and start again: `mpd-virt remove` every VM, delete `mpd-gw`,
`mpd-panel` and their volumes, then `gateway/bin/start.sh` and `create`.
The panel key is root on every VM through sudo, so the VMs go too. The
root CA and its Keychain trust stay valid: its key never left the Mac.

## Order of work

1. gw: `gw token`, `/api/status`, `/api/events`, `POST /api/lock`, port 80
   locked to the Mac and the panel.
2. `mpd-panel` image replacing `mpd-dummy`: firewall and the `mpdnet`
   lock reports, `panel` account, key, password, login, dashboard from
   gw's stream.
3. mpd-virt: cert, pubkey into VMs, `vm add|remove`, gw token; mpd's
   firewall allows the panel's ssh.
4. Project actions over ssh, with job logs.
