"""Finance report/export gray handoff; run locally on an authorized Linux Docker host only.

In a fresh root-owned mode-0700 directory provide plan.json (0600):
{revision, candidate_image, writer_id, writer_image, main_id, nginx_id, nginx_sha256, month}.
Use full container IDs, sha256: image IDs, full revision and a closed YYYY-MM. A real complete
invoice is NOT required. After independent CI/artifact approval run prepare, then activate --confirm SHA.
verify returns fresh E-facing identity evidence bound to prepared.json. Rollback --confirm SHA
only restores read routing. Other sidecars, token attestation and CI remain independent gates.
Use the same --state directory for all actions. Keep it and its private SQLite backups.
No production user session is required or used. Authenticated numbers are from isolated shadows
with a synthetic main source; these are not a verification of the live customer ledger.
On production only local process identity, protected mounts, actual proxy upstream and anonymous
denial are verified. After dedicated-token use, keep the corrected finance reader on bot rollback.
"""
import argparse
from contextlib import contextmanager
import hashlib
import ipaddress
import json
import os
from pathlib import Path
import re
import stat
import subprocess
import sys
import time

import release
from gray_finance_cases import (ACTOR, check_cases, fingerprint, history_digest, history_ids, invoice_copy, need,
                                safe_for_legacy_reader, seed, snapshot, synthetic_source)


HEX = r"[0-9a-f]{64}"
IMAGE = "sha256:"+HEX
NAME = r"ztapi-finance(?:-[a-z0-9]+)*"
ADMIN = "admin.ztapi.vip"
PREFIX = "/api/admin/finance-reporting/"
DB = {"/data":"finance.db", "/support":"support.db", "/telegram-support":"support.db"}
RO_STORE = "file:/data/finance.db?mode=ro&_pragma=query_only(1)"
STATE_VERSION = 1
WITNESS_HEADER = b"X-ZTAPI-Gray-Read-Probe"


def digest(raw):
    return hashlib.sha256(raw).hexdigest()


def encoded(value):
    return json.dumps(value, sort_keys=True, separators=(",", ":"), allow_nan=False).encode()


def history_stream(report):
    rows=report["customer_service_costs"]
    # No customer names, conversation content, amounts or real call IDs leave
    # the protected host. Digest the entire canonical report AND individual rows.
    return b"".join(encoded(v)+b"\n" for v in [
        {"month_report_sha256":history_digest(report)},
        *({"row_sha256":fingerprint(r)} for r in rows),
    ])


def file_digest(path):
    h=hashlib.sha256()
    with path.open("rb") as f:
        for chunk in iter(lambda:f.read(1024**2),b""):
            h.update(chunk)
    return h.hexdigest()


def snapshot_hash(paths):
    return fingerprint({dst:file_digest(Path(val[0])/DB.get(dst,"source.db")) for dst,val in paths.items()})




def parse(raw):
    def unique(pairs):
        obj = dict(pairs)
        need(len(obj)==len(pairs), "duplicate_json_key")
        return obj
    return json.loads(raw, object_pairs_hook=unique)


def pinned(plan):
    keys = {"revision","candidate_image","writer_id","writer_image","main_id","nginx_id","nginx_sha256","month"}
    need(set(plan)==keys and all(isinstance(x,str) for x in plan.values()), "plan_fields")
    for k in ("writer_id","main_id","nginx_id","nginx_sha256"):
        need(re.fullmatch(HEX,plan[k]), "plan_id")
    need(len({plan[k] for k in ("writer_id","main_id","nginx_id")})==3 and
         re.fullmatch(IMAGE,plan["candidate_image"]) and re.fullmatch(IMAGE,plan["writer_image"])
         and plan["candidate_image"]!=plan["writer_image"] and re.fullmatch("[0-9a-f]{40}",plan["revision"])
         and re.fullmatch(r"20\d\d-(0[1-9]|1[0-2])",plan["month"]), "plan_pins")


def snippet(name):
    need(re.fullmatch(NAME,name), "upstream_name")
    return "".join(f"        if ($uri = {PREFIX}{kind}) {{ set $ztapi_finance http://{name}:3011; }}\n"
                   for kind in ("report","export")).encode()


