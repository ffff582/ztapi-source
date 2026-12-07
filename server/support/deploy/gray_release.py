"""Local Linux sidecar handover. No registry, shell, secret staging or DB writes."""
import argparse
from contextlib import closing, contextmanager
import hashlib
import http.client
import ipaddress
import json
import os
from os import stat as _stat_exe
from pathlib import Path
import re
import sqlite3
import stat
import subprocess
import sys
import tempfile
import time

from gray_terms import QUOTE_SHA, RATES
import gray_paths


OLD_SITE = "ztapi-support-experience-20261102"
NEW_SITE = "ztapi-support-gray-20261206"
NEW_BOT = "ztapi-telegram-support-gray-20261206"
OLD_ENDPOINT = "http://" + OLD_SITE + ":3012/internal/telegram-support"
NEW_ENDPOINT = "http://" + NEW_SITE + ":3012/internal/telegram-support"
ROOT = Path("/srv/ztapi-data/production-sidecars")
CONTROL = Path("/var/lib/ztapi-support-gray")
TG_CONFIG = "/run/secrets/config.json"
NAMES = {"site_new": NEW_SITE, "bot_new": NEW_BOT}
HEX = r"[0-9a-f]{64}"


class Blocked(Exception):
    """Only constant gate identifiers are printable."""


class Indeterminate(Blocked):
    """Do not issue more mutations after an ambiguous Docker action."""


def need(ok, code):
    if not ok:
        raise Blocked(code)


def unique(items):
    result = {}
    for key, value in items:
        need(key not in result, "duplicate_json_key")
        result[key] = value
    return result


def parse(raw):
    return json.loads(raw, object_pairs_hook=unique)


def protected_file(path, owners, limit):
    path = Path(path)
    need(path.is_absolute() and path.resolve(strict=True) == path, "noncanonical_input")
    fd = os.open(path, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK)
    with os.fdopen(fd, "rb") as f:
        st = os.fstat(fd)
        need(stat.S_ISREG(st.st_mode) and st.st_uid in owners and st.st_mode & 0o077 == 0
             and st.st_nlink == 1, "unprotected_input")
        raw = f.read(limit + 1)
        need(len(raw) <= limit, "oversized_input")
        return parse(raw)


def config_pair(old, new, chat, *, recovery=False):
    need(type(chat) is int and -(2**63) <= chat < 0 and "gray" not in old, "gray_scope")
    gray = new.get("gray", {})
    need(set(gray) == {"chat_id", "provider"} and type(gray["chat_id"]) is int
         and gray["chat_id"] == chat, "gray_scope")
    op, np = old.get("bridge", {}), new.get("bridge", {})
    need(op.get("endpoint") in {OLD_ENDPOINT, "http://ztapi-support-20261102:3012/internal/telegram-support"}
         and np == {**op, "endpoint": NEW_ENDPOINT} and re.fullmatch(HEX, op.get("secret", ""))
         and int(op["secret"], 16) != 0, "bridge_binding")
    need({k: v for k, v in new.items() if k not in ("gray", "bridge")} ==
         {k: v for k, v in old.items() if k != "bridge"}, "legacy_config_changed")
    if recovery:
        return  # The old receiver does not use the candidate's provider or quote.
    p = gray["provider"]
    need(all(p.get(k) == v for k, v in RATES.items()) and p.get("quote_evidence") == "sha256."+QUOTE_SHA
         and p.get("endpoint") == "https://www.xcloudtoken.com/v1/messages" and p.get("channel_id") == 4,
         "mounted_gray_tariff_mismatch")
    need(p.get("group") == "claude-max" and p.get("model") == "claude-haiku-5-5"
         and p.get("vision_enabled") is True and p.get("supplier") == "xcloud"
         and isinstance(p.get("api_key"), str) and 16 <= len(p["api_key"]) <= 256
         and p["api_key"] != old["provider"]["api_key"], "gray_provider")


