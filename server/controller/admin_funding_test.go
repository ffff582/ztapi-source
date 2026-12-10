package controller_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func TestAdminFundingUsersFilterBeforePaginationAndShowExactDebt(t *testing.T) {
	db, engine := setupBalanceLedgerControllerTest(t)
	admin, token := createBalanceLedgerOperator(t, db, "funding-admin", common.RoleAdminUser)
	seed := model.User{Id: 90001, Username: "fictional-debtor", AffCode: "fund90001", Quota: -123457}
	require.NoError(t, db.Create(&seed).Error)
	target := createBalanceLedgerTarget(t, db, "QA7", 1)
	ordinary := createBalanceLedgerTarget(t, db, "customer-other", 1)
	accepted := createBalanceLedgerTarget(t, db, "customer-accepted-qa", 1)
	for _, userID := range []int{seed.Id, ordinary.Id, accepted.Id, target.Id} {
		require.NoError(t, db.Create(&model.AdminFundingTag{UserID: userID, FundingTag: model.FundingOfflinePaid}).Error)
	}
	for _, row := range []model.BalanceLedger{
		{UserID: accepted.Id, SourceType: model.BalanceLedgerSourceAdmin, Reason: "accept", IdempotencyKey: "accept-exact"},
		{UserID: ordinary.Id, SourceType: model.BalanceLedgerSourceAdmin, Reason: "accepted payment", IdempotencyKey: "accept-too-broad"},
		{UserID: ordinary.Id, SourceType: model.BalanceLedgerSourceAdmin, Reason: "ACCEPT", IdempotencyKey: "accept-wrong-case"},
		{UserID: ordinary.Id, SourceType: model.BalanceLedgerSourceUsageSettlement, Reason: "accept", IdempotencyKey: "accept-wrong-source"},
	} {
		require.NoError(t, db.Create(&row).Error)
	}

	for _, endpoint := range []string{"/api/admin/users", "/api/user/", "/api/user/search"} {
		response := performBalanceLedgerRequest(t, engine, http.MethodGet, endpoint+"?funding_kind=offline_paid&p=2&page_size=1", admin, token, "")
		var payload struct {
			Success bool `json:"success"`
			Data    struct {
				Total int `json:"total"`
				Items []struct {
					ID       int                `json:"id"`
					BalanceU string             `json:"balance_u"`
					Label    string             `json:"balance_label"`
					HasDebt  bool               `json:"has_debt"`
					Kind     model.FundingClass `json:"funding_kind"`
				} `json:"items"`
			} `json:"data"`
		}
		require.NoError(t, common.Unmarshal(response.Body.Bytes(), &payload))
		require.True(t, payload.Success, response.Body.String())
		require.Equal(t, 2, payload.Data.Total)
		require.Len(t, payload.Data.Items, 1)
		item := payload.Data.Items[0]
		require.Equal(t, seed.Id, item.ID)
		require.Equal(t, "-0.246914", item.BalanceU)
		require.Equal(t, "-0.246914 U", item.Label)
		require.True(t, item.HasDebt)
		require.Equal(t, model.FundingOfflinePaid, item.Kind)
	}
	invalid := performBalanceLedgerRequest(t, engine, http.MethodGet, "/api/admin/users?funding_kind=money", admin, token, "")
	require.Equal(t, http.StatusBadRequest, invalid.Code)
	internal := performBalanceLedgerRequest(t, engine, http.MethodGet, "/api/admin/users?funding_kind=internal_test", admin, token, "")
	require.Contains(t, internal.Body.String(), `"username":"QA7"`)
	require.Contains(t, internal.Body.String(), `"balance_u":"0.000002"`)
	require.Contains(t, internal.Body.String(), `"username":"funding-admin"`)
	require.Contains(t, internal.Body.String(), `"username":"customer-accepted-qa"`)
	require.NotContains(t, internal.Body.String(), `"username":"customer-other"`)
	require.NotContains(t, internal.Body.String(), seed.Username)
	adjusted := performBalanceLedgerRequest(t, engine, http.MethodPost, fmt.Sprintf("/api/admin/users/%d/balance-adjustments", target.Id), admin, token,
		`{"delta":1,"reason":"funding test","idempotency_key":"class-test","funding_kind":"internal_test"}`)
	require.Contains(t, adjusted.Body.String(), `"funding_kind":"internal_test"`)
	ledger := performBalanceLedgerRequest(t, engine, http.MethodGet, fmt.Sprintf("/api/admin/users/%d/balance-ledger", target.Id), admin, token, "")
	require.Contains(t, ledger.Body.String(), `"funding_kind":"internal_test"`)

	for _, invalidBody := range []string{
		`{"delta":1,"reason":"invalid","idempotency_key":"bad1","funding_kind":null}`,
		`{"delta":1,"reason":"invalid","idempotency_key":"bad2","funding_kind":""}`,
		`{"delta":1,"reason":"invalid","idempotency_key":"bad3","funding_kind":"unknown"}`,
		`{"delta":1,"reason":"invalid","idempotency_key":"bad4","funding_kind":"free_grant","funding_kind":"offline_paid"}`,
		`{"delta":1,"reason":"invalid","idempotency_key":"bad5","funding_kind":"free_grant","Funding_Kind":"offline_paid"}`,
	} {
		denied := performBalanceLedgerRequest(t, engine, http.MethodPost, fmt.Sprintf("/api/admin/users/%d/balance-adjustments", seed.Id), admin, token, invalidBody)
		require.Contains(t, denied.Body.String(), `"success":false`)
	}
}

func TestAdminFundingPatchUsesAuditAndRejectsUnprivilegedActor(t *testing.T) {
	db, engine := setupBalanceLedgerControllerTest(t)
	admin, adminToken := createBalanceLedgerOperator(t, db, "funding-editor", common.RoleAdminUser)
	support, supportToken := createBalanceLedgerOperator(t, db, "funding-support", common.RoleSupportUser)
	user := model.User{Id: 107, Username: "customer", AffCode: "fund107"}
	require.NoError(t, db.Create(&user).Error)
	patch := func(operator model.User, token, payload string) *httptest.ResponseRecorder {
		return performBalanceLedgerRequest(t, engine, http.MethodPatch, "/api/admin/users/107/funding-kind", operator, token, payload)
	}
	denied := patch(support, supportToken, `{"funding_kind":"free_grant"}`)
	require.Contains(t, denied.Body.String(), `"success":false`)
	require.Equal(t, http.StatusBadRequest, patch(admin, adminToken, `{"funding_kind":"unknown"}`).Code)
	require.Equal(t, http.StatusBadRequest, patch(admin, adminToken, `{"funding_kind":"free_grant","funding_kind":"offline_paid"}`).Code)
	result := patch(admin, adminToken, `{"funding_kind":"free_grant"}`)
	require.Equal(t, http.StatusOK, result.Code, result.Body.String())
	require.Contains(t, result.Body.String(), `"funding_kind":"free_grant"`)
	var audit model.AdminFundingTagAudit
	require.NoError(t, db.Take(&audit).Error)
	require.Equal(t, model.FundingInternalTest, audit.PreviousFundingTag)
	require.Equal(t, model.FundingFreeGrant, audit.FundingTag)
	require.NotEmpty(t, audit.Reason)
}
