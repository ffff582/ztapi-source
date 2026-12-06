"""Offline, synthetic stage contract. Never opens a Docker socket."""
import copy
import hashlib
import json
import sqlite3
import stat
import tempfile
import time
import unittest
from pathlib import Path
from types import SimpleNamespace
from unittest.mock import patch

import gray_stage as s
import gray_gates
from test_gray_paths import FixtureFS, MOUNTS, PIDS, ROOT


def sha(text):
    return hashlib.sha256(text.encode()).hexdigest()


REV = "a" * 40
SOURCE = "b" * 40


def old(role):
    bot = role == "bot"
    service = s.SERVICE[role]
    name = service + "-experience-20261102"
    destinations = ["/data", *s.SECRETS[role]]
    return {
        "Id": sha(role), "Name": "/" + name, "Image": "sha256:" + sha(role+"0"),
        "State": {"Status":"running","Running":True,"Pid":PIDS[role],"StartedAt":"original","Paused":False,
                  "Restarting":False,"Dead":False,"OOMKilled":False}, "RestartCount": 0,
        "Path": "/"+service, "Args": [],
        "Config":{"User":"10001:10001","Env":(["TELEGRAM_SUPPORT_STORE=/data/support.db",
                  "TELEGRAM_SUPPORT_ENABLED=true","TELEGRAM_SUPPORT_CONFIG="+s.g.TG_CONFIG] if bot else
                  ["SUPPORT_STORE=/data/support.db","SUPPORT_ENABLED=true","SUPPORT_SOURCE_COMMIT=old",
                   "SUPPORT_READ_DSN=synthetic-local-only"]), "Labels":{}},
        "HostConfig":{"NetworkMode":"ztapi_app","ReadonlyRootfs":True,"CapDrop":["ALL"],
                      "SecurityOpt":["no-new-privileges"],"Privileged":False,"CapAdd":None,
                      "Memory":128 << 20,"PidsLimit":32,"NanoCpus":250000000,
                      "RestartPolicy":{"Name":"unless-stopped","MaximumRetryCount":0},
                      "Tmpfs":{"/tmp":"rw,noexec,nosuid,size=16m"}},
        "Mounts":[{"Type":"bind","Source":"/opt/"+"/".join(MOUNTS[role][d]),"Destination":d,"RW":d=="/data",
                   "Propagation":"rprivate"} for d in destinations],
        "NetworkSettings":{"Networks":{n:{"Aliases":[name],"IPAddress":"172.20.0.2",
                           "NetworkID":sha(n),"EndpointID":sha(n+role)} for n in s.NETS[role]}}}


def image(role):
    return {"Id":"sha256:"+sha(role+"1"),"Os":"linux","Config":{"User":"10001:10001",
            "Entrypoint":["/"+s.SERVICE[role]],"Labels":{s.LABEL:REV},
            "Env":["PATH=/usr/bin:/bin","OMP_THREAD_LIMIT=1"] if role=="bot" else []}}


def finance_reader():
    o=old("site")
    o.update(Id=sha("finance"),Name="/ztapi-finance-gray-"+REV[:12],
             Path="/ztapi-finance",Image="sha256:"+sha("finance-reader"))
    o["State"]["Pid"]=PIDS["finance"]
    o["Config"].update(Labels={s.LABEL:REV},Env=["FINANCE_SOURCE_COMMIT="+REV,
        "FINANCE_REPORT_ONLY=true","FINANCE_STORE=file:/data/finance.db?mode=ro&_pragma=query_only(1)",
        "FINANCE_SUPPORT_STORE=/support/support.db","FINANCE_TELEGRAM_SUPPORT_STORE=/telegram-support/support.db"])
    o["Mounts"]=[dict(Type="bind",Destination=dst,Source=ROOT+"/".join(pair),RW=False)
                 for dst,pair in MOUNTS["finance"].items()]
    o["NetworkSettings"]["Networks"]={}
    return o


