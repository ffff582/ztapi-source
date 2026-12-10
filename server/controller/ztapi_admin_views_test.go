package controller_test

import (
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func supplementalAdminItems(t *testing.T, recorder *httptest.ResponseRecorder) []map[string]any {
	t.Helper()
	var result struct {
		Success bool
		Data    struct{ Items []map[string]any }
	}
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &result))
	require.True(t, result.Success, recorder.Body.String())
	return result.Data.Items
}

func seedSupplementalPublication(t *testing.T, db *gorm.DB, channelID int) {
	t.Helper()
	name, sourceModel := "zt-gpt-5.5", "gpt-5.5"
	config := model.ZTAPIModelConfig{PublicName: &name, SourceModel: sourceModel, Family: model.ZTAPIModelFamilyOpenAI,
		Protocol: model.ZTAPIProtocolOpenAICompatible, ProviderFamily: model.ZTAPIProviderOpenAI,
		Published: true, Version: 1, EnabledGroups: `["default","team"]`, InputCostPerMillion: 99}
	require.NoError(t, db.Create(&config).Error)
	now := time.Now().Unix()
	source := model.ZTAPIModelPriceSource{ModelConfigID: config.ID, SourceModel: sourceModel, ResourceType: "enterprise", SpendTier: "test",
		BillingDimensions: `["input_tokens","output_tokens"]`, Currency: "USD", InputPerMillion: "3", OutputPerMillion: "6",
		CacheReadPerMillion: "0", CacheWritePerMillion: "0", CacheWrite5mPerMillion: "0", CacheWrite1hPerMillion: "0",
		ImageUnitCost: "0", AudioUnitCost: "0", RequestUnitCost: "0", CNYPerUSD: "0",
		QuotationEffectiveAt: now, SourceDocumentChecksum: model.ZTAPIQuotationSHA256}
	require.NoError(t, db.Create(&source).Error)
	snapshot := model.ZTAPIModelPublicationSnapshot{ModelConfigID: config.ID, ModelVersion: config.Version, SourceModel: sourceModel,
		PublicName: name, Protocol: config.Protocol, ProviderFamily: config.ProviderFamily, EnabledGroups: config.EnabledGroups,
		AllowedChannelIDs: fmt.Sprintf("[%d]", channelID), PriceSourceID: source.ID, InputPricePerMillion: 5, OutputPricePerMillion: 10,
		CacheReadRatio: 1, CacheCreationRatio: 1, CacheCreation5mRatio: 1, CacheCreation1hRatio: 1, ImageRatio: 1, AudioRatio: 1, AudioCompletionRatio: 1}
	require.NoError(t, db.Create(&snapshot).Error)
	require.NoError(t, db.Model(&config).Update("publication_snapshot_id", snapshot.ID).Error)
	abilities := []model.Ability{
		{Group: "default", Model: sourceModel, ChannelId: channelID, Enabled: true},
		{Group: "team", Model: sourceModel, ChannelId: channelID, Enabled: true},
		{Group: "default", Model: "gpt-not-published", ChannelId: channelID, Enabled: true},
	}
	require.NoError(t, db.Create(&abilities).Error)
}

func TestSupplementalAdminModelFrozenPricingAndPermissions(t *testing.T) {
	db, engine := setupZTAPIPricingController(t)
	admin, adminToken := createChannelOperator(t, db, "supp-admin", common.RoleAdminUser)
	support, supportToken := createChannelOperator(t, db, "supp-support", common.RoleSupportUser)
	regular, regularToken := createChannelOperator(t, db, "supp-regular", common.RoleCommonUser)
	channel := createTestChannel(t, db, "supp-channel", constant.ChannelTypeOpenAI, "supp-secret")
	seedSupplementalPublication(t, db, channel.Id)
	path := "/api/models/ztapi/?keyword=zt-gpt-5.5"
	items := supplementalAdminItems(t, performChannelRequest(t, engine, http.MethodGet, path, admin, adminToken, "", ""))
	require.Len(t, items, 1)
	require.Equal(t, []any{float64(channel.Id)}, items[0]["allowed_channel_ids"])
	prices, ok := items[0]["frozen_pricing"].(map[string]any)
	require.True(t, ok, "%v", items[0])
	require.Equal(t, "frozen_quote_not_actual", prices["basis"])
	input := prices["input"].(map[string]any)
	require.Equal(t, "3", input["cost_u_per_million"])
	require.Equal(t, "5", input["sale_u_per_million"])
	require.Equal(t, "1.7619047619", input["gross_after_5pct_credit_bonus_u_per_million"])
	require.Equal(t, "35.000000", input["gross_after_5pct_referral_pct"])
	supportItems := supplementalAdminItems(t, performChannelRequest(t, engine, http.MethodGet, path, support, supportToken, "", ""))
	require.Len(t, supportItems, 1)
	require.NotContains(t, supportItems[0], "frozen_pricing")
	assertChannelRequestDenied(t, performChannelRequest(t, engine, http.MethodGet, path, regular, regularToken, "", ""))
}

