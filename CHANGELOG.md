# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## v0.2.0

### Changed

- Apple containers only, separated from the Mac and each other by a
  gateway container (`gateway/`): every VM's traffic, internet and LAN,
  goes over WireGuard through it, and only the Mac may open connections
  into a VM. Both images
  are built locally.
- LAN machines get names under `mpd.test` in gw:
  `mpd-virt gw server add git.mpd.test 10.1.10.101`. Other unknown `*.mpd.test`
  names fail at once instead of timing out.
- `mpd-virt cert <name>…` issues a LAN server's certificate from the root
  CA into `~/.mpd-virt/certs/`, replacing `server cert`.
- `oci_mirror_location` moved from `~/.mpd-virt/backends/<backend>.json` to
  `~/.mpd-virt/config.json`. `vm.json` keeps only id, name, ip and
  `authorized_keys`; `list` shows NNN, NAME, IP and SSH (`--json` field
  `overlay` is now `gw`).
- Gateway networks are `/16`s with gw on a fixed `.254.1`, far from the
  allocator: `mpdgw` `10.160.0.0/16`, `mpdnet` `10.161.0.0/16`.
  Upgrading from the `/24` layout means recreating every VM: push your
  work, run `mpd-virt uninstall`, then `gateway/bin/start.sh --rebuild`,
  the `sudo` commands it prints, `container/bin/build.sh` and
  `mpd-virt create`. `start.sh` refuses the old networks.
- `/dev/shm` in a VM is half its memory instead of the runtime's 64M.
- `uninstall` deletes every VM and the gateway (typed `uninstall`, no `--yes`) and keeps
  your own `config.json`, `assets/` and `installers/` besides `vm.env` and
  the root CA.

### Security

- Hardening: the root CA and every VM's CA now exclude IP addresses, since
  mpd only ever signs `*.mpd.test` names. Recreate the root CA to get it:
  delete `~/.mpd-virt/conf/caroot/`, remove the old "mpd Root CA" from the
  System Keychain, and trust the new one that `create` prints.

### Removed

- The proxmox, utm, parallels, libvirt and generic backends, `adopt`,
  `server`, mpd-proxy support, `upgrade/`, `remove --full` and `--username`. v0.1 is the last release
  with them.

## v0.1

- First preview release
