package model

import (
	"context"
	"path/filepath"
	"slices"
	"strconv"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/glebarez/sqlite"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestYunxinBTierAll17SpecsPassPricePreviewCatalogAndReferralGates20261210(t *testing.T) {
	require.Len(t, ztapiYunxinBTierOrder20261210, 17)
	require.Len(t, ztapiYunxinBTierSpecs20261210, 17)

	var allGateItems []ZTAPIReferralPriceGateItem
	var allGateKeys []string

	for idx, sourceModel := range ztapiYunxinBTierOrder20261210 {
		spec, ok := ztapiYunxinBTierSpecs20261210[sourceModel]
		require.True(t, ok, sourceModel)
		cfgID := spec.expectedConfigID
		if cfgID == 0 {
			cfgID = 500 + idx
		}

		t.Run(sourceModel, func(t *testing.T) {
			src, err := BuildZTAPIYunxinBTierPriceSource20261210(sourceModel, cfgID, 1)
			require.NoError(t, err)
			src.ID = int64(9500 + idx)

			require.NoError(t, ValidateZTAPIModelPriceSource(&src))
			require.NoError(t, ValidateZTAPIQuotationIdentity(spec.sourceModel, spec.publicName, ZTAPIProtocolOpenAICompatible, spec.providerFamily, src.SourceDocumentChecksum))

			keep, err := ztapiLegacyRepricingPreservesSource(nil, &src)
			require.NoError(t, err)
			require.True(t, keep, "legacy daily FX repricing must skip controlled Yunxin B-tier source")

			preview, err := BuildZTAPIModelPricePreview(&src)
			require.NoError(t, err)
			require.NoError(t, ztapiPreviewKeepsMinimumMargin(preview))

			// Route validation: only Channel 2 https://ai.yunxinapi.com/hub + exact physical upstreamModel is permitted.
			require.NoError(t, ValidateZTAPIYunxinBTierRoute20261210(spec.sourceModel, 2, "https://ai.yunxinapi.com/hub", spec.upstreamModel))
			require.Error(t, ValidateZTAPIYunxinBTierRoute20261210(spec.sourceModel, 4, "https://www.xcloudtoken.com", spec.upstreamModel))
			if spec.upstreamModel != spec.sourceModel {
				require.Error(t, ValidateZTAPIYunxinBTierRoute20261210(spec.sourceModel, 2, "https://ai.yunxinapi.com/hub", spec.sourceModel))
			}

			cfg := ZTAPIModelConfig{ID: cfgID, SourceModel: spec.sourceModel}
			_, err = applyZTAPIDefaultPricingRatios(&cfg)
			require.NoError(t, err)
			require.NoError(t, applyZTAPICommercialPreview(&cfg, preview))

			snap := ZTAPIModelPublicationSnapshot{
				ID:                    int64(8500 + idx),
				ModelConfigID:         cfgID,
				ModelVersion:          10,
				SourceModel:           spec.sourceModel,
				PublicName:            spec.publicName,
				ProviderFamily:        spec.providerFamily,
				Protocol:              ZTAPIProtocolOpenAICompatible,
				PriceSourceID:         src.ID,
				PricePolicy:           src.PricePolicy,
				SaleMultiplier:        src.SaleMultiplier,
				TokenPriceRulesJSON:   src.TokenPriceRulesJSON,
				AllowedChannelIDs:     "[2]",
				CacheWritePricingMode: "",
				InputPricePerMillion:  cfg.InputPricePerMillion,
				OutputPricePerMillion: cfg.OutputPricePerMillion,
				CacheReadRatio:        cfg.CacheReadRatio,
				CacheCreationRatio:    cfg.CacheCreationRatio,
				CacheCreation5mRatio:  cfg.CacheCreation5mRatio,
				CacheCreation1hRatio:  cfg.CacheCreation1hRatio,
				ImageRatio:            cfg.ImageRatio,
				AudioRatio:            cfg.AudioRatio,
				AudioCompletionRatio:  cfg.AudioCompletionRatio,
			}
			require.NoError(t, validateZTAPICashSnapshotMode20261030(&src, &snap))
			require.NoError(t, ztapiValidateYunxinBTierSnapshot20261210(&src, &snap))

			// Public catalog projection & official discount badge verification.
			runtimePub := ZTAPIRuntimePublication{
				PricePolicy:           src.PricePolicy,
				ModelConfigID:         cfgID,
				SnapshotID:            snap.ID,
				Version:               snap.ModelVersion,
				PriceSourceID:         src.ID,
				PriceSourceVersion:    1,
				SaleMultiplier:        "1.0000000000",
				Modality:              ZTAPIModalityText,
				SourceModel:           spec.sourceModel,
				PublicName:            spec.publicName,
				ProviderFamily:        spec.providerFamily,
				Protocol:              ZTAPIProtocolOpenAICompatible,
				Groups:                []string{"default"},
				AllowedChannelIDs:     []int{2},
				InputPricePerMillion:  snap.InputPricePerMillion,
				OutputPricePerMillion: snap.OutputPricePerMillion,
				CacheReadRatio:        snap.CacheReadRatio,
				CacheCreationRatio:    snap.CacheCreationRatio,
				CacheCreation5mRatio:  snap.CacheCreation5mRatio,
				CacheCreation1hRatio:  snap.CacheCreation1hRatio,
				ImageRatio:            snap.ImageRatio,
				AudioRatio:            snap.AudioRatio,
				AudioCompletionRatio:  snap.AudioCompletionRatio,
				BillingDimensions:     preview.BillingDimensions,
				SaleUSD:               preview.SaleUSD,
				TokenPriceRulesJSON:   src.TokenPriceRulesJSON,
				InputPriceDisplay:     preview.InputSaleUSDPerMillion,
				OutputPriceDisplay:    preview.OutputSaleUSDPerMillion,
			}
			catItems := buildZTAPIPublicCatalog([]ZTAPIRuntimePublication{runtimePub})
			require.Len(t, catItems, 1)
			cat := catItems[0]
			if spec.sourceModel == "deepseek-v4-flash" {
				require.Nil(t, cat.OfficialReference)
			} else {
				require.NotNil(t, cat.OfficialReference, "missing official reference for %s", spec.sourceModel)
				require.Len(t, cat.TokenPriceRules, len(spec.tiers))
				for ti, r := range cat.TokenPriceRules {
					require.NotEmpty(t, r.OfficialUSD, "tier %d missing official_usd for %s", ti, spec.sourceModel)
					for dim, saleStr := range r.SaleUSD {
						offStr, hasOff := r.OfficialUSD[dim]
						require.True(t, hasOff, "%s tier %d missing official dim %s", spec.sourceModel, ti, dim)
						saleDec := decimal.RequireFromString(saleStr)
						offDec := decimal.RequireFromString(offStr)
						require.True(t, saleDec.LessThan(offDec), "%s tier %d %s sale %s must be < official %s", spec.sourceModel, ti, dim, saleStr, offStr)
					}
				}
			}

			// Collect every tier & dimension for USDT + CNY referral margin verification.
			platform := decimal.RequireFromString(src.PlatformCNYPerUnit)
			for ti, tier := range spec.tiers {
				for dim, saleRaw := range tier.saleUSD {
					costUSD := decimal.RequireFromString(tier.costCNY[dim]).Div(platform).Round(10)
					key := spec.sourceModel + "/openai_compatible/channel:2/tier:" + strconv.Itoa(ti+1) + "/" + dim
					allGateKeys = append(allGateKeys, key)
					allGateItems = append(allGateItems, ZTAPIReferralPriceGateItem{
						Key:                    key,
						CustomerRevenue:        saleRaw,
						SupplierCostUpperBound: costUSD.StringFixed(10),
						UsageUpperBound:        "1",
						BonusRate:              "0.05",
						GroupMultiplier:        "1",
						CashMultiplier:         "1",
						PlatformFee:            "0",
						Evidence:               "unit-test",
						ModelMappingKnown:      true,
						CostKnown:              true,
						UsageKnown:             true,
						PlatformFeeKnown:       true,
					})
				}
			}
		})
	}

	gate := ZTAPIReferralPriceGateInput{
		CatalogComplete: true,
		CatalogEvidence: "yunxin-b-tier-17-models-unit-test",
		RequiredKeys:    allGateKeys,
		Items:           allGateItems,
	}
	report, err := EvaluateZTAPIReferralPriceGate(gate)
	require.NoError(t, err)
	require.True(t, report.Allowed, "USDT referral price gate blocked: %v", report.BlockedReasons)

	cnyPolicy := ZTAPICNYReferralPolicy{
		CNYPerUnit: "7",
		FeeBPS:     map[string]int{"alipay": 500, "wxpay": 500},
	}
	margin, err := EvaluateZTAPICNYReferralMargin(gate, cnyPolicy, decimal.RequireFromString("6.8"))
	require.NoError(t, err)
	require.True(t, margin.GreaterThanOrEqual(decimal.RequireFromString("0.10")), "CNY referral margin=%s", margin)
}

