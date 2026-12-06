"""Offline: SQLite and fake release adapters only; no Docker, network or credentials."""
import json
import re
from contextlib import closing
from copy import deepcopy
from pathlib import Path
import sqlite3
import tempfile
import unittest

import gray_finance as f
import gray_finance_cases as c


OLD = "ztapi-finance-existing"
NEW = "ztapi-finance-gray-0123456789ab"
CONF = (b"server {\n    server_name admin.ztapi.vip;\n"
        b"    location ^~ /api/admin/finance-reporting/ {\n"
        b"        resolver 127.0.0.11 valid=30s ipv6=off;\n"
        b"        set $ztapi_finance http://ztapi-finance-existing:3011;\n"
        b"        proxy_pass $ztapi_finance;\n    }\n}\n")


class RouteTests(unittest.TestCase):
    def test_rollback_refuses_known_incompatible_data_before_mutation(self):
        host=FakeHost("")
        host.conf=f.render(CONF,OLD,NEW)
        host.serving=NEW
        def unsafe():
            raise RuntimeError("dedicated_calls_keep_upgraded_reader")
        host.can_restore=unsafe
        with self.assertRaises(RuntimeError): f.transition(host,False)
        self.assertEqual((host.serving,host.writes),(NEW,0))

    def test_successful_round_trip_keeps_old_writer(self):
        h=FakeHost("")
        f.transition(h,True)
        self.assertEqual(h.serving,NEW)
        h.conf=b"# concurrent unrelated site update\n"+h.conf
        f.transition(h,False)
        self.assertEqual((h.serving,h.conf),(OLD,b"# concurrent unrelated site update\n"+CONF))

    def test_only_two_reader_paths_and_rollback_preserves_unrelated_edit(self):
        active = f.render(CONF, OLD, NEW)
        self.assertIn(b"set $ztapi_finance http://ztapi-finance-existing:3011;", active)
        self.assertEqual(active.count(b"http://"+NEW.encode()+b":3011;"), 2)
        extra = b"# unrelated later change\n"
        self.assertEqual(f.restore(extra+active, OLD, NEW), extra+CONF)
        for bad in (CONF+CONF, CONF.replace(b"admin.ztapi.vip", b"ztapi.vip"),
                    CONF.replace(b"proxy_pass $ztapi_finance;", b"proxy_pass http://elsewhere;")):
            with self.assertRaises(RuntimeError):
                f.render(bad, OLD, NEW)
        with self.assertRaises(RuntimeError):
            f.restore(active.replace(b"/report)", b"/history)"), OLD, NEW)

    def test_failed_reload_or_routed_identity_restores_original(self):
        for failure in ("test", "route"):
            host = FakeHost(failure)
            with self.assertRaises(RuntimeError):
                f.transition(host, True)
            self.assertEqual(host.conf, CONF)
            self.assertEqual(host.serving, OLD)

    def test_failed_rollback_reload_reinstates_active_reader(self):
        host=FakeHost("")
        f.transition(host,True)
        active=host.conf
        host.fail="test"
        with self.assertRaises(RuntimeError): f.transition(host,False)
        self.assertEqual((host.conf,host.serving),(active,NEW))

    def test_reload_rejects_inode_replacement_after_nginx_test(self):
        from unittest.mock import Mock,patch
        host=object.__new__(f.Host)
        host._conf_seen=(1,2,3,4)
        host.p={"nginx_id":"n"}
        host.config=Mock(return_value=CONF)
        def raced(*args):
            host._conf_seen=(1,5,3,4)
        with patch.object(f,"docker",side_effect=raced) as docker:
            with self.assertRaisesRegex(RuntimeError,"nginx_reload_drift"): host.reload()
            docker.assert_called_once_with("exec","n","nginx","-t")

    def test_unknown_config_never_overwritten(self):
        host = FakeHost("concurrent")
        with self.assertRaises(RuntimeError):
            f.transition(host, True)
        self.assertTrue(host.conf.startswith(b"# other owner"))
        self.assertEqual(host.writes, 1)


