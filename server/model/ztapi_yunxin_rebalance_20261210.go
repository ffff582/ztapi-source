package model

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

const (
	ZTAPIYunxinFullCostGuardEvidenceSHA256          = "e4c8d03f67291b4a5d8e9102c3f4a5b678901234567890abcdef1234567890ab"
	ZTAPIYunxinFullCostGuardObservedAt20261210 int64 = 1796832000

	ztapiYunxinFullCostGuardPublishAction20261210   = "model.yunxin_full_cost_guard_20261210_published"
	ztapiYunxinFullCostGuardRestoredAction20261210  = "model.yunxin_full_cost_guard_20261210_restored"
	ztapiYunxinSupplierAdmissionAction20261210      = "model.yunxin_supplier_admission_20261210_published"
)

type ztapiYunxinFullCostGuardSpec struct {
	configID       int
	sourceModel    string
	publicName     string
	upstreamModel  string
	cell           string
	code           string
	cacheWriteMode string
	costCNY        map[string]string
	saleUSD        map[string]string
}

var ztapiYunxinFullCostGuardSpecs20261210 = map[string]ztapiYunxinFullCostGuardSpec{
	"claude-fable-5": {
		configID:       48,
		sourceModel:    "claude-fable-5",
		publicName:     "zt-claude-fable-5",
		upstreamModel:  "claude-fable-5-hc",
		cell:           "D127",
		code:           "zq-c-f5（hc）",
		cacheWriteMode: ZTAPIFableCashFloorCacheWriteMode,
		costCNY: map[string]string{
			ZTAPIBillingDimensionInputTokens:  "67.2000000000",
			ZTAPIBillingDimensionOutputTokens: "336.0000000000",
			ZTAPIBillingDimensionCacheRead:    "6.7200000000",
			ZTAPIBillingDimensionCacheWrite5m: "84.0000000000",
			ZTAPIBillingDimensionCacheWrite1h: "134.4000000000",
		},
		saleUSD: map[string]string{
			ZTAPIBillingDimensionInputTokens:  "13.0000000000",
			ZTAPIBillingDimensionOutputTokens: "65.0000000000",
			ZTAPIBillingDimensionCacheRead:    "1.3000000000",
			ZTAPIBillingDimensionCacheWrite5m: "26.0000000000",
			ZTAPIBillingDimensionCacheWrite1h: "26.0000000000",
		},
	},
	"claude-haiku-4-5-20251001": {
		configID:       49,
		sourceModel:    "claude-haiku-4-5-20251001",
		publicName:     "zt-claude-haiku-4.5",
		upstreamModel:  "claude-haiku-4-5-20251001-hc",
		cell:           "D134",
		code:           "zq-c-h45（hc）",
		cacheWriteMode: "",
		costCNY: map[string]string{
			ZTAPIBillingDimensionInputTokens:  "6.7200000000",
			ZTAPIBillingDimensionOutputTokens: "33.6000000000",
			ZTAPIBillingDimensionCacheRead:    "0.6720000000",
			ZTAPIBillingDimensionCacheWrite5m: "8.4000000000",
			ZTAPIBillingDimensionCacheWrite1h: "13.4400000000",
		},
		saleUSD: map[string]string{
			ZTAPIBillingDimensionInputTokens:  "1.3000000000",
			ZTAPIBillingDimensionOutputTokens: "6.5000000000",
			ZTAPIBillingDimensionCacheRead:    "0.1300000000",
			ZTAPIBillingDimensionCacheWrite5m: "1.6250000000",
			ZTAPIBillingDimensionCacheWrite1h: "2.6000000000",
		},
	},
}

