"""Metadata-only model of the eight live binds; no Docker, SQL or real file inputs."""
from contextlib import ExitStack
from copy import copy
from pathlib import PurePosixPath
import stat
from types import SimpleNamespace
import unittest
from unittest.mock import patch

import gray_paths as paths


ROOT = "/srv/ztapi-data/production-sidecars/"
BOT_CONFIG = "experience-20261102/secrets/bot-production.json"
BRIDGE = "experience-20261102/secrets/bridge.json"
FILES = {"ztapi-support": ("data/support.db","secrets/provider.json",BRIDGE,BOT_CONFIG),
         "ztapi-telegram-support": ("data/support.db",), "ztapi-finance": ("data/finance.db",)}
MOUNTS = {
    "site": {"/data":("ztapi-support","data"),
             "/run/secrets/provider.json":("ztapi-support","secrets/provider.json"),
             "/run/secrets/bridge.json":("ztapi-support",BRIDGE)},
    "bot": {"/data":("ztapi-telegram-support","data"),"/run/secrets/config.json":("ztapi-support",BOT_CONFIG)},
    "finance": {"/data":("ztapi-finance","data"),"/support":("ztapi-support","data"),
                "/telegram-support":("ztapi-telegram-support","data")}}
PIDS = {"site":23,"bot":24,"finance":25}


class FixtureFS(ExitStack):
    def __init__(self):
        super().__init__()
        self.nodes,self.links = {},{}
        def entry(name,mode,uid=0):
            self.nodes[name] = SimpleNamespace(st_mode=mode,st_uid=uid,st_gid=uid,st_nlink=1,
                                               st_dev=7,st_ino=len(self.nodes)+100)
        for d in ("/","/opt","/srv","/srv/ztapi-data",ROOT[:-1]):
            entry(d,stat.S_IFDIR|0o755)
        for service,files in FILES.items():
            alias = "/opt/"+service
            self.links[alias] = ROOT+service
            entry(alias,stat.S_IFLNK|0o777)
            for relative in files:
                p = PurePosixPath(ROOT+service)/relative
                for d in reversed(p.parents):
                    if str(d) not in self.nodes:
                        private = d.name=="data"
                        entry(str(d),stat.S_IFDIR|(0o700 if private else 0o755),10001 if private else 0)
                entry(str(p),stat.S_IFREG|(0o600 if relative.endswith(".db") else 0o400),10001)
        for role,mounts in MOUNTS.items():
            for dest,(service,rel) in mounts.items():
                src = ROOT+service+"/"+rel
                dest = f"/proc/{PIDS[role]}/root"+dest
                self.nodes[dest] = self.nodes[src]
                if rel=="data":
                    db = "/finance.db" if service=="ztapi-finance" else "/support.db"
                    self.nodes[dest+db] = self.nodes[src+db]
        for d in ("/opt/ztapi-tg-gray-20261206","/opt/ztapi-tg-gray-20261206/secrets"):
            entry(d,stat.S_IFDIR|0o700)
        entry("/opt/ztapi-tg-gray-20261206/secrets/bot-gray.json",stat.S_IFREG|0o400,10001)
        self.enter_context(patch.object(paths,"_lstat",side_effect=lambda p:self.nodes[str(p)]))
        self.enter_context(patch.object(paths,"_readlink",side_effect=lambda p:self.links[str(p)]))


class ApprovedPaths(unittest.TestCase):
    def test_each_live_mount_alias_and_physical_spelling(self):
        import gray_release as g
        with FixtureFS():
            for role,mounts in MOUNTS.items():
                for dest,(service,rel) in mounts.items():
                    expected = ROOT+service+"/"+rel
                    write = dest=="/data"
                    for raw in ("/opt/"+service+"/"+rel,expected):
                        mount=dict(Type="bind",Source=raw,Destination=dest,RW=write)
                        self.assertEqual(g.bind(mount,write,role=role,pid=PIDS[role]).as_posix(),expected)

    def test_reject_before_probing_unapproved_input(self):
        with patch.object(paths,"_lstat",side_effect=AssertionError("unapproved probe")):
            for raw,service,rel in [
                ("/opt/ztapi-support/data/../secrets/provider.json","ztapi-support","secrets/provider.json"),
                ("/opt/ztapi-support//data","ztapi-support","data"),
                ("/opt/ztapi-support/data","ztapi-telegram-support","data"),
                ("/opt/unapproved/data","unapproved","data"),
                ("/opt/ztapi-support/secrets/other.json","ztapi-support","secrets/other.json")]:
                with self.assertRaises(paths.PathViolation):
                    paths.canonical_source(raw,service,rel)

    def test_root_alias_chain_owners_and_leaf_metadata(self):
        service="ztapi-support"
        alias="/opt/"+service
        target=ROOT+service
        for node,attr,bad in [(alias,"st_uid",10001),(alias,"st_gid",10001),(alias,"st_mode",stat.S_IFDIR|0o755),
                              ("/opt","st_mode",stat.S_IFDIR|0o777),("/srv/ztapi-data","st_uid",10001),
                              (target,"st_mode",stat.S_IFLNK|0o777),
                              (target+"/secrets","st_mode",stat.S_IFLNK|0o777),
                              (target+"/secrets/provider.json","st_nlink",2),
                              (target+"/secrets/provider.json","st_mode",stat.S_IFREG|0o444),
                              (target+"/secrets/provider.json","st_mode",stat.S_IFLNK|0o777)]:
            with self.subTest(node=node,attr=attr), FixtureFS() as fs:
                setattr(fs.nodes[node],attr,bad)
                with self.assertRaises(paths.PathViolation):
                    paths.canonical_source(alias+"/secrets/provider.json",service,"secrets/provider.json")
        for wrong in (target+"/../"+service,"../srv/ztapi-data/production-sidecars/"+service,ROOT+"ztapi-finance"):
            with FixtureFS() as fs:
                fs.links[alias]=wrong
                with self.assertRaises(paths.PathViolation):
                    paths.canonical_source(alias+"/data",service,"data")

    def test_live_mount_and_database_inodes_both_must_match(self):
        import gray_release as g
        m=dict(Type="bind",RW=False,Destination="/support",Source="/opt/ztapi-support/data")
        for suffix in ("","/support.db"):
            with FixtureFS() as fs:
                fs.nodes["/proc/25/root/support"+suffix]=fs.nodes["/"]
                with self.assertRaises(g.Blocked):
                    g.bind(m,False,role="finance",pid=25)
        with FixtureFS() as fs:
            dest="/proc/25/root/support/support.db"
            fs.nodes[dest]=copy(fs.nodes[dest])
            fs.nodes[dest].st_dev+=1
            with self.assertRaises(g.Blocked):
                g.bind(m,False,role="finance",pid=25)
        with FixtureFS() as fs:
            fs.nodes[ROOT+"ztapi-support/data"].st_mode=stat.S_IFDIR|0o770
            with self.assertRaises(g.Blocked):
                g.bind(m,False,role="finance",pid=25)

    def test_new_containers_cannot_record_a_mutable_alias(self):
        import gray_release as g
        with FixtureFS():
            m=dict(Type="bind",RW=True,Destination="/data",Source="/opt/ztapi-support/data")
            with self.assertRaises(g.Blocked):
                g.bind(m,True,role="site",candidate=True)
            m["Source"]=ROOT+"ztapi-support/data"
            self.assertEqual(g.bind(m,True,role="site",candidate=True).as_posix(),m["Source"])
