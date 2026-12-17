#!/usr/local/bin/python3
"""Governed HomeKit Bridge LAN runtime helper for StackKits Home Assistant.

Two fixed subcommands, run via:
  /usr/local/bin/python3 -I -B -u <script> observe
  /usr/local/bin/python3 -I -B -u <script> announce

Design invariants:
- Fixed private socket directory /run/stackkit-homekit (1000:1000, mode 0700).
- No configurable paths, ports, or destinations.
- Proxies a single Home Assistant HomeKit Bridge on TCP port 21064 only.
- observe: runs inside Home Assistant (S6), drops root to 1000:1000 if started
  as root, discovers only HA's own _hap._tcp.local. bridge matching a local
  assigned IPv4 and loopback TCP 127.0.0.1:21064, validates the exact 9-key
  HAP TXT record, relays validated descriptors over control.sock, and relays
  opaque TCP streams from proxy.sock to 127.0.0.1:21064 only.
- announce: runs unprivileged as 1000:1000 with a read-only rootfs and only
  HOMEKIT_LAN_IP set to one explicit RFC1918 IPv4 assigned to a local
  interface. Re-validates every control frame, advertises IPv4-only mDNS on
  that interface only (without exposing HA's internal UUID), binds TCP
  HOMEKIT_LAN_IP:21064 only for RFC1918 peers on that interface's subnet, and
  forwards opaque TCP through proxy.sock with conservative limits and cleanup.
- Never logs device IDs, pairing codes, setup hashes, TXT values, or IPs.
"""

from __future__ import annotations

import asyncio
import ipaddress
import json
import os
import re
import signal
import socket
import stat
import struct
import sys
from typing import Any

SERVICE_TYPE = "_hap._tcp.local."
HAP_PORT = 21064
LOOPBACK_HOST = "127.0.0.1"

SOCKET_DIR = "/run/stackkit-homekit"
CONTROL_SOCK = "/run/stackkit-homekit/control.sock"
PROXY_SOCK = "/run/stackkit-homekit/proxy.sock"

EXPECTED_UID = 1000
EXPECTED_GID = 1000

MAX_FRAME_BYTES = 512
FRAME_HEADER_STRUCT = struct.Struct("!H")
UCRED_STRUCT = struct.Struct("3i")

MAX_CONCURRENT_PROXIES = 16
TCP_BACKLOG = 16
TCP_CONNECT_TIMEOUT = 3.0
UNIX_CONNECT_TIMEOUT = 2.0
CONTROL_WRITE_TIMEOUT = 2.0
HALF_CLOSE_DRAIN_TIMEOUT = 5.0
PROBE_TIMEOUT = 1.5
LIVENESS_INTERVAL = 3.0
MDNS_RESOLVE_TIMEOUT_MS = 2000
RECONNECT_MIN_DELAY = 0.5
RECONNECT_MAX_DELAY = 2.0
PROXY_CHUNK_BYTES = 65536

RFC1918_NETWORKS = (
    ipaddress.IPv4Network("10.0.0.0/8"),
    ipaddress.IPv4Network("172.16.0.0/12"),
    ipaddress.IPv4Network("192.168.0.0/16"),
)

REQUIRED_TXT_KEYS = frozenset({"c#", "ci", "ff", "id", "md", "pv", "s#", "sf", "sh"})
RE_INSTANCE_NAME = re.compile(r"^HASS Bridge ([0-9A-F]{6})$")
RE_FULL_SERVICE_NAME = re.compile(r"^HASS Bridge [0-9A-F]{6}\._hap\._tcp\.local\.$")
RE_CONFIG_NUM = re.compile(r"^[1-9][0-9]{0,9}$")
RE_MAC_ID = re.compile(r"^[0-9A-F]{2}(:[0-9A-F]{2}){5}$")
RE_SETUP_HASH = re.compile(r"^[A-Za-z0-9+/]{6}==$")


def log_event(role: str, event: str) -> None:
    """Emit static non-secret status line (never IDs, codes, TXT, or IPs)."""
    sys.stderr.write(f"homekit-{role}: {event}\n")
    sys.stderr.flush()


def is_rfc1918_ipv4(ip: ipaddress.IPv4Address) -> bool:
    return any(ip in net for net in RFC1918_NETWORKS)


def parse_rfc1918_literal(raw: str) -> ipaddress.IPv4Address:
    """Validate an explicit canonical RFC1918 IPv4 literal."""
    if not isinstance(raw, str) or not raw:
        raise ValueError("missing_lan_ip")
    try:
        ip = ipaddress.IPv4Address(raw)
    except ValueError as exc:
        raise ValueError("invalid_lan_ip") from exc
    if str(ip) != raw:
        raise ValueError("noncanonical_lan_ip")
    if not is_rfc1918_ipv4(ip):
        raise ValueError("non_rfc1918_lan_ip")
    return ip


