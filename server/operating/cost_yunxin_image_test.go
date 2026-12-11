package operating

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/types"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

func TestYunxinNativeImageQuotedCost(t *testing.T) {
	const policy = string(model.ZTAPIPricePolicyYunxinImage20261211)
	const sourceModel = "gpt-image-2"
	contract := types.ZTAPIMediaPriceContract{Version: 1, Modality: "image"}
	legacy := types.ZTAPIMediaPriceContract{Version: 1, Modality: "image"}
	for _, cell := range []struct{ bucket, cost, sale, oldCost, oldSale string }{
		{"text_input", "2.0271493213", "3.9", "1.2", "2"},
		{"text_cached_input", "0.5067873304", "0.975", "0.3", "0.5"},
		{"image_input", "3.2434389141", "6.24", "3", "5"},
		{"image_cached_input", "0.8108597286", "1.56", "0.6", "1"},
		{"image_output", "12.1628959277", "23.4", "12", "20"},
	} {
		rule := types.ZTAPIMediaPriceRule{
			ID: cell.bucket, Conditions: map[string]string{"token_bucket": cell.bucket},
			BillingUnit: types.ZTAPIMediaBillingUnitUSDPerMillionTokens,
			CostUSD:     map[string]string{cell.bucket: cell.cost},
			SaleUSD:     map[string]string{cell.bucket: cell.sale},
			SourceCells: map[string]string{cell.bucket: "D18"},
		}
		contract.Rules = append(contract.Rules, rule)
		rule.CostUSD = map[string]string{cell.bucket: cell.oldCost}
		rule.SaleUSD = map[string]string{cell.bucket: cell.oldSale}
		rule.SourceCells = map[string]string{cell.bucket: "A1"}
		legacy.Rules = append(legacy.Rules, rule)
	}
	raw, err := common.Marshal(contract)
	require.NoError(t, err)
	frozenMatrix, err := types.CanonicalizeZTAPIMediaPriceContract(string(raw))
	require.NoError(t, err)
	changedMatrix, err := common.Marshal(legacy)
	require.NoError(t, err)
	require.NoError(t, types.ValidateZTAPIMediaPriceContract(string(changedMatrix)))

	snapshot := func(matrix, pricePolicy string) string {
		t.Helper()
		raw, err := common.Marshal(map[string]any{
			"PriceSourceID": 12, "SourceModel": sourceModel, "Modality": "image", "AllowedChannelIDs": []int{2},
			"PricePolicy": pricePolicy, "MediaPriceContractJSON": matrix,
		})
		require.NoError(t, err)
		return string(raw)
	}
	source := model.ZTAPIModelPriceSource{
		ID: 12, SourceModel: sourceModel, PricePolicy: policy, Currency: "CNY",
		PlatformCNYPerUnit: "6.63", UpstreamCNYPerUSD: "6.72", MediaPriceContractJSON: string(raw),
	}
	dims, err := common.Marshal([]model.ZTAPISupplierRefundDimension{
		{Dimension: "image_output", Units: "1000", UnitQuota: "11.7", ChargedQuota: 11700},
		{Dimension: "text_input", Units: "10000", UnitQuota: "1.95", ChargedQuota: 19500},
	})
	require.NoError(t, err)
	request := model.ZTAPIRequestSettlement{
		Status: model.ZTAPISettlementSettled, ChargedQuota: 31200, PriceSnapshotJSON: snapshot(frozenMatrix, policy),
		ChargeDimensionsJSON: string(dims),
	}
	factor := decimal.RequireFromString("0.5")
	for _, tc := range []struct{ name, matrix string }{
		{"matched frozen matrix", frozenMatrix}, {"without frozen matrix", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := request
			s.PriceSnapshotJSON = snapshot(tc.matrix, policy)
			q := quotedCost(s, &source, "Yunxin", &factor, 2)
			require.True(t, q.present)
			require.True(t, q.upper)
			require.Equal(t, "0.0324343891407", q.value.String())
		})
	}
	for _, tc := range []struct {
		name   string
		mutate func(*model.ZTAPIRequestSettlement, *model.ZTAPIModelPriceSource)
	}{
		{"wrong source ID", func(_ *model.ZTAPIRequestSettlement, p *model.ZTAPIModelPriceSource) { p.ID++ }},
		{"wrong source model", func(_ *model.ZTAPIRequestSettlement, p *model.ZTAPIModelPriceSource) { p.SourceModel += "-other" }},
		{"historical source policy", func(_ *model.ZTAPIRequestSettlement, p *model.ZTAPIModelPriceSource) {
			p.PricePolicy = "enterprise_40_margin"
		}},
		{"missing frozen policy", func(s *model.ZTAPIRequestSettlement, _ *model.ZTAPIModelPriceSource) {
			s.PriceSnapshotJSON = snapshot(frozenMatrix, "")
		}},
		{"different frozen matrix", func(s *model.ZTAPIRequestSettlement, _ *model.ZTAPIModelPriceSource) {
			s.PriceSnapshotJSON = snapshot(string(changedMatrix), policy)
		}},
		{"invalid frozen matrix", func(s *model.ZTAPIRequestSettlement, _ *model.ZTAPIModelPriceSource) {
			s.PriceSnapshotJSON = snapshot(`{}`, policy)
		}},
		{"pending settlement", func(s *model.ZTAPIRequestSettlement, _ *model.ZTAPIModelPriceSource) {
			s.Status = model.ZTAPISettlementPending
		}},
		{"per-image charge", func(s *model.ZTAPIRequestSettlement, _ *model.ZTAPIModelPriceSource) {
			s.ChargeDimensionsJSON = `[{"dimension":"images","units":"1"}]`
		}},
		{"duplicate bucket", func(s *model.ZTAPIRequestSettlement, _ *model.ZTAPIModelPriceSource) {
			s.ChargeDimensionsJSON = `[{"dimension":"text_input","units":"1"},{"dimension":"text_input","units":"2"}]`
		}},
		{"fractional token", func(s *model.ZTAPIRequestSettlement, _ *model.ZTAPIModelPriceSource) {
			s.ChargeDimensionsJSON = `[{"dimension":"image_output","units":"1.5"}]`
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, p := request, source
			tc.mutate(&s, &p)
			require.False(t, quotedCost(s, &p, "Yunxin", nil, 2).present)
		})
	}
	require.False(t, quotedCost(request, &source, "Xcloud", nil, 2).present)
	require.False(t, quotedCost(request, &source, "Yunxin", nil, 4).present)
}
