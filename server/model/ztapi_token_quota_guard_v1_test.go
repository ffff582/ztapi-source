package model

import (
	"slices"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func guardParent(t *testing.T, name string) (ZTAPIModelConfig, ZTAPIModelPriceSource) {
	t.Helper()
	s := r54CandidateScopes[name]
	public, provider, protocol, err := ZTAPIXcloudPublicIdentity20261128(name)
	require.NoError(t, err)
	c := ZTAPIModelConfig{ID: s.config, SourceModel: name, PublicName: &public, ProviderFamily: provider, Protocol: protocol, EnabledGroups: `["default"]`, Version: 1, ImageRatio: 1, AudioRatio: 1, AudioCompletionRatio: 1}
	parent, err := BuildZTAPIXcloudPriceSource20261128(c, s.group, 9, "")
	require.NoError(t, err)
	parent.ID, parent.Version = s.parent, 1
	return c, parent
}

func TestTokenQuotaGuardPublicScope(t *testing.T) {
	for name, scope := range r54CandidateScopes {
		c, parent := guardParent(t, name)
		s, err := BuildZTAPITokenQuotaGuardSourceV1(c, parent, scope.channel, 9)
		require.NoError(t, err)
		preview, err := BuildZTAPIModelPricePreview(&s)
		require.NoError(t, err)
		p := ZTAPIRuntimePublication{PricePolicy: s.PricePolicy, Modality: ZTAPIModalityText, ModelConfigID: c.ID, SnapshotID: 3400, PriceSourceID: 3300, PriceSourceVersion: s.Version, Version: 3,
			SourceModel: name, PublicName: c.PublicNameValue(), Groups: c.Groups(), AllowedChannelIDs: []int{scope.channel}, SaleMultiplier: s.SaleMultiplier, BillingDimensions: preview.BillingDimensions, SaleUSD: preview.SaleUSD, TokenPriceRulesJSON: s.TokenPriceRulesJSON}
		require.True(t, ztapiPublicTokenQuotaGuardEligible(p), name)
		for _, mutate := range []func(*ZTAPIRuntimePublication){
			func(x *ZTAPIRuntimePublication) { x.SnapshotID = 0 }, func(x *ZTAPIRuntimePublication) { x.PriceSourceID = parent.ID }, func(x *ZTAPIRuntimePublication) { x.ModelConfigID++ },
			func(x *ZTAPIRuntimePublication) { x.PricePolicy = parent.PricePolicy }, func(x *ZTAPIRuntimePublication) { x.TokenPriceRulesJSON = parent.TokenPriceRulesJSON },
			func(x *ZTAPIRuntimePublication) { x.AllowedChannelIDs = []int{scope.channel, 5} }, func(x *ZTAPIRuntimePublication) { x.Groups = []string{"default", "vip"} },
			func(x *ZTAPIRuntimePublication) { x.SaleMultiplier = "0.5" }, func(x *ZTAPIRuntimePublication) { x.SaleUSD = nil }, func(x *ZTAPIRuntimePublication) { x.Modality = "image" },
		} {
			bad := p
			mutate(&bad)
			require.False(t, ztapiPublicTokenQuotaGuardEligible(bad), name)
		}
		old := common.QuotaPerUnit
		func() {
			defer func() { common.QuotaPerUnit = old }()
			common.QuotaPerUnit = 1000000
			require.False(t, ztapiPublicTokenQuotaGuardEligible(p))
		}()
	}
}

func TestTokenQuotaGuardStageAndPublish(t *testing.T) {
	f := setupXcloudCost20261128(t, "gpt-6-astra", "gpt-plus", 7)
	c, parent := guardParent(t, "gpt-6.2-sol")
	preview, err := BuildZTAPIModelPricePreview(&parent)
	require.NoError(t, err)
	require.NoError(t, applyZTAPICommercialPreview(&c, preview))
	require.NoError(t, f.f.db.Create(&c).Error)
	require.NoError(t, f.f.db.Create(&parent).Error)
	req := ZTAPIXcloudStage20261128{ConfigID: c.ID, Version: c.Version, SourceID: parent.ID, SourceModel: c.SourceModel, Group: parent.SpendTier, ChannelID: 7, OrderRounding: types.ZTAPIOrderRoundingTokenQuotaGuardV1}
	stage, err := StageZTAPIXcloud20261128(9, req, []string{c.SourceModel}, time.Now())
	require.NoError(t, err)
	require.False(t, stage.Config.Published)
	require.Greater(t, stage.Source.ID, parent.ID)
	_, err = StageZTAPIXcloud20261128(9, req, []string{c.SourceModel}, time.Now())
	require.Error(t, err)
	v := f.f.verification
	v.ID, v.ModelConfigID, v.ChannelID, v.VerifiedAt = 0, c.ID, 7, common.GetTimestamp()
	require.NoError(t, f.f.db.Create(&v).Error)
	pub := ZTAPIXcloudPublish20261128{ConfigID: c.ID, Version: stage.Config.Version, SourceID: stage.Source.ID, VerificationID: v.ID}
	_, err = ApplyZTAPIXcloudPublication20261128(9, pub, func(*gorm.DB) error { return nil })
	require.ErrorContains(t, err, "protected")
	envelopes := xcloudCostUsage20261128(t, stage.Source, 7, v.ID)
	_, err = ApplyZTAPIXcloudPublicationWithCost20261128(t.Context(), 9, pub, envelopes, f.install(t))
	require.ErrorContains(t, err, "whole-order")
	for k, e := range envelopes {
		e.OrderCostBoundReference = "offline-fixture/verified-whole-order-supplier-terms"
		envelopes[k] = e
	}
	snap, err := ApplyZTAPIXcloudPublicationWithCost20261128(t.Context(), 9, pub, envelopes, f.install(t))
	require.NoError(t, err)
	rows, err := loadZTAPIQuotedPublications(f.f.db)
	require.NoError(t, err)
	require.True(t, slices.ContainsFunc(rows, func(p ZTAPIRuntimePublication) bool {
		return p.SnapshotID == snap.ID && p.PriceSourceID == stage.Source.ID && ztapiPublicTokenQuotaGuardEligible(p)
	}))
	var original ZTAPIModelPriceSource
	require.NoError(t, f.f.db.First(&original, parent.ID).Error)
	require.Equal(t, parent.TokenPriceRulesJSON, original.TokenPriceRulesJSON)
	require.Equal(t, parent.PricePolicy, original.PricePolicy)
}

func TestTokenQuotaGuardRefundResidual(t *testing.T) {
	require.Error(t, validateGuardAllocation(`{"PricePolicy":"legacy"}`, `[{"order_rounding_quota":1}]`, 2))
	d := ZTAPISupplierRefundDimension{Dimension: "output_tokens", Units: "3", UnitQuota: "0.6", ChargedQuota: 3, TokenChargedQuota: 3, OrderRoundingQuota: 1}
	partial, err := planZTAPISupplierRefund(3, 3, []ZTAPISupplierRefundDimension{d}, nil, "partial", []ZTAPISupplierRefundUnits{{"output_tokens", "2"}})
	require.NoError(t, err)
	require.EqualValues(t, 1, partial.Quota)
	full, err := planZTAPISupplierRefund(3, 3, []ZTAPISupplierRefundDimension{d}, partial.Progress, "full", nil)
	require.NoError(t, err)
	require.EqualValues(t, 2, full.Quota)
	d.OrderRoundingQuota = 0
	_, err = planZTAPISupplierRefund(3, 3, []ZTAPISupplierRefundDimension{d}, nil, "full", nil)
	require.Error(t, err)
}
