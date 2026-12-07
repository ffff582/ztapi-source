"""On-demand Linux probes. All live inputs are local read-only sources or anonymous HTTPS."""
from contextlib import closing
from decimal import Decimal
import hashlib
import hmac
import http.client
import ipaddress
import json
import os
from pathlib import Path, PurePosixPath
import re
import secrets
import ssl
import stat
import subprocess
import sys
import time

import gray_release as g
from gray_release import need


def digest(raw):
    return hashlib.sha256(raw).hexdigest()


def file_bytes(path, limit):
    path = Path(path)
    need(path.is_absolute() and path.resolve(strict=True) == path, "noncanonical_evidence")
    with path.open("rb") as f:
        st = os.fstat(f.fileno())
        need(stat.S_ISREG(st.st_mode) and st.st_uid == 0 and not st.st_mode & 0o022
             and st.st_size <= limit, "unprotected_evidence")
        raw = f.read(limit+1)
    need(len(raw) <= limit, "oversized_evidence")
    return raw


def artifact(name, sha, limit=2**20):
    need(re.fullmatch(r"[a-z0-9-]+\.(json|jsonl)", name) and re.fullmatch(g.HEX, sha), "evidence_reference")
    raw = file_bytes(g.CONTROL/"evidence"/name, limit)
    need(digest(raw) == sha, "evidence_digest")
    return raw


def fingerprint(value):
    return digest(json.dumps(value,sort_keys=True,separators=(",",":"),allow_nan=False).encode())


def finance_gate(obj, revision, prepared, result):
    reader = dict(container_id=obj["Id"],image_id=obj["Image"],started_at=obj["State"]["StartedAt"])
    need(g.live_state(obj) and obj["Path"] == "/ztapi-finance" and result["phase"] == "active"
         and result["version"] == 1 and 0 <= time.time()-result["observed_at"] <= 30
         and result["reader"] == prepared["reader"] == reader and obj["Image"] != result["writer"]["image_id"]
         and obj["Config"]["Labels"].get("org.opencontainers.image.revision") == result["revision"] == revision,
         "upgraded_finance_not_serving")
    need(result["prepared_sha256"] == fingerprint(prepared)
         and re.fullmatch(g.HEX,result["historical_report_sha256"])
         and result["historical_report_sha256"] == prepared["historical_report_sha256"], "finance_history_drift")
    before, after = prepared["deployed_cases"], prepared["candidate_cases"]
    need(after == result["cases"] and set(before) == set(after) ==
         {"mixed","debit","no_write","legacy","missing","interrupted","not_sent"}, "finance_replay_set")
    need(len({row["call_id"] for row in after.values()}) == len(after), "finance_call_identity")
    for case,row in after.items():
        prev = before[case]
        need(re.fullmatch("[0-9a-f]{32}",row["call_id"]) and prev["call_id"] == row["call_id"],
             "finance_call_identity")
        if case in ("mixed","no_write","debit"):
            need(prev["coverage"] == "included" and row["coverage"] == "unknown"
                 and prev["write5m"] is None and prev["write1h"] is None
                 and [row[k] for k in ("input","read","write5m","write1h","output")] ==
                 ([16,3,0,0,17] if case=="no_write" else [28,3,5,7,17]), "finance_dedup_or_dimensions")
        if case in ("missing","interrupted"):
            need(row["status"] == "unconfirmed" and row["amount"] is None, "finance_unknown_as_zero")
        elif case == "not_sent":
            need(row["status"] == "confirmed" and Decimal(row["amount"]) == 0, "finance_nondispatch")
        else:
            need(row["status"] == ("confirmed" if case=="debit" else "estimate")
                 and Decimal(row["amount"]) == Decimal({"mixed":"0.00008288","no_write":"0.00006216",
                     "debit":"0.00009","legacy":"0.003"}[case]), "finance_quote_or_debit")


def finance_state(cfg):
    state = Path(cfg["finance_state"])
    need(state.is_absolute() and state.resolve(strict=True) == state and state.is_dir()
         and state.stat().st_uid == 0 and stat.S_IMODE(state.stat().st_mode) == 0o700,
         "untrusted_finance_state")
    return state