def proc_executable(path,*,follow_symlinks=True):
    if (str(path),follow_symlinks) not in {("/proc/25/exe",True),("/proc/25/root/ztapi-finance",False)}:
        raise AssertionError("unexpected executable probe")
    return SimpleNamespace(st_mode=stat.S_IFREG|0o555,st_dev=7,st_ino=300)


class StageTest(unittest.TestCase):
    def test_topology_pin_ignores_only_mount_permutation(self):
        current = old("site")
        rotated = copy.deepcopy(current)
        rotated["Mounts"].reverse()
        self.assertNotEqual(current["Mounts"], rotated["Mounts"])
        expected = s.topology_pin({"site": current})
        self.assertEqual(expected, s.topology_pin({"site": rotated}))
        for field, new in (("Source", "/not-the-original"), ("RW", not rotated["Mounts"][0]["RW"])):
            changed = copy.deepcopy(rotated)
            changed["Mounts"][0][field] = new
            self.assertNotEqual(expected, s.topology_pin({"site": changed}))
        rotated["Mounts"].append(copy.deepcopy(rotated["Mounts"][0]))
        self.assertNotEqual(expected, s.topology_pin({"site": rotated}))

    def test_host_release_inputs_read_the_fixed_witness(self):
        with patch.object(s, "trusted_dir") as directory, patch.object(s, "protected", return_value=b'{"release":"pinned"}') as read:
            self.assertEqual(s.HostFiles().release_inputs(), {"release":"pinned"})
            directory.assert_called_once_with(s.g.CONTROL/"evidence")
            read.assert_called_once_with(s.g.CONTROL/"release-inputs.json", {0}, 16384, public=True)

    def test_quote_config(self):
        before={"provider":{"api_key":"synthetic-legacy-key"},"bridge":{"endpoint":s.g.OLD_ENDPOINT,
                "secret":"1"*64},"preserve":{"identity":"synthetic","preferences":[1,2,3]}}
        original=copy.deepcopy(before)
        cfg=s.new_config(before,-42,"synthetic-dedicated-test-key",s.QUOTE_SHA)
        s.g.config_pair(before,cfg,-42)
        self.assertEqual(original,before)
        p=cfg["gray"]["provider"]
        self.assertEqual(["0.1","0.5","0.01","0.125","0.2","1","0.5"],
                         [p[k] for k in s.RATES])
        self.assertEqual((4,"https://www.xcloudtoken.com/v1/messages"),(p["channel_id"],p["endpoint"]))
        self.assertIn(s.QUOTE_SHA,p["quote_evidence"])
        with self.assertRaises(s.g.Blocked):
            s.new_config(before,-42,before["provider"]["api_key"],s.QUOTE_SHA)

    def test_quote_requires_bytes_and_exact_values(self):
        raw=json.dumps(s.PUBLIC_QUOTE).encode()
        pin=hashlib.sha256(raw).hexdigest()
        with patch.object(s,"QUOTE_SHA",pin):
            self.assertEqual(s.verify_quote(raw),pin)
            with self.assertRaises(s.g.Blocked): s.verify_quote(raw+b" ")
        for change in [{"pricing_version":"wrong"},{"billing_expr":"tier(other)"},{"group_multiplier":True},
                       {"source":"http://example.invalid"},{"extra":"not-public"}]:
            bad=json.dumps({**s.PUBLIC_QUOTE,**change}).encode()
            with patch.object(s,"QUOTE_SHA",hashlib.sha256(bad).hexdigest()),self.assertRaises(s.g.Blocked):
                s.verify_quote(bad)

    def test_exact_single_group_read_only(self):
        with tempfile.TemporaryDirectory() as folder:
            path=Path(folder)/"support.db"
            db=sqlite3.connect(path)
            try:
                db.execute("create table telegram_support_groups(chat_id integer,enabled integer)")
                db.executemany("insert into telegram_support_groups values(?,?)",[(-4,1),(-7,0)])
                db.commit()
                self.assertEqual(s.enabled_chat(path),-4)
                db.execute("update telegram_support_groups set enabled=1");db.commit()
                with self.assertRaises(s.g.Blocked): s.enabled_chat(path)
            finally:
                db.close()

    def test_group_selector_rejects_view_into_unrelated_data(self):
        with tempfile.TemporaryDirectory() as folder:
            path=Path(folder)/"support.db"
            with sqlite3.connect(path) as db:
                db.execute("create table unrelated(other integer)")
                db.execute("insert into unrelated values (-42)")
                db.execute("create view telegram_support_groups as select other as chat_id, 1 as enabled from unrelated")
            db.close()
            with self.assertRaises(s.g.Blocked): s.enabled_chat(path)

    def test_create_spec_does_not_copy_active_endpoints(self):
        self.addCleanup(FixtureFS().close)
        for role in ("site","bot"):
            obj=old(role)
            body=s.create_spec(role,obj,image(role),REV,{n:sha(n) for n in s.NETS[role]},
                               old("site")["Name"][1:])
            self.assertEqual(set(body["NetworkingConfig"]["EndpointsConfig"]),set(s.NETS[role]))
            for n, ep in body["NetworkingConfig"]["EndpointsConfig"].items():
                self.assertFalse({"IPAddress","IPAMConfig","EndpointID","MacAddress"} & set(ep))
                self.assertEqual(ep.get("Aliases",[]),[old("site")["Name"][1:]] if (role,n)==("site","ztapi_app") else [])
            mounts={m["Target"]:m for m in body["HostConfig"]["Mounts"]}
            self.assertFalse(mounts["/data"]["ReadOnly"])
            self.assertTrue(all(mounts[d]["ReadOnly"] for d in s.SECRETS[role]))
            self.assertEqual(body["HostConfig"]["Memory"],obj["HostConfig"]["Memory"])
            for dest,m in mounts.items():
                expected = s.NEW_CONFIG.as_posix() if dest == s.g.TG_CONFIG else ROOT+"/".join(MOUNTS[role][dest])
                self.assertEqual(m["Source"],expected)

    def test_stage_returns_physical_config_and_cross_checks_live_finance_reader(self):
        finance=finance_reader()
        objs={"finance":finance,"site_old":old("site"),"bot_old":old("bot")}
        with FixtureFS() as fs, patch.object(s.g,"local_lock") as lock, \
             patch.object(s.g,"_stat_exe",side_effect=proc_executable), \
             patch.object(Path,"samefile",lambda a,b: fs.nodes[a.as_posix()] is fs.nodes[b.as_posix()]):
            db,cfg=s.sources(objs,REV)
            self.assertEqual(db.as_posix(),ROOT+"ztapi-telegram-support/data/support.db")
            self.assertEqual(cfg.as_posix(),ROOT+"ztapi-support/experience-20261102/secrets/bot-production.json")
            lock.assert_called_once_with(db.with_suffix(".db.runtime.lock"),PIDS["bot"])
            fs.nodes["/proc/25/root/telegram-support"]=fs.nodes["/"]
            with self.assertRaises(s.g.Blocked):
                s.sources(objs,REV)

    def test_unsafe_source_blocked(self):
        for field,value in [("Privileged",True),("CapAdd",["SYS_ADMIN"]),("NetworkMode","host"),
                            ("Memory",0),("Devices",[{}]),("SecurityOpt",["seccomp=unconfined"]),
                            ("PortBindings",{"22/tcp":[{}]})]:
            obj=old("bot");obj["HostConfig"][field]=value
            with self.assertRaises(s.g.Blocked):
                s.create_spec("bot",obj,image("bot"),REV,{n:sha(n) for n in s.NETS["bot"]},s.g.OLD_SITE)

    def test_candidate_never_started_or_addressed(self):
        state={"Running":False,"Status":"created","Pid":0,"StartedAt":"0001-01-01T00:00:00Z"}
        net={"NetworkID":sha("ztapi_app"),"IPAddress":"","EndpointID":""}
        s.inactive({"State":state,"RestartCount":0,"NetworkSettings":{"Networks":{"ztapi_app":net}}})
        for changed in ({"IPAddress":"172.20.1.9"},{"EndpointID":sha("unexpected")},{"GlobalIPv6Address":"fd00::1"}):
            with self.assertRaises(s.g.Blocked):
                s.inactive({"State":state,"RestartCount":0,"NetworkSettings":{"Networks":{"ztapi_app":dict(net,**changed)}}})
        with self.assertRaises(s.g.Blocked):
            s.inactive({"State":dict(state,StartedAt="previously-started"),"RestartCount":0,"NetworkSettings":{"Networks":{}}})
        with self.assertRaises(s.g.Blocked):
            s.inactive({"State":state,"RestartCount":0,"NetworkSettings":{"IPAddress":"172.20.0.5","Networks":{}}})

    def test_site_image_allows_only_reviewed_path_defaults(self):
        im=image("site")
        im["Config"]["Env"]=["PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"]
        s.check_image("site",im,im["Id"],REV)
        for env in (["PATH=.:/bin"],["SUPPORT_READ_DSN=synthetic"],["LD_PRELOAD=/tmp/lib"]):
            im["Config"]["Env"]=env
            with self.assertRaises(s.g.Blocked):s.check_image("site",im,im["Id"],REV)


