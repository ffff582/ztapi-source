package model

import (
	"testing"

	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

func TestYunxinFullCostGuardPriceSourcesAndRepricingSkip20261210(t *testing.T) {
	for _, tc := range []struct {
		source    string
		public    string
		upstream  string
		wantIn    string
		wantOut   string
		cacheMode string
	}{
		{"claude-fable-5", "zt-claude-fable-5", "claude-fable-5-hc", "13.0000000000", "65.0000000000", ZTAPIFableCashFloorCacheWriteMode},
		{"claude-haiku-4-5-20251001", "zt-claude-haiku-4.5", "claude-haiku-4-5-20251001-hc", "1.3000000000", "6.5000000000", ""},
	} {
		src, err := BuildZTAPIYunxinFullCostGuardPriceSource20261210(tc.source, 1)
		require.NoError(t, err)
		src.ID = 9001

		require.NoError(t, ValidateZTAPIModelPriceSource(&src))
		require.NoError(t, ValidateZTAPIQuotationIdentity(tc.source, tc.public, ZTAPIProtocolOpenAICompatible, ZTAPIProviderAnthropic, src.SourceDocumentChecksum))

		keep, err := ztapiLegacyRepricingPreservesSource(nil, &src)
		require.NoError(t, err)
		require.True(t, keep, "daily FX repricing must skip controlled Yunxin full-cost guard")

		preview, err := BuildZTAPIModelPricePreview(&src)
		require.NoError(t, err)
		require.Equal(t, tc.wantIn, preview.InputSaleUSDPerMillion)
		require.Equal(t, tc.wantOut, preview.OutputSaleUSDPerMillion)
		require.NoError(t, ztapiPreviewKeepsMinimumMargin(preview))

		require.NoError(t, ValidateZTAPIYunxinFullCostGuardRoute20261210(tc.source, 2, "https://ai.yunxinapi.com/hub", tc.upstream))
		require.Error(t, ValidateZTAPIYunxinFullCostGuardRoute20261210(tc.source, 4, "https://www.xcloudtoken.com", tc.source))
		require.Error(t, ValidateZTAPIYunxinFullCostGuardRoute20261210(tc.source, 2, "https://ai.yunxinapi.com/hub", tc.source))

		cfg := ZTAPIModelConfig{ID: src.ModelConfigID, SourceModel: tc.source}
		require.NoError(t, applyZTAPICommercialPreview(&cfg, preview))
		snap := ZTAPIModelPublicationSnapshot{
			ID:                    7001,
			ModelConfigID:         src.ModelConfigID,
			ModelVersion:          10,
			SourceModel:           tc.source,
			PublicName:            tc.public,
			ProviderFamily:        ZTAPIProviderAnthropic,
			Protocol:              ZTAPIProtocolOpenAICompatible,
			PriceSourceID:         src.ID,
			PricePolicy:           src.PricePolicy,
			SaleMultiplier:        src.SaleMultiplier,
			TokenPriceRulesJSON:   src.TokenPriceRulesJSON,
			AllowedChannelIDs:     "[2]",
			CacheWritePricingMode: tc.cacheMode,
			InputPricePerMillion:  cfg.InputPricePerMillion,
			OutputPricePerMillion: cfg.OutputPricePerMillion,
			CacheReadRatio:        cfg.CacheReadRatio,
			CacheCreationRatio:    cfg.CacheCreationRatio,
			CacheCreation5mRatio:  cfg.CacheCreation5mRatio,
			CacheCreation1hRatio:  cfg.CacheCreation1hRatio,
		}
		require.NoError(t, validateZTAPICashSnapshotMode20261030(&src, &snap))
		require.NoError(t, ztapiValidateYunxinFullCostGuardSnapshot20261210(&src, &snap))

		// Verify every dimension clears both USDT 10% referral price gate and CNY referral margin gate (7 CNY/U, 5% fee, 6.8 FX).
		rawCosts := ztapiPriceSourceValues(&src)
		platform := decimal.RequireFromString(src.PlatformCNYPerUnit)
		var items []ZTAPIReferralPriceGateItem
		var keys []string
		for dim, saleRaw := range preview.SaleUSD {
			costUSD := decimal.RequireFromString(rawCosts[dim]).Div(platform).Round(10)
			key := tc.source + "/openai_compatible/channel:2/tier:1/" + dim
			keys = append(keys, key)
			items = append(items, ZTAPIReferralPriceGateItem{
				Key:                    key,
				CustomerRevenue:        saleRaw,
				SupplierCostUpperBound: costUSD.StringFixed(10),
				UsageUpperBound:        "1",
				BonusRate:              "0.05",
				GroupMultiplier:        "1",
				CashMultiplier:         "1",
				PlatformFee:            "0",
				Evidence:               "test",
				ModelMappingKnown:      true,
				CostKnown:              true,
				UsageKnown:             true,
				PlatformFeeKnown:       true,
			})
		}
		gate := ZTAPIReferralPriceGateInput{
			CatalogComplete: true,
			CatalogEvidence: "unit-test",
			RequiredKeys:    keys,
			Items:           items,
		}
		report, err := EvaluateZTAPIReferralPriceGate(gate)
		require.NoError(t, err)
		require.True(t, report.Allowed, "blocked: %v", report.BlockedReasons)

		cnyPolicy := ZTAPICNYReferralPolicy{
			CNYPerUnit: "7",
			FeeBPS:     map[string]int{"alipay": 500, "wxpay": 500},
		}
		margin, err := EvaluateZTAPICNYReferralMargin(gate, cnyPolicy, decimal.RequireFromString("6.8"))
		require.NoError(t, err)
		require.True(t, margin.GreaterThanOrEqual(decimal.RequireFromString("0.10")), "margin=%s", margin)
	}
}

func TestSupplementalOfficialBenchmarksForGPT6AstraAndHaiku45_20261210(t *testing.T) {
	astra := ZTAPIPublicCatalogItem{
		ModelName: "zt-gpt-6-astra",
		TokenPriceRules: []ZTAPIPublicTokenPriceRule{
			{
				Conditions: []string{"输入长度≤272K"},
				SaleUSD:    map[string]string{"input_tokens": "7.8", "cache_read": "0.78", "cache_write": "9.75", "output_tokens": "39"},
			},
			{
				Conditions: []string{"输入长度>272K"},
				SaleUSD:    map[string]string{"input_tokens": "15.6", "cache_read": "1.56", "cache_write": "19.5", "output_tokens": "58.5"},
			},
		},
	}
	applyZTAPIVerifiedOfficialReferenceFallback("gpt-6-astra", &astra)
	require.NotNil(t, astra.OfficialReference)
	require.Equal(t, "10", astra.TokenPriceRules[0].OfficialUSD["input_tokens"])
	require.Equal(t, "50", astra.TokenPriceRules[0].OfficialUSD["output_tokens"])
	require.Equal(t, "20", astra.TokenPriceRules[1].OfficialUSD["input_tokens"])
	require.Equal(t, "75", astra.TokenPriceRules[1].OfficialUSD["output_tokens"])

	haiku := ZTAPIPublicCatalogItem{
		ModelName: "zt-claude-haiku-4.5",
		TokenPriceRules: []ZTAPIPublicTokenPriceRule{
			{
				Conditions: []string{},
				SaleUSD:    map[string]string{"input_tokens": "0.78", "cache_read": "0.078", "cache_write_5m": "0.975", "cache_write_1h": "1.56", "output_tokens": "3.9"},
			},
		},
	}
	applyZTAPIVerifiedOfficialReferenceFallback("claude-haiku-4-5-20251001", &haiku)
	require.NotNil(t, haiku.OfficialReference)
	require.Equal(t, "1", haiku.TokenPriceRules[0].OfficialUSD["input_tokens"])
	require.Equal(t, "5", haiku.TokenPriceRules[0].OfficialUSD["output_tokens"])
}
