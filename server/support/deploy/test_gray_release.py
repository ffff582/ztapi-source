"""Offline release tests. No Docker daemon, network, credentials or customer data."""
import copy
from contextlib import ExitStack, closing, redirect_stderr
import http.client
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
import io
import json
import secrets
import sqlite3
import ssl
import tarfile
import tempfile
from threading import Thread
import unittest
from pathlib import Path
from unittest.mock import Mock, patch

import gray_release as g


class PublicGates(unittest.TestCase):
    hosts = ("ztapi.vip", "www.ztapi.vip")

    def check_pricing(self, snapshots, *, bridge_status=404, support_status=401,
                      periods=1, transport_errors=()):
        import gray_gates as gates

        created, requests = [], []
        errors = iter(transport_errors)

        def connect(host, *, timeout):
            status, data = snapshots[host]
            conn = Mock()
            created.append((host, conn))

            def request(method, path, *args, **kwargs):
                requests.append((host, method, path))
                routes = {
                    ("GET", "/api/pricing"): (status, {"success": True, "data": data}),
                    ("POST", "/internal/telegram-support"): (bridge_status, {}),
                    ("GET", "/api/support/config"): (support_status, {}),
                }
                code, body = routes[method, path]
                failure = next(errors, None)
                read = Mock(return_value=json.dumps(body).encode(), side_effect=failure)
                conn.getresponse.return_value = Mock(status=code, length=0, read=read)

            conn.request.side_effect = request
            return conn

        with patch.object(gates.http.client, "HTTPSConnection", side_effect=connect), \
             patch.object(gates.time, "sleep") as wait, closing(gates.PublicProbes()) as probes:
            for _ in range(periods):
                gates.public_gates(self.hosts, self.hosts[0], probes)
        for _, conn in created:
            conn.close.assert_called_once()
        return [host for host, _ in created], requests, [call.args[0] for call in wait.call_args_list]

    @staticmethod
    def models(statuses):
        return [{"model_name": f"zt-test-{i}", "connectivity_status": status}
                for i, status in enumerate(statuses)]

    def test_healthy_lights_can_vary_by_host(self):
        self.check_pricing({
            self.hosts[0]: (200, self.models(["green"] * 8 + ["standby"] * 20 + ["gray"])),
            self.hosts[1]: (200, self.models(["green"] + ["gray"] * 28)),
        })

    def test_unhealthy_lights_or_inventory_fail_on_either_host(self):
        good = self.models(["green"] * 10 + ["standby"] * 19)
        invalid = {
            "red": self.models(["green"] * 28 + ["red"]),
            "yellow": self.models(["green"] * 28 + ["yellow"]),
            "unknown": self.models(["green"] * 28 + ["unknown"]),
            "no green": self.models(["standby"] * 28 + ["gray"]),
            "missing model": good[:-1],
            "extra model": self.models(["green"] * 30),
            "duplicate model": good[:-1] + [good[0]],
            "empty model name": good[:-1] + [{"model_name": "", "connectivity_status": "standby"}],
        }
        for name, rows in invalid.items():
            with self.subTest(case=name), self.assertRaisesRegex(g.Blocked, "public_lights_changed"):
                self.check_pricing({self.hosts[0]: (200, good), self.hosts[1]: (200, rows)})
        with self.assertRaisesRegex(g.Blocked, "public_pricing_unavailable"):
            self.check_pricing({self.hosts[0]: (503, good), self.hosts[1]: (200, good)})

    def test_bridge_and_site_checks_remain_required(self):
        snapshots = {host: (200, self.models(["green"] * 10 + ["standby"] * 19))
                     for host in self.hosts}
        with self.assertRaisesRegex(g.Blocked, "internal_bridge_exposed"):
            self.check_pricing(snapshots, bridge_status=200)
        with self.assertRaisesRegex(g.Blocked, "original_site_route_unavailable"):
            self.check_pricing(snapshots, support_status=200)

    def test_four_handover_phases_reuse_one_connection_per_domain(self):
        snapshots = {host: (200, self.models(["green"] + ["gray"] * 28)) for host in self.hosts}
        hosts, requests, delays = self.check_pricing(snapshots, periods=4)
        self.assertEqual(hosts, list(self.hosts))
        self.assertEqual(len(requests), 20)
        self.assertEqual(delays, [])

    def test_reconnect_retries_only_the_failed_probe_after_transient_transport_errors(self):
        snapshots = {host: (200, self.models(["green"] + ["gray"] * 28)) for host in self.hosts}
        for failure in (ssl.SSLEOFError(), http.client.RemoteDisconnected(), TimeoutError()):
            with self.subTest(error=type(failure).__name__):
                hosts, requests, delays = self.check_pricing(
                    snapshots, periods=2, transport_errors=[None, failure, failure, failure])
                self.assertEqual(hosts, [self.hosts[0]] * 4 + [self.hosts[1]])
                self.assertEqual(delays, [1.2, 2.4, 3.6])
                self.assertEqual(requests[1:5], [(self.hosts[0], "POST", "/internal/telegram-support")] * 4)
                self.assertEqual(len(requests), 13)

    def test_transport_exhaustion_is_bounded_and_closes_every_connection(self):
        import gray_gates as gates
        connections = [Mock(request=Mock(side_effect=ssl.SSLEOFError("must not be logged")))
                       for _ in range(4)]
        with patch.object(gates.http.client, "HTTPSConnection", side_effect=connections) as connect, \
             patch.object(gates.time, "sleep") as wait:
            with self.assertRaisesRegex(g.Blocked, "^public_probe_transport_error$"):
                gates.public_gates(self.hosts, self.hosts[0])
        self.assertEqual(connect.call_count, 4)
        self.assertEqual([call.args[0] for call in wait.call_args_list], [1.2, 2.4, 3.6])
        for conn in connections:
            conn.close.assert_called_once()

    def test_actual_http11_socket_reuse_with_nonempty_status_bodies(self):
        import gray_gates as gates
        requests = []
        pricing = json.dumps({"success": True, "data": self.models(["green"] * 29)}).encode()

        class Fixture(BaseHTTPRequestHandler):
            protocol_version = "HTTP/1.1"

            def serve(self, status, body):
                requests.append((self.client_address, self.path, self.headers.get("Connection")))
                self.send_response_only(status)
                self.send_header("Content-Length", str(len(body)))
                self.end_headers()
                self.wfile.write(body)

            def do_GET(self):
                if self.path == "/api/pricing":
                    self.serve(200, pricing)
                else:
                    self.serve(401, b"Auth required")

            def do_POST(self):
                self.rfile.read(int(self.headers["Content-Length"]))
                self.serve(404, b"Not found")

        with ThreadingHTTPServer(("127.0.0.1", 0), Fixture) as server:
            worker = Thread(target=server.serve_forever, args=(0.05,), daemon=True)
            worker.start()
            try:
                with patch.object(gates.http.client, "HTTPSConnection", side_effect=lambda host, timeout:
                        http.client.HTTPConnection(*server.server_address, timeout=timeout)), \
                     closing(gates.PublicProbes()) as probes:
                    for _ in range(4):
                        gates.public_gates(self.hosts, self.hosts[0], probes)
            finally:
                server.shutdown()
                worker.join(timeout=3)
        self.assertEqual(len(requests), 20)
        self.assertEqual(len({addr for addr, _, _ in requests}), 2)
        self.assertTrue(all(policy == "keep-alive" for _, _, policy in requests))


