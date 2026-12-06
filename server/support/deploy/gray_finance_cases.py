"""Frozen shadow inputs and report assertions. Only seed a disposable support clone."""
from contextlib import closing
from decimal import Decimal
from hashlib import sha256
import json
import os
from pathlib import Path
import secrets
import sqlite3
import time


def need(ok, code):
    if not ok:
        raise RuntimeError(code)


def fingerprint(value):
    return sha256(json.dumps(value, sort_keys=True, separators=(",", ":"),
                             allow_nan=False).encode()).hexdigest()


ACTOR = 701031


def synthetic_source(path):
    """Only the main-source schema used by finance.Reader.Load and a fake finance role.
    Real support and finance facts come from separate, frozen read-only mounts."""
    tables = {
        "users":"id integer primary key,username,role,status,deleted_at datetime",
        "balance_ledgers":"id,user_id,delta,balance_before,balance_after,source_type,request_id,idempotency_key,created_at datetime",
        "ztapi_request_settlements":"id,user_id,request_id,operation_id,status,public_model,price_snapshot_json,charge_dimensions_json,missing_dimensions_json,reserved_quota,charged_quota,final_attempt,created_at datetime",
        "ztapi_settlement_log_outboxes":"operation_id,created_at",
        "ztapi_request_attempts":"settlement_id,attempt,channel_id,created_at datetime",
        "top_ups":"id,user_id,trade_no,status,complete_time",
        "usdt_top_up_orders":"top_up_id,status,credit_units,pay_amount_micros",
        "channels":"id,name,base_url",
        "ztapi_model_verifications":"id,channel_id,model_config_id,verified_at",
        "ztapi_supplier_refund_charges":"id,request_id,user_id,original_ledger_id,charged_quota,billing_proof_id,channel_id,billing_operation_id,created_at datetime",
        "ztapi_supplier_refunds":"ledger_id,charge_id,refunded_quota,status",
    }
    os.close(os.open(path,os.O_CREAT|os.O_EXCL|os.O_WRONLY,0o600))
    with closing(sqlite3.connect(path)) as db, db:
        for name,columns in tables.items():
            db.execute(f"create table {name}({columns})")
        db.execute("insert into users values(?, 'synthetic-gray-reader',3,1,NULL)",(ACTOR,))


def safe_for_legacy_reader(path):
    with closing(sqlite3.connect(path.as_uri()+"?mode=ro",uri=True,timeout=2)) as db:
        db.execute("pragma query_only=on")
        need(not db.execute("select 1 from support_calls where model=? and dispatched=1 limit 1",
                            ("claude-haiku-5-5",)).fetchone(),"dedicated_calls_keep_upgraded_reader")


def history_ids(paths, preferred):
    # Only immutable receipts (not empty reports or manual facts) establish coverage.
    # Support stores persist UTC; finance month boundaries are Beijing local time.
    sql=(" from support_call_receipts r join support_calls c on c.id=r.call_id "
         "where julianday(r.created_at)<julianday('now','-1 minute')")
    period="strftime('%Y-%m',r.created_at,'+8 hours')"
    def query(path,statement,args=()):
        with closing(sqlite3.connect(path.as_uri()+"?mode=ro",uri=True)) as db:
            return db.execute(statement,args).fetchall()
    months={m for path in paths for m, in query(path,"select distinct "+period+sql)}
    need(months and None not in months,"no_comparable_historical_receipts")
    month=preferred if preferred in months else max(months)
    ids=[cid for path in paths for cid, in query(path,"select c.id"+sql+" and "+period+"=? limit 100001",(month,))]
    need(ids and len(ids)<=100000 and len(set(ids))==len(ids),"ambiguous_historical_receipts")
    return month,set(ids)


