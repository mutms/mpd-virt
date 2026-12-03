#!/bin/sh
# Prepare a fresh Debian Trixie VM for mpd-virt development: rootful podman
# stands in for Apple `container`, this VM plays the Mac. Idempotent.
# Baseline: Debian Trixie graphical install (GNOME, NetworkManager) + SSH
# server + git + vim, and passwordless sudo set up as mpd's docs describe.
# Firefox ESR comes with GNOME; Chromium is added here for browser testing.
# Networks are mpd-virt's job; route + DNS + CA trust: dev/podman-configure.sh.
set -eu

# The Mac runs arm64 VMs; an amd64 dev VM would test something else.
if [ "$(dpkg --print-architecture)" != arm64 ]; then
    echo "this needs an arm64 Debian VM, like the Mac's VMs" >&2
    exit 1
fi

repo=$(cd "$(dirname "$0")/.." && pwd)
sudo DEBIAN_FRONTEND=noninteractive apt-get update -qq
sudo DEBIAN_FRONTEND=noninteractive apt-get install -y -qq \
    podman golang-go make shellcheck git \
    wireguard-tools nftables iproute2 dnsutils jq curl \
    avahi-daemon avahi-utils libnss-mdns systemd-resolved \
    chromium libnss3-tools

# mDNS (mpd-<NNN>.local) stays with avahi; resolved only routes mpd.test,
# per link, set by dev/podman-configure.sh.
sudo mkdir -p /etc/systemd/resolved.conf.d
printf '[Resolve]\nMulticastDNS=no\nLLMNR=no\n' |
    sudo tee /etc/systemd/resolved.conf.d/mpd-virt.conf >/dev/null
sudo systemctl restart systemd-resolved

sudo ln -sfn "$repo/dev/container" /usr/local/bin/container

# golang-go is older than go.mod's directive; GOTOOLCHAIN=auto fetches it.
cd "$repo" && make build test

podman --version
container ls