class FakeHost:
    old, new = OLD, NEW
    witness = None
    p = {"nginx_sha256":f.digest(CONF)}

    def __init__(self, fail):
        self.fail, self.conf, self.serving, self.writes = fail, CONF, OLD, 0

    def check(self, forward=True):
        pass

    def compare_live(self):
        pass

    def can_restore(self):
        pass

    def config(self):
        return self.conf

    def owns_config(self,data):
        return self.conf==data

    def replace(self, original, changed):
        self.assert_equal(original, self.conf)
        self.writes += 1
        self.conf = changed

    @staticmethod
    def assert_equal(a,b):
        if a != b:
            raise RuntimeError("cas")

    def reload(self):
        if self.fail in ("test", "concurrent"):
            if self.fail == "concurrent":
                self.conf = b"# other owner\n"+self.conf
            self.fail = ""
            raise RuntimeError("test")
        self.serving = NEW if NEW.encode() in self.conf else OLD

    def routed(self, target):
        if self.fail == "route" and target == NEW:
            raise RuntimeError("different reader")
        self.assert_equal(self.serving,target)

    def verify(self):
        self.routed(NEW)


class CasesTests(unittest.TestCase):
    def test_empty_invoice_month_and_frozen_history_are_independent(self):
        from gray_finance_smoke_test import support_schema
        with tempfile.TemporaryDirectory() as td:
            root=Path(td)
            site,tg=root/"site.db",root/"tg.db"
            for path in (site,tg):support_schema(path)
            ids=c.seed(site,"2025-10",17)
            month,real=c.history_ids([site,tg],"2025-11")
            self.assertEqual((month,real),("2025-10",set(ids.values())))
            db=root/"base.db"
            with closing(sqlite3.connect(db)) as conn:
                conn.execute("create table financial_facts(kind,ref,previous_id,idempotency_key,payload,payload_hash,operator_id,created_at)")
            before=f.file_digest(db)
            channel,invoice,fixture=c.invoice_copy(db,root,"2025-11")
            self.assertNotEqual(fixture,db)
            self.assertEqual(before,f.file_digest(db))
            with closing(sqlite3.connect(fixture)) as conn:
                doc=json.loads(conn.execute("select payload from financial_facts").fetchone()[0])
            self.assertEqual(doc,invoice)
            self.assertEqual(doc["channel_id"],channel)
            self.assertIs(doc["complete"],True)
            self.assertEqual(doc["supplier"],"synthetic-gray-only")
            with self.assertRaises(Exception): c.invoice_copy(db,root,"2025-11")
            self.assertEqual(f.history_stream({"customer_service_costs":[],"costs":[]}).count(b"\n"),1)

    def test_snapshot_includes_wal_and_fixtures_do_not_touch_source(self):
        with tempfile.TemporaryDirectory() as td:
            source, dest = Path(td)/"support.db", Path(td)/"clone.db"
            db = sqlite3.connect(source)
            try:
                db.execute("pragma journal_mode=wal")
                db.execute("create table support_calls(id primary key,user_id,conversation_id,user_message_id,idempotency_key unique,request_hash,channel_id,supplier,model,environment,dispatched,started_at)")
                db.execute("create table support_call_receipts(call_id primary key,reply_message_id,outcome,input_tokens,output_tokens,cache_read_tokens,quote_cost_u,upstream_credit,actual_cost_u,upstream_request_id,quote_evidence,actual_evidence,created_at)")
                db.execute("create table marker(v)")
                db.execute("insert into marker values(17)")
                db.commit()
                c.snapshot(source, dest)
                cases = c.seed(dest, "2026-03", 4)
                with closing(sqlite3.connect(dest)) as check:
                    self.assertEqual(check.execute("select * from marker").fetchall(), [(17,)])
                    self.assertEqual(check.execute("select count(*) from support_calls").fetchone(),(len(cases),))
                    cols = check.execute("select input_tokens,cache_read_tokens,output_tokens,quote_cost_u,actual_cost_u,quote_evidence from support_call_receipts where call_id=?",(cases["mixed"],)).fetchone()
                    self.assertEqual(cols[:5], (28,3,17,"0.00008288",None))
                    self.assertEqual(json.loads(cols[5])["cache_write_1h_tokens"],7)
                self.assertEqual(db.execute("select count(*) from support_calls").fetchone(),(0,))
                with self.assertRaises(Exception):
                    c.snapshot(source, dest)
            finally:
                db.close()