def terminals(db):
    result = {s: [] for s in ("sent","suppressed","delivery_unknown","rejected")}
    for key,state,kind,attempts,message in db.execute(
            "select key,state,kind,attempts,sent_message_id from telegram_support_outbox"):
        need(state in result, "unresolved_outbox")
        need(isinstance(key,str) and key and isinstance(kind,str), "invalid_outbox_identity")
        if state == "delivery_unknown":
            need(kind in ("poll_alert","poll_recovery"), "unknown_kind_requires_old_selector_proof")
        if state == "rejected":
            need(type(attempts) is int and attempts > 0 and message == 0, "invalid_rejection_receipt")
        material = json.dumps([key,state,kind,attempts,message],separators=(",",":")).encode()
        result[state].append(hashlib.sha256(material).hexdigest())
    return {s:sorted(values) for s,values in result.items()}


def match_terminals(frozen, current):
    # Preserve the approved digest of pre-upgrade manifests; do not rewrite them.
    frozen = {"rejected": [], **frozen}
    need(set(frozen) == set(current) and all(set(frozen[s]) <= set(current[s]) for s in frozen)
         and frozen["delivery_unknown"] == current["delivery_unknown"], "terminal_delivery_drift")


def check_store(path, chat, bot, owner, floor, frozen=None, *, capture=False):
    # A read transaction observes the live WAL. immutable=1 could silently ignore it.
    with closing(sqlite3.connect(path.as_uri()+"?mode=ro", uri=True, timeout=2)) as db:
        db.execute("pragma query_only=on")
        db.execute("pragma trusted_schema=off")
        db.execute("begin")
        groups = db.execute("select chat_id from telegram_support_groups where enabled != 0 limit 2").fetchall()
        need(groups == [(chat,)], "single_enabled_group")
        rows = db.execute("select id,bot_id,owner_id,offset from telegram_support_cursor limit 2").fetchall()
        need(len(rows) == 1 and rows[0][:3] == (1, bot, owner) and type(rows[0][3]) is int
             and rows[0][3] >= floor, "receiver_cursor")
        states = terminals(db)
        if capture:
            return rows[0][3], states
        if frozen is None:
            need(not states["delivery_unknown"], "unknown_terminal_baseline_missing")
        else:
            match_terminals(frozen,states)
        return rows[0][3]


def docker(args, *, data=None, timeout=90):
    # Force the local socket; never inherit a context, proxy, registry login or LIVE env.
    r = subprocess.run(["/usr/bin/docker", "--host=unix:///var/run/docker.sock", *args],
                       input=data if data is not None else b"", stdout=subprocess.PIPE,
                       stderr=subprocess.DEVNULL, timeout=timeout, check=False,
                       env={"PATH": "/usr/bin:/bin", "HOME": "/nonexistent", "DOCKER_CONFIG": "/nonexistent"})
    need(r.returncode == 0, "local_docker_command_failed")
    return r.stdout


def candidate(image, run, *, mock_image=None):
    mock_image = image if mock_image is None else mock_image
    need(all(re.fullmatch("sha256:"+HEX, i) for i in (image, mock_image)), "immutable_image_required")
    base = ["run", "--rm", "--pull=never", "--network=none", "--read-only", "--cap-drop=ALL",
            "--security-opt=no-new-privileges", "--user=10001:10001", "--memory=256m",
            "--cpus=0.5", "--pids-limit=64", "--tmpfs=/tmp:rw,noexec,nosuid,nodev,size=32m",
            "--env=OMP_THREAD_LIMIT=1", "--log-driver=none"]
    ocr = [*base, "--entrypoint=/usr/bin/timeout", image, "-k", "1", "8", "/usr/bin/tesseract"]
    langs = run([*ocr, "--list-langs"], timeout=15).decode().splitlines()
    need(len(langs) == 3 and set(langs[1:]) == {"eng", "chi_sim"}, "ocr_languages")
    for binary, test in [("telegram", "TestClientVerifyIsReadOnlyAndRejectsExistingWebhook"),
                         ("telegram", "TestGrayLocalTesseractConfigScreenshot"),
                         ("telegram", "TestBridgeClientPinsEndpointAndSignsFreshRawBody"),
                         ("telegram", "TestGrayRouteIsBoundToExactlyOneGroup"),
                         ("telegram", "TestGrayReceiptWriteCrashAndRollbackSelector"),
                         ("telegram", "TestGrayImagePrivacyBeforePersistence"),
                         ("support", "TestGrayBridgePrivateSnapshotAndPublicWire"),
                         ("support", "TestProviderPreservesCacheScopeAndAppliesBothFactorsOnce"),
                         ("support", "TestGrayHaikuBalancedPricing")]:
        env = ["--env=ZTAPI_TEST_LOCAL_OCR=1"] if test == "TestGrayLocalTesseractConfigScreenshot" else []
        out = run([*base, *env, "--entrypoint=/checks/"+binary, mock_image, "-test.timeout=30s",
                   "-test.v", "-test.run=^"+test+"$"], timeout=45)
        need(b"--- PASS: "+test.encode()+b" (" in out and out.splitlines()[-1:] == [b"PASS"],
             "isolated_mock_not_executed")


