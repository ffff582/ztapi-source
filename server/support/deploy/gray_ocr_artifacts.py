"""Construct an amd64 runtime from signed Ubuntu APT inputs; never execute a deb."""
import collections
import hashlib
import io
import json
import os
from pathlib import Path, PurePosixPath
import posixpath
import re
import subprocess
import sys
import tarfile
import tempfile
import shlex
from concurrent.futures import ThreadPoolExecutor
from urllib.parse import unquote, urlparse


def sha(path):
    with path.open("rb") as f:
        return hashlib.file_digest(f, "sha256").hexdigest()


def run(*cmd):
    return subprocess.check_output(cmd, text=True)


def fetch(plan, archive):
    targets = [shlex.split(line) for line in plan.read_text().splitlines() if line.startswith("'https://")]
    if not targets:
        raise ValueError("empty apt plan")
    def one(item):
        uri, name, size, *_ = item
        url = urlparse(uri)
        if (url.scheme != "https" or url.netloc != "archive.ubuntu.com" or not url.path.startswith("/ubuntu/pool/")
                or Path(name).name != name or not name.endswith(".deb")):
            raise ValueError("unexpected archive path")
        dest = archive / name
        if not dest.exists() or dest.stat().st_size != int(size):
            part = dest.with_suffix(".part")
            for host in ("archive.ubuntu.com", "security.ubuntu.com"):
                result = subprocess.run(["curl", "-q", "-fsS", "--globoff", "--connect-timeout", "8", "--max-time",
                    "90", "--retry", "2", "--retry-all-errors", "--retry-delay", "1", "-o", part,
                    "https://" + host + unquote(url.path)])
                if result.returncode == 0 and part.stat().st_size == int(size):
                    os.replace(part, dest)
                    break
            else:
                raise ValueError("incomplete signed package download: " + name)
        return dest
    with ThreadPoolExecutor(max_workers=3) as pool:
        return sorted(pool.map(one, targets))


def verify_packages(debs):
    raw = run("apt-cache", "show", *(p.name.split("_")[0] for p in debs))
    allowed = {}
    for para in raw.split("\n\n"):
        fields = dict(line.split(": ", 1) for line in para.splitlines() if ": " in line and not line.startswith(" "))
        if "SHA256" in fields and "Filename" in fields:
            allowed[fields["Package"],fields["SHA256"]] = fields
    rows = []
    for p in debs:
        digest=sha(p)
        f=allowed[p.name.split("_")[0],digest]
        rows.append(dict(name=f["Package"],version=f["Version"],sha256=digest,filename=f["Filename"]))
    return rows


def offline_plan(plan, archive, out, mode):
    entries = [shlex.split(s) for s in plan.read_text().splitlines() if s.startswith("'file:")]
    if not entries:
        raise ValueError("no local signed candidates")
    raw = run("apt-cache","show", *(e[1].split("_")[0] for e in entries))
    by_filename = {}
    for para in raw.split("\n\n"):
        f=dict(line.split(": ",1) for line in para.splitlines() if ": " in line and not line.startswith(" "))
        if "SHA256" in f:
            by_filename[f["Filename"]]=f
    rows=[]
    paths=[]
    for url, name, size, *_ in entries:
        rel=unquote(url).split("/pool/",1)[1]
        fname="pool/"+rel
        fields=by_filename[fname]
        if Path(name).name!=name or not name.endswith(".deb") or fields["Size"]!=size:
            raise ValueError("unexpected mirror package")
        row=dict(name=name,filename=fname,size=int(size),sha256=fields["SHA256"])
        rows.append(row)
        path=archive/name
        if mode=="build" and (not path.is_file() or sha(path)!=row["sha256"]):
            raise ValueError("missing signed candidate: "+name)
        paths.append(path)
    if mode=="plan":
        (out/"provenance/downloads.json").write_text(json.dumps(rows,indent=2)+"\n")
        print("signed download plan:",len(rows))
    return sorted(paths)


BINS = ("usr/bin/prlimit", "usr/bin/zbarimg", "usr/bin/tesseract", "usr/bin/timeout")


def relevant(key):
    return (key in BINS or (key.startswith(("usr/lib/", "lib/", "lib64/", "usr/lib64/")) and
            (".so" in key or key.endswith("/png.la"))) or
            "/tessdata/" in key and key.endswith(("/eng.traineddata", "/chi_sim.traineddata", "/configs/tsv")) or
            key.startswith("usr/share/ca-certificates/mozilla/") and key.endswith(".crt") or
            key.endswith("/wqy-zenhei.ttc") or re.fullmatch(r"etc/ImageMagick-[67]/policy.xml", key))


