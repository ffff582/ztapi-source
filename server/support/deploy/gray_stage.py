"""Stage only, on the separately authorized Linux host. No pull, start, exec, connect or cleanup.

Root inputs in gray_release.CONTROL: stage-inputs.json (revision, containers:
site_old/bot_old/finance/main/mysql/nginx, images: the four release roles).
Use E's release-inputs.json and evidence directory unchanged: release_ci
checks both commits, both 5-job runs, the public export and the image IDs.
Stage additionally reads the frozen evidence/haiku-quote.json and token scope.
Run with --confirm-revision FULL_SHA. stage-result.json supplies IDs for E's
plan; it is NOT approval to switch. Existing candidates or files block retries.
"""
import copy
import hashlib
import hmac
import http.client
import json
import os
from pathlib import Path, PurePosixPath
import re
import socket
import sqlite3
import stat
import struct
import sys
import time
from contextlib import closing
from decimal import Decimal
from types import SimpleNamespace

import gray_release as g
import gray_gates
from gray_release import need


KEY = Path("/opt/ztapi-tg-gray-20261206/secrets/xcloud-129.key")
NEW_CONFIG = KEY.with_name("bot-gray.json")
SOCKET = Path("/run/docker.sock")
SERVICE = {"site":"ztapi-support", "bot":"ztapi-telegram-support"}
NETS = {"site":("ztapi_app","ztapi_data","ztapi_egress"), "bot":("ztapi_app","ztapi_egress")}
SECRETS = {"site":("/run/secrets/provider.json","/run/secrets/bridge.json"), "bot":(g.TG_CONFIG,)}
LABEL = "org.opencontainers.image.revision"
from gray_terms import QUOTE_SHA, RATES
PUBLIC_QUOTE = {"source":"https://www.xcloudtoken.com/api/pricing",
                "pricing_version":"a42d372ccf0b5dd13ecf71203521f9d2",
                "model":"claude-haiku-5-5", "group":"claude-max", "group_multiplier":1,
                "billing_expr":'tier("base", p * 0.1 + c * 0.5 + cr * 0.01 + cc * 0.125 + cc1h * 0.2)',
                "supported_endpoint_types":["anthropic","openai"]}


def digest(raw):
    return hashlib.sha256(raw).hexdigest()


def verify_quote(raw):
    need(digest(raw) == QUOTE_SHA, "quote_digest")
    q = g.parse(raw)
    need(q == PUBLIC_QUOTE and type(q["group_multiplier"]) is int, "quote_terms")
    return QUOTE_SHA


def new_config(old, chat, key, quote_sha):
    need(quote_sha == QUOTE_SHA and re.fullmatch(r"[!-~]{16,256}",key)
         and "gray" not in old, "dedicated_config")
    new = copy.deepcopy(old)
    new["bridge"]["endpoint"] = g.NEW_ENDPOINT
    new["gray"] = {"chat_id":chat, "provider":{
        **RATES, "supplier":"xcloud","channel_id":4,"group":PUBLIC_QUOTE["group"],
        "model":PUBLIC_QUOTE["model"],"vision_enabled":True,"api_key":key,
        "endpoint":"https://www.xcloudtoken.com/v1/messages","quote_evidence":"sha256."+quote_sha}}
    g.config_pair(old,new,chat)
    return new


def enabled_chat(path):
    def only_group_column(action, table, column, database, indirect):
        if action == sqlite3.SQLITE_SELECT:
            return sqlite3.SQLITE_OK
        if (action == sqlite3.SQLITE_READ and database == "main" and not indirect
                and table == "telegram_support_groups" and column in ("chat_id", "enabled")):
            return sqlite3.SQLITE_OK
        return sqlite3.SQLITE_DENY

    with closing(sqlite3.connect(path.as_uri()+"?mode=ro",uri=True,timeout=2)) as db:
        db.execute("PRAGMA query_only=ON")
        db.execute("PRAGMA trusted_schema=OFF")
        db.set_authorizer(only_group_column)
        try:
            rows = db.execute("SELECT chat_id FROM telegram_support_groups WHERE enabled != 0 LIMIT 2").fetchall()
        except sqlite3.DatabaseError:
            raise g.Blocked("enabled_group_not_readable") from None
    need(len(rows)==1 and type(rows[0][0]) is int and -(2**63)<=rows[0][0]<0,"single_enabled_chat")
    return rows[0][0]