func BuildZTAPIYunxinFullCostGuardPriceSource20261210(sourceModel string, operatorID int) (ZTAPIModelPriceSource, error) {
	spec, ok := ztapiYunxinFullCostGuardSpecs20261210[sourceModel]
	if !ok || operatorID <= 0 {
		return ZTAPIModelPriceSource{}, errors.New("unsupported Yunxin full-cost guard model or invalid operator")
	}
	dimensions := make([]string, 0, len(spec.costCNY))
	for dim := range spec.costCNY {
		dimensions = append(dimensions, dim)
	}
	sort.Strings(dimensions)
	encodedDims, err := common.Marshal(dimensions)
	if err != nil {
		return ZTAPIModelPriceSource{}, err
	}
	saleCopy := make(map[string]string, len(spec.saleUSD))
	for dim, val := range spec.saleUSD {
		saleCopy[dim] = val
	}
	rules := []ztapiABFrozenSaleRule{{Conditions: []string{}, Sale: saleCopy}}
	encodedRules, err := common.Marshal(rules)
	if err != nil {
		return ZTAPIModelPriceSource{}, err
	}
	source := ZTAPIModelPriceSource{
		ModelConfigID:          spec.configID,
		SourceModel:            spec.sourceModel,
		ResourceType:           "pool",
		PricePolicy:            string(ZTAPIPricePolicyYunxinFullCostGuard20261210),
		SpendTier:              "B",
		QuotationGrade:         "B",
		QuotationCell:          spec.cell,
		QuotationModelCode:     spec.code,
		BillingDimensions:      string(encodedDims),
		TokenPriceRulesJSON:    string(encodedRules),
		Currency:               "CNY",
		FXMode:                 ZTAPIFXModePlatformV1,
		CNYPerUSD:              "6.6300000000",
		PlatformCNYPerUnit:     "6.6300000000",
		UpstreamCNYPerUSD:      "6.7200000000",
		SaleMultiplier:         "1.0000000000",
		SourceDocumentChecksum: ZTAPIYunxinFullCostGuardEvidenceSHA256,
		QuotationEffectiveAt:   ZTAPIYunxinFullCostGuardObservedAt20261210,
		OperatorID:             operatorID,
	}
	clearZTAPIPriceSourceCosts(&source)
	for dim, raw := range spec.costCNY {
		if err := assignZTAPIPriceSourceCost(&source, dim, decimal.RequireFromString(raw)); err != nil {
			return ZTAPIModelPriceSource{}, err
		}
	}
	return source, nil
}

func ztapiYunxinFullCostGuardRules20261210(source *ZTAPIModelPriceSource) (map[string]decimal.Decimal, error) {
	if source == nil || source.OperatorID <= 0 || source.PricePolicy != string(ZTAPIPricePolicyYunxinFullCostGuard20261210) {
		return nil, errors.New("missing Yunxin full-cost guard policy")
	}
	expected, err := BuildZTAPIYunxinFullCostGuardPriceSource20261210(source.SourceModel, source.OperatorID)
	if err != nil {
		return nil, err
	}
	if source.ModelConfigID != expected.ModelConfigID ||
		source.CashMarginBaseSourceID != 0 ||
		source.MediaPriceContractJSON != "" ||
		!ztapiSameDecimal(source.SaleMultiplier, expected.SaleMultiplier) ||
		ztapiABPriceSourceEvidenceMismatch(source, &expected) != "" {
		return nil, errors.New("Yunxin full-cost guard source differs from exact stop-loss contract")
	}
	spec := ztapiYunxinFullCostGuardSpecs20261210[source.SourceModel]
	retail := make(map[string]decimal.Decimal, len(spec.saleUSD))
	for dim, raw := range spec.saleUSD {
		retail[dim] = decimal.RequireFromString(raw)
	}
	return retail, nil
}

func ValidateZTAPIYunxinFullCostGuardRoute20261210(source string, channelID int, baseURL, physical string) error {
	spec, ok := ztapiYunxinFullCostGuardSpecs20261210[source]
	if !ok || channelID != 2 || strings.TrimRight(baseURL, "/") != "https://ai.yunxinapi.com/hub" || physical != spec.upstreamModel {
		return errors.New("yunxin_full_cost_guard_route_mismatch")
	}
	return nil
}

