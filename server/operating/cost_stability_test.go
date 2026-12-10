package operating

import (
	"testing"

	"github.com/QuantumNous/new-api/model"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

func TestZTAPIStability20261211OperatingQuoteUsesFinalChannel(t *testing.T) {
	request := model.ZTAPIRequestSettlement{
		PriceSnapshotJSON:    `{"PriceSourceID":11,"xcloud_cost_source_id":21,"SourceModel":"claude-fable-5-1","Modality":"text","AllowedChannelIDs":[4,2]}`,
		ChargeDimensionsJSON: `[{"dimension":"input_tokens","units":"1000000"}]`,
	}
	y := &model.ZTAPIModelPriceSource{ID: 11, SourceModel: "claude-fable-5-1", Currency: "CNY", InputPerMillion: "7", PlatformCNYPerUnit: "7"}
	x := &model.ZTAPIModelPriceSource{ID: 21, SourceModel: "claude-fable-5-1", Currency: "USD", InputPerMillion: "2", SpendTier: "claude-max", PricePolicy: string(model.ZTAPIPricePolicyXcloud20261128)}
	factor := decimal.RequireFromString("0.5")
	q := quotedCost(request, y, "Yunxin", &factor, 2)
	require.True(t, q.present)
	require.Equal(t, "1", q.value.StringFixed(0))
	q = quotedCost(request, x, "Xcloud", &factor, 4)
	require.True(t, q.present)
	require.Equal(t, "2", q.value.String()) // The frozen Xcloud quote is already in cash units.
	require.False(t, quotedCost(request, y, "Xcloud", &factor, 4).present)
	require.False(t, quotedCost(request, x, "Xcloud", &factor, 6).present)
	x.SpendTier = "new-vip"
	require.False(t, quotedCost(request, x, "Xcloud", &factor, 4).present)
}
