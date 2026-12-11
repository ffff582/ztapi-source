# Yunxin multi-reference catalog migration

This command upgrades only the exact full-tier V3 snapshots for config IDs
85, 119, and 120. It appends three snapshots, verification rows, and audit rows,
then advances three config pointers and versions. The 36 publications, quoted
membership, routes, existing snapshots, price-source IDs, and all 206 cost
keys are preserved. Only the committed fulltiers baseline is accepted:
snapshots 1718/1719/1720, versions 31/3/3, and price sources 1949/1950/1951.
The command does not run DDL or call an upstream.

## Evidence

- Reviewed private receipt SHA-256:
  `cde33d24ebc8b6b214daaa75eee0afdb71daa921b4fbccb4e48ab45c33377df3`.
- Each of the three models has exactly one supplier edit receipt using repeated
  `image` parts with PNG, JPEG, and WebP. Observed image-input tokens were
  768, 582, and 582 respectively. Historical supplier debits total
  39.53722032 points with zero residual at eight decimals.
- The ten-file limit, 20 MiB per file, 100 MiB total, and 65,536 input image
  tokens are offline contract limits. The receipts do not show a paid ten-file
  request, max-size input, or the full selector matrix. Generation and single
  output `n=1` remain unchanged.

## Release and command

Wait for Financial CI 5/5 for the exact new public source. Finish blue/green
with the unchanged full-tier catalog, confirm the new canonical runtime and
its actual referral worker/finance readiness, and drain the old binary before
applying. Both variants say V3, but the old full-tier binary does not accept
multi-reference V3 and must not receive traffic after this transaction commits.
Preserve the existing Nginx Workbench/Admin V3 routes, admin assets, and
read-only finance sidecar.

Use the existing `ztapi-stability-cleanup --action rebind` for source binding.
Use a distinct `yunxin-image3-multiref-*/cost/attestation.json`, regular and
single-link, mode 0600, in a real private directory mounted read-only by the
new app. Do not bind-mount the file itself, use a historical proof as target,
or reuse the fulltiers CLI for this migration. Keep a private 0600 backup of
the new source's sealed baseline outside the active mount. Hold the production
release and catalog writer locks across preview and apply.

```sh
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -buildvcs=true \
  -o /candidate/bin/ztapi-yunxin-image-multiref ./cmd/ztapi-yunxin-image-multiref
ztapi-yunxin-image-multiref --action preview \
  --attestation "$active_host_attestation" --source-commit "$new_public_sha" \
  --yunxin-image-evidence "$private_evidence" --operator 1
```

Run from `server/` when building. Inject `ZTAPI_STABILITY_MYSQL_DSN` privately;
`--mysql-addr <IP>` overrides only its TCP host. The 0600 evidence file must
be the original reviewed bytes and inside the 24-hour evidence window. Preview
requires a write-capable DSN for inserts that roll back. Inspect the baseline
hash, three config IDs, prior pointers/versions, unchanged price-source IDs,
206 keys, and `paidCalls: 0`. Repeat with `--action apply` once. Auto-increment
IDs and target catalog hashes can differ between preview and apply.

Apply writes a private, write-once `cost/multiref-recovery.json` before installing
the short-lived dual-hash proof. Keep this record and the original pre-apply
backup. The record pins the exact proof bytes, public source, and snapshot
append. Apply seals after commit under the same exclusive database catalog
lock. On an ambiguous SQL error it restores the baseline only after acquiring
that lock, confirming the old fingerprint, and matching the active proof bytes.
The cost gate and original expiry do not change; apply refuses to stage with
less than five minutes on the proof.

After an interrupted or ambiguous seal, verify the exact new public source is
still serving and use the same release locks, DSN and original evidence:

```sh
ztapi-yunxin-image-multiref --action recover-seal \
  --attestation "$active_host_attestation" \
  --baseline-attestation "$pre_apply_attestation_backup" \
  --source-commit "$new_public_sha" --yunxin-image-evidence "$private_evidence" \
  --operator 1
```

Recovery makes no SQL data changes. It can resume past the dual window as long
as the original cost proof remains valid, and it can return the same receipt
if sealing already completed. It refuses a missing lock row, old or mixed
catalog, extra snapshots, different source, or changed proof. Do not retry
`apply` blindly or switch back to the old runtime.

The main alias cache is process-local and demand-refreshed after its five-second
TTL. Poll the new main and public Nginx via read-only GET until both the
authorized `/api/user/models` and scoped `/api/workbench/models` show the three
models' new `supported_options.edit_input` and `image_capabilities.edit_input`.
Check the live referral readiness separately. Do not flush Redis, restart the
main, issue keys, or send a paid image request to refresh the cache.
