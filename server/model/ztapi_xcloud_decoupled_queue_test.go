package model

import (
	"fmt"
	"strconv"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	rc "github.com/QuantumNous/new-api/relay/common"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

func buildGuardedHaikuSnapshot(t *testing.T) (string, rc.ZTAPIPublicationSnapshot) {
	t.Helper()
	c, parent := guardParent(t, "claude-haiku-5-5")
	scope := r54CandidateScopes["claude-haiku-5-5"]
	s, err := BuildZTAPITokenQuotaGuardSourceV1(c, parent, scope.channel, 9)
	require.NoError(t, err)
	preview, err := BuildZTAPIModelPricePreview(&s)
	require.NoError(t, err)
	snap := rc.ZTAPIPublicationSnapshot{
		GuardSnapshotID:     3400,
		PricePolicy:         s.PricePolicy,
		PublicationID:       c.ID,
		Version:             3,
		PublicName:          c.PublicNameValue(),
		SourceModel:         c.SourceModel,
		Modality:            ZTAPIModalityText,
		PriceSourceID:       3300,
		PriceSourceVersion:  s.Version,
		SaleMultiplier:      s.SaleMultiplier,
		BillingDimensions:   preview.BillingDimensions,
		SaleUSD:             preview.SaleUSD,
		TokenPriceRulesJSON: s.TokenPriceRulesJSON,
		AllowedGroups:       c.Groups(),
		AllowedChannelIDs:   []int{scope.channel},
		AuthorizedGroup:     "default",
	}
	raw, err := common.Marshal(snap)
	require.NoError(t, err)
	return string(raw), snap
}

func settleGuardedHaiku(t *testing.T, snap *rc.ZTAPIPublicationSnapshot, op string, inTokens, outTokens int64) *ZTAPIRequestSettlement {
	t.Helper()
	units := map[string]int64{
		"input_tokens": inTokens, "output_tokens": outTokens,
		"cache_read": 0, "cache_write_5m": 0, "cache_write_1h": 0,
	}
	base, final, err := ZTAPIFrozenGuardQuote(snap, 4, units)
	require.NoError(t, err)
	inPrice, err := decimal.NewFromString(snap.SaleUSD["input_tokens"])
	require.NoError(t, err)
	outPrice, err := decimal.NewFromString(snap.SaleUSD["output_tokens"])
	require.NoError(t, err)
	inUnitQ := inPrice.Mul(decimal.New(5, -1))
	outUnitQ := outPrice.Mul(decimal.New(5, -1))
	inQuota := inUnitQ.Mul(decimal.NewFromInt(inTokens)).Ceil().IntPart()
	outQuota := base - inQuota
	residual := final - base
	dims := []ZTAPISupplierRefundDimension{
		{Dimension: "input_tokens", Units: strconv.FormatInt(inTokens, 10), UnitQuota: inUnitQ.String(), ChargedQuota: inQuota, TokenChargedQuota: inQuota},
		{Dimension: "output_tokens", Units: strconv.FormatInt(outTokens, 10), UnitQuota: outUnitQ.String(), ChargedQuota: outQuota + residual, TokenChargedQuota: outQuota + residual, OrderRoundingQuota: residual},
	}
	rawDims, err := common.Marshal(dims)
	require.NoError(t, err)
	usage := fmt.Sprintf(`{"prompt_tokens":%d,"completion_tokens":%d}`, inTokens, outTokens)
	row, err := FinalizeZTAPIRequestSettlement(op, final, usage, string(rawDims))
	require.NoError(t, err)
	return row
}

func TestXcloudSample524ParksInReviewWithoutLockingLiveQueueUntilBudgetCap(t *testing.T) {
	db, req := sampledFixture(t)
	require.NoError(t, MigrateZTAPIAttemptBilling(db))
	require.NoError(t, db.Model(&User{}).Where("id = ?", req.UserID).Update("quota", 10_000_000).Error)
	require.NoError(t, db.Model(&Token{}).Where("id = ?", req.TokenID).Update("remain_quota", 10_000_000).Error)

	rawSnap, snap := buildGuardedHaikuSnapshot(t)
	req.PublicModel = "zt-claude-haiku-5.5"
	req.PriceSnapshotJSON = rawSnap
	req.ReservedQuota = 3926
	require.NoError(t, pollSample(db, "claude-haiku-5-5", 4, time.Now().UTC()))

	// 1. Request #1 hits HTTP 524: parks in financial review (pending), never retried, hold stays in escrow.
	first, err := BeginZTAPIRequestSettlement(req)
	require.NoError(t, err)
	_, err = BeginZTAPIRequestAttempt(req.OperationID, 4, sampleTestCredential, "/v1/chat/completions")
	require.NoError(t, err)
	_, retryErr := BeginZTAPIRequestAttempt(req.OperationID, 4, sampleTestCredential, "/v1/chat/completions")
	require.Error(t, retryErr, "guarded sample route must never execute a second attempt")
	require.NoError(t, RecordZTAPIRequestAttemptResponse(req.OperationID, 1, 4, 524, ""))
	pendingRow, err := PendZTAPIRequestSettlement(req.OperationID, `{"usage_source":"missing"}`, ZTAPIMissingUpstreamBillingUnconfirmed)
	require.NoError(t, err)
	require.Equal(t, ZTAPISettlementPending, pendingRow.Status)
	require.EqualValues(t, 3926, pendingRow.ReservedQuota)

	// Age the 524 pending request past the 10-minute freshness window (30m old).
	thirtyMinAgo := time.Now().UTC().Add(-30 * time.Minute)
	require.NoError(t, db.Model(&xcloudSampleRequest{}).Where("settlement_id = ?", first.ID).Update("created_at", thirtyMinAgo).Error)
	require.NoError(t, pollSample(db, "claude-haiku-5-5", 4, time.Now().UTC()))

	// 2. Subsequent normal request #2 still succeeds without manual unlock.
	require.NoError(t, XcloudSampleRouteReady(db, "claude-haiku-5-5", 4))
	req2 := req
	req2.OperationID, req2.RequestID = "after-524-op", "after-524-req"
	req2.ReservedQuota = 256
	second, err := BeginZTAPIRequestSettlement(req2)
	require.NoError(t, err)
	_, err = BeginZTAPIRequestAttempt(req2.OperationID, 4, sampleTestCredential, "/v1/chat/completions")
	require.NoError(t, err)
	require.NoError(t, RecordXcloudSampleWireID(db, second.ID, 4, sampleTestCredential, "wire-after-524"))
	require.NoError(t, RecordZTAPIRequestAttemptResponse(req2.OperationID, 1, 4, 200, ""))
	settled := settleGuardedHaiku(t, &snap, req2.OperationID, 16, 4)
	require.Equal(t, ZTAPISettlementSettled, settled.Status)

	// 3. Filling up to <= 5 U (2,500,000 quota) still dispatches; the next request exceeding 5 U is paused!
	reqCap := req
	reqCap.OperationID, reqCap.RequestID = "budget-fill-op", "budget-fill-req"
	reqCap.ReservedQuota = sampleWatchReviewBudgetQuota - 4000 // 3926 + 2,496,000 = 2,499,926 <= 2,500,000
	capRow, err := BeginZTAPIRequestSettlement(reqCap)
	require.NoError(t, err)
	_, err = BeginZTAPIRequestAttempt(reqCap.OperationID, 4, sampleTestCredential, "/v1/chat/completions")
	require.NoError(t, err)
	require.NoError(t, RecordZTAPIRequestAttemptResponse(reqCap.OperationID, 1, 4, 524, ""))
	_, err = PendZTAPIRequestSettlement(reqCap.OperationID, `{"usage_source":"missing"}`, ZTAPIMissingUpstreamBillingUnconfirmed)
	require.NoError(t, err)
	require.NotZero(t, capRow.ID)

	reqOver := req
	reqOver.OperationID, reqOver.RequestID = "budget-over-op", "budget-over-req"
	reqOver.ReservedQuota = 200 // 2,499,926 + 200 = 2,500,126 > 2,500,000
	_, err = BeginZTAPIRequestSettlement(reqOver)
	require.NoError(t, err)
	_, err = BeginZTAPIRequestAttempt(reqOver.OperationID, 4, sampleTestCredential, "/v1/chat/completions")
	require.ErrorIs(t, err, ErrXcloudSampleReconciliationUnavailable)
}

func TestXcloudSample429BoundedGraceAutoRecoversAndNeverExceedsBudget(t *testing.T) {
	db, req := sampledFixture(t)
	require.NoError(t, db.Model(&User{}).Where("id = ?", req.UserID).Update("quota", 5_000_000).Error)
	require.NoError(t, db.Model(&Token{}).Where("id = ?", req.TokenID).Update("remain_quota", 5_000_000).Error)

	rawSnap, snap := buildGuardedHaikuSnapshot(t)
	req.PublicModel = "zt-claude-haiku-5.5"
	req.PriceSnapshotJSON = rawSnap
	req.ReservedQuota = 200_000 // 0.4 U

	// Simulate watcher delayed 14 minutes by supplier HTTP 429 (inside 10m..20m grace window).
	fourteenMinAgo := time.Now().UTC().Add(-14 * time.Minute)
	require.NoError(t, pollSample(db, "claude-haiku-5-5", 4, fourteenMinAgo))

	// Unguarded snapshot without bounded worst-case cost is rejected immediately.
	unguarded := req
	unguarded.OperationID, unguarded.RequestID = "unguarded-grace-op", "unguarded-grace-req"
	unguarded.PriceSnapshotJSON = `{"SourceModel":"claude-haiku-5-5","AllowedChannelIDs":[4],"PublicName":"zt-claude-haiku-5.5"}`
	_, err := BeginZTAPIRequestSettlement(unguarded)
	require.NoError(t, err)
	_, err = BeginZTAPIRequestAttempt(unguarded.OperationID, 4, sampleTestCredential, "/v1/chat/completions")
	require.ErrorIs(t, err, ErrXcloudSampleReconciliationUnavailable)

	// Guarded requests #1 and #2 (200k + 200k = 400k <= 500k 1 U grace cap) are admitted.
	for i := 1; i <= 2; i++ {
		r := req
		r.OperationID = fmt.Sprintf("grace-ok-op-%d", i)
		r.RequestID = fmt.Sprintf("grace-ok-req-%d", i)
		row, err := BeginZTAPIRequestSettlement(r)
		require.NoError(t, err)
		_, err = BeginZTAPIRequestAttempt(r.OperationID, 4, sampleTestCredential, "/v1/chat/completions")
		require.NoError(t, err)
		require.NoError(t, RecordXcloudSampleWireID(db, row.ID, 4, sampleTestCredential, fmt.Sprintf("grace-wire-%d", i)))
		settleGuardedHaiku(t, &snap, r.OperationID, 16, 4)
	}

	// Note: settled rows awaiting supplier statement have hold = max(ReservedQuota=200k, ChargedQuota=2) = 200k each -> 400k total.
	// Guarded request #3 (400k + 200k = 600k > 500k 1 U grace cap) is rejected!
	overBudget := req
	overBudget.OperationID, overBudget.RequestID = "grace-over-op", "grace-over-req"
	_, err = BeginZTAPIRequestSettlement(overBudget)
	require.NoError(t, err)
	_, err = BeginZTAPIRequestAttempt(overBudget.OperationID, 4, sampleTestCredential, "/v1/chat/completions")
	require.ErrorIs(t, err, ErrXcloudSampleReconciliationUnavailable)

	// Once supplier 429 clears and pollVisible records receipts + renews heartbeat, route auto-recovers with zero manual intervention!
	for i := 1; i <= 2; i++ {
		require.NoError(t, RecordXcloudSampleDebit(db, XcloudSampleDebit{
			CredentialSHA256: sampleTestCredential, BillID: fmt.Sprintf("grace-bill-%d", i),
			SourceModel: "claude-haiku-5-5", Group: "claude-max",
			UpstreamRequestID: fmt.Sprintf("grace-wire-%d", i), CashMicroU: 2,
			EvidenceSHA256: sampleTestCredential,
		}))
	}
	require.NoError(t, pollSample(db, "claude-haiku-5-5", 4, time.Now().UTC()))
	require.NoError(t, XcloudSampleRouteReady(db, "claude-haiku-5-5", 4))

	recovered := req
	recovered.OperationID, recovered.RequestID = "grace-recovered-op", "grace-recovered-req"
	_, err = BeginZTAPIRequestSettlement(recovered)
	require.NoError(t, err)
	_, err = BeginZTAPIRequestAttempt(recovered.OperationID, 4, sampleTestCredential, "/v1/chat/completions")
	require.NoError(t, err)
}
