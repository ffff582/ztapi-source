"""Opt-in offline smoke: compile the local candidate and query only its synthetic loopback process."""
from contextlib import closing, contextmanager
import http.client
import json
import os
from pathlib import Path
import socket
import sqlite3
import subprocess
import tempfile
import time
import unittest

import gray_finance as f
import gray_finance_cases as c

SERVER=Path(__file__).resolve().parents[2]


@contextmanager
def process(binary,env):
    p=subprocess.Popen([str(binary)],env=env,stdin=subprocess.DEVNULL,stdout=subprocess.DEVNULL,
                       stderr=subprocess.DEVNULL,creationflags=getattr(subprocess,"CREATE_NO_WINDOW",0))
    try:
        yield lambda: p.poll()
    finally:
        p.terminate()
        p.wait(timeout=10)
        del p  # release the Windows process handle before removing its executable


def fetch(port,path,headers=None):
    with closing(http.client.HTTPConnection("127.0.0.1",port,timeout=3)) as conn:
        conn.request("GET",path,headers=headers or {})
        resp=conn.getresponse()
        return resp.status,json.loads(resp.read(2**20))


def ready(poll,port):
    for _ in range(60):
        if poll() is not None:
            raise AssertionError("synthetic finance process exited at startup")
        try:
            if fetch(port,"/healthz")[0]==200: return
        except OSError:
            pass
        time.sleep(.1)
    raise AssertionError("synthetic finance health timeout")


@contextmanager
def scratch():
    td=tempfile.TemporaryDirectory()
    try:
        yield td.name
    finally:
        for n in range(40):
            try:
                td.cleanup()
                break
            except PermissionError:
                if n==39: raise
                time.sleep(.15)


def support_schema(path):
    with closing(sqlite3.connect(path)) as db,db:
        db.execute("create table support_calls(id primary key,user_id integer,conversation_id text,"
                   "user_message_id integer,idempotency_key unique,request_hash text,channel_id integer,"
                   "supplier text,model text,environment text,dispatched boolean,started_at datetime)")
        db.execute("create table support_call_receipts(call_id primary key,reply_message_id integer,"
                   "outcome text,input_tokens integer,output_tokens integer,cache_read_tokens integer,"
                   "quote_cost_u text,upstream_credit text,actual_cost_u text,upstream_request_id text,"
                   "quote_evidence text,actual_evidence text,created_at datetime)")


@unittest.skipUnless(os.environ.get("GRAY_FINANCE_OFFLINE_SMOKE")=="1","opt-in local Go build")
class CandidateProcess(unittest.TestCase):
    def test_read_only_runtime_real_report_seven_calls(self):
        # Refuse a build unless the caller explicitly selected its offline caches.
        self.assertEqual(os.environ["GOPROXY"],"off")
        self.assertTrue(all(os.environ.get(k) for k in ("GOCACHE","GOMODCACHE","GOTMPDIR")))
        with scratch() as td:
            root=Path(td)
            exe=root/("finance.exe" if os.name=="nt" else "finance")
            build=subprocess.run(["go","build","-buildvcs=false","-mod=readonly","-p","2","-o",str(exe),
                                  "./cmd/ztapi-finance"],cwd=SERVER,stdout=subprocess.DEVNULL,
                                 stderr=subprocess.DEVNULL,timeout=180)
            self.assertEqual(build.returncode,0,"offline candidate build")
            source,fin,site,tg=(root/x for x in ("source.db","finance.db","site.db","tg.db"))
            c.synthetic_source(source)
            support_schema(site)
            support_schema(tg)
            with closing(socket.socket()) as sock:
                sock.bind(("127.0.0.1",0))
                port=sock.getsockname()[1]
            shadow=f.Shadow("a"*40)
            env={k:os.environ[k] for k in ("SYSTEMROOT","TEMP","TMP") if k in os.environ}
            env.update(shadow.env,FINANCE_READ_DSN="file:"+source.as_posix()+"?mode=ro",
                       FINANCE_STORE=str(fin),FINANCE_LISTEN="127.0.0.1:"+str(port),
                       FINANCE_SUPPORT_STORE=str(site),FINANCE_TELEGRAM_SUPPORT_STORE=str(tg))
            # SQLite finance.NewStore creates only the disposable test schema.
            with process(exe,env) as p: ready(p,port)
            month="2025-01"
            previous="2024-12"
            prior_id="1"*32
            with closing(sqlite3.connect(site)) as db,db:
                db.execute("insert into support_calls(id,channel_id,supplier,model,dispatched,started_at)"
                           " values(?,17,'synthetic','deepseek-flash',1,'2024-12-03 01:00:00+00:00')",(prior_id,))
                db.execute("insert into support_call_receipts(call_id,input_tokens,output_tokens,cache_read_tokens,"
                           "outcome,quote_cost_u,quote_evidence,created_at) values(?,15,3,0,'completed','0.002',"
                           "'legacy-synthetic','2024-12-03 01:00:01+00:00')",(prior_id,))
            env["FINANCE_STORE"]="file:"+fin.as_posix()+"?mode=ro&_pragma=query_only(1)"
            url=f.PREFIX+"report?month="+month
            # These bytes are fresh synthetic values, never read from the host.
            auth={"Authorization":"Bearer "+f.release.jwt(shadow.env["ZTAPI_SESSION_SIGNING_KEY"],c.ACTOR),
                  "New-Api-User":str(c.ACTOR)}
            with process(exe,env) as p:
                ready(p,port)
                self.assertEqual(fetch(port,url)[0],401)
                status,data=fetch(port,url,auth)
                self.assertEqual(status,200)
                before=data["data"]
                self.assertEqual(before["costs"],[])
                self.assertEqual(before["customer_service_costs"],[])
                self.assertEqual(c.history_ids([site,tg],month),(previous,{prior_id}))
                status,hist=fetch(port,url.replace(month,previous),auth)
                self.assertEqual(status,200)
                rows=hist["data"]["customer_service_costs"]
                self.assertEqual([(r["call_id"],r["amount"]) for r in rows],[(prior_id,"0.002")])
            originals={file:f.file_digest(file) for file in (fin,site,tg)}
            channel,bill,private_fixture=c.invoice_copy(fin,root,month)
            tg_fixture=root/"synthetic-tg.db"
            c.snapshot(tg,tg_fixture)
            ids=c.seed(tg_fixture,month,channel)
            env["FINANCE_STORE"]="file:"+private_fixture.as_posix()+"?mode=ro&_pragma=query_only(1)"
            env["FINANCE_TELEGRAM_SUPPORT_STORE"]=str(tg_fixture)
            with process(exe,env) as p:
                ready(p,port)
                status,data=fetch(port,url,auth)
                self.assertEqual(status,200)
                self.assertEqual(data["data"]["support_source_status"],"available")
                self.assertEqual(len(data["data"]["costs"]),1)
                self.assertTrue(all(data["data"]["costs"][0].get(k)==v for k,v in bill.items()))
                cases=c.check_cases(before,data["data"],ids,True)
                self.assertEqual(len(cases),7)
                self.assertIsNone(cases["missing"]["amount"])
            self.assertTrue(all(f.file_digest(file)==sha for file,sha in originals.items()))
