#!/usr/local/bin/python3
"""LAN discovery helper for the StackKits-managed Home Assistant.

Runs on the host network, browses a closed list of mDNS service types and
publishes what it finds on one private Unix socket that only Home Assistant
also mounts. It also reports the host's own addresses there, which Home
Assistant on its container network cannot see. One JSON object per line,
helper to reader only.

Design invariants:
- Fixed socket /run/kombify-lan-discovery/discovery.sock; no configurable
  path, port, destination or service type.
- Browse only. The helper announces nothing and opens no TCP or UDP service.
- Accepts no input: a reader that sends a byte is disconnected.
- Bounded: tracked services, pending lookups, readers, line size (8 KiB) and
  unsent bytes per reader.
- Only private and link-local addresses leave the helper.
- Never logs names, addresses or properties.
"""

from __future__ import annotations

import asyncio
import ipaddress
import json
import logging
import os
import signal
import socket
import stat
import sys
from typing import Any

SCHEMA = "kombify.lan_discovery.v1"
ADDRESS_SCHEMA = "stackkits.lan_address.v1"
SOCKET_DIR = "/run/kombify-lan-discovery"
SOCKET_PATH = "/run/kombify-lan-discovery/discovery.sock"

# The closed list of browsed service types: kombify, ESPHome/TECHO5 and Wyoming
# voice satellites, smart-home hubs/actuators, and common home displays/players
# that Home Assistant itself matches.
SERVICE_TYPES = (
    "_esphomelib._tcp.local.",
    "_wyoming._tcp.local.",
    "_hue._tcp.local.",
    "_shelly._tcp.local.",
    "_sonos._tcp.local.",
    "_googlecast._tcp.local.",
    "_matterc._udp.local.",
    "_androidtvremote2._tcp.local.",
    "_airplay._tcp.local.",
    "_samsungmsf._tcp.local.",
    "_amzn-wplay._tcp.local.",
    "_kiosk-satellite._tcp.local.",
)

ALLOWED_NETWORKS = tuple(
    ipaddress.ip_network(value)
    for value in (
        "10.0.0.0/8",
        "172.16.0.0/12",
        "192.168.0.0/16",
        "169.254.0.0/16",
        "fc00::/7",
        "fe80::/10",
    )
)

# Where a device of the home reaches this host.
HOME_NETWORKS = ALLOWED_NETWORKS[:3]

MAX_LINE_BYTES = 8192
MAX_SERVICES = 256
MAX_PENDING_LOOKUPS = 64
MAX_READERS = 4
MAX_ADDRESSES = 8
MAX_PROPERTIES = 32
MAX_INTERFACES = 128
MAX_UNSENT_BYTES = 4 * 1024 * 1024
RESOLVE_TIMEOUT_MS = 3000
SOCKET_DIR_WAIT_SECONDS = 1.0
ADDRESS_CHECK_SECONDS = 10.0


def log_event(event: str) -> None:
    """Emit one static status line."""
    sys.stderr.write(f"lan-discovery: {event}\n")
    sys.stderr.flush()


def allowed_addresses(values: list[str]) -> list[str]:
    result: list[str] = []
    for value in values:
        try:
            address = ipaddress.ip_address(value.split("%", 1)[0])
        except ValueError:
            continue
        if any(address in network for network in ALLOWED_NETWORKS) and str(address) not in result:
            result.append(str(address))
    return result[:MAX_ADDRESSES]


def host_address(interfaces: list[Any]) -> dict[str, Any]:
    """Return the host's private IPv4 interfaces and the address it uses toward the home network."""
    own = [value for value in interfaces if any(value.ip in network for network in HOME_NETWORKS)][:MAX_INTERFACES]
    address = ""
    with socket.socket(socket.AF_INET, socket.SOCK_DGRAM) as probe:
        try:
            # Asks the routing table only: connecting a UDP socket sends nothing.
            probe.connect(("192.0.2.1", 9))
            address = probe.getsockname()[0]
        except OSError:
            pass
    if not any(address == str(value.ip) for value in own):
        address = ""
    return {"schema": ADDRESS_SCHEMA, "address": address, "interfaces": [str(value) for value in own]}