class FakeEngine:
    def __init__(self):
        self.objects={}; self.images={}; self.creates=[]
        for role in s.SERVICE:
            o=old(role); self.objects[o["Id"]]=o
            im=image(role);self.images[im["Id"]]=im
        verify=copy.deepcopy(image("bot")); verify["Id"]="sha256:"+sha("verify")
        self.images[verify["Id"]]=verify
        self.objects[sha("finance")]=finance_reader()
        for role,name in {"main":"ztapi-server-1","nginx":"ztapi-nginx-1",
                          "mysql":"ztapi-mysql-1"}.items():
            o=old("site");o.update(Id=sha(role),Name="/"+name)
            o["NetworkSettings"]["Networks"]={}
            self.objects[o["Id"]]=o

    def container(self,key,missing=False):
        o=self.objects.get(key) or next((o for o in self.objects.values() if o["Name"]=="/"+key),None)
        if o is None and not missing: raise AssertionError("unknown inspect target")
        return copy.deepcopy(o)

    def image(self,i): return copy.deepcopy(self.images[i])

    def network(self,n):
        members={}
        for k,o in self.objects.items():
            ep=o["NetworkSettings"]["Networks"].get(n,{})
            if ep.get("EndpointID"):
                members[k]={"EndpointID":ep["EndpointID"],"IPv4Address":ep["IPAddress"]+"/24"}
        return dict(Id=sha(n),Name=n,Driver="bridge",Scope="local",Containers=members)

    def create(self,role,b):
        self.creates.append((role,copy.deepcopy(b)))
        o=old(role)
        cid=sha("new-"+role)
        o.update(Id=cid,Name="/"+s.g.NAMES[role+"_new"],Image=b["Image"],HostConfig=b["HostConfig"],
                 State=dict(Status="created",Running=False,StartedAt="0001-01-01T00:00:00Z",Pid=0,
                            Paused=False,Restarting=False,Dead=False,OOMKilled=False))
        o["Mounts"]=[dict(Destination=m["Target"],Type="bind",Propagation="rprivate",Source=m["Source"],
                          RW=not m["ReadOnly"]) for m in b["HostConfig"]["Mounts"]]
        o["Config"]={k:b[k] for k in ("User","Entrypoint","Env","Image")}
        o["Config"]["Labels"]={s.LABEL:REV}
        o["NetworkSettings"]={"Networks":copy.deepcopy(b["NetworkingConfig"]["EndpointsConfig"])}
        self.objects[cid]=o
        return cid


