"""Inspect or apply only the missing support-reader column grants. No customer data."""
import argparse
import hashlib
import json
import os
from pathlib import Path
import re
import stat
import subprocess
import sys


ACCOUNT = "'ztapi_support_ro_20261102'@'%'"
ALLOW = {
    "users": ("quota",),
    "ztapi_health_events": ("public_model", "completed_at", "result", "source", "stale_generation"),
    "ztapi_request_settlements": ("operation_id", "initial_reserved_quota", "token_charged_quota", "last_ledger_id"),
    "balance_ledgers": ("id", "delta", "idempotency_key", "source_type", "user_id", "request_id"),
}
STATE = Path("/var/lib/ztapi-support-gray/column-grants-v1.json")


def parsed(rows):
    if not rows:
        raise ValueError()
    tables = {}
    for row in rows:
        if re.fullmatch(r"GRANT USAGE ON \*\.\* TO `[a-zA-Z0-9_]+`@`%`", row):
            continue
        m = re.fullmatch(r"GRANT SELECT \(([^)]+)\) ON `ztapi`\.`([a-zA-Z0-9_]+)` TO `[a-zA-Z0-9_]+`@`%`", row)
        if not m:
            raise ValueError()
        cols = {v.strip().strip("`") for v in m[1].split(",")}
        if not all(re.fullmatch("[a-zA-Z0-9_]+", v) for v in cols):
            raise ValueError()
        tables.setdefault(m[2], set()).update(cols)
    return tables


def missing(rows):
    tables = parsed(rows)
    delta = {t: sorted(set(cols) - tables.get(t, set())) for t, cols in ALLOW.items()}
    return {t: cols for t, cols in delta.items() if cols}


def statements(delta, undo=False):
    result = []
    for t, cols in sorted(delta.items()):
        if t not in ALLOW or not cols or not set(cols) <= set(ALLOW[t]):
            raise ValueError()
        op, dest = ("REVOKE", "FROM") if undo else ("GRANT", "TO")
        names = ", ".join("`"+v+"`" for v in sorted(set(cols)))
        result.append(f"{op} SELECT ({names}) ON `ztapi`.`{t}` {dest} {ACCOUNT};")
    return result


def digest(tables):
    canon = {t: sorted(v) for t, v in tables.items() if v}
    return hashlib.sha256(json.dumps(canon, sort_keys=True).encode()).hexdigest()


def sql(statement):
    proc = subprocess.run(["/usr/bin/docker", "--host=unix:///var/run/docker.sock", "exec", "-i", "ztapi-mysql-1",
                           "sh", "-c", 'MYSQL_PWD="$MYSQL_ROOT_PASSWORD" exec mysql -uroot --batch --skip-column-names'],
                          input=statement.encode(), stdout=subprocess.PIPE, stderr=subprocess.DEVNULL, timeout=20)
    if proc.returncode:
        raise RuntimeError()
    return proc.stdout.decode().splitlines()


def live():
    d = json.loads(subprocess.check_output(["/usr/bin/docker", "--host=unix:///var/run/docker.sock", "inspect",
                                            "ztapi-support-experience-20261102"], stderr=subprocess.DEVNULL, timeout=5))[0]
    if not any(v.startswith("SUPPORT_READ_DSN=ztapi_support_ro_20261102:") for v in d["Config"]["Env"]):
        raise ValueError()
    return sql("SHOW GRANTS FOR "+ACCOUNT+";")


def main(mode, baseline):
    import fcntl
    rows = live()
    tables, delta = parsed(rows), missing(rows)
    if mode == "inspect":
        print(json.dumps({"baseline": digest(tables), "missing": delta}, sort_keys=True))
        return
    if os.getuid() != 0 or baseline is None or not re.fullmatch("[a-f0-9]{64}", baseline):
        raise ValueError()
    parent = STATE.parent
    parent.mkdir(mode=0o700, exist_ok=True)
    if parent.resolve() != parent or parent.stat().st_uid != 0 or parent.stat().st_mode & 0o077:
        raise ValueError()
    with os.fdopen(os.open(parent/"column-grants.lock", os.O_CREAT | os.O_RDWR | os.O_NOFOLLOW, 0o600), "r+") as lock:
        fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        rows = live()
        tables, delta = parsed(rows), missing(rows)
        if mode == "apply":
            if digest(tables) != baseline or not delta:
                raise ValueError()
            with os.fdopen(os.open(STATE, os.O_CREAT | os.O_EXCL | os.O_WRONLY | os.O_NOFOLLOW, 0o600), "w") as f:
                json.dump({"before": baseline, "added": delta}, f)
                f.flush()
                os.fsync(f.fileno())
            for cmd in statements(delta):
                sql(cmd)
            if missing(live()):
                raise ValueError()
        else:
            with os.fdopen(os.open(STATE, os.O_RDONLY | os.O_NOFOLLOW), "r") as f:
                st = os.fstat(f.fileno())
                if not stat.S_ISREG(st.st_mode) or st.st_uid != 0 or st.st_mode & 0o077 or st.st_size > 4096:
                    raise ValueError()
                journal = json.load(f)
            delta = journal["added"]
            statements(delta)
            restore = {t: cols - set(delta.get(t, ())) for t, cols in tables.items()}
            if journal["before"] != baseline or digest(restore) != baseline:
                raise ValueError()
            undo = {t: sorted(set(v) & tables.get(t, set())) for t, v in delta.items()}
            for cmd in statements({t: v for t, v in undo.items() if v}, undo=True):
                sql(cmd)
            if digest(parsed(live())) != baseline:
                raise ValueError()
            STATE.unlink()
        print("OK: verified support reader column grants")


if __name__ == "__main__":
    p = argparse.ArgumentParser(allow_abbrev=False)
    p.add_argument("mode", choices=("inspect", "apply", "rollback"))
    p.add_argument("--baseline")
    a = p.parse_args()
    try:
        main(a.mode, a.baseline)
    except Exception:
        sys.exit("BLOCKED: reader grant precondition or read-back failed")
