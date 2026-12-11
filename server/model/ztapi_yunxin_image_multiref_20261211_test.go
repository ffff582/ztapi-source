package model

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/types"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

const ztapiMixedEditUsageFixture = `{"input_tokens":615,"input_tokens_details":{"text_tokens":33,"image_tokens":582},"output_tokens":2058,"output_tokens_details":{"image_tokens":2058,"text_tokens":0},"total_tokens":2673}`

func TestZTAPIYunxinImageMultiRefPinnedEvidence(t *testing.T) {
	now := time.Date(2026, 12, 11, 15, 0, 0, 0, time.UTC)
	_, err := verifyZTAPIYunxinImageMultiRefEvidence20261211([]byte("{}"), now)
	require.ErrorContains(t, err, "digest")
	path := os.Getenv("ZTAPI_TEST_YUNXIN_IMAGE_MULTIREF_EVIDENCE")
	if path == "" {
		t.Log("private raw receipt not bundled with source")
		return
	}
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	receipts, err := verifyZTAPIYunxinImageMultiRefEvidence20261211(raw, now)
	require.NoError(t, err)
	require.Len(t, receipts, 3)
	require.Equal(t, "3.81792528", receipts["gpt-image-2"].Delta)
	require.Equal(t, "17.85964752", receipts["gpt-image-2.5-flare"].Delta)
	require.Equal(t, "17.85964752", receipts["gpt-image-2.5-sunburst"].Delta)
	_, err = verifyZTAPIYunxinImageMultiRefEvidence20261211(append(raw, '\n'), now)
	require.ErrorContains(t, err, "digest")
	_, err = verifyZTAPIYunxinImageMultiRefEvidence20261211(raw, now.Add(-time.Hour))
	require.Error(t, err)
	_, err = verifyZTAPIYunxinImageMultiRefEvidence20261211(raw, now.Add(25*time.Hour))
	require.Error(t, err)
	var report ztapiYunxinImageMultiRefReport20261211
	require.NoError(t, json.Unmarshal(raw, &report))
	report.Probes[1].Delta = "3.81792529"
	_, err = validateZTAPIYunxinImageMultiRefReport20261211(report, now)
	require.ErrorContains(t, err, "debit")
	require.NoError(t, json.Unmarshal(raw, &report))
	report.Probes[1].InputCount = 10
	_, err = validateZTAPIYunxinImageMultiRefReport20261211(report, now)
	require.Error(t, err)
}