def synthetic_reports(candidate=True):
    ids={name:f"{i:032x}" for i,name in enumerate(c.SAMPLES,1)}
    before=dict(customer_service_costs=[{"call_id":"prior"}],customer_service_confirmed_total="0",
                customer_service_estimate_total="0",customer_service_xcloud_credit_total="0")
    after=dict(customer_service_costs=list(before["customer_service_costs"]),
               customer_service_confirmed_total="0.000090",customer_service_estimate_total="0.003145",
               customer_service_xcloud_credit_total="0.00632560")
    for name,(inp,read,out,cash,credit,debit,_) in c.SAMPLES.items():
        cid=ids[name]
        row=dict(call_id=cid,source_ref="support:"+cid,input_token_scope="inclusive",
                 input_tokens=inp,cache_read_tokens=read,output_tokens=out,amount=debit or cash or "",
                 net_credit=credit,status="unconfirmed",coverage="unknown",evidence_type="")
        if cash is not None: row["status"]="estimate"
        if name=="not_sent": row.update(status="confirmed",coverage="extra",evidence_type="local_execution")
        if name=="legacy": row.update(coverage="included",evidence_type="quote")
        if name in ("mixed","no_write","debit"):
            split=(0,0) if name=="no_write" else (5,7)
            if candidate: row.update(cache_write_5m_tokens=split[0],cache_write_1h_tokens=split[1])
            else: row["coverage"]="included"
            row.update(evidence_type="quote",evidence=json.dumps(c.quote(*split)))
        if debit: row.update(status="confirmed",evidence_type="supplier_statement",evidence="synthetic-supplier-debit")
        after["customer_service_costs"].append(row)
    return before,after,ids


