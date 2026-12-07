package service

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupDurableBillingAttemptFixture(t *testing.T) (*gorm.DB, *model.ZTAPIRequestSettlement, *model.ZTAPIRequestAttempt) {
	t.Helper()
	db, user, token := setupServiceTokenQuotaTest(t)
	require.NoError(t, db.AutoMigrate(&model.Channel{}, &model.ZTAPIRequestSettlement{}, &model.ZTAPIRequestAttempt{}))
	row, err := model.BeginZTAPIRequestSettlement(model.ZTAPIRequestSettlement{
		OperationID:       "hardening-20261207-op",
		RequestID:         "hardening-20261207-req",
		UserID:            user.Id,
		TokenID:           token.Id,
		PublicModel:       "zt-claude-opus-5.5",
		TokenUnlimited:    token.UnlimitedQuota,
		PriceSnapshotJSON: `{}`,
		ReservedQuota:     100,
	})
	require.NoError(t, err)
	attempt, err := model.BeginZTAPIRequestAttempt(row.OperationID, 6, "cred-v1", "/v1/chat/completions")
	require.NoError(t, err)
	return db, row, attempt
}

func TestZTAPIObserveBillingResponseCapturesXOneapiRequestIDOnAllChannels(t *testing.T) {
	db, row, attempt := setupDurableBillingAttemptFixture(t)
	s := &ztapiDurableBilling{
		row:     row,
		attempt: attempt,
		info:    &relaycommon.RelayInfo{},
	}
	info := &relaycommon.RelayInfo{Billing: s}
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{common.RequestIdKey: []string{"20261207-xcloud-ch6-wire-001"}},
	}
	require.NoError(t, ObserveZTAPIBillingResponse(info, resp))

	var stored model.ZTAPIRequestAttempt
	require.NoError(t, db.First(&stored, attempt.ID).Error)
	require.Equal(t, "20261207-xcloud-ch6-wire-001", stored.UpstreamRequestID)
}

func TestZTAPIFinanceAlertsMergeUsageZeroUnconfirmedIntoSingleCard(t *testing.T) {
	db, c, now := setupZTAPIFinanceServiceTest(t, 0)
	*now = now.UTC()
	parent := model.ZTAPIRequestSettlement{
		OperationID:           "zero-unconfirmed-merge",
		RequestID:             "0ac7a5ac-9584-403b-9f02-b3d02465bd9a",
		Status:                model.ZTAPISettlementPending,
		ReservedQuota:         10600,
		MissingDimensionsJSON: `["usage_zero_unconfirmed"]`,
		CreatedAt:             *now,
		UpdatedAt:             *now,
	}
	require.NoError(t, db.Create(&parent).Error)
	review := model.ZTAPIAttemptBillingReview{
		SettlementID:  parent.ID,
		RequestID:     parent.RequestID,
		Attempt:       1,
		Status:        "pending",
		PendingReason: "upstream_attempt_billing_unconfirmed",
		CreatedAt:     *now,
		UpdatedAt:     *now,
	}
	require.NoError(t, db.Create(&review).Error)

	delivered := []string{}
	c.AlertTransport = healthWorkerTransport(func(r *http.Request) (*http.Response, error) {
		var body map[string]any
		require.NoError(t, common.DecodeJson(r.Body, &body))
		delivered = append(delivered, body["text"].(string))
		return workerResponse(200, `{"ok":true,"result":{"message_id":77,"date":2000000000}}`), nil
	})
	require.NoError(t, RunZTAPIFinanceAlertsOnce(context.Background(), db, c))
	require.NoError(t, RunZTAPIFinanceAlertsOnce(context.Background(), db, c))
	require.Len(t, delivered, 1, "settlement and attempt_review must merge into 1 card")
	require.Contains(t, delivered[0], "客户请求结算、上游尝试计费")
}

func TestZTAPIXcloudAutoReconcilerResolvesNoChargeAndLeavesYunxinUntouched(t *testing.T) {
	db, row, attempt := setupDurableBillingAttemptFixture(t)
	now := time.Now().UTC()

	apiKey := "sk-xcloud-ch6-test-key"
	keyHash := fmt.Sprintf("%x", sha256.Sum256([]byte(apiKey)))
	baseURL := "https://www.xcloudtoken.com"
	ch6 := model.Channel{Id: 66, Name: "xcloud-ch6", Type: 1, Status: 1, Key: apiKey, BaseURL: &baseURL}
	yunxinURL := "https://ai.yunxinapi.com/hub"
	ch2 := model.Channel{Id: 22, Name: "yunxin-pool", Type: 1, Status: 1, Key: "sk-yunxin", BaseURL: &yunxinURL}
	require.NoError(t, db.Create(&ch6).Error)
	require.NoError(t, db.Create(&ch2).Error)
	require.NoError(t, db.AutoMigrate(&model.ZTAPIPendingResolution{}, &model.ZTAPIAttemptBillingReview{}, &model.ZTAPISettlementFinalizationIntent{}))

	// Move row to pending aged 3 minutes on Xcloud channel 66
	created := now.Add(-3 * time.Minute)
	require.NoError(t, db.Model(attempt).Updates(map[string]any{
		"channel_id":          66,
		"credential_version":  keyHash,
		"upstream_request_id": "req-xcloud-zero-1",
		"http_status":         200,
	}).Error)
	_, err := model.PendZTAPIRequestSettlement(row.OperationID, "{}", `["usage_zero_unconfirmed"]`)
	require.NoError(t, err)
	require.NoError(t, db.Model(&model.ZTAPIRequestSettlement{}).Where("id = ?", row.ID).UpdateColumn("created_at", created).Error)

	client := &http.Client{
		Transport: healthWorkerTransport(func(r *http.Request) (*http.Response, error) {
			require.Equal(t, "https://www.xcloudtoken.com/api/log/token", r.URL.String())
			require.Equal(t, "Bearer "+apiKey, r.Header.Get("Authorization"))
			payload := `{"success":true,"data":[{"id":901,"type":5,"quota":0,"request_id":"req-xcloud-zero-1","created_at":` + fmt.Sprint(created.Unix()) + `}]}`
			return &http.Response{
				StatusCode: 200,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(payload)),
			}, nil
		}),
	}

	resolved, err := ReconcileZTAPIXcloudPendingOnce(context.Background(), db, client, now)
	require.NoError(t, err)
	require.Equal(t, 1, resolved)

	var updated model.ZTAPIRequestSettlement
	require.NoError(t, db.First(&updated, row.ID).Error)
	require.Equal(t, model.ZTAPISettlementReleased, updated.Status)
}