def is_allowed_lan_peer(
    peer_ip_str: str,
    lan_network: ipaddress.IPv4Network,
) -> bool:
    """Allow only RFC1918 IPv4 peers on the selected interface's subnet."""
    try:
        ip = ipaddress.IPv4Address(peer_ip_str)
    except ValueError:
        return False
    if str(ip) != peer_ip_str:
        return False
    if not is_rfc1918_ipv4(ip):
        return False
    if ip not in lan_network:
        return False
    if ip == lan_network.network_address or ip == lan_network.broadcast_address:
        return False
    return True


def _strict_json_object_pairs(pairs: list[tuple[str, Any]]) -> dict[str, Any]:
    out: dict[str, Any] = {}
    for key, val in pairs:
        if key in out:
            raise ValueError("duplicate_json_key")
        out[key] = val
    return out


def validate_descriptor(name: Any, txt: Any) -> dict[str, Any]:
    """Validate HASS Bridge instance name and exact 9-key HAP TXT dictionary."""
    if not isinstance(name, str):
        raise ValueError("invalid_name_type")
    match = RE_INSTANCE_NAME.match(name)
    if match is None:
        raise ValueError("invalid_name_format")
    short_hex = match.group(1)

    if not isinstance(txt, dict):
        raise ValueError("invalid_txt_type")
    if frozenset(txt.keys()) != REQUIRED_TXT_KEYS:
        raise ValueError("invalid_txt_keys")

    clean_txt: dict[str, str] = {}
    for key in sorted(REQUIRED_TXT_KEYS):
        val = txt[key]
        if not isinstance(val, str):
            raise ValueError("invalid_txt_value_type")
        if not val.isascii():
            raise ValueError("non_ascii_txt_value")
        clean_txt[key] = val

    c_num = clean_txt["c#"]
    if not RE_CONFIG_NUM.match(c_num) or int(c_num) > 4294967295:
        raise ValueError("invalid_c_num")
    if clean_txt["ci"] != "2":
        raise ValueError("invalid_ci")
    if clean_txt["ff"] != "0":
        raise ValueError("invalid_ff")
    device_id = clean_txt["id"]
    if not RE_MAC_ID.match(device_id):
        raise ValueError("invalid_id")
    if device_id[-8:].replace(":", "") != short_hex:
        raise ValueError("id_name_mismatch")
    if clean_txt["md"] != "HASS Bridge":
        raise ValueError("invalid_md")
    if clean_txt["pv"] not in ("1.0", "1.1"):
        raise ValueError("invalid_pv")
    if clean_txt["s#"] != "1":
        raise ValueError("invalid_s_num")
    if clean_txt["sf"] not in ("0", "1"):
        raise ValueError("invalid_sf")
    if not RE_SETUP_HASH.match(clean_txt["sh"]):
        raise ValueError("invalid_sh")

    return {"name": name, "txt": clean_txt}


def validate_control_frame(payload: bytes) -> dict[str, Any]:
    """Parse and strictly validate a short control frame from control.sock."""
    if not payload or len(payload) > MAX_FRAME_BYTES:
        raise ValueError("invalid_frame_size")
    try:
        text = payload.decode("utf-8")
    except UnicodeDecodeError as exc:
        raise ValueError("invalid_utf8") from exc
    try:
        obj = json.loads(text, object_pairs_hook=_strict_json_object_pairs)
    except (json.JSONDecodeError, ValueError) as exc:
        raise ValueError("invalid_json") from exc
    if not isinstance(obj, dict):
        raise ValueError("invalid_frame_object")

    op = obj.get("op")
    if op == "absent":
        if frozenset(obj.keys()) != frozenset({"op"}):
            raise ValueError("unexpected_absent_keys")
        return {"op": "absent"}
    if op == "present":
        if frozenset(obj.keys()) != frozenset({"op", "name", "txt"}):
            raise ValueError("unexpected_present_keys")
        desc = validate_descriptor(obj["name"], obj["txt"])
        return {"op": "present", "name": desc["name"], "txt": desc["txt"]}
    raise ValueError("invalid_op")


def encode_control_frame(frame: dict[str, Any]) -> bytes:
    """Validate and encode a control frame with a 2-byte big-endian length prefix."""
    raw = json.dumps(frame, separators=(",", ":"), sort_keys=True, ensure_ascii=True).encode("ascii")
    validate_control_frame(raw)
    return FRAME_HEADER_STRUCT.pack(len(raw)) + raw


async def read_control_frame(reader: asyncio.StreamReader) -> dict[str, Any] | None:
    """Read one length-prefixed frame; return None on clean EOF, raise ValueError on invalid."""
    try:
        header = await reader.readexactly(FRAME_HEADER_STRUCT.size)
    except asyncio.IncompleteReadError as exc:
        if not exc.partial:
            return None
        raise ValueError("truncated_header") from exc
    (length,) = FRAME_HEADER_STRUCT.unpack(header)
    if length == 0 or length > MAX_FRAME_BYTES:
        raise ValueError("frame_length_out_of_bounds")
    try:
        payload = await reader.readexactly(length)
    except asyncio.IncompleteReadError as exc:
        raise ValueError("truncated_payload") from exc
    return validate_control_frame(payload)