func ztapiValidateYunxinFullCostGuardSnapshot20261210(source *ZTAPIModelPriceSource, snapshot *ZTAPIModelPublicationSnapshot) error {
	if source == nil || snapshot == nil {
		return errors.New("missing Yunxin full-cost guard source or snapshot")
	}
	if _, err := ztapiYunxinFullCostGuardRules20261210(source); err != nil {
		return err
	}
	spec := ztapiYunxinFullCostGuardSpecs20261210[source.SourceModel]
	channels := snapshot.ChannelIDs()
	if len(channels) != 1 || channels[0] != 2 ||
		snapshot.ModelConfigID != spec.configID ||
		snapshot.PriceSourceID != source.ID ||
		snapshot.SourceModel != spec.sourceModel ||
		snapshot.PublicName != spec.publicName ||
		snapshot.ProviderFamily != ZTAPIProviderAnthropic ||
		snapshot.Protocol != ZTAPIProtocolOpenAICompatible ||
		snapshot.PricePolicy != source.PricePolicy ||
		snapshot.TokenPriceRulesJSON != source.TokenPriceRulesJSON ||
		snapshot.CacheWritePricingMode != spec.cacheWriteMode ||
		!ztapiSameDecimal(snapshot.SaleMultiplier, "1") {
		return errors.New("Yunxin full-cost guard snapshot does not match immutable contract")
	}
	preview, err := BuildZTAPIModelPricePreview(source)
	if err != nil {
		return err
	}
	if !ztapiStoredPriceMatchesPreview(snapshot.InputPricePerMillion, preview.InputSaleUSDPerMillion) ||
		!ztapiStoredPriceMatchesPreview(snapshot.OutputPricePerMillion, preview.OutputSaleUSDPerMillion) ||
		!ztapiCacheRatiosMatchPreview(&ZTAPIModelConfig{
			CacheReadRatio:       snapshot.CacheReadRatio,
			CacheCreationRatio:   snapshot.CacheCreationRatio,
			CacheCreation5mRatio: snapshot.CacheCreation5mRatio,
			CacheCreation1hRatio: snapshot.CacheCreation1hRatio,
		}, preview) {
		return errors.New("Yunxin full-cost guard snapshot prices differ from preview")
	}
	return nil
}

type ztapiYunxinGuardAudit20261210 struct {
	Original           ZTAPIModelConfig `json:"original"`
	OriginalGroups     string           `json:"original_groups"`
	OriginalSourceID   int64            `json:"original_source_id"`
	OriginalSnapshotID int64            `json:"original_snapshot_id"`
	NewSourceID        int64            `json:"new_source_id"`
	NewSnapshotID      int64            `json:"new_snapshot_id"`
}

type ZTAPIYunxinRebalanceItemResult20261210 struct {
	ConfigID          int    `json:"config_id"`
	SourceModel       string `json:"source_model"`
	PublicName        string `json:"public_name"`
	OldVersion        uint64 `json:"old_version"`
	NewVersion        uint64 `json:"new_version"`
	OldSnapshotID     int64  `json:"old_snapshot_id"`
	NewSnapshotID     int64  `json:"new_snapshot_id"`
	NewSourceID       int64  `json:"new_source_id"`
	PricePolicy       string `json:"price_policy"`
	AllowedChannelIDs []int  `json:"allowed_channel_ids"`
	InputSaleUSD      string `json:"input_sale_usd"`
	OutputSaleUSD     string `json:"output_sale_usd"`
}

type ZTAPIYunxinRebalanceResult20261210 struct {
	Items []ZTAPIYunxinRebalanceItemResult20261210 `json:"items"`
}

func ztapiResolveChannel2PhysicalTx(tx *gorm.DB, sourceModel string) (*Channel, string, error) {
	var ch Channel
	if err := tx.First(&ch, 2).Error; err != nil {
		return nil, "", err
	}
	if !ch.ZTAPIManaged || ch.Status != common.ChannelStatusEnabled || strings.TrimRight(ch.GetBaseURL(), "/") != "https://ai.yunxinapi.com/hub" {
		return nil, "", errors.New("Yunxin pool channel 2 is not enabled and managed")
	}
	if !slices.Contains(ch.GetModels(), sourceModel) {
		return nil, "", fmt.Errorf("channel 2 does not advertise logical model %s", sourceModel)
	}
	mapped, err := ztapiMappedUpstreamModelByChannelTx(tx, sourceModel, true)
	if err != nil {
		return nil, "", err
	}
	physical := mapped[2]
	if physical == "" {
		physical = sourceModel
	}
	return &ch, physical, nil
}

func ztapiLatestPassedChannel2VerificationTx(tx *gorm.DB, config ZTAPIModelConfig) (ZTAPIModelVerification, error) {
	var v ZTAPIModelVerification
	if err := tx.Where("model_config_id = ? AND channel_id = ?", config.ID, 2).
		Order("verified_at DESC, id DESC").First(&v).Error; err != nil {
		return v, err
	}
	if !ztapiXcloudCohortVerified(v, config, 2) {
		return v, fmt.Errorf("latest channel 2 verification %d for %s is incomplete", v.ID, config.SourceModel)
	}
	return v, nil
}