def local_finance(h, cfg):
    state = finance_state(cfg)
    prepared = g.protected_file(state/"prepared.json",{0},64*1024)
    need(fingerprint(prepared) == cfg["finance_prepared_sha256"], "finance_replay_not_pinned")
    scripts = cfg["finance_verifier_sha256"]
    need(set(scripts) == {"gray_finance.py","gray_finance_cases.py","release.py","gray_paths.py"},
         "finance_verifier_inputs")
    for name, sha in scripts.items():
        need(digest(file_bytes(Path(__file__).resolve().with_name(name),1024**2)) == sha,
             "finance_verifier_changed")
    proc = subprocess.run([sys.executable,"-E","-s","-B",str(Path(__file__).with_name("gray_finance.py")),
        "verify","--state",str(state)],stdin=subprocess.DEVNULL,stdout=subprocess.PIPE,
        stderr=subprocess.DEVNULL,timeout=90,env={"PATH":"/usr/bin:/bin","HOME":"/nonexistent"})
    need(proc.returncode == 0 and len(proc.stdout) <= 32768, "finance_route_verification_failed")
    result = g.parse(proc.stdout)
    obj = g.inspect(h.ids["finance"])
    finance_gate(obj,h.plan["revision"],prepared,result)
    need(result["main"]["container_id"] == h.ids["main"] and result["nginx"]["container_id"] == h.ids["nginx"],
         "finance_core_drift")
    sources = g.finance_reader_binds(obj,h.plan["revision"])
    for role, dest in (("site","/support"),("bot","/telegram-support")):
        need(sources[dest] == h.paths[role].parent, "finance_reader_mount_drift")


def systemctl(*args):
    r = subprocess.run(["/usr/bin/systemctl", *args], stdin=subprocess.DEVNULL, stdout=subprocess.PIPE,
                       stderr=subprocess.DEVNULL, timeout=8, env={"PATH":"/usr/bin:/bin","LANG":"C"})
    need(r.returncode == 0, "monitor_unit_unavailable")
    return r.stdout


def journal_status(row,unit,invocation,age,*,now):
    timestamp = int(row["__REALTIME_TIMESTAMP"])
    need(row["_SYSTEMD_UNIT"] == unit and row["_SYSTEMD_INVOCATION_ID"] == invocation
         and 0 <= now-timestamp/1e6 <= age and 5 <= int(row["PRIORITY"]) <= 7, "monitor_error_or_stale")
    msg = row["MESSAGE"]
    need(isinstance(msg,str) and len(msg) <= 16384 and not re.search(r"\b(?:error|failed|failure|fatal|traceback)\b",
         msg,re.I), "monitor_error_message")
    need(re.findall(r"(?<![\w-])unresolved=([0-9]+)(?=$|[\s,;])",msg) == ["0"]
         and re.findall(r"(?<![\w-])withheld_models=(\[[^\]]*\])(?=$|[\s,;])",msg) == ["[]"],
         "monitor_latest_summary")
    return dict(unit=unit,invocation=invocation,timestamp_us=timestamp,unresolved=0,withheld_models=[])