class FakeFiles:
    def __init__(self,api):
        self.old={"provider":{"api_key":"synthetic-old-provider"},"bridge":{"endpoint":s.g.OLD_ENDPOINT,
                  "secret":"2"*64},"other":{"retain":42}}
        self.gray=None; self.result=None
        self.docs={"haiku-quote":copy.deepcopy(s.PUBLIC_QUOTE)}
        self.plan=dict(revision=REV,containers={k+("_old" if k in s.SERVICE else ""):sha(k)
                     for k in ("main","nginx","finance","mysql","site","bot")},
            images={r+"_"+v:(old(r)["Image"] if v=="old" else image(r)["Id"])
                    for r in s.SERVICE for v in ("old","new")})
        self.inputs=dict(source_revision=SOURCE, verification_image="sha256:"+sha("verify"))
        for i,k in enumerate(("private-ci","public-ci"),1):
            name="synthetic/"+k
            self.inputs.update({k+"_repository":name,k+"_workflow_id":10+i,k+"_run_id":100+i})
            commit=REV if i==1 else SOURCE
            self.docs[k]=dict(head_sha=commit,path=".github/workflows/ztapi-financial-ci.yml",status="completed",
                              conclusion="success",id=100+i,workflow_id=10+i,repository=dict(id=i,full_name=name))
            names=("media-commercial-gates","commercial-finance","financial-integrity","usdt-settled-replay","health-integrity")
            self.docs[k+"-jobs"]=dict(total_count=5,jobs=[
                dict(name=n,id=200+j,head_sha=commit,run_id=100+i,status="completed",conclusion="success")
                for j,n in enumerate(names)])
        repo=self.inputs["public-ci_repository"]
        self.docs["public-manifest"]=dict(schema_version=1,release_commit=REV,
                                         source_repository="https://github.com/"+repo,files=["synthetic"])
        raw=self.evidence("public-manifest")
        path="PUBLIC-SOURCE-MANIFEST.json"
        self.docs["public-manifest-ref"]=dict(path=path,type="file",size=len(raw),
            url="https://api.github.com/repos/"+repo+"/contents/"+path+"?ref="+SOURCE,
            sha=hashlib.sha1(b"blob "+str(len(raw)).encode()+b"\0"+raw).hexdigest())
        self.docs["images"]=dict(revision=REV,ci_run_ids=[101,102],image_ids={
             "site_new":image("site")["Id"],"bot_new":image("bot")["Id"],"verification":self.inputs["verification_image"]})
        self.docs["token-scope"]=dict(token_id=129,allowed_models=["claude-haiku-5-5"],allowed_groups=["claude-max"],
             enabled=True,cash_unit="USD",hard_limit="10",verified_at=int(time.time()),credential_sha256=sha(self.key()))
        self.repin()

    def repin(self):
        self.inputs["proofs"]={k:s.digest(self.evidence(k)) for k in self.docs if k!="haiku-quote"}

    def release_inputs(self):return copy.deepcopy(self.inputs)

    def artifact(self,name,pin,limit=2**20):
        raw=self.evidence(name.removesuffix(".json"))
        s.need(s.digest(raw)==pin and len(raw)<=limit,"fixture_artifact_digest")
        return raw

    sources=staticmethod(s.sources)
    def chat(self,path): return -43
    def config(self,path): return copy.deepcopy(self.old)
    def key(self): return "synthetic-dedicated-test-key"
    def evidence(self,name):
        if name=="haiku-quote":
            return json.dumps(self.docs[name],indent=2).replace("\n","\r\n").encode()
        return json.dumps(self.docs[name]).encode()
    def publish_config(self,cfg): self.gray=copy.deepcopy(cfg)
    def checked_config(self): return copy.deepcopy(self.gray)
    def publish_result(self,r): self.result=copy.deepcopy(r)