def witness_text(witness):
    ip,nonce=witness
    need(str(ipaddress.IPv4Address(ip))==ip and re.fullmatch("[0-9a-f]{32}",nonce),"probe_binding")
    # Never disclose an internal address. Only echo an opaque caller-supplied
    # challenge when the actual response came from the exact expected IP:port.
    mapping=(f'map "$http_x_ztapi_gray_read_probe|$upstream_addr" $gray_finance_proof {{\n'
             f'    default "";\n    "{nonce}|{ip}:3011" "{nonce}";\n}}\n').encode()
    header=b"    add_header "+WITNESS_HEADER+b" $gray_finance_proof always;\n"
    return mapping,header


def render(raw, old, new, witness=None):
    need(re.fullmatch(NAME,old) and old!=new and b"\r" not in raw, "route_input")
    anchor = f"        set $ztapi_finance http://{old}:3011;\n".encode()
    prefix = b"    location ^~ /api/admin/finance-reporting/ {\n"
    need(raw.count(prefix)==1 and raw.count(b"/api/admin/finance-reporting/")==1 and
         raw.count(anchor)==1 and raw.count(b"set $ztapi_finance ")==1, "ambiguous_route")
    start = raw.index(prefix)
    server = raw.rfind(b"server {\n",0,start)
    head = raw[server:start]
    need(server>=0 and b"\n}\n" not in head and re.findall(rb"(?m)^\s*server_name (.*);$",head)
         ==[b"admin.ztapi.vip"], "non_admin_route")
    end = raw.find(b"\n    }", start)
    block = raw[start+len(prefix):end]+b"\n"
    need(end>start and anchor in block and block.count(b"        proxy_pass $ztapi_finance;\n")==1
         and block.index(anchor)<block.index(b"proxy_pass") and
         all(re.fullmatch(rb"        (?:resolver|set|proxy_pass|proxy_http_version|proxy_set_header|proxy_read_timeout|client_max_body_size) [^{};\n]+;",l)
             for l in block.splitlines()), "unsupported_route_shape")
    result=raw.replace(anchor,anchor+snippet(new),1)
    if witness:
        mapping,header=witness_text(witness)
        admin=b"    server_name admin.ztapi.vip;\n"
        # Add at the same level as the site's existing headers, never shadow
        # inherited security headers at the location/if level.
        stop=raw.find(b"\n}",start)
        need(raw.count(admin)==1 and stop>=0 and re.search(rb"(?m)^    add_header ",raw[server:stop])
             and b"$gray_finance_proof" not in raw and WITNESS_HEADER.lower() not in raw.lower(),
             "unsupported_admin_header_inheritance")
        result=mapping+result.replace(admin,admin+header,1)
    return result


def restore(raw, old, new, witness=None):
    marker = snippet(new)
    need(raw.count(marker)==1, "unowned_gray_route")
    clean = raw.replace(marker,b"",1)
    if witness:
        mapping,header=witness_text(witness)
        need(clean.count(mapping)==clean.count(header)==1,"gray_probe_modified")
        clean=clean.replace(mapping,b"",1).replace(header,b"",1)
    need(render(clean,old,new,witness)==raw, "gray_route_modified")
    return clean


def transition(host, forward):
    host.check(forward)
    original = host.config()
    if forward:
        changed = render(original,host.old,host.new,host.witness)
        host.routed(host.old)
        host.compare_live()
    else:
        host.can_restore()
        # Recover even if the process died after atomic rename but before reload.
        if snippet(host.new) not in original:
            render(original,host.old,host.new)
            host.reload()
            host.routed(host.old)
            return
        changed = restore(original,host.old,host.new,host.witness)
    host.check(forward)
    host.replace(original,changed)
    try:
        host.reload()
        if forward:
            return host.verify()
        host.routed(host.old)
    except Exception:
        if forward:
            # Never clobber an operator's intervening modification. SQL backups
            # are forensic artifacts, not rollback input.
            need(host.config()==changed,"config_drift_manual_recovery")
            host.can_restore()
            host.replace(changed,original)
            host.reload()
            host.routed(host.old)
        raise


