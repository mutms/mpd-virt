# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## Unreleased

### Changed

- VMs are reached as `mpd-<NNN>.mpdvm.test` through Apple's container DNS,
  not mDNS; set it up as the README shows, change `HostName`
  in the `Host mpd-???` block of `~/.ssh/config` to `%h.mpdvm.test`, then
  rebuild the image and recreate your VMs.
- Configure ssh before creation of first mpd instance.
- ssh config is only ever added to.
- New VMs have an RSA 4096 host key only.

### Added

- `ssh vscode.vm.<NNN>` for VS Code in the browser.
- Requires `~/.ssh/mpd_key`.
- `create <NNN> [description]`, shown by `list`.

## v0.2.0

### Changed

- mpd VMs run as Apple containers behind a gateway container; both images
  are built on your Mac.
- Coming from v0.1: recreate your VMs, see section 14 of `docs/redesign.md`.
- LAN servers get `*.mpd.test` names (`mpd-virt gw server add`) and
  certificates (`mpd-virt cert`).
- The OCI mirror setting moved to `~/.mpd-virt/config.json`.
- More shared memory in VMs.
- `uninstall` removes every VM and the gateway.

### Security

- The root CA from v0.1 is refused, it could sign IP addresses: delete
  `~/.mpd-virt/conf/caroot/` and trust the new one.

### Removed

- Proxmox, UTM, Parallels and other backends, VM adoption and mpd-proxy:
  stay on v0.1 for them.

## v0.1

- First preview release
