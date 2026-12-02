package service

import (
	"errors"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/model"
	rc "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestTokenQuotaGuardNeverTriggersSeparateGrokFee(t *testing.T) {
	previous := model.DB
	db, user, token := setupServiceTokenQuotaTest(t)
	t.Cleanup(func() { model.DB = previous })
	settings := model_setting.GetGrokSettings()
	oldSettings := *settings
	settings.ViolationDeductionEnabled, settings.ViolationDeductionAmount = true, 0.05
	t.Cleanup(func() { *settings = oldSettings })
	require.NoError(t, db.Model(user).Update("quota", 100000).Error)
	var debitAttempts int
	require.NoError(t, db.Callback().Update().Before("gorm:update").Register("test:stop_debit", func(tx *gorm.DB) {
		debitAttempts++
		tx.AddError(errors.New("intercepted test debit"))
	}))
	guard, _ := guardFixture(t)
	raw := types.NewError(errors.New(ContentViolatesUsageMarker), types.ErrorCode("test_failure"))
	for _, tc := range []struct {
		name                   string
		fromRelay, fromContext bool
		err                    *types.NewAPIError
		wantAttempts           int
	}{
		{"upstream refusal", true, false, raw, 0},
		{"normalized refusal", true, true, NormalizeViolationFeeError(raw), 0},
		{"context snapshot retained", false, true, NormalizeViolationFeeError(raw), 0},
		{"legacy Grok still uses fee policy", false, false, NormalizeViolationFeeError(raw), 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest("POST", "/v1/messages", nil)
			info := &rc.RelayInfo{UserId: user.Id, TokenId: token.Id, TokenKeyHash: token.KeyHash, OriginModelName: "grok-test", ChannelMeta: &rc.ChannelMeta{ChannelId: 4}}
			info.PriceData.GroupRatioInfo.GroupRatio = 1
			if tc.fromRelay {
				info.ZTAPIPublicationSnapshot = guard
			}
			if tc.fromContext {
				rc.SetZTAPIPublicationSnapshot(c, guard)
			}
			if tc.fromRelay || tc.fromContext {
				info.OriginModelName = guard.PublicName
			}
			start := debitAttempts
			require.False(t, ChargeViolationFeeIfNeeded(c, info, tc.err))
			require.Equal(t, tc.wantAttempts, debitAttempts-start)
		})
	}
}
