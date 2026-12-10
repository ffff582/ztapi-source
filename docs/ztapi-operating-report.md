# ZTAPI operating report

This is a management estimate and reconciliation view. It is separate from
the financial audit application and its SQLite fact store. Its only write
surfaces are administrative funding metadata and the reporting-only Xcloud
cash factor. They do not change the charge engine, prices, or customer debt.

## Private runtime data

- Hydrate `ZTAPI_ADMIN_OFFLINE_FUNDING_FILE` with the approved private funding
  corpus. The file is optional for clean installs and must be mounted read-only
  in the API container. Never put its customer identifiers, amounts or ledger
  IDs into Git, a public source capture, image, or command output. Before a
  production cutover, verify that the candidate returns the approved configured
  historical funding total from the matching ledger records.
- `ZTAPI_OPERATING_SUPPLIER_EVIDENCE_FILE` is an optional, trusted projection
  from the read-only supplier reconciler, not a channel credential. Version 1
  accepts up to two account-level balances: Yunxin in CNY and Xcloud in
  USD_CREDIT. Each must have its own observed timestamp. A shared Xcloud wallet
  is reported once, not once per channel.
- A closed-day expense projection contains `scope: all_suppliers_and_attempts`,
  inclusive Beijing dates `closed_from` and `closed_to`, and one row per day
  with `date`, `yunxin_u`, `xcloud_u`, `other_u` and `evidence_sha256`.
  Readings must reflect cash cost, not face-value credits, and include tests,
  gifts, retries, and hosted tools. The collector must reconcile the evidence
  before marking a range complete. Missing or stale values are not zero.
- Set the reporting cash factor with the system-administrator-only endpoint
  `PUT /api/admin/operating-pnl/xcloud-factor`. The expected prior value is
  checked. The factor only converts a nominal quote or nominal balance; it is
  not applied a second time to a cash-normalized quote or a reconciled debit.

## Calculation and rollout

Use finance.read for the report and balance.write for the tag mutation. The
report uses one read-only database snapshot; a short server cache and a single
replay slot keep overlapping requests from running parallel table scans. Periods
follow the Beijing calendar. The wallet liability is an as-of balance, not a
sum of daily balance snapshots. The expense comparison on a model or route
must be labeled as a quote or partial supplier sample unless that item's
actual scope is independently reconciled.

Verify the offline corpus and new additive management tables before switching
the admin asset root. Do not change the financial audit service, warranty
attestations or the public pricing catalog as part of this rollout. A fresh
supplier feed with missing closed expenses may display supplier balances, but
must leave true gross margin and unverified runway blank.
