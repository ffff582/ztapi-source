package model

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
)

func TestZTAPILongLivedCostAttestationAccepted(t *testing.T) {
	now := time.Now().UTC()
	proof := ZTAPIReferralCostAttestation{
		Version:             1,
		CatalogSHA256:       "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		VerifiedAt:          now.Unix() - 60,
		ExpiresAt:           now.AddDate(10, 0, 0).Unix(),
		FinanceCapability:   "referral-v1",
		PlatformFeeKnown:    true,
		PlatformFeeEvidence: "long-lived basis verified",
	}
	raw, err := common.Marshal(proof)
	require.NoError(t, err)
	path := filepath.Join(t.TempDir(), "attestation.json")
	require.NoError(t, os.WriteFile(path, raw, 0600))
	loaded, err := readZTAPIReferralCostAttestation(path, now)
	require.NoError(t, err)
	require.Equal(t, proof.ExpiresAt, loaded.ExpiresAt)
}

func TestZTAPISettlementLogShardedChannelQuotaEliminatesSingleRowContentionAndFlushesExactTotal(t *testing.T) {
	t.Setenv("ZTAPI_CHANNEL_QUOTA_SHARDS", "true")
	db, logDB, _, baseLog := setupZTAPISettlementLogTest(t)

	const workers = 16
	for i := 0; i < workers; i++ {
		row := ZTAPIRequestSettlement{
			OperationID:  fmt.Sprintf("shard-op-%d", i),
			RequestID:    fmt.Sprintf("shard-req-%d", i),
			UserID:       7,
			TokenID:      9,
			PublicModel:  "zt-test",
			Status:       ZTAPISettlementSettled,
			ChargedQuota: 10,
			FinalAttempt: 1,
		}
		require.NoError(t, db.Create(&row).Error)
		require.NoError(t, db.Create(&ZTAPIRequestAttempt{
			SettlementID:      row.ID,
			Attempt:           1,
			ChannelID:         11,
			CredentialVersion: "test-version",
			Protocol:          "chat",
			UpstreamRequestID: fmt.Sprintf("up-%d", i),
		}).Error)
		l := baseLog
		l.RequestId = row.RequestID
		l.Quota = int(row.ChargedQuota)
		require.NoError(t, enqueueZTAPISettlementLogTest(db, &row, l))
		// Replay of the exact same operation must be idempotent and never double-count shards.
		require.NoError(t, enqueueZTAPISettlementLogTest(db, &row, l))
	}

	// Before flush, channels.used_quota was never touched by synchronous settlement transactions.
	var chBefore Channel
	require.NoError(t, db.First(&chBefore, 11).Error)
	require.Equal(t, int64(40), chBefore.UsedQuota)

	var shardCount int64
	require.NoError(t, db.Model(&ZTAPIChannelQuotaShard{}).Where("channel_id = ? AND delta_quota > 0", 11).Count(&shardCount).Error)
	require.Greater(t, shardCount, int64(1), "writes must distribute across multiple shards")

	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- FlushZTAPIChannelQuotaShardsNow(db)
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}
	var ch Channel
	require.NoError(t, db.First(&ch, 11).Error)
	// Initial UsedQuota=40 + 16*10 = 200
	require.Equal(t, int64(200), ch.UsedQuota)

	delivered, err := ProcessPendingZTAPISettlementLogs(50)
	require.NoError(t, err)
	require.Equal(t, workers, delivered)
	var logCount int64
	require.NoError(t, logDB.Model(&Log{}).Count(&logCount).Error)
	require.Equal(t, int64(workers), logCount)
}

func TestZTAPIReleaseStaleUndispatchedHoldsRefundsOnlyOldUndispatchedRows(t *testing.T) {
	db, input := setupZTAPISettlement(t)
	require.NoError(t, db.AutoMigrate(&ZTAPIRequestAttempt{}))

	var beforeUser User
	require.NoError(t, db.First(&beforeUser, input.UserID).Error)
	initialQuota := beforeUser.Quota

	now := time.Now()
	staleInput := input
	staleInput.OperationID = "stale-undispatched-op"
	staleInput.RequestID = "stale-undispatched-req"
	staleInput.ReservedQuota = 200
	staleInput.CreatedAt = now.Add(-20 * time.Minute)
	staleRow, err := BeginZTAPIRequestSettlement(staleInput)
	require.NoError(t, err)

	freshInput := input
	freshInput.OperationID = "fresh-undispatched-op"
	freshInput.RequestID = "fresh-undispatched-req"
	freshInput.ReservedQuota = 150
	freshInput.CreatedAt = now
	freshRow, err := BeginZTAPIRequestSettlement(freshInput)
	require.NoError(t, err)

	require.NoError(t, db.Model(&ZTAPIRequestSettlement{}).Where("id = ?", staleRow.ID).
		UpdateColumn("created_at", now.Add(-20*time.Minute)).Error)
	require.NoError(t, db.Model(&ZTAPIRequestSettlement{}).Where("id = ?", freshRow.ID).
		UpdateColumn("created_at", now).Error)

	released, err := ReleaseZTAPIStaleUndispatchedHolds(50, 15*time.Minute)
	require.NoError(t, err)
	require.Equal(t, 1, released)

	var gotStale, gotFresh ZTAPIRequestSettlement
	require.NoError(t, db.First(&gotStale, staleRow.ID).Error)
	require.NoError(t, db.First(&gotFresh, freshRow.ID).Error)
	require.Equal(t, ZTAPISettlementReleased, gotStale.Status)
	require.Equal(t, ZTAPISettlementReserved, gotFresh.Status)

	var updatedUser User
	require.NoError(t, db.First(&updatedUser, input.UserID).Error)
	require.Equal(t, initialQuota-150, updatedUser.Quota)
}