def monitor_baseline(age):
    need(type(age) is int and 0 < age <= 900, "monitor_max_age")
    unit_hashes = []
    observed = []
    for unit in ("ztapi-xc-margin@claude-max.service","ztapi-xc-margin@gpt-plus.service"):
        need(systemctl("is-active",unit).strip() == b"active", "monitor_not_active")
        unit_hashes.append(digest(systemctl("cat",unit)))
        get_id = lambda: systemctl("show","-p","InvocationID","--value",unit).strip().decode("ascii")
        inv = get_id()
        need(re.fullmatch(r"[a-f0-9]{32}",inv) and int(inv,16), "monitor_invocation_id")
        r = subprocess.run(["/usr/bin/journalctl","--no-pager","--quiet","-u",unit,"-o","json",
            "--since","@"+str(int(time.time())-age),"-n","1","_SYSTEMD_INVOCATION_ID="+inv],
            stdin=subprocess.DEVNULL,stdout=subprocess.PIPE,stderr=subprocess.DEVNULL,timeout=8,
            env={"PATH":"/usr/bin:/bin","LANG":"C"})
        need(r.returncode == 0 and len(r.stdout.splitlines()) == 1 and len(r.stdout) <= 65536,
             "missing_latest_monitor_record")
        observed.append(journal_status(g.parse(r.stdout),unit,inv,age,now=time.time()))
        need(get_id() == inv and systemctl("is-active",unit).strip() == b"active","monitor_invocation_changed")
    # Only summarized witness metadata; never persist the original journal MESSAGE.
    fd = os.open(g.CONTROL/"monitor-observations.jsonl",os.O_APPEND|os.O_WRONLY|os.O_CREAT|os.O_NOFOLLOW,0o600)
    with os.fdopen(fd,"a") as f:
        st = os.fstat(f.fileno())
        need(stat.S_ISREG(st.st_mode) and st.st_uid == 0 and st.st_nlink == 1 and not st.st_mode & 0o077,
             "unprotected_local_witness")
        f.write(json.dumps(observed)+"\n")
    return unit_hashes


# Only paths explicitly designated for this release belong here; no directory discovery.
ATTESTATION_PATHS = ("/opt/ztapi/releases/glm53-flash-20261111-r1/cost/attestation.json",)


def stat_named_file(name):
    need(name in ATTESTATION_PATHS, "attestation_path_unconfirmed")
    p = PurePosixPath(name)
    need(p.is_absolute() and str(p) == name and ".." not in p.parts, "invalid_attestation_pin")
    flags = os.O_PATH | os.O_DIRECTORY | os.O_NOFOLLOW
    fd = os.open(p.anchor,flags)
    try:
        for component in p.parts[1:-1]:
            child = os.open(component,flags,dir_fd=fd)
            os.close(fd)
            fd = child
        return os.stat(p.name,dir_fd=fd,follow_symlinks=False)
    finally:
        os.close(fd)


def attestation_metadata(names):
    need(ATTESTATION_PATHS and type(names) is list and all(type(n) is str for n in names)
         and sorted(names) == sorted(ATTESTATION_PATHS), "attestation_inventory_not_authorized")
    rows = []
    for name in ATTESTATION_PATHS:
        st = stat_named_file(name)
        need(stat.S_ISREG(st.st_mode), "attestation_not_regular")
        rows.append([name,dict(dev=st.st_dev,inode=st.st_ino,size=st.st_size,
                               mtime_ns=st.st_mtime_ns,mode=st.st_mode)])
    return rows


def core_baseline(h, cfg):
    snap = {"attestations":attestation_metadata(cfg["attestations"]),
            "units": monitor_baseline(cfg["monitor_max_age_seconds"]), "core": [], "files": []}
    for k,name in (("main","/ztapi-server-1"),("nginx","/ztapi-nginx-1"),("finance",None)):
        obj = g.inspect(h.ids[k])
        need(g.live_state(obj) and (not name or obj["Name"] == name), "core_unhealthy")
        snap["core"].append([obj["Id"],obj["Image"],obj["State"]["StartedAt"],obj["RestartCount"]])
        if k != "nginx":
            continue
        root = Path("/proc",str(obj["State"]["Pid"]),"root")
        # Small release markers only, never walk the live static bundle.
        for key in ("etc/nginx/nginx.conf","etc/nginx/conf.d/default.conf",
                    "usr/share/nginx/public/index.html","usr/share/nginx/admin/index.html"):
            p = root/key
            need(p.is_file() and not p.is_symlink(), "unproven_asset_identifier")
            with p.open("rb") as f:
                raw = f.read(1024**2+1)
            need(len(raw) <= 1024**2,"oversized_release_marker")
            snap["files"].append([key,digest(raw)])
    return digest(json.dumps(snap, sort_keys=True).encode())