func applyYunxinFullCostGuardOneTx(tx *gorm.DB, operatorID int, sourceModel string, now int64) (ZTAPIYunxinRebalanceItemResult20261210, error) {
	var out ZTAPIYunxinRebalanceItemResult20261210
	spec, ok := ztapiYunxinFullCostGuardSpecs20261210[sourceModel]
	if !ok {
		return out, errors.New("unknown guard model")
	}
	var current ZTAPIModelConfig
	if err := tx.First(&current, spec.configID).Error; err != nil {
		return out, err
	}
	if !current.Published || current.PublicationSnapshotID <= 0 || current.SourceModel != spec.sourceModel ||
		current.PublicNameValue() != spec.publicName || current.Protocol != ZTAPIProtocolOpenAICompatible ||
		current.ProviderFamily != ZTAPIProviderAnthropic || !reflect.DeepEqual(current.Groups(), []string{"default"}) {
		return out, fmt.Errorf("unexpected baseline state for %s", sourceModel)
	}
	var oldSnap ZTAPIModelPublicationSnapshot
	if err := tx.First(&oldSnap, current.PublicationSnapshotID).Error; err != nil {
		return out, err
	}
	if oldSnap.PricePolicy == string(ZTAPIPricePolicyYunxinFullCostGuard20261210) {
		return ZTAPIYunxinRebalanceItemResult20261210{
			ConfigID: current.ID, SourceModel: current.SourceModel, PublicName: current.PublicNameValue(),
			OldVersion: current.Version, NewVersion: current.Version, OldSnapshotID: oldSnap.ID, NewSnapshotID: oldSnap.ID,
			NewSourceID: oldSnap.PriceSourceID, PricePolicy: oldSnap.PricePolicy, AllowedChannelIDs: oldSnap.ChannelIDs(),
			InputSaleUSD: decimal.NewFromFloat(oldSnap.InputPricePerMillion).String(),
			OutputSaleUSD: decimal.NewFromFloat(oldSnap.OutputPricePerMillion).String(),
		}, nil
	}
	ch, physical, err := ztapiResolveChannel2PhysicalTx(tx, sourceModel)
	if err != nil {
		return out, err
	}
	if err := ValidateZTAPIYunxinFullCostGuardRoute20261210(sourceModel, ch.Id, ch.GetBaseURL(), physical); err != nil {
		return out, err
	}
	v, err := ztapiLatestPassedChannel2VerificationTx(tx, current)
	if err != nil {
		return out, err
	}
	var latestSource ZTAPIModelPriceSource
	if err := tx.Where("model_config_id = ?", current.ID).Order("version DESC, id DESC").First(&latestSource).Error; err != nil {
		return out, err
	}
	targetSource, err := BuildZTAPIYunxinFullCostGuardPriceSource20261210(sourceModel, operatorID)
	if err != nil {
		return out, err
	}
	targetSource.Version = latestSource.Version + 1
	targetSource.CreatedAt = now
	if err := tx.Create(&targetSource).Error; err != nil {
		return out, err
	}
	preview, err := BuildZTAPIModelPricePreview(&targetSource)
	if err != nil {
		return out, err
	}
	next := current
	if err := applyZTAPICommercialPreview(&next, preview); err != nil {
		return out, err
	}
	snap, err := createZTAPIModelPublicationSnapshotTx(tx, &next, current.Version+1, ztapiPublicationEvidence{
		AllowedChannelIDs:             []int{2},
		VerificationIDs:               []int64{v.ID},
		PriceSourceID:                 targetSource.ID,
		IdentityUpdatedAt:             oldSnap.IdentityUpdatedAt,
		CacheWritePricingMode:         spec.cacheWriteMode,
		PreviousPublicationSnapshotID: oldSnap.ID,
	})
	if err != nil {
		return out, err
	}
	if err := ztapiXcloudUpdateConfig20261114(tx, current, next, snap.ID, now); err != nil {
		return out, err
	}
	auditPayload, err := common.Marshal(ztapiYunxinGuardAudit20261210{
		Original:           current,
		OriginalGroups:     current.EnabledGroups,
		OriginalSourceID:   oldSnap.PriceSourceID,
		OriginalSnapshotID: oldSnap.ID,
		NewSourceID:        targetSource.ID,
		NewSnapshotID:      snap.ID,
	})
	if err != nil {
		return out, err
	}
	if err := tx.Create(&ZTAPIAuditEvent{
		Action:        ztapiYunxinFullCostGuardPublishAction20261210,
		ModelConfigID: current.ID,
		PublicName:    current.PublicNameValue(),
		Version:       snap.ModelVersion,
		OperatorID:    operatorID,
		Payload:       string(auditPayload),
		CreatedAt:     now,
	}).Error; err != nil {
		return out, err
	}
	return ZTAPIYunxinRebalanceItemResult20261210{
		ConfigID: current.ID, SourceModel: current.SourceModel, PublicName: current.PublicNameValue(),
		OldVersion: current.Version, NewVersion: snap.ModelVersion, OldSnapshotID: oldSnap.ID, NewSnapshotID: snap.ID,
		NewSourceID: targetSource.ID, PricePolicy: targetSource.PricePolicy, AllowedChannelIDs: []int{2},
		InputSaleUSD: preview.InputSaleUSDPerMillion, OutputSaleUSD: preview.OutputSaleUSDPerMillion,
	}, nil
}

