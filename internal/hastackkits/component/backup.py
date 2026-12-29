"""A manual Core backup stored and checked on this Home Assistant, before a room change."""

from __future__ import annotations

import asyncio
from contextlib import nullcontext
from dataclasses import dataclass
from datetime import UTC, datetime, timedelta
import gzip
import json
import os
from pathlib import Path, PurePosixPath
import posixpath
import re
import shutil
import stat
import tarfile
from typing import Any

import securetar

from homeassistant.components.backup import async_get_manager
from homeassistant.components.backup.const import EXCLUDE_FROM_BACKUP
from homeassistant.const import __version__ as HA_VERSION
from homeassistant.core import CoreState, HomeAssistant
from homeassistant.helpers.recorder import async_migration_in_progress
from homeassistant.util.hass_dict import HassKey

_LOCAL = "backup.local"
_MARK = "stackkits_home_graph"
_WAIT_SECONDS = 15
_MAX_AGE = timedelta(hours=24)
_RESERVE = 64 * 1024 * 1024


class BackupPending(Exception):
    """No receipt yet. Reconnect with the same request."""


@dataclass(frozen=True)
class _Receipt:
    identifier: str
    path: Path
    stamp: os.stat_result
    created: datetime


@dataclass(frozen=True)
class _Active:
    instance: str
    request: str
    task: asyncio.Task[_Receipt]


_ACTIVE: HassKey[_Active] = HassKey(_MARK)


def _require_fresh(created: datetime) -> None:
    """Use Core's timestamp, never a copied archive's modification time."""
    if created.utcoffset() is None or not timedelta(0) <= datetime.now(UTC) - created <= _MAX_AGE:
        raise ValueError


def _unchanged(before: os.stat_result, after: os.stat_result) -> bool:
    return (
        os.path.samestat(before, after)
        and before.st_size == after.st_size
        and before.st_mtime_ns == after.st_mtime_ns
        and before.st_ctime_ns == after.st_ctime_ns
        and after.st_nlink == 1
        and stat.S_ISREG(after.st_mode)
    )


def _metadata(archive: tarfile.TarFile, member: tarfile.TarInfo) -> dict[str, Any]:
    """Only decode the small backup manifest and installation record."""
    if not member.isfile() or not 0 < member.size <= 64 * 1024:
        raise ValueError
    with archive.extractfile(member) as stream:
        return json.load(stream)


def _required(config: Path) -> set[str]:
    """A fresh install need not have registries yet. External databases have separate custody."""
    required = {"data/configuration.yaml", "data/.storage/core.uuid"}
    for entry in (
        ".storage/core.floor_registry",
        ".storage/core.area_registry",
        ".storage/core.label_registry",
        ".storage/core.device_registry",
        ".storage/core.entity_registry",
        "automations.yaml",
        "home-assistant_v2.db",
        "home-assistant_v2.db-wal",
    ):
        if (config / entry).exists(follow_symlinks=False):
            required.add("data/" + entry)
    return required


def _verify(
    config: Path, path: Path, size: int, backup_id: str, instance: str, request: str, password: str | None
) -> _Receipt:
    """Read the actual archive through Core's restore reader, without extracting anything."""
    if path.parent != config / "backups" or path.suffix != ".tar" or path.is_symlink() or path.parent.is_symlink():
        raise ValueError
    info = path.stat()
    if not stat.S_ISREG(info.st_mode) or info.st_size != size or size <= 0 or info.st_nlink != 1:
        raise ValueError

    with path.open("rb") as source, securetar.SecureTarArchive(fileobj=source, mode="r") as outer:
        if not os.path.samestat(info, os.fstat(source.fileno())):
            raise ValueError
        entries = outer.tar.getmembers()
        parts = {item.name.removeprefix("./"): item for item in entries}
        if len(entries) != 2 or set(parts) != {"backup.json", "homeassistant.tar.gz"}:
            raise ValueError
        meta = _metadata(outer.tar, parts["backup.json"])
        created = datetime.fromisoformat(meta["date"])
        _require_fresh(created)
        if (
            meta["slug"] != backup_id
            or meta["extra"]["instance_id"] != instance
            or meta["extra"][_MARK] != request
            or meta["extra"]["with_automatic_settings"] is not False
            or meta["compressed"] is not True
            or meta["homeassistant"]["version"] != HA_VERSION
            or meta["homeassistant"]["exclude_database"] is not False
            or meta["protected"] is not (password is not None)
            or not parts["homeassistant.tar.gz"].isfile()
        ):
            raise ValueError
        payload = parts["homeassistant.tar.gz"]
        with outer.tar.extractfile(payload) as data:
            # Use Core's securetar reader and let gzip check its own trailer.
            # A tar iterator alone stops at the first zero header, even if the
            # rest of the compressed or protected stream is missing.
            reader = (
                securetar.SecureTarDecryptStream(
                    data, ciphertext_size=payload.size, root_key_context=securetar.SecureTarRootKeyContext(password)
                )
                if password is not None
                else nullcontext(data)
            )
            with reader as stream, gzip.GzipFile(fileobj=stream, mode="rb") as decoded:
                _read_configuration(decoded, instance, _required(config))
                while decoded.read(1024 * 1024):
                    pass

        os.fsync(source.fileno())
    directory = os.open(path.parent, os.O_DIRECTORY | os.O_NOFOLLOW)
    try:
        os.fsync(directory)
    finally:
        os.close(directory)
    if not _unchanged(info, path.lstat()):
        raise ValueError
    return _Receipt(backup_id, path, info, created)