class PublicProbes:
    """Own at most one anonymous HTTP/1.1 connection per approved domain."""

    def __init__(self):
        self.connections = {}

    def _close(self, host):
        conn = self.connections.pop(host, None)
        if conn is not None:
            try:
                conn.close()
            except OSError:
                pass

    def close(self):
        for host in tuple(self.connections):
            self._close(host)

    def request(self, host, method, path, *, expected, limit, body=None, headers=None):
        # Only fixed, anonymous read-only probes use this method, including the denial POST.
        for delay in (1.2, 2.4, 3.6, None):
            try:
                conn = self.connections.get(host)
                if conn is None:
                    conn = self.connections[host] = http.client.HTTPSConnection(host, timeout=6)
                conn.request(method, path, body, {"Connection": "keep-alive", **(headers or {})})
                with closing(conn.getresponse()) as response:
                    if response.status != expected:
                        self._close(host)
                        return response.status, b""
                    raw = response.read(limit + 1)
                    if len(raw) > limit:
                        self._close(host)
                    elif response.length:
                        # HTTPResponse.read(amt) may silently return a short Content-Length body.
                        raise http.client.IncompleteRead(b"")
                    return response.status, raw
            except (ssl.SSLError, http.client.HTTPException, OSError):
                self._close(host)
                if delay is None:
                    raise g.Blocked("public_probe_transport_error") from None
                time.sleep(delay)


def public_gates(hosts, routed_host, probes=None):
    if probes is None:
        with closing(PublicProbes()) as scoped:
            return public_gates(hosts, routed_host, scoped)

    need(len(hosts) == len(set(hosts)) == 2, "public_domain_inventory")
    need(routed_host in hosts, "unapproved_site_route")
    for host in hosts:
        need(re.fullmatch(r"(?:[a-z0-9-]+\.)+[a-z]{2,24}",host), "invalid_public_domain")
        limit = 4*1024**2
        status, raw = probes.request(host, "GET", "/api/pricing", expected=200, limit=limit,
                                     headers={"Accept": "application/json"})
        need(status == 200 and len(raw) <= limit, "public_pricing_unavailable")
        doc = g.parse(raw)
        data = doc.get("data")
        need(doc.get("success") is True and isinstance(data,list) and len(data) == 29
             and all(isinstance(r,dict) and isinstance(r.get("model_name"),str)
                     and r["model_name"].strip() for r in data)
             and len({r["model_name"] for r in data}) == 29
             and all(r.get("connectivity_status") in ("green", "standby", "gray") for r in data)
             and any(r["connectivity_status"] == "green" for r in data),
             "public_lights_changed")
        status, _ = probes.request(host, "POST", "/internal/telegram-support", expected=404,
                                   limit=65536, body=b"{}", headers={"Content-Type": "application/json"})
        need(status == 404, "internal_bridge_exposed")
    status, _ = probes.request(routed_host, "GET", "/api/support/config", expected=401, limit=65536)
    need(status == 401, "original_site_route_unavailable")


def ip_on(obj, network):
    ip = ipaddress.IPv4Address(obj["NetworkSettings"]["Networks"][network]["IPAddress"])
    need(any(ip in ipaddress.ip_network(n) for n in ("10.0.0.0/8","172.16.0.0/12","192.168.0.0/16")),
         "unexpected_network")
    return str(ip)


def reader_query(cid, options, sql):
    return g.docker(["exec","-i",cid,"mysql","--defaults-extra-file=/dev/stdin","--protocol=TCP",
                     "-h","127.0.0.1","--connect-timeout=4","--batch","--skip-column-names",
                     "ztapi","-e",sql.decode("ascii")],data=options,timeout=12)