class Contracts(unittest.TestCase):
    def test_attestations_only_stat_the_complete_operator_named_set(self):
        import gray_gates as gates
        only = "/synthetic/protected/one"
        st = Mock(st_dev=7,st_ino=9,st_size=12,st_mtime_ns=44,st_mode=0o100400)
        with patch.object(gates,"ATTESTATION_PATHS",(only,)), \
             patch.object(gates,"stat_named_file",return_value=st) as metadata, \
             patch.object(gates,"file_bytes",side_effect=AssertionError("no file reads")):
            for values in ([],[only,only],[only,"/other"],["/synthetic/protected/*"],["/other"]):
                with self.assertRaises(g.Blocked):
                    gates.attestation_metadata(values)
            metadata.assert_not_called()
            self.assertEqual(gates.attestation_metadata([only]),
                             [[only,{"dev":7,"inode":9,"size":12,"mtime_ns":44,"mode":0o100400}]])
            metadata.assert_called_once_with(only)
        with ExitStack() as stack:
            stack.enter_context(patch.object(gates,"ATTESTATION_PATHS",(only,)))
            for name,flag in (("O_PATH",1),("O_NOFOLLOW",2),("O_DIRECTORY",4)):
                stack.enter_context(patch.object(gates.os,name,flag,create=True))
            opened = stack.enter_context(patch.object(gates.os,"open",side_effect=[10,11,12]))
            stack.enter_context(patch.object(gates.os,"close"))
            observed = stack.enter_context(patch.object(gates.os,"stat",return_value=st))
            self.assertIs(gates.stat_named_file(only),st)
            self.assertEqual([c.args for c in opened.call_args_list],
                             [("/",7),("synthetic",7),("protected",7)])
            observed.assert_called_once_with("one",dir_fd=12,follow_symlinks=False)

    def test_monitor_needs_fresh_latest_success_for_current_service_invocation(self):
        from gray_gates import journal_status
        unit = "ztapi-xc-margin@claude-max.service"
        invocation = "a"*32
        row = {"_SYSTEMD_UNIT":unit, "_SYSTEMD_INVOCATION_ID":invocation, "PRIORITY":"6",
               "__REALTIME_TIMESTAMP":"100000000", "MESSAGE":"monitor done unresolved=0 withheld_models=[]"}
        evidence=journal_status(row,unit,invocation,10,now=103)
        self.assertEqual(evidence["invocation"],invocation)
        self.assertEqual(evidence["timestamp_us"],100000000)
        self.assertNotIn("MESSAGE",evidence)
        for delta in ({"PRIORITY":"3"},{"MESSAGE":"ERROR unresolved=0 withheld_models=[]"},
                      {"MESSAGE":"unresolved=1 withheld_models=[]"},{"MESSAGE":"no fresh summary"},
                      {"MESSAGE":"unresolved=0 withheld_models=[1]"},{"_SYSTEMD_INVOCATION_ID":"b"*32},
                      {"__REALTIME_TIMESTAMP":"10000000"}):
            with self.assertRaises(g.Blocked):
                journal_status({**row,**delta},unit,invocation,10,now=103)

    def test_public_manifest_must_be_the_blob_at_source_bound_to_private_release(self):
        from gray_gates import verify_export
        s,r = "a"*40,"b"*40
        repo="example/source"
        raw=g.json.dumps(dict(schema_version=1,release_commit=r,source_repository="https://github.com/"+repo,
                              files=[{"path":"fixture"}])).encode()
        path="PUBLIC-SOURCE-MANIFEST.json"
        ref=dict(type="file",size=len(raw),path=path,
                 url=f"https://api.github.com/repos/{repo}/contents/{path}?ref={s}",
                 sha=g.hashlib.sha1(b"blob "+str(len(raw)).encode()+b"\0"+raw).hexdigest())
        verify_export(raw,ref,repo,r,s)
        for bad,release,source in ((raw+" ".encode(),r,s),(raw,s,r),(raw,"c"*40,s)):
            with self.assertRaises(g.Blocked):
                verify_export(bad,ref,repo,release,source)

    def test_only_active_site_owns_compatibility_name_on_app_network(self):
        h=object.__new__(g.Host)
        h.bridge_host=g.OLD_SITE
        def read(args):
            if args[0] == "network":
                return g.json.dumps({"a"*64:{"Name":"old"},"b"*64:{"Name":"new"}}).encode()
            return g.json.dumps({"Aliases":[g.OLD_SITE]}).encode()
        with patch.object(g,"docker",side_effect=read):
            with self.assertRaises(g.Blocked):
                h.alias_owner("a"*64)
            with self.assertRaises(g.Blocked):
                h.alias_owner(None)

    def test_mysql_transport_uses_pinned_container_stdin_and_constant_sql(self):
        from gray_gates import reader_query
        secret = secrets.token_hex(24).encode()
        with patch.object(g,"docker",return_value=b"") as call:
            reader_query("a"*64,secret,b"SHOW GRANTS;")
            argv = call.call_args.args[0]
            self.assertEqual(argv[:5],["exec","-i","a"*64,"mysql","--defaults-extra-file=/dev/stdin"])
            self.assertIn("127.0.0.1",argv)
            self.assertNotIn(secret.decode()," ".join(argv))
            self.assertEqual(call.call_args.kwargs["data"],secret)

    def test_source_export_not_same_sha_and_successful_complete_jobs_required(self):
        from gray_gates import verify_ci
        r, s = "a"*40, "b"*40
        job_names = ["media-commercial-gates","commercial-finance","financial-integrity",
                     "usdt-settled-replay","health-integrity"]
        path=".github/workflows/ztapi-financial-ci.yml"
        run=dict(head_sha=s,status="completed",conclusion="success",id=15,workflow_id=22,path=path,
                 repository=dict(full_name="example/source",id=2))
        jobs=dict(total_count=5,jobs=[dict(name=k,id=i+1,head_sha=s,run_id=15,status="completed",
                 conclusion="success") for i,k in enumerate(job_names)])
        verify_ci(run,jobs,"example/source",s,22,15)
        for broken in ({**run,"head_sha":r},{**run,"workflow_id":21},{**run,"id":14}):
            with self.assertRaises(g.Blocked):
                verify_ci(broken,jobs,"example/source",s,22,15)
        with self.assertRaises(g.Blocked):
            verify_ci(run,{**jobs,"jobs":jobs["jobs"][:-1]},"example/source",s,22,15)

    def test_telegram_uses_verified_existing_mount_destination(self):
        self.assertEqual(g.TG_CONFIG, "/run/secrets/config.json")

    def test_image_provenance_binds_both_ci_runs_and_exact_runtime(self):
        from gray_gates import image_provenance
        rev, img = "a"*40, "sha256:"+"b"*64
        images = {"bot_new": img, "site_new": "sha256:"+"c"*64}
        mock = "sha256:"+"d"*64
        proof = {"revision":rev, "ci_run_ids":[12,13], "image_ids":{**images,"verification":mock}}
        image_provenance(proof, rev, [12,13], images, mock)
        for change in (dict(revision="other"), dict(ci_run_ids=[12,12]),
                       dict(image_ids={**images,"verification":img})):
            with self.assertRaises(g.Blocked):
                image_provenance({**proof, **change}, rev, [12,13], images, mock)

    def test_grant_probe_never_reads_rows_or_changes_authorization(self):
        sql = Path(__file__).with_name("gray_reader_probe.sql").read_text().lower()
        statements = [s.strip() for s in sql.split(";") if s.strip()]
        self.assertEqual(statements[0], "start transaction read only")
        self.assertEqual(statements[-1], "rollback")
        self.assertTrue(all(s.startswith("select ") and s.endswith("limit 0") for s in statements[1:-1]))
        for token in ("quota", "stale_generation", "balance_ledgers", "token_charged_quota"):
            self.assertIn(token, sql)

    def test_indeterminate_stop_is_not_retried_or_treated_as_a_clean_drain(self):
        h = object.__new__(g.Host)
        h.ids = {"bot_old": "a"*64}
        h.states = Mock(return_value=("old",))
        with patch.object(g, "docker", side_effect=OSError) as docker:
            with self.assertRaises(g.Indeterminate):
                h.stop("bot", "old")
            self.assertEqual(docker.call_args.args[0], ["stop", "--timeout=-1", "a"*64])

    def test_nginx_reload_requires_successful_syntax_check(self):
        h = object.__new__(g.Host)
        h.ids = {"nginx": "a"*64}
        h.plan = {"reload_nginx": True}
        with patch.object(g, "docker", side_effect=g.Blocked("bad_config")) as docker:
            with self.assertRaises(g.Blocked):
                h.route()
            self.assertEqual([c.args[0] for c in docker.call_args_list],
                             [["exec", "a"*64, "nginx", "-t"]])

    def test_pack_uses_allowlisted_inputs_only_and_fails_on_changed_bytes(self):
        import gray_pack
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            digests = {}
            for name in gray_pack.INPUTS:
                (root/name).write_bytes(name.encode())
                digests[name] = g.hashlib.sha256(name.encode()).hexdigest()
            (root/"unrelated").write_bytes(b"ignore")
            output = root/"context.tar"
            gray_pack.pack(root, digests, output)
            with tarfile.open(output) as tf:
                self.assertEqual(set(tf.getnames()), set(gray_pack.INPUTS) | {"Dockerfile"})
            (root/"ztapi-support").write_bytes(b"changed")
            bad = root/"bad.tar"
            with self.assertRaises(g.Blocked):
                gray_pack.pack(root, digests, bad)
            self.assertFalse(bad.exists())

    def test_finance_gate_rejects_old_reader_self_report_and_replay_drift(self):
        from gray_gates import finance_gate, fingerprint
        old, new = ("sha256:"+v*64 for v in "ab")
        rev, history = "e"*40, "d"*64
        obj = {"Image": new, "Id": "f"*64, "Config": {"Labels": {"org.opencontainers.image.revision": rev}},
               "Path": "/ztapi-finance", "State": {"Status":"running", "Running":True, "Paused": False,
               "OOMKilled":False, "Restarting":False, "Dead":False, "StartedAt":"same-start"}}
        from gray_finance_cases import SAMPLES
        before, after = {}, {}
        for i,(case,(inp,read,out,quote,_,debit,_)) in enumerate(SAMPLES.items(), 1):
            charged = debit or quote
            row = dict(call_id=f"{i:032x}", input=inp, read=read, output=out, amount=charged,
                       status="confirmed" if debit or case=="not_sent" else "estimate" if quote else "unconfirmed",
                       coverage="included", write5m=None, write1h=None)
            before[case] = row
            after[case] = dict(row)
            if case in ("mixed","no_write","debit"):
                after[case].update(coverage="unknown",write5m=0 if case=="no_write" else 5,
                                   write1h=0 if case=="no_write" else 7)
        reader=dict(container_id=obj["Id"],image_id=new,started_at="same-start")
        prepared=dict(historical_report_sha256=history,reader=reader,deployed_cases=before,candidate_cases=after)
        proof=dict(version=1,phase="active",observed_at=int(g.time.time()),reader=reader,
                   writer=dict(image_id=old),revision=rev,cases=after,prepared_sha256=fingerprint(prepared),
                   historical_report_sha256=history)
        finance_gate(obj, rev, prepared, proof)
        for altered in (dict(ok=True), {**proof,"observed_at":0}, {**proof,"reader":dict(reader,image_id=old)},
                        {**proof,"historical_report_sha256":"c"*64}, {**proof,"cases":before}):
            with self.assertRaises((g.Blocked, KeyError)):
                finance_gate(obj, rev, prepared, altered)

    def test_ocr_rootfs_and_harness_are_separate_offline_build_targets(self):
        content = Path(__file__).with_name("Dockerfile.telegram-gray").read_text()
        self.assertIn("FROM scratch AS runtime", content)
        self.assertIn("FROM runtime AS verification", content)
        self.assertNotRegex(content.upper(), r"(?m)^RUN |^VOLUME |^ONBUILD ")
        self.assertNotIn("/checks", content.split("FROM runtime AS verification")[0])

    def test_gray_is_additive_except_for_owned_bridge_address(self):
        key = secrets.token_hex(24)
        old = dict(provider=dict(api_key=key), owner_id=4, bot_id=5,
                   bridge=dict(endpoint=g.OLD_ENDPOINT, secret=secrets.token_hex(32)))
        new = copy.deepcopy(old)
        new["bridge"]["endpoint"] = g.NEW_ENDPOINT
        new["gray"] = dict(chat_id=-123, provider=dict(group="claude-max", supplier="xcloud",
            model="claude-haiku-5-5", vision_enabled=True, api_key=secrets.token_hex(24),
            endpoint="https://www.xcloudtoken.com/v1/messages", channel_id=4, quote_evidence="sha256."+g.QUOTE_SHA, **g.RATES))
        g.config_pair(old, new, -123)
        for path, value in [(("provider", "api_key"), "replacement"),
                            (("bridge", "secret"), "replacement"), (("gray", "chat_id"), True),
                            (("gray", "provider", "api_key"), key),
                            (("gray", "provider", "model"), "other"),
                            (("gray", "provider", "vision_enabled"), 1),
                            (("gray", "provider", "quote_evidence"), "another"),
                            *[(("gray", "provider", k), "2") for k in g.RATES]]:
            altered = copy.deepcopy(new)
            dest = altered
            for name in path[:-1]:
                dest = dest[name]
            dest[path[-1]] = value
            with self.assertRaises(g.Blocked):
                g.config_pair(old, altered, -123)

    def test_readonly_cursor_group_and_all_unresolved_states(self):
        with tempfile.TemporaryDirectory() as folder:
            path = Path(folder, "support.db")
            db = sqlite3.connect(path)
            self.addCleanup(db.close)
            db.executescript("""
                create table telegram_support_cursor(id,bot_id,owner_id,offset);
                insert into telegram_support_cursor values(1,5,4,50);
                create table telegram_support_groups(chat_id,enabled);
                insert into telegram_support_groups values(-123,1);
                create table telegram_support_outbox(key text primary key,state,kind,attempts,sent_message_id);
            """)
            for state in ["dispatching", "delivery_unknown", "pending", "mystery", None]:
                db.execute("insert into telegram_support_outbox values('test',?,'poll_alert',1,0)", (state,))
                db.commit()
                with self.assertRaises(g.Blocked):
                    g.check_store(path, -123, 5, 4, 49)
                db.execute("delete from telegram_support_outbox")
            db.commit()
            self.assertEqual(g.check_store(path, -123, 5, 4, 50), 50)
            for chat, bot, floor in [(-123, 5, 51), (-9, 5, 0), (-123, 6, 0)]:
                with self.assertRaises(g.Blocked):
                    g.check_store(path, chat, bot, 4, floor)
            db.execute("insert into telegram_support_groups values(-124,1)")
            db.commit()
            with self.assertRaises(g.Blocked):
                g.check_store(path, -123, 5, 4, 0)
            db.close()

    def test_frozen_unknowns_are_terminal_not_a_count_allowance(self):
        with sqlite3.connect(":memory:") as db:
            db.execute("create table telegram_support_outbox(key text primary key,state,kind,attempts,sent_message_id)")
            rows=[(f"s{i}","sent","reply",1,i+1) for i in range(42)]
            rows += [(f"u{i}","delivery_unknown","poll_alert",1,0) for i in range(10)]
            db.executemany("insert into telegram_support_outbox values(?,?,?,?,?)", rows)
            frozen=g.terminals(db)
            g.match_terminals(frozen,g.terminals(db))
            db.execute("insert into telegram_support_outbox values('new','sent','reply',1,100)")
            g.match_terminals(frozen,g.terminals(db))
            for sql in ["update telegram_support_outbox set key='swap' where key='u1'",
                        "update telegram_support_outbox set state='sent' where key='u1'",
                        "update telegram_support_outbox set attempts=2 where key='u1'",
                        "delete from telegram_support_outbox where key='s1'",
                        "insert into telegram_support_outbox values('new-unknown','delivery_unknown','reply',1,0)",
                        "update telegram_support_outbox set state='dispatching' where key='u1'"]:
                db.execute("savepoint fixture")
                db.execute(sql)
                with self.assertRaises(g.Blocked):
                    g.match_terminals(frozen,g.terminals(db))
                db.execute("rollback to fixture")
                db.execute("release fixture")

            db.execute("update telegram_support_outbox set kind='unproven' where key='u1'")
            with self.assertRaises(g.Blocked):
                g.terminals(db)

    def test_candidate_has_only_loopback_and_runs_exact_mock_tests(self):
        calls = []
        def run(args, **kw):
            calls.append(args)
            if "--list-langs" in args:
                return b"List of available languages (2):\neng\nchi_sim\n"
            if "stdin" in args:
                self.fail("do not gate the runtime on a hand-drawn OCR approximation")
            test = args[-1].split("^")[1].split("$")[0]
            return ("--- PASS: " + test + " (0.01s)\nPASS\n").encode()
        verification = "sha256:"+"b"*64
        g.candidate("sha256:" + "a"*64, run, mock_image=verification)
        screenshot = [args for args in calls if args[-1] == "-test.run=^TestGrayLocalTesseractConfigScreenshot$"]
        self.assertEqual(len(screenshot),1)
        self.assertIn("--env=ZTAPI_TEST_LOCAL_OCR=1",screenshot[0])
        self.assertIn("--entrypoint=/checks/telegram",screenshot[0])
        self.assertIn(verification,screenshot[0])
        def skip_screenshot(args, **kw):
            if args[-1] == screenshot[0][-1]:
                return b"--- SKIP: TestGrayLocalTesseractConfigScreenshot (0.00s)\nPASS\n"
            return run(args, **kw)
        with self.assertRaisesRegex(g.Blocked,"isolated_mock_not_executed"):
            g.candidate("sha256:"+"a"*64,skip_screenshot)
        self.assertGreaterEqual(len(calls), 5)
        for args in calls:
            self.assertIn("--network=none", args)
            self.assertIn("--pull=never", args)
            self.assertNotIn("--mount", args)
            self.assertNotIn("-v", args)
            self.assertNotIn("LIVE", " ".join(args))
        with self.assertRaises(g.Blocked):
            g.candidate("latest", run)
        with self.assertRaises(g.Blocked):
            g.candidate("sha256:" + "b"*64, lambda *a, **k: b"PASS")


