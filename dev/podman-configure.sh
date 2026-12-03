#!/bin/sh
# Linux-dev counterpart of the host commands mpd-virt prints on the Mac:
# route the VMs' container subnets via gw, send mpd.test to gw's DNS, trust
# the root CA. Neither the route nor the per-link DNS survives the mpdgw
# bridge being recreated or a reboot: rerun then. Idempotent.
set -eu

gw=10.162.1.254

if ! sudo podman network exists mpdgw; then
    echo "no mpdgw network yet: create the gw first" >&2
    exit 1
fi
bridge=$(sudo podman network inspect mpdgw --format '{{.NetworkInterface}}')
if ! ip link show "$bridge" >/dev/null 2>&1; then
    echo "bridge $bridge is down: start gw first" >&2
    exit 1
fi

sudo ip route replace 10.163.0.0/16 via "$gw" dev "$bridge"

sudo resolvectl dns "$bridge" "$gw"
sudo resolvectl domain "$bridge" '~mpd.test'
sudo resolvectl default-route "$bridge" false

ca=$HOME/.mpd-virt/conf/caroot/rootCA.pem
if [ -f "$ca" ]; then
    sudo install -m 0644 "$ca" /usr/local/share/ca-certificates/mpd-virt-root.crt
    sudo update-ca-certificates >/dev/null
else
    echo "no root CA yet ($ca): rerun after mpd-virt creates it"
fi

ip route get 10.163.0.1
resolvectl status "$bridge" | grep -E 'DNS Servers|DNS Domain|Default Route'