def reader_probe(h, site):
    # Reuse the exact site's read principal, not root. No env, argv, disk copy, or result rows.
    dsn = g.envmap(site)["SUPPORT_READ_DSN"]
    m = re.fullmatch(r"([A-Za-z0-9_]+):([^\r\n\x00]+)@tcp\(([a-zA-Z0-9_-]+):3306\)/(ztapi)\?[^\r\n]+",dsn)
    need(m, "unsupported_reader_dsn")
    user, pw, hostname, db = m.groups()
    mysql = g.inspect(h.ids["mysql"])
    network = mysql["NetworkSettings"]["Networks"]["ztapi_data"]
    need(g.live_state(mysql) and hostname in [mysql["Name"].lstrip("/"),*(network.get("Aliases") or [])],
         "reader_source_identity")
    need(mysql["Name"] == "/ztapi-mysql-1", "wrong_mysql_container")
    need(user.lower() != "root", "administrative_reader_forbidden")
    escaped = pw.replace("\\","\\\\").replace('"','\\"')
    options = ('[client]\nuser='+user+'\npassword="'+escaped+'"\n').encode()
    def query(sql):
        return reader_query(h.ids["mysql"],options,sql)
    # Loopback must resolve to the same wildcard grant principal as the site, not user@localhost.
    need(query(b"SELECT CURRENT_USER();").strip() == (user+"@%").encode(),"reader_principal_drift")
    lines = query(b"SHOW GRANTS;").upper().splitlines()
    need(lines and any(s.startswith(b"GRANT SELECT") for s in lines)
         and all(s.startswith((b"GRANT USAGE ON ",b"GRANT SELECT ON ",b"GRANT SELECT ("))
                 and b"WITH GRANT OPTION" not in s and not re.search(rb"\),\s*(?!SELECT\b)[A-Z]+\s",s)
                 for s in lines), "reader_privilege_baseline")
    statements = Path(__file__).with_name("gray_reader_probe.sql").read_bytes().split(b";")
    for sql in statements[1:-2]:
        table = re.fullmatch(rb"\s*SELECT [a-z_,\s]+ FROM ([a-z_]+) LIMIT 0",sql,re.I)
        need(table is not None, "reader_probe_invalid")
        code = "reader_select_failed:"+table[1].decode()
        try:
            out = query(b"START TRANSACTION READ ONLY;"+sql+b";ROLLBACK;")
        except g.Blocked:
            raise g.Blocked(code) from None
        need(not out.strip(),code)


def bridge_gate(h, site, sandbox_id):
    need(type(sandbox_id) is int and 0 < sandbox_id < 2**63 and sandbox_id not in h.ident, "sandbox_identity")
    aliases = site["NetworkSettings"]["Networks"]["ztapi_app"].get("Aliases") or []
    need(h.bridge_host in [site["Name"].lstrip("/"), *aliases], "old_bridge_dns_missing")
    cfg = g.protected_file(h.sources[0],{0,10001},16384)
    raw = json.dumps({"action":"binding_status","telegram_id":sandbox_id},separators=(",",":")).encode()
    path = "/internal/telegram-support"
    stamp, nonce = str(int(time.time())), secrets.token_hex(16)
    sig = hmac.new(bytes.fromhex(cfg["bridge"]["secret"]), (stamp+"\n"+nonce+"\nPOST\n"+path+"\n").encode()+raw,
                   hashlib.sha256).hexdigest()
    with closing(http.client.HTTPConnection(ip_on(site,"ztapi_app"),3012,timeout=4)) as conn:
        conn.request("POST",path,raw,{"Content-Type":"application/json","X-ZTAPI-Telegram-Timestamp":stamp,
                     "X-ZTAPI-Telegram-Nonce":nonce,"X-ZTAPI-Telegram-Signature":sig})
        r = conn.getresponse()
        need(r.status == 200, "old_hmac_protocol")
        doc = g.parse(r.read(4097))
        need(doc["success"] is True and doc["data"]["bound"] is False, "reserved_sandbox_not_unbound")


def inputs(h):
    raw = file_bytes(g.CONTROL/"release-inputs.json",16384)
    need(digest(raw) == h.plan["release_inputs"], "release_inputs_changed")
    return g.parse(raw)


def image_provenance(proof, revision, run_ids, images, mock):
    need(proof["revision"] == revision and proof["ci_run_ids"] == run_ids and
         proof["image_ids"] == {"site_new":images["site_new"],"bot_new":images["bot_new"],"verification":mock},
         "ci_artifact_mismatch")


