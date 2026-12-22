# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added

- `mpd-llm` lets VMs use an LLM server on the Mac (mlx-serve): a few
  allow-listed endpoints, an optional API key added on the Mac from
  `~/.mpd-virt/llm-token`, each request logged with its VM.
- `mpd-llm` can hide models from all or single VMs, or serve a canned
  `/v1/models`, for testing (`~/.mpd-virt/llm.json`).
- `mpd-llm` can give LoRA files names, which VMs list with `GET /v1/loras`
  and use in place of paths on the Mac.
- `lock` and `unlock` cut a VM off at the gateway, in and out.
- `proxy` and `unproxy` send a VM's traffic through mitmproxy
  (optional, `proxy/bin/start.sh`); the VM trusts it while proxied.
- `log` shows a VM's gateway log.
- `list` shows whether each VM is up, locked or proxied.
- The VM image runs an optional root service from your assets
  (`vm/sbin/mpd-sync`).
- `10.160.254.3` is reserved for future gateway management; VMs that try
  to reach it are locked.
- VMs that look up or contact common exfiltration services (Telegram,
  Discord, webhooks, tunnels, paste sites) are locked.

### Fixed

- The gateway image builds again (Go checksums).

## [0.3.0] - 2026-12-10

### Added

- `ssh vscode.vm.<NNN>` for VS Code in the browser.
- Requires `~/.ssh/mpd_key`.
- `create <NNN> [description]`, shown by `list`.

### Changed

- VMs are reached as `mpd-<NNN>.mpdvm.test` through Apple's container DNS,
  not mDNS; set it up as the README shows, change `HostName`
  in the `Host mpd-???` block of `~/.ssh/config` to `%h.mpdvm.test`, then
  rebuild the image and recreate your VMs.
- Configure ssh before creation of first mpd instance.
- ssh config is only ever added to.
- New VMs have an RSA 4096 host key only.
- Switched to Go 1.27.5

## [0.2.0] - 2026-12-04

### Changed

- mpd VMs run as Apple containers behind a gateway container; both images
  are built on your Mac.
- Coming from v0.1: recreate your VMs, see section 14 of `docs/redesign.md`.
- LAN servers get `*.mpd.test` names (`mpd-virt gw server add`) and
  certificates (`mpd-virt cert`).
- The OCI mirror setting moved to `~/.mpd-virt/config.json`.
- More shared memory in VMs.
- `uninstall` removes every VM and the gateway.

### Removed

- Proxmox, UTM, Parallels and other backends, VM adoption and mpd-proxy:
  stay on v0.1 for them.

### Security

- The root CA from v0.1 is refused, it could sign IP addresses: delete
  `~/.mpd-virt/conf/caroot/` and trust the new one.

## [0.1.0] - 2026-11-21

### Added

- First preview release
