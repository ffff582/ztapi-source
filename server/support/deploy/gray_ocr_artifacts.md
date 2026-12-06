# Linux/amd64 gray OCR artifact

These tools produce **only** `inputs/ocr-rootfs.tar` and
`inputs/ca-certificates.crt` for `gray_pack.py`. The binary under `checks/`
contains a local Go test overlay. It is evidence, not an approved CI input.
Rebuild the Telegram executable with the seekable-stdin adapter; adding the
rootfs to an old executable does not fix its nonseekable ImageMagick input.

## Rebuild

Use a fresh evidence directory outside the checkout. In the commands below
`OUT` refers to that directory (native path in PowerShell, /mnt/e path in WSL).
Use the deploy tools in this checkout. Do not run a sidecar or a bot.

1. From PowerShell 7 run `gray_ocr_artifacts.mirror.ps1 -Evidence OUT -Phase indexes`.
   It acquires official Ubuntu noble, noble-updates and noble-security InRelease
   files and verifies the Ubuntu archive signer before fetching amd64 indexes.
2. In ZTAPIRunner run `bash gray_ocr_artifacts.fetch.sh OUT plan`.
   Run WSL tools with `env -i PATH=/usr/sbin:/usr/bin:/sbin:/bin HOME=/nonexistent LC_ALL=C`.
   APT uses only the local file mirror, an isolated empty package status and
   the pinned archive signer. No packages are installed.
3. Run `gray_ocr_artifacts.mirror.ps1 -Evidence OUT -Phase packages`, then
   `bash gray_ocr_artifacts.fetch.sh OUT build` in WSL. Packages must match
   the signed candidate SHA-256s again before extraction. No maintainer scripts
   run. Only the ELF dependency closure, the PNG coder/configuration,
   OCR languages and TSV config enter the deterministic tar.
4. In WSL run `python3 gray_ocr_artifacts.fixture.py OUT` and then the same
   command with `--error-503`. These generate fixed synthetic PNGs, using the
   verified WQY package for rendering only.
5. In PowerShell run `gray_ocr_artifacts.compile.ps1 -Evidence OUT`.
   This compiles the actual telegram package + its named test overlay, with
   Go module downloads and VCS access disabled. No working-tree test is injected.
6. In WSL run `python3 -B gray_ocr_artifacts.verify.py OUT`. This imports the
   checked rootfs under a fresh local Docker prefix. Execution is UID 10001,
   network none, read-only root, 256 MiB, 0.5 CPU, 64 PIDs and all caps dropped.
   The verification container and its tag are removed after use. Check the JSON
   report: the adapter tests and the peer release fixture are separate gates.

The genuine PNG decoder needs seekable input. The adapter creates an unnamed,
mode-0400 inode on the private Linux /dev/shm tmpfs and verifies its mount via
/proc before writing bounded PNG bytes. Only a read-only stdin reaches the
limited child. Missing /proc, unsupported anonymous inodes, a non-tmpfs mount
or decoder warnings fail closed. The original rlimits, OCR confidence and QR
rejection rules remain in force.

## Provenance

The three signed InRelease files, gpgv status, signed-package versions and
hashes, emitted regular-file hashes, test font, exact Mozilla certificate
members and the two artifact SHA-256s are under `provenance/`.
The CA bundle is sorted PEMs from Ubuntu's signed `ca-certificates` package,
not a copy of a developer machine's trust store. Keep the verified mirror,
package downloads, and reports with the artifact. This does not authorize a
deployment, grant database access, or attest unrelated CI binaries.
