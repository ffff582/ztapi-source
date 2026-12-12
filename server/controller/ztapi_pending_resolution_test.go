package controller_test

import (
	"fmt"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestZTAPIPendingNoChargeHTTPPermissionsProofAndReplay(t *testing.T) {
	db, engine := setupBalanceLedgerControllerTest(t)
	require.NoError(t, db.AutoMigrate(&model.Token{}, &model.ZTAPIRequestSettlement{}, &model.ZTAPIRequestAttempt{}, &model.ZTAPISettlementFinalizationIntent{}, &model.ZTAPIPendingResolution{}))
	require.NoError(t, model.MigrateZTAPIAttemptBilling(db))
	finance, auth := createBalanceLedgerOperator(t, db, "nocharge-finance", common.RoleFinanceUser)
	support, supportAuth := createBalanceLedgerOperator(t, db, "nocharge-support", common.RoleSupportUser)
	target := createBalanceLedgerTarget(t, db, "nocharge-customer", 1000)
	token := model.Token{UserId: target.Id, KeyHash: "nocharge-customer-hash", RemainQuota: 1000, Status: common.TokenStatusEnabled, ExpiredTime: -1}
	require.NoError(t, db.Create(&token).Error)
	row, err := model.BeginZTAPIRequestSettlement(model.ZTAPIRequestSettlement{OperationID: "nocharge-http-op", RequestID: "nocharge-http-request", UserID: target.Id, TokenID: token.Id, PublicModel: "quoted-model", PriceSnapshotJSON: `{}`, ReservedQuota: 200})
	require.NoError(t, err)
	_, err = model.BeginZTAPIRequestAttempt(row.OperationID, 11, "version-1", "chat")
	require.NoError(t, err)
	_, err = model.PendZTAPIRequestSettlement(row.OperationID, "{}", `["upstream_billing_unconfirmed"]`)
	require.NoError(t, err)
	path := fmt.Sprintf("/api/admin/request-settlements/%d/confirm-no-charge", row.ID)
	proof := `{"source":"supplier","proof_id":"statement-1","verification_reference":"confirmed statement row 5","attempts":[{"attempt":1,"channel_id":11,"credential_version":"version-1","upstream_request_id":"","verification_reference":"statement row 5"}]}`
	denied := performBalanceLedgerRequest(t, engine, http.MethodPost, path, support, supportAuth, proof)
	assertBalanceLedgerDenied(t, denied)
	for _, bad := range []string{`{"trusted":true}`, `{"source":"a","proof_id":"b","verification_reference":"c","attempts":[{"amount":100}]}`} {
		response := performBalanceLedgerRequest(t, engine, http.MethodPost, path, finance, auth, bad)
		require.Equal(t, http.StatusBadRequest, response.Code, response.Body.String())
	}
	for i := 0; i < 2; i++ {
		response := performBalanceLedgerRequest(t, engine, http.MethodPost, path, finance, auth, proof)
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		require.Contains(t, response.Body.String(), `"status":"released"`)
	}
	var customer model.User
	require.NoError(t, db.First(&customer, target.Id).Error)
	require.Equal(t, 1000, customer.Quota)
	var key model.Token
	require.NoError(t, db.First(&key, token.Id).Error)
	require.Equal(t, 1000, key.RemainQuota)
	var count int64
	require.NoError(t, db.Model(&model.ZTAPIPendingResolution{}).Count(&count).Error)
	require.Equal(t, int64(1), count)
}

func TestZTAPIPendingQueueHTTPProtectsEvidenceAndWallet(t *testing.T) {
	db, engine := setupBalanceLedgerControllerTest(t)
	require.NoError(t, db.AutoMigrate(&model.Token{}, &model.ZTAPIRequestSettlement{}, &model.ZTAPIRequestAttempt{}, &model.ZTAPISettlementFinalizationIntent{}, &model.ZTAPIPendingResolution{}))
	require.NoError(t, model.MigrateZTAPIAttemptBilling(db))
	require.NoError(t, model.MigrateAdminFunding(db))
	finance, auth := createBalanceLedgerOperator(t, db, "pending-finance", common.RoleFinanceUser)
	support, supportAuth := createBalanceLedgerOperator(t, db, "pending-support", common.RoleSupportUser)
	target := createBalanceLedgerTarget(t, db, "pending-customer", 1000)
	k := model.Token{UserId: target.Id, KeyHash: "fixture-pending-key", RemainQuota: 1000, Status: common.TokenStatusEnabled, ExpiredTime: -1}
	require.NoError(t, db.Create(&k).Error)
	row, err := model.BeginZTAPIRequestSettlement(model.ZTAPIRequestSettlement{OperationID: "triage-op", RequestID: "triage-req", UserID: target.Id, TokenID: k.Id, PublicModel: "quoted-model", PriceSnapshotJSON: `{}`, ReservedQuota: 200})
	require.NoError(t, err)
	_, err = model.BeginZTAPIRequestAttempt(row.OperationID, 2, "PRIVATE_FIXTURE_CRED", "/v1/responses")
	require.NoError(t, err)
	_, err = model.PendZTAPIRequestSettlement(row.OperationID, `{"ztapi_metering_evidence":{"version":1,"downstream_write_state":"disconnected","downstream_bytes_written":40},"suppressed":"PRIVATE_FIXTURE_RAW"}`, model.ZTAPIMissingUpstreamBillingUnconfirmed)
	require.NoError(t, err)
	const path = "/api/admin/pending-reconciliation"
	anonymous := httptest.NewRecorder()
	engine.ServeHTTP(anonymous, httptest.NewRequest(http.MethodGet, path, nil))
	require.Equal(t, http.StatusUnauthorized, anonymous.Code)
	assertBalanceLedgerDenied(t, performBalanceLedgerRequest(t, engine, http.MethodGet, path, support, supportAuth, ""))
	res := performBalanceLedgerRequest(t, engine, http.MethodGet, path+"?tier=C", finance, auth, "")
	require.Equal(t, http.StatusOK, res.Code, res.Body.String())
	require.Contains(t, res.Body.String(), `"tier":"C"`)
	require.Contains(t, res.Body.String(), `"can_release":false`)
	require.NotContains(t, res.Body.String(), "PRIVATE_FIXTURE_")
	apply := performBalanceLedgerRequest(t, engine, http.MethodPost, path, finance, auth, fmt.Sprintf(`{"action":"release","ids":[%d]}`, row.ID))
	require.Equal(t, http.StatusOK, apply.Code, apply.Body.String())
	require.Contains(t, apply.Body.String(), `"status":"conflict"`)
	require.NoError(t, db.First(&target, target.Id).Error)
	require.Equal(t, 800, target.Quota)
}
