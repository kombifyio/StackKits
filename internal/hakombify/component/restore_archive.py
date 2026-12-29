"""Read the native Home Assistant settings archive without extracting or keeping any of it."""

from __future__ import annotations

from contextlib import nullcontext
from datetime import UTC, datetime, timedelta
import gzip
import json
import os
from pathlib import Path, PurePosixPath
import shutil
import stat
import tarfile
import time
from typing import IO, TYPE_CHECKING, Any

import securetar

from homeassistant.const import __version__ as HA_VERSION

if TYPE_CHECKING:
    from homeassistant.components.backup import AgentBackup

_MAX_AGE = timedelta(hours=24)
_CHUNK = 1024 * 1024
_MAX_ARCHIVE = 16 * 1024**3
_MAX_SETTINGS = 64 * 1024**3
_MAX_MEMBERS = 250_000
_REGISTRIES = {
    "data/.storage/core.floor_registry": ("floors", "floor_id"),
    "data/.storage/core.area_registry": ("areas", "id"),
}


class BackupLinkError(ValueError):
    """A link cannot be restored from an ordinary file in this copy."""


class BackupLimitError(ValueError):
    """A size, count or free-space limit would be exceeded."""


class BackupFileError(ValueError):
    """Core's local backup file is unavailable or has changed."""


class BackupFormatError(ValueError):
    """An archive member, path or trailer is invalid."""


class BackupRegistryError(ValueError):
    """Required settings or registry entries are missing or inconsistent."""


class BackupManifestError(ValueError):
    """The backup does not match the listed copy or this installation."""


def fits_archive(size: int) -> bool:
    """Reject oversized copies before opening a Supervisor download."""
    return 0 < size <= _MAX_ARCHIVE


def recent(date: str, max_age: timedelta = _MAX_AGE) -> bool:
    """A marker or a copied file's modification time never extends the original lifetime."""
    try:
        made = datetime.fromisoformat(date)
        return made.utcoffset() is not None and timedelta(0) <= datetime.now(UTC) - made <= max_age
    except (TypeError, ValueError, OverflowError):
        return False


def local_stamp(config: Path, path: Path, size: int) -> tuple[int, ...]:
    """Only the same ordinary file in Core's own backup directory can reuse a check."""
    if path.parent != config / "backups" or path.parent.is_symlink() or path.suffix != ".tar":
        raise BackupFileError
    info = path.lstat()
    if not stat.S_ISREG(info.st_mode) or info.st_nlink != 1 or info.st_size != size:
        raise BackupFileError
    return info.st_dev, info.st_ino, info.st_size, info.st_mtime_ns, info.st_ctime_ns


def _required(config: Path) -> set[str]:
    required = {"data/configuration.yaml", "data/.storage/core.uuid"}
    for name in _REGISTRIES:
        if (config / name.removeprefix("data/")).exists(follow_symlinks=False):
            required.add(name)
    return required


def _link_destination(name: PurePosixPath, link: str) -> PurePosixPath:
    """Never step outside the settings tree, even if a later component comes back."""
    relative = PurePosixPath(link)
    if not relative.parts or relative.is_absolute():
        raise BackupLinkError
    target = name.parent
    for part in relative.parts:
        if part == ".." and target == PurePosixPath("data"):
            raise BackupLinkError
        target = target.parent if part == ".." else target / part
    return target


def _check_contents(required: set[str], links: set[PurePosixPath], files: set[PurePosixPath]) -> None:
    if not links.issubset(files):
        raise BackupLinkError
    if required:
        raise BackupRegistryError