def _link_destination(name: PurePosixPath, link: str) -> PurePosixPath:
    """Only relative references inside the configuration can be restored independently."""
    destination = PurePosixPath(posixpath.normpath(name.parent / link))
    if not link or destination.parts[:1] != ("data",) or destination in name.parents:
        raise ValueError
    return destination


def _check_storage(config: Path) -> None:
    """Budget for uncompressed data, headers and headroom before Core locks the recorder."""
    folder = config / "backups"
    if folder.is_symlink():
        raise ValueError
    available = shutil.disk_usage(folder if folder.exists() else config).free - _RESERVE
    if available <= 0:
        raise ValueError
    required = _required(config)
    files: set[PurePosixPath] = set()
    links: set[PurePosixPath] = set()
    stack = [config]
    while stack:
        with os.scandir(stack.pop()) as entries:
            for entry in entries:
                path = Path(entry.path)
                name = PurePosixPath("data", path.relative_to(config))
                if any(name.full_match(f"data/{pattern}") for pattern in EXCLUDE_FROM_BACKUP):
                    continue
                info = entry.stat(follow_symlinks=False)
                if stat.S_ISDIR(info.st_mode):
                    stack.append(path)
                elif stat.S_ISLNK(info.st_mode):
                    links.add(_link_destination(name, os.readlink(path)))
                elif stat.S_ISREG(info.st_mode):
                    files.add(name)
                    if str(name) in required and info.st_nlink == 1:
                        required.remove(str(name))
                    available -= info.st_size + info.st_size // 100
                elif not stat.S_ISSOCK(info.st_mode):
                    # Core's restore copies extracted files. It cannot copy a FIFO or device.
                    raise ValueError
                available -= 4096
                if available < 0:
                    raise ValueError
    if required or not links.issubset(files):
        raise ValueError


def _read_configuration(decoded: gzip.GzipFile, instance: str, required: set[str]) -> None:
    seen: set[PurePosixPath] = set()
    directories: set[PurePosixPath] = set()
    files: set[PurePosixPath] = set()
    links: set[PurePosixPath] = set()
    with tarfile.open(fileobj=decoded, mode="r|", stream=True) as inner:
        for item in inner:
            name = PurePosixPath(item.name)
            if (
                name.parts[:1] != ("data",)
                or ".." in name.parts
                or name in seen
                or (len(name.parts) > 1 and name.parent not in directories)
                or not (item.isfile() or item.isdir() or item.issym() or item.islnk())
            ):
                raise ValueError
            seen.add(name)
            if item.isdir():
                directories.add(name)
            # Core stores ordinary hard links to an earlier file and relative
            # symbolic links. Never follow one while checking the archive.
            if item.islnk() and PurePosixPath(item.linkname) not in files:
                raise ValueError
            if item.isfile() or item.islnk():
                files.add(name)
            if item.issym():
                links.add(_link_destination(name, item.linkname))
            if str(name) in required:
                if not item.isfile():
                    raise ValueError
                if str(name) == "data/.storage/core.uuid" and _metadata(inner, item)["data"]["uuid"] != instance:
                    raise ValueError
                required.remove(str(name))
    if required or not links.issubset(files):
        raise ValueError


def _archive_path(config: Path, request: str) -> Path | None:
    """Core writes to its final name. A partial file may be absent from the agent cache."""
    directory = config / "backups"
    if directory.is_symlink():
        raise ValueError
    try:
        with os.scandir(directory) as entries:
            matches = [Path(e.path) for e in entries if e.name.startswith(f"StackKits_rooms_{request}_")]
    except FileNotFoundError:
        return None
    if not matches:
        return None
    if len(matches) != 1 or matches[0].suffix != ".tar" or not stat.S_ISREG(matches[0].lstat().st_mode):
        raise ValueError
    return matches[0]