def verify_ci(run,jobs,repo,sha,workflow_id,run_id):
    required = {"media-commercial-gates","commercial-finance","financial-integrity","usdt-settled-replay",
                "health-integrity"}
    need(type(run_id) is int and run_id > 0 and type(workflow_id) is int and workflow_id > 0
         and run["id"] == run_id and run["workflow_id"] == workflow_id and run["head_sha"] == sha
         and run["repository"]["full_name"] == repo and run["status"] == "completed"
         and run["conclusion"] == "success" and run["path"] == ".github/workflows/ztapi-financial-ci.yml",
         "finance_workflow_mismatch")
    rows = jobs["jobs"]
    need(len(rows) == jobs["total_count"] == len(required) and {j["name"] for j in rows} == required
         and len({j["id"] for j in rows}) == len(rows) and all(j["head_sha"] == sha and j["id"] > 0
             and j["run_id"] == run_id and j["status"] == "completed" and j["conclusion"] == "success"
             for j in rows), "incomplete_finance_jobs")


def verify_export(raw, ref, repo, release, source):
    path = "PUBLIC-SOURCE-MANIFEST.json"
    need(re.fullmatch("[0-9a-f]{40}",source) and source != release
         and ref["path"] == path and ref["type"] == "file" and ref["size"] == len(raw)
         and ref["url"] == "https://api.github.com/repos/"+repo+"/contents/"+path+"?ref="+source
         and ref["sha"] == hashlib.sha1(b"blob "+str(len(raw)).encode()+b"\0"+raw).hexdigest(),
         "source_manifest_not_at_public_sha")
    doc = g.parse(raw)
    need(doc["schema_version"] == 1 and doc["release_commit"] == release
         and doc["source_repository"] == "https://github.com/"+repo and doc["files"], "source_export_mismatch")


def release_ci(h,cfg):
    proofs = cfg["proofs"]
    repos, run_ids = [], []
    for scope,sha in (("private-ci",h.plan["revision"]),("public-ci",cfg["source_revision"])):
        run = g.parse(artifact(scope+".json",proofs[scope]))
        job_name = scope+"-jobs"
        jobs = g.parse(artifact(job_name+".json",proofs[job_name],8*1024**2))
        verify_ci(run,jobs,cfg[scope+"_repository"],sha,cfg[scope+"_workflow_id"],cfg[scope+"_run_id"])
        repos.append(run["repository"]["id"])
        run_ids.append(run["id"])
    need(len(set(repos)) == 2, "independent_repositories")
    raw = artifact("public-manifest.json",proofs["public-manifest"],16*1024**2)
    ref = g.parse(artifact("public-manifest-ref.json",proofs["public-manifest-ref"],4*1024**2))
    verify_export(raw,ref,cfg["public-ci_repository"],h.plan["revision"],cfg["source_revision"])
    image_provenance(g.parse(artifact("images.json",proofs["images"])),h.plan["revision"],
                     run_ids,h.plan["images"],cfg["verification_image"])