func TestSupplementalAdminChannelPublishedModelsAndObservedSuccess(t *testing.T) {
	db, engine := setupZTAPIPricingController(t)
	require.NoError(t, db.AutoMigrate(&model.ZTAPIHealthEvent{}))
	admin, token := createChannelOperator(t, db, "supp-admin", common.RoleAdminUser)
	channel := createTestChannel(t, db, "supp-live", constant.ChannelTypeOpenAI, "supp-secret")
	empty := createTestChannel(t, db, "supp-empty", constant.ChannelTypeOpenAI, "other-supp-secret")
	seedSupplementalPublication(t, db, channel.Id)
	now := time.Now().Unix()
	for i, row := range []struct {
		source, result string
		at             int64
	}{
		{"real", "success", now - 30}, {"real", "failure", now - 40}, {"real", "excluded", now - 50},
		{"probe", "success", now - 60}, {"real", "success", now - 90000},
	} {
		require.NoError(t, db.Create(&model.ZTAPIHealthEvent{ExecutionID: fmt.Sprintf("supp-health-%d", i),
			ModelID: 1, Generation: 1, CompletionSequence: uint64(i + 1), ChannelID: channel.Id,
			CompletedAt: row.at, Source: row.source, Result: row.result}).Error)
	}
	response := performChannelRequest(t, engine, http.MethodGet, "/api/channel/", admin, token, "", "")
	items := supplementalAdminItems(t, response)
	require.NotContains(t, response.Body.String(), "supp-secret")
	byID := map[int]map[string]any{}
	for _, item := range items {
		byID[int(item["id"].(float64))] = item
	}
	require.Equal(t, float64(1), byID[channel.Id]["active_online_model_count"])
	require.Equal(t, float64(2), byID[channel.Id]["success_sample_count_24h"])
	require.Equal(t, 0.5, byID[channel.Id]["success_rate_24h"])
	cost := byID[channel.Id]["current_cost"].(map[string]any)
	require.NotEmpty(t, cost["estimated_base_prices"])
	require.Contains(t, cost, "verified_unit_cost_u")
	require.Nil(t, cost["verified_unit_cost_u"])
	require.Equal(t, float64(0), byID[empty.Id]["active_online_model_count"])
	require.Contains(t, byID[empty.Id], "success_rate_24h")
	require.Nil(t, byID[empty.Id]["success_rate_24h"])
	for _, path := range []string{"/api/channel/ztapi/", "/api/channel/ztapi/search?keyword=supp-live"} {
		scoped := performChannelRequest(t, engine, http.MethodGet, path, admin, token, "", "")
		require.Equal(t, "private, no-store", scoped.Header().Get("Cache-Control"))
		require.NotContains(t, scoped.Body.String(), "supp-secret")
		matched := false
		for _, row := range supplementalAdminItems(t, scoped) {
			if row["id"] != float64(channel.Id) {
				continue
			}
			matched = true
			require.Equal(t, "********", row["key"])
			require.Equal(t, byID[channel.Id]["success_rate_24h"], row["success_rate_24h"])
			require.Equal(t, byID[channel.Id]["active_online_model_count"], row["active_online_model_count"])
			require.Equal(t, cost, row["current_cost"])
		}
		require.True(t, matched, path)
	}
}