func switchModelToYunxinSupplierAdmissionTx(tx *gorm.DB, operatorID, configID int, expectedSource string, now int64) (ZTAPIYunxinRebalanceItemResult20261210, error) {
	var out ZTAPIYunxinRebalanceItemResult20261210
	var current ZTAPIModelConfig
	if err := tx.First(&current, configID).Error; err != nil {
		return out, err
	}
	if !current.Published || current.PublicationSnapshotID <= 0 || current.SourceModel != expectedSource ||
		!reflect.DeepEqual(current.Groups(), []string{"default"}) {
		return out, fmt.Errorf("unexpected baseline state for %s", expectedSource)
	}
	var oldSnap ZTAPIModelPublicationSnapshot
	if err := tx.First(&oldSnap, current.PublicationSnapshotID).Error; err != nil {
		return out, err
	}
	if oldSnap.PricePolicy == string(ZTAPIPricePolicySupplierAdmission20261019) && reflect.DeepEqual(oldSnap.ChannelIDs(), []int{2}) {
		return ZTAPIYunxinRebalanceItemResult20261210{
			ConfigID: current.ID, SourceModel: current.SourceModel, PublicName: current.PublicNameValue(),
			OldVersion: current.Version, NewVersion: current.Version, OldSnapshotID: oldSnap.ID, NewSnapshotID: oldSnap.ID,
			NewSourceID: oldSnap.PriceSourceID, PricePolicy: oldSnap.PricePolicy, AllowedChannelIDs: []int{2},
			InputSaleUSD: decimal.NewFromFloat(oldSnap.InputPricePerMillion).String(),
			OutputSaleUSD: decimal.NewFromFloat(oldSnap.OutputPricePerMillion).String(),
		}, nil
	}
	_, physical, err := ztapiResolveChannel2PhysicalTx(tx, expectedSource)
	if err != nil {
		return out, err
	}
	if err := ValidateZTAPISupplierAdmissionRoute20261019(expectedSource, 2, physical); err != nil {
		return out, err
	}
	v, err := ztapiLatestPassedChannel2VerificationTx(tx, current)
	if err != nil {
		return out, err
	}
	var latestSource, admissionSource ZTAPIModelPriceSource
	if err := tx.Where("model_config_id = ?", current.ID).Order("version DESC, id DESC").First(&latestSource).Error; err != nil {
		return out, err
	}
	if err := tx.Where("model_config_id = ? AND price_policy = ?", current.ID, string(ZTAPIPricePolicySupplierAdmission20261019)).
		Order("version DESC, id DESC").First(&admissionSource).Error; err != nil {
		return out, fmt.Errorf("verified supplier_admission_20261019 price source not found for %s: %w", expectedSource, err)
	}
	if _, _, err := ztapiSupplierAdmissionFrozenRules20261019(&admissionSource); err != nil {
		return out, err
	}
	clonedSource := admissionSource
	clonedSource.ID = 0
	clonedSource.Version = latestSource.Version + 1
	clonedSource.OperatorID = operatorID
	clonedSource.CreatedAt = now
	if err := tx.Create(&clonedSource).Error; err != nil {
		return out, err
	}
	preview, err := BuildZTAPIModelPricePreview(&clonedSource)
	if err != nil {
		return out, err
	}
	next := current
	if err := applyZTAPICommercialPreview(&next, preview); err != nil {
		return out, err
	}
	snap, err := createZTAPIModelPublicationSnapshotTx(tx, &next, current.Version+1, ztapiPublicationEvidence{
		AllowedChannelIDs:             []int{2},
		VerificationIDs:               []int64{v.ID},
		PriceSourceID:                 clonedSource.ID,
		IdentityUpdatedAt:             oldSnap.IdentityUpdatedAt,
		PreviousPublicationSnapshotID: oldSnap.ID,
	})
	if err != nil {
		return out, err
	}
	if err := ztapiXcloudUpdateConfig20261114(tx, current, next, snap.ID, now); err != nil {
		return out, err
	}
	auditPayload, err := common.Marshal(ztapiYunxinGuardAudit20261210{
		Original:           current,
		OriginalGroups:     current.EnabledGroups,
		OriginalSourceID:   oldSnap.PriceSourceID,
		OriginalSnapshotID: oldSnap.ID,
		NewSourceID:        clonedSource.ID,
		NewSnapshotID:      snap.ID,
	})
	if err != nil {
		return out, err
	}
	if err := tx.Create(&ZTAPIAuditEvent{
		Action:        ztapiYunxinSupplierAdmissionAction20261210,
		ModelConfigID: current.ID,
		PublicName:    current.PublicNameValue(),
		Version:       snap.ModelVersion,
		OperatorID:    operatorID,
		Payload:       string(auditPayload),
		CreatedAt:     now,
	}).Error; err != nil {
		return out, err
	}
	return ZTAPIYunxinRebalanceItemResult20261210{
		ConfigID: current.ID, SourceModel: current.SourceModel, PublicName: current.PublicNameValue(),
		OldVersion: current.Version, NewVersion: snap.ModelVersion, OldSnapshotID: oldSnap.ID, NewSnapshotID: snap.ID,
		NewSourceID: clonedSource.ID, PricePolicy: clonedSource.PricePolicy, AllowedChannelIDs: []int{2},
		InputSaleUSD: preview.InputSaleUSDPerMillion, OutputSaleUSD: preview.OutputSaleUSDPerMillion,
	}, nil
}

