package model

import (
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestZTAPIWorkbenchRC40VisionV4SupplementCumulativeReservations(t *testing.T) {
	db, input := setupZTAPISettlement(t)
	require.NoError(t, db.AutoMigrate(&ZTAPIWorkbenchTask{}, &ZTAPIWorkbenchPilotSpend{}, &ZTAPIRequestAttempt{}))
	oldUnit := common.QuotaPerUnit
	common.QuotaPerUnit = 500000
	t.Cleanup(func() { common.QuotaPerUnit = oldUnit })
	const budget, funds = 125000, 250000
	expires := time.Now().Add(5 * time.Minute).Unix()
	require.NoError(t, db.Model(&User{}).Where("id = ?", input.UserID).Updates(map[string]any{
		"quota": funds, "group": "default", "username": "rc40vdf4facd81c"}).Error)

	type hold struct {
		task string
		p    ZTAPIWorkbenchPilotPolicy
		leg  ZTAPIWorkbenchLeg
	}
	newHold := func(public string, quota int64) hold {
		spec, wire, ok := rc39VisionRoute(public)
		require.True(t, ok)
		p := ZTAPIWorkbenchPilotPolicy{BatchID: "df4facd8-1c6c-4da1-91b5-5b368a2a7b5d", PolicySHA256: strings.Repeat("a", 64),
			ExpiresAt: expires, MaxRequests: 2, BudgetQuota: budget, UserID: input.UserID, QAGroup: "default", ChannelID: spec.ChannelID,
			PublicModel: public, Native: true, WirePath: wire, UpstreamModel: spec.UpstreamModel, SourceModel: spec.SourceModel,
			UpstreamOrigin: spec.Origin, CredentialSHA256: strings.Repeat("c", 64), ProbeBodySHA256: common.HashZTAPIKey(public), RC39VisionMetering: true}
		key := Token{UserId: input.UserID, Name: "workbench-r37-" + uuid.NewString(), KeyHash: common.HashZTAPIKey(uuid.NewString()),
			Status: common.TokenStatusEnabled, WorkbenchOnly: true, ExpiredTime: expires, ModelLimitsEnabled: true,
			ModelLimits: public, RemainQuota: funds}
		require.NoError(t, db.Create(&key).Error)
		row := input
		row.PublicModel, row.TokenID = public, key.Id
		task := uuid.NewString()
		leg := workbenchTestLeg(row, task, "main", quota)
		leg.Native = &ZTAPIWorkbenchNativeBounds{BodySHA256: p.ProbeBodySHA256, OutboundBytes: 25000, MaxOutput: 1024, ImageInputTokens: 8192}
		return hold{task, p, leg}
	}
	reserve := func(h hold) error {
		_, err := BeginZTAPIWorkbenchBatch(h.task, budget, []ZTAPIWorkbenchLeg{h.leg}, h.p)
		return err
	}
	claim := func(h hold) error {
		_, err := ClaimZTAPIWorkbenchNativeAttempt(h.task, input.UserID, h.leg.Settlement.TokenID, h.leg.Settlement.OperationID,
			h.p.ChannelID, h.p.CredentialSHA256, h.p.WirePath, h.p)
		return err
	}
	first := newHold("zt-claude-sonnet-5.5", 70000)
	second := newHold("zt-kimi-k2.5", 55000)
	over := newHold("zt-kimi-k2.5", 55001)
	for _, p := range []ZTAPIWorkbenchPilotPolicy{first.p, second.p} {
		require.True(t, p.ValidAt(time.Now()))
		oldQA := p
		oldQA.UserID = 264
		require.False(t, oldQA.ValidAt(time.Now()))
	}
	require.NoError(t, reserve(first))
	require.NoError(t, reserve(first), "exact in-flight reserve retry is idempotent")
	require.ErrorIs(t, reserve(over), ErrZTAPIWorkbenchBudget)
	_, err := ReleaseZTAPIRequestSettlement(first.leg.Settlement.OperationID)
	require.NoError(t, err)
	var wallet User
	require.NoError(t, db.Select("quota").Where("id = ?", input.UserID).Take(&wallet).Error)
	require.Equal(t, funds, wallet.Quota, "released hold is not a wallet charge")
	require.ErrorIs(t, reserve(first), ErrZTAPIWorkbenchPilotLimit)
	require.ErrorIs(t, reserve(newHold(first.p.PublicModel, 1)), ErrZTAPIWorkbenchPilotLimit)
	require.ErrorIs(t, claim(first), ErrZTAPISettlementConflict)

	start := make(chan struct{})
	results := [2]chan error{make(chan error, 1), make(chan error, 1)}
	go func() { <-start; results[0] <- reserve(over) }()
	go func() { <-start; results[1] <- reserve(second) }()
	close(start)
	retOver, retSecond := <-results[0], <-results[1]
	// If the exact hold wins first, the over-budget request loses its route slot.
	if retOver != ErrZTAPIWorkbenchBudget {
		require.ErrorIs(t, retOver, ErrZTAPIWorkbenchPilotLimit)
	}
	require.NoError(t, retSecond)
	var attempts int64
	require.NoError(t, db.Model(&ZTAPIRequestAttempt{}).Count(&attempts).Error)
	require.Zero(t, attempts)
	require.NoError(t, claim(second))
	require.ErrorIs(t, claim(second), ErrZTAPISettlementConflict)
	require.NoError(t, db.Model(&ZTAPIRequestAttempt{}).Count(&attempts).Error)
	require.EqualValues(t, 1, attempts)

	var batch ZTAPIWorkbenchPilotSpend
	require.NoError(t, db.Where("id = ?", first.p.BatchID).Take(&batch).Error)
	require.JSONEq(t, `[{"settlement_id":1,"reserve_quota":70000,"public_model":"zt-claude-sonnet-5.5","attempt_claimed":false},
		{"settlement_id":2,"reserve_quota":55000,"public_model":"zt-kimi-k2.5","attempt_claimed":true}]`, batch.ClaimsJSON)
}