def check_space(config: Path) -> None:
    """Reserve room for an uncompressed Core copy, tar headers and a working margin."""
    from homeassistant.components.backup.const import (  # noqa: PLC0415
        EXCLUDE_DATABASE_FROM_BACKUP,
        EXCLUDE_FROM_BACKUP,
    )

    folder = config / "backups"
    if folder.is_symlink():
        raise BackupFileError
    required = _required(config)
    links: set[PurePosixPath] = set()
    files: set[PurePosixPath] = set()
    count = 1  # data/
    available = min(_MAX_ARCHIVE, shutil.disk_usage(folder if folder.exists() else config).free - 64 * _CHUNK)
    excluded = [f"data/{pattern}" for pattern in (*EXCLUDE_FROM_BACKUP, *EXCLUDE_DATABASE_FROM_BACKUP)]
    pending = [config]
    deadline = time.monotonic() + 30
    while pending:
        with os.scandir(pending.pop()) as entries:
            for entry in entries:
                if time.monotonic() >= deadline:
                    raise TimeoutError
                path = Path(entry.path)
                name = PurePosixPath("data", path.relative_to(config))
                if any(name.full_match(pattern) for pattern in excluded):
                    continue
                count += 1
                if count > _MAX_MEMBERS:
                    raise BackupLimitError
                info = entry.stat(follow_symlinks=False)
                if stat.S_ISDIR(info.st_mode):
                    pending.append(path)
                elif stat.S_ISLNK(info.st_mode):
                    links.add(_link_destination(name, os.readlink(path)))
                elif stat.S_ISREG(info.st_mode):
                    files.add(name)
                    if info.st_nlink == 1:
                        required.discard(str(name))
                    available -= info.st_size + info.st_size // 100
                elif not stat.S_ISSOCK(info.st_mode):
                    raise BackupFormatError
                available -= 4096
                if available < 0:
                    raise BackupLimitError
    _check_contents(required, links, files)


class _Reader:
    """Bound both source and expanded reads, even after the caller has stopped waiting."""

    def __init__(self, source: IO[bytes], limit: int, deadline: float) -> None:
        self.source = source
        self.left = limit
        self.deadline = deadline
        self.received = 0
        self.last_data = 0

    def read(self, size: int) -> bytes:
        if time.monotonic() >= self.deadline:
            raise TimeoutError
        if size < 0:
            raise BackupLimitError
        data = self.source.read(min(size, _CHUNK, self.left + 1))
        self.left -= len(data)
        if self.left < 0:
            raise BackupLimitError
        if end := len(data.rstrip(b"\0")):
            self.last_data = self.received + end
        self.received += len(data)
        return data

    def finish(self, offset: int) -> None:
        """Check the tar terminator and force gzip and protected readers through their trailers."""
        while self.read(_CHUNK):
            pass
        if self.received % 512 or self.received < offset + 1024 or self.last_data > offset:
            raise BackupFormatError


def _object(archive: tarfile.TarFile, member: tarfile.TarInfo) -> dict[str, Any]:
    if not member.isfile() or not 0 < member.size <= 4 * _CHUNK:
        raise BackupFormatError
    with archive.extractfile(member) as data:
        value = json.load(data)
    if not isinstance(value, dict):
        raise BackupFormatError
    return value


def _check_registry(data: dict[str, Any], name: str) -> None:
    collection, field = _REGISTRIES[name]
    contents = data.get("data")
    rows = contents.get(collection) if isinstance(contents, dict) else None
    if not isinstance(rows, list):
        raise BackupRegistryError
    seen: set[str] = set()
    for row in rows:
        if not isinstance(row, dict) or not isinstance(row.get("name"), str):
            raise BackupRegistryError
        identifier = row.get(field)
        if not isinstance(identifier, str) or not identifier or identifier in seen:
            raise BackupRegistryError
        seen.add(identifier)