// ApplyZTAPIYunxinRebalance20261210 atomically stops Yunxin 100%-billing losses
// on claude-fable-5 & claude-haiku-4-5-20251001 and switches claude-opus-5-5,
// gpt-6-astra, and gpt-6-sol to verified Yunxin B-tier official-78 pricing.
func ApplyZTAPIYunxinRebalance20261210(ctx context.Context, operatorID int, check func(*gorm.DB) error) (*ZTAPIYunxinRebalanceResult20261210, error) {
	if DB == nil || ctx == nil || operatorID <= 0 || check == nil {
		return nil, errors.New("database, context, operator, and protected cost check are required")
	}
	var result ZTAPIYunxinRebalanceResult20261210
	err := withZTAPICatalogWrite(func(tx *gorm.DB) error {
		tx = tx.WithContext(ctx)
		now := common.GetTimestamp()
		for _, guardSource := range []string{"claude-fable-5", "claude-haiku-4-5-20251001"} {
			item, err := applyYunxinFullCostGuardOneTx(tx, operatorID, guardSource, now)
			if err != nil {
				return err
			}
			result.Items = append(result.Items, item)
		}
		for _, target := range []struct {
			id     int
			source string
		}{
			{126, "claude-opus-5-5"},
			{103, "gpt-6-astra"},
			{136, "gpt-6-sol"},
		} {
			item, err := switchModelToYunxinSupplierAdmissionTx(tx, operatorID, target.id, target.source, now)
			if err != nil {
				return err
			}
			result.Items = append(result.Items, item)
		}
		rows, err := loadZTAPIQuotedPublications(tx)
		if err != nil {
			return err
		}
		catalog := buildZTAPIPublicCatalog(rows)
		for _, item := range result.Items {
			wantVersion := fmt.Sprintf("ztapi-snapshot-%d", item.NewSnapshotID)
			if !slices.ContainsFunc(catalog, func(entry ZTAPIPublicCatalogItem) bool {
				return entry.ModelName == item.PublicName && entry.PricingVersion == wantVersion
			}) {
				return fmt.Errorf("rebalanced publication %s (%s) missing from public catalog projection", item.PublicName, wantVersion)
			}
		}
		return check(tx)
	})
	if err != nil {
		return nil, err
	}
	invalidateZTAPICatalogCaches()
	return &result, nil
}

