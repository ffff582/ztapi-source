package model

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/types"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestZTAPIYunxinImagePricesAndPublication20261211(t *testing.T) {
	for _, test := range []struct {
		id            int
		model, public string
	}{{85, "gpt-image-2", "zt-gp-image-2"}, {119, "gpt-image-2.5-flare", "zt-gpt-image-2.5-flare"}, {120, "gpt-image-2.5-sunburst", "zt-gpt-image-2.5-sunburst"}} {
		t.Run(test.model, func(t *testing.T) {
			require.Equal(t, ZTAPIModalityImage, ZTAPIModelModality(test.model))
			source, err := buildZTAPIYunxinImagePrice20261211(test.model, test.id, 1)
			require.NoError(t, err)
			require.NoError(t, ValidateZTAPIModelPriceSource(&source))
			price, err := types.ParseZTAPIMediaPriceContract(source.MediaPriceContractJSON)
			require.NoError(t, err)
			require.Len(t, price.Rules, 5)
			for _, rule := range price.Rules {
				official := decimal.RequireFromString(types.ZTAPIYunxinImageOfficialTokenPrices20261211()[rule.ID])
				require.True(t, official.Mul(decimal.RequireFromString("0.78")).Equal(decimal.RequireFromString(rule.SaleUSD[rule.ID])))
				require.True(t, official.Mul(decimal.RequireFromString("0.40")).Mul(decimal.RequireFromString("6.72")).Div(decimal.RequireFromString("6.63")).RoundCeil(10).Equal(decimal.RequireFromString(rule.CostUSD[rule.ID])))
			}
			_, protocol, err := types.BuildZTAPIYunxinImageProtocol20261211(test.model)
			require.NoError(t, err)
			source.ID = 1
			snapshot := ZTAPIModelPublicationSnapshot{ModelConfigID: test.id, SourceModel: test.model, PublicName: test.public,
				ProviderFamily: ZTAPIProviderOpenAI, Protocol: ZTAPIProtocolOpenAICompatible, AllowedChannelIDs: `[2]`,
				PriceSourceID: 1, PricePolicy: source.PricePolicy, SaleMultiplier: "1", MediaPriceContractJSON: source.MediaPriceContractJSON, ImageProtocolContractJSON: protocol}
			require.NoError(t, validateZTAPIYunxinImageSnapshot20261211(&source, &snapshot))
			snapshot.ImageSaleContractJSON = types.ZTAPIImageSalePartial20261109JSON()
			require.Error(t, validateZTAPIYunxinImageSnapshot20261211(&source, &snapshot))
			snapshot.ImageSaleContractJSON, snapshot.AllowedChannelIDs = "", `[2,4]`
			require.Error(t, validateZTAPIYunxinImageSnapshot20261211(&source, &snapshot))
		})
	}
}

func TestZTAPIYunxinImageExactEvidence20261211(t *testing.T) {
	path := os.Getenv("ZTAPI_TEST_YUNXIN_IMAGE_EVIDENCE")
	if path == "" {
		t.Skip("private upstream evidence is not bundled with public source")
	}
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	stamp := time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)
	proof, err := verifyZTAPIYunxinImageEvidence20261211(raw, stamp)
	require.NoError(t, err)
	require.Len(t, proof, 3)
	_, err = verifyZTAPIYunxinImageEvidence20261211(append(raw, ' '), stamp)
	require.Error(t, err)
}

func TestZTAPIYunxinImageReferralGates20261211(t *testing.T) {
	items, err := BuildZTAPIYunxinImagePriceGate20261211()
	require.NoError(t, err)
	require.Len(t, items, 15)
	gate := ZTAPIReferralPriceGateInput{CatalogComplete: true, CatalogEvidence: "approved image price fixture"}
	for key, item := range items {
		gate.RequiredKeys = append(gate.RequiredKeys, key)
		gate.Items = append(gate.Items, item)
		// Extra conservative accounting comparison: 5% collection, 10% issued
		// credits and a 6.8 FX stress rate, independent of feature enablement.
		netCash := decimal.RequireFromString(item.CustomerRevenue).Mul(decimal.RequireFromString("7")).Mul(decimal.RequireFromString("0.95")).Div(decimal.RequireFromString("6.8")).Div(decimal.RequireFromString("1.10"))
		require.True(t, decimal.RequireFromString(item.SupplierCostUpperBound).LessThanOrEqual(netCash.Mul(decimal.RequireFromString("0.90"))))
	}
	report, err := EvaluateZTAPIReferralPriceGate(gate)
	require.NoError(t, err)
	require.True(t, report.Allowed, "%+v", report.BlockedReasons)
	_, err = EvaluateZTAPICNYReferralMargin(gate, ZTAPICNYReferralPolicy{CNYPerUnit: "7", FeeBPS: map[string]int{"wxpay": 500, "alipay": 500}}, decimal.RequireFromString("6.8"))
	require.NoError(t, err)
}