def trusted_dir(path):
    need(path.is_absolute() and path.resolve(strict=True)==path,"directory_path")
    for p in (path,*path.parents):
        st=p.stat()
        need(stat.S_ISDIR(st.st_mode) and st.st_uid==0 and not st.st_mode & 0o022,"directory_owner")


def protected(path, owners, limit, *, public=False):
    trusted_dir(path.parent)
    fd=os.open(path,os.O_RDONLY|os.O_NOFOLLOW|os.O_NONBLOCK)
    with os.fdopen(fd,"rb") as f:
        st=os.fstat(fd)
        need(stat.S_ISREG(st.st_mode) and st.st_uid in owners and st.st_nlink==1
             and not st.st_mode & (0o022 if public else 0o077) and st.st_size<=limit,"protected_input")
        raw=f.read(limit+1)
        need(len(raw)<=limit,"oversized_input")
        return raw


def publish(path,obj,uid,mode):
    """Exclusive publication. An interrupted, incomplete file blocks subsequent runs."""
    trusted_dir(path.parent)
    raw=json.dumps(obj,sort_keys=True,separators=(",",":"),allow_nan=False).encode()
    need(len(raw)<=16384,"output_size")
    fd=os.open(path,os.O_WRONLY|os.O_CREAT|os.O_EXCL|os.O_NOFOLLOW,0o400)
    with os.fdopen(fd,"wb") as f:
        f.write(raw)
        f.flush()
        os.fchown(fd,uid,uid)
        os.fchmod(fd,mode)
        os.fsync(fd)
    d=os.open(path.parent,os.O_RDONLY|os.O_DIRECTORY)
    try: os.fsync(d)
    finally: os.close(d)
    st=path.stat()
    need(st.st_uid==st.st_gid==uid and stat.S_IMODE(st.st_mode)==mode
         and hmac.compare_digest(protected(path,{uid},16384),raw),"published_file_drift")


class LocalConnection(http.client.HTTPConnection):
    def connect(self):
        trusted_dir(SOCKET.parent)
        st=SOCKET.lstat()
        need(stat.S_ISSOCK(st.st_mode) and st.st_uid==0 and not st.st_mode & 0o007,"docker_socket")
        if st.st_mode & 0o060 and st.st_gid!=0:
            import grp
            need(grp.getgrgid(st.st_gid).gr_name=="docker","docker_socket_group")
        self.sock=socket.socket(socket.AF_UNIX,socket.SOCK_STREAM)
        self.sock.settimeout(self.timeout)
        self.sock.connect(str(SOCKET))
        _,uid,_=struct.unpack("3i",self.sock.getsockopt(socket.SOL_SOCKET,socket.SO_PEERCRED,12))
        need(uid==0,"docker_socket_peer")


class Engine:
    """Fixed local API surface. Never surface daemon error bodies (may contain env)."""
    def _request(self,method,path,body=None,missing=False):
        candidate_names = {n for n in g.NAMES.values()}
        if method == "POST":
            need(not missing and path in {"containers/create?name="+n for n in candidate_names},
                 "docker_mutation_forbidden")
        else:
            allowed = ({f"containers/{n}/json" for n in candidate_names}
                       | {"networks/"+n for n in NETS["site"]})
            need(method=="GET" and body is None and (path in allowed
                 or re.fullmatch(r"containers/"+g.HEX+r"/json",path)
                 or re.fullmatch(r"images/sha256:"+g.HEX+r"/json",path)), "docker_read_forbidden")
        with closing(LocalConnection("localhost",timeout=20)) as conn:
            conn.request(method,"/v1.44/"+path,body=None if body is None else json.dumps(body).encode(),
                         headers={"Content-Type":"application/json"})
            r=conn.getresponse()
            if missing and r.status==404: return None
            need(r.status==(201 if method=="POST" else 200),"docker_request_rejected")
            raw=r.read(4*1024**2+1)
            need(len(raw)<=4*1024**2,"docker_inspect_size")
            return g.parse(raw)

    def container(self,key,missing=False):
        need(re.fullmatch(g.HEX,key) or key in g.NAMES.values(),"inspect_target")
        return self._request("GET","containers/"+key+"/json",missing=missing)

    def network(self,name):
        need(name in NETS["site"],"network_target")
        return self._request("GET","networks/"+name)

    def image(self,i):
        need(re.fullmatch("sha256:"+g.HEX,i),"image_target")
        return self._request("GET","images/"+i+"/json")

    def create(self,role,body):
        try:
            result=self._request("POST","containers/create?name="+g.NAMES[role+"_new"],body)
            need(re.fullmatch(g.HEX,result["Id"]) and not result.get("Warnings"),"create_response")
            return result["Id"]
        except Exception:
            raise g.Blocked("create_not_confirmed_inspect_manually_do_not_retry") from None