def legacy_selector(h,cfg):
    if getattr(h,"legacy_checked",False) or not h.terminal_baseline()["states"]["delivery_unknown"]:
        return
    witness = g.parse(artifact("legacy-selector.json",cfg["proofs"]["legacy-selector"]))
    image = h.plan["images"]["bot_old"]
    obj = g.parse(g.docker(["image","inspect",image]))[0]
    need(obj["Id"] == witness["image_id"] == image and re.fullmatch("[0-9a-f]{40}",witness["revision"])
         and obj["Config"]["Labels"]["org.opencontainers.image.revision"] == witness["revision"],
         "legacy_selector_source_not_bound")
    test = g.CONTROL/"legacy-telegram.test"
    need(test.resolve(strict=True) == test and test.is_file() and test.stat().st_uid == 0
         and stat.S_IMODE(test.stat().st_mode) == 0o555 and test.stat().st_size < 512*1024**2,
         "legacy_selector_artifact")
    with test.open("rb") as f:
        sha = hashlib.sha256()
        for chunk in iter(lambda: f.read(1024**2), b""):
            sha.update(chunk)
    need(sha.hexdigest() == witness["test_sha256"], "legacy_selector_binary_drift")
    for name in ("TestPollAmbiguousStatusIsNotResentAfterRestart","TestPollCrashDuringDispatchIsNotReplayed"):
        out = g.docker(["run","--rm","--pull=never","--network=none","--read-only","--no-healthcheck",
                    "--security-opt=no-new-privileges","--cap-drop=ALL","--cpus=0.5","--pids-limit=64",
                    "--memory=256m","--user=10001:10001","--log-driver=none",
                    "--tmpfs=/tmp:rw,noexec,nosuid,nodev,size=32m",
                    "--mount","type=bind,src="+str(test)+",dst=/legacy.test,readonly",
                    "--entrypoint=/legacy.test",image,"-test.v","-test.timeout=30s","-test.run=^"+name+"$"],timeout=45)
        need(b"--- PASS: "+name.encode()+b" (" in out and out.splitlines()[-1:] == [b"PASS"],
             "old_selector_may_replay_unknown")
    h.legacy_checked = True


def local_gates(h, phase):
    cfg = inputs(h)
    legacy_selector(h,cfg)
    site = g.inspect(h.ids["site_"+h.states("site")[0]])
    bridge_gate(h,site,cfg["unbound_sandbox_id"])
    if phase in ("restored","recovery"):
        return  # Original data, receiver and HMAC safety are mandatory; external health is not.
    if phase == "pre" and not h.mock_passed:
        release_ci(h,cfg)
        runtime = h.plan["images"]["bot_new"]
        g.check_image_pair(runtime,cfg["verification_image"],h.plan["revision"])
        g.candidate(runtime,g.docker,mock_image=cfg["verification_image"])
        h.mock_passed = True
    need(core_baseline(h,cfg) == h.plan["baseline"], "protected_baseline_drift")
    public_gates(cfg["domains"],cfg["support_domain"],h.public_probes)
    reader_probe(h,site)
    local_finance(h,cfg)
    supplier_gate(h,cfg)
    need(h.mock_passed, "isolated_candidate_missing")


def supplier_gate(h,cfg):
    token = g.parse(artifact("token-scope.json", cfg["proofs"]["token-scope"]))
    need(h.key_pin and token["token_id"] == 129 and token["credential_sha256"] == h.key_pin
         and token["allowed_groups"] == ["claude-max"] and token["allowed_models"] == ["claude-haiku-5-5"]
         and token["cash_unit"] in ("USD","USDT") and 0 < Decimal(token["hard_limit"]) <= 10
         and token["enabled"] is True and 0 <= time.time()-token["verified_at"] <= 900,
         "dedicated_supplier_cap_not_verified")


def after_restore(h):
    # Never feed external failures back into the recovery state machine.
    def advisory(label, probe):
        try:
            probe()
        except Exception:
            print("WARNING: old receiver restored; check "+label, file=sys.stderr)

    def route():
        if h.plan["reload_nginx"]:
            obj = g.inspect(h.ids["nginx"])
            need(obj["Id"] == h.ids["nginx"] and obj["Name"] == "/ztapi-nginx-1" and g.live_state(obj),
                 "core_identity")
            h.route()

    def baseline():
        need(core_baseline(h,inputs(h)) == h.plan["baseline"], "protected_baseline_drift")

    def public():
        cfg = inputs(h)
        public_gates(cfg["domains"],cfg["support_domain"],h.public_probes)

    def supplier():
        a,b = (g.protected_file(p,{0,10001},16384) for p in h.sources)
        g.config_pair(a,b,h.ident[0])
        supplier_gate(h,inputs(h))

    for name, probe in (("nginx_route",route),("protected_baseline",baseline),("public_routes",public),
                        ("finance",lambda: local_finance(h,inputs(h))),("supplier",supplier)):
        advisory(name,probe)