func TestZTAPIYunxinImageMultiRefTransactionAndProjection(t *testing.T) {
	db, _, _ := setupZTAPIStabilityCleanup20261211(t)
	now := time.Now().UTC()
	legacyProof := map[string]ztapiYunxinImageProbe20261211{}
	tierProof := map[string][]ztapiYunxinImageFullTierProbe20261211{}
	multiProof := map[string]ztapiYunxinImageMultiRefProbe20261211{}
	for source, identity := range ztapiYunxinImageIdentities20261211 {
		config := ZTAPIModelConfig{ID: identity.id, SourceModel: source, PublicName: &identity.public, Protocol: ZTAPIProtocolOpenAICompatible,
			ProviderFamily: ZTAPIProviderOpenAI, Family: ZTAPIModelFamilyOpenAI, EnabledGroups: `["default"]`, Version: 1}
		_, err := applyZTAPIDefaultPricingRatios(&config)
		require.NoError(t, err)
		require.NoError(t, db.Create(&config).Error)
		at := now.Add(-time.Minute)
		legacyProof[source] = ztapiYunxinImageProbe20261211{At: at, Latency: 1000, RequestID: "req_legacy_fixture",
			Usage: []byte(`{"input_tokens":23,"input_tokens_details":{"text_tokens":23,"image_tokens":0},"output_tokens":2058,"output_tokens_details":{"image_tokens":2058,"text_tokens":0},"total_tokens":2081}`)}
		tierProof[source] = []ztapiYunxinImageFullTierProbe20261211{
			{Op: "edit", At: at, Latency: 1000, RequestID: "req_fulltiers_fixture", Size: "1024x1024", Quality: "low",
				Usage: []byte(`{"input_tokens":217,"input_tokens_details":{"text_tokens":23,"image_tokens":194},"output_tokens":2058,"output_tokens_details":{"image_tokens":2058,"text_tokens":0},"total_tokens":2275}`)},
			{Op: "generation", At: at, Latency: 1000, RequestID: "req_generation_fixture", Usage: legacyProof[source].Usage},
		}
		multiProof[source] = ztapiYunxinImageMultiRefProbe20261211{
			ID: identity.id, Model: types.ZTAPIYunxinImagePhysicalModel20261211(source), Alias: identity.public,
			At: at, Latency: 1000, RequestID: "req_multiref_fixture", InputCount: 3, Usage: []byte(ztapiMixedEditUsageFixture),
		}
	}
	ctx := context.Background()
	ok := func(*gorm.DB) error { return nil }
	_, err := applyZTAPIYunxinImageTransaction20261211(ctx, 1, legacyProof, now, false, ok)
	require.NoError(t, err)
	_, err = applyZTAPIYunxinImageMultiRefTransaction20261211(ctx, 1, multiProof, now, false, ok, ok)
	require.ErrorContains(t, err, "fulltiers_baseline")
	_, err = applyZTAPIYunxinImageFullTierTransaction20261211(ctx, 1, tierProof, now, false, ok, ok)
	require.NoError(t, err)

	var oldSnapshots []ZTAPIModelPublicationSnapshot
	var oldPrices []ZTAPIModelPriceSource
	var oldConfigs []ZTAPIModelConfig
	require.NoError(t, db.Order("id").Find(&oldSnapshots).Error)
	require.NoError(t, db.Order("id").Find(&oldPrices).Error)
	require.NoError(t, db.Order("id").Find(&oldConfigs).Error)
	count := func(row any) int64 {
		var result int64
		require.NoError(t, db.Model(row).Count(&result).Error)
		return result
	}
	oldVerificationCount, oldAuditCount := count(&ZTAPIModelVerification{}), count(&ZTAPIAuditEvent{})
	check := func(tx *gorm.DB) error {
		active, err := loadZTAPIActivePublications(tx)
		require.NoError(t, err)
		projected := buildZTAPIPublicCatalog(active)
		require.Len(t, projected, 36)
		matches := 0
		for _, item := range projected {
			if !IsZTAPIWorkbenchNativeImage(item.ModelName) {
				continue
			}
			matches++
			require.NotNil(t, item.SupportedOptions)
			require.NotNil(t, item.ImageCapabilities)
			require.True(t, item.ImageCapabilities.SupportsEdits)
			require.Equal(t, 10, item.ImageCapabilities.MaxInputFiles)
			require.Equal(t, 1, item.ImageCapabilities.MaxCount)
			want := &ZTAPIPublicImageEditInput{
				MaxFiles: 10, MaxBytes: 20 << 20, MaxTotalBytes: 100 << 20,
				MimeTypes: []string{"image/jpeg", "image/png", "image/webp"},
			}
			require.Equal(t, want, item.SupportedOptions.EditInput)
			require.Equal(t, want, item.ImageCapabilities.EditInput)
			// Workbench returns the catalog item; /api/user/models adds connectivity.
			for _, dto := range []any{item, ZTAPIConnectivityCatalogItem{
				ZTAPIPublicCatalogItem: item, ZTAPIConnectivity: ZTAPIConnectivity{ConnectivityStatus: "gray"},
			}} {
				raw, err := json.Marshal(dto)
				require.NoError(t, err)
				var projected struct {
					SupportedOptions  ZTAPIPublicSupportedOptions  `json:"supported_options"`
					ImageCapabilities ZTAPIPublicImageCapabilities `json:"image_capabilities"`
				}
				require.NoError(t, json.Unmarshal(raw, &projected))
				require.Equal(t, want, projected.SupportedOptions.EditInput)
				require.Equal(t, want, projected.ImageCapabilities.EditInput)
			}
		}
		require.Equal(t, 3, matches)
		return nil
	}
	_, err = applyZTAPIYunxinImageMultiRefTransaction20261211(ctx, 1, multiProof, now, true, ok, check)
	require.NoError(t, err)
	denied := errors.New("test denied staging")
	_, err = applyZTAPIYunxinImageMultiRefTransaction20261211(ctx, 1, multiProof, now, false, ok, func(*gorm.DB) error { return denied })
	require.ErrorIs(t, err, denied)
	require.EqualValues(t, len(oldSnapshots), count(&ZTAPIModelPublicationSnapshot{}))
	require.Equal(t, oldVerificationCount, count(&ZTAPIModelVerification{}))
	require.Equal(t, oldAuditCount, count(&ZTAPIAuditEvent{}))
	var configs []ZTAPIModelConfig
	require.NoError(t, db.Order("id").Find(&configs).Error)
	require.Equal(t, oldConfigs, configs)

	result, err := applyZTAPIYunxinImageMultiRefTransaction20261211(ctx, 1, multiProof, now, false, ok, check)
	require.NoError(t, err)
	require.Equal(t, 36, result.Before)
	require.Equal(t, 36, result.After)
	require.Len(t, result.Models, 3)
	require.Equal(t, oldVerificationCount+3, count(&ZTAPIModelVerification{}))
	require.Equal(t, oldAuditCount+3, count(&ZTAPIAuditEvent{}))
	var allSnapshots []ZTAPIModelPublicationSnapshot
	var allPrices []ZTAPIModelPriceSource
	require.NoError(t, db.Order("id").Find(&allSnapshots).Error)
	require.NoError(t, db.Order("id").Find(&allPrices).Error)
	require.Len(t, allSnapshots, len(oldSnapshots)+3)
	require.Equal(t, oldSnapshots, allSnapshots[:len(oldSnapshots)])
	require.Equal(t, oldPrices, allPrices)
	for _, item := range result.Models {
		require.Equal(t, item.OldVersion+1, item.NewVersion)
		var config ZTAPIModelConfig
		require.NoError(t, db.First(&config, item.ConfigID).Error)
		require.Equal(t, item.NewSnapshotID, config.PublicationSnapshotID)
		require.Equal(t, item.NewVersion, config.Version)
		var old, next ZTAPIModelPublicationSnapshot
		require.NoError(t, db.First(&old, item.OldSnapshotID).Error)
		require.NoError(t, db.First(&next, item.NewSnapshotID).Error)
		require.Equal(t, old.PriceSourceID, item.PriceSourceID)
		require.NotEqual(t, old.VerificationIDs, next.VerificationIDs)
		old.ID, old.ModelVersion, old.CreatedAt = next.ID, next.ModelVersion, next.CreatedAt
		old.VerificationIDs, old.ImageProtocolContractJSON = next.VerificationIDs, next.ImageProtocolContractJSON
		require.Equal(t, old, next)
	}
	_, err = applyZTAPIYunxinImageMultiRefTransaction20261211(ctx, 1, multiProof, now, false, ok, ok)
	require.ErrorContains(t, err, "fulltiers_baseline")
	require.EqualValues(t, len(oldSnapshots)+3, count(&ZTAPIModelPublicationSnapshot{}))
}