def immutable_plan(p,cfg,revision):
    need(set(p)=={"revision","containers","images"} and re.fullmatch(r"[a-f0-9]{40}",revision)
         and p["revision"]==revision,"stage_input_schema")
    ids=p["containers"]
    need(set(ids)=={"site_old","bot_old","main","mysql","nginx","finance"}
         and len(set(ids.values()))==len(ids) and all(re.fullmatch(g.HEX,v) for v in ids.values()),"old_pins")
    images=[*p["images"].values(),cfg["verification_image"]]
    need(set(p["images"])==set(g.ROLES) and len(set(images))==5
         and all(re.fullmatch("sha256:"+g.HEX,i) for i in images),"image_pins")


def validate_evidence(p,cfg,read,now):
    gray_gates.release_ci(SimpleNamespace(plan=p),cfg)
    raw=read("token-scope")
    need(digest(raw)==cfg["proofs"]["token-scope"],"token_scope_digest")
    token=g.parse(raw)
    need(token["token_id"]==129 and token["allowed_groups"]==["claude-max"]
         and token["allowed_models"]==["claude-haiku-5-5"] and token["enabled"] is True
         and token["cash_unit"] in ("USD","USDT") and 0<Decimal(str(token["hard_limit"]))<=10
         and 0<=now-token["verified_at"]<=900 and re.fullmatch(g.HEX,token["credential_sha256"]),
         "dedicated_scope_or_cap")
    verify_quote(read("haiku-quote"))
    return token["credential_sha256"]


def check_image(role,obj,i,rev):
    c=obj["Config"]
    need(obj["Id"]==i and obj["Os"]=="linux" and c["Labels"][LABEL]==rev
         and c["User"]=="10001:10001" and c["Entrypoint"]==["/"+SERVICE[role]]
         and not any(c.get(k) for k in ("Cmd","Volumes","Healthcheck","OnBuild","Shell"))
         and c.get("StopSignal") in (None,"","SIGTERM","15"),"candidate_image_identity")
    defaults=c.get("Env") or []
    if role == "site":
        need(defaults in ([], ["PATH=/usr/bin:/bin"],
                          ["PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"]),
             "candidate_image_defaults")
    else:
        need(sorted(defaults)==["OMP_THREAD_LIMIT=1","PATH=/usr/bin:/bin"],"candidate_image_defaults")