class IntegrationTest(unittest.TestCase):
    def setup_pair(self):
        fs=FixtureFS()
        self.addCleanup(fs.close)
        self.exe_stat=patch.object(s.g,"_stat_exe",side_effect=proc_executable).start()
        patch.object(s.g,"local_lock").start()
        patch.object(Path,"samefile",lambda a,b: fs.nodes[a.as_posix()] is fs.nodes[b.as_posix()]).start()
        a=FakeEngine(); f=FakeFiles(a)
        self.addCleanup(patch.stopall)
        self.assertEqual(s.digest(f.evidence("haiku-quote")),s.QUOTE_SHA)
        patch.object(gray_gates,"artifact",f.artifact).start()
        return a,f

    def test_stage_requires_actual_upgraded_reader_before_config_or_create(self):
        for case in ("writer_name","revision","not_report_only","wrong_store","writable_db","missing_db",
                     "candidate_bind","extra_bind","tmp_bind","exe_overlay","different_exe"):
            with self.subTest(case=case):
                a,f=self.setup_pair()
                o=finance_reader(); a.objects[o["Id"]]=o
                if case=="writer_name": o["Name"]="/ztapi-finance-original"
                elif case=="revision": o["Config"]["Labels"][s.LABEL]="b"*40
                elif case=="not_report_only": o["Config"]["Env"].remove("FINANCE_REPORT_ONLY=true")
                elif case=="wrong_store": o["Config"]["Env"][2]="FINANCE_STORE=/data/finance.db"
                elif case=="writable_db": o["Mounts"][0]["RW"]=True
                elif case=="missing_db": o["Mounts"].pop()
                elif case in ("candidate_bind","extra_bind","tmp_bind"):
                    dst={"candidate_bind":"/candidate","extra_bind":"/other","tmp_bind":"/tmp"}[case]
                    o["Mounts"].append(dict(Type="bind",Destination=dst,Source="/synthetic",RW=False))
                elif case=="exe_overlay": o["HostConfig"]["Tmpfs"]["/ztapi-finance"]="rw"
                else:
                    def different(path,**kw):
                        st=proc_executable(path,**kw)
                        if str(path).endswith("/exe"): st.st_ino+=1
                        return st
                    self.exe_stat.side_effect=different
                with self.assertRaises(s.g.Blocked): s.stage(a,f.plan,REV,f)
                self.assertIsNone(f.gray)
                self.assertFalse(a.creates)
                self.assertIsNone(f.result)

    def test_only_local_create_then_independent_readback(self):
        a,f=self.setup_pair()
        r=s.stage(a,f.plan,REV,f)
        self.assertEqual(["site","bot"],[k for k,_ in a.creates])
        self.assertEqual(f.result,r)
        self.assertEqual(r["containers"]["bot_new"],sha("new-bot"))
        s.g.validate_plan({**{k:r[k] for k in ("revision","chat_id","images","containers")},
                           "baseline":sha("baseline"),"release_inputs":sha("inputs"),"reload_nginx":False})
        self.assertNotIn(f.key(),json.dumps(a.creates))
        self.assertNotIn("synthetic-local-only",json.dumps(r))
        self.assertNotIn(f.key(),json.dumps(r))
        self.assertEqual(f.old["bridge"]["endpoint"],s.g.OLD_ENDPOINT)

    def test_bad_sources_cannot_publish_anything(self):
        for case in ("ci","same_repo","wrong_job","four_jobs","source_is_release","manifest","images","cap","unit","scope","key","quote","image_id",
                     "old_inactive","competing_alias","existing_candidate"):
            with self.subTest(case=case):
                a,f=self.setup_pair()
                if case=="ci":f.docs["private-ci"]["conclusion"]="failure"
                elif case=="same_repo":f.docs["public-ci"]["repository"]["id"]=1
                elif case=="wrong_job":f.docs["public-ci"]["path"]="other.yml"
                elif case=="four_jobs":f.docs["private-ci-jobs"]["jobs"].pop()
                elif case=="source_is_release":f.docs["public-ci"]["head_sha"]=REV
                elif case=="manifest":f.docs["public-manifest"]["release_commit"]="d"*40
                elif case=="images":f.docs["images"]["ci_run_ids"].reverse()
                elif case=="cap":f.docs["token-scope"]["hard_limit"]="11"
                elif case=="unit":f.docs["token-scope"]["cash_unit"]="credits"
                elif case=="scope":f.docs["token-scope"]["allowed_groups"].append("default")
                elif case=="key":f.docs["token-scope"]["credential_sha256"]=sha("different")
                elif case=="quote":f.docs["haiku-quote"]["group_multiplier"]=2
                elif case=="image_id":a.images[image("site")["Id"]]["Id"]="mutable"
                elif case=="old_inactive":a.objects[sha("site")]["State"]["Running"]=False
                elif case=="competing_alias":a.objects[sha("bot")]["NetworkSettings"]["Networks"]["ztapi_app"]["Aliases"]=[s.g.OLD_SITE]
                else:
                    existing=old("site")
                    existing.update(Id=sha("existing"),Name="/"+s.g.NEW_SITE,NetworkSettings={"Networks":{}})
                    a.objects[existing["Id"]]=existing
                f.repin()
                with self.assertRaises(s.g.Blocked):s.stage(a,f.plan,REV,f)
                self.assertFalse(a.creates)
                self.assertIsNone(f.gray)
                self.assertIsNone(f.result)

    def test_post_create_drift_blocks_next_create_and_evidence(self):
        for case in ("wrong_bind","extra_ip","lost_alias","resource","old_restart","unknown"):
            with self.subTest(case=case):
                a,f=self.setup_pair()
                create=a.create
                def changed(role,body):
                    cid=create(role,body);o=a.objects[cid]
                    if case=="wrong_bind":o["Mounts"][0]["RW"]=False
                    elif case=="extra_ip":o["NetworkSettings"]["Networks"]["ztapi_app"]["IPAddress"]="172.20.1.8"
                    elif case=="lost_alias":o["NetworkSettings"]["Networks"]["ztapi_app"]["Aliases"]=[]
                    elif case=="resource":o["HostConfig"]=dict(o["HostConfig"],Memory=0)
                    elif case=="old_restart":a.objects[sha("bot")]["RestartCount"]+=1
                    else:raise s.g.Blocked("synthetic_unknown")
                    return cid
                a.create=changed
                with self.assertRaises(s.g.Blocked):s.stage(a,f.plan,REV,f)
                self.assertEqual(len(a.creates),1)
                self.assertIsNone(f.result)

    def test_engine_wire_mutation_is_only_create(self):
        calls=[]
        class Connection:
            def __init__(self,*args,**kwargs):pass
            def request(self,method,path,**kwargs):
                calls.append((method,path))
            def getresponse(self):return self
            status=201
            def read(self,n):return json.dumps({"Id":sha("safe")}).encode()
            def close(self):pass
        with patch.object(s,"LocalConnection",Connection):
            self.assertEqual(s.Engine().create("site",{}),sha("safe"))
        self.assertEqual(calls,[("POST","/v1.44/containers/create?name="+s.g.NEW_SITE)])

    def test_transport_rejects_other_mutations_before_opening_socket(self):
        with patch.object(s,"LocalConnection",side_effect=AssertionError("opened socket")):
            for method,path in (("DELETE","containers/"+sha("old")),("POST","containers/"+sha("old")+"/start"),
                                ("POST","networks/ztapi_app/connect"),("POST","containers/create?name=other"),
                                ("GET","containers/"+sha("old")+"/logs")):
                with self.assertRaises(s.g.Blocked):s.Engine()._request(method,path)
