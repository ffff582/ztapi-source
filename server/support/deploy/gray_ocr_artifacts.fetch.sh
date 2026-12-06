#!/bin/bash
# Run on amd64 Ubuntu WSL. All APT state and downloads are private to this run.
set -euo pipefail
umask 022
out=$(realpath "$1")
proof="$out/provenance"
mkdir -p "$proof" "$out/downloads"
work=$(mktemp -d /tmp/ztgray-ocr-apt.XXXXXXXX)
trap 'rm -rf -- "$work"' EXIT
chmod 755 "$work"
mkdir -p "$work"/{lists/partial,archives/partial,empty}
touch "$work/status"
key=/usr/share/keyrings/ubuntu-archive-keyring.gpg
signer=F6ECB3762474EDA9D21B7022871920D1991BC93C
base=https://archive.ubuntu.com/ubuntu
mode=${2:-online}
case "$mode" in
  online) ;;
  plan|build) base="file:$out/signed-mirror";;
  *) exit 2;;
esac
printf 'deb [arch=amd64 signed-by=%s,%s] %s %s main universe\n' \
  "$key" "$signer" "$base" noble "$key" "$signer" "$base" noble-updates "$key" "$signer" "$base" noble-security > "$work/sources"
cat > "$work/config" <<EOF
Dir::Etc::main "/dev/null";
Dir::Etc::parts "$work/empty";
Dir::Etc::sourcelist "$work/sources";
Dir::Etc::sourceparts "$work/empty";
Dir::Etc::netrc "/dev/null";
Dir::Etc::netrcparts "$work/empty";
Dir::Etc::trusted "/dev/null";
Dir::Etc::trustedparts "$work/empty";
Dir::Etc::preferences "/dev/null";
Dir::Etc::preferencesparts "$work/empty";
Dir::State "$work";
Dir::State::status "$work/status";
Dir::State::lists "$work/lists";
Dir::Cache "$work";
Dir::Cache::archives "$work/archives";
Dir::Log "$work";
APT::Architecture "amd64";
Acquire::Languages "none";
Acquire::By-Hash "false";
Acquire::Retries "2";
Acquire::https::Timeout "30";
Acquire::https::AllowRedirect "false";
Acquire::AllowInsecureRepositories "false";
Acquire::AllowDowngradeToInsecureRepositories "false";
APT::Get::AllowUnauthenticated "false";
APT::Install-Recommends "false";
EOF
export APT_CONFIG="$work/config" LC_ALL=C
if [ "$(id -u)" = 0 ]; then chown _apt "$work/lists/partial" "$work/archives/partial"; fi
cp "$work/sources" "$proof/$mode.sources.list"
sha256sum "$key" > "$proof/keyring.sha256"
apt-get -qq update --error-on=any
for suite in noble noble-updates noble-security; do
  release="$work/lists/archive.ubuntu.com_ubuntu_dists_${suite}_InRelease"
  if [ "$mode" != online ]; then release="$out/signed-mirror/dists/$suite/InRelease"; fi
  gpgv --keyring "$key" --status-fd 1 "$release" > "$proof/$suite.gpg-status" 2>/dev/null
  grep -q "^\[GNUPG:\] VALIDSIG $signer " "$proof/$suite.gpg-status"
  grep -qx 'Origin: Ubuntu' "$release"
  grep -qx "Suite: $suite" "$release"
  grep -qx 'Codename: noble' "$release"
  cp "$release" "$proof/$suite.InRelease"
done
# No maintainer scripts are run. The font is test-only, never part of the rootfs.
apt-get --print-uris --download-only --no-install-recommends -y install coreutils util-linux zbar-tools tesseract-ocr tesseract-ocr-chi-sim tesseract-ocr-eng ca-certificates fonts-wqy-zenhei > "$work/plan"
python3 "$(dirname "$0")/gray_ocr_artifacts.py" "$out/downloads" "$out" "$work/plan" "$mode"