def create_spec(role,old,image,rev,netids,bridge_host):
    h,c=old["HostConfig"],old["Config"]
    service=SERVICE[role]
    need(old["Name"] in ("/"+service+"-20261102","/"+service+"-experience-20261102")
         and old["Path"]=="/"+service and not old["Args"] and c["User"]=="10001:10001"
         and c.get("StopSignal") in (None,"","SIGTERM","15") and not c.get("Healthcheck"),"old_identity")
    need(h["ReadonlyRootfs"] is True and not h["Privileged"] and h["CapDrop"]==["ALL"]
         and h["SecurityOpt"] in (["no-new-privileges"],["no-new-privileges:true"])
         and h["NetworkMode"]=="ztapi_app" and h["RestartPolicy"]["Name"] in ("no","unless-stopped")
         and not any(h.get(k) for k in ("CapAdd","Devices","DeviceRequests","DeviceCgroupRules","GroupAdd",
                     "PublishAllPorts","PortBindings","VolumesFrom","Links","ExtraHosts","PidMode","UTSMode",
                     "Sysctls","SecuritySandbox","OomKillDisable","UsernsMode","AutoRemove"))
         and h.get("IpcMode") in (None,"","private") and h.get("Runtime") in (None,"","runc")
         and 0<h["Memory"]<=256*1024**2 and 0<h["PidsLimit"]<=64 and 0<h["NanoCpus"]<=500000000,
         "old_isolation")
    tmp=h["Tmpfs"]
    opts=set(tmp.get("/tmp","").split(","))
    need(set(tmp)=={"/tmp"} and {"noexec","nosuid"}<=opts and len(opts & {"size=16m","size=32m"})==1
         and opts<={"noexec","nosuid","rw","nodev","size=16m","size=32m"},"old_tmpfs")
    src=g.bindings(old)
    need(set(src)-{"/tmp"}=={"/data",*SECRETS[role]} and
         ("/tmp" not in src or src["/tmp"]["Type"]=="tmpfs"),"old_mount_inventory")
    mounts=[]
    for dest in ("/data",*SECRETS[role]):
        m=src[dest]
        need(m["Type"]=="bind" and m["RW"] is (dest=="/data") and m.get("Propagation")=="rprivate"
             and PurePosixPath(m["Source"]).is_absolute(),"old_bind")
        source=str(NEW_CONFIG) if dest==g.TG_CONFIG else m["Source"]
        mounts.append({"Type":"bind","Source":source,"Target":dest,"ReadOnly":not m["RW"],
                       "BindOptions":{"Propagation":"rprivate"}})
    env=g.envmap(old)
    prefix="TELEGRAM_SUPPORT" if role=="bot" else "SUPPORT"
    need(env[prefix+"_STORE"]=="/data/support.db" and env[prefix+"_ENABLED"]=="true"
         and not any("LIVE" in k.upper() for k in env),"old_environment")
    if role=="site":
        env["SUPPORT_SOURCE_COMMIT"]=rev
    else:
        need(env.get("TELEGRAM_SUPPORT_CONFIG")==g.TG_CONFIG and not any("DSN" in k.upper() for k in env),
             "bot_environment")
    env.update(g.unique(k.split("=",1) for k in (image["Config"].get("Env") or [])))
    settings=old["NetworkSettings"]["Networks"]
    need(set(settings)==set(NETS[role]) and all(settings[n]["NetworkID"]==netids[n] for n in NETS[role]),
         "old_network_inventory")
    networks={n:{"NetworkID":netids[n]} for n in NETS[role]}
    if role=="site":
        aliases=list(dict.fromkeys((old["Name"][1:],bridge_host)))
        need(all(a in ("ztapi-support-experience-20261102","ztapi-support-20261102") for a in aliases),
             "old_bridge_hostname")
        networks["ztapi_app"]["Aliases"]=aliases
    host={k:h[k] for k in ("ReadonlyRootfs","CapDrop","SecurityOpt","NetworkMode","RestartPolicy",
             "Memory","PidsLimit","NanoCpus","MemorySwap","MemoryReservation","MemorySwappiness","CpuShares",
             "CpuPeriod","CpuQuota","CpusetCpus","CpusetMems","ShmSize","Ulimits","OomScoreAdj","Tmpfs",
             "CpuRealtimePeriod","CpuRealtimeRuntime","BlkioWeight","BlkioWeightDevice","BlkioDeviceReadBps",
             "BlkioDeviceWriteBps","BlkioDeviceReadIOps","BlkioDeviceWriteIOps","CgroupParent",
             "MaskedPaths","ReadonlyPaths","LogConfig","Init","CgroupnsMode","IpcMode") if k in h}
    host["Mounts"]=mounts
    return {"Image":image["Id"],"User":c["User"],"Entrypoint":["/"+service],"Env":[k+"="+v for k,v in env.items()],
            "HostConfig":host,"NetworkingConfig":{"EndpointsConfig":networks}}


def inactive(obj):
    st=obj["State"]; ns=obj["NetworkSettings"]
    need(st["Status"]=="created" and st["Running"] is False and st["Pid"]==0 and obj["RestartCount"]==0
         and st["StartedAt"]=="0001-01-01T00:00:00Z" and not any(st.get(k) for k in
             ("Paused","Restarting","OOMKilled","Dead","Error")) and not any(ns.get(k) for k in
             ("SandboxID","SandboxKey","IPAddress","GlobalIPv6Address","EndpointID","MacAddress"))
         and not any(v.get(k) for v in ns["Networks"].values()
             for k in ("IPAddress","GlobalIPv6Address","EndpointID","IPAMConfig","MacAddress")),
         "candidate_started_or_addressed")