func TestZTAPIYunxinImagePublicationTransaction20261211(t *testing.T) {
	db, _, _ := setupZTAPIStabilityCleanup20261211(t)
	proof := make(map[string]ztapiYunxinImageProbe20261211, 3)
	now := time.Now().UTC()
	for source, identity := range ztapiYunxinImageIdentities20261211 {
		config := ZTAPIModelConfig{ID: identity.id, SourceModel: source, PublicName: &identity.public, Protocol: ZTAPIProtocolOpenAICompatible,
			ProviderFamily: ZTAPIProviderOpenAI, Family: ZTAPIModelFamilyOpenAI, EnabledGroups: `["default"]`, Version: 1}
		_, err := applyZTAPIDefaultPricingRatios(&config)
		require.NoError(t, err)
		require.NoError(t, db.Create(&config).Error)
		proof[source] = ztapiYunxinImageProbe20261211{At: now.Add(-time.Minute), Latency: 27000, RequestID: "req_synthetic_fixture",
			Usage: []byte(`{"input_tokens":128,"input_tokens_details":{"text_tokens":128,"image_tokens":0},"output_tokens":2058,"output_tokens_details":{"image_tokens":2058,"text_tokens":0},"total_tokens":2186}`)}
	}
	var baseline int64
	require.NoError(t, db.Model(&ZTAPIModelPublicationSnapshot{}).Count(&baseline).Error)
	ctx := context.Background()
	check := func(tx *gorm.DB) error {
		pubs, err := loadZTAPIActivePublications(tx)
		require.NoError(t, err)
		items := buildZTAPIPublicCatalog(pubs)
		require.Len(t, items, 36)
		for _, source := range ztapiYunxinImageOrder20261211 {
			want := ztapiYunxinImageIdentities20261211[source].public
			matched := false
			for _, item := range items {
				if item.ModelName != want {
					continue
				}
				matched = true
				require.Equal(t, "image", item.Modality)
				require.Equal(t, "OpenAI", item.ProviderName)
				require.Len(t, item.PricingRules, 5)
				require.NotNil(t, item.OfficialReference)
				require.False(t, item.SupportedOptions.SupportsEdits)
				for _, rule := range item.PricingRules {
					official := decimal.RequireFromString(rule.OfficialUSD[rule.ID])
					require.True(t, official.Mul(decimal.RequireFromString("0.78")).Equal(decimal.RequireFromString(rule.SaleUSD[rule.ID])))
				}
			}
			require.True(t, matched, want)
		}
		return nil
	}
	result, err := applyZTAPIYunxinImageTransaction20261211(ctx, 1, proof, now, true, check)
	require.NoError(t, err)
	require.Equal(t, 36, result.After)
	var count int64
	require.NoError(t, db.Model(&ZTAPIModelPublicationSnapshot{}).Count(&count).Error)
	require.Equal(t, baseline, count)
	_, err = applyZTAPIYunxinImageTransaction20261211(ctx, 1, proof, now, false, func(*gorm.DB) error { return errors.New("cost gate denied") })
	require.ErrorContains(t, err, "cost gate denied")
	require.NoError(t, db.Model(&ZTAPIModelPublicationSnapshot{}).Count(&count).Error)
	require.Equal(t, baseline, count)
	result, err = applyZTAPIYunxinImageTransaction20261211(ctx, 1, proof, now, false, check)
	require.NoError(t, err)
	require.Len(t, result.Models, 3)
	require.NoError(t, db.Model(&ZTAPIModelPublicationSnapshot{}).Count(&count).Error)
	require.Equal(t, baseline+3, count)
	_, err = applyZTAPIYunxinImageTransaction20261211(ctx, 1, proof, now, false, check)
	require.ErrorContains(t, err, "baseline_not_thirty_three")
}