def text_properties(raw: dict[Any, Any]) -> dict[str, str]:
    result: dict[str, str] = {}
    for key, value in raw.items():
        if len(result) >= MAX_PROPERTIES:
            break
        try:
            name = key.decode("utf-8") if isinstance(key, bytes) else str(key)
            if value is None:
                text = ""
            else:
                text = value.decode("utf-8") if isinstance(value, bytes) else str(value)
        except UnicodeDecodeError:
            continue
        result[name] = text
    return result


def encode_line(record: dict[str, Any]) -> bytes | None:
    """Return the record as one bounded line, or None if it does not fit."""
    line = json.dumps(record, separators=(",", ":"), sort_keys=True).encode("utf-8") + b"\n"
    return line if len(line) <= MAX_LINE_BYTES else None


class Publisher:
    """Holds the current set of findings and the connected readers."""

    def __init__(self) -> None:
        self.host: dict[str, Any] | None = None
        self.records: dict[str, dict[str, Any]] = {}
        self.readers: set[asyncio.StreamWriter] = set()

    def _send(self, writer: asyncio.StreamWriter, line: bytes) -> None:
        if writer.is_closing() or writer.transport.get_write_buffer_size() > MAX_UNSENT_BYTES:
            self.readers.discard(writer)
            writer.transport.abort()
            return
        writer.write(line)

    def _broadcast(self, record: dict[str, Any]) -> None:
        line = encode_line(record)
        if line is None:
            return
        for writer in list(self.readers):
            self._send(writer, line)

    def found(self, record: dict[str, Any]) -> None:
        name = record["name"]
        if encode_line(record) is None:
            self.lost(name)
            return
        if self.records.get(name) == record:
            return
        if name not in self.records and len(self.records) >= MAX_SERVICES:
            return
        self.records[name] = record
        self._broadcast(record)

    def lost(self, name: str) -> None:
        record = self.records.pop(name, None)
        if record is not None:
            self._broadcast({**record, "event": "lost"})

    def reachable_at(self, host: dict[str, Any]) -> None:
        """Tell the readers when the host has a new address."""
        if host != self.host:
            self.host = host
            self._broadcast(host)

    async def serve(self, reader: asyncio.StreamReader, writer: asyncio.StreamWriter) -> None:
        if len(self.readers) >= MAX_READERS:
            writer.transport.abort()
            return
        # Current set first, then changes: both happen without yielding.
        self.readers.add(writer)
        for record in [self.host, *self.records.values()]:
            line = encode_line(record) if record is not None else None
            if line is not None:
                self._send(writer, line)
        try:
            # The socket is one way. End of stream or any byte ends it.
            await reader.read(1)
        except OSError:
            pass
        finally:
            self.readers.discard(writer)
            writer.close()


class Browser:
    """Turns mDNS browser callbacks into publisher updates."""

    def __init__(self, zeroconf: Any, service_info: Any, publisher: Publisher) -> None:
        self.zeroconf = zeroconf
        self.service_info = service_info
        self.publisher = publisher
        self.pending: dict[str, asyncio.Task[None]] = {}

    def on_change(self, zeroconf: Any, service_type: str, name: str, state_change: Any) -> None:
        if service_type not in SERVICE_TYPES:
            return
        previous = self.pending.pop(name, None)
        if previous is not None:
            previous.cancel()
        if state_change.name == "Removed":
            self.publisher.lost(name)
            return
        if len(self.pending) >= MAX_PENDING_LOOKUPS:
            return
        task = asyncio.ensure_future(self._resolve(service_type, name))
        self.pending[name] = task

        def done(finished: asyncio.Task[None]) -> None:
            if self.pending.get(name) is finished:
                del self.pending[name]
            if not finished.cancelled() and finished.exception() is not None:
                log_event("resolve_failed")

        task.add_done_callback(done)

    async def _resolve(self, service_type: str, name: str) -> None:
        info = self.service_info(service_type, name)
        if not await info.async_request(self.zeroconf, RESOLVE_TIMEOUT_MS):
            return
        addresses = allowed_addresses(info.parsed_scoped_addresses())
        if not addresses or not info.port:
            self.publisher.lost(name)
            return
        self.publisher.found(
            {
                "schema": SCHEMA,
                "event": "found",
                "type": service_type,
                "name": name,
                "hostname": info.server or "",
                "addresses": addresses,
                "port": info.port,
                "properties": text_properties(info.properties or {}),
            }
        )


