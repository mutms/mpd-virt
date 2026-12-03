#!/bin/sh
# Build mpd-vm, the mpd VM base image, with mpd built in at /opt/mpd.
# mpd comes from the sibling checkout ../mpd as it is on disk (uncommitted
# changes included, ignored files left out); without one, from GitHub main.
set -eu
cd "$(dirname "$0")/.."

mpd=$(cd ../.. && pwd)/mpd
ctx=$(mktemp -d)
trap 'rm -rf "$ctx"' EXIT

cp Containerfile hosts avahi-multicast.conf "$ctx/"
if [ -d "$mpd/.git" ]; then
    echo "mpd: $mpd (working tree)"
    cp -R "$mpd" "$ctx/mpd"
    git -C "$ctx/mpd" clean -fdXq
else
    echo "mpd: https://github.com/mutms/mpd main"
    git clone --quiet https://github.com/mutms/mpd.git "$ctx/mpd"
fi

version=$(git -C "$ctx/mpd" describe --tags --always --dirty 2>/dev/null || echo dev)
container build -t localhost/mpd-vm --build-arg VERSION="$version" -f "$ctx/Containerfile" "$ctx"
