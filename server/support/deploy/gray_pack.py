"""Make a minimal offline Docker build context from independently approved CI inputs."""
import argparse
import hashlib
import io
import os
from pathlib import Path
import re
import sys
import tarfile
import tempfile

from gray_release import Blocked, HEX, need, parse


INPUTS = ("ocr-rootfs.tar", "ca-certificates.crt", "ztapi-support", "ztapi-telegram-support",
          "telegram.test", "support.test")


class Checked:
    def __init__(self, src):
        self.src, self.hash = src, hashlib.sha256()

    def read(self, size):
        b = self.src.read(size)
        self.hash.update(b)
        return b


def pack(root, hashes, output):
    need(set(hashes) == set(INPUTS) and all(re.fullmatch(HEX, v) for v in hashes.values()),
         "input_digest_manifest")
    need(not output.exists(), "context_already_exists")
    recipe = Path(__file__).with_name("Dockerfile.telegram-gray").read_bytes()
    # Publish only a fully checked archive, without overwriting an existing context.
    with tempfile.TemporaryDirectory(dir=output.parent) as tmp:
        stage = Path(tmp, "context.tar")
        with tarfile.open(stage, "x", format=tarfile.USTAR_FORMAT) as tf:
            info = tarfile.TarInfo("Dockerfile")
            info.size, info.mode = len(recipe), 0o444
            tf.addfile(info, io.BytesIO(recipe))
            for name in INPUTS:
                path = root / name
                need(path.is_file() and not path.is_symlink() and path.resolve().parent == root.resolve(),
                     "artifact_not_regular")
                with path.open("rb") as f:
                    src = Checked(f)
                    info = tarfile.TarInfo(name)
                    info.size = os.fstat(f.fileno()).st_size
                    need(0 < info.size <= 512*1024**2, "artifact_size")
                    info.mode = 0o444 if name.endswith((".crt",".tar")) else 0o555
                    tf.addfile(info, src)
                    need(not f.read(1) and src.hash.hexdigest() == hashes[name], "artifact_digest")
        os.link(stage, output)


if __name__ == "__main__":
    p = argparse.ArgumentParser(description=__doc__, allow_abbrev=False)
    p.add_argument("--artifacts", required=True, type=Path)
    p.add_argument("--hash-manifest", required=True, type=Path)
    p.add_argument("--output", required=True, type=Path)
    a = p.parse_args()
    try:
        pack(a.artifacts, parse(a.hash_manifest.read_bytes()), a.output)
    except Exception:
        sys.exit("BLOCKED: build input or output rejected")
    print("OK: offline context packaged; not built or attested")
