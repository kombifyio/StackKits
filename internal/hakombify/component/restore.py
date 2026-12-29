"""Require a recent, readable Home Assistant backup before kombify can change a room."""

from __future__ import annotations

import asyncio
from collections.abc import AsyncIterator
from contextlib import asynccontextmanager
from dataclasses import dataclass
from datetime import datetime, timedelta
import logging
from pathlib import Path
import time
from typing import TYPE_CHECKING
from uuid import uuid4

from homeassistant.const import __version__ as HA_VERSION
from homeassistant.core import CoreState, HomeAssistant
from homeassistant.helpers import instance_id
from homeassistant.helpers.recorder import async_migration_in_progress
from homeassistant.util.async_iterator import AsyncIteratorReader
from homeassistant.util.hass_dict import HassKey

from .home import HomeRefusal
from .restore_archive import BackupLimitError, check_space, fits_archive, local_stamp, recent, verify_archive

if TYPE_CHECKING:
    from homeassistant.components.backup import AgentBackup, BackupManager

_LOGGER = logging.getLogger(__name__)
_CORE = "backup.local"
_SUPERVISOR = "hassio.local"
_MARK = "kombify"
_RUNNING = "home_backup_running"
_MISSING = "home_backup_missing"
_WAIT = 4
_DRAIN = 10
_RECHECK = 10
_RETRY = 300
_CANDIDATES = 3


class _Download:
    """Hold only one Supervisor connection, including across interrupted legacy reads."""

    def __init__(self, stream: AsyncIterator[bytes], size: int) -> None:
        self._stream = stream
        self._remaining = size
        self._reading = asyncio.Lock()
        self.closed = False

    async def _next(self) -> bytes | None:
        try:
            data = await anext(self._stream, None)
        except Exception:
            # A failed legacy transport re-raises the same error forever.
            # Cancellation, including our drain deadline, stays resumable.
            if not hasattr(self._stream, "aclose"):
                self.closed = True
            raise
        if data is None:
            self.closed = True
        else:
            self._remaining -= len(data)
            if self._remaining < 0:
                raise BackupLimitError
        return data

    async def _chunks(self) -> AsyncIterator[bytes]:
        while True:
            async with self._reading:
                data = await self._next()
            if data is None:
                return
            # aiohttp can report an empty HTTP chunk boundary before EOF.
            if data:
                yield data
            else:
                await asyncio.sleep(0)

    async def close(self) -> None:
        """For clients without a close method, resume draining the same bounded stream."""
        async with asyncio.timeout(_DRAIN), self._reading:
            if close := getattr(self._stream, "aclose", None):
                await close()
                self.closed = True
            while not self.closed:
                if self._remaining < 0:
                    raise BackupLimitError
                await self._next()
                await asyncio.sleep(0)

    @asynccontextmanager
    async def reader(self, loop: asyncio.AbstractEventLoop) -> AsyncIterator[AsyncIteratorReader]:
        """Preserve the archive error or cancellation even when cleanup also fails."""
        reader = AsyncIteratorReader(loop, self._chunks())
        try:
            yield reader
        finally:
            reader.abort()
            try:
                await self.close()
            except Exception as err:  # noqa: BLE001 - including vendor stream errors
                _LOGGER.warning("Home Assistant backup download cleanup failed (%s)", type(err).__name__)


@dataclass(frozen=True)
class _Receipt:
    location: str
    item: AgentBackup
    stamp: tuple[int, ...] | None
    archive_date: str
    checked: float
    instance: str


def _complete(manager: BackupManager, location: str, item: AgentBackup, own: str) -> bool:
    """A failed post-backup hook can leave a complete-looking file but no success record."""
    known = manager.known_backups.get(item.backup_id)
    return (
        known is not None
        and location not in known.failed_agent_ids
        and not known.failed_addons
        and not known.failed_folders
        and item.homeassistant_included
        and fits_archive(item.size)
        and item.homeassistant_version == HA_VERSION
        and item.extra_metadata.get("instance_id") == own
        and recent(item.date)
    )