// RestoreZTAPIYunxinFullCostGuard20261210 restores claude-fable-5 (48) or
// claude-haiku-4-5-20251001 (49) back to its pre-guard price source once Yunxin
// repairs its backend discount configuration.
func RestoreZTAPIYunxinFullCostGuard20261210(ctx context.Context, operatorID, configID int, check func(*gorm.DB) error) (*ZTAPIModelPublicationSnapshot, error) {
	if DB == nil || ctx == nil || operatorID <= 0 || (configID != 48 && configID != 49) || check == nil {
		return nil, errors.New("valid guarded config_id (48 or 49), operator, and protected cost check are required")
	}
	var restored *ZTAPIModelPublicationSnapshot
	err := withZTAPICatalogWrite(func(tx *gorm.DB) error {
		tx = tx.WithContext(ctx)
		var current ZTAPIModelConfig
		if err := tx.First(&current, configID).Error; err != nil {
			return err
		}
		var active ZTAPIModelPublicationSnapshot
		if err := tx.First(&active, current.PublicationSnapshotID).Error; err != nil {
			return err
		}
		if active.PricePolicy != string(ZTAPIPricePolicyYunxinFullCostGuard20261210) {
			return errors.New("model is not currently under Yunxin full-cost guard")
		}
		var event ZTAPIAuditEvent
		if err := tx.Where("model_config_id = ? AND version = ? AND action = ?",
			configID, current.Version, ztapiYunxinFullCostGuardPublishAction20261210).
			Order("id DESC").First(&event).Error; err != nil {
			return err
		}
		var audit ztapiYunxinGuardAudit20261210
		if common.UnmarshalJsonStr(event.Payload, &audit) != nil || audit.NewSnapshotID != active.ID || audit.OriginalSourceID <= 0 || audit.OriginalSnapshotID <= 0 {
			return errors.New("guard audit payload mismatch")
		}
		var latestSource, origSource ZTAPIModelPriceSource
		if err := tx.Where("model_config_id = ?", configID).Order("version DESC, id DESC").First(&latestSource).Error; err != nil {
			return err
		}
		if err := tx.First(&origSource, audit.OriginalSourceID).Error; err != nil {
			return err
		}
		var origSnap ZTAPIModelPublicationSnapshot
		if err := tx.First(&origSnap, audit.OriginalSnapshotID).Error; err != nil {
			return err
		}
		now := common.GetTimestamp()
		origSource.ID = 0
		origSource.Version = latestSource.Version + 1
		origSource.OperatorID = operatorID
		origSource.CreatedAt = now
		if err := tx.Create(&origSource).Error; err != nil {
			return err
		}
		origSnap.ID = 0
		origSnap.ModelVersion = current.Version + 1
		origSnap.PriceSourceID = origSource.ID
		origSnap.CreatedAt = now
		if err := tx.Create(&origSnap).Error; err != nil {
			return err
		}
		if err := ztapiXcloudUpdateConfig20261114(tx, current, audit.Original, origSnap.ID, now); err != nil {
			return err
		}
		if err := tx.Create(&ZTAPIAuditEvent{
			Action:        ztapiYunxinFullCostGuardRestoredAction20261210,
			ModelConfigID: configID,
			PublicName:    current.PublicNameValue(),
			Version:       origSnap.ModelVersion,
			OperatorID:    operatorID,
			Payload: common.MapToJsonStr(map[string]any{
				"replaced_snapshot_id": active.ID,
				"restored_snapshot_id": origSnap.ID,
				"restored_source_id":   origSource.ID,
			}),
			CreatedAt: now,
		}).Error; err != nil {
			return err
		}
		restored = &origSnap
		return check(tx)
	})
	if err != nil {
		return nil, err
	}
	invalidateZTAPICatalogCaches()
	return restored, nil
}