def old_topology(api,p):
    objs={k:api.container(v) for k,v in p["containers"].items()}
    for k,o in objs.items():
        need(o["Id"]==p["containers"][k] and g.live_state(o) and o["State"]["Running"] is True
             and o["State"]["Pid"]>0 and o["State"].get("Health",{}).get("Status","healthy")=="healthy",
             "old_pair_or_core_inactive")
    for role in SERVICE:
        k=role+"_old"
        need(objs[k]["Image"]==p["images"][k],"old_image_drift")
    need(objs["nginx"]["Name"]=="/ztapi-nginx-1" and objs["main"]["Name"]=="/ztapi-server-1"
         and objs["mysql"]["Name"]=="/ztapi-mysql-1" and
         re.fullmatch(r"/ztapi-finance(?:-[a-z0-9-]+)?",objs["finance"]["Name"]),"core_identity")
    return objs


def network_state(api,objs,aliases,candidates=()):
    """Inspect active endpoints, not just configured aliases on stopped objects."""
    ids={}
    active=set()
    for n in NETS["site"]:
        net=api.network(n)
        need(net["Name"]==n and net["Driver"]=="bridge" and net["Scope"]=="local"
             and re.fullmatch(g.HEX,net["Id"]),"unexpected_network")
        ids[n]=net["Id"]
        members=net["Containers"]
        need(isinstance(members,dict) and len(members)<=256 and not set(candidates)&members.keys(),
             "candidate_has_live_endpoint")
        for role in SERVICE:
            if n not in NETS[role]: continue
            o=objs[role+"_old"]
            ep=o["NetworkSettings"]["Networks"][n]
            m=members.get(o["Id"],{})
            need(ep["NetworkID"]==net["Id"] and ep["EndpointID"] and ep["IPAddress"] and
                 m.get("EndpointID")==ep["EndpointID"] and
                 m.get("IPv4Address","").split("/")[0]==ep["IPAddress"],"old_route_not_live")
        if n=="ztapi_app":
            active=set(members)
    owners={a:set() for a in aliases}
    for cid in active:
        need(re.fullmatch(g.HEX,cid),"unexpected_member")
        o=api.container(cid)
        ep=o["NetworkSettings"]["Networks"]["ztapi_app"]
        need(o["Id"]==cid and ep["NetworkID"]==ids["ztapi_app"] and ep["EndpointID"],"live_endpoint_drift")
        names={o["Name"].lstrip("/"),*(ep.get("Aliases") or []),*(ep.get("DNSNames") or [])}
        need(not names.intersection(g.NAMES.values()),"new_name_already_routed")
        for a in names & owners.keys(): owners[a].add(cid)
    need(owners and all(s=={objs["site_old"]["Id"]} for s in owners.values()),"old_alias_competition")
    return ids


def sources(objs):
    fm=g.bindings(objs["finance"])
    dirs={}
    for role,ro in (("site","/support"),("bot","/telegram-support")):
        o=objs[role+"_old"]
        m=g.bindings(o)
        dirs[role]=g.bind(fm[ro],False)
        need(g.ROOT in dirs[role].parents and g.bind(m["/data"],True)==dirs[role],"writer_reader_mount")
        pid=o["State"]["Pid"]
        db=dirs[role]/"support.db"
        need(db.is_file() and db.resolve()==db and Path("/proc",str(pid),"root/data/support.db").samefile(db),
             "active_store_mount")
        for dest in SECRETS[role]:
            path=g.bind(m[dest],False)
            trusted_dir(path.parent)
            st=path.stat()
            need(stat.S_ISREG(st.st_mode) and st.st_uid in (0,10001) and not st.st_mode & 0o077
                 and st.st_nlink==1 and Path("/proc",str(pid),"root"+dest).samefile(path),"active_secret_mount")
    need(not dirs["site"].samefile(dirs["bot"]),"shared_store")
    db=dirs["bot"]/"support.db"
    g.local_lock(db.with_suffix(".db.runtime.lock"),objs["bot_old"]["State"]["Pid"])
    return db,Path(g.bindings(objs["bot_old"])[g.TG_CONFIG]["Source"])