def extract_descriptor_from_properties(
    full_name: str,
    raw_properties: dict[bytes, bytes | None] | None,
) -> dict[str, Any]:
    """Convert raw mDNS TXT bytes into a validated descriptor."""
    if not isinstance(full_name, str) or not RE_FULL_SERVICE_NAME.match(full_name):
        raise ValueError("invalid_service_name")
    instance = full_name[: -(len(SERVICE_TYPE) + 1)]
    if not isinstance(raw_properties, dict):
        raise ValueError("missing_properties")

    txt: dict[str, str] = {}
    for raw_k, raw_v in raw_properties.items():
        if not isinstance(raw_k, bytes) or not isinstance(raw_v, bytes):
            raise ValueError("invalid_property_bytes")
        try:
            k = raw_k.decode("ascii")
            v = raw_v.decode("ascii")
        except UnicodeDecodeError as exc:
            raise ValueError("non_ascii_property") from exc
        if k in txt:
            raise ValueError("duplicate_property_key")
        txt[k] = v
    return validate_descriptor(instance, txt)


def _check_socket_dir_strict(path: str) -> None:
    st = os.lstat(path)
    if stat.S_ISLNK(st.st_mode) or not stat.S_ISDIR(st.st_mode):
        raise RuntimeError("socket_dir_not_directory")
    if st.st_uid != EXPECTED_UID or st.st_gid != EXPECTED_GID:
        raise RuntimeError("socket_dir_bad_owner")
    if stat.S_IMODE(st.st_mode) != 0o700:
        raise RuntimeError("socket_dir_bad_mode")


def _prepare_observer_privileges_and_dir() -> None:
    st = os.lstat(SOCKET_DIR)
    if stat.S_ISLNK(st.st_mode) or not stat.S_ISDIR(st.st_mode):
        raise RuntimeError("socket_dir_not_directory")

    euid = os.geteuid()
    if euid == 0:
        os.chown(SOCKET_DIR, EXPECTED_UID, EXPECTED_GID)
        os.chmod(SOCKET_DIR, 0o700)
        os.setgroups([])
        os.setgid(EXPECTED_GID)
        os.setuid(EXPECTED_UID)
    elif euid != EXPECTED_UID:
        raise RuntimeError("unexpected_observer_uid")

    if (
        os.getuid() != EXPECTED_UID
        or os.geteuid() != EXPECTED_UID
        or os.getgid() != EXPECTED_GID
        or os.getegid() != EXPECTED_GID
    ):
        raise RuntimeError("privilege_drop_failed")

    _check_socket_dir_strict(SOCKET_DIR)
    os.umask(0o177)


def _verify_announcer_privileges_and_dir() -> None:
    if (
        os.getuid() != EXPECTED_UID
        or os.geteuid() != EXPECTED_UID
        or os.getgid() != EXPECTED_GID
        or os.getegid() != EXPECTED_GID
    ):
        raise RuntimeError("announcer_must_be_uid_1000")
    _check_socket_dir_strict(SOCKET_DIR)
    os.umask(0o177)


def _safe_unlink_socket(path: str) -> None:
    try:
        st = os.lstat(path)
    except FileNotFoundError:
        return
    if stat.S_ISLNK(st.st_mode) or not stat.S_ISSOCK(st.st_mode):
        raise RuntimeError("refuse_non_socket_path")
    if st.st_uid != EXPECTED_UID or st.st_gid != EXPECTED_GID:
        raise RuntimeError("refuse_foreign_socket_owner")
    os.unlink(path)


def _verify_unix_socket_path(path: str) -> None:
    st = os.lstat(path)
    if stat.S_ISLNK(st.st_mode) or not stat.S_ISSOCK(st.st_mode):
        raise RuntimeError("target_not_socket")
    if st.st_uid != EXPECTED_UID or st.st_gid != EXPECTED_GID:
        raise RuntimeError("target_socket_bad_owner")
    if stat.S_IMODE(st.st_mode) & 0o077:
        raise RuntimeError("target_socket_bad_mode")


def _verify_peercred(writer: asyncio.StreamWriter) -> bool:
    sock = writer.get_extra_info("socket")
    if sock is None:
        return False
    so_peercred = getattr(socket, "SO_PEERCRED", None)
    if so_peercred is None:
        return False
    try:
        raw = sock.getsockopt(socket.SOL_SOCKET, so_peercred, UCRED_STRUCT.size)
        _pid, uid, gid = UCRED_STRUCT.unpack(raw)
    except OSError:
        return False
    return uid == EXPECTED_UID and gid == EXPECTED_GID


