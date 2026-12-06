"""Metadata-only Linux validation for the three production-sidecar migration links."""
from os import fspath, lstat as _lstat, readlink as _readlink
from pathlib import Path, PurePosixPath
import stat


ROOT = PurePosixPath("/srv/ztapi-data/production-sidecars")
SITE = "ztapi-support"
BOT = "ztapi-telegram-support"
FINANCE = "ztapi-finance"
DATABASE = {SITE:"support.db", BOT:"support.db", FINANCE:"finance.db"}
PROVIDER = "secrets/provider.json"
BRIDGE = "experience-20261102/secrets/bridge.json"
BOT_CONFIG = "experience-20261102/secrets/bot-production.json"
NEW_CONFIG = PurePosixPath("/opt/ztapi-tg-gray-20261206/secrets/bot-gray.json")
SECRET_FILES = {SITE:(PROVIDER, BRIDGE, BOT_CONFIG), BOT:(), FINANCE:()}
SLOTS = {
    ("site","/data"):(SITE,"data"), ("site","/run/secrets/provider.json"):(SITE,PROVIDER),
    ("site","/run/secrets/bridge.json"):(SITE,BRIDGE),
    ("bot","/data"):(BOT,"data"), ("bot","/run/secrets/config.json"):(SITE,BOT_CONFIG),
    ("finance","/data"):(FINANCE,"data"), ("finance","/support"):(SITE,"data"),
    ("finance","/telegram-support"):(BOT,"data"),
}


class PathViolation(RuntimeError):
    pass


def _require(ok, reason):
    if not ok:
        raise PathViolation(reason)


def _protected_dir(p):
    st = _lstat(p)
    _require(stat.S_ISDIR(st.st_mode) and st.st_uid == 0 and not st.st_mode & 0o022,
             "untrusted_bind_parent")


def _data_dir(p):
    st = _lstat(p)
    _require(stat.S_ISDIR(st.st_mode) and st.st_uid == 10001 and stat.S_IMODE(st.st_mode) == 0o700,
             "untrusted_store_directory")


def _secret(p):
    st = _lstat(p)
    _require(stat.S_ISREG(st.st_mode) and st.st_nlink == 1 and st.st_uid == 10001
             and stat.S_IMODE(st.st_mode) == 0o400, "untrusted_secret_mount")


def canonical_source(raw, service, relative):
    """Return the physical Path for an exact approved mount or database. Never open it."""
    _require(service in DATABASE, "unapproved_service_root")
    db = "data/"+DATABASE[service]
    _require(relative in ("data",db,*SECRET_FILES[service]), "unapproved_bind_suffix")
    alias = PurePosixPath("/opt")/service
    physical = ROOT/service
    path = physical/relative
    # Compare before constructing a Path from Docker's input (Path would collapse // and .).
    spelling = fspath(raw)
    _require(spelling in (str(path),str(alias/relative)), "unapproved_bind_source")
    if spelling == str(alias/relative):
        for p in reversed(alias.parents):
            _protected_dir(p)
        st = _lstat(alias)
        _require(stat.S_ISLNK(st.st_mode) and st.st_uid == st.st_gid == 0
                 and _readlink(alias) == str(physical), "untrusted_migration_link")
    for p in reversed(path.parents):
        if p == physical/"data":
            _data_dir(p)
        else:
            _protected_dir(p)
    if relative == "data":
        _data_dir(path)
    elif relative == db:
        st = _lstat(path)
        _require(stat.S_ISREG(st.st_mode) and st.st_nlink == 1 and st.st_uid == 10001
                 and not st.st_mode & 0o022, "untrusted_store_file")
    else:
        _secret(path)
    return Path(str(path))


def _live(path, pid, dest):
    _require(type(pid) is int and pid > 0, "unproven_live_mount_pid")
    host = _lstat(PurePosixPath(path.as_posix()))
    mounted = _lstat(PurePosixPath("/proc",str(pid),"root"+dest))
    _require(not stat.S_ISLNK(host.st_mode) and stat.S_IFMT(host.st_mode) == stat.S_IFMT(mounted.st_mode)
             and (host.st_dev,host.st_ino) == (mounted.st_dev,mounted.st_ino), "live_mount_inode_drift")


def mount_source(raw, role, dest, *, pid=None, candidate=False):
    _require((role,dest) in SLOTS, "unapproved_mount_slot")
    service,rel = SLOTS[role,dest]
    if candidate and (role,dest) == ("bot","/run/secrets/config.json"):
        # The dedicated gray file is NOT a migration alias. No links anywhere in this path.
        _require(fspath(raw) == str(NEW_CONFIG), "unexpected_gray_config_source")
        for p in reversed(NEW_CONFIG.parents):
            _protected_dir(p)
        _secret(NEW_CONFIG)
        path = Path(str(NEW_CONFIG))
    else:
        if candidate:
            _require(fspath(raw) == str(ROOT/service/rel), "candidate_bind_requires_physical_source")
        path = canonical_source(raw,service,rel)
    if pid is not None:
        _live(path,pid,dest)
    if rel == "data":
        filename = DATABASE[service]
        db = canonical_source(path.as_posix()+"/"+filename,service,"data/"+filename)
        if pid is not None:
            _live(db,pid,dest+"/"+filename)
    return path
