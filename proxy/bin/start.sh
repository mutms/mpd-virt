#!/bin/sh
# Start mpd-proxy (mitmproxy), the optional target of `mpd-virt proxy NNN`:
# build the image if missing (or with --rebuild), create its state volume,
# run it on mpdgw. Needs the gateway's networks: run gateway/bin/start.sh first.
set -eu
cd "$(dirname "$0")/.."

rebuild=""
[ "${1:-}" = --rebuild ] && rebuild=1

if ! container network inspect mpdgw >/dev/null 2>&1; then
    echo "network mpdgw is missing: run gateway/bin/start.sh first" >&2
    exit 1
fi

if [ -n "$rebuild" ] || ! container image inspect localhost/mpd-proxy >/dev/null 2>&1; then
    container build -t localhost/mpd-proxy -f container/Containerfile .
fi

container volume inspect mpd-proxy-state >/dev/null 2>&1 ||
    container volume create mpd-proxy-state

if container ls -q | grep -qx mpd-proxy && [ -z "$rebuild" ]; then
    echo "mpd-proxy is already running"
else
    container delete --force mpd-proxy >/dev/null 2>&1 || true
    container run -d --name mpd-proxy --cpus 1 --memory 1G \
        --cap-add NET_ADMIN --read-only-path NONE \
        --network mpdgw,mac=02:00:00:00:21:02,mtu=1500 \
        --mount type=volume,source=mpd-proxy-state,target=/var/lib/mitm \
        localhost/mpd-proxy
fi

cat <<'EOF'

mitmweb: http://10.160.254.2:8081/  (password: container exec mpd-proxy cat /var/lib/mitm/web-password)
Send a VM through it:  mpd-virt proxy <NNN>
EOF
