package model

import (
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestZTAPIWorkbenchMeteringSharesHardCapAcrossChatAndVision(t *testing.T) {
	db, first := setupZTAPISettlement(t)
	require.NoError(t, db.AutoMigrate(&ZTAPIWorkbenchTask{}, &ZTAPIWorkbenchPilotSpend{}, &ZTAPIRequestAttempt{}))
	oldUnit := common.QuotaPerUnit
	common.QuotaPerUnit = 500000
	t.Cleanup(func() { common.QuotaPerUnit = oldUnit })
	limit, ok := ZTAPIWorkbenchPilotWalletQuota(300_000_000)
	require.True(t, ok)
	require.EqualValues(t, 150000, limit)
	const funds = 200000
	expires := time.Now().Add(5 * time.Minute).Unix()
	first.PublicModel = "zt-gpt-6.1-sol"
	require.NoError(t, db.Model(&User{}).Where("id = ?", first.UserID).Update("quota", funds).Error)
	require.NoError(t, db.Model(&Token{}).Where("id = ?", first.TokenID).Updates(map[string]any{"workbench_only": true,
		"remain_quota": funds, "model_limits_enabled": true, "model_limits": first.PublicModel, "expired_time": expires}).Error)
	const kimi = "zt-kimi-k2.7-code"
	key := Token{UserId: first.UserID, KeyHash: strings.Repeat("e", 64), Status: common.TokenStatusEnabled, RemainQuota: funds,
		WorkbenchOnly: true, ExpiredTime: expires, ModelLimitsEnabled: true, ModelLimits: kimi}
	require.NoError(t, db.Create(&key).Error)
	second := first
	second.TokenID, second.PublicModel = key.Id, kimi
	p1 := ZTAPIWorkbenchPilotPolicy{BatchID: uuid.NewString(), PolicySHA256: strings.Repeat("a", 64), ExpiresAt: expires,
		MaxRequests: 2, BudgetQuota: limit, UserID: first.UserID, ChannelID: 2, PublicModel: first.PublicModel, Native: true,
		WirePath: "/hub/v1/responses", UpstreamModel: "gpt-6.1-sol-hc", ProbeBodySHA256: strings.Repeat("b", 64),
		MeteringSample: true, MeteringImage: true}
	p2 := p1
	p2.PublicModel, p2.UpstreamModel, p2.WirePath, p2.ProbeBodySHA256 = kimi, "kimi-k2.7-code", ZTAPIWorkbenchHubChatPath, strings.Repeat("c", 64)
	p2.MeteringImage = false
	tooMuch := p1
	tooMuch.BudgetQuota++
	require.False(t, tooMuch.ValidAt(time.Now()))
	tasks := []string{uuid.NewString(), uuid.NewString()}
	leg1 := workbenchTestLeg(first, "-sample-image", "main", 100000)
	leg1.Native = &ZTAPIWorkbenchNativeBounds{BodySHA256: p1.ProbeBodySHA256, OutboundBytes: 768, MaxOutput: ZTAPIReasoningOutputFloor, ImageInputTokens: 128}
	leg2 := workbenchTestLeg(second, "-sample-text", "main", 50000)
	leg2.Native = &ZTAPIWorkbenchNativeBounds{BodySHA256: p2.ProbeBodySHA256, OutboundBytes: 768, MaxOutput: 64}
	reserve := func(task string, p ZTAPIWorkbenchPilotPolicy, leg ZTAPIWorkbenchLeg) error {
		_, err := BeginZTAPIWorkbenchBatch(task, limit, []ZTAPIWorkbenchLeg{leg}, p)
		return err
	}
	wrongImage := leg1
	meta := *wrongImage.Native
	meta.ImageInputTokens = 0
	wrongImage.Native = &meta
	require.ErrorIs(t, reserve(tasks[0], p1, wrongImage), ErrZTAPISettlementInvalid)
	require.NoError(t, reserve(tasks[0], p1, leg1))
	wrongText := leg2
	meta = *wrongText.Native
	meta.ImageInputTokens = 1
	wrongText.Native = &meta
	require.ErrorIs(t, reserve(tasks[1], p2, wrongText), ErrZTAPISettlementInvalid)
	tooHigh := leg2
	tooHigh.Settlement.ReservedQuota++
	require.ErrorIs(t, reserve(tasks[1], p2, tooHigh), ErrZTAPIWorkbenchBudget)
	var attempts int64
	require.NoError(t, db.Model(&ZTAPIRequestAttempt{}).Count(&attempts).Error)
	require.Zero(t, attempts)
	require.NoError(t, reserve(tasks[1], p2, leg2))
	claim := func(task string, p ZTAPIWorkbenchPilotPolicy, leg ZTAPIWorkbenchLeg, path string) error {
		s := leg.Settlement
		_, err := ClaimZTAPIWorkbenchNativeAttempt(task, s.UserID, s.TokenID, s.OperationID, p.ChannelID, strings.Repeat("c", 64), path, p)
		return err
	}
	require.ErrorIs(t, claim(tasks[1], p2, leg2, "/hub/v1/responses"), ErrZTAPISettlementConflict)
	require.NoError(t, claim(tasks[0], p1, leg1, p1.WirePath))
	require.NoError(t, claim(tasks[1], p2, leg2, p2.WirePath))
	require.ErrorIs(t, claim(tasks[1], p2, leg2, p2.WirePath), ErrZTAPISettlementConflict)
	_, err := FinalizeZTAPIRequestSettlement(leg2.Settlement.OperationID, 50001, `{"input":50001}`,
		`[{"dimension":"input_tokens","units":"50001","unit_quota":"1","charged_quota":50001}]`)
	require.ErrorIs(t, err, ErrZTAPIWorkbenchBudget)
	assertZTAPISettlementBalances(t, db, first, 50000, 100000)
}
