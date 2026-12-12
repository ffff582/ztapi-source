package service

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func newServiceAudit20261208bDB(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := fmt.Sprintf("file:ztapi-svc-audit-20261208b-%d?mode=memory&cache=shared", time.Now().UnixNano())
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(
		&model.User{},
		&model.Token{},
		&model.Channel{},
		&model.Log{},
		&model.BalanceLedger{},
		&model.ZTAPIRequestSettlement{},
		&model.ZTAPIRequestAttempt{},
		&model.ZTAPISettlementFinalizationIntent{},
		&model.ZTAPISettlementLogOutbox{},
		&model.ZTAPIChannelQuotaShard{},
		&model.ZTAPIPendingResolution{},
		&model.ZTAPIAttemptBillingReview{},
	))
	return db
}

func TestXcloudBalanceMonitorRotatesRoundRobinAcrossFiveFiniteQuotaChannels(t *testing.T) {
	oldDB := model.DB
	t.Cleanup(func() { model.DB = oldDB })
	db := newServiceAudit20261208bDB(t)
	model.DB = db

	ztapiSupplierAlertMu.Lock()
	ztapiSupplierLowAlertSentUnix = map[string]int64{}
	ztapiSupplierQuotaAlertSentUnix = map[int]int64{}
	ztapiSupplierUnlimitedUntilUnix = map[string]int64{}
	ztapiSupplierAlertMu.Unlock()
	ztapiSupplierXcloudCursor.Store(0)

	base := ztapiXcloudAutoReconcileOrigin
	for idx := 1; idx <= 5; idx++ {
		ch := model.Channel{
			Name:    fmt.Sprintf("xcloud-ch-%d", idx),
			Type:    1,
			Status:  common.ChannelStatusEnabled,
			Key:     fmt.Sprintf("sk-xcloud-finite-%d", idx),
			BaseURL: &base,
		}
		require.NoError(t, db.Create(&ch).Error)
	}

	var probedMu sync.Mutex
	probedKeys := map[string]int{}
	client := &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			auth := strings.TrimPrefix(req.Header.Get("Authorization"), "Bearer ")
			probedMu.Lock()
			probedKeys[auth]++
			probedMu.Unlock()
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader(`{"success":true,"data":{"unlimited_quota":false,"total_available":50000000}}`)),
			}, nil
		}),
	}

	cfg := DefaultZTAPIHealthWorkerConfig()
	now := time.Unix(1796700000, 0)
	for cycle := 0; cycle < 3; cycle++ {
		_, err := CheckZTAPISupplierBalancesOnce(context.Background(), db, client, cfg, now.Add(time.Duration(cycle)*15*time.Minute), 20.0, 50.0, "")
		require.NoError(t, err)
	}

	// Across 3 cycles (2 probes/cycle = 6 probes), every single one of the 5 finite-quota
	// Xcloud channels must have been probed at least once without head-of-line starvation.
	for idx := 1; idx <= 5; idx++ {
		key := fmt.Sprintf("sk-xcloud-finite-%d", idx)
		require.GreaterOrEqual(t, probedKeys[key], 1, "channel key %s must not be starved", key)
	}
}

