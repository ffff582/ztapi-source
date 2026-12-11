package operating

import (
	"context"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestOperatingReportSeparatesCashQuotesAndInternalUse(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(
		&model.User{}, &model.BalanceLedger{}, &model.AdminAdjustmentFunding{}, &model.AdminFundingTag{},
		&model.ZTAPIRequestSettlement{}, &model.ZTAPIRequestAttempt{}, &model.ZTAPIModelPriceSource{}, &model.Channel{},
		&model.USDTTopUpOrder{}, &model.TopUp{}, &model.Option{}, &model.ZTAPISettlementLogOutbox{}, &model.ZTAPIReferralCommission{},
	))
	require.NoError(t, db.Exec("CREATE TABLE ztapi_xcloud_sample_requests(settlement_id INTEGER, channel_id INTEGER, bill_count INTEGER, cash_micro_u INTEGER, status TEXT)").Error)
	now := time.Date(2026, 12, 10, 9, 30, 0, 0, time.UTC)
	t0 := now.Add(-time.Hour)
	require.NoError(t, db.Create(&[]model.User{
		{Id: 701, Username: "business", AffCode: "b701", Role: 1, Quota: 3_000_000},
		{Id: 702, Username: "qa_operating", AffCode: "b702", Role: 1, Quota: 2_000_000},
	}).Error)
	require.NoError(t, db.Create(&[]model.BalanceLedger{
		{ID: 1, UserID: 701, Delta: 5_000_000, BalanceAfter: 5_000_000, SourceType: model.BalanceLedgerSourceAdmin, IdempotencyKey: "offline-receipt", CreatedAt: t0},
		{ID: 2, UserID: 702, Delta: 2_500_000, BalanceAfter: 2_500_000, SourceType: model.BalanceLedgerSourceAdmin, IdempotencyKey: "test-grant", CreatedAt: t0},
		{ID: 3, UserID: 701, Delta: -2_500_000, BalanceBefore: 5_000_000, BalanceAfter: 2_500_000, SourceType: model.BalanceLedgerSourceUsageReservation, IdempotencyKey: "live-hold", RequestID: "b701-a", CreatedAt: t0},
		{ID: 4, UserID: 701, Delta: 500_000, BalanceBefore: 2_500_000, BalanceAfter: 3_000_000, SourceType: model.BalanceLedgerSourceUsageSettlement, IdempotencyKey: "live-complete", RequestID: "b701-a", CreatedAt: t0},
		{ID: 5, UserID: 702, Delta: -500_000, BalanceBefore: 2_500_000, BalanceAfter: 2_000_000, SourceType: model.BalanceLedgerSourceUsageSettlement, IdempotencyKey: "test-complete", RequestID: "b702-a", CreatedAt: t0},
	}).Error)
	require.NoError(t, db.Create(&[]model.AdminAdjustmentFunding{{LedgerID: 1, FundingClass: model.FundingOfflinePaid}, {LedgerID: 2, FundingClass: model.FundingInternalTest}}).Error)
	base := "https://ai.yunxinapi.com/hub/"
	require.NoError(t, db.Create(&model.Channel{Id: 2, Name: "pool", BaseURL: &base, ZTAPIFamily: model.ZTAPIModelFamilyOpenAI}).Error)
	require.NoError(t, db.Create(&model.ZTAPIModelPriceSource{ID: 1, SourceModel: "request-model", Currency: "CNY", InputPerMillion: "6.63", PlatformCNYPerUnit: "6.63"}).Error)
	frozen := `{"PriceSourceID":1,"SourceModel":"request-model","Modality":"text"}`
	dims := `[{"dimension":"input_tokens","units":"1000000"}]`
	require.NoError(t, db.Create(&[]model.ZTAPIRequestSettlement{
		{ID: 1, OperationID: "b701-op", UserID: 701, RequestID: "b701-a", PublicModel: "request-model", Status: model.ZTAPISettlementSettled, ChargedQuota: 2_000_000, FinalAttempt: 1, CreatedAt: t0, PriceSnapshotJSON: frozen, ChargeDimensionsJSON: dims},
		{ID: 2, OperationID: "b702-op", UserID: 702, RequestID: "b702-a", PublicModel: "request-model", Status: model.ZTAPISettlementSettled, ChargedQuota: 500_000, FinalAttempt: 1, CreatedAt: t0, PriceSnapshotJSON: frozen, ChargeDimensionsJSON: dims},
	}).Error)
	require.NoError(t, db.Create(&[]model.ZTAPIRequestAttempt{
		{SettlementID: 1, Attempt: 1, ChannelID: 2, CreatedAt: t0}, {SettlementID: 2, Attempt: 1, ChannelID: 2, CreatedAt: t0},
	}).Error)
	window, err := NewWindow("all", "", "", now)
	require.NoError(t, err)
	result, err := ReadReport(context.Background(), db, window)
	require.NoError(t, err)
	require.Equal(t, "10.000000", result.Totals.CashInU.StringFixed(6))
	require.Equal(t, "4.000000", result.Totals.PaidEarnedU.StringFixed(6))
	require.Equal(t, "6.000000", result.Totals.PaidLiabilityU.StringFixed(6))
	require.Equal(t, "1.000000", result.Totals.InternalUsageU.StringFixed(6))
	require.NotNil(t, result.Totals.QuotedCostU)
	require.Equal(t, "1.000000", result.Totals.QuotedCostU.StringFixed(6))
	require.Equal(t, "1.000000", result.Totals.InternalCostU.StringFixed(6))
	require.Equal(t, "3.000000", result.Totals.QuoteContribution.StringFixed(6))
	require.Equal(t, 1, result.Totals.QuoteCount)
	require.Nil(t, result.Totals.GrossU)
	require.Nil(t, result.Totals.ActualCostU)
	require.False(t, result.Coverage.FullSupplierActual)
	require.Zero(t, result.Coverage.LedgerDiscontinuities)
}

func TestOperatingSupplierUsesExactTrustedOriginNotModelFamily(t *testing.T) {
	for origin, want := range map[string]string{
		"https://ai.yunxinapi.com/hub/":             "Yunxin",
		"https://www.xcloudtoken.com":               "Xcloud",
		"https://www.xcloudtoken.com/":              "Xcloud",
		"https://www.xcloudtoken.com.invalid":       "",
		"https://ai.yunxinapi.com/hub?proxy=1":      "",
		"http://www.xcloudtoken.com":                "",
		"https://www.xcloudtoken.com@proxy.invalid": "",
		"https://ai.yunxinapi.com/other":            "",
		"":                                          "",
	} {
		require.Equal(t, want, operatingSupplier(origin), origin)
	}
}