def invoice_copy(frozen,state,month):
    # Always create a NEW directory and snapshot. There is no in-place invoice API.
    directory=state/"fixture-finance"
    directory.mkdir(mode=0o700)
    target=directory/"finance.db"
    snapshot(frozen,target)
    channel=1_000_000_000+secrets.randbelow(900_000_000)
    ref=f"{month}:{channel}"
    invoice=dict(month=month,channel_id=channel,supplier="synthetic-gray-only",gross="1",
                 refund="0",currency="USDT",rate="1",complete=True,evidence="synthetic-gray-invoice")
    raw=json.dumps(invoice,separators=(",",":"))
    with closing(sqlite3.connect(target.as_uri()+"?mode=rw",uri=True)) as db,db:
        db.execute("pragma trusted_schema=off")
        need(db.execute("select type from sqlite_schema where name='financial_facts'").fetchall()==[("table",)]
             and not db.execute("select 1 from sqlite_schema where type='trigger' and tbl_name='financial_facts'").fetchone()
             and not db.execute("select 1 from financial_facts where ref=?",(ref,)).fetchone(),"fixture_invoice_collision")
        db.execute("insert into financial_facts(kind,ref,previous_id,idempotency_key,payload,payload_hash,"
                   "operator_id,created_at) values(?,?,?,?,?,?,?,?)",
                   ("cost",ref,0,"synthetic-gray-"+secrets.token_hex(16),raw,
                    sha256(f"cost\n{ref}\n0\n{raw}".encode()).hexdigest(),ACTOR,month+"-01 00:00:00+00:00"))
    return channel,invoice,target


def snapshot(source, target):
    # backup() includes committed WAL pages. Never copy only the main file,
    # open a missing source with CREATE, or overwrite a previous backup.
    source, target = Path(source), Path(target)
    need(source.resolve(strict=True) == source and source.is_file(), "snapshot_source")
    fd = os.open(target, os.O_CREAT | os.O_EXCL | os.O_WRONLY, 0o600)
    os.close(fd)
    deadline = time.monotonic()+120

    def progress(*unused):
        need(time.monotonic() < deadline, "snapshot_busy")

    with closing(sqlite3.connect(source.as_uri()+"?mode=ro", uri=True, timeout=2)) as src, \
            closing(sqlite3.connect(target)) as dst:
        src.execute("pragma query_only=on")
        src.backup(dst, pages=256, progress=progress, sleep=0.05)
        dst.execute("pragma journal_mode=delete")
        need(dst.execute("pragma quick_check").fetchall() == [("ok",)], "snapshot_corrupt")


def quote(short, long):
    return dict(schema="haiku_quote_v1", source="synthetic-gray-v1", group="claude-max",
                credential_scope="dedicated", protocol="messages", uncached_input_tokens=13,
                cache_read_tokens=3, cache_write_5m_tokens=short, cache_write_1h_tokens=long,
                output_tokens=17, input_credit_per_million="2", cache_read_credit_per_million="3",
                cache_write_5m_credit_per_million="5", cache_write_1h_credit_per_million="7",
                output_credit_per_million="11", group_multiplier="0.4", cash_per_credit="0.7")


# Independent expected prices, not a feed of upstream unit prices.
# input (inclusive), read, output, quote U, credit, debit U, outcome.
SAMPLES = {
    "legacy": (31, 2, 11, "0.003", "0.006", None, "completed"),
    "mixed": (28, 3, 17, "0.00008288", "0.0001184", None, "completed"),
    "no_write": (16, 3, 17, "0.00006216", "0.0000888", None, "completed"),
    "debit": (28, 3, 17, "0.00008288", "0.0001184", "0.00009", "completed"),
    "missing": (None, None, None, None, None, None, "usage_missing"),
    "interrupted": (None, None, None, None, None, None, "upstream_transport"),
    "not_sent": (None, None, None, "0", None, None, "not_dispatched"),
}


def seed(copy, month, channel):
    ids = {}
    with closing(sqlite3.connect(copy.as_uri()+"?mode=rw", uri=True)) as db, db:
        db.execute("pragma trusted_schema=off")
        # Do not let unexpected views or triggers turn a fixture insert into other work.
        for name in ("support_calls", "support_call_receipts"):
            need(db.execute("select type from sqlite_schema where name=?", (name,)).fetchall()
                 == [("table",)] and not db.execute(
                     "select 1 from sqlite_schema where type='trigger' and tbl_name=?", (name,)
                 ).fetchone(), "unexpected_fixture_schema")
        for i, (case, (inp, read, out, cost, credit, actual, outcome)) in enumerate(SAMPLES.items()):
            cid = ids[case] = secrets.token_hex(16)
            at = f"{month}-01 01:00:{i:02d}+00:00"
            model = "deepseek-flash" if case == "legacy" else "claude-haiku-5-5"
            db.execute("insert into support_calls(id,user_id,conversation_id,user_message_id,"
                       "idempotency_key,request_hash,channel_id,supplier,model,environment,dispatched,"
                       "started_at) values(?,?,?,?,?,?,?,?,?,?,?,?)",
                       (cid, 1, cid, 1, cid, cid, channel, "xcloud", model, "gray_fixture",
                        case != "not_sent", at))
            evidence = {"legacy":"synthetic-old-quote", "missing":"", "interrupted":"",
                        "not_sent":"local_dispatch_log:not_dispatched"}.get(case)
            if evidence is None:
                evidence = json.dumps(quote(0, 0) if case == "no_write" else quote(5, 7))
            db.execute("insert into support_call_receipts(call_id,reply_message_id,outcome,input_tokens,"
                       "output_tokens,cache_read_tokens,quote_cost_u,upstream_credit,actual_cost_u,"
                       "quote_evidence,actual_evidence,created_at) values(?,?,?,?,?,?,?,?,?,?,?,?)",
                       (cid, 1, outcome, inp, out, read, cost, credit, actual, evidence,
                        "synthetic-supplier-debit" if actual else "", at))
    return ids