def _settings(raw: IO[bytes], config: Path, instance: str, supervised: bool, deadline: float) -> None:
    required = _required(config)
    if supervised:
        required.add("homeassistant.json")
    seen: set[PurePosixPath] = set()
    directories: set[PurePosixPath] = set()
    files: set[PurePosixPath] = set()
    links: set[PurePosixPath] = set()
    decoded = _Reader(raw, _MAX_SETTINGS, deadline)
    with tarfile.open(fileobj=decoded, mode="r|", stream=True, bufsize=_CHUNK) as inner:
        for member in inner:
            path = PurePosixPath(member.name)
            name = str(path)
            if len(seen) >= _MAX_MEMBERS:
                raise BackupLimitError
            if path in seen or ".." in path.parts:
                raise BackupFormatError
            seen.add(path)
            if supervised and name == "homeassistant.json":
                _object(inner, member)
                required.remove(name)
                continue
            if supervised and name == "." and member.isdir():
                continue
            if path.parts[:1] != ("data",) or (len(path.parts) > 1 and path.parent not in directories):
                raise BackupFormatError
            if member.isdir():
                directories.add(path)
            elif member.isfile():
                files.add(path)
            elif member.issym():
                links.add(_link_destination(path, member.linkname))
            elif member.islnk() and PurePosixPath(member.linkname) in files:
                files.add(path)
            else:
                raise BackupFormatError
            if name in required:
                if not member.isfile():
                    raise BackupRegistryError
                required.remove(name)
            if name == "data/.storage/core.uuid" and _object(inner, member)["data"]["uuid"] != instance:
                raise BackupManifestError
            if name in _REGISTRIES:
                _check_registry(_object(inner, member), name)
        decoded.finish(inner.offset)
    _check_contents(required, links, files)


def _verify(
    source: IO[bytes], config: Path, backup: AgentBackup, instance: str, password: str | None, supervised: bool
) -> str:
    """Supervisor writes its manifest last and may include other components besides settings."""
    deadline = time.monotonic() + 180
    limited = _Reader(source, backup.size, deadline)
    manifest: dict[str, Any] | None = None
    payload: str | None = None
    with tarfile.open(fileobj=limited, mode="r|", stream=True, bufsize=_CHUNK) as outer:
        for index, member in enumerate(outer):
            name = member.name.removeprefix("./")
            if index >= 2048 or "/" in name or not member.isfile():
                raise BackupFormatError
            if name == "backup.json":
                if manifest is not None:
                    raise BackupManifestError
                manifest = _object(outer, member)
            elif name in ("homeassistant.tar.gz", "homeassistant.tar"):
                if payload is not None or not member.size:
                    raise BackupFormatError
                payload = name
                with outer.extractfile(member) as data:
                    reader = (
                        securetar.SecureTarDecryptStream(
                            data,
                            ciphertext_size=member.size,
                            root_key_context=securetar.SecureTarRootKeyContext(password),
                        )
                        if backup.protected and password
                        else nullcontext(data)
                    )
                    with reader as stream:
                        if name.endswith(".gz"):
                            with gzip.GzipFile(fileobj=stream, mode="rb") as decoded:
                                _settings(decoded, config, instance, supervised, deadline)
                        else:
                            _settings(stream, config, instance, supervised, deadline)
            elif not supervised:
                raise BackupFormatError
        limited.finish(outer.offset)
    if (
        limited.left
        or payload is None
        or manifest is None
        or manifest["slug"] != backup.backup_id
        or manifest["extra"]["instance_id"] != instance
        or not recent(manifest["date"])
        or manifest["homeassistant"]["version"] != HA_VERSION
        or manifest["compressed"] is not payload.endswith(".gz")
        or manifest.get("protected", False) is not backup.protected
    ):
        raise BackupManifestError
    return manifest["date"]


def verify_archive(
    source: Path | IO[bytes], config: Path, backup: AgentBackup, instance: str, password: str | None
) -> tuple[tuple[int, ...] | None, str]:
    """Run on a worker thread. Neither source nor the contents leave this Home Assistant."""
    if not fits_archive(backup.size) or (backup.protected and not password):
        raise BackupLimitError
    if not isinstance(source, Path):
        return None, _verify(source, config, backup, instance, password, True)
    stamp = local_stamp(config, source, backup.size)
    with os.fdopen(os.open(source, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK), "rb") as data:
        info = os.fstat(data.fileno())
        if (info.st_dev, info.st_ino) != stamp[:2]:
            raise BackupFileError
        date = _verify(data, config, backup, instance, password, False)
    if local_stamp(config, source, backup.size) != stamp:
        raise BackupFileError
    return stamp, date
