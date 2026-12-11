# Yunxin full-tier catalog migration

This binary only previews or applies the V2-to-V3 publication upgrade for
config IDs 85, 119, and 120. It makes no upstream calls, runs no DDL, and
does not update channels, abilities, prices, existing snapshots, or existing
verification rows. The active catalog stays at 36. It appends three snapshots,
three evidence rows, and three audit rows, and advances three config pointers
and versions in the same transaction.

## Deployment order

1. Require the **new paired public SHA's** Financial CI 5/5, not a previous
   compatibility or launch run. Build this helper from the same paired source.
2. Use the compatibility release's stage/switch/finalize with the **unchanged
   V2 catalog**. Use the existing `ztapi-stability-cleanup --action rebind`
   for source binding on an independent attestation copy. The active release
   must accept both protocol versions. Preserve the Admin V3 and Workbench
   Nginx locations, existing settings, and finance sidecar. Do not rerun
   first-launch channel mutations or reinsert Workbench locations.
3. Keep the production release/catalog writer locks across preview and apply.
   Confirm the new canonical main is serving, the old V2-only runtime has
   drained and stopped, and the actual referral worker and finance probes
   are ready. Confirm the app mounts the **directory** read-only; run the
   helper against the same **host file**. A file bind mount would retain the
   old inode across rename. Do not use the old or protected attestation path.
4. Keep a private 0600 backup of the new main's sealed V2 attestation and its
   catalog fingerprint, outside the active mount. Preview once, inspect the
   receipt and run apply once. Do not retry after ambiguous commit or seal
   errors. Verify actual DB pointers, host artifact, mounted artifact and
   referral readiness before recovery. Restore the V2 backup only if the
   database still matches its exact fingerprint.

## CLI contract

Build from `server/`:

```sh
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -buildvcs=true \
  -o /candidate/bin/ztapi-yunxin-image-fulltiers ./cmd/ztapi-yunxin-image-fulltiers
```

Inject `ZTAPI_STABILITY_MYSQL_DSN` privately. Preview runs real SQL inserts
inside a rolled-back transaction, so it needs a write-capable connection and
may advance MySQL auto-increment counters. The approved evidence expires
after the existing 24-hour publication evidence window. Supply the original
private 0600 file; the binary pins its exact SHA-256.

```sh
ztapi-yunxin-image-fulltiers --action preview \
  --attestation "$active_host_attestation" --source-commit "$new_public_sha" \
  --yunxin-image-evidence "$private_evidence" --operator 1
```

The attestation path must be a real, private `yunxin-image3-fulltiers-*/cost/`
directory containing a regular, single-link, 0600 `attestation.json`. If
needed, pass `--mysql-addr <IP>`; this changes only the TCP host in the DSN.
Use the same arguments for `--action apply`. Compare preview/apply baseline
fingerprint, required key count, config IDs, versions, old snapshot IDs, and
unchanged price-source IDs. Do not require matching new IDs or target hashes.
Apply stages a time-bounded dual-hash attestation, commits SQL, then seals
the new hash. It does not extend the expiry or change cost gate items.

## Post-apply verification

The CLI cannot invalidate another process's alias cache. The alias contract is
in memory, not Redis; retention is five seconds and refresh is demand-driven.
An authority check can evict a stale alias before its next refresh, leaving a
short visibility gap for these three models. Existing pinned reservations keep
their snapshots. After apply, poll a direct uncached app GET until the three
aliases have V3 capabilities; repeat through public Nginx and confirm the 36
catalog entries and referral readiness. For Workbench use an authorized
`GET /api/workbench/models` with the existing scope header. Do not flush Redis,
restart the app, issue test keys, or send paid requests to warm the cache.

After the V3 transaction commits, **never restore the V2-only binary or
switch Nginx back to it**. Keep the verified V3-capable release serving;
resolve only the live DB/attestation state with explicit approval. The evidence
covers nine requested generation tiers across models including the earlier V2
samples and one square/low edit per model. It does not establish every
per-model combination or guarantee returned pixel dimensions match requests.