def check_created(obj,cid,role,body,rev):
    inactive(obj)
    c=obj["Config"]
    need(obj["Id"]==cid and obj["Name"]=="/"+g.NAMES[role+"_new"] and obj["Image"]==body["Image"]
         and c.get("Image")==body["Image"] and c["Labels"].get(LABEL)==rev and c["User"]==body["User"]
         and obj["Path"]==body["Entrypoint"][0] and not obj["Args"] and c["Entrypoint"]==body["Entrypoint"]
         and not c.get("Cmd") and not c.get("Healthcheck") and
         g.envmap(obj)==g.unique(pair.split("=",1) for pair in body["Env"]),"candidate_identity_drift")
    host=obj["HostConfig"]
    need(all(host.get(k)==v for k,v in body["HostConfig"].items() if k!="Mounts")
         and not any(host.get(k) for k in ("Privileged","CapAdd","PortBindings","Devices","VolumesFrom",
                                           "DeviceRequests","GroupAdd","Binds","ExtraHosts","PublishAllPorts",
                                           "PidMode","UTSMode","UsernsMode","AutoRemove","Sysctls","Links")),
         "candidate_isolation_drift")
    mounts=g.bindings(obj)
    planned=body["HostConfig"]["Mounts"]
    need(set(mounts)-{"/tmp"}=={m["Target"] for m in planned} and
         ("/tmp" not in mounts or mounts["/tmp"]["Type"]=="tmpfs"),"candidate_mount_inventory")
    for m in planned:
        observed=mounts[m["Target"]]
        need(observed["Type"]=="bind" and observed["Source"]==m["Source"]
             and observed["RW"] is (not m["ReadOnly"]) and observed.get("Propagation")=="rprivate",
             "candidate_bind_drift")
    nets=obj["NetworkSettings"]["Networks"]
    planned=body["NetworkingConfig"]["EndpointsConfig"]
    need(nets.keys()==planned.keys(),"candidate_network_inventory")
    for n, ep in nets.items():
        # An Engine may leave NetworkID empty until first start. The named
        # network ID and active membership are checked independently.
        need(ep.get("NetworkID") in ("",planned[n]["NetworkID"])
             and set(ep.get("Aliases") or [])- {cid[:12],g.NAMES[role+"_new"]} ==
             set(planned[n].get("Aliases",[])),"candidate_alias_drift")


def topology_pin(objs):
    # This comparison is in memory only; never emit Docker inspect/Env.
    return {k:(o["Id"],o["Image"],o["RestartCount"],o["State"]["StartedAt"],o["State"]["Pid"],
               o["Name"],o["Mounts"],o["NetworkSettings"]["Networks"],o["Config"],o["HostConfig"])
            for k,o in objs.items()}