func TestSupplementalAdminLogExactAccountAndVerifiedAmounts(t *testing.T) {
	db, engine := setupChannelControllerTest(t)
	require.NoError(t, db.AutoMigrate(&model.ZTAPIRequestSettlement{}, &model.ZTAPIRequestAttempt{}, &model.ZTAPISupplierRefundCharge{},
		&model.ZTAPISupplierReconciliationEntry{}, &model.ZTAPISupplierReconciliationAction{}, &model.ZTAPISupplierReconciliationBatch{}))
	admin, adminToken := createChannelOperator(t, db, "supp-admin", common.RoleAdminUser)
	support, supportToken := createChannelOperator(t, db, "supp-support", common.RoleSupportUser)
	customer, _ := createChannelOperator(t, db, "supp-customer", common.RoleCommonUser)
	other, _ := createChannelOperator(t, db, "supp-customer2", common.RoleCommonUser)
	email := "user+search@example.invalid"
	require.NoError(t, db.Model(&customer).Update("email", email).Error)
	now := time.Now().Unix() - 30
	for _, row := range []model.Log{
		{UserId: customer.Id, Username: "old-customer-name", Type: model.LogTypeConsume, CreatedAt: now, ChannelId: 42, RequestId: "supp-paid", UpstreamRequestId: "up-paid", Quota: int(common.QuotaPerUnit * 2)},
		{UserId: customer.Id, Username: customer.Username, Type: model.LogTypeError, CreatedAt: now, RequestId: "supp-unknown"},
		{UserId: other.Id, Username: other.Username, Type: model.LogTypeConsume, CreatedAt: now, RequestId: "supp-other"},
	} {
		require.NoError(t, db.Create(&row).Error)
	}
	settlement := model.ZTAPIRequestSettlement{RequestID: "supp-paid", OperationID: "supp-op", UserID: customer.Id,
		Status: model.ZTAPISettlementSettled, Dispatched: true, FinalAttempt: 1, ChargedQuota: int64(common.QuotaPerUnit * 2)}
	require.NoError(t, db.Create(&settlement).Error)
	attempt := model.ZTAPIRequestAttempt{SettlementID: settlement.ID, Attempt: 1, ChannelID: 42, CredentialVersion: "private-credential-ref", UpstreamRequestID: "up-paid"}
	require.NoError(t, db.Create(&attempt).Error)
	charge := model.ZTAPISupplierRefundCharge{SettlementID: settlement.ID, Attempt: 1, ChannelID: 42, RequestID: settlement.RequestID,
		UserID: customer.Id, ChargedQuota: settlement.ChargedQuota, CredentialVersion: attempt.CredentialVersion, UpstreamRequestID: attempt.UpstreamRequestID}
	require.NoError(t, db.Create(&charge).Error)
	batch := model.ZTAPISupplierReconciliationBatch{Status: model.ZTAPISupplierReconciliationApplied}
	require.NoError(t, db.Create(&batch).Error)
	entry := model.ZTAPISupplierReconciliationEntry{BatchID: batch.ID, SettlementID: settlement.ID, ChargeID: charge.ID,
		UserID: customer.Id, ChannelID: 42, Attempt: 1, SupplierRecordID: "private-bill-id", MatchReason: "matched",
		ActionKind: model.ZTAPISupplierReconciliationActionExistingCharge, RecordJSON: fmt.Sprintf(`{"supplier_record_id":"private-bill-id","request_id":"up-paid","credential_ref":"private-credential-ref","occurred_at":%d,"billable":true,"debit_amount":"0.75","currency":"USDT"}`, now)}
	entry.PayloadHash = fmt.Sprintf("%x", sha256.Sum256([]byte(entry.RecordJSON)))
	require.NoError(t, db.Create(&entry).Error)
	action := model.ZTAPISupplierReconciliationAction{EntryID: entry.ID, Kind: entry.ActionKind, Status: "linked"}
	require.NoError(t, db.Create(&action).Error)
	searchWithHeader := func(user model.User, token, header, exact string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/api/admin/request-logs", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("New-API-User", strconv.Itoa(user.Id))
		req.Header.Set(header, exact)
		response := httptest.NewRecorder()
		engine.ServeHTTP(response, req)
		return response
	}
	search := func(user model.User, token, exact string) *httptest.ResponseRecorder {
		return searchWithHeader(user, token, "X-ZTAPI-Log-User", exact)
	}
	response := search(admin, adminToken, email)
	items := supplementalAdminItems(t, response)
	require.Len(t, items, 2)
	require.Equal(t, "no-store", response.Header().Get("Cache-Control"))
	for _, secret := range []string{email, "private-credential-ref", "private-bill-id"} {
		require.NotContains(t, response.Body.String(), secret)
	}
	byRequest := map[string]map[string]any{}
	for _, item := range items {
		byRequest[item["request_id"].(string)] = item
	}
	paid, unknown := byRequest["supp-paid"], byRequest["supp-unknown"]
	require.Equal(t, "2", paid["sold_u"])
	require.Equal(t, "0.75", paid["procurement"].(map[string]any)["supplier_cost_verified_u"])
	require.Equal(t, "1.25", paid["procurement"].(map[string]any)["gross_u"])
	require.Contains(t, unknown, "sold_u")
	require.Nil(t, unknown["sold_u"])
	require.Nil(t, unknown["procurement"].(map[string]any)["supplier_cost_verified_u"])
	require.Nil(t, unknown["procurement"].(map[string]any)["gross_u"])
	require.Empty(t, supplementalAdminItems(t, search(admin, adminToken, "supp-customer%")))
	supportItems := supplementalAdminItems(t, search(support, supportToken, customer.Username))
	require.Len(t, supportItems, 2)
	for _, item := range supportItems {
		require.NotContains(t, item, "procurement")
	}
	unicodeName := "\u6d4b\u8bd5\u8d26\u53f7"
	require.NoError(t, db.Model(&customer).Update("username", unicodeName).Error)
	encoded := base64.RawURLEncoding.EncodeToString([]byte(unicodeName))
	require.Len(t, supplementalAdminItems(t, searchWithHeader(admin, adminToken, "X-ZTAPI-Log-User-B64", encoded)), 2)
	require.Equal(t, http.StatusBadRequest, searchWithHeader(admin, adminToken, "X-ZTAPI-Log-User-B64", "!!!").Code)
	require.NoError(t, db.Model(&action).Update("status", "pending").Error)
	for _, item := range supplementalAdminItems(t, search(admin, adminToken, email)) {
		require.Nil(t, item["procurement"].(map[string]any)["supplier_cost_verified_u"])
	}
	require.NoError(t, db.Model(&action).Update("status", "linked").Error)
	require.NoError(t, db.Create(&model.ZTAPIRequestAttempt{SettlementID: settlement.ID, Attempt: 2, ChannelID: 43}).Error)
	for _, item := range supplementalAdminItems(t, search(admin, adminToken, email)) {
		require.Nil(t, item["sold_u"])
		require.Nil(t, item["procurement"].(map[string]any)["gross_u"])
	}
}
