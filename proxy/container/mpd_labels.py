"""Label each flow with the VM it came from and the name the VM resolved.

gw's relay opens every tunnel with CONNECT ip:port and headers: X-Mpd-VM
(mpd-NNN), X-Mpd-Src (the VM's address:port) and, when gw saw the VM
resolve the address, X-Mpd-Name. Every flow inside that tunnel gets the
VM and name as its comment, so raw TCP (ssh, databases) shows
"mpd-141 github.com" instead of an address, and the VM's address as its
client instead of gw's.
"""

import ipaddress
import re

from mitmproxy import http, tcp

_VALID = re.compile(r"^[A-Za-z0-9_.-]{1,253}$")
_SRC = re.compile(r"^([0-9.]{7,15}):([0-9]{1,5})$")
_VMS = ipaddress.ip_network("10.160.0.0/14")
_labels: dict[str, str] = {}


def _clean(value: str) -> str:
    return value if _VALID.match(value) else ""


def _src(value: str):
    m = _SRC.match(value)
    if not m:
        return None
    try:
        addr = ipaddress.IPv4Address(m.group(1))
    except ValueError:
        return None
    port = int(m.group(2))
    if addr not in _VMS or not 0 < port < 65536:
        return None
    return (str(addr), port)


def http_connect(flow: http.HTTPFlow) -> None:
    vm = _clean(flow.request.headers.get("X-Mpd-VM", ""))
    name = _clean(flow.request.headers.get("X-Mpd-Name", ""))
    src = _src(flow.request.headers.get("X-Mpd-Src", ""))
    if src:
        flow.client_conn.peername = src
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
