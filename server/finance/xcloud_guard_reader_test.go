package finance

import (
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func TestTokenQuotaGuardReaderRetainsHistoricalEstimates(t *testing.T) {
	db := readerSnapshotFixture(t)
	require.NoError(t, db.AutoMigrate(&model.ZTAPIModelPriceSource{}))
	name := "claude-haiku-5-5"
	public, provider, protocol, err := model.ZTAPIXcloudPublicIdentity20261128(name)
	require.NoError(t, err)
	cfg := model.ZTAPIModelConfig{ID: 140, SourceModel: name, PublicName: &public, ProviderFamily: provider, Protocol: protocol, EnabledGroups: `["default"]`}
	parent, err := model.BuildZTAPIXcloudPriceSource20261128(cfg, "claude-max", 1, "")
	require.NoError(t, err)
	parent.ID, parent.Version, parent.CreatedAt = 1904, 1, model.ZTAPIXcloudQuoteObservedAt20261128+1
	require.NoError(t, db.Create(&parent).Error)
	child, err := model.BuildZTAPITokenQuotaGuardSourceV1(cfg, parent, 4, 1)
	require.NoError(t, err)
	child.ID, child.CreatedAt = 3100, parent.CreatedAt+1
	require.NoError(t, db.Create(&child).Error)
	cutoff := time.Unix(child.CreatedAt+60, 0).UTC()
	future := child
	future.ID, future.CreatedAt = child.ID+1, cutoff.Unix()
	require.NoError(t, db.Create(&future).Error)
	data, err := (&Reader{DB: db, QuotaPerUnit: 500000}).Load(t.Context(), cutoff)
	require.NoError(t, err)
	sources := map[int64]model.ZTAPIModelPriceSource{}
	for _, s := range data.XcloudPriceSources {
		sources[s.ID] = s
	}
	require.Contains(t, sources, parent.ID)
	require.Contains(t, sources, child.ID)
	require.NotContains(t, sources, future.ID)
	for _, source := range []model.ZTAPIModelPriceSource{parent, child} {
		frozen, err := common.Marshal(frozenXcloudSource{SourceModel: name, PublicName: public, PricePolicy: source.PricePolicy, TokenPriceRulesJSON: source.TokenPriceRulesJSON, PublicationID: cfg.ID, PriceSourceID: source.ID, PriceSourceVersion: source.Version, AllowedChannelIDs: []int{4}})
		require.NoError(t, err)
		order := Settlement{PriceSnapshotJSON: string(frozen), PublicModel: public, CreatedAt: cutoff.Add(-time.Second)}
		estimate, err := estimateFrozenXcloudUsage(order, 4, "https://www.xcloudtoken.com", []UsageDimension{{Dimension: "input_tokens", Quantity: 16}, {Dimension: "output_tokens", Quantity: 4}}, sources)
		require.NoError(t, err)
		require.True(t, estimate.IsEstimate)
		require.Equal(t, "0.0000018", estimate.CostUSDT)
		_, err = estimateFrozenXcloudUsage(order, 7, "https://www.xcloudtoken.com", []UsageDimension{{Dimension: "output_tokens", Quantity: 4}}, sources)
		require.Error(t, err)
	}
}