def history_digest(report):
    # Issue enumeration order is unstable even across two reads by the legacy binary.
    # Sort a copy of that list only; every field and duplicate still contributes.
    keep = {k: v for k,v in report.items() if k not in ("as_of","source_commit")}
    if isinstance(keep.get("issues"), list):
        keep["issues"] = sorted(keep["issues"], key=lambda row: json.dumps(
            row, sort_keys=True, separators=(",", ":"), allow_nan=False))
    if isinstance(keep.get("referral"),dict):
        keep["referral"] = {k:v for k,v in keep["referral"].items() if k != "as_of"}
    return fingerprint(keep)


def check_cases(before, after, ids, candidate):
    rows = after["customer_service_costs"]
    by_id = {r.get("call_id"): r for r in rows if r.get("call_id") in ids.values()}
    historical = [r for r in rows if r.get("call_id") not in ids.values()]
    need(len(rows)-len(historical) == len(ids) == len(by_id) and
         historical == before["customer_service_costs"], "historical_row_or_case_count")
    result = {}
    for case, cid in ids.items():
        r = by_id[cid]
        inp, read, out, cash, credit, debit, _ = SAMPLES[case]
        priced = cash is not None
        status = "confirmed" if debit or case == "not_sent" else "estimate" if priced else "unconfirmed"
        expected = debit or cash
        need(r["source_ref"] == "support:"+cid and r["input_token_scope"]=="inclusive"
             and [r.get(k) for k in ("input_tokens","cache_read_tokens","output_tokens")] ==
             [inp,read,out] and r["status"] == status and
             (Decimal(r["amount"]) == Decimal(expected) if expected is not None else r["amount"] == "")
             and (Decimal(r["net_credit"]) == Decimal(credit) if credit else not r.get("net_credit")),
             "fixture_cost_or_null")
        five, hour = r.get("cache_write_5m_tokens"), r.get("cache_write_1h_tokens")
        split = (5,7) if case in ("mixed","debit") else (0,0) if case=="no_write" else (None,None)
        need((five,hour) == (split if candidate else (None,None)), "fixture_ttl")
        if case in ("mixed","no_write","debit"):
            need(r["coverage"] == ("unknown" if candidate else "included"), "fixture_invoice_scope")
            if case == "debit":
                need(r["evidence_type"]=="supplier_statement" and r["evidence"]=="synthetic-supplier-debit",
                     "fixture_debit_evidence")
            else:
                need(r["evidence_type"]=="quote" and json.loads(r["evidence"])==quote(*split),
                     "fixture_quote_evidence")
        elif case=="legacy":
            need(r["coverage"]=="included" and r["evidence_type"]=="quote","fixture_platform_scope")
        elif case=="not_sent":
            need(r["coverage"]=="extra" and r["evidence_type"]=="local_execution","fixture_nondispatch")
        amount=r["amount"] or None
        result[case] = dict(call_id=r["call_id"],input=r.get("input_tokens"),read=r.get("cache_read_tokens"),
                            write5m=five,write1h=hour,output=r.get("output_tokens"),amount=amount,
                            status=r["status"],coverage=r["coverage"],
                            quote_u=amount if r["evidence_type"]=="quote" else None,
                            debit_u=amount if r["evidence_type"]=="supplier_statement" else None)
    for key, delta, unit in (
        ("customer_service_confirmed_total","0.00009","0.000001"),
        ("customer_service_estimate_total","0.00314504","0.000001"),
        ("customer_service_xcloud_credit_total","0.0063256","0.00000001"),
    ):
        need(abs(Decimal(after[key])-Decimal(before[key])-Decimal(delta)) < Decimal(unit),
             "fixture_month_total")
    return result
