package model

import (
	"fmt"
	"math"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func newP0HardeningSQLiteDB(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := fmt.Sprintf("file:ztapi-p0-20261208-%d?mode=memory&cache=shared", time.Now().UnixNano())
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	require.NoError(t, registerBalanceLedgerImmutability(db))
	require.NoError(t, db.AutoMigrate(
		&User{},
		&Token{},
		&Channel{},
		&Log{},
		&BalanceLedger{},
		&ZTAPIRequestSettlement{},
		&ZTAPIRequestAttempt{},
		&ZTAPISettlementFinalizationIntent{},
		&ZTAPISettlementLogOutbox{},
		&ZTAPIChannelQuotaShard{},
	))
	return db
}

func TestP0AffiliateTransferWritesImmutableLedgerAndHardDeleteGuardBlocks(t *testing.T) {
	oldDB := DB
	oldSync := balanceLedgerCacheSync
	t.Cleanup(func() {
		DB = oldDB
		balanceLedgerCacheSync = oldSync
	})
	DB = newP0HardeningSQLiteDB(t)
	balanceLedgerCacheSync = func(int) error { return nil }

	oldUnit := common.QuotaPerUnit
	common.QuotaPerUnit = 500000
	t.Cleanup(func() { common.QuotaPerUnit = oldUnit })

	u := User{Username: "aff_user", Password: "pw", Status: common.UserStatusEnabled, Quota: 100000, AffQuota: 600000, AffCode: "aff1"}
	require.NoError(t, DB.Create(&u).Error)

	require.NoError(t, u.TransferAffQuotaToQuota(500000))
	var saved User
	require.NoError(t, DB.First(&saved, u.Id).Error)
	require.Equal(t, 600000, saved.Quota)
	require.Equal(t, 100000, saved.AffQuota)

	var ledgers []BalanceLedger
	require.NoError(t, DB.Where("user_id = ?", u.Id).Find(&ledgers).Error)
	require.Len(t, ledgers, 1)
	require.Equal(t, "affiliate_quota_transfer", ledgers[0].SourceType)
	require.Equal(t, int64(100000), ledgers[0].BalanceBefore)
	require.Equal(t, int64(600000), ledgers[0].BalanceAfter)
	require.Equal(t, int64(500000), ledgers[0].Delta)

	// Physical hard delete must be blocked once any financial ledger exists.
	require.ErrorIs(t, HardDeleteUserById(u.Id), ErrZTAPIAccountHasFinancialHistory)
}

func TestP0ChannelUsedQuotaExceedsMaxInt32AndExactShardDecrement(t *testing.T) {
	oldDB := DB
	t.Cleanup(func() { DB = oldDB })
	DB = newP0HardeningSQLiteDB(t)

	ch := Channel{Id: 88, Name: "high-volume-channel", Key: "k", UsedQuota: int64(math.MaxInt32) - 10}
	require.NoError(t, DB.Create(&ch).Error)
	require.NoError(t, DB.Create(&ZTAPIChannelQuotaShard{ChannelID: 88, ShardID: 1, DeltaQuota: 500}).Error)
	require.NoError(t, FlushZTAPIChannelQuotaShardsNow(DB))

	var after Channel
	require.NoError(t, DB.First(&after, 88).Error)
	require.Equal(t, int64(math.MaxInt32)+490, after.UsedQuota)

	var shard ZTAPIChannelQuotaShard
	require.NoError(t, DB.Where("channel_id = 88 AND shard_id = 1").First(&shard).Error)
	require.Equal(t, int64(0), shard.DeltaQuota)
}

func TestP0OrphanDeletedUserHoldIsParkedWithoutBlockingSubsequentHolds(t *testing.T) {
	oldDB := DB
	oldSync := balanceLedgerCacheSync
	t.Cleanup(func() {
		DB = oldDB
		balanceLedgerCacheSync = oldSync
	})
	DB = newP0HardeningSQLiteDB(t)
	balanceLedgerCacheSync = func(int) error { return nil }

	// Row 1: orphan settlement whose user_id=173 does not exist in users.
	orphan := ZTAPIRequestSettlement{
		OperationID:           "op-orphan-1552",
		RequestID:             "req-orphan-1552",
		UserID:                173,
		TokenID:               155,
		TokenUnlimited:        true,
		PublicModel:           "zt-test",
		PriceSnapshotJSON:     "{}",
		Status:                ZTAPISettlementPending,
		Dispatched:            true,
		ReservedQuota:         100,
		InitialReservedQuota:  100,
		UsageJSON:             "{}",
		ChargeDimensionsJSON:  "[]",
		MissingDimensionsJSON: ZTAPIMissingUpstreamBillingUnconfirmed,
		CreatedAt:             time.Now().UTC().Add(-time.Hour),
	}
	require.NoError(t, DB.Create(&orphan).Error)
	require.NoError(t, DB.Create(&ZTAPIRequestAttempt{SettlementID: orphan.ID, Attempt: 1, ChannelID: 2, HTTPStatus: 429}).Error)

	// Row 2: live customer hold behind the orphan row that should be refunded automatically.
	liveUser := User{Username: "live_customer", Password: "pw", Status: common.UserStatusEnabled, Quota: 900, AffCode: "liv1"}
	require.NoError(t, DB.Create(&liveUser).Error)
	liveToken := Token{UserId: liveUser.Id, Name: "t1", KeyHash: "h1", Status: common.TokenStatusEnabled, UnlimitedQuota: true, ExpiredTime: -1}
	require.NoError(t, DB.Create(&liveToken).Error)
	liveHold, err := BeginZTAPIRequestSettlement(ZTAPIRequestSettlement{
		OperationID:       "op-live-next",
		RequestID:         "req-live-next",
		UserID:            liveUser.Id,
		TokenID:           liveToken.Id,
		TokenUnlimited:    true,
		PublicModel:       "zt-test",
		PriceSnapshotJSON: "{}",
		ReservedQuota:     100,
	})
	require.NoError(t, err)
	require.NoError(t, MarkZTAPIRequestDispatched(liveHold.OperationID))
	require.NoError(t, DB.Create(&ZTAPIRequestAttempt{SettlementID: liveHold.ID, Attempt: 1, ChannelID: 2, HTTPStatus: 503}).Error)
	_, err = PendZTAPIRequestSettlement(liveHold.OperationID, "{}", ZTAPIMissingUpstreamBillingUnconfirmed)
	require.NoError(t, err)

	released, sweepErr := ReleaseZTAPIRejectedDispatchedHolds(10)
	require.Equal(t, 1, released)
	require.ErrorContains(t, sweepErr, "parked orphan hold op-orphan-1552")

	var orphanAfter ZTAPIRequestSettlement
	require.NoError(t, DB.First(&orphanAfter, orphan.ID).Error)
	require.Equal(t, ZTAPIMissingOrphanDeletedUserReview, orphanAfter.MissingDimensionsJSON)

	// Second sweep has zero noise because the orphan row was cleanly quarantined.
	released2, sweepErr2 := ReleaseZTAPIRejectedDispatchedHolds(10)
	require.Equal(t, 0, released2)
	require.NoError(t, sweepErr2)

	// Stale crash-interrupted reserved & dispatched hold is parked after minAge.
	staleHold, err := BeginZTAPIRequestSettlement(ZTAPIRequestSettlement{
		OperationID:       "op-stale-dispatched",
		RequestID:         "req-stale-dispatched",
		UserID:            liveUser.Id,
		TokenID:           liveToken.Id,
		TokenUnlimited:    true,
		PublicModel:       "zt-test",
		PriceSnapshotJSON: "{}",
		ReservedQuota:     50,
	})
	require.NoError(t, err)
	require.NoError(t, MarkZTAPIRequestDispatched(staleHold.OperationID))
	require.NoError(t, DB.Model(&ZTAPIRequestSettlement{}).Where("id = ?", staleHold.ID).
		UpdateColumn("updated_at", time.Now().UTC().Add(-3*time.Hour)).Error)

	parked, parkErr := ParkZTAPIStaleDispatchedHolds(10, 2*time.Hour)
	require.NoError(t, parkErr)
	require.Equal(t, 1, parked)
	var staleAfter ZTAPIRequestSettlement
	require.NoError(t, DB.First(&staleAfter, staleHold.ID).Error)
	require.Equal(t, ZTAPISettlementPending, staleAfter.Status)
	require.Equal(t, ZTAPIMissingUpstreamBillingUnconfirmed, staleAfter.MissingDimensionsJSON)
}

func TestP0UserLogOverviewAggregatesWithoutTenThousandCap(t *testing.T) {
	oldDB := DB
	oldLogDB := LOG_DB
	t.Cleanup(func() {
		DB = oldDB
		LOG_DB = oldLogDB
	})
	DB = newP0HardeningSQLiteDB(t)
	LOG_DB = DB

	entries := []Log{
		{UserId: 9, CreatedAt: 1500, Type: LogTypeConsume, ModelName: "zt-a", PromptTokens: 100, CompletionTokens: 50, Quota: 500000, RequestId: "r1"},
		{UserId: 9, CreatedAt: 1600, Type: LogTypeError, ModelName: "zt-a", PromptTokens: 20, CompletionTokens: 0, Quota: 0, RequestId: "r2"},
		{UserId: 9, CreatedAt: 1700, Type: LogTypeSystem, Content: "info", Quota: 999999},
	}
	for i := range entries {
		require.NoError(t, LOG_DB.Create(&entries[i]).Error)
	}
	overview, err := GetZTAPIUserLogOverview(9, 1000, 2000)
	require.NoError(t, err)
	require.Equal(t, int64(2), overview.RequestCount)
	require.Equal(t, int64(150), overview.SettledTokens)
	require.Equal(t, int64(500000), overview.SettledQuota)
	require.Len(t, overview.Recent, 2)
	require.Equal(t, "r2", overview.Recent[0].RequestId)
}