def _still_present(receipt: _Receipt, request: str) -> bool:
    return (
        _archive_path(receipt.path.parent.parent, request) == receipt.path
        and _unchanged(receipt.stamp, receipt.path.lstat())
    )


async def _prepare(hass: HomeAssistant, instance: str, request: str) -> _Receipt:
    """Resume one exact archive after disconnect or restart. Never adopt the newest backup."""
    manager = async_get_manager(hass)
    agent = manager.local_backup_agents[_LOCAL]
    config = Path(hass.config.path())
    name = f"StackKits rooms {request}"
    path = await hass.async_add_executor_job(_archive_path, config, request)
    matches = [
        item for item in await agent.async_list_backups()
        if item.extra_metadata.get(_MARK) == request or item.name == name
    ]
    settings = manager.config.data
    local = settings.agents.get(_LOCAL)
    password = settings.create_backup.password if local is None or local.protected else None
    if local and local.protected and not password:
        raise ValueError
    if path is None and not matches:
        if manager.state != "idle" or ("recorder" in hass.config.components and async_migration_in_progress(hass)):
            raise BackupPending
        try:
            await hass.async_add_executor_job(_check_storage, config)
        except FileNotFoundError:
            # A temporary file vanished during inventory. Core has not started yet.
            raise BackupPending from None
        try:
            made = await manager.async_create_backup(
                agent_ids=[_LOCAL],
                extra_metadata={_MARK: request},
                include_addons=None,
                include_all_addons=False,
                include_database=True,
                include_folders=None,
                include_homeassistant=True,
                name=name,
                password=password,
            )
        except Exception:
            # Core may refuse before opening the file, e.g. a recorder
            # migration. An existing file has an uncertain outcome.
            if await hass.async_add_executor_job(_archive_path, config, request) is None:
                raise BackupPending from None
            raise
        identifier = made.backup_job_id
        path = await hass.async_add_executor_job(_archive_path, config, request)
    elif path is not None and len(matches) == 1:
        identifier = matches[0].backup_id
    else:
        raise ValueError
    if not re.fullmatch(r"[a-f0-9]{8}", identifier):
        raise ValueError
    info = await agent.async_get_backup(identifier)
    if (
        info.backup_id != identifier or info.name != name
        or not info.homeassistant_included or not info.database_included
        or info.extra_metadata.get(_MARK) != request
        or info.protected != (password is not None)
        or path is None or agent.get_backup_path(identifier) != path
    ):
        raise ValueError
    return await hass.async_add_executor_job(_verify, config, path, info.size, identifier, instance, request, password)


def _finish(task: asyncio.Task[_Receipt]) -> None:
    # A caller may have disconnected. Never log the exception or its data.
    if not task.cancelled():
        task.exception()


async def async_backup(hass: HomeAssistant, instance: str, request: str) -> str:
    """A slow archive can outlive a WebSocket call. Only one job runs per installation."""
    if hass.state is not CoreState.running or "backup" not in hass.config.components:
        raise BackupPending
    active = hass.data.get(_ACTIVE)
    if active and (active.request != request or active.instance != instance):
        if not active.task.done():
            raise BackupPending
        active = None
    if active is None or active.task.cancelled() or (active.task.done() and active.task.exception() is not None):
        task = hass.async_create_task(_prepare(hass, instance, request), "StackKits room backup", eager_start=False)
        task.add_done_callback(_finish)
        hass.data[_ACTIVE] = active = _Active(instance, request, task)
    # asyncio.wait leaves the Core backup and its database lock lifecycle
    # alone on timeout, disconnect or cancellation of the request handler.
    done, _ = await asyncio.wait({active.task}, timeout=_WAIT_SECONDS)
    if not done or active.task.cancelled():
        raise BackupPending
    try:
        receipt = active.task.result()
        if not await hass.async_add_executor_job(_still_present, receipt, request):
            raise ValueError
        # A failed archive walk or recorder unlock can leave a readable
        # file. Core records success only after the post-backup hooks.
        # Check again even when a previous caller missed the response.
        known = async_get_manager(hass).known_backups.get(receipt.identifier)
        if known is None or known.failed_agent_ids or known.failed_addons or known.failed_folders:
            raise ValueError
        # A detached task may have finished long before its caller reconnected.
        _require_fresh(receipt.created)
        return receipt.identifier
    finally:
        if hass.data.get(_ACTIVE) is active:
            del hass.data[_ACTIVE]