def _configure_tcp_socket(writer: asyncio.StreamWriter) -> None:
    sock = writer.get_extra_info("socket")
    if sock is None:
        return
    try:
        sock.setsockopt(socket.IPPROTO_TCP, socket.TCP_NODELAY, 1)
    except OSError:
        pass
    try:
        sock.setsockopt(socket.SOL_SOCKET, socket.SO_KEEPALIVE, 1)
        if hasattr(socket, "TCP_KEEPIDLE"):
            sock.setsockopt(socket.IPPROTO_TCP, socket.TCP_KEEPIDLE, 60)
        if hasattr(socket, "TCP_KEEPINTVL"):
            sock.setsockopt(socket.IPPROTO_TCP, socket.TCP_KEEPINTVL, 15)
        if hasattr(socket, "TCP_KEEPCNT"):
            sock.setsockopt(socket.IPPROTO_TCP, socket.TCP_KEEPCNT, 4)
    except OSError:
        pass


async def _close_writer(writer: asyncio.StreamWriter | None) -> None:
    if writer is None:
        return
    try:
        writer.close()
        await asyncio.wait_for(writer.wait_closed(), timeout=1.0)
    except (OSError, asyncio.TimeoutError, asyncio.CancelledError):
        pass


async def _relay_bidirectional(
    reader_a: asyncio.StreamReader,
    writer_a: asyncio.StreamWriter,
    reader_b: asyncio.StreamReader,
    writer_b: asyncio.StreamWriter,
) -> None:
    """Relay opaque bytes in both directions with half-close and abort cleanup."""

    async def _pump(src: asyncio.StreamReader, dst: asyncio.StreamWriter) -> bool:
        aborted = False
        try:
            while True:
                data = await src.read(PROXY_CHUNK_BYTES)
                if not data:
                    break
                dst.write(data)
                await dst.drain()
        except OSError:
            aborted = True
        finally:
            if not aborted and dst.can_write_eof():
                try:
                    dst.write_eof()
                except OSError:
                    pass
        return aborted

    task_ab = asyncio.create_task(_pump(reader_a, writer_b))
    task_ba = asyncio.create_task(_pump(reader_b, writer_a))
    try:
        done, pending = await asyncio.wait(
            {task_ab, task_ba},
            return_when=asyncio.FIRST_COMPLETED,
        )
        aborted = False
        for t in done:
            if t.cancelled() or t.exception() is not None or t.result():
                aborted = True
        if pending:
            if aborted:
                for p in pending:
                    p.cancel()
                await asyncio.gather(*pending, return_exceptions=True)
            else:
                try:
                    await asyncio.wait_for(
                        asyncio.gather(*pending, return_exceptions=True),
                        timeout=HALF_CLOSE_DRAIN_TIMEOUT,
                    )
                except asyncio.TimeoutError:
                    for p in pending:
                        p.cancel()
                    await asyncio.gather(*pending, return_exceptions=True)
    finally:
        for t in (task_ab, task_ba):
            if not t.done():
                t.cancel()
        await asyncio.gather(task_ab, task_ba, return_exceptions=True)
        await asyncio.gather(_close_writer(writer_a), _close_writer(writer_b))


def _local_non_loopback_ipv4s() -> set[str]:
    import ifaddr

    addrs: set[str] = set()
    for adapter in ifaddr.get_adapters():
        for ip_info in adapter.ips:
            if not isinstance(ip_info.ip, str):
                continue
            try:
                ip = ipaddress.IPv4Address(ip_info.ip)
            except ValueError:
                continue
            if ip.is_loopback or ip.is_unspecified or ip.is_link_local or ip.is_multicast:
                continue
            addrs.add(str(ip))
    return addrs


def _resolve_selected_lan_network(lan_ip: ipaddress.IPv4Address) -> ipaddress.IPv4Network:
    import ifaddr

    target = str(lan_ip)
    for adapter in ifaddr.get_adapters():
        for ip_info in adapter.ips:
            if not isinstance(ip_info.ip, str) or ip_info.ip != target:
                continue
            prefix = int(ip_info.network_prefix)
            if prefix < 8 or prefix > 30:
                raise RuntimeError("lan_prefix_out_of_bounds")
            return ipaddress.IPv4Network(f"{target}/{prefix}", strict=False)
    raise RuntimeError("lan_ip_not_assigned_locally")


async def _probe_loopback_hap(attempts: int = 1) -> bool:
    for idx in range(max(1, attempts)):
        writer: asyncio.StreamWriter | None = None
        try:
            _reader, writer = await asyncio.wait_for(
                asyncio.open_connection(LOOPBACK_HOST, HAP_PORT, family=socket.AF_INET),
                timeout=PROBE_TIMEOUT,
            )
            return True
        except (OSError, asyncio.TimeoutError):
            if idx + 1 < attempts:
                await asyncio.sleep(0.2)
        finally:
            await _close_writer(writer)
    return False