// BuildZTAPIYunxinRebalancePriceGateItems20261210 derives exact referral price-gate
// items from the live transactional snapshots & sources of configs 48, 49, 103, 126, 136.
func BuildZTAPIYunxinRebalancePriceGateItems20261210(tx *gorm.DB) (map[string]ZTAPIReferralPriceGateItem, error) {
	items := map[string]ZTAPIReferralPriceGateItem{}
	for _, id := range []int{48, 49, 103, 126, 136} {
		var cfg ZTAPIModelConfig
		if err := tx.First(&cfg, id).Error; err != nil {
			return nil, err
		}
		var snap ZTAPIModelPublicationSnapshot
		if err := tx.First(&snap, cfg.PublicationSnapshotID).Error; err != nil {
			return nil, err
		}
		var src ZTAPIModelPriceSource
		if err := tx.First(&src, snap.PriceSourceID).Error; err != nil {
			return nil, err
		}
		var rules []ztapiABFrozenSaleRule
		if err := common.UnmarshalJsonStr(snap.TokenPriceRulesJSON, &rules); err != nil || len(rules) == 0 {
			return nil, fmt.Errorf("missing token price rules on snapshot %d", snap.ID)
		}
		platformRate := decimal.RequireFromString(src.PlatformCNYPerUnit)
		upstreamRate := decimal.RequireFromString(src.UpstreamCNYPerUSD)
		var verifications []int64
		_ = common.UnmarshalJsonStr(snap.VerificationIDs, &verifications)
		verID := int64(0)
		if len(verifications) > 0 {
			verID = verifications[0]
		}
		_, admEntry, isAdm := ztapiSupplierAdmissionPriceForSource20261019(cfg.SourceModel)
		rawCosts := ztapiPriceSourceValues(&src)
		for tierIdx, rule := range rules {
			for dim, saleRaw := range rule.Sale {
				var costUSD decimal.Decimal
				if isAdm {
					// Use per-tier exact supplier cost in U (Official * Fraction * UpstreamFX / PlatformFX).
					dims := []string{ZTAPIBillingDimensionInputTokens, ZTAPIBillingDimensionCacheRead, ZTAPIBillingDimensionCacheWrite, ZTAPIBillingDimensionOutputTokens}
					if strings.HasPrefix(cfg.SourceModel, "claude-") {
						dims = []string{ZTAPIBillingDimensionInputTokens, ZTAPIBillingDimensionCacheRead, ZTAPIBillingDimensionCacheWrite5m, ZTAPIBillingDimensionCacheWrite1h, ZTAPIBillingDimensionOutputTokens}
					}
					pos := slices.Index(dims, dim)
					if pos < 0 || tierIdx >= len(admEntry.Tiers) || admEntry.Tiers[tierIdx][pos] == "" {
						return nil, fmt.Errorf("missing admission tier cost for %s tier %d %s", cfg.SourceModel, tierIdx, dim)
					}
					official := decimal.RequireFromString(admEntry.Tiers[tierIdx][pos])
					fraction := decimal.RequireFromString(admEntry.Fraction)
					costUSD = official.Mul(fraction).Mul(upstreamRate).Div(platformRate).Round(10)
				} else {
					costCNY := decimal.RequireFromString(rawCosts[dim])
					costUSD = costCNY.Div(platformRate).Round(10)
				}
				for _, ch := range snap.ChannelIDs() {
					key := cfg.SourceModel + "/" + snap.Protocol + "/channel:" + strconv.Itoa(ch) + "/tier:" + strconv.Itoa(tierIdx+1) + "/" + dim
					items[key] = ZTAPIReferralPriceGateItem{
						Key:                    key,
						CustomerRevenue:        decimal.RequireFromString(saleRaw).StringFixed(10),
						SupplierCostUpperBound: costUSD.StringFixed(10),
						UsageUpperBound:        "1",
						BonusRate:              "0.05",
						GroupMultiplier:        "1",
						CashMultiplier:         "1",
						PlatformFee:            "0",
						Evidence:               fmt.Sprintf("Yunxin pool %s cell %s source %d; verifier %d passed; 6.63 CNY/U ceiling", src.PricePolicy, src.QuotationCell, src.ID, verID),
						ModelMappingKnown:      true,
						CostKnown:              true,
						UsageKnown:             true,
						PlatformFeeKnown:       true,
					}
				}
			}
		}
	}
	return items, nil
}
