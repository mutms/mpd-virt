# mpd-vm — the base image for mpd VMs

The image `mpd-virt create` runs as an mpd VM: Debian Trixie with systemd as
PID 1, mpd's packages (bootstrap step 20) and mpd itself built at
`/opt/mpd`. Built locally, never published:

```bash
container/bin/build.sh
```

mpd comes from the sibling checkout `../mpd` exactly as it is on disk
(uncommitted changes included, git-ignored files left out), or from GitHub
`main` when there is no sibling. Rebuild after changing mpd, then create a
fresh VM.

## How it works

- Real systemd as PID 1 (`/sbin/init`), so `systemd-resolved` and `ssh` come
  up as on a VM. Needs `--cap-add ALL`: without `CAP_SYS_ADMIN` systemd
  cannot mount cgroups and exits silently.
- Hostname `mpd-<NNN>` comes from the container `--name`.
- Nothing about the user is baked in: the account, sudo and key are added
  after start via `container exec`, so one image serves every VM. `/opt/mpd`
  is root-owned in the image; create hands it to the dev user.
- No ssh host keys in the image: each VM generates its own on first boot.
- `/dev/shm` is remounted at half the VM's memory by an fstab line; the
  runtime mounts it at 64M.
- `/etc/environment` sets `NODE_EXTRA_CA_CERTS` to the system CA bundle,
  so Node.js trusts what the VM trusts (mpd's CA; mitmproxy's while
  proxied) in every ssh login.
- `mpd-sync.path`/`.service`: an optional root service from the assets
  overlay. When `vm/sbin/mpd-sync` is in it, systemd runs a root-owned
  copy from `/run` on every boot; without it nothing runs.