def command(args, data=b"", timeout=35):
    proc = subprocess.run(args,input=data,stdout=subprocess.PIPE,stderr=subprocess.DEVNULL,
                          timeout=timeout,env={"PATH":"/usr/bin:/bin","HOME":"/nonexistent",
                                               "DOCKER_CONFIG":"/nonexistent"})
    need(proc.returncode==0, "local_command_failed")
    return proc.stdout


def docker(*args,data=b"",timeout=35):
    return command(["/usr/bin/docker","--host=unix:///var/run/docker.sock",*args],data,timeout)


def obj(kind, ident):
    items=parse(docker(kind,"inspect",ident))
    need(len(items)==1 and items[0]["Id"]==ident,"docker_identity")
    return items[0]


def identity(o):
    need(o["State"]["Status"]=="running" and not o["State"]["Restarting"] and not o["State"]["Paused"],
         "container_not_running")
    return dict(container_id=o["Id"],image_id=o["Image"],started_at=o["State"]["StartedAt"])


def private_ip(o):
    ip = ipaddress.IPv4Address(o["NetworkSettings"]["Networks"]["ztapi_app"]["IPAddress"])
    need(any(ip in ipaddress.ip_network(s) for s in ("10.0.0.0/8","192.168.0.0/16","172.16.0.0/12")),
         "nonlocal_report_endpoint")
    return str(ip)


def mounts(o, reader, shadow=False):
    entries = {m["Destination"]:m for m in o["Mounts"] if m["Type"]!="tmpfs"}
    stores={**DB,"/synthetic":"source.db"} if shadow else DB
    need(set(entries)==set(stores),"finance_mounts")
    result = {}
    for dst,filename in stores.items():
        m=entries[dst]
        need(m["Type"]=="bind" and m["RW"] is (not reader and dst=="/data"),"finance_mount_mode")
        path=Path(m["Source"])/filename
        st=path.stat()
        need(path.resolve(strict=True)==path and stat.S_ISREG(st.st_mode) and
             Path("/proc",str(o["State"]["Pid"]),"root"+dst,filename).samefile(path),"mounted_db_drift")
        result[dst]=(str(path.parent),st.st_dev,st.st_ino)
    need(len({v[1:] for v in result.values()})==len(stores),"aliased_databases")
    return result


def values(o):
    pairs=[s.split("=",1) for s in o["Config"]["Env"]]
    env=dict(pairs)
    need(len(env)==len(pairs),"duplicate_env")
    return env


def reader_env(writer, revision):
    # Only the live finance *service* needs its existing DSN and verification
    # key. Do not propagate any incidental operator or third-party credentials.
    allowed={"PATH","TZ","GOMEMLIMIT","GOMAXPROCS","FINANCE_READ_DRIVER","FINANCE_READ_DSN",
             "FINANCE_STORE","FINANCE_LISTEN","FINANCE_ADMIN_ORIGIN","FINANCE_SUPPORT_STORE",
             "FINANCE_TELEGRAM_SUPPORT_STORE","FINANCE_REPORT_ONLY","ZTAPI_SESSION_SIGNING_KEY"}
    env = {k:writer[k] for k in allowed if k in writer}
    need(env["FINANCE_STORE"]=="/data/finance.db" and env["FINANCE_READ_DRIVER"]=="mysql" and
         env["FINANCE_LISTEN"]==":3011" and env["FINANCE_ADMIN_ORIGIN"]=="https://"+ADMIN and
         env["FINANCE_SUPPORT_STORE"]=="/support/support.db" and
         env["FINANCE_TELEGRAM_SUPPORT_STORE"]=="/telegram-support/support.db" and
         env.get("FINANCE_REPORT_ONLY","false")!="true", "unknown_writer_contract")
    need(env.get("FINANCE_READ_DSN") and env.get("ZTAPI_SESSION_SIGNING_KEY"),"missing_service_settings")
    env.update(FINANCE_STORE=RO_STORE,FINANCE_REPORT_ONLY="true",FINANCE_SOURCE_COMMIT=revision)
    need(all(re.fullmatch("[A-Za-z_][A-Za-z0-9_]*",k) and not any(c in v for c in "\r\n\x00")
             for k,v in env.items()),"unsafe_env")
    return env