class RestorePoint:
    """Share one check across requests. A completed check never sends a room change."""

    def __init__(self, hass: HomeAssistant) -> None:
        self._hass = hass
        self._config = Path(hass.config.path())
        self._held: _Receipt | None = None
        self._checking: asyncio.Task[str | None] | None = None
        self._unfinished: _Download | None = None
        self._create_after = 0.0
        self._retry_after = 0.0
        self._unreadable: dict[str, float] = {}

    async def async_require(self) -> None:
        """Leave slow work running independently of a disconnected or expired request."""
        if "backup" not in self._hass.config.components or self._hass.state is not CoreState.running:
            raise HomeRefusal(_MISSING, 409)
        if time.monotonic() < self._retry_after:
            raise HomeRefusal(_MISSING, 409)
        task = self._checking
        if task is None or task.done():
            task = self._checking = self._hass.async_create_task(
                self._async_check(), "kombify backup check", eager_start=False
            )
        # A Supervisor metadata read may take longer than the initial wait. Give a recheck
        # its whole timeout, or each explicit confirmation could just start another one.
        await self._async_wait(task, _RECHECK + 1 if self._held else _WAIT)
        self.confirm()

    async def async_settle(self) -> None:
        """Join a fast metadata recheck started during authorization. Never queue a change."""
        task = self._checking
        if task and self._held and not task.done():
            await self._async_wait(task, 1)

    @staticmethod
    async def _async_wait(task: asyncio.Task[str | None], timeout: int) -> None:
        done, _ = await asyncio.wait({task}, timeout=timeout)
        if not done or task.cancelled():
            raise HomeRefusal(_RUNNING, 409)
        if reason := task.result():
            raise HomeRefusal(reason, 409)

    def confirm(self) -> None:
        """Check again without yielding after the final authorization round trip."""
        from homeassistant.components.backup import async_get_manager  # noqa: PLC0415

        if self._hass.state is not CoreState.running or "backup" not in self._hass.config.components:
            raise HomeRefusal(_MISSING, 409)
        manager = async_get_manager(self._hass)
        check = self._checking
        if manager.state != "idle" or (check and (not check.done() or check.cancelled())):
            raise HomeRefusal(_RUNNING, 409)
        if check and (reason := check.result()):
            raise HomeRefusal(reason, 409)
        receipt = self._held
        if (
            receipt is None
            or time.monotonic() - receipt.checked >= _RETRY
            or not recent(receipt.archive_date)
            or receipt.location not in manager.backup_agents
            or not _complete(manager, receipt.location, receipt.item, receipt.instance)
        ):
            raise HomeRefusal(_MISSING, 409)

    async def _async_check(self) -> str | None:
        try:
            from homeassistant.components.backup import BackupNotFound, async_get_manager  # noqa: PLC0415

            manager = async_get_manager(self._hass)
            if manager.state != "idle":
                return _RUNNING
            if self._unfinished:
                # Legacy clients have no connection timeout. Do not accumulate a
                # new connection on each retry if the previous stream stalled.
                await self._unfinished.close()
                self._unfinished = None
            location = _CORE if _CORE in manager.local_backup_agents else _SUPERVISOR
            agent = manager.backup_agents[location]
            own = await instance_id.async_get(self._hass)
            if self._held:
                try:
                    async with asyncio.timeout(_RECHECK):
                        if await self._async_current(manager, location, own):
                            return None
                except (BackupNotFound, FileNotFoundError):
                    # The next listing may still contain this deleted archive.
                    self._unreadable[self._held.item.backup_id] = time.monotonic() + _RETRY
            self._held = None
            async with asyncio.timeout(30):
                rows = await agent.async_list_backups()
            self._held = await self._async_recent(manager, location, rows, own)
            if self._held:
                return None
            if manager.state != "idle":
                return _RUNNING
            made = [
                b
                for b in rows
                if b.extra_metadata.get(_MARK) and b.extra_metadata.get("instance_id") == own and recent(b.date)
            ]
            # One initial copy and at most one replacement for each newly saved registry.
            if (
                time.monotonic() < self._create_after
                or len(made) >= 3
                or any(recent(b.date, timedelta(seconds=_RETRY)) for b in made)
            ):
                self._retry_after = time.monotonic() + 30
                return _MISSING
            if location == _CORE:
                async with asyncio.timeout(35):
                    await self._hass.async_add_executor_job(check_space, self._config)
            if manager.state != "idle" or (
                "recorder" in self._hass.config.components and async_migration_in_progress(self._hass)
            ):
                return _RUNNING
            self._create_after = time.monotonic() + _RETRY
            await self._async_make(manager, location, own)
            # Even a fast new backup needs another explicit confirmation.
            return _RUNNING
        except Exception as err:  # noqa: BLE001 - including vendor errors from detached backup tasks
            # The backup service can include paths, file contents and connection data in exceptions.
            self._held = None
            self._retry_after = time.monotonic() + 30
            _LOGGER.warning(
                "Home Assistant could not verify a backup (%s). No room was changed by this request", type(err).__name__
            )
            return _MISSING

    async def _async_recent(
        self, manager: BackupManager, location: str, rows: list[AgentBackup], own: str
    ) -> _Receipt | None:
        """A damaged copy must not hide another usable one or block a new settings backup."""
        now = time.monotonic()
        self._unreadable = {bid: until for bid, until in self._unreadable.items() if until > now}
        candidates = sorted(
            (b for b in rows if _complete(manager, location, b, own)),
            key=lambda b: datetime.fromisoformat(b.date),
            reverse=True,
        )
        for item in candidates[:_CANDIDATES]:
            if manager.state != "idle":
                break
            if item.backup_id in self._unreadable:
                continue
            try:
                return await self._async_verify(manager, location, item, own)
            except Exception as err:  # archive format, storage and decryption errors
                self._unreadable[item.backup_id] = time.monotonic() + _RETRY
                if self._unfinished:
                    raise
                _LOGGER.warning("Home Assistant could not read a recent backup (%s)", type(err).__name__)
        return None

    async def _async_current(self, manager: BackupManager, location: str, own: str) -> bool:
        receipt = self._held
        if not receipt or receipt.location != location or time.monotonic() - receipt.checked >= _RETRY:
            return False
        item = await manager.backup_agents[location].async_get_backup(receipt.item.backup_id)
        if item != receipt.item or not _complete(manager, location, item, own):
            return False
        if location == _CORE:
            path = manager.local_backup_agents[location].get_backup_path(item.backup_id)
            stamp = await self._hass.async_add_executor_job(local_stamp, self._config, path, item.size)
            if stamp != receipt.stamp:
                return False
        return manager.state == "idle" and recent(receipt.archive_date) and recent(item.date)

    async def _async_verify(self, manager: BackupManager, location: str, item: AgentBackup, own: str) -> _Receipt:
        agent = manager.backup_agents[location]
        password = manager.config.data.create_backup.password if item.protected else None
        if location == _CORE:
            path = manager.local_backup_agents[location].get_backup_path(item.backup_id)
            async with asyncio.timeout(190):
                stamp, date = await self._hass.async_add_executor_job(
                    verify_archive, path, self._config, item, own, password
                )
        else:
            async with asyncio.timeout(190):
                stream = await agent.async_download_backup(item.backup_id)
                download = _Download(stream, item.size)
                try:
                    async with download.reader(self._hass.loop) as reader:
                        stamp, date = await self._hass.async_add_executor_job(
                            verify_archive, reader, self._config, item, own, password
                        )
                finally:
                    if not download.closed:
                        self._unfinished = download
                if self._unfinished:
                    raise BackupLimitError
        async with asyncio.timeout(_RECHECK):
            current = await agent.async_get_backup(item.backup_id)
        if (
            current != item
            or not _complete(manager, location, current, own)
            or not recent(date)
            or manager.state != "idle"
        ):
            raise ValueError
        return _Receipt(location, item, stamp, date, time.monotonic(), own)

    async def _async_make(self, manager: BackupManager, location: str, own: str) -> None:
        """Match our request marker. Supervisor returns a job id rather than the archive id."""
        settings = manager.config.data
        target = settings.agents.get(location)
        password = settings.create_backup.password if target is None or target.protected else None
        if target and target.protected and not password:
            raise ValueError
        marker = uuid4().hex
        await manager.async_create_backup(
            agent_ids=[location],
            extra_metadata={_MARK: marker},
            include_addons=None,
            include_all_addons=False,
            include_database=False,
            include_folders=None,
            include_homeassistant=True,
            name="kombify",
            password=password,
        )
        async with asyncio.timeout(30):
            rows = await manager.backup_agents[location].async_list_backups()
        (made,) = [row for row in rows if row.extra_metadata.get(_MARK) == marker]
        if made.database_included or made.protected != bool(password) or not _complete(manager, location, made, own):
            raise ValueError
        self._held = await self._async_verify(manager, location, made, own)


_RESTORE: HassKey[RestorePoint] = HassKey("kombify_restore_point")


def restore_point(hass: HomeAssistant) -> RestorePoint:
    """All connections to this installation share one local backup operation."""
    if _RESTORE not in hass.data:
        hass.data[_RESTORE] = RestorePoint(hass)
    return hass.data[_RESTORE]