def build(debs, out, stage):
    files, links, owners = {}, {}, {}
    rows = verify_packages(debs)
    for deb, row in zip(debs, rows):
        with subprocess.Popen(["dpkg-deb", "--fsys-tarfile", deb], stdout=subprocess.PIPE) as proc:
            with tarfile.open(fileobj=proc.stdout, mode="r|") as package:
                for m in package:
                    key = m.name.removeprefix("./")
                    if not relevant(key) or m.isdir():
                        continue
                    if key.startswith("/") or ".." in PurePosixPath(key).parts:
                        raise ValueError("invalid package member")
                    if key in owners:
                        raise ValueError("ambiguous package member: " + key)
                    owners[key] = row["name"]
                    if m.isreg():
                        # Flat staging: package links are never materialized on the host.
                        path = stage / str(len(owners))
                        with path.open("xb") as f, package.extractfile(m) as src:
                            import shutil
                            shutil.copyfileobj(src, f)
                        files[key] = path
                    elif m.issym() or m.islnk():
                        parent = "/" + posixpath.dirname(key) if m.issym() else "/"
                        links[key] = posixpath.normpath(posixpath.join(parent, m.linkname)).lstrip("/")
            # Some dpkg-deb versions write padding after tar's EOF.
            while proc.stdout.read(65536):
                pass
            if proc.wait():
                raise ValueError("package extraction failed")

    def resolve(key):
        for _ in range(16):
            if key in files:
                return files[key], owners[key]
            if key in links:
                key = links[key]
            elif key.startswith(("lib/", "lib64/")):
                key = "usr/" + key
            elif key.startswith(("usr/lib/", "usr/lib64/")) and key[4:] in owners:
                key = key[4:]
            else:
                raise ValueError("unresolved runtime file: " + key)
        raise ValueError("cyclic package link")

    root = {}
    pending = collections.deque(BINS)
    for key in files.keys() | links.keys():
        if (re.fullmatch(r"usr/lib/x86_64-linux-gnu/ImageMagick-[^/]+/modules-[^/]+/coders/png\.(so|la)", key)
                or "/tessdata/" in key or key.startswith("etc/ImageMagick-")):
            pending.append(key)
    if not any(k.endswith("/coders/png.so") for k in pending):
        raise ValueError("missing independent ImageMagick PNG coder")
    soname_dir = "usr/lib/x86_64-linux-gnu/"
    while pending:
        key = pending.popleft()
        if key in root:
            continue
        path, owner = resolve(key)
        root[key] = path, owner
        with path.open("rb") as f:
            if f.read(4) != b"\x7fELF":
                continue
        elf = run("readelf", "-W", "-l", "-d", path)
        for interp in re.findall(r"Requesting program interpreter: (/[^\]]+)\]", elf):
            pending.append(interp.lstrip("/"))
        for lib in re.findall(r"\(NEEDED\).*?\[([^\]]+)\]", elf):
            if "/" in lib:
                raise ValueError("non-soname dependency")
            # The loader's standard path on Ubuntu is /lib/<multiarch>/.
            pending.append(soname_dir + lib)
    for suffix in ("/eng.traineddata", "/chi_sim.traineddata", "/configs/tsv"):
        if sum(k.endswith(suffix) for k in root) != 1:
            raise ValueError("missing/ambiguous tesseract data: " + suffix)
    (out / "inputs").mkdir()
    (out / "checks").mkdir(exist_ok=True)
    ca = out / "inputs/ca-certificates.crt"
    certs = sorted(k for k in files if k.startswith("usr/share/ca-certificates/mozilla/"))
    if not certs or any(owners[k] != "ca-certificates" for k in certs):
        raise ValueError("CA provenance mismatch")
    with ca.open("xb") as f:
        for k in certs:
            pem = files[k].read_bytes().strip()
            if not pem.startswith(b"-----BEGIN CERTIFICATE-----") or not pem.endswith(b"-----END CERTIFICATE-----"):
                raise ValueError("invalid CA payload")
            f.write(pem + b"\n")
    def write_member(tf, name, path):
        item = tarfile.TarInfo(name)
        item.mode = 0o555 if name in BINS or ".so" in name else 0o444
        item.size = path.stat().st_size
        with path.open("rb") as f:
            tf.addfile(item, f)
    archive = out / "inputs/ocr-rootfs.tar"
    with tarfile.open(archive, "x", format=tarfile.GNU_FORMAT) as tf:
        # Supply the conventional multiarch /lib alias without inheriting any host directory.
        alias = tarfile.TarInfo("lib")
        alias.type, alias.linkname, alias.mode = tarfile.SYMTYPE, "usr/lib", 0o777
        tf.addfile(alias)
        for key in sorted(root):
            write_member(tf, key, root[key][0])
    font, = [files[k] for k in files if k.endswith("/wqy-zenhei.ttc") and owners[k] == "fonts-wqy-zenhei"]
    import shutil
    shutil.copyfile(font, out / "checks/wqy-zenhei.ttc")
    proof = out / "provenance"
    manifest = dict(architecture="linux/amd64", archive="https://archive.ubuntu.com/ubuntu/",
                    signer="F6ECB3762474EDA9D21B7022871920D1991BC93C", packages=rows,
                    releases={p.name: sha(p) for p in sorted(proof.glob("*.InRelease"))},
                    members={k: dict(package=v[1], sha256=sha(v[0])) for k, v in sorted(root.items())},
                    ca_source_members={k: sha(files[k]) for k in certs}, test_font_sha256=sha(font),
                    inputs={p.name: sha(p) for p in (ca, archive)})
    (proof / "manifest.json").write_text(json.dumps(manifest, sort_keys=True, indent=2) + "\n")
    print(json.dumps(manifest["inputs"]))


if __name__ == "__main__":
    archive,out,plan=map(Path,sys.argv[1:4])
    mode=sys.argv[4]
    debs=fetch(plan,archive) if mode=="online" else offline_plan(plan,archive,out,mode)
    if mode=="plan":
        sys.exit(0)
    with tempfile.TemporaryDirectory(prefix="ztgray-ocr-elf-") as tmp:
        build(debs,out,Path(tmp))