async def wait_for_socket_dir(stop: asyncio.Event) -> bool:
    """Wait until Home Assistant's start script has handed over the volume."""
    while not stop.is_set():
        try:
            state = os.lstat(SOCKET_DIR)
        except OSError:
            state = None
        if state is not None and stat.S_ISDIR(state.st_mode) and os.access(SOCKET_DIR, os.W_OK | os.X_OK):
            return True
        try:
            await asyncio.wait_for(stop.wait(), SOCKET_DIR_WAIT_SECONDS)
        except asyncio.TimeoutError:
            pass
    return False


def remove_socket() -> None:
    try:
        if stat.S_ISSOCK(os.lstat(SOCKET_PATH).st_mode):
            os.unlink(SOCKET_PATH)
    except FileNotFoundError:
        pass


async def watch_host(publisher: Publisher, ifaddr: Any) -> None:
    """Follow the host's addresses: the router of a home may hand out another one at any time."""
    while True:
        try:
            publisher.reachable_at(
                host_address(
                    [
                        ipaddress.ip_interface(f"{ip.ip}/{ip.network_prefix}")
                        for adapter in ifaddr.get_adapters()
                        for ip in adapter.ips
                        if ip.is_IPv4
                    ]
                )
            )
        except OSError:
            log_event("address_unknown")
        await asyncio.sleep(ADDRESS_CHECK_SECONDS)


async def run() -> None:
    import ifaddr
    from zeroconf import IPVersion
    from zeroconf.asyncio import AsyncServiceBrowser, AsyncServiceInfo, AsyncZeroconf

    # The library's own messages can carry addresses.
    logging.getLogger("zeroconf").setLevel(logging.CRITICAL)

    stop = asyncio.Event()
    loop = asyncio.get_running_loop()
    for number in (signal.SIGINT, signal.SIGTERM):
        loop.add_signal_handler(number, stop.set)
    if not await wait_for_socket_dir(stop):
        return

    try:
        zeroconf = AsyncZeroconf(ip_version=IPVersion.All)
    except OSError:
        log_event("ipv4_only")
        zeroconf = AsyncZeroconf(ip_version=IPVersion.V4Only)

    publisher = Publisher()
    browser_state = Browser(zeroconf.zeroconf, AsyncServiceInfo, publisher)
    remove_socket()
    os.umask(0o177)
    server = await asyncio.start_unix_server(publisher.serve, path=SOCKET_PATH)
    browser = AsyncServiceBrowser(zeroconf.zeroconf, list(SERVICE_TYPES), handlers=[browser_state.on_change])
    addresses = asyncio.ensure_future(watch_host(publisher, ifaddr))
    log_event("started")
    try:
        await stop.wait()
    finally:
        addresses.cancel()
        server.close()
        for writer in list(publisher.readers):
            writer.transport.abort()
        for task in list(browser_state.pending.values()):
            task.cancel()
        await browser.async_cancel()
        await zeroconf.async_close()
        remove_socket()
        log_event("stopped")


if __name__ == "__main__":
    asyncio.run(run())