func TestXcloudAutoReconcilerPaginatesPast105NonXcloudPendingRows(t *testing.T) {
	oldDB := model.DB
	t.Cleanup(func() { model.DB = oldDB })
	db := newServiceAudit20261208bDB(t)
	model.DB = db

	u := model.User{Username: "recon_page_user", Password: "pw", Status: common.UserStatusEnabled, Quota: 100000, AffCode: "rp1"}
	require.NoError(t, db.Create(&u).Error)
	tok := model.Token{UserId: u.Id, Name: "rp-tok", KeyHash: "rp-hash", Status: common.TokenStatusEnabled, ExpiredTime: -1, UnlimitedQuota: true}
	require.NoError(t, db.Create(&tok).Error)

	yunxinBase := "https://ai.yunxinapi.com/hub"
	yunxinCh := model.Channel{Name: "Yunxin", Type: 1, Status: common.ChannelStatusEnabled, Key: "sk-yunxin-1", BaseURL: &yunxinBase}
	require.NoError(t, db.Create(&yunxinCh).Error)

	xcloudBase := ztapiXcloudAutoReconcileOrigin
	xcloudKey := "sk-xcloud-recon-page"
	xcloudCh := model.Channel{Name: "Xcloud", Type: 1, Status: common.ChannelStatusEnabled, Key: xcloudKey, BaseURL: &xcloudBase}
	require.NoError(t, db.Create(&xcloudCh).Error)

	now := time.Now().UTC()
	createdAt := now.Add(-10 * time.Minute)

	// Insert 105 older Yunxin pending rows at the front of the 48h window.
	yunxinHash := fmt.Sprintf("%x", sha256.Sum256([]byte("sk-yunxin-1")))
	for i := 0; i < 105; i++ {
		op := fmt.Sprintf("op-yunxin-front-%03d", i)
		s := model.ZTAPIRequestSettlement{
			OperationID:           op,
			RequestID:             op,
			UserID:                u.Id,
			TokenID:               tok.Id,
			TokenUnlimited:        true,
			PublicModel:           "zt-gpt-6.1-sol",
			PriceSnapshotJSON:     `{"public_name":"zt-gpt-6.1-sol"}`,
			ReservedQuota:         100,
			InitialReservedQuota:  100,
			Status:                model.ZTAPISettlementPending,
			Dispatched:            true,
			UsageJSON:             `{}`,
			ChargeDimensionsJSON:  `[]`,
			MissingDimensionsJSON: model.ZTAPIMissingUpstreamBillingUnconfirmed,
			CreatedAt:             createdAt,
			UpdatedAt:             createdAt,
		}
		require.NoError(t, db.Create(&s).Error)
		require.NoError(t, db.Create(&model.ZTAPIRequestAttempt{
			SettlementID:      s.ID,
			Attempt:           1,
			ChannelID:         yunxinCh.Id,
			CredentialVersion: yunxinHash,
			Protocol:          "/v1/responses",
			UpstreamRequestID: fmt.Sprintf("yx-req-%03d", i),
			HTTPStatus:        502,
			CreatedAt:         createdAt,
		}).Error)
	}

	// Insert 1 Xcloud pending row at position #106 via BeginZTAPIRequestSettlement so wallet reservation exists.
	xcloudRow, err := model.BeginZTAPIRequestSettlement(model.ZTAPIRequestSettlement{
		OperationID:       "op-xcloud-106",
		RequestID:         "req-xcloud-106",
		UserID:            u.Id,
		TokenID:           tok.Id,
		TokenUnlimited:    true,
		PublicModel:       "zt-claude-sonnet-5",
		PriceSnapshotJSON: `{"public_name":"zt-claude-sonnet-5"}`,
		ReservedQuota:     500,
	})
	require.NoError(t, err)
	xcloudHash := fmt.Sprintf("%x", sha256.Sum256([]byte(xcloudKey)))
	_, err = model.BeginZTAPIRequestAttempt(xcloudRow.OperationID, xcloudCh.Id, xcloudHash, "/v1/messages")
	require.NoError(t, err)
	require.NoError(t, model.RecordZTAPIRequestAttemptResponse(xcloudRow.OperationID, 1, xcloudCh.Id, 502, "xc-req-106"))
	_, err = model.PendZTAPIRequestSettlement(xcloudRow.OperationID, `{}`, model.ZTAPIMissingUpstreamBillingUnconfirmed)
	require.NoError(t, err)
	require.NoError(t, db.Model(&model.ZTAPIRequestSettlement{}).Where("id = ?", xcloudRow.ID).Update("created_at", createdAt).Error)

	statementReads := 0
	client := &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			statementReads++
			body := fmt.Sprintf(`{"success":true,"data":[{"id":7701,"type":5,"quota":0,"request_id":"xc-req-106","created_at":%d}]}`, createdAt.Unix())
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader(body)),
			}, nil
		}),
	}

	resolved, err := ReconcileZTAPIXcloudPendingOnce(context.Background(), db, client, now)
	require.NoError(t, err)
	require.Equal(t, 1, statementReads, "Xcloud pending row #106 must be reached despite 105 Yunxin rows ahead")
	require.Zero(t, resolved, "a zero-charge statement alone does not establish zero delivery")

	var updated model.ZTAPIRequestSettlement
	require.NoError(t, db.First(&updated, xcloudRow.ID).Error)
	require.Equal(t, model.ZTAPISettlementPending, updated.Status)
}

func TestImmediateSafetyOutcomePersistenceSurvivesCrashBeforeRefund(t *testing.T) {
	oldDB := model.DB
	t.Cleanup(func() { model.DB = oldDB })
	db := newServiceAudit20261208bDB(t)
	model.DB = db

	u := model.User{Username: "safety_crash_user", Password: "pw", Status: common.UserStatusEnabled, Quota: 5000, AffCode: "sc1"}
	require.NoError(t, db.Create(&u).Error)
	tok := model.Token{UserId: u.Id, Name: "sc-tok", KeyHash: "sc-hash", Status: common.TokenStatusEnabled, ExpiredTime: -1, UnlimitedQuota: true}
	require.NoError(t, db.Create(&tok).Error)

	info := &relaycommon.RelayInfo{
		RequestId:       "req-safety-crash-1",
		OriginModelName: "zt-gpt-6.1-sol",
		UserId:          u.Id,
		TokenId:         tok.Id,
		TokenUnlimited:  true,
		ChannelMeta:     &relaycommon.ChannelMeta{ChannelId: 2, ApiKey: "sk-up-2"},
		ZTAPIPublicationSnapshot: &relaycommon.ZTAPIPublicationSnapshot{
			PublicName:  "zt-gpt-6.1-sol",
			SourceModel: "gpt-6.1-sol",
		},
	}
	billing, apiErr := newZTAPIDurableBilling(info, 400)
	require.Nil(t, apiErr)
	info.Billing = billing

	require.NoError(t, BeginZTAPIBillingAttempt(info, "/v1/chat/completions"))
	require.NoError(t, ObserveZTAPIBillingResponse(info, &http.Response{StatusCode: http.StatusBadRequest, Header: http.Header{"X-Request-Id": {"up-safety-400"}}}))

	// Mark safety outcome immediately, then simulate a process crash BEFORE FinishZTAPIBilling/Refund runs!
	MarkZTAPIBillingSafetyOutcome(info)

	// Age the settlement > 2h so ParkZTAPIStaleDispatchedHolds parks it, then run ReleaseZTAPIRejectedDispatchedHolds.
	threeHoursAgo := time.Now().Add(-3 * time.Hour)
	require.NoError(t, db.Model(&model.ZTAPIRequestSettlement{}).Where("operation_id = ?", billing.row.OperationID).Update("updated_at", threeHoursAgo).Error)

	parked, err := model.ParkZTAPIStaleDispatchedHolds(10, 2*time.Hour)
	require.NoError(t, err)
	require.Equal(t, 1, parked)

	released, err := model.ReleaseZTAPIRejectedDispatchedHolds(10)
	require.NoError(t, err)
	require.Equal(t, 0, released, "safety-blocked 400 must never be auto-refunded after crash recovery")

	var check model.ZTAPIRequestSettlement
	require.NoError(t, db.Where("operation_id = ?", billing.row.OperationID).First(&check).Error)
	require.Equal(t, model.ZTAPISettlementPending, check.Status)
}