class HomeKitObserver:
    """Discovers HA's own _hap._tcp.local. bridge and bridges control + TCP over Unix sockets."""

    def __init__(self) -> None:
        self.stop_event = asyncio.Event()
        self.active_full_name: str | None = None
        self.active_descriptor: dict[str, Any] | None = None
        self.control_writer: asyncio.StreamWriter | None = None
        self.proxy_tasks: set[asyncio.Task[None]] = set()
        self.event_queue: asyncio.Queue[tuple[str, str]] = asyncio.Queue(maxsize=64)
        self._need_mdns_reset = False

    def _current_frame_bytes(self) -> bytes:
        if self.active_descriptor is None:
            return encode_control_frame({"op": "absent"})
        return encode_control_frame(
            {
                "op": "present",
                "name": self.active_descriptor["name"],
                "txt": self.active_descriptor["txt"],
            }
        )

    async def _push_current_state(self) -> None:
        writer = self.control_writer
        if writer is None:
            return
        try:
            writer.write(self._current_frame_bytes())
            await asyncio.wait_for(writer.drain(), timeout=CONTROL_WRITE_TIMEOUT)
        except (OSError, asyncio.TimeoutError, ValueError):
            if self.control_writer is writer:
                self.control_writer = None
            await _close_writer(writer)

    async def _cancel_all_proxies(self) -> None:
        tasks = list(self.proxy_tasks)
        for task in tasks:
            task.cancel()
        if tasks:
            await asyncio.gather(*tasks, return_exceptions=True)

    async def _withdraw(self, reason: str) -> None:
        if self.active_descriptor is None and self.active_full_name is None:
            return
        self.active_descriptor = None
        self.active_full_name = None
        log_event("observe", f"service_withdrawn:{reason}")
        await self._cancel_all_proxies()
        await self._push_current_state()

    async def _set_active(self, full_name: str, descriptor: dict[str, Any]) -> None:
        previous = self.active_descriptor
        name_changed = self.active_full_name is not None and self.active_full_name != full_name
        self.active_full_name = full_name
        self.active_descriptor = descriptor
        if previous == descriptor:
            return
        if name_changed:
            await self._cancel_all_proxies()
        event_kind = "service_published" if previous is None else "service_updated"
        log_event("observe", event_kind)
        await self._push_current_state()

    async def _inspect_service(self, aiozc: Any, full_name: str, force_query: bool) -> None:
        from zeroconf import IPVersion
        from zeroconf.asyncio import AsyncServiceInfo

        if not RE_FULL_SERVICE_NAME.match(full_name):
            return

        info = AsyncServiceInfo(SERVICE_TYPE, full_name)
        loaded = info.load_from_cache(aiozc.zeroconf)
        if force_query or not loaded or not info.properties or not info.port:
            requested = await info.async_request(aiozc.zeroconf, timeout=MDNS_RESOLVE_TIMEOUT_MS)
            if not requested and not loaded:
                if self.active_full_name == full_name:
                    await self._withdraw("resolve_failed")
                return

        if info.port != HAP_PORT:
            if self.active_full_name == full_name:
                await self._withdraw("port_mismatch")
            return

        local_v4s = _local_non_loopback_ipv4s()
        v4_addrs = info.parsed_addresses(IPVersion.V4Only)
        if not v4_addrs or not local_v4s or not all(addr in local_v4s for addr in v4_addrs):
            if self.active_full_name == full_name:
                await self._withdraw("address_mismatch")
            return

        try:
            descriptor = extract_descriptor_from_properties(full_name, info.properties)
        except ValueError:
            if self.active_full_name == full_name:
                await self._withdraw("descriptor_invalid")
            return

        if not await _probe_loopback_hap(attempts=2 if force_query else 1):
            if self.active_full_name == full_name:
                self._need_mdns_reset = True
                await self._withdraw("loopback_probe_failed")
            return

        await self._set_active(full_name, descriptor)

    def _enqueue_browser_event(
        self,
        zeroconf: Any,
        service_type: str,
        name: str,
        state_change: Any,
    ) -> None:
        if service_type != SERVICE_TYPE or not RE_FULL_SERVICE_NAME.match(name):
            return
        try:
            self.event_queue.put_nowait((state_change.name, name))
        except asyncio.QueueFull:
            try:
                self.event_queue.get_nowait()
                self.event_queue.put_nowait((state_change.name, name))
            except (asyncio.QueueEmpty, asyncio.QueueFull):
                pass

    async def _handle_control_client(
        self,
        reader: asyncio.StreamReader,
        writer: asyncio.StreamWriter,
    ) -> None:
        if not _verify_peercred(writer):
            log_event("observe", "control_peer_rejected")
            await _close_writer(writer)
            return
        old = self.control_writer
        self.control_writer = writer
        if old is not None and old is not writer:
            await _close_writer(old)
        log_event("observe", "control_connected")
        await self._push_current_state()
        try:
            while not self.stop_event.is_set():
                chunk = await reader.read(64)
                if not chunk:
                    break
                # Control channel is strictly observe -> announce; unexpected client bytes close it.
                log_event("observe", "control_unexpected_input")
                break
        except (OSError, asyncio.CancelledError):
            pass
        finally:
            if self.control_writer is writer:
                self.control_writer = None
            await _close_writer(writer)
            log_event("observe", "control_disconnected")

    async def _handle_proxy_client(
        self,
        client_reader: asyncio.StreamReader,
        client_writer: asyncio.StreamWriter,
    ) -> None:
        if not _verify_peercred(client_writer):
            log_event("observe", "proxy_peer_rejected")
            await _close_writer(client_writer)
            return
        if self.active_descriptor is None:
            await _close_writer(client_writer)
            return
        if len(self.proxy_tasks) >= MAX_CONCURRENT_PROXIES:
            log_event("observe", "proxy_limit_reached")
            await _close_writer(client_writer)
            return

        task = asyncio.current_task()
        if task is not None:
            self.proxy_tasks.add(task)
        upstream_writer: asyncio.StreamWriter | None = None
        try:
            upstream_reader, upstream_writer = await asyncio.wait_for(
                asyncio.open_connection(LOOPBACK_HOST, HAP_PORT, family=socket.AF_INET),
                timeout=TCP_CONNECT_TIMEOUT,
            )
            _configure_tcp_socket(upstream_writer)
            await _relay_bidirectional(client_reader, client_writer, upstream_reader, upstream_writer)
        except (OSError, asyncio.TimeoutError, asyncio.CancelledError):
            await asyncio.gather(_close_writer(upstream_writer), _close_writer(client_writer))
        finally:
            if task is not None:
                self.proxy_tasks.discard(task)

    async def _event_loop(self) -> None:
        from zeroconf import IPVersion
        from zeroconf.asyncio import AsyncServiceBrowser, AsyncZeroconf

        aiozc: Any = None
        browser: Any = None

        async def _open_mdns() -> None:
            nonlocal aiozc, browser
            aiozc = AsyncZeroconf(ip_version=IPVersion.V4Only)
            browser = AsyncServiceBrowser(
                aiozc.zeroconf,
                SERVICE_TYPE,
                handlers=[self._enqueue_browser_event],
            )

        async def _close_mdns() -> None:
            nonlocal aiozc, browser
            if browser is not None:
                try:
                    await browser.async_cancel()
                except Exception:
                    pass
                browser = None
            if aiozc is not None:
                try:
                    await aiozc.async_close()
                except Exception:
                    pass
                aiozc = None

        await _open_mdns()
        try:
            while not self.stop_event.is_set():
                if self._need_mdns_reset:
                    self._need_mdns_reset = False
                    while not self.event_queue.empty():
                        try:
                            self.event_queue.get_nowait()
                        except asyncio.QueueEmpty:
                            break
                    await _close_mdns()
                    await _open_mdns()
                    log_event("observe", "mdns_cache_reset")

                try:
                    action, full_name = await asyncio.wait_for(
                        self.event_queue.get(),
                        timeout=LIVENESS_INTERVAL,
                    )
                except asyncio.TimeoutError:
                    if self.active_full_name is not None:
                        await self._inspect_service(aiozc, self.active_full_name, force_query=False)
                    continue

                if action == "Removed":
                    if self.active_full_name == full_name:
                        await self._withdraw("mdns_removed")
                elif action == "Added":
                    await self._inspect_service(aiozc, full_name, force_query=True)
                elif action == "Updated":
                    await self._inspect_service(aiozc, full_name, force_query=False)
        finally:
            await _close_mdns()

    async def run(self) -> int:
        _prepare_observer_privileges_and_dir()
        _safe_unlink_socket(CONTROL_SOCK)
        _safe_unlink_socket(PROXY_SOCK)

        loop = asyncio.get_running_loop()
        for sig in (signal.SIGINT, signal.SIGTERM):
            try:
                loop.add_signal_handler(sig, self.stop_event.set)
            except NotImplementedError:
                pass

        control_server = await asyncio.start_unix_server(
            self._handle_control_client,
            path=CONTROL_SOCK,
            backlog=4,
        )
        os.chmod(CONTROL_SOCK, 0o600)

        proxy_server = await asyncio.start_unix_server(
            self._handle_proxy_client,
            path=PROXY_SOCK,
            backlog=TCP_BACKLOG,
        )
        os.chmod(PROXY_SOCK, 0o600)

        worker = asyncio.create_task(self._event_loop())
        log_event("observe", "ready")

        try:
            await self.stop_event.wait()
        finally:
            worker.cancel()
            await asyncio.gather(worker, return_exceptions=True)
            await self._withdraw("shutdown")
            await _close_writer(self.control_writer)
            self.control_writer = None
            control_server.close()
            proxy_server.close()
            await asyncio.gather(
                control_server.wait_closed(),
                proxy_server.wait_closed(),
                return_exceptions=True,
            )
            for sock_path in (CONTROL_SOCK, PROXY_SOCK):
                try:
                    _safe_unlink_socket(sock_path)
                except (OSError, RuntimeError):
                    pass
            log_event("observe", "stopped")
        return 0


