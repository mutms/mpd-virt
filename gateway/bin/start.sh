#!/bin/sh
# Start the mpd gateway: build the image if missing (or with --rebuild),
# create the networks and the state volume if missing, run mpd-gw.
# Run once before using mpd-virt; mpd-virt stops if mpd-gw is not running.
set -eu
cd "$(dirname "$0")/.."

rebuild=""
[ "${1:-}" = --rebuild ] && rebuild=1

if [ -n "$rebuild" ] || ! container image inspect localhost/mpd-gw >/dev/null 2>&1; then
    version=$(git describe --tags --always --dirty 2>/dev/null || echo dev)
    container build -t localhost/mpd-gw --build-arg VERSION="$version" -f container/Containerfile .
fi

container network inspect mpdgw >/dev/null 2>&1 ||
    container network create --subnet 10.162.1.0/24 mpdgw
container network inspect mpdnet >/dev/null 2>&1 ||
    container network create --internal --subnet 10.162.2.0/24 mpdnet
container volume inspect mpd-gw-state >/dev/null 2>&1 ||
    container volume create mpd-gw-state

# mpd-dummy only sits on mpdgw: the network's bridge exists only while a
# container is on it, and the Mac's route to the VMs goes with the bridge.
# Keeping it up lets the route survive gw restarts.
if ! container ls -q | grep -qx mpd-dummy; then
    container delete --force mpd-dummy >/dev/null 2>&1 || true
    container run -d --name mpd-dummy --cpus 1 --memory 256M --network mpdgw debian:trixie sleep infinity
fi

if container ls -q | grep -qx mpd-gw && [ -z "$rebuild" ]; then
    echo "mpd-gw is already running"
else
    container delete --force mpd-gw >/dev/null 2>&1 || true
    container run -d --name mpd-gw --cpus 2 --memory 1G \
        --cap-add NET_ADMIN --cap-add NET_RAW --read-only-path NONE \
        --network mpdgw,mac=02:00:00:00:21:01,mtu=1500 \
        --network mpdnet,mac=02:00:00:00:21:00,mtu=1500 \
        --mount type=volume,source=mpd-gw-state,target=/var/lib/gw \
        localhost/mpd-gw
fi

if [ "$(uname)" = Darwin ]; then
    cat <<'EOF'

Route the VMs' container subnets via gw (once per boot):
  sudo route -n add -net 10.163.0.0/16 10.162.1.254
mpd.test DNS via gw (once):
  sudo mkdir -p /etc/resolver
  echo nameserver 10.162.1.254 | sudo tee /etc/resolver/mpd.test
EOF
else
    # Linux is the dev emulation: route + DNS via sudo, idempotent.
    sleep 1
    ../dev/podman-configure.sh
fi