def diskjson(path):
    st=path.lstat()
    need(stat.S_ISREG(st.st_mode) and st.st_nlink==1 and st.st_uid==0 and
         not st.st_mode & 0o077 and st.st_size<=128*1024,"unprotected_state")
    return parse(path.read_bytes())


class Shadow:
    """A capability created only from fresh randomness, never from writer configuration."""
    def __init__(self, revision):
        self.env=dict(FINANCE_READ_DRIVER="sqlite",
                      FINANCE_READ_DSN="file:/synthetic/source.db?mode=ro&_pragma=query_only(1)",
                      FINANCE_STORE=RO_STORE,FINANCE_REPORT_ONLY="true",FINANCE_SOURCE_COMMIT=revision,
                      FINANCE_SUPPORT_STORE="/support/support.db",
                      FINANCE_TELEGRAM_SUPPORT_STORE="/telegram-support/support.db",
                      FINANCE_ADMIN_ORIGIN="https://fixture.invalid",FINANCE_LISTEN="127.0.0.1:3011",
                      ZTAPI_SESSION_SIGNING_KEY=os.urandom(40).hex(),GOMAXPROCS="2",GOMEMLIMIT="160MiB",
                      PATH="/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin")

    def report(self,o,month,closed):
        need(o["HostConfig"]["NetworkMode"]=="none" and
             set(o["NetworkSettings"]["Networks"])=={"none"} and values(o)==self.env,"shadow_only")
        pid=o["State"]["Pid"]
        need(type(pid) is int and pid>1,"shadow_pid")
        token=release.jwt(self.env["ZTAPI_SESSION_SIGNING_KEY"],ACTOR)
        headers=f'header = "Authorization: Bearer {token}"\nheader = "New-Api-User: {ACTOR}"\n'
        raw=command(["/usr/bin/nsenter","--target",str(pid),"--net","/usr/bin/curl","--disable",
                     "--silent","--fail","--noproxy","*","--connect-timeout","2","--max-time","13",
                     "--max-filesize","16777216","--config","-",
                     "http://127.0.0.1:3011"+PREFIX+"report?month="+month],headers.encode(),timeout=16)
        reply=parse(raw)
        d=reply["data"]
        need(reply.get("success") is True and d["source_commit"]==self.env["FINANCE_SOURCE_COMMIT"] and
             d["month"]==month and (not closed or d["period_closed"] is True) and d["support_source_status"]=="available"
             and d["timezone"]=="Asia/Shanghai" and d["currency"]=="USDT" and
             isinstance(d["customer_service_costs"],list),"shadow_report_identity")
        return d


def write_once(path,data):
    release.save(path,data)
    fd=os.open(path.parent,os.O_DIRECTORY)
    try:
        os.fsync(fd)
    finally:
        os.close(fd)