class HomeKitAnnouncer:
    """Announces validated HASS Bridge on one RFC1918 LAN IPv4 and proxies port 21064."""

    def __init__(self, lan_ip: ipaddress.IPv4Address, lan_network: ipaddress.IPv4Network) -> None:
        self.lan_ip = lan_ip
        self.lan_network = lan_network
        self.stop_event = asyncio.Event()
        self.active_descriptor: dict[str, Any] | None = None
        self.active_info: Any = None
        self.tcp_server: asyncio.AbstractServer | None = None
        self.proxy_tasks: set[asyncio.Task[None]] = set()
        self.aiozc: Any = None

    def _build_service_info(self, descriptor: dict[str, Any]) -> Any:
        from zeroconf import ServiceInfo

        name = descriptor["name"]
        short_hex = name.rsplit(" ", 1)[1].lower()
        return ServiceInfo(
            type_=SERVICE_TYPE,
            name=f"{name}.{SERVICE_TYPE}",
            server=f"hass-bridge-{short_hex}.local.",
            port=HAP_PORT,
            weight=0,
            priority=0,
            properties=dict(descriptor["txt"]),
            parsed_addresses=[str(self.lan_ip)],
        )

    async def _cancel_all_proxies(self) -> None:
        tasks = list(self.proxy_tasks)
        for task in tasks:
            task.cancel()
        if tasks:
            await asyncio.gather(*tasks, return_exceptions=True)

    async def _stop_tcp_listener(self) -> None:
        server = self.tcp_server
        self.tcp_server = None
        if server is not None:
            server.close()
            try:
                await asyncio.wait_for(server.wait_closed(), timeout=2.0)
            except (OSError, asyncio.TimeoutError):
                pass

    async def _ensure_tcp_listener(self) -> None:
        if self.tcp_server is not None:
            return
        self.tcp_server = await asyncio.start_server(
            self._handle_lan_client,
            host=str(self.lan_ip),
            port=HAP_PORT,
            family=socket.AF_INET,
            reuse_address=True,
            backlog=TCP_BACKLOG,
        )
        log_event("announce", "tcp_listening")

    async def _withdraw(self, reason: str) -> None:
        had_service = self.active_info is not None or self.tcp_server is not None
        self.active_descriptor = None
        await self._stop_tcp_listener()
        await self._cancel_all_proxies()
        info = self.active_info
        self.active_info = None
        if info is not None and self.aiozc is not None:
            try:
                await self.aiozc.async_unregister_service(info)
            except Exception:
                pass
        if had_service:
            log_event("announce", f"withdrawn:{reason}")

    async def _apply_present(self, descriptor: dict[str, Any]) -> None:
        if self.active_descriptor == descriptor and self.active_info is not None:
            return
        new_info = self._build_service_info(descriptor)
        if self.active_info is None:
            await self._ensure_tcp_listener()
            await self.aiozc.async_register_service(new_info, strict=True)
            self.active_info = new_info
            self.active_descriptor = descriptor
            log_event("announce", "announced")
            return

        if self.active_descriptor is not None and self.active_descriptor["name"] == descriptor["name"]:
            await self._ensure_tcp_listener()
            await self.aiozc.async_update_service(new_info)
            self.active_info = new_info
            self.active_descriptor = descriptor
            log_event("announce", "updated")
            return

        # Bridge instance name changed: cleanly replace advertisement and active streams.
        await self._withdraw("name_changed")
        await self._ensure_tcp_listener()
        await self.aiozc.async_register_service(new_info, strict=True)
        self.active_info = new_info
        self.active_descriptor = descriptor
        log_event("announce", "announced")

    async def _handle_lan_client(
        self,
        client_reader: asyncio.StreamReader,
        client_writer: asyncio.StreamWriter,
    ) -> None:
        peername = client_writer.get_extra_info("peername")
        if (
            not isinstance(peername, tuple)
            or len(peername) < 2
            or not isinstance(peername[0], str)
            or not is_allowed_lan_peer(peername[0], self.lan_network)
        ):
            log_event("announce", "peer_rejected")
            await _close_writer(client_writer)
            return

        if self.active_descriptor is None:
            await _close_writer(client_writer)
            return

        if len(self.proxy_tasks) >= MAX_CONCURRENT_PROXIES:
            log_event("announce", "proxy_limit_reached")
            await _close_writer(client_writer)
            return

        task = asyncio.current_task()
        if task is not None:
            self.proxy_tasks.add(task)

        upstream_writer: asyncio.StreamWriter | None = None
        try:
            _verify_unix_socket_path(PROXY_SOCK)
            upstream_reader, upstream_writer = await asyncio.wait_for(
                asyncio.open_unix_connection(PROXY_SOCK),
                timeout=UNIX_CONNECT_TIMEOUT,
            )
            if not _verify_peercred(upstream_writer):
                log_event("announce", "proxy_upstream_rejected")
                await asyncio.gather(_close_writer(upstream_writer), _close_writer(client_writer))
                return
            _configure_tcp_socket(client_writer)
            await _relay_bidirectional(client_reader, client_writer, upstream_reader, upstream_writer)
        except (OSError, RuntimeError, asyncio.TimeoutError, asyncio.CancelledError):
            await asyncio.gather(_close_writer(upstream_writer), _close_writer(client_writer))
        finally:
            if task is not None:
                self.proxy_tasks.discard(task)

    async def _control_client_loop(self) -> None:
        delay = RECONNECT_MIN_DELAY
        while not self.stop_event.is_set():
            writer: asyncio.StreamWriter | None = None
            try:
                _check_socket_dir_strict(SOCKET_DIR)
                _verify_unix_socket_path(CONTROL_SOCK)
                reader, writer = await asyncio.wait_for(
                    asyncio.open_unix_connection(CONTROL_SOCK),
                    timeout=UNIX_CONNECT_TIMEOUT,
                )
                if not _verify_peercred(writer):
                    log_event("announce", "control_upstream_rejected")
                    await _close_writer(writer)
                    writer = None
                    raise RuntimeError("control_peercred_mismatch")

                delay = RECONNECT_MIN_DELAY
                log_event("announce", "control_connected")

                while not self.stop_event.is_set():
                    frame = await read_control_frame(reader)
                    if frame is None:
                        await self._withdraw("control_eof")
                        break
                    if frame["op"] == "absent":
                        await self._withdraw("observer_absent")
                    else:
                        await self._apply_present({"name": frame["name"], "txt": frame["txt"]})
            except ValueError:
                log_event("announce", "invalid_frame")
                await self._withdraw("invalid_frame")
            except (OSError, RuntimeError, asyncio.TimeoutError):
                await self._withdraw("control_disconnected")
            except asyncio.CancelledError:
                await self._withdraw("cancelled")
                raise
            finally:
                await _close_writer(writer)

            if not self.stop_event.is_set():
                try:
                    await asyncio.wait_for(self.stop_event.wait(), timeout=delay)
                except asyncio.TimeoutError:
                    pass
                delay = min(delay * 2.0, RECONNECT_MAX_DELAY)

    async def run(self) -> int:
        from zeroconf import IPVersion
        from zeroconf.asyncio import AsyncZeroconf

        _verify_announcer_privileges_and_dir()

        loop = asyncio.get_running_loop()
        for sig in (signal.SIGINT, signal.SIGTERM):
            try:
                loop.add_signal_handler(sig, self.stop_event.set)
            except NotImplementedError:
                pass

        self.aiozc = AsyncZeroconf(
            interfaces=[str(self.lan_ip)],
            ip_version=IPVersion.V4Only,
        )
        log_event("announce", "ready")

        control_task = asyncio.create_task(self._control_client_loop())
        try:
            await self.stop_event.wait()
        finally:
            control_task.cancel()
            await asyncio.gather(control_task, return_exceptions=True)
            await self._withdraw("shutdown")
            if self.aiozc is not None:
                try:
                    await self.aiozc.async_close()
                except Exception:
                    pass
                self.aiozc = None
            log_event("announce", "stopped")
        return 0


def main(argv: list[str] | None = None) -> int:
    args = sys.argv if argv is None else argv
    if len(args) != 2 or args[1] not in ("observe", "announce"):
        log_event("helper", "invalid_usage")
        return 2

    mode = args[1]
    try:
        if mode == "observe":
            return asyncio.run(HomeKitObserver().run())
        lan_ip = parse_rfc1918_literal(os.environ.get("HOMEKIT_LAN_IP", ""))
        lan_network = _resolve_selected_lan_network(lan_ip)
        return asyncio.run(HomeKitAnnouncer(lan_ip, lan_network).run())
    except ValueError as exc:
        log_event(mode, f"config_rejected:{exc.args[0] if exc.args else 'invalid'}")
        return 2
    except RuntimeError as exc:
        log_event(mode, f"runtime_rejected:{exc.args[0] if exc.args else 'error'}")
        return 1
    except OSError as exc:
        log_event(mode, f"os_error:{exc.errno or 0}")
        return 1


if __name__ == "__main__":
    sys.exit(main())