def switch(h):
    need(all(h.states(k) == ("old",) for k in ("site", "bot")), "forward_topology")
    h.gate("pre")
    h.store()
    try:
        h.stop("site", "old")
        h.start("site", "new")
        h.route()
        h.gate("bridge")  # old bot still active; old DNS/protocol and read grants actually work
        h.store()
        h.stop("bot", "old")
        h.store(idle=True)
        h.gate("drained")
        h.start("bot", "new")
        h.gate("post")
        h.store()
    except Indeterminate:
        raise
    except Exception:
        rollback(h)
        raise


def rollback(h):
    # Quiesce even when the new model or external postcheck is unhealthy.
    for role in ("site", "bot"):
        need(len(h.states(role)) <= 1, "ambiguous_topology")
    if h.states("bot") == ("new",):
        h.stop("bot", "new")
    h.store(idle=h.states("bot") == ())
    if h.states("site") == ("new",):
        h.stop("site", "new")
    if not h.states("site"):
        h.start("site", "old")
    h.gate("recovery")
    if not h.states("bot"):
        h.store(idle=True)
        h.start("bot", "old")
    h.gate("restored")
    h.store()
    h.after_restore()


ROLES = ("site_old", "site_new", "bot_old", "bot_new")


def validate_plan(p):
    need(set(p) == {"revision", "chat_id", "containers", "images", "baseline", "release_inputs", "reload_nginx"}
         and re.fullmatch(r"[0-9a-f]{40}", p["revision"]) and re.fullmatch(HEX, p["baseline"])
         and re.fullmatch(HEX, p["release_inputs"])
         and type(p["chat_id"]) is int and -(2**63) <= p["chat_id"] < 0
         and type(p["reload_nginx"]) is bool, "invalid_plan")
    ids, images = p["containers"], p["images"]
    need(set(ids) == set(ROLES) | {"finance", "nginx", "main", "mysql"} and len(set(ids.values())) == len(ids)
         and all(re.fullmatch(HEX, v) for v in ids.values()), "unpinned_container")
    need(set(images) == set(ROLES) and len(set(images.values())) == 4
         and all(re.fullmatch("sha256:"+HEX, v) for v in images.values()), "unpinned_image")


def inspect(cid):
    return parse(docker(["container", "inspect", cid]))[0]


def bindings(obj):
    entries = obj["Mounts"]
    result = {m["Destination"]: m for m in entries}
    need(len(result) == len(entries), "ambiguous_mount")
    return result


def bind(m, write, *, role, pid=None, candidate=False):
    need(m["Type"] == "bind" and type(write) is bool and m["RW"] is write, "unexpected_bind")
    try:
        return gray_paths.mount_source(m["Source"],role,m["Destination"],pid=pid,candidate=candidate)
    except (gray_paths.PathViolation,OSError) as exc:
        raise Blocked("unproven_sidecar_bind") from exc


def sidecar_binds(obj, role, candidate=False):
    mounts = bindings(obj)
    allowed = {dest for service,dest in gray_paths.SLOTS if service == role}
    need(set(mounts)-{"/tmp"} == allowed and ("/tmp" not in mounts or mounts["/tmp"]["Type"] == "tmpfs"),
         "unexpected_mounts")
    running = live_state(obj)
    reported_pid = obj["State"]["Pid"]
    need(type(reported_pid) is int and (reported_pid > 0 if running else reported_pid == 0),
         "unproven_mount_pid")
    pid = reported_pid if running else None
    return {d:bind(mounts[d],d == "/data",role=role,pid=pid,candidate=candidate) for d in allowed}