def stage(api,p,rev,io):
    release=io.release_inputs()
    immutable_plan(p,release,rev)
    scope=validate_evidence(p,release,io.evidence,time.time())
    objs=old_topology(api,p)
    before=topology_pin(objs)
    db,old_path=io.sources(objs)
    chat=io.chat(db)
    oldcfg=io.config(old_path)
    key=io.key()
    need(hmac.compare_digest(digest(key.encode()),scope),"dedicated_credential_mismatch")
    cfg=new_config(oldcfg,chat,key,QUOTE_SHA)
    bridge_host=oldcfg["bridge"]["endpoint"].split("/")[2].split(":")[0]
    aliases=set((objs["site_old"]["Name"][1:],bridge_host))
    nets=network_state(api,objs,aliases)
    need(len(set(nets.values()))==3,"network_identity_overlap")
    specs={}
    for role in SERVICE:
        k=role+"_new"
        image=api.image(p["images"][k])
        check_image(role,image,p["images"][k],rev)
        specs[role]=create_spec(role,objs[role+"_old"],image,rev,nets,bridge_host)
        need(api.container(g.NAMES[k],missing=True) is None,"candidate_already_exists")
    # Stage never runs the verification image; E separately verifies layers
    # and executes isolated tests. Ensure the pinned artifact is present now.
    check_image("bot",api.image(release["verification_image"]),release["verification_image"],rev)
    io.publish_config(cfg)
    created={}

    def recheck():
        current=old_topology(api,p)
        need(topology_pin(current)==before and network_state(api,current,aliases,created.values())==nets,
             "original_topology_changed")
        need(io.sources(current)==(db,old_path) and io.chat(db)==chat and io.config(old_path)==oldcfg
             and io.checked_config()==cfg and io.release_inputs()==release
             and validate_evidence(p,release,io.evidence,time.time())==scope,
             "stage_input_drift")
        for role,cid in created.items():
            check_created(api.container(cid),cid,role,specs[role],rev)

    for role in SERVICE:
        recheck()
        need(api.container(g.NAMES[role+"_new"],missing=True) is None,"candidate_name_occupied")
        cid=api.create(role,specs[role])
        need(re.fullmatch(g.HEX,cid) and cid not in created.values() and cid not in p["containers"].values(),
             "unexpected_created_id")
        created[role]=cid
    recheck()
    result={"revision":rev,"chat_id":chat,"images":p["images"],
            "containers":{**p["containers"],**{k+"_new":v for k,v in created.items()}},
            "verification_image":release["verification_image"],"source_revision":release["source_revision"],
            "ci_run_ids":[release["private-ci_run_id"],release["public-ci_run_id"]],"quote_sha256":QUOTE_SHA,
            "network_ids":nets,"stage":"created_without_endpoints"}
    io.publish_result(result)
    return result


class HostFiles:
    sources=staticmethod(sources)
    chat=staticmethod(enabled_chat)

    @staticmethod
    def release_inputs():
        trusted_dir(g.CONTROL/"evidence")
        return g.parse(protected(g.CONTROL/"release-inputs.json",{0},16384,public=True))

    @staticmethod
    def evidence(name):
        need(name in ("token-scope","haiku-quote"),"evidence_name")
        return protected(g.CONTROL/"evidence"/(name+".json"),{0},1024**2,public=name!="token-scope")

    @staticmethod
    def config(path):
        return g.parse(protected(path,{0,10001},16384))

    @staticmethod
    def checked_config():
        st=NEW_CONFIG.lstat()
        need(st.st_uid==st.st_gid==10001 and stat.S_IMODE(st.st_mode)==0o400,"gray_config_permissions")
        return g.parse(protected(NEW_CONFIG,{10001},16384))

    @staticmethod
    def key():
        raw=protected(KEY,{0,10001},258)
        return raw.removesuffix(b"\n").removesuffix(b"\r").decode("ascii")

    @staticmethod
    def publish_config(cfg):
        publish(NEW_CONFIG,cfg,10001,0o400)

    @staticmethod
    def publish_result(result):
        publish(g.CONTROL/"stage-result.json",result,0,0o600)


def main(args):
    need(len(args)==2 and args[0]=="--confirm-revision" and re.fullmatch(r"[a-f0-9]{40}",args[1]),
         "explicit_revision_required")
    need(sys.platform=="linux" and os.geteuid()==0,"protected_linux_host_required")
    import resource
    resource.setrlimit(resource.RLIMIT_CORE,(0,0))
    os.umask(0o077)
    trusted_dir(g.CONTROL)
    need(stat.S_IMODE(g.CONTROL.stat().st_mode)==0o700,"control_directory_permissions")
    with g.exclusive(g.CONTROL/"operation.lock",create=True):
        need(not os.path.lexists(g.CONTROL/"stage-result.json") and not os.path.lexists(NEW_CONFIG),
             "existing_stage_inspect_manually")
        plan=g.parse(protected(g.CONTROL/"stage-inputs.json",{0},16384))
        result=stage(Engine(),plan,args[1],HostFiles())
        print("STAGED (not started): site_new="+result["containers"]["site_new"]+
              " bot_new="+result["containers"]["bot_new"])


if __name__=="__main__":
    try: main(sys.argv[1:])
    except g.Blocked as exc: sys.exit("BLOCKED: "+str(exc))
    except Exception: sys.exit("BLOCKED: invalid or unavailable local dependency; inspect before retry")
