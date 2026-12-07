# mpd-virt — Moodle plugin development in Apple containers

Runs [mpd](https://github.com/mutms/mpd) VMs as Apple containers on a Mac
with Apple silicon (macOS 26, `container` 1.7.1 or later). Each VM's
traffic goes through a gateway container, and `https://*.mpd.test` works
from the Mac.

Siblings: [mpd](https://github.com/mutms/mpd) (runs inside the VM),
[mudev](https://github.com/mutms/mudev) (Moodle recipes).

## Quickstart

You need [Go](https://go.dev/doc/install), Apple
[container](https://github.com/apple/container/releases) and an SSH key
(`~/.ssh/id_ed25519`).

```bash
mkdir -p ~/Developer
git clone https://github.com/mutms/mpd-virt.git ~/Developer/mpd-virt
cd ~/Developer/mpd-virt
make install
```

`make install` puts `mpd-virt` in `~/.local/bin`; that must be on your `PATH`.

Start the gateway, then run the `sudo` commands it prints (the route again
after every reboot):

```bash
gateway/bin/start.sh
```

Build the VM image (again after changing mpd), and create a VM:

```bash
container/bin/build.sh
mpd-virt create 141
```

`create` prints the one-time command that trusts the mpd root CA in the
System Keychain. Then `ssh mpd-141` lands where you work — follow
[mpd's usage](https://github.com/mutms/mpd/blob/main/docs/usage.md) — and
the portal is at `https://141.mpd.test/`.

Verbs: `create start stop update remove list ca cert gw uninstall`.
`mpd-virt --help` for the surface, [AGENTS.md](AGENTS.md) for the details.

## A key for mpd VMs and git: `mpd_key`

```
ssh-keygen -t rsa -b 4096 -a 100 -C mpd_key -f ~/.ssh/mpd_key
```

## Not on a Mac?

Nothing in mpd needs one. A Linux machine with KVM (or a Linux VM with
nested virtualisation) running podman with a VM-per-container runtime such
as Kata can do the same; the `dev/` setup here already emulates the Mac on
Linux. It is not supported: fork mpd-virt, point an AI agent at
[AGENTS.md](AGENTS.md) inside that Linux VM rather than on your own
machine, and expect to spend some time on it. Linux or Windows patches are
not accepted here.

## Documentation

- [AGENTS.md](AGENTS.md) — the reference: networks, gateway, verbs, state
  layout, code map
- [docs/security.md](docs/security.md) — trust model, CAs, CA backup
- [container/README.md](container/README.md) — the VM image

## AI disclosure

Majority of this project was written with the help of Claude (Anthropic). Everything it
produced was reviewed, corrected where needed and accepted by a human maintainer before
being committed; the design decisions and the final state of the code are the maintainers'.

## License

Copyright (C) 2026 Petr Skoda. [GPL-3.0](LICENSE) or later.

Moodle is a registered trademark of [Moodle Pty Ltd](https://moodle.com).