class SyntheticHost:
    def __init__(self):
        self.public_probes = None
        self.live = {"site_old", "bot_old"}
        self.events = []
        self.fail = set()

    def event(self, name):
        self.events.append(name)
        if name in self.fail:
            raise g.Blocked("synthetic_failure")

    def states(self, role):
        return tuple(k for k in ("old", "new") if role+"_"+k in self.live)

    def gate(self, phase):
        self.event("gate:"+phase)

    def store(self, idle=False):
        self.event("idle" if idle else "store")

    def stop(self, role, version):
        self.event("stop:"+role+"_"+version)
        self.live.remove(role+"_"+version)

    def start(self, role, version):
        self.event("start:"+role+"_"+version)
        self.live.add(role+"_"+version)

    def route(self):
        self.event("route")

    def after_restore(self):
        self.event("advisories")


class Handover(unittest.TestCase):
    def test_rollback_keeps_new_definite_rejection_and_legacy_unknown_in_place(self):
        with tempfile.TemporaryDirectory() as tmp, closing(sqlite3.connect(Path(tmp)/"support.db")) as db:
            path = Path(tmp)/"support.db"
            db.executescript("""
                create table telegram_support_cursor(id,bot_id,owner_id,offset);
                insert into telegram_support_cursor values(1,5,4,50);
                create table telegram_support_groups(chat_id,enabled);
                insert into telegram_support_groups values(-123,1);
                create table telegram_support_outbox(key primary key,state,kind,attempts,sent_message_id);
                insert into telegram_support_outbox values('old','delivery_unknown','poll_alert',1,0);
            """)
            _, frozen = g.check_store(path,-123,5,4,0,capture=True)
            frozen.pop("rejected",None)  # already approved pre-upgrade manifest
            db.execute("insert into telegram_support_outbox values('dm','rejected','gray_dm',1,0)")
            db.commit()
            def host():
                h = SyntheticHost()
                h.live = {"site_new","bot_new"}
                h.store = lambda idle=False: g.check_store(path,-123,5,4,50,frozen)
                return h
            rows = lambda: db.execute("select * from telegram_support_outbox order by key").fetchall()
            original = rows()
            h = host()
            g.rollback(h)
            self.assertEqual(h.live,{"site_old","bot_old"})
            self.assertLess(h.events.index("stop:bot_new"),h.events.index("start:bot_old"))
            self.assertEqual(rows(),original)
            for state in ("delivery_unknown","pending","dispatching","gray_ready"):
                with self.subTest(state=state):
                    db.execute("update telegram_support_outbox set state=?,kind='poll_alert' where key='dm'",(state,))
                    db.commit()
                    h = host()
                    with self.assertRaises(g.Blocked):
                        g.rollback(h)
                    self.assertNotIn("start:bot_old",h.events)

    def test_rollback_starts_old_before_external_failures_and_keeps_hmac_mandatory(self):
        import gray_gates as gates
        h = SyntheticHost()
        h.ids = {"site_old":"old"}
        h.plan = {"baseline":"pinned","reload_nginx":False}
        h.live = {"site_new","bot_new"}
        cfg = {"domains":[],"support_domain":"fixture","unbound_sandbox_id":9}
        h.gate = lambda phase: gates.local_gates(h,phase)
        h.after_restore = lambda: gates.after_restore(h)
        def unavailable(*args):
            self.assertIn("bot_old",h.live, "external dependency checked before old receiver started")
            raise OSError("synthetic details must not be printed")
        warnings = io.StringIO()
        with ExitStack() as stack, redirect_stderr(warnings):
            for name in ("inputs","legacy_selector","bridge_gate"):
                stack.enter_context(patch.object(gates,name,return_value=cfg))
            stack.enter_context(patch.object(g,"inspect",return_value={}))
            probes = [stack.enter_context(patch.object(gates,name,side_effect=unavailable))
                      for name in ("core_baseline","public_gates","local_finance")]
            with patch.object(gates,"bridge_gate",side_effect=g.Blocked("old_hmac_protocol")):
                with self.assertRaisesRegex(g.Blocked,"old_hmac_protocol"):
                    g.rollback(h)
                self.assertNotIn("bot_old",h.live)
                self.assertTrue(all(not p.called for p in probes))
            g.rollback(h)
            self.assertEqual(h.live,{"site_old","bot_old"})
            self.assertTrue(all(p.called for p in probes))
        for category in ("protected_baseline","public_routes","finance","supplier"):
            self.assertIn(category,warnings.getvalue())
        self.assertNotIn("synthetic details",warnings.getvalue())

    def test_bridge_first_and_rollback_bot_first(self):
        h = SyntheticHost()
        g.switch(h)
        self.assertLess(h.events.index("gate:bridge"), h.events.index("stop:bot_old"))
        self.assertIn("idle", h.events[h.events.index("stop:bot_old"):h.events.index("start:bot_new")])
        h.fail.add("gate:post")  # explicit rollback must work independently
        g.rollback(h)
        self.assertEqual(h.live, {"site_old", "bot_old"})
        self.assertLess(h.events.index("stop:bot_new"), h.events.index("start:bot_old"))

    def test_post_failure_automatically_drains_before_recovery(self):
        h = SyntheticHost()
        h.fail.add("gate:post")
        with self.assertRaises(g.Blocked):
            g.switch(h)
        self.assertEqual(h.live, {"site_old", "bot_old"})
        self.assertIn("gate:restored", h.events)

    def test_missing_preflight_or_ambiguous_drain_never_starts_target(self):
        for failure in ("gate:pre", "idle", "stop:bot_old"):
            h = SyntheticHost()
            h.fail.add(failure)
            with self.assertRaises(g.Blocked):
                g.switch(h)
            self.assertNotIn("start:bot_new", h.events)
            if failure == "gate:pre":
                self.assertEqual(h.live, {"site_old", "bot_old"})
                self.assertFalse(any(e.startswith("stop:") for e in h.events))

    def test_no_start_if_both_versions_already_active(self):
        h = SyntheticHost()
        h.live.add("bot_new")
        with self.assertRaises(g.Blocked):
            g.switch(h)
        self.assertFalse(any(e.startswith("start:") for e in h.events))

    def test_unknown_delivery_on_rollback_stops_new_only_and_preserves_bridge(self):
        h = SyntheticHost()
        h.live = {"site_new", "bot_new"}
        h.fail = {"idle"}
        with self.assertRaises(g.Blocked):
            g.rollback(h)
        self.assertEqual(h.live, {"site_new"})
        self.assertNotIn("start:bot_old", h.events)


if __name__ == "__main__":
    unittest.main()