func TestApplyZTAPIYunxinBTierSyncTransactionalEndToEnd20261210(t *testing.T) {
	t.Setenv("ZTAPI_UPSTREAM_MASTER_KEY", "0123456789abcdef0123456789abcdef0123456789abcdef")

	prevDB := DB
	prevSQLite := common.UsingSQLite
	prevMySQL := common.UsingMySQL
	t.Cleanup(func() {
		DB = prevDB
		common.UsingSQLite = prevSQLite
		common.UsingMySQL = prevMySQL
	})

	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "yunxin-b-tier.db")), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = sqlDB.Close()
	})
	common.UsingSQLite = true
	common.UsingMySQL = false
	DB = db

	require.NoError(t, db.AutoMigrate(
		&Option{},
		&ZTAPICatalogLock{},
		&Channel{},
		&Ability{},
		&ZTAPIModelConfig{},
		&ZTAPIModelVerification{},
		&ZTAPIModelPriceSource{},
		&ZTAPIModelPublicationSnapshot{},
		&ZTAPIAuditEvent{},
	))

	baseURL := "https://ai.yunxinapi.com/hub"
	initMap := `{"claude-fable-5":"claude-fable-5-hc","claude-haiku-4-5-20251001":"claude-haiku-4-5-20251001-hc"}`
	ch2 := Channel{
		Id:           2,
		Type:         1,
		Key:          "sk-test-yunxin-pool-channel-2",
		Status:       common.ChannelStatusEnabled,
		Name:         "Yunxin pool",
		BaseURL:      &baseURL,
		Models:       "kimi-k2.5,kimi-k2.6,kimi-k2.7-code,claude-haiku-4-5-20251001,claude-haiku-4-5-20251001-hc,claude-fable-5,claude-fable-5-hc",
		Group:        "default",
		ModelMapping: &initMap,
		ZTAPIManaged: true,
	}
	require.NoError(t, db.Create(&ch2).Error)
	require.NoError(t, ch2.UpdateAbilities(db))

	now := common.GetTimestamp()

	// Seed the 4 off-sheet published models.
	for _, d := range ztapiYunxinBTierDelistTargets20261210 {
		pubName := d.publicName
		cfg := ZTAPIModelConfig{
			ID:                    d.configID,
			SourceModel:           d.sourceModel,
			PublicName:            &pubName,
			Protocol:              ZTAPIProtocolOpenAICompatible,
			ProviderFamily:        ZTAPIProviderMoonshot,
			EnabledGroups:         `["default"]`,
			Published:             true,
			PublicationSnapshotID: int64(1000 + d.configID),
			Version:               5,
			CreatedAt:             now,
			UpdatedAt:             now,
		}
		if d.configID == 49 {
			cfg.ProviderFamily = ZTAPIProviderAnthropic
			cfg.Family = ZTAPIModelFamilyClaude
		}
		_, _ = applyZTAPIDefaultPricingRatios(&cfg)
		require.NoError(t, db.Create(&cfg).Error)
	}

	// Seed the 15 existing target configs (leaving the 2 Kimi K3.1 configs to be created fresh).
	for _, sourceModel := range ztapiYunxinBTierOrder20261210 {
		spec := ztapiYunxinBTierSpecs20261210[sourceModel]
		if spec.expectedConfigID == 0 {
			continue
		}
		pubName := spec.publicName
		cfg := ZTAPIModelConfig{
			ID:             spec.expectedConfigID,
			SourceModel:    spec.sourceModel,
			PublicName:     &pubName,
			Family:         spec.family,
			Protocol:       ZTAPIProtocolOpenAICompatible,
			ProviderFamily: spec.providerFamily,
			EnabledGroups:  `["default"]`,
			Published:      false,
			Version:        3,
			CreatedAt:      now,
			UpdatedAt:      now,
		}
		_, _ = applyZTAPIDefaultPricingRatios(&cfg)
		require.NoError(t, db.Create(&cfg).Error)

		// Seed historical fable_cash_floor_20261030 snapshot on config 48 to verify it is NOT auto-inherited.
		if spec.expectedConfigID == 48 {
			guardSrc, gErr := BuildZTAPIYunxinFullCostGuardPriceSource20261210("claude-fable-5", 1)
			require.NoError(t, gErr)
			guardSrc.ID = 1918
			guardSrc.Version = 1
			guardSrc.CreatedAt = now
			require.NoError(t, db.Create(&guardSrc).Error)
			guardPreview, gpErr := BuildZTAPIModelPricePreview(&guardSrc)
			require.NoError(t, gpErr)
			guardCfg := cfg
			require.NoError(t, applyZTAPICommercialPreview(&guardCfg, guardPreview))
			histSnap := ZTAPIModelPublicationSnapshot{
				ID:                    1663,
				ModelConfigID:         48,
				ModelVersion:          3,
				SourceModel:           "claude-fable-5",
				PublicName:            "zt-claude-fable-5",
				Protocol:              ZTAPIProtocolOpenAICompatible,
				ProviderFamily:        ZTAPIProviderAnthropic,
				EnabledGroups:         `["default"]`,
				AllowedChannelIDs:     "[2]",
				PriceSourceID:         guardSrc.ID,
				VerificationIDs:       "[712]",
				CacheWritePricingMode: ZTAPIFableCashFloorCacheWriteMode,
				PricePolicy:           guardSrc.PricePolicy,
				SaleMultiplier:        guardSrc.SaleMultiplier,
				TokenPriceRulesJSON:   guardSrc.TokenPriceRulesJSON,
				InputPricePerMillion:  guardCfg.InputPricePerMillion,
				OutputPricePerMillion: guardCfg.OutputPricePerMillion,
				CacheReadRatio:        guardCfg.CacheReadRatio,
				CacheCreationRatio:    guardCfg.CacheCreationRatio,
				CacheCreation5mRatio:  guardCfg.CacheCreation5mRatio,
				CacheCreation1hRatio:  guardCfg.CacheCreation1hRatio,
				ImageRatio:            guardCfg.ImageRatio,
				AudioRatio:            guardCfg.AudioRatio,
				AudioCompletionRatio:  guardCfg.AudioCompletionRatio,
				CreatedAt:             now,
			}
			require.NoError(t, db.Create(&histSnap).Error)
			require.NoError(t, db.Model(&ZTAPIModelConfig{}).Where("id = ?", 48).Updates(map[string]any{
				"published":               true,
				"publication_snapshot_id": histSnap.ID,
			}).Error)
		}
	}

	var gateChecked bool
	res, err := ApplyZTAPIYunxinBTierSync20261210(context.Background(), 1, func(tx *gorm.DB) error {
		hash, reqKeys, idErr := ZTAPIReferralCatalogIdentity(context.Background(), tx)
		require.NoError(t, idErr)
		require.Len(t, hash, 64)

		itemsMap, mapErr := BuildZTAPIYunxinBTierPriceGateItems20261210(tx)
		require.NoError(t, mapErr)
		itemsMap["hosted-tools/search"] = ZTAPIReferralPriceGateItem{
			Key: "hosted-tools/search", CustomerRevenue: "10", SupplierCostUpperBound: "5",
			UsageUpperBound: "1", BonusRate: "0.05", GroupMultiplier: "1", CashMultiplier: "1", PlatformFee: "0",
			Evidence: "test", ModelMappingKnown: true, CostKnown: true, UsageKnown: true, PlatformFeeKnown: true,
		}
		itemsMap["hosted-tools/fetch"] = ZTAPIReferralPriceGateItem{
			Key: "hosted-tools/fetch", CustomerRevenue: "10", SupplierCostUpperBound: "5",
			UsageUpperBound: "1", BonusRate: "0.05", GroupMultiplier: "1", CashMultiplier: "1", PlatformFee: "0",
			Evidence: "test", ModelMappingKnown: true, CostKnown: true, UsageKnown: true, PlatformFeeKnown: true,
		}

		gateItems := make([]ZTAPIReferralPriceGateItem, 0, len(reqKeys))
		for _, k := range reqKeys {
			it, ok := itemsMap[k]
			require.True(t, ok, "missing gate key %s", k)
			gateItems = append(gateItems, it)
		}
		verdict, vErr := EvaluateZTAPIReferralPriceGate(ZTAPIReferralPriceGateInput{
			CatalogComplete: true,
			CatalogEvidence: "test",
			RequiredKeys:    reqKeys,
			Items:           gateItems,
		})
		require.NoError(t, vErr)
		require.True(t, verdict.Allowed, "blocked: %v", verdict.BlockedReasons)
		gateChecked = true
		return nil
	})
	require.NoError(t, err)
	require.True(t, gateChecked)
	require.Len(t, res.Delisted, 4)
	require.Len(t, res.Published, 17)
	require.Equal(t, 17, res.TotalPublished)

	// Verify 4 off-sheet models are unpublished and removed from Channel 2 abilities.
	for _, d := range ztapiYunxinBTierDelistTargets20261210 {
		var cfg ZTAPIModelConfig
		require.NoError(t, db.First(&cfg, d.configID).Error)
		require.False(t, cfg.Published)
		require.Zero(t, cfg.PublicationSnapshotID)
		var abCount int64
		require.NoError(t, db.Model(&Ability{}).Where("channel_id = 2 AND model = ?", d.sourceModel).Count(&abCount).Error)
		require.Zero(t, abCount)
	}

	// Verify Fable 5 restored to 7.80 / 39.00 U with CacheWritePricingMode == "".
	var fableCfg ZTAPIModelConfig
	require.NoError(t, db.First(&fableCfg, 48).Error)
	require.True(t, fableCfg.Published)
	var fableSnap ZTAPIModelPublicationSnapshot
	require.NoError(t, db.First(&fableSnap, fableCfg.PublicationSnapshotID).Error)
	require.Empty(t, fableSnap.CacheWritePricingMode)
	require.InDelta(t, 7.80, fableSnap.InputPricePerMillion, 1e-6)
	require.InDelta(t, 39.00, fableSnap.OutputPricePerMillion, 1e-6)

	// Verify idempotency when run a second time.
	res2, err := ApplyZTAPIYunxinBTierSync20261210(context.Background(), 1, func(tx *gorm.DB) error { return nil })
	require.NoError(t, err)
	require.Equal(t, 17, res2.TotalPublished)
	for i := range res.Published {
		require.Equal(t, res.Published[i].NewSnapshotID, res2.Published[i].NewSnapshotID)
	}

	// Verify public catalog contains all 17 models and none of the 4 delisted models.
	rows, err := loadZTAPIQuotedPublications(db)
	require.NoError(t, err)
	cat := buildZTAPIPublicCatalog(rows)
	require.Len(t, cat, 17)
	for _, d := range ztapiYunxinBTierDelistTargets20261210 {
		require.False(t, slices.ContainsFunc(cat, func(it ZTAPIPublicCatalogItem) bool { return it.ModelName == d.publicName }))
	}
}