class Host:
    def __init__(self, state, plan):
        self.state,self.p = state,plan
        pinned(plan)
        writer=obj("container",plan["writer_id"])
        self.old=writer["Name"].lstrip("/")
        self.new="ztapi-finance-gray-"+plan["revision"][:12]
        need(re.fullmatch(NAME,self.old) and self.old!=self.new and
             writer["Image"]==plan["writer_image"] and writer["Path"]=="/ztapi-finance" and
             not writer["Args"],"writer_identity")
        self.env=values(writer)
        self.old_rev=self.env["FINANCE_SOURCE_COMMIT"]
        need(re.fullmatch("[0-9a-f]{40}",self.old_rev) and self.old_rev!=plan["revision"],
             "reader_revisions_indistinguishable")
        reader_env(self.env,plan["revision"])
        self.paths=mounts(writer,False)
        self.core={}
        for role,name in (("main",release.MAIN),("nginx",release.NGINX),("writer",self.old)):
            o=obj("container",plan[role+"_id"])
            need(o["Name"]=="/"+name,"unexpected_core_name")
            self.core[role]=identity(o)
        self.cid=None
        self.witness=None
        self.runs=[]

    def config(self):
        return docker("exec",self.p["nginx_id"],"cat",release.CONF)

    def reload(self):
        docker("exec",self.p["nginx_id"],"nginx","-t")
        docker("exec",self.p["nginx_id"],"nginx","-s","reload")

    def replace(self,original,changed):
        # compare-and-replace under the deployment lock; random tempfile on same FS.
        script = ('set -eu; p="$1"; h="$2"; t=$(mktemp "$p.gray.XXXXXX"); '
                  """trap 'rm -f "$t"' EXIT; cat > "$t"; chmod 644 "$t"; """
                  'test "$(sha256sum "$p" | cut -d" " -f1)" = "$h"; mv "$t" "$p"')
        docker("exec","-i",self.p["nginx_id"],"sh","-c",script,"gray",release.CONF,digest(original),data=changed)
        need(self.config()==changed,"config_swap_readback")

    def check(self,forward=True):
        for role,pin in self.core.items():
            need(identity(obj("container",pin["container_id"]))==pin,"core_runtime_changed")
        writer=obj("container",self.p["writer_id"])
        need(mounts(writer,False)==self.paths and values(writer)==self.env,"writer_binding_changed")
        if forward and self.cid:
            self.reader(self.cid,self.p["candidate_image"],self.p["revision"],self.paths,self.new)

    def reader(self,cid,image,revision,paths,name,shadow=None):
        o=obj("container",cid)
        ident=identity(o)
        need(o["Name"]=="/"+name and o["Image"]==image and o["Path"]=="/ztapi-finance" and
             not o["Args"] and o["Config"]["Labels"].get("org.opencontainers.image.revision")==revision and
             o["Config"]["User"]=="10001:10001" and o["HostConfig"]["ReadonlyRootfs"] and
             not o["HostConfig"]["Privileged"] and not o["HostConfig"]["PortBindings"] and
             set(o["NetworkSettings"]["Networks"])==({"none"} if shadow else {"ztapi_app","ztapi_data"}) and
             o["HostConfig"]["NetworkMode"]==("none" if shadow else "ztapi_app") and
             values(o)==(shadow.env if shadow else reader_env(self.env,revision)) and
             mounts(o,True,shadow is not None)==paths,"reader_contract")
        return ident

    def anonymous(self,cid,path,*,routed=False,active=False):
        ip=private_ip(obj("container",self.p["nginx_id"] if routed else cid))
        args=["/usr/bin/curl","--disable","--silent","--noproxy","*","--connect-timeout","2",
              "--max-time","5","--max-filesize","65536","--dump-header","-"]
        url="http://"+ip+":3011"
        if routed:
            url="https://"+ADMIN
            args.extend(["--resolve",ADMIN+":443:"+ip])
            if self.witness:
                args.extend(["--header",WITNESS_HEADER.decode()+": "+self.witness[1]])
        raw=command([*args,url+path],timeout=8)
        head,sep,body=raw.partition(b"\r\n\r\n")
        need(sep,"missing_http_headers")
        status=head.splitlines()[0].split()[1]
        if path=="/healthz":
            need(status==b"200" and parse(body).get("ok") is True,"reader_health")
            return
        need(status==b"401" and parse(body).get("message")=="authentication_required",
             "anonymous_finance_not_denied")
        matches=[x.split(b":",1)[1].strip() for x in head.splitlines()[1:]
                 if x.lower().startswith(WITNESS_HEADER.lower()+b":")]
        need(matches==([self.witness[1].encode()] if active else []),"unexpected_actual_upstream")

    def routed(self,name):
        new=name==self.new
        cid=self.cid if new else self.p["writer_id"]
        ip=private_ip(obj("container",cid))
        ips=docker("exec",self.p["nginx_id"],"getent","hosts",name).decode().splitlines()
        need(ips and {line.split()[0] for line in ips}=={ip},"ambiguous_upstream_dns")
        if new: need(self.witness and self.witness[0]==ip,"reader_ip_changed")
        self.anonymous(cid,"/healthz")
        self.anonymous(cid,PREFIX+"report")
        for n in range(5):
            try:
                for kind in ("report","export","history"):
                    self.anonymous(cid,PREFIX+kind,routed=True,active=new and kind!="history")
                break
            except (RuntimeError,OSError):
                if n==4: raise
                time.sleep(0.5)
        self.check(new)

    def create(self,image,revision,name,paths,*,shadow=None):
        image_cfg=obj("image",image)["Config"]
        need(image_cfg["Entrypoint"]==["/ztapi-finance"] and image_cfg["User"]=="10001:10001" and
             image_cfg["Labels"].get("org.opencontainers.image.revision")==revision and
             not any(image_cfg.get(k) for k in ("Cmd","Volumes","Healthcheck","OnBuild")) and
             all(v.split("=",1)[0] in {"PATH","TZ","GOMAXPROCS","GOMEMLIMIT"} for v in image_cfg.get("Env") or []),
             "image_contract")
        args=["create","--pull=never","--name",name,"--network","none" if shadow else "ztapi_app","--read-only",
              "--user=10001:10001","--cap-drop=ALL","--security-opt=no-new-privileges",
              "--memory=256m","--cpus=0.5","--pids-limit=64","--tmpfs=/tmp:rw,noexec,nosuid,size=16m",
              "--log-driver=none","--restart="+("no" if shadow else "unless-stopped"),"--env-file=/dev/stdin"]
        for dst,(src,*_) in paths.items():
            need("," not in src,"bind_path")
            args.extend(["--mount",f"type=bind,src={src},dst={dst},readonly"])
        env=shadow.env if shadow else reader_env(self.env,revision)
        cid=docker(*args,image,data="".join(k+"="+v+"\n" for k,v in env.items()).encode()).decode().strip()
        need(re.fullmatch(HEX,cid),"container_creation_unknown")
        return cid

    def start(self,cid):
        docker("network","connect","ztapi_data",cid)
        docker("start",cid)

    def shadow(self,image,rev,paths,month=None):
        name="ztapi-finance-gray-shadow-"+os.urandom(8).hex()
        fixture=Shadow(rev)
        need("/synthetic" in paths and all(Path(v[0]).parent==self.state for v in paths.values())
             and {v[1:] for v in paths.values()}.isdisjoint(v[1:] for v in self.paths.values()),
             "shadow_live_mount_refused")
        cid=self.create(image,rev,name,paths,shadow=fixture)
        try:
            docker("start",cid)
            pin=self.reader(cid,image,rev,paths,name,fixture)
            for n in range(10):
                try:
                    result=fixture.report(obj("container",cid),month or self.p["month"],month is None)
                    break
                except (RuntimeError,OSError):
                    if n==9: raise
                    time.sleep(0.5)
            need(pin==self.reader(cid,image,rev,paths,name,fixture),"shadow_process_changed")
            self.runs.append({**pin,"month":month or self.p["month"]})
            return result
        finally:
            # ID came directly from our successful create, never a name lookup.
            docker("rm","-f",cid)

    def compare_live(self):
        # No authenticated GET against production. Recheck the immutable tested
        # snapshots and candidate health/denial before changing the route.
        frozen={dst:(str(self.state/("copy-"+dst[1:])),) for dst in (*DB,"/synthetic")}
        need(snapshot_hash(frozen)==self.record["snapshot_sha256"],"shadow_inputs_drift")
        self.anonymous(self.cid,"/healthz")
        self.anonymous(self.cid,PREFIX+"report")

    def can_restore(self):
        self.check(False)
        for dst in ("/support","/telegram-support"):
            safe_for_legacy_reader(Path(self.paths[dst][0])/DB[dst])
        self.anonymous(self.p["writer_id"],"/healthz")
        self.anonymous(self.p["writer_id"],PREFIX+"report")

    def prepare(self):
        need(not (self.state/"prepared.json").exists(),"state_already_prepared")
        self.check()
        for src,*_ in self.paths.values():
            need(not self.state.is_relative_to(Path(src)) and not Path(src).is_relative_to(self.state),
                 "staging_overlaps_live_mount")
        original=self.config()
        need(digest(original)==self.p["nginx_sha256"],"nginx_baseline_drift")
        render(original,self.old,self.new)
        self.routed(self.old)
        write_once(self.state/"nginx-before.conf",original)
        clones={}
        for dst,filename in {**DB,"/synthetic":"source.db"}.items():
            directory=self.state/("copy-"+dst[1:])
            directory.mkdir(mode=0o700)
            path=directory/filename
            if dst=="/synthetic":
                synthetic_source(path)
            else:
                snapshot(Path(self.paths[dst][0])/filename,path)
            # Parent state is root-only. Reader uid can traverse just the bind
            # it receives; it cannot traverse the host state directory.
            os.chown(directory,0,10001)
            os.chmod(directory,0o550)
            os.chown(path,0,10001)
            os.chmod(path,0o440)
            st=path.stat()
            clones[dst]=(str(directory),st.st_dev,st.st_ino)
        images=[(self.p["writer_image"],self.old_rev),(self.p["candidate_image"],self.p["revision"])]
        copies=snapshot_hash(clones)
        base=[self.shadow(image,rev,clones) for image,rev in images]
        history=history_digest(base[0])
        streams=[history_stream(r) for r in base]
        need(history_digest(base[1])==history and streams[0]==streams[1],"same_month_history_mismatch")
        month,real=history_ids([Path(clones[dst][0])/"support.db" for dst in
                                ("/support","/telegram-support")],self.p["month"])
        observed=base if month==self.p["month"] else [self.shadow(im,rev,clones,month) for im,rev in images]
        for i,report in enumerate(observed):
            selected=[row for row in report["customer_service_costs"] if row.get("call_id") in real]
            need(len(selected)==len(real) and {r["call_id"] for r in selected}==real,
                 "historical_receipt_not_observed")
            if month!=self.p["month"]:
                streams[i]+=history_stream(report)
        need(streams[0]==streams[1] and snapshot_hash(clones)==copies,"historical_receipt_mismatch")
        for label,raw in zip(("before","after"),streams):
            write_once(self.state/("history-"+label+".jsonl"),raw)
        channel,invoice,finance_fixture=invoice_copy(Path(clones["/data"][0])/"finance.db",self.state,self.p["month"])
        tmp=self.state/"fixtures"
        tmp.mkdir(mode=0o700)
        fixture=tmp/"support.db"
        snapshot(Path(clones["/telegram-support"][0])/"support.db",fixture)
        ids=seed(fixture,self.p["month"],channel)
        os.chown(tmp,0,10001)
        os.chmod(tmp,0o550)
        os.chown(fixture,0,10001)
        os.chmod(fixture,0o440)
        st=fixture.stat()
        injected={**clones,"/telegram-support":(str(tmp),st.st_dev,st.st_ino)}
        os.chown(finance_fixture.parent,0,10001)
        os.chmod(finance_fixture.parent,0o550)
        os.chown(finance_fixture,0,10001)
        os.chmod(finance_fixture,0o440)
        fs=finance_fixture.stat()
        injected["/data"]=(str(finance_fixture.parent),fs.st_dev,fs.st_ino)
        sample_hash=snapshot_hash(injected)
        results=[]
        for i,(image,rev) in enumerate(images):
            after=self.shadow(image,rev,injected)
            bills=[r for r in after["costs"] if r["channel_id"]==channel]
            need(len(bills)==1 and all(bills[0].get(k)==v for k,v in invoice.items()),"missing_synthetic_invoice")
            results.append(check_cases(base[i],after,ids,bool(i)))
        need(snapshot_hash(injected)==sample_hash and snapshot_hash(clones)==copies,"fixture_snapshot_changed")
        self.check()
        need(self.config()==original,"prepare_route_drift")
        self.cid=self.create(*images[1],self.new,self.paths)
        write_once(self.state/"candidate-id.json",encoded(self.cid))
        self.start(self.cid)
        self.check()
        self.anonymous(self.cid,"/healthz")
        self.anonymous(self.cid,PREFIX+"report")
        self.witness=(private_ip(obj("container",self.cid)),os.urandom(16).hex())
        render(original,self.old,self.new,self.witness)
        prepared=dict(version=STATE_VERSION,plan_sha256=fingerprint(self.p),core=self.core,
                      reader=identity(obj("container",self.cid)),mounts_sha256=fingerprint(self.paths),
                      month=self.p["month"],historical_report_sha256=history,
                      historical_receipt_month=month,historical_receipt_count=len(real),
                      baseline_month_invoice_count=len(base[0]["costs"]),fixture_invoice_origin="synthetic_only",
                      report_scope="frozen_finance_and_support_synthetic_main",shadow_processes=self.runs,
                      witness=self.witness,
                      snapshot_sha256=copies,fixture_sha256=sample_hash,
                      history_sha256=digest(streams[0]),history_rows=len(streams[0].splitlines()),
                      deployed_cases=results[0],candidate_cases=results[1])
        write_once(self.state/"prepared.json",encoded(prepared))
        return prepared

    def load(self):
        data=diskjson(self.state/"prepared.json")
        self.cid=data["reader"]["container_id"]
        self.witness=tuple(data["witness"])
        witness_text(self.witness)
        need(re.fullmatch(HEX,self.cid) and data["version"]==STATE_VERSION and
             data["plan_sha256"]==fingerprint(self.p) and data["core"]==self.core and
             data["mounts_sha256"]==fingerprint(self.paths),"prepared_identity_drift")
        self.record=data

    def verify(self):
        self.check()
        conf=self.config()
        restore(conf,self.old,self.new,self.witness)
        self.routed(self.new)
        reader=identity(obj("container",self.cid))
        need(reader==self.record["reader"] and self.config()==conf,"reader_or_route_replaced")
        return dict(version=STATE_VERSION,phase="active",revision=self.p["revision"],
                    month=self.p["month"],writer=self.core["writer"],reader=reader,nginx=self.core["nginx"],
                    main=self.core["main"],route_sha256=digest(conf),mounts_sha256=fingerprint(self.paths),
                    prepared_sha256=fingerprint(self.record),observed_at=int(time.time()),
                    historical_report_sha256=self.record["historical_report_sha256"],
                    production_check="process_mounts_actual_upstream_and_anonymous_denial",
                    cases=self.record["candidate_cases"])