def finance_reader_binds(obj, revision):
    pid = obj["State"]["Pid"]
    need(live_state(obj) and type(pid) is int and pid > 0, "finance_mount_not_live")
    env, host = envmap(obj), obj["HostConfig"]
    need(re.fullmatch("[a-f0-9]{40}", revision) and obj["Name"] == "/ztapi-finance-gray-"+revision[:12]
         and obj["Path"] == "/ztapi-finance" and obj["Args"] == [] and obj["Config"]["User"] == "10001:10001"
         and obj["Config"]["Labels"].get("org.opencontainers.image.revision") == revision
         and env.get("FINANCE_SOURCE_COMMIT") == revision and env.get("FINANCE_REPORT_ONLY") == "true"
         and env.get("FINANCE_STORE") == "file:/data/finance.db?mode=ro&_pragma=query_only(1)"
         and env.get("FINANCE_SUPPORT_STORE") == "/support/support.db"
         and env.get("FINANCE_TELEGRAM_SUPPORT_STORE") == "/telegram-support/support.db"
         and host["ReadonlyRootfs"] is True and host["Privileged"] is False, "finance_reader_identity")
    mounts = bindings(obj)
    required = {"/data","/support","/telegram-support"}
    need(set(mounts)-{"/tmp"} == required and set(host.get("Tmpfs") or {}) <= {"/tmp"}
         and ("/tmp" not in mounts or mounts["/tmp"]["Type"] == "tmpfs"),
         "finance_mount_inventory")
    paths = {d:bind(mounts[d],False,role="finance",pid=pid) for d in required}
    # Docker's configured entrypoint does not identify the executable currently running.
    try:
        target = _stat_exe(f"/proc/{pid}/root/ztapi-finance",follow_symlinks=False)
        running = _stat_exe(f"/proc/{pid}/exe")
    except OSError as exc:
        raise Blocked("finance_reader_executable") from exc
    need(stat.S_ISREG(target.st_mode) and target.st_mode & 0o111 and os.path.samestat(target,running),
         "finance_reader_executable")
    return paths


def envmap(obj):
    pairs = [k.split("=", 1) for k in obj["Config"]["Env"]]
    return unique(pairs)


def live_state(obj):
    s = obj["State"]
    need(not any(s[k] for k in ("Paused", "Restarting", "Dead", "OOMKilled")) and not s.get("Error")
         and s["Status"] in ("running", "exited", "created")
         and (s["Status"] != "exited" or s["ExitCode"] == 0), "unclean_container_state")
    return s["Status"] == "running"


def local_lock(path, pid):
    st = path.stat()
    need(stat.S_ISREG(st.st_mode) and path.resolve() == path and st.st_nlink == 1, "lock_inode")
    key = (os.major(st.st_dev), os.minor(st.st_dev), st.st_ino)
    owners = []
    for line in Path("/proc/locks").read_text().splitlines():
        p = line.split()
        if len(p) >= 8 and p[1] == "FLOCK" and p[3] == "WRITE":
            a, b, c = p[5].split(":")
            if (int(a, 16), int(b, 16), int(c)) == key:
                owners.append(int(p[4]))
    need(owners == [pid], "worker_does_not_own_store_lock")


@contextmanager
def exclusive(path, *, create=False, shared=False):
    import fcntl
    fd = os.open(path, os.O_RDONLY | os.O_NOFOLLOW | (os.O_CREAT if create else 0), 0o600)
    try:
        st = os.fstat(fd)
        need(stat.S_ISREG(st.st_mode) and st.st_nlink == 1, "invalid_lock")
        fcntl.flock(fd, (fcntl.LOCK_SH if shared else fcntl.LOCK_EX) | fcntl.LOCK_NB)
        yield
    finally:
        os.close(fd)


