"""Label each flow with the VM it came from and the name the VM resolved.

gw's relay opens every tunnel with CONNECT ip:port and two headers:
X-Mpd-VM (mpd-NNN) and, when gw saw the VM resolve the address,
X-Mpd-Name. Every flow inside that tunnel gets them as its comment, so
raw TCP (ssh, databases) shows "mpd-141 github.com" instead of an address.
"""

import re

from mitmproxy import http, tcp

_VALID = re.compile(r"^[A-Za-z0-9_.-]{1,253}$")
_labels: dict[str, str] = {}


def _clean(value: str) -> str:
    return value if _VALID.match(value) else ""


def http_connect(flow: http.HTTPFlow) -> None:
    vm = _clean(flow.request.headers.get("X-Mpd-VM", ""))
    name = _clean(flow.request.headers.get("X-Mpd-Name", ""))
    label = " ".join(p for p in (vm, name) if p)
    if label:
        _labels[flow.client_conn.id] = label
        flow.comment = label


def _label(flow) -> None:
    label = _labels.get(flow.client_conn.id)
    if label and not flow.comment:
        flow.comment = label


def requestheaders(flow: http.HTTPFlow) -> None:
    _label(flow)


def tcp_start(flow: tcp.TCPFlow) -> None:
    _label(flow)


def client_disconnected(client) -> None:
    _labels.pop(client.id, None)
