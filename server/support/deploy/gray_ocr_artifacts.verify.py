"""Import precisely the checked rootfs; run only the synthetic regression, offline."""
import argparse
import hashlib
import json
import os
from pathlib import Path
import re
import subprocess
import time
import uuid
import sys


def digest(path):
    with path.open("rb") as file:
        return hashlib.file_digest(file, "sha256").hexdigest()


def main(root):
    root = root.resolve(strict=True)
    ds = Path(__file__).resolve().parent
    ev = root / "provenance"
    manifest = json.loads((ev / "manifest.json").read_text())
    files = root / "inputs"
    archive = files / "ocr-rootfs.tar"
    binary = root / "checks/telegram.test"
    font = root / "checks/wqy-zenhei.ttc"
    checked = {k: digest(files / k) for k in ("ocr-rootfs.tar", "ca-certificates.crt")}
    if checked != manifest["inputs"] or digest(font) != manifest["test_font_sha256"]:
        raise SystemExit("verification input changed")
    build = json.loads((root / "checks/build.json").read_text())
    if (digest(binary) != build["binary_sha256"] or digest(ds.parent / "telegram/ocr.go") != build["adapter_sha256"] or
            digest(ds / "gray_ocr_artifacts.test.go.in") != build["test_sha256"]):
        raise SystemExit("compiled adapter provenance changed")
    name = "ztgray-ocr-b-" + uuid.uuid4().hex[:16]
    sys.dont_write_bytecode = True
    from gray_release import fixture  # The peer packager's actual synthetic fixture, no rollout.
    docker = ["docker", "--config", str(root / "docker-client"), "--host", "unix:///var/run/docker.sock"]
    def call(*args, check=True, timeout=90):
        return subprocess.run(docker + list(args), check=check, text=True, stdout=subprocess.PIPE,
                              stderr=subprocess.STDOUT, timeout=timeout)
    for _ in range(20):
        if call("info","--format","{{.OSType}}", check=False,timeout=5).stdout.strip() == "linux":
            break
        time.sleep(1)
    else:
        raise SystemExit("local Docker API unavailable")
    ident = call("import", "--platform", "linux/amd64", str(archive), name + ":test").stdout.strip()
    if not re.fullmatch(r"sha256:[a-f0-9]{64}", ident):
        raise RuntimeError("Docker did not return an image ID")
    cid = None
    try:
        options = ["--name", name, "--pull=never", "--network=none", "--read-only", "--cap-drop=ALL",
                   "--security-opt=no-new-privileges", "--user=10001:10001", "--memory=256m",
                   "--memory-swap=256m", "--cpus=0.5", "--pids-limit=64",
                   "--tmpfs=/tmp:rw,noexec,nosuid,nodev,size=32m", "--env=OMP_THREAD_LIMIT=1", "--log-driver=none"]
        for src, dst in [(binary, "/checks/telegram"), (root / "checks/config-cn.png", "/checks/config-cn.png"),
                         (files / "ca-certificates.crt", "/etc/ssl/certs/ca-certificates.crt")]:
            options.extend(["--mount", "type=bind,readonly,source=" + str(src) + ",target=" + dst])
        regress = ["QRIsRejectedEvenWithConfidentOCR", "OCRConfidenceAndBounds", "ImageLimitsBeforeDecode",
                   "OrdinaryErrorScreenshotKeepsPixels"]
        pattern = "^TestGray(" + "|".join(["ArtifactRealOCR", *regress]) + ")$"
        cid = call("create", *options, ident, "/checks/telegram", "-test.v", "-test.count=1",
                   "-test.timeout=40s", "-test.run=" + pattern).stdout.strip()
        if not re.fullmatch(r"[a-f0-9]{64}", cid):
            raise RuntimeError("bad container ID")
        proc = call("start", "-a", cid, check=False, timeout=65)
        state = json.loads(call("inspect", cid).stdout)[0]
        host = state["HostConfig"]
        if (host["NetworkMode"] != "none" or not host["ReadonlyRootfs"] or
                state["Config"]["User"] != "10001:10001" or not all(not m["RW"] for m in state["Mounts"] if m["Type"]=="bind")):
            raise RuntimeError("unexpected execution boundary")
        lines = [s.strip() for s in proc.stdout.splitlines() if
                 re.match(r"^\s*(?:=== (?:RUN|NAME)|--- (?:PASS|FAIL):|PASS$|FAIL$|gray_ocr_artifact_linux_test.go:\d+:)", s)]
        def site_ocr(args, data=b""):
            return subprocess.run(docker+["run","--rm","-i",*options[2:],ident,"/usr/bin/timeout","-k","1","8",
                "/usr/bin/tesseract",*args],input=data,capture_output=True,timeout=25)
        lang=site_ocr(["--list-langs"])
        gate_input=fixture()
        sample=site_ocr(["stdin","stdout","-l","chi_sim+eng","--psm","7"],gate_input)
        alternative=(root / "checks/error-503.png").read_bytes()
        contrast=site_ocr(["stdin","stdout","-l","chi_sim+eng","--psm","7"],alternative)
        langs=lang.stdout.decode().splitlines()
        pack_gates=dict(languages=lang.returncode==0 and len(langs)==3 and set(langs[1:])=={"eng","chi_sim"},
                        peer_stdio_fixture=sample.returncode==0 and b"ERROR" in sample.stdout.upper() and b"503" in sample.stdout)
        ok = (proc.returncode == 0 and state["State"]["ExitCode"] == 0 and not state["State"]["OOMKilled"]
              and all(any(s.startswith("--- PASS: TestGray" + case + " (") for s in lines) for case in regress)
              and all(any(s.startswith("--- PASS: TestGrayArtifactRealOCR/" + case + " (") for s in lines)
                      for case in ("english", "chinese", "qr")) and lines[-1:] == ["PASS"])
        accepted=ok and all(pack_gates.values())
        record = dict(accepted=accepted, adapter_accepted=ok, prefix=name, inputs=checked, test_binary_sha256=digest(binary),
                      peer_ocr_gates=pack_gates, peer_fixture_sha256=hashlib.sha256(gate_input).hexdigest(),
                      peer_synthetic_result=sample.stdout.decode(errors="replace").strip()[:64], peer_exit=sample.returncode,
                      peer_synthetic_diagnostic=sample.stderr.decode(errors="replace").strip()[:256],
                      comparison_sha256=hashlib.sha256(alternative).hexdigest(),comparison_exit=contrast.returncode,
                      comparison_synthetic_result=contrast.stdout.decode(errors="replace").strip()[:64],
                      build=build, synthetic_chinese_png_sha256=digest(root/"checks/config-cn.png"),
                      test_font_sha256=digest(font), go_adapter_sha256=digest(ds.parent / "telegram/ocr.go"),
                      synthetic_test_sha256=digest(ds / "gray_ocr_artifacts.test.go.in"),
                      image_id=ident, rootfs_diff_ids=json.loads(call("image","inspect",ident).stdout)[0]["RootFS"]["Layers"],
                      uid=state["Config"]["User"], exit_code=state["State"]["ExitCode"],
                      oom_killed=state["State"]["OOMKilled"], started=state["State"]["StartedAt"], finished=state["State"]["FinishedAt"],
                      runtime={k:host[k] for k in ("NetworkMode","ReadonlyRootfs","CapDrop","SecurityOpt","Memory","MemorySwap","NanoCpus","PidsLimit","Tmpfs")},
                      tests=lines)
        report = ev / (name + ".json")
        with report.open("x") as f:
            json.dump(record, f, sort_keys=True, indent=2)
        print("\n".join(lines), flush=True)
        print("Peer candidate OCR checks: " + json.dumps(pack_gates),flush=True)
        print("Controlled fixture comparison: "+json.dumps({k:record[k] for k in ("peer_exit","peer_synthetic_result","peer_synthetic_diagnostic","comparison_exit","comparison_synthetic_result")}),flush=True)
        print(("PASS" if accepted else "FAIL") + ": " + str(report), flush=True)
        if not accepted:
            raise SystemExit(1)
    finally:
        if cid and re.fullmatch(r"[a-f0-9]{64}", cid):
            call("rm", "-f", cid)
        call("image", "rm", name + ":test")


if __name__ == "__main__":
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument("root", type=Path)
    main(p.parse_args().root)
