package service

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	rc "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/stretchr/testify/require"
)

func guardFixture(t *testing.T) (*rc.ZTAPIPublicationSnapshot, rc.ZTAPIUsageDimensionResult) {
	name := "claude-haiku-5-5"
	public, provider, protocol, err := model.ZTAPIXcloudPublicIdentity20261128(name)
	require.NoError(t, err)
	c := model.ZTAPIModelConfig{ID: 140, SourceModel: name, PublicName: &public, ProviderFamily: provider, Protocol: protocol, EnabledGroups: `["default"]`}
	parent, err := model.BuildZTAPIXcloudPriceSource20261128(c, "claude-max", 1, "")
	require.NoError(t, err)
	parent.ID, parent.Version = 1904, 3
	s, err := model.BuildZTAPITokenQuotaGuardSourceV1(c, parent, 4, 1)
	require.NoError(t, err)
	p, err := model.BuildZTAPIModelPricePreview(&s)
	require.NoError(t, err)
	return &rc.ZTAPIPublicationSnapshot{PricePolicy: types.ZTAPITokenQuotaGuardPolicyV1, GuardSnapshotID: 3001, PublicationID: 140, Version: 4, PriceSourceID: 3002, PriceSourceVersion: 4, PublicName: public, SourceModel: name, Modality: "text", AllowedGroups: []string{"default"}, AuthorizedGroup: "default", AllowedChannelIDs: []int{4}, SaleMultiplier: "1", BillingDimensions: p.BillingDimensions, SaleUSD: p.SaleUSD, TokenPriceRulesJSON: s.TokenPriceRulesJSON},
		rc.ZTAPIUsageDimensionResult{Managed: true, Dimensions: []rc.ZTAPIUsageDimension{{Dimension: "input_tokens", Unit: "token", Quantity: 16, QuoteState: rc.ZTAPIQuoteStateQuoted, UnitPriceUSD: "0.0000000637"}, {Dimension: "output_tokens", Unit: "token", Quantity: 4, QuoteState: rc.ZTAPIQuoteStateQuoted, UnitPriceUSD: "0.0000003182"}}}
}

func TestTokenQuotaGuardSettlementIsolation(t *testing.T) {
	s, u := guardFixture(t)
	q, d, err := calculateZTAPIFrozenCharge(s, 4, u)
	require.NoError(t, err)
	require.Equal(t, 2, q)
	require.EqualValues(t, 2, d[0].ChargedQuota+d[1].ChargedQuota)
	q, _, err = calculateZTAPIFrozenCharge(s, 4, rc.ZTAPIUsageDimensionResult{Managed: true})
	require.NoError(t, err)
	require.Zero(t, q)
	_, _, err = calculateZTAPIFrozenCharge(s, 7, u)
	require.Error(t, err)
	for _, change := range []func(*rc.ZTAPIPublicationSnapshot){func(a *rc.ZTAPIPublicationSnapshot) { a.AuthorizedGroup = "vip" }, func(a *rc.ZTAPIPublicationSnapshot) { a.SaleMultiplier = "0.9" }, func(a *rc.ZTAPIPublicationSnapshot) { a.GuardSnapshotID = 0 }} {
		bad := s.Clone()
		change(bad)
		_, _, err = calculateZTAPIFrozenCharge(bad, 4, u)
		require.Error(t, err)
	}
	old := s.Clone()
	old.PricePolicy = types.ZTAPIXcloudPricePolicy20261128
	q, _, err = calculateZTAPIFrozenCharge(old, 4, u)
	require.NoError(t, err)
	require.Equal(t, 1, q)
}

func TestTokenQuotaGuardPendingReplayUsesHistoricalScale(t *testing.T) {
	s, _ := guardFixture(t)
	parent, submission := attemptBillingPriceFixture(t)
	raw, err := common.Marshal(s)
	require.NoError(t, err)
	parent.PriceSnapshotJSON, parent.PublicModel, parent.Status = string(raw), s.PublicName, model.ZTAPISettlementPending
	submission.ChannelID = 4
	submission.Usage = []model.ZTAPIAttemptBillingQuantity{{Dimension: "input_tokens", Quantity: 16}, {Dimension: "output_tokens", Quantity: 4}}
	old := common.QuotaPerUnit
	defer func() { common.QuotaPerUnit = old }()
	common.QuotaPerUnit = 1000000
	priced, err := PriceZTAPIAttemptBilling(parent, submission)
	require.NoError(t, err)
	require.Equal(t, 2, priced.ConsumeLog.Quota)
	parent.Status = model.ZTAPISettlementSettled
	parent.FinalAttempt = 2
	_, err = PriceZTAPIAttemptBilling(parent, submission)
	require.Error(t, err)
}
