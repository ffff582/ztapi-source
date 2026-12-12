package model

import (
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestZTAPIWorkbenchRC39ClaimBudgetSurvivesWalletCredits(t *testing.T) {
	db, input := setupZTAPISettlement(t)
	require.NoError(t, db.AutoMigrate(&ZTAPIWorkbenchTask{}, &ZTAPIWorkbenchPilotSpend{}, &ZTAPIRequestAttempt{}))
	oldUnit := common.QuotaPerUnit
	common.QuotaPerUnit = 500000
	t.Cleanup(func() { common.QuotaPerUnit = oldUnit })
	const budget = 250000
	expires := time.Now().Add(5 * time.Minute).Unix()
	require.NoError(t, db.Model(&User{}).Where("id = ?", input.UserID).Updates(map[string]any{"quota": 2 * budget, "group": "test"}).Error)
	policy := func(public string) (ZTAPIWorkbenchPilotPolicy, Token) {
		spec, wire, ok := rc39VisionRoute(public)
		require.True(t, ok)
		p := ZTAPIWorkbenchPilotPolicy{BatchID: ZTAPIWorkbenchRC39VisionBatchID, PolicySHA256: strings.Repeat("a", 64),
			ExpiresAt: expires, MaxRequests: 3, BudgetQuota: budget, UserID: input.UserID, QAGroup: "test",
			ChannelID: spec.ChannelID, PublicModel: public, Native: true, WirePath: wire, UpstreamModel: spec.UpstreamModel,
			SourceModel: spec.SourceModel, UpstreamOrigin: spec.Origin, CredentialSHA256: strings.Repeat("c", 64),
			ProbeBodySHA256: common.HashZTAPIKey(public), RC39VisionMetering: true}
		key := Token{UserId: input.UserID, KeyHash: common.HashZTAPIKey(public + uuid.NewString()), Status: common.TokenStatusEnabled, RemainQuota: budget,
			WorkbenchOnly: true, ExpiredTime: expires, ModelLimitsEnabled: true, ModelLimits: public}
		require.NoError(t, db.Create(&key).Error)
		return p, key
	}
	reserve := func(p ZTAPIWorkbenchPilotPolicy, key Token, quota int64) (string, string, error) {
		task := uuid.NewString()
		row := input
		row.PublicModel, row.TokenID = p.PublicModel, key.Id
		leg := workbenchTestLeg(row, task, "main", quota)
		leg.Native = &ZTAPIWorkbenchNativeBounds{BodySHA256: p.ProbeBodySHA256, OutboundBytes: 300, MaxOutput: 32, ImageInputTokens: 128}
		_, err := BeginZTAPIWorkbenchBatch(task, budget, []ZTAPIWorkbenchLeg{leg}, p)
		return task, leg.Settlement.OperationID, err
	}
	claim := func(p ZTAPIWorkbenchPilotPolicy, key Token, task, op string) error {
		_, err := ClaimZTAPIWorkbenchNativeAttempt(task, input.UserID, key.Id, op, p.ChannelID, p.CredentialSHA256, p.WirePath, p)
		return err
	}
	first, key1 := policy("zt-claude-opus-4.6")
	second, key2 := policy("zt-kimi-k2.5")
	third, key3 := policy("zt-claude-sonnet-4.6")
	task1, op1, err := reserve(first, key1, 200000)
	require.NoError(t, err)
	_, _, err = reserve(second, key2, 50001)
	require.ErrorIs(t, err, ErrZTAPIWorkbenchBudget, "simultaneous holds share the cap")
	require.NoError(t, claim(first, key1, task1, op1))
	_, err = FinalizeZTAPIRequestSettlement(op1, 200001, `{"input":200001}`,
		`[{"dimension":"input_tokens","units":"200001","unit_quota":"1","charged_quota":200001}]`)
	require.ErrorIs(t, err, ErrZTAPIWorkbenchBudget)
	_, err = FinalizeZTAPIRequestSettlement(op1, 1, `{"input":1}`, `[{"dimension":"input_tokens","units":"1","unit_quota":"1","charged_quota":1}]`)
	require.NoError(t, err)
	_, _, err = reserve(second, key2, 50001)
	require.ErrorIs(t, err, ErrZTAPIWorkbenchBudget, "wallet credit does not restore dispatch allowance")
	newPolicy, newKey := policy(first.PublicModel)
	_, _, err = reserve(newPolicy, newKey, 1)
	require.ErrorIs(t, err, ErrZTAPIWorkbenchPilotLimit)
	task2, op2, err := reserve(second, key2, 50000)
	require.NoError(t, err)
	require.NoError(t, claim(second, key2, task2, op2))
	_, _, err = reserve(third, key3, 1)
	require.ErrorIs(t, err, ErrZTAPIWorkbenchBudget)
	mutated := third
	mutated.PolicySHA256 = strings.Repeat("e", 64)
	_, _, err = reserve(mutated, key3, 1)
	require.ErrorIs(t, err, ErrZTAPISettlementConflict)
	var attempts int64
	require.NoError(t, db.Model(&ZTAPIRequestAttempt{}).Count(&attempts).Error)
	require.EqualValues(t, 2, attempts)
}

func TestZTAPIWorkbenchRC39DoesNotExpandGenericMeteringLaw(t *testing.T) {
	limit, ok := ZTAPIWorkbenchPilotWalletQuota(300000000)
	require.True(t, ok)
	p := ZTAPIWorkbenchPilotPolicy{BatchID: uuid.NewString(), PolicySHA256: strings.Repeat("a", 64), ExpiresAt: time.Now().Add(time.Minute).Unix(),
		MaxRequests: 8, BudgetQuota: limit, UserID: 11, ChannelID: 2, PublicModel: "zt-gpt-6.1-sol",
		Native: true, WirePath: ZTAPIWorkbenchHubResponsesPath, UpstreamModel: "gpt-6.1-sol-hc", ProbeBodySHA256: strings.Repeat("b", 64),
		MeteringSample: true, MeteringImage: true}
	now := time.Now()
	require.True(t, p.ValidAt(now))
	tooMany, tooMuch, wrongBatch, flipped := p, p, p, p
	tooMany.MaxRequests++
	tooMuch.BudgetQuota++
	wrongBatch.BatchID = ZTAPIWorkbenchRC39VisionBatchID
	flipped.RC39VisionMetering = true
	for _, bad := range []ZTAPIWorkbenchPilotPolicy{tooMany, tooMuch, wrongBatch, flipped} {
		require.False(t, bad.ValidAt(now))
	}
}

func TestZTAPIWorkbenchRC39VisionHDConcurrentClaimAndCumulativeWallet(t *testing.T) {
	testZTAPIWorkbenchVisionHDConcurrentClaimAndCumulativeWallet(t, "b93ad48a-66c4-43bf-b871-d463f223c4f9", "test", "durable-billing")
}

func TestZTAPIWorkbenchRC40VisionV3ConcurrentClaimAndCumulativeWallet(t *testing.T) {
	testZTAPIWorkbenchVisionHDConcurrentClaimAndCumulativeWallet(t, "9cb86cef-ddcf-4389-8d92-bc05e135c949", "default", "rc40v9cb86cefdd")
}

func testZTAPIWorkbenchVisionHDConcurrentClaimAndCumulativeWallet(t *testing.T, batchID, group, username string) {
	t.Helper()
	db, input := setupZTAPISettlement(t)
	require.NoError(t, db.AutoMigrate(&ZTAPIWorkbenchTask{}, &ZTAPIWorkbenchPilotSpend{}, &ZTAPIRequestAttempt{}))
	oldUnit := common.QuotaPerUnit
	common.QuotaPerUnit = 500000
	t.Cleanup(func() { common.QuotaPerUnit = oldUnit })
	const budget = 2_000_000
	expires := time.Now().Add(5 * time.Minute).Unix()
	require.NoError(t, db.Model(&User{}).Where("id = ?", input.UserID).Updates(map[string]any{"quota": 2 * budget, "group": group, "username": username}).Error)
	type hold struct {
		task string
		p    ZTAPIWorkbenchPilotPolicy
		leg  ZTAPIWorkbenchLeg
	}
	newHold := func(public string, quota int64) hold {
		spec, wire, ok := rc39VisionRoute(public)
		require.True(t, ok)
		p := ZTAPIWorkbenchPilotPolicy{BatchID: batchID, PolicySHA256: strings.Repeat("a", 64),
			ExpiresAt: expires, MaxRequests: 17, BudgetQuota: budget, UserID: input.UserID, QAGroup: group, ChannelID: spec.ChannelID,
			PublicModel: public, Native: true, WirePath: wire, UpstreamModel: spec.UpstreamModel, SourceModel: spec.SourceModel,
			UpstreamOrigin: spec.Origin, CredentialSHA256: strings.Repeat("c", 64), ProbeBodySHA256: common.HashZTAPIKey(public), RC39VisionMetering: true}
		key := Token{UserId: input.UserID, Name: "workbench-r37-" + uuid.NewString(), KeyHash: common.HashZTAPIKey(uuid.NewString()), Status: common.TokenStatusEnabled,
			RemainQuota: budget, WorkbenchOnly: true, ExpiredTime: expires, ModelLimitsEnabled: true, ModelLimits: public}
		require.NoError(t, db.Create(&key).Error)
		row := input
		row.PublicModel, row.TokenID = public, key.Id
		task := uuid.NewString()
		leg := workbenchTestLeg(row, task, "main", quota)
		leg.Native = &ZTAPIWorkbenchNativeBounds{BodySHA256: p.ProbeBodySHA256, OutboundBytes: 65_536, MaxOutput: 1024, ImageInputTokens: 128}
		return hold{task: task, p: p, leg: leg}
	}
	reserve := func(h hold) error {
		_, err := BeginZTAPIWorkbenchBatch(h.task, h.p.BudgetQuota, []ZTAPIWorkbenchLeg{h.leg}, h.p)
		return err
	}
	claim := func(h hold, p ZTAPIWorkbenchPilotPolicy) error {
		_, err := ClaimZTAPIWorkbenchNativeAttempt(h.task, input.UserID, h.leg.Settlement.TokenID, h.leg.Settlement.OperationID,
			p.ChannelID, p.CredentialSHA256, p.WirePath, p)
		return err
	}
	runConcurrent := func(pair [2]hold, action func(hold) error) [2]error {
		var results [2]chan error
		start := make(chan struct{})
		for i, h := range pair {
			results[i] = make(chan error, 1)
			go func(h hold, done chan<- error) { <-start; done <- action(h) }(h, results[i])
		}
		close(start)
		return [2]error{<-results[0], <-results[1]}
	}
	countAttempts := func(want int64) {
		var attempts int64
		require.NoError(t, db.Model(&ZTAPIRequestAttempt{}).Count(&attempts).Error)
		require.Equal(t, want, attempts)
	}
	first := newHold("zt-claude-opus-4.6", 1_000_001)
	second := newHold("zt-kimi-k2.5", 1_000_001)
	oversized := newHold("zt-claude-sonnet-4.6", 1)
	oversized.leg.Native.OutboundBytes++
	require.ErrorIs(t, reserve(oversized), ErrZTAPISettlementInvalid)
	require.True(t, first.p.ValidAt(time.Now()))
	if first.p.IsRC40VisionMetering() {
		prior := ZTAPIWorkbenchTask{ID: uuid.NewString(), UserID: input.UserID, Model: first.p.PublicModel,
			LimitQuota: budget, PilotBatchID: "b93ad48a-66c4-43bf-b871-d463f223c4f9"}
		require.NoError(t, db.Create(&prior).Error)
		require.ErrorIs(t, reserve(first), ErrZTAPISettlementConflict, "prior V2 identity cannot reserve in V3")
		require.NoError(t, db.Delete(&prior).Error)
		bad := first.p
		bad.MaxRequests--
		require.False(t, bad.ValidAt(time.Now()))
		bad = first.p
		bad.QAGroup = "test"
		require.False(t, bad.ValidAt(time.Now()))
	}
	for _, mutate := range []func(*ZTAPIWorkbenchPilotPolicy){
		func(p *ZTAPIWorkbenchPilotPolicy) { p.BudgetQuota++ }, func(p *ZTAPIWorkbenchPilotPolicy) { p.MaxRequests++ },
		func(p *ZTAPIWorkbenchPilotPolicy) { p.BatchID = ZTAPIWorkbenchRC39VisionBatchID },
		func(p *ZTAPIWorkbenchPilotPolicy) { p.UpstreamOrigin = ZTAPIWorkbenchXcloudOrigin },
		func(p *ZTAPIWorkbenchPilotPolicy) {
			p.PublicModel, p.SourceModel, p.UpstreamModel, p.WirePath = "zt-gpt-6.1-sol", "gpt-6.1-sol", "gpt-6.1-sol-hc", ZTAPIWorkbenchHubResponsesPath
		},
		func(p *ZTAPIWorkbenchPilotPolicy) { p.RC39VisionMetering = false },
	} {
		bad := first.p
		mutate(&bad)
		require.False(t, bad.ValidAt(time.Now()))
	}
	pair := [2]hold{first, second}
	result := runConcurrent(pair, reserve)
	winner := 0
	if result[0] != nil {
		winner = 1
	}
	require.NoError(t, result[winner])
	require.ErrorIs(t, result[1-winner], ErrZTAPIWorkbenchBudget)
	countAttempts(0)

	accepted := pair[winner]
	legacy := accepted.p
	legacy.BatchID, legacy.PolicySHA256, legacy.BudgetQuota = ZTAPIWorkbenchRC39VisionBatchID, strings.Repeat("b", 64), 250000
	require.ErrorIs(t, claim(accepted, legacy), ErrZTAPISettlementConflict, "V1 cannot claim a V2 hold")
	if accepted.p.IsRC40VisionMetering() {
		legacy.BatchID, legacy.BudgetQuota = "b93ad48a-66c4-43bf-b871-d463f223c4f9", budget
		require.True(t, legacy.ValidAt(time.Now()))
		require.ErrorIs(t, claim(accepted, legacy), ErrZTAPISettlementConflict, "V2 cannot claim a V3 hold")
		require.NoError(t, db.Model(&User{}).Where("id = ?", input.UserID).Update("username", "wrong-qa").Error)
		require.ErrorIs(t, claim(accepted, accepted.p), ErrZTAPISettlementConflict, "renamed account cannot dispatch V3")
		require.NoError(t, db.Model(&User{}).Where("id = ?", input.UserID).Update("username", username).Error)
	}
	wrongConfig := accepted.p
	wrongConfig.PolicySHA256 = legacy.PolicySHA256
	require.ErrorIs(t, claim(accepted, wrongConfig), ErrZTAPISettlementConflict, "V2 cannot mix immutable batch configurations")
	countAttempts(0)

	duplicate := newHold(accepted.p.PublicModel, 999_999)
	require.NoError(t, reserve(duplicate))
	duplicatePair := [2]hold{accepted, duplicate}
	result = runConcurrent(duplicatePair, func(h hold) error { return claim(h, h.p) })
	winner = 0
	if result[0] != nil {
		winner = 1
	}
	require.NoError(t, result[winner])
	require.ErrorIs(t, result[1-winner], ErrZTAPIWorkbenchPilotLimit)
	countAttempts(1)
	_, err := ReleaseZTAPIRequestSettlement(duplicatePair[1-winner].leg.Settlement.OperationID)
	require.NoError(t, err)
	claimed := duplicatePair[winner].leg.Settlement
	_, err = FinalizeZTAPIRequestSettlement(claimed.OperationID, 1, `{"input":1}`, `[{"dimension":"input_tokens","units":"1","unit_quota":"1","charged_quota":1}]`)
	require.NoError(t, err)
	other := pair[1-winner].p.PublicModel
	if other == claimed.PublicModel {
		other = "zt-claude-sonnet-4.6"
	}
	remaining := budget - claimed.ReservedQuota
	require.ErrorIs(t, reserve(newHold(other, remaining+1)), ErrZTAPIWorkbenchBudget)
	countAttempts(1)
	exact := newHold(other, remaining)
	require.NoError(t, reserve(exact))
	require.NoError(t, claim(exact, exact.p))
	require.ErrorIs(t, reserve(newHold("zt-claude-opus-4.7", 1)), ErrZTAPIWorkbenchBudget)
	countAttempts(2)
}
