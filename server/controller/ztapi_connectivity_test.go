package controller

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestZTAPIConnectivityPublicAndUserAPIProjection(t *testing.T) {
	db := setupModelListControllerTestDB(t)
	seedPublicModelListSnapshot(t, db, "gpt-5.5", "zt-gpt-5.5")
	require.NoError(t, db.AutoMigrate(&model.ZTAPIHealthState{}, &model.ZTAPIHealthIncident{}, &model.ZTAPIHealthRouteState{}, &model.ZTAPIHealthEvent{}, &model.ZTAPIModelVerification{}))
	require.NoError(t, db.Create(&model.User{Id: 81001, Username: "connectivity-user", Password: "synthetic", Group: "default", Status: common.UserStatusEnabled}).Error)
	require.NoError(t, db.Create(&model.Channel{Id: 1, Models: "gpt-5.5", Group: "default", Status: common.ChannelStatusEnabled}).Error)
	require.NoError(t, db.Create(&model.Ability{ChannelId: 1, Model: "gpt-5.5", Group: "default", Enabled: true}).Error)
	var config model.ZTAPIModelConfig
	require.NoError(t, db.First(&config).Error)
	now := time.Now().Unix()
	require.NoError(t, db.Create(&model.ZTAPIHealthState{ModelID: config.ID, Generation: 3, UpdatedAt: now - 120}).Error)
	t.Cleanup(model.ResetZTAPIConnectivityCache)
	for _, status := range []string{"gray", "standby", "green", "yellow", "red"} {
		if status == "standby" {
			require.NoError(t, db.Create(&model.ZTAPIModelVerification{
				ModelConfigID: config.ID, ChannelID: 1, Protocol: config.Protocol,
				NonStreamingPassed: true, StreamingRequired: true, StreamingPassed: true, UsageReconciled: true,
				InvalidKeyClassified: true, InsufficientBalanceClassified: true, RateLimitClassified: true, TimeoutClassified: true,
				VerifiedAt: now - 172800,
			}).Error)
			require.NoError(t, db.Create(&model.ZTAPIHealthEvent{
				ModelID: config.ID + 999, ConfigVersion: 1, Generation: 1, ChannelID: 1,
				ExecutionID: "channel-live-success", CompletionSequence: 1,
				Source: "real", Result: "success", ResultValid: true, CompletedAt: now - 90,
			}).Error)
		}
		if status == "green" {
			require.NoError(t, db.Create(&model.ZTAPIHealthEvent{ModelID: config.ID, ConfigVersion: config.Version, Generation: 3,
				ExecutionID: "connectivity-real-success", CompletionSequence: 1, Source: "real", Result: "success", ResultValid: true, CompletedAt: now - 60}).Error)
		}
		if status == "yellow" {
			require.NoError(t, db.Model(&model.ZTAPIHealthState{}).Where("model_id = ?", config.ID).Updates(map[string]any{"consecutive_failures": 1, "updated_at": now - 120}).Error)
		}
		if status == "red" {
			require.NoError(t, db.Model(&model.Ability{}).Where("channel_id = ?", 1).Update("enabled", false).Error)
		}
		model.ResetZTAPIConnectivityCache()
		for _, endpoint := range []struct {
			path, field string
			handler     func(*gin.Context)
		}{
			{"/api/pricing", "data", GetPricing},
			{"/api/user/models", "catalog", GetUserModels},
		} {
			recorder := httptest.NewRecorder()
			ctx, _ := gin.CreateTestContext(recorder)
			ctx.Request = httptest.NewRequest(http.MethodGet, endpoint.path, nil)
			if endpoint.field == "catalog" {
				ctx.Set("id", 81001)
			}
			endpoint.handler(ctx)
			require.Equal(t, http.StatusOK, recorder.Code)
			var envelope map[string]json.RawMessage
			require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &envelope))
			var items []map[string]any
			require.NoError(t, common.Unmarshal(envelope[endpoint.field], &items))
			require.Len(t, items, 1)
			require.Equal(t, "zt-gpt-5.5", items[0]["model_name"])
			require.Equal(t, status, items[0]["connectivity_status"])
			if status == "green" {
				require.EqualValues(t, now-60, items[0]["connectivity_updated_at"])
			}
			if status == "red" {
				require.EqualValues(t, now-120, items[0]["connectivity_updated_at"])
			}
			for _, forbidden := range []string{"channel_id", "source_model", "Xcloud", "Yunxin", "provider_error_code", "request_id", "consecutive_failures"} {
				require.NotContains(t, recorder.Body.String(), forbidden)
			}
			if endpoint.field == "data" {
				// Workbench's existing typed decoder ignores additive fields.
				var legacy []model.Pricing
				require.NoError(t, common.Unmarshal(envelope["data"], &legacy))
				require.Equal(t, model.ApplyZTAPIPublicPricing(nil), legacy)
			}
		}
	}
}
