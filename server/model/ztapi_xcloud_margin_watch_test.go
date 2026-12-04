package model

import (
	"errors"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

const sampledTerra = "gpt-6.1-terra"
const sampleTestCredential = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

func pollSample(db *gorm.DB, src string, ch int, at time.Time) error {
	return ObserveXcloudSamplePoll(db, src, ch, sampleTestCredential, at)
}

func TestXcloudSampleMatchesOnlySupplierWireReceipt(t *testing.T) {
	db, req := sampledFixture(t)
	require.NoError(t, pollSample(db, sampledTerra, 7, time.Now()))
	row, e := BeginZTAPIRequestSettlement(req)
	require.NoError(t, e)
	_, e = BeginZTAPIRequestAttempt(req.OperationID, 7, strings.Repeat("b", 64), "/v1/responses")
	require.ErrorIs(t, e, ErrXcloudSampleRouteUnavailable)
	_, e = BeginZTAPIRequestAttempt(req.OperationID, 7, sampleTestCredential, "/v1/responses")
	require.NoError(t, e)
	require.NoError(t, RecordZTAPIRequestAttemptResponse(req.OperationID, 1, 7, 200, "downstream-provider-id"))
	require.NoError(t, RecordXcloudSampleWireID(db, row.ID, 7, sampleTestCredential, "merchant-wire-id"))
	hit, e := XcloudSampleMatch(db, sampledTerra, 7, sampleTestCredential, "downstream-provider-id")
	require.NoError(t, e)
	require.False(t, hit)
	hit, e = XcloudSampleMatch(db, sampledTerra, 7, sampleTestCredential, "merchant-wire-id")
	require.NoError(t, e)
	require.True(t, hit)
	require.Error(t, ObserveXcloudSamplePoll(db, sampledTerra, 7, strings.Repeat("b", 64), time.Now()))
}

func sampledFixture(t *testing.T) (*gorm.DB, ZTAPIRequestSettlement) {
	t.Helper()
	db, req := setupZTAPISettlement(t)
	require.NoError(t, db.AutoMigrate(&ZTAPIRequestAttempt{}))
	require.NoError(t, MigrateZTAPIXcloudSampleMargin(db))
	req.PublicModel = "zt-" + sampledTerra
	req.PriceSnapshotJSON = `{"SourceModel":"gpt-6.1-terra","AllowedChannelIDs":[7],"PublicName":"zt-gpt-6.1-terra"}`
	return db, req
}

func sampledBill(id string, cash int64) XcloudSampleDebit {
	return XcloudSampleDebit{CredentialSHA256: sampleTestCredential, BillID: id, SourceModel: sampledTerra, Group: "gpt-plus", UpstreamRequestID: "up-one", CashMicroU: cash, EvidenceSHA256: strings.Repeat("a", 64)}
}

func TestXcloudSampleDispatchAndReceipt(t *testing.T) {
	db, req := sampledFixture(t)
	row, err := BeginZTAPIRequestSettlement(req)
	require.NoError(t, err)
	_, err = BeginZTAPIRequestAttempt(req.OperationID, 7, sampleTestCredential, "/v1/responses")
	require.ErrorIs(t, err, ErrXcloudSampleRouteUnavailable)
	require.NoError(t, pollSample(db, sampledTerra, 7, time.Now().UTC()))
	_, err = BeginZTAPIRequestAttempt(req.OperationID, 7, sampleTestCredential, "/v1/responses")
	require.NoError(t, err)
	bill := sampledBill("bill-1", 11)
	require.Error(t, RecordXcloudSampleDebit(db, bill)) // ID not attached to the attempt yet
	require.NoError(t, RecordXcloudSampleWireID(db, row.ID, 7, sampleTestCredential, bill.UpstreamRequestID))
	require.NoError(t, RecordXcloudSampleDebit(db, bill))
	require.NoError(t, RecordXcloudSampleDebit(db, bill))
	var check xcloudSampleRequest
	require.NoError(t, db.First(&check, "settlement_id = ?", row.ID).Error)
	require.Equal(t, "pending", check.Status) // upstream bill is not customer settlement
	require.NoError(t, db.Model(row).Updates(map[string]any{"charged_quota": 7, "status": ZTAPISettlementSettled, "final_attempt": 1}).Error)
	require.NoError(t, pollSample(db, sampledTerra, 7, time.Now().UTC()))
	require.NoError(t, db.First(&check, "settlement_id = ?", row.ID).Error)
	require.Equal(t, "pass", check.Status) // exactly at the boundary
	require.NoError(t, XcloudSampleRouteReady(db, sampledTerra, 7))
	conflict := bill
	conflict.CashMicroU++
	require.Error(t, RecordXcloudSampleDebit(db, conflict))
	require.NoError(t, RecordXcloudSampleDebit(db, sampledBill("additional-debit", 1)))
	require.ErrorIs(t, XcloudSampleRouteReady(db, sampledTerra, 7), ErrXcloudSampleRouteUnavailable)
	require.NoError(t, pollSample(db, sampledTerra, 7, time.Now().UTC()))
	require.ErrorIs(t, XcloudSampleRouteReady(db, sampledTerra, 7), ErrXcloudSampleRouteUnavailable)
	require.NoError(t, pollSample(db, "gpt-6.2-sol", 7, time.Now().UTC()))
	require.NoError(t, XcloudSampleRouteReady(db, "gpt-6.2-sol", 7))
	req.RequestID, req.OperationID = "next-id", "next-op"
	_, err = BeginZTAPIRequestSettlement(req)
	require.NoError(t, err)
	_, err = BeginZTAPIRequestAttempt(req.OperationID, 7, sampleTestCredential, "/v1/responses")
	require.ErrorIs(t, err, ErrXcloudSampleRouteUnavailable)
}

func TestXcloudSampleRefundAndMissingDebit(t *testing.T) {
	db, req := sampledFixture(t)
	require.NoError(t, pollSample(db, sampledTerra, 7, time.Now().UTC()))
	row, err := BeginZTAPIRequestSettlement(req)
	require.NoError(t, err)
	_, err = BeginZTAPIRequestAttempt(req.OperationID, 7, sampleTestCredential, "/v1/responses")
	require.NoError(t, err)
	require.NoError(t, RecordXcloudSampleWireID(db, row.ID, 7, sampleTestCredential, "up-one"))
	require.NoError(t, db.Model(row).Updates(map[string]any{"charged_quota": 8, "status": ZTAPISettlementSettled, "final_attempt": 1}).Error)
	require.NoError(t, pollSample(db, sampledTerra, 7, time.Now().UTC()))
	var check xcloudSampleRequest
	require.NoError(t, db.First(&check, "settlement_id = ?", row.ID).Error)
	require.Equal(t, "pending", check.Status)
	require.NoError(t, RecordXcloudSampleDebit(db, sampledBill("real-debit", 11)))
	require.NoError(t, db.Model(row).Update("refunded_quota", 2).Error)
	require.NoError(t, pollSample(db, sampledTerra, 7, time.Now().UTC()))
	require.ErrorIs(t, XcloudSampleRouteReady(db, sampledTerra, 7), ErrXcloudSampleRouteUnavailable)
	var after ZTAPIRequestSettlement
	require.NoError(t, db.First(&after, row.ID).Error)
	require.EqualValues(t, 8, after.ChargedQuota)
	require.EqualValues(t, 2, after.RefundedQuota)
}

func TestXcloudSampleBoundaries(t *testing.T) {
	require.True(t, xcloudSampleFloor(7, 11))
	require.False(t, xcloudSampleFloor(7, 12))
	require.False(t, xcloudSampleFloor(0, 1))
	require.True(t, xcloudSampleFloor(math.MaxInt64, math.MaxInt64))
	db, req := sampledFixture(t)
	require.Error(t, pollSample(db, "gpt-6.2-sol", 4, time.Now()))
	require.Error(t, pollSample(db, sampledTerra, 7, time.Now().Add(time.Hour)))
	require.NoError(t, pollSample(db, sampledTerra, 7, time.Now().Add(-time.Hour)))
	require.ErrorIs(t, XcloudSampleRouteReady(db, sampledTerra, 7), ErrXcloudSampleRouteUnavailable)
	_, err := BeginZTAPIRequestSettlement(req)
	require.NoError(t, err)
	_, err = BeginZTAPIRequestAttempt(req.OperationID, 2, "yunxin", "/v1/messages")
	require.NoError(t, err)
	require.False(t, errors.Is(err, ErrXcloudSampleRouteUnavailable))
}

func TestXcloudSampleDebtIsNotCollectedRevenue(t *testing.T) {
	db, req := sampledFixture(t)
	require.NoError(t, pollSample(db, sampledTerra, 7, time.Now().UTC()))
	row, err := BeginZTAPIRequestSettlement(req)
	require.NoError(t, err)
	_, err = BeginZTAPIRequestAttempt(req.OperationID, 7, sampleTestCredential, "/v1/responses")
	require.NoError(t, err)
	require.NoError(t, RecordXcloudSampleWireID(db, row.ID, 7, sampleTestCredential, "up-one"))
	_, err = FinalizeZTAPIRequestSettlement(req.OperationID, 1400, `{"input":1400}`, `[{"dimension":"input_tokens","units":"1400","unit_quota":"1","charged_quota":1400}]`)
	require.NoError(t, err)
	require.NoError(t, RecordXcloudSampleDebit(db, sampledBill("debt", 1900)))
	var w xcloudSampleRequest
	require.NoError(t, db.Take(&w, row.ID).Error)
	require.EqualValues(t, 1000, w.NetQuota)
	require.Equal(t, "below_floor", w.Status)
	assertZTAPISettlementBalances(t, db, *row, -400, 0)
}

func TestXcloudSampleClaimedWireIDAllowsPendingFinalAttemptBilling(t *testing.T) {
	db, req := sampledFixture(t)
	require.NoError(t, MigrateZTAPIAttemptBilling(db))
	require.NoError(t, db.AutoMigrate(&ZTAPISettlementFinalizationIntent{}, &ZTAPISettlementLogOutbox{}, &ZTAPISettlementLogReceipt{}, &Channel{}))
	require.NoError(t, db.Create(&Channel{Id: 7, Name: "xcloud-gpt"}).Error)
	admin := User{Username: "sample-finance-op", Password: "password123456", Role: common.RoleFinanceUser, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&admin).Error)
	require.NoError(t, pollSample(db, sampledTerra, 7, time.Now().UTC()))
	row, err := BeginZTAPIRequestSettlement(req)
	require.NoError(t, err)
	_, err = BeginZTAPIRequestAttempt(req.OperationID, 7, sampleTestCredential, "/v1/chat/completions")
	require.NoError(t, err)
	// Xcloud X-Oneapi-Request-Id is stored via RecordXcloudSampleWireID while upstream_request_id stays empty.
	require.NoError(t, RecordXcloudSampleWireID(db, row.ID, 7, sampleTestCredential, "up-one"))
	require.NoError(t, RecordZTAPIRequestAttemptResponse(req.OperationID, 1, 7, 200, ""))
	_, err = PendZTAPIRequestSettlement(req.OperationID, `{"usage_source":"local_estimate"}`, `["usage_alias_conflict"]`)
	require.NoError(t, err)
	require.NoError(t, RecordXcloudSampleDebit(db, sampledBill("haiku-style-bill", 2)))

	sub := ZTAPIAttemptBillingSubmission{
		Source:                 "xcloud_sample_statement",
		ProofID:                "sample-proof-1",
		RequestID:              row.RequestID,
		UserID:                 row.UserID,
		Attempt:                1,
		ChannelID:              7,
		CredentialVersion:      sampleTestCredential,
		UpstreamRequestID:      "up-one",
		UpstreamBillID:         "haiku-style-bill",
		Kind:                   "billed",
		UsageSemantic:          "openai",
		Usage:                  []ZTAPIAttemptBillingQuantity{{Dimension: "input_tokens", Quantity: 10}},
		EvidenceReference:      "bill:haiku-style-bill",
		DistinctUsageReference: "settlement:raw-usage",
	}
	proof, err := SubmitZTAPIAttemptBilling(sub)
	require.NoError(t, err)
	pricer := func(parent ZTAPIRequestSettlement, s ZTAPIAttemptBillingSubmission) (ZTAPIAttemptBillingPriced, error) {
		return ZTAPIAttemptBillingPriced{
			Dimensions: []ZTAPISupplierRefundDimension{{Dimension: "input_tokens", Units: "10", UnitQuota: "1", ChargedQuota: 10}},
			ConsumeLog: Log{Type: LogTypeConsume, UserId: parent.UserID, TokenId: parent.TokenID, RequestId: parent.RequestID, ModelName: parent.PublicModel, ChannelId: s.ChannelID, Quota: 10, PromptTokens: 10, CreatedAt: parent.CreatedAt.Unix()},
		}, nil
	}
	require.NoError(t, db.Delete(&Token{}, req.TokenID).Error)
	require.NoError(t, ApproveZTAPIAttemptBilling(proof.ID, admin.Id, "reviewed-sample-bill", pricer))
	require.NoError(t, ProcessZTAPIAttemptBilling(proof.ID, nil))
	require.NoError(t, pollSample(db, sampledTerra, 7, time.Now().UTC()))
	require.NoError(t, XcloudSampleRouteReady(db, sampledTerra, 7))
	var w xcloudSampleRequest
	require.NoError(t, db.Take(&w, row.ID).Error)
	require.Equal(t, "pass", w.Status)
}