class EvidenceTests(unittest.TestCase):
    def test_anonymous_401_requires_matching_actual_upstream_and_no_auth(self):
        from unittest.mock import Mock,patch
        h=object.__new__(f.Host)
        h.p={"nginx_id":"7"*64}
        nonce="a"*32
        h.witness=("172.16.0.9",nonce)
        o={"NetworkSettings":{"Networks":{"ztapi_app":{"IPAddress":"172.16.0.3"}}}}
        def call(header,code):
            raw=(f"HTTP/1.1 {code}\r\n"+header+'\r\n{"success":false,"message":"authentication_required"}').encode()
            runner=Mock(return_value=raw)
            with patch.object(f,"obj",return_value=o),patch.object(f,"command",runner):
                h.anonymous("8"*64,f.PREFIX+"report",routed=True,active=True)
            args=runner.call_args.args[0]
            self.assertFalse(any("authorization" in k.lower() or "bearer" in k.lower() for k in args))
            self.assertNotIn("--config",args)
            self.assertIn("admin.ztapi.vip:443:172.16.0.3",args)
        call("X-ZTAPI-Gray-Read-Probe: "+nonce+"\r\n",401)
        with self.assertRaises(RuntimeError): call("",401)
        with self.assertRaises(RuntimeError): call("X-ZTAPI-Gray-Read-Probe: wrong\r\n",401)
        with self.assertRaises(RuntimeError): call("X-ZTAPI-Gray-Read-Probe: "+nonce+"\r\n",200)

    def test_source_and_live_runtime_env_do_not_inherit_user_tokens(self):
        env=dict(FINANCE_STORE="/data/finance.db",FINANCE_READ_DRIVER="mysql",
                 FINANCE_LISTEN=":3011",FINANCE_ADMIN_ORIGIN="https://admin.ztapi.vip",
                 FINANCE_SUPPORT_STORE="/support/support.db",FINANCE_TELEGRAM_SUPPORT_STORE="/telegram-support/support.db",
                 UNRELATED_BEARER="synthetic sentinel",FINANCE_READ_DSN="synthetic",
                 ZTAPI_SESSION_SIGNING_KEY="synthetic service key")
        live=f.reader_env(env,"3"*40)
        self.assertNotIn("UNRELATED_BEARER",live)
        self.assertNotIn(env["ZTAPI_SESSION_SIGNING_KEY"],f.Shadow("3"*40).env.values())

    def test_late_history_drift_prevents_route_change(self):
        host=FakeHost("")
        def drift():
            raise RuntimeError("late_history_drift")
        host.compare_live=drift
        with self.assertRaises(RuntimeError):
            f.transition(host,True)
        self.assertEqual(host.conf,CONF)
        self.assertEqual(host.writes,0)

    def test_shadow_is_fresh_synthetic_identity_without_writer_environment(self):
        first,second=f.Shadow("a"*40),f.Shadow("a"*40)
        self.assertNotEqual(first.env["ZTAPI_SESSION_SIGNING_KEY"],second.env["ZTAPI_SESSION_SIGNING_KEY"])
        self.assertEqual(first.env["FINANCE_READ_DRIVER"],"sqlite")
        self.assertIn("mode=ro",first.env["FINANCE_READ_DSN"])
        self.assertEqual(first.env["FINANCE_LISTEN"],"127.0.0.1:3011")
        with tempfile.TemporaryDirectory() as td:
            path=Path(td)/"source.db"
            c.synthetic_source(path)
            with closing(sqlite3.connect(path)) as db:
                self.assertEqual(db.execute("select id,role,status from users").fetchall(),[(c.ACTOR,3,1)])
                self.assertEqual(db.execute("select count(*) from balance_ledgers").fetchone(),(0,))

    def test_actual_upstream_witness_round_trip_preserves_security_headers(self):
        conf=CONF.replace(b"    location ^~",b'    add_header X-Frame-Options DENY always;\n    location ^~')
        witness=("172.20.0.4","a"*32)
        active=f.render(conf,OLD,NEW,witness)
        self.assertIn(b"$upstream_addr",active)
        self.assertIn(b"172[.]20[.]0[.]4:3011",active)
        self.assertIn(b"    add_header X-Frame-Options DENY always;",active)
        self.assertEqual(f.restore(active,OLD,NEW,witness),conf)
        with self.assertRaises(RuntimeError): f.render(CONF,OLD,NEW,witness)

    def test_upstream_map_uses_one_case_sensitive_exact_regex(self):
        ip,nonce="192.168.100.200","ab"*16
        mapping,_=f.witness_text((ip,nonce))
        head,default,entry,end=mapping.decode("ascii").splitlines()
        self.assertEqual(head,'map "$http_x_ztapi_gray_read_probe|$upstream_addr" $gray_finance_proof {')
        self.assertEqual((default.strip(),end),('default "";',"}"))
        key,value=entry.split()
        self.assertEqual(value,f'"{nonce}";')
        self.assertTrue(key.startswith("~^") and key.endswith(r"\z"))
        # Python <3.14 spells PCRE's absolute end-of-subject anchor \Z.
        pattern=re.compile(key[1:-2]+r"\Z")
        addr=ip+":3011"
        exact=nonce+"|"+addr
        self.assertIsNotNone(pattern.search(exact))
        for other in ("x"+exact,exact+"x",exact+"\n",exact.upper(),exact.replace("|","/"),
                      exact.replace(".","x"),exact.replace(ip,"192.168.100.201"),
                      exact.replace(":3011",":3012"),exact+"0",exact+", "+addr,exact+" : "+addr):
            with self.subTest(other=other):
                self.assertIsNone(pattern.search(other))

    def test_handoff_uses_both_replays_and_actual_identities(self):
        import gray_gates
        base,after,ids=synthetic_reports()
        base["customer_service_costs"][0]["private_marker"]="synthetic-do-not-export"
        history=f.history_stream(base)
        self.assertNotIn(b"synthetic-do-not-export",history)
        base,after,ids=synthetic_reports()
        _,old_report,_=synthetic_reports(False)
        old_cases=c.check_cases(synthetic_reports()[0],old_report,ids,False)
        new_cases=c.check_cases(synthetic_reports()[0],after,ids,True)
        from unittest.mock import Mock,patch
        obj={"Path":"/ztapi-finance","Id":"2"*64,"Image":"sha256:"+"b"*64,
             "Config":{"Labels":{"org.opencontainers.image.revision":"4"*40}},
             "State":dict(Paused=False,Restarting=False,Dead=False,OOMKilled=False,Status="running",StartedAt="pinned")}
        record={"deployed_cases":old_cases,"candidate_cases":new_cases,
                "historical_report_sha256":f.digest(history),"reader":f.identity(obj)}
        h=object.__new__(f.Host)
        h.old,h.new,h.cid,h.witness=OLD,NEW,obj["Id"],None
        h.check=Mock()
        h.config=Mock(return_value=f.render(CONF,OLD,NEW))
        h.routed=Mock()
        h.paths={}
        h.p={"revision":"4"*40,"month":"2026-11"}
        h.record=record
        h.core={"writer":{"image_id":"sha256:"+"a"*64},"nginx":{},"main":{}}
        with patch.object(f,"obj",return_value=obj):
            result=h.verify()
        gray_gates.finance_gate(obj,h.p["revision"],record,result)
        with self.assertRaises(Exception):
            gray_gates.finance_gate({**obj,"Id":"7"*64},h.p["revision"],record,result)

    def test_old_and_new_require_their_respective_semantics(self):
        for candidate in (False,True):
            base,report,ids=synthetic_reports(candidate)
            self.assertEqual(set(c.check_cases(base,report,ids,candidate)),set(c.SAMPLES))
            with self.assertRaises(RuntimeError):
                c.check_cases(base,report,ids,not candidate)

    def test_reject_missing_tier_false_zero_historical_drift_and_duplicate(self):
        base,report,ids=synthetic_reports()
        for case,field,value in (("mixed","cache_write_1h_tokens",0),("missing","amount","0"),
                                 ("debit","coverage","included"),("mixed","input_tokens",13),
                                 ("interrupted","cache_read_tokens",0)):
            bad=deepcopy(report)
            next(x for x in bad["customer_service_costs"] if x["call_id"]==ids[case])[field]=value
            with self.assertRaises(RuntimeError): c.check_cases(base,bad,ids,True)
        for mutate in (lambda x:x["customer_service_costs"].pop(0),
                       lambda x:x["customer_service_costs"].append(x["customer_service_costs"][-1]),
                       lambda x:x.update(customer_service_confirmed_total="0.0002")):
            bad=deepcopy(report)
            mutate(bad)
            with self.assertRaises(RuntimeError): c.check_cases(base,bad,ids,True)

    def test_history_digest_only_ignores_observation_metadata(self):
        a={"as_of":"a","source_commit":"r1","actual_cost":None,"referral":{"as_of":"x","paid":"1"}}
        b={"as_of":"b","source_commit":"r2","actual_cost":None,"referral":{"as_of":"y","paid":"1"}}
        self.assertEqual(c.history_digest(a),c.history_digest(b))
        b["actual_cost"]="0"
        self.assertNotEqual(c.history_digest(a),c.history_digest(b))

    def test_history_issue_order_is_not_evidence_but_each_occurrence_is(self):
        a={"code":"pending","ref":"test:a","user_id":1}
        b={"code":"pending","ref":"test:b","user_id":2}
        before={"issues":[a,b,a],"customer_service_costs":[{"amount":"1"},{"amount":"2"}]}
        reordered={**before,"issues":[b,a,a]}
        self.assertEqual(c.history_digest(before),c.history_digest(reordered))
        self.assertEqual(before["issues"],[a,b,a])
        for changed in ([a,b], [a,b,b], [a,b,a,a], [a,b,{**a,"ref":"other"}],
                        [a,b,{**a,"user_id":3}], [a,b,{**a,"code":"different"}]):
            with self.subTest(changed=changed):
                self.assertNotEqual(c.history_digest(before),c.history_digest({**before,"issues":changed}))
        self.assertNotEqual(c.history_digest(before),c.history_digest(
            {**before,"customer_service_costs":list(reversed(before["customer_service_costs"]))}))

    def test_history_issue_order_does_not_coerce_null_missing_or_empty(self):
        self.assertEqual(len({c.history_digest(r) for r in ({},{"issues":None},{"issues":[]})}),3)

    def test_verify_rejects_reader_restart_even_with_same_revision(self):
        from unittest.mock import Mock,patch
        h=object.__new__(f.Host)
        h.old,h.new,h.cid,h.witness=OLD,NEW,"c"*64,None
        h.config=Mock(return_value=f.render(CONF,OLD,NEW))
        h.routed,h.check=Mock(),Mock()
        h.record={"reader":dict(container_id=h.cid,image_id="same",started_at="before")}
        observed={"Id":h.cid,"Image":"same","State":dict(Status="running",Paused=False,Restarting=False,StartedAt="after")}
        with patch.object(f,"obj",return_value=observed), self.assertRaises(RuntimeError): h.verify()
        h.routed.assert_called_once_with(NEW)


if __name__ == "__main__":
    unittest.main()