@contextmanager
def lock(state,readonly):
    import fcntl
    # Verification is re-entrant from E: no dependency on E's operation lock.
    fd=os.open(state/"finance.lock",os.O_CREAT|os.O_RDWR|os.O_NOFOLLOW,0o600)
    try:
        fcntl.flock(fd,(fcntl.LOCK_SH if readonly else fcntl.LOCK_EX)|fcntl.LOCK_NB)
        yield
    finally:
        os.close(fd)


def main():
    p=argparse.ArgumentParser(description=__doc__,allow_abbrev=False)
    p.add_argument("action",choices=("prepare","activate","verify","rollback"))
    p.add_argument("--state",required=True,type=Path)
    p.add_argument("--confirm")
    a=p.parse_args()
    need(sys.platform=="linux" and os.geteuid()==0,"authorized_local_linux_root_required")
    state=a.state
    need(state.resolve(strict=True)==state and state.is_dir() and state.stat().st_uid==0 and
         stat.S_IMODE(state.stat().st_mode)==0o700,"protected_state_dir")
    os.umask(0o077)
    with lock(state,a.action=="verify"):
        plan=diskjson(state/"plan.json")
        pinned(plan)
        if a.action in ("activate","rollback"):
            need(a.confirm==plan["revision"],"explicit_revision_required")
        host=Host(state,plan)
        if a.action=="prepare":
            return host.prepare()
        host.load()
        if a.action=="verify":
            return host.verify()
        if a.action=="activate":
            need(identity(obj("container",host.cid))==host.record["reader"] and
                 digest(host.config())==plan["nginx_sha256"],"activation_baseline_drift")
            return transition(host,True)
        transition(host,False)
        return dict(version=STATE_VERSION,phase="restored",writer=host.core["writer"],
                    nginx=host.core["nginx"],route_sha256=digest(host.config()))


if __name__=="__main__":
    try:
        print(json.dumps(main(),sort_keys=True))
    except Exception as exc:
        code=str(exc) if type(exc) is RuntimeError and re.fullmatch("[a-z_]+",str(exc)) else "operation_blocked"
        print(json.dumps({"phase":"blocked","reason":code}),file=sys.stderr)
        sys.exit(1)
