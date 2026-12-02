package model

import (
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestZTAPIWorkbenchJointVisionWalletBothPaths(t *testing.T) {
	db, first := setupZTAPISettlement(t)
	require.NoError(t, db.AutoMigrate(&ZTAPIWorkbenchTask{}, &ZTAPIWorkbenchPilotSpend{}, &ZTAPIRequestAttempt{}))
	oldUnit := common.QuotaPerUnit
	common.QuotaPerUnit = 500000
	t.Cleanup(func() { common.QuotaPerUnit = oldUnit })
	limit, ok := ZTAPIWorkbenchPilotWalletQuota(100_000_000)
	require.True(t, ok)
	const funded = 100000
	require.NoError(t, db.Model(&User{}).Where("id = ?", first.UserID).Update("quota", funded).Error)
	first.PublicModel = "zt-gpt-6.1-sol"
	expires := time.Now().Add(5 * time.Minute).Unix()
	require.NoError(t, db.Model(&Token{}).Where("id = ?", first.TokenID).Updates(map[string]any{"workbench_only": true, "remain_quota": funded,
		"model_limits_enabled": true, "model_limits": first.PublicModel, "expired_time": expires}).Error)
	secondKey := Token{UserId: first.UserID, KeyHash: strings.Repeat("e", 64), Status: common.TokenStatusEnabled, RemainQuota: funded,
		WorkbenchOnly: true, ExpiredTime: expires, ModelLimitsEnabled: true, ModelLimits: ZTAPIWorkbenchNativeSonnetModel}
	require.NoError(t, db.Create(&secondKey).Error)
	second := first
	second.PublicModel, second.TokenID = secondKey.ModelLimits, secondKey.Id
	second.PriceSnapshotJSON = `{"SourceModel":"claude-sonnet-5-5","AllowedChannelIDs":[4]}`
	require.NoError(t, MigrateZTAPIXcloudSampleMargin(db))
	require.NoError(t, ObserveXcloudSamplePoll(db, ZTAPIWorkbenchNativeSonnetSource, ZTAPIWorkbenchNativeSonnetChannel, strings.Repeat("c", 64), time.Now()))
	digest1, digest2 := strings.Repeat("b", 64), strings.Repeat("d", 64)
	gpt := ZTAPIWorkbenchPilotPolicy{BatchID: uuid.NewString(), PolicySHA256: strings.Repeat("a", 64), ExpiresAt: expires,
		MaxRequests: 2, BudgetQuota: limit, UserID: first.UserID, ChannelID: 2, PublicModel: first.PublicModel,
		Native: true, WirePath: "/hub/v1/responses", UpstreamModel: "gpt-6.1-sol-hc", ProbeBodySHA256: digest1}
	sonnet := gpt
	sonnet.ChannelID, sonnet.PublicModel, sonnet.UpstreamModel, sonnet.WirePath, sonnet.ProbeBodySHA256 =
		ZTAPIWorkbenchNativeSonnetChannel, ZTAPIWorkbenchNativeSonnetModel, ZTAPIWorkbenchNativeSonnetSource, ZTAPIWorkbenchMessagesPath, digest2
	task1, task2 := uuid.NewString(), uuid.NewString()
	makeLeg := func(input ZTAPIRequestSettlement, suffix, digest string, quota int64) ZTAPIWorkbenchLeg {
		leg := workbenchTestLeg(input, suffix, "main", quota)
		leg.Native = &ZTAPIWorkbenchNativeBounds{BodySHA256: digest, OutboundBytes: 512, MaxOutput: 32, ImageInputTokens: 64}
		if input.PublicModel == first.PublicModel {
			leg.Native.MaxOutput = ZTAPIReasoningOutputFloor
		}
		return leg
	}
	reserve := func(task string, policy ZTAPIWorkbenchPilotPolicy, leg ZTAPIWorkbenchLeg) error {
		_, err := BeginZTAPIWorkbenchBatch(task, limit, []ZTAPIWorkbenchLeg{leg}, policy)
		return err
	}
	leg1, leg2 := makeLeg(first, "-vision-gpt", digest1, 30000), makeLeg(second, "-vision-sonnet", digest2, 20000)
	require.ErrorIs(t, reserve(task1, gpt, makeLeg(first, "-wrong-body", digest2, 1)), ErrZTAPISettlementInvalid)
	require.NoError(t, reserve(task1, gpt, leg1))
	require.ErrorIs(t, reserve(task2, sonnet, makeLeg(second, "-over", digest2, 20001)), ErrZTAPIWorkbenchBudget)
	var attempts int64
	require.NoError(t, db.Model(&ZTAPIRequestAttempt{}).Count(&attempts).Error)
	require.Zero(t, attempts)
	require.NoError(t, reserve(task2, sonnet, leg2))
	claim := func(task string, p ZTAPIWorkbenchPilotPolicy, leg ZTAPIWorkbenchLeg, path string) error {
		s := leg.Settlement
		_, err := ClaimZTAPIWorkbenchNativeAttempt(task, s.UserID, s.TokenID, s.OperationID, p.ChannelID, strings.Repeat("c", 64), path, p)
		return err
	}
	require.ErrorIs(t, claim(task2, sonnet, leg2, "/v1/chat/completions"), ErrZTAPISettlementConflict)
	require.NoError(t, claim(task1, gpt, leg1, gpt.WirePath))
	_, err := FinalizeZTAPIRequestSettlement(leg1.Settlement.OperationID, 20000, `{"input":20000}`,
		`[{"dimension":"input_tokens","units":"20000","unit_quota":"1","charged_quota":20000}]`)
	require.NoError(t, err)
	duplicate := makeLeg(first, "-duplicate-path", digest1, 1000)
	dupTask := uuid.NewString()
	require.NoError(t, reserve(dupTask, gpt, duplicate))
	require.ErrorIs(t, claim(dupTask, gpt, duplicate, gpt.WirePath), ErrZTAPIWorkbenchPilotLimit)
	_, err = ReleaseZTAPIRequestSettlement(duplicate.Settlement.OperationID)
	require.NoError(t, err)
	require.NoError(t, claim(task2, sonnet, leg2, sonnet.WirePath))
	require.ErrorIs(t, claim(task1, gpt, leg1, gpt.WirePath), ErrZTAPISettlementConflict)
	_, err = FinalizeZTAPIRequestSettlement(leg2.Settlement.OperationID, 20001, `{"input":20001}`,
		`[{"dimension":"input_tokens","units":"20001","unit_quota":"1","charged_quota":20001}]`)
	require.ErrorIs(t, err, ErrZTAPIWorkbenchBudget)
	assertZTAPISettlementBalances(t, db, first, 60000, 80000)
	require.NoError(t, db.Model(&ZTAPIRequestAttempt{}).Count(&attempts).Error)
	require.EqualValues(t, 2, attempts)
}

func TestZTAPIWorkbenchPilotWalletCountsPendingAndRefusesOverDebit(t *testing.T) {
	t.Run("legacy-fable", func(t *testing.T) { verifyWorkbenchPilotWallet(t, "zt-claude-fable-5", "", false) })
	t.Run("pinned-sonnet", func(t *testing.T) { verifyWorkbenchPilotWallet(t, "zt-claude-sonnet-5", "zt-claude-sonnet-5", false) })
	t.Run("pinned-mapped-opus", func(t *testing.T) { verifyWorkbenchPilotWallet(t, "zt-claude-opus-5.5", "zt-claude-opus-5.5", true) })
}

func verifyWorkbenchPilotWallet(t *testing.T, publicModel, pin string, hub bool) {
	db, input := setupZTAPISettlement(t)
	require.NoError(t, db.AutoMigrate(&ZTAPIWorkbenchTask{}, &ZTAPIWorkbenchPilotSpend{}, &ZTAPIRequestAttempt{}))
	input.PublicModel = publicModel
	policy := ZTAPIWorkbenchPilotPolicy{BatchID: uuid.NewString(), PolicySHA256: strings.Repeat("a", 64),
		ExpiresAt: time.Now().Add(10 * time.Minute).Unix(), MaxRequests: 14, BudgetQuota: 800,
		UserID: input.UserID, ChannelID: 4, PublicModel: pin}
	if hub {
		policy.UpstreamPath = ZTAPIWorkbenchChatPath
		policy.WirePath = ZTAPIWorkbenchHubChatPath
		policy.UpstreamModel = "claude-opus-5-5-hc"
	}
	require.NoError(t, db.Model(&Token{}).Where("id = ?", input.TokenID).Updates(map[string]any{
		"model_limits_enabled": true, "model_limits": input.PublicModel, "expired_time": policy.ExpiresAt,
	}).Error)
	makeLeg := func(suffix string, quota int64) ZTAPIWorkbenchLeg {
		leg := workbenchTestLeg(input, suffix, "main", quota)
		leg.Native = &ZTAPIWorkbenchNativeBounds{BodySHA256: strings.Repeat("b", 64), OutboundBytes: 2000, MaxOutput: 1024}
		return leg
	}
	reserve := func(task string, leg ZTAPIWorkbenchLeg) error {
		_, err := BeginZTAPIWorkbenchBatch(task, 1000, []ZTAPIWorkbenchLeg{leg}, policy)
		return err
	}
	task := uuid.NewString()
	first := makeLeg("-first", 600)
	worse := makeLeg("-wrong-model", 10)
	worse.Settlement.PublicModel = "zt-claude-opus-5"
	require.ErrorIs(t, reserve(task, worse), ErrZTAPISettlementConflict)
	assertZTAPISettlementBalances(t, db, input, 1000, 1000)
	require.NoError(t, reserve(task, first))
	second := makeLeg("-second", 201)
	require.ErrorIs(t, reserve(uuid.NewString(), second), ErrZTAPIWorkbenchBudget)
	assertZTAPISettlementBalances(t, db, input, 400, 400)
	path := "/v1/chat/completions"
	if pin != "" {
		_, err := ClaimZTAPIWorkbenchNativeAttempt(task, input.UserID, input.TokenID, first.Settlement.OperationID, 4,
			strings.Repeat("c", 64), path, policy)
		require.ErrorIs(t, err, ErrZTAPISettlementConflict)
		path = policy.ExpectedWirePath()
	}
	_, err := ClaimZTAPIWorkbenchNativeAttempt(task, input.UserID, input.TokenID, first.Settlement.OperationID, 4,
		strings.Repeat("c", 64), path)
	require.ErrorIs(t, err, ErrZTAPISettlementConflict)
	var attempts int64
	require.NoError(t, db.Model(&ZTAPIRequestAttempt{}).Count(&attempts).Error)
	require.Zero(t, attempts)
	_, err = ClaimZTAPIWorkbenchNativeAttempt(task, input.UserID, input.TokenID, first.Settlement.OperationID, 4,
		strings.Repeat("c", 64), path, policy)
	require.NoError(t, err)
	_, err = FinalizeZTAPIRequestSettlement(first.Settlement.OperationID, 601, `{"input":601}`,
		`[{"dimension":"input_tokens","units":"601","unit_quota":"1","charged_quota":601}]`)
	require.ErrorIs(t, err, ErrZTAPIWorkbenchBudget)
	assertZTAPISettlementBalances(t, db, input, 400, 400)
	require.ErrorIs(t, reserve(uuid.NewString(), second), ErrZTAPIWorkbenchBudget)
	_, err = FinalizeZTAPIRequestSettlement(first.Settlement.OperationID, 150, `{"input":150}`,
		`[{"dimension":"input_tokens","units":"150","unit_quota":"1","charged_quota":150}]`)
	require.NoError(t, err)
	require.NoError(t, reserve(uuid.NewString(), makeLeg("-exact", 650)))
	require.ErrorIs(t, reserve(uuid.NewString(), makeLeg("-over", 1)), ErrZTAPIWorkbenchBudget)
	assertZTAPISettlementBalances(t, db, input, 200, 200)
}