class Host:
    def __init__(self, plan, *, recovery=False, public_probes=None):
        validate_plan(plan)
        self.plan, self.ids = plan, plan["containers"]
        self.public_probes = public_probes
        objects = {k: inspect(self.ids[k]) for k in (ROLES if recovery else self.ids)}
        need(all(obj["Id"] == self.ids[k] for k,obj in objects.items()), "container_drift")
        if not recovery:
            finance, nginx = objects["finance"], objects["nginx"]
            need(re.fullmatch(r"/ztapi-finance(?:-[a-z0-9-]+)?", finance["Name"])
                 and nginx["Name"] == "/ztapi-nginx-1" and live_state(nginx) and live_state(finance),
                 "core_identity")
        self.mount_sources = {k:sidecar_binds(objects[k],k.split("_")[0],k.endswith("_new")) for k in ROLES}
        finance_paths = finance_reader_binds(finance,plan["revision"]) if not recovery else {}
        self.paths = {}
        for role, reader in (("site", "/support"), ("bot", "/telegram-support")):
            data = self.mount_sources[role+"_old"]["/data"]
            if not recovery:
                need(finance_paths[reader] == data, "different_reader_volume")
            db = data / "support.db"
            need(ROOT in data.parents and data.is_dir() and db.is_file() and db.resolve() == db,
                 "finance_data_path")
            self.paths[role] = db
        need(not self.paths["site"].samefile(self.paths["bot"]), "shared_database")
        for role in ROLES:
            obj, is_bot = objects[role], role.startswith("bot_")
            service = "ztapi-telegram-support" if is_bot else "ztapi-support"
            name = obj["Name"].removeprefix("/")
            need(name == NAMES[role] if role in NAMES else
                 name in (service+"-20261102", service+"-experience-20261102"), "sidecar_name")
            h, cfg = obj["HostConfig"], obj["Config"]
            need(obj["Image"] == plan["images"][role] and obj["Path"] == "/"+service
                 and not obj["Args"] and cfg["User"] == "10001:10001"
                 and cfg.get("StopSignal") in (None, "", "SIGTERM", "15")
                 and h["RestartPolicy"]["Name"] in ("no", "unless-stopped"), "sidecar_identity")
            if role.endswith("_new"):
                need(cfg["Labels"].get("org.opencontainers.image.revision") == plan["revision"],
                     "sidecar_revision")
            need(h["ReadonlyRootfs"] and not h["Privileged"] and not h["CapAdd"]
                 and "ALL" in (h["CapDrop"] or []) and not h["PortBindings"]
                 and not h["Devices"] and not h["VolumesFrom"] and not h.get("PidMode")
                 and h["NetworkMode"] == "ztapi_app"
                 and set(obj["NetworkSettings"]["Networks"]) ==
                 ({"ztapi_app", "ztapi_egress"} if is_bot else {"ztapi_app", "ztapi_data", "ztapi_egress"})
                 and any(v in ("no-new-privileges","no-new-privileges:true") for v in h["SecurityOpt"])
                 and 0 < h["Memory"] <= 256*1024**2 and 0 < h["PidsLimit"] <= 64
                 and 0 < h["NanoCpus"] <= 500000000, "sidecar_isolation")
            tmpfs = h.get("Tmpfs") or {}
            need(set(tmpfs) == {"/tmp"} and {"noexec","nosuid"} <= set(tmpfs["/tmp"].split(","))
                 and any(v in tmpfs["/tmp"].split(",") for v in ("size=16m","size=32m")),
                 "tmpfs_isolation")
            role_db = self.paths["bot" if is_bot else "site"]
            need(self.mount_sources[role]["/data"] == role_db.parent, "different_writer_volume")
            env = envmap(obj)
            prefix = "TELEGRAM_SUPPORT" if is_bot else "SUPPORT"
            need(env[prefix+"_STORE"] == "/data/support.db" and env[prefix+"_ENABLED"] == "true"
                 and not any("LIVE" in k for k in env), "sidecar_environment")
            if is_bot:
                need(env["TELEGRAM_SUPPORT_CONFIG"] == TG_CONFIG and not any("DSN" in k for k in env),
                     "bot_environment")
        for role in ("site", "bot"):
            old, new = (objects[role+"_"+v] for v in ("old", "new"))
            a, b = envmap(old), envmap(new)
            # Image-default PATH can change when the reviewed OCR rootfs is introduced.
            for k in ("PATH", "OMP_THREAD_LIMIT", "TESSDATA_PREFIX"):
                a.pop(k, None)
                b.pop(k, None)
            if role == "site":
                need(b.pop("SUPPORT_SOURCE_COMMIT") == plan["revision"], "site_revision")
                a.pop("SUPPORT_SOURCE_COMMIT", None)
                for dest in ("/run/secrets/provider.json", "/run/secrets/bridge.json"):
                    need(self.mount_sources["site_old"][dest] == self.mount_sources["site_new"][dest],
                         "site_secret_changed")
            need(a == b, "legacy_environment_changed")
        sources = [self.mount_sources["bot_"+v][TG_CONFIG] for v in ("old","new")]
        need(not sources[0].samefile(sources[1]), "old_config_would_be_replaced")
        a, b = (protected_file(path, {0,10001}, 16384) for path in sources)
        config_pair(a, b, plan["chat_id"], recovery=recovery)
        self.sources = sources
        self.config_pins = [self.fingerprint(c) for c in (a,b)]
        self.ident = (plan["chat_id"], a["bot_id"], a["owner_id"])
        key = b["gray"]["provider"].get("api_key") if isinstance(b["gray"]["provider"],dict) else None
        self.key_pin = hashlib.sha256(key.encode()).hexdigest() if isinstance(key,str) and key else None
        self.bridge_host = a["bridge"]["endpoint"].split("/")[2].split(":")[0]
        site_nets = objects["site_new"]["NetworkSettings"]["Networks"]
        need(self.bridge_host in (site_nets["ztapi_app"].get("Aliases") or [])
             and all(self.bridge_host not in (n.get("Aliases") or []) for k,n in site_nets.items()
                     if k != "ztapi_app"), "compatibility_alias_must_be_app_only")
        self.mock_passed = False
        self.db = self.paths["bot"]
        self.inode = (self.db.stat().st_dev, self.db.stat().st_ino)
        self.journal = CONTROL / ("cursor-"+self.ids["bot_old"])

    def terminal_baseline(self, capture=False):
        from gray_gates import fingerprint, inputs
        file = CONTROL/"terminal-baseline.json"
        identity = dict(old_id=self.ids["bot_old"],old_image=self.plan["images"]["bot_old"],inode=list(self.inode),
                        chat=self.ident[0],bot=self.ident[1])
        if capture:
            need(all(self.states(k) == ("old",) for k in ("site","bot")), "capture_requires_original_pair")
            obj = inspect(self.ids["bot_old"])
            local_lock(self.db.with_suffix(".db.runtime.lock"),obj["State"]["Pid"])
            offset, states = check_store(self.db,*self.ident,0,capture=True)
            record = {**identity,"floor":offset,"states":states}
            fd = os.open(file, os.O_CREAT | os.O_EXCL | os.O_NOFOLLOW | os.O_WRONLY, 0o600)
            with os.fdopen(fd,"w") as f:
                json.dump(record,f)
                f.flush()
                os.fsync(f.fileno())
            print("terminal_baseline_sha256="+fingerprint(record))
            return
        record = protected_file(file,{0},16*1024**2)
        need(fingerprint(record) == inputs(self)["terminal_baseline_sha256"]
             and all(record[k] == v for k,v in identity.items()), "terminal_baseline_changed")
        return record

    def states(self, role):
        return tuple(v for v in ("old","new") if live_state(inspect(self.ids[role+"_"+v])))

    def alias_owner(self, expected):
        active = parse(docker(["network","inspect","--format","{{json .Containers}}","ztapi_app"]))
        owners = []
        for cid, endpoint in active.items():
            need(re.fullmatch(HEX,cid), "unproven_app_endpoint")
            net = parse(docker(["container","inspect","--format",
                        '{{json (index .NetworkSettings.Networks "ztapi_app")}}',cid]))
            if self.bridge_host in [endpoint["Name"],*(net.get("Aliases") or []),*(net.get("DNSNames") or [])]:
                owners.append(cid)
        need(owners == ([expected] if expected else []), "ambiguous_active_bridge_alias")

    @staticmethod
    def fingerprint(config):
        return hashlib.sha256(json.dumps(config, sort_keys=True).encode()).digest()

    def check_config_pins(self, *, old_only=False):
        for path,pin in zip(self.sources[:1] if old_only else self.sources,self.config_pins):
            need(self.fingerprint(protected_file(path,{0,10001},16384)) == pin,"protected_config_drift")

    def store(self, idle=False):
        before = self.db.stat()
        need((before.st_dev, before.st_ino) == self.inode and self.db.resolve() == self.db, "database_replaced")
        versions = self.states("bot")
        lock = self.db.with_suffix(".db.runtime.lock")
        def snapshot():
            record = self.terminal_baseline()
            floor = record["floor"]
            if self.journal.exists():
                prev = protected_file(self.journal, {0}, 512)
                need(prev["inode"] == list(self.inode) and type(prev["floor"]) is int, "cursor_journal")
                floor = max(floor,prev["floor"])
            offset = check_store(self.db, *self.ident, floor, record["states"])
            with tempfile.NamedTemporaryFile(mode="w", dir=CONTROL, delete=False) as f:
                json.dump(dict(inode=self.inode, floor=offset), f)
                f.flush()
                os.fsync(f.fileno())
            os.replace(f.name, self.journal)
            fd = os.open(CONTROL, os.O_DIRECTORY)
            try:
                os.fsync(fd)
            finally:
                os.close(fd)
        if idle:
            need(not versions, "receiver_still_running")
            with exclusive(lock):
                snapshot()
        else:
            need(len(versions) == 1, "receiver_not_unique")
            obj = inspect(self.ids["bot_"+versions[0]])
            pid = obj["State"]["Pid"]
            need(Path("/proc", str(pid), "root/data/support.db").samefile(self.db), "runtime_store_drift")
            local_lock(lock, pid)
            snapshot()

    def stop(self, role, version):
        cid = self.ids[role+"_"+version]
        need(self.states(role) == (version,), "stop_topology")
        # No SIGKILL fallback. On client timeout never assume the daemon stopped the process.
        try:
            docker(["stop", "--timeout=-1", cid], timeout=100)
        except (subprocess.TimeoutExpired, OSError, Blocked) as err:
            raise Indeterminate("stop_result_unknown_manual_recheck") from err
        s = inspect(cid)
        need(not live_state(s) and s["State"]["Status"] == "exited", "incomplete_drain")

    def start(self, role, version):
        need(not self.states(role), "overlapping_consumer")
        if role == "site":
            self.alias_owner(None)
        if role == "bot":
            self.check_config_pins(old_only=version == "old")
            self.store(idle=True)
        key = role+"_"+version
        cid = self.ids[key]
        need(sidecar_binds(inspect(cid),role,version=="new") == self.mount_sources[key],"restart_bind_drift")
        try:
            docker(["start", cid], timeout=30)
        except (subprocess.TimeoutExpired, OSError, Blocked) as err:
            raise Indeterminate("start_result_unknown_manual_recheck") from err
        need(self.states(role) == (version,), "unexpected_start")
        need(sidecar_binds(inspect(cid),role,version=="new") == self.mount_sources[key],"started_bind_drift")

    def gate(self, phase):
        self.check_config_pins(old_only=phase in ("recovery","restored"))
        expected = {"pre": (("old",), ("old",)), "bridge": (("new",), ("old",)),
                    "drained": (("new",), ()), "post": (("new",), ("new",)),
                    "recovery": (("old",), None), "restored": (("old",), ("old",))}
        for role, allowed in zip(("site", "bot"), expected[phase]):
            versions = self.states(role)
            need(versions == allowed if allowed is not None else versions in ((), ("old",)),
                 "phase_topology_drift")
            for v in versions:
                key = role+"_"+v
                need(sidecar_binds(inspect(self.ids[key]),role,v=="new") == self.mount_sources[key],
                     "live_bind_drift")
                if role == "site":
                    self.alias_owner(self.ids[role+"_"+v])
                self.health(role, v)
        from gray_gates import local_gates
        local_gates(self, phase)

    def after_restore(self):
        from gray_gates import after_restore
        after_restore(self)

    def health(self, role, version):
        obj = inspect(self.ids[role+"_"+version])
        ip = ipaddress.IPv4Address(obj["NetworkSettings"]["Networks"]["ztapi_app"]["IPAddress"])
        need(any(ip in ipaddress.ip_network(cidr) for cidr in
                 ("10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16")), "nonprivate_health_target")
        deadline = time.monotonic()+35
        while time.monotonic() < deadline:
            conn = http.client.HTTPConnection(str(ip), 3013 if role == "bot" else 3012, timeout=2)
            try:
                conn.request("GET", "/healthz")
                r = conn.getresponse()
                if r.status == 200:
                    if role == "site":
                        return
                    status = parse(r.read(4097))
                    poll = status.get("poll", {})
                    if (status.get("enabled") is True and status.get("ok") is True and
                            poll.get("consecutive_failures") == 0 and poll.get("error_code", 0) != 409
                            and poll.get("last_success_at")):
                        return
            except (OSError, http.client.HTTPException):
                pass
            finally:
                conn.close()
            time.sleep(0.5)
        raise Blocked("sidecar_health")

    def route(self):
        if self.plan["reload_nginx"]:
            cid = self.ids["nginx"]
            docker(["exec", cid, "nginx", "-t"])
            docker(["exec", cid, "nginx", "-s", "reload"])


