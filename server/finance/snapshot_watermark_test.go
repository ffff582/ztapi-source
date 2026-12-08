package finance

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSnapshotWatermarkPrevents15sSettlementAndReferralTearing(t *testing.T) {
	asOf := moment("2026-10-26T00:00:00Z")
	now := moment("2026-10-26T00:00:08Z")

	s := fixture()
	s.AsOf = asOf

	// Simulate a request reserved at 23:59:58 (< AsOf) for 1000 quota, then settled
	// in-place at 00:00:03 (>= AsOf, < now) for 400 quota:
	// - Ledgers (WHERE created_at < AsOf) only contain the -1000 reservation, NOT the +600 refund ledger.
	// - Settlements (in-place table, WHERE s.created_at < AsOf) already reflect status='settled', charged_quota=400, completed_at=00:00:03.
	s.Ledgers = append(s.Ledgers, Ledger{
		ID:            99,
		UserID:        1,
		Delta:         -1000,
		BalanceBefore: 80000,
		BalanceAfter:  79000,
		SourceType:    "usage_reservation",
		RequestID:     "req-in-15s-window",
		IdempotencyKey: "ztapi:op-15s:reserve",
		CreatedAt:     moment("2026-10-25T23:59:58Z"),
	})
	s.Settlements = append(s.Settlements, Settlement{
		ID:            99,
		UserID:        1,
		RequestID:     "req-in-15s-window",
		OperationID:   "op-15s",
		Status:        "settled",
		PublicModel:   "gpt-5.4",
		ReservedQuota: 1000,
		ChargedQuota:  400,
		FinalAttempt:  1,
		CompletedAt:   moment("2026-10-26T00:00:03Z").Unix(),
		CreatedAt:     moment("2026-10-25T23:59:58Z"),
	})

	// Also simulate a referral withdrawal created before AsOf (23:59:50) and paid in-place at 00:00:04 (>= AsOf).
	s.Referral = &ReferralSnapshot{
		Supported: true,
		Status:    "available",
		AsOf:      asOf,
		Entries: []ReferralLedgerEntry{
			referralEntry(1, "commission", 5000000, "2026-10-10T00:00:00Z", "2026-10-17T00:00:00Z"),
		},
		Withdrawals: []ReferralWithdrawal{
			{
				ID:              1,
				AmountMicros:    2000000,
				FeeMicros:       100000,
				NetAmountMicros: 1900000,
				Status:          "paid",
				CreatedAt:       moment("2026-10-25T23:59:50Z").Unix(),
				PaidAt:          moment("2026-10-26T00:00:04Z").Unix(),
			},
		},
	}

	report, err := Calculate(s, facts(), "2026-10", now)
	require.NoError(t, err)
	for _, iss := range report.Issues {
		require.NotEqual(t, "settlement_basis_mismatch", iss.Code, "post-AsOf settlement must remain an in-flight hold as of AsOf")
		require.NotEqual(t, "referral_payment_invalid", iss.Code, "post-AsOf withdrawal payment must remain reserved as of AsOf")
	}
	require.Equal(t, "available", report.Referral.Status)
	require.Equal(t, "0.000000", *report.Referral.Paid)
	require.Equal(t, "2.000000", *report.Referral.WithdrawalReserved)
	require.GreaterOrEqual(t, report.PendingRequests, 1)
}