def check_image_pair(runtime, verification, revision):
    need(all(re.fullmatch("sha256:"+HEX, i) for i in (runtime, verification))
         and runtime != verification and re.fullmatch(r"[a-f0-9]{40}", revision), "candidate_image_pin")
    layers = []
    for image in (runtime, verification):
        obj = parse(docker(["image", "inspect", image]))[0]
        c = obj["Config"]
        need(obj["Id"] == image and obj["Os"] == "linux" and c["Labels"]["org.opencontainers.image.revision"] == revision
             and c["Entrypoint"] == ["/ztapi-telegram-support"] and c["User"] == "10001:10001"
             and not c.get("Volumes") and not c.get("Healthcheck") and not c.get("OnBuild")
             and all(s in ("PATH=/usr/bin:/bin", "OMP_THREAD_LIMIT=1") for s in c.get("Env", [])),
             "candidate_image_contract")
        layers.append(obj["RootFS"]["Layers"])
    a, b = layers
    need(a and b[:len(a)] == a and len(b) == len(a)+2, "verification_image_not_runtime_plus_tests")


def main():
    p = argparse.ArgumentParser(description=__doc__, allow_abbrev=False)
    sub = p.add_subparsers(dest="action", required=True)
    c = sub.add_parser("candidate", allow_abbrev=False)
    for field in ("runtime", "verification", "revision"):
        c.add_argument("--"+field, required=True)
    for action in ("baseline", "capture-terminals", "preflight", "cutover", "rollback"):
        s = sub.add_parser(action, allow_abbrev=False)
        if action in ("cutover","rollback"):
            s.add_argument("--confirm-revision", required=True)
    a = p.parse_args()
    need(sys.platform == "linux", "local_linux_required")
    if a.action == "candidate":
        check_image_pair(a.runtime, a.verification, a.revision)
        candidate(a.runtime, docker, mock_image=a.verification)
        return
    need(os.geteuid() == 0 and CONTROL.resolve(strict=True) == CONTROL and CONTROL.is_dir()
         and CONTROL.stat().st_uid == 0 and CONTROL.stat().st_mode & 0o077 == 0, "protected_control_dir")
    from gray_gates import PublicProbes
    with exclusive(CONTROL/"operation.lock", create=True), closing(PublicProbes()) as probes:
        h = Host(protected_file(CONTROL/"plan.json", {0}, 8192), recovery=a.action == "rollback",
                 public_probes=probes)
        if a.action == "capture-terminals":
            h.terminal_baseline(capture=True)
        elif a.action == "baseline":
            from gray_gates import core_baseline, inputs
            print("baseline_sha256="+core_baseline(h,inputs(h)))
        elif a.action == "preflight":
            need(all(h.states(k) == ("old",) for k in ("site","bot")), "preflight_topology")
            h.gate("pre")
            h.store()
        else:
            need(a.confirm_revision == h.plan["revision"], "revision_not_confirmed")
            if a.action == "rollback":
                rollback(h)
            else:
                from gray_gates import finance_state, inputs
                with exclusive(finance_state(inputs(h))/"finance.lock", shared=True):
                    switch(h)


if __name__ == "__main__":
    sys.modules["gray_release"] = sys.modules[__name__]
    try:
        main()
    except Blocked as err:
        sys.exit("BLOCKED: "+str(err))
    except Exception:
        sys.exit("BLOCKED: unavailable or invalid local dependency")
    print("OK: requested phase passed")
