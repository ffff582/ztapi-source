package model

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/types"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestZTAPIYunxinImageFullTiersPinnedEvidence(t *testing.T) {
	now := time.Date(2026, 12, 11, 13, 0, 0, 0, time.UTC)
	_, err := verifyZTAPIYunxinImageFullTierEvidence20261211([]byte("{}"), now)
	require.Error(t, err)
	path := os.Getenv("ZTAPI_TEST_YUNXIN_IMAGE_FULLTIERS_EVIDENCE")
	if path == "" {
		return
	}
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	proof, err := verifyZTAPIYunxinImageFullTierEvidence20261211(raw, now)
	require.NoError(t, err)
	require.Len(t, proof, 3)
	_, err = verifyZTAPIYunxinImageFullTierEvidence20261211(append(raw, ' '), now)
	require.Error(t, err)
	_, err = verifyZTAPIYunxinImageFullTierEvidence20261211(raw, now.Add(-time.Hour))
	require.Error(t, err)
	_, err = verifyZTAPIYunxinImageFullTierEvidence20261211(raw, now.Add(25*time.Hour))
	require.Error(t, err)
}

func TestZTAPIYunxinImageFullTiersTransaction(t *testing.T) {
	db, _, _ := setupZTAPIStabilityCleanup20261211(t)
	now := time.Now().UTC()
	launchProof := map[string]ztapiYunxinImageProbe20261211{}
	proof := map[string][]ztapiYunxinImageFullTierProbe20261211{}
	for source, identity := range ztapiYunxinImageIdentities20261211 {
		config := ZTAPIModelConfig{ID: identity.id, SourceModel: source, PublicName: &identity.public, Protocol: ZTAPIProtocolOpenAICompatible,
			ProviderFamily: ZTAPIProviderOpenAI, Family: ZTAPIModelFamilyOpenAI, EnabledGroups: `["default"]`, Version: 1}
		_, err := applyZTAPIDefaultPricingRatios(&config)
		require.NoError(t, err)
		require.NoError(t, db.Create(&config).Error)
		at := now.Add(-time.Minute)
		launchProof[source] = ztapiYunxinImageProbe20261211{At: at, Latency: 1000, RequestID: "req_launch_fixture",
			Usage: []byte(`{"input_tokens":23,"input_tokens_details":{"text_tokens":23,"image_tokens":0},"output_tokens":2058,"output_tokens_details":{"image_tokens":2058,"text_tokens":0},"total_tokens":2081}`)}
		proof[source] = []ztapiYunxinImageFullTierProbe20261211{
			{Op: "edit", At: at, Latency: 1000, RequestID: "req_fulltiers_edit_fixture", Size: "1024x1024", Quality: "low",
				Usage: []byte(`{"input_tokens":217,"input_tokens_details":{"text_tokens":23,"image_tokens":194},"output_tokens":2058,"output_tokens_details":{"image_tokens":2058,"text_tokens":0},"total_tokens":2275}`)},
			{Op: "generation", At: at, Latency: 1000, RequestID: "req_fulltiers_generation_fixture", Size: "1536x1024", Quality: "medium",
				Usage: launchProof[source].Usage},
		}
	}
	ctx := context.Background()
	_, err := applyZTAPIYunxinImageTransaction20261211(ctx, 1, launchProof, now, false, func(*gorm.DB) error { return nil })
	require.NoError(t, err)

	var oldSnapshots []ZTAPIModelPublicationSnapshot
	var oldVerifications []ZTAPIModelVerification
	var oldPrices []ZTAPIModelPriceSource
	var oldConfigs []ZTAPIModelConfig
	require.NoError(t, db.Order("id").Find(&oldSnapshots).Error)
	require.NoError(t, db.Order("id").Find(&oldVerifications).Error)
	require.NoError(t, db.Order("id").Find(&oldPrices).Error)
	require.NoError(t, db.Order("id").Find(&oldConfigs).Error)

	type quotedMember struct {
		configID           int
		publicName, source string
	}
	membership := func(items []ZTAPIRuntimePublication) []quotedMember {
		members := make([]quotedMember, 0, len(items))
		for _, item := range items {
			members = append(members, quotedMember{item.ModelConfigID, item.PublicName, item.SourceModel})
		}
		return members
	}
	beforeQuoted, err := loadZTAPIQuotedPublications(db)
	require.NoError(t, err)
	baselineMembership := membership(beforeQuoted)

	check := func(tx *gorm.DB) error {
		active, err := loadZTAPIActivePublications(tx)
		require.NoError(t, err)
		require.Len(t, buildZTAPIPublicCatalog(active), 36)
		items, err := loadZTAPIQuotedPublications(tx)
		require.NoError(t, err)
		require.ElementsMatch(t, baselineMembership, membership(items))
		matches := 0
		for _, item := range items {
			if IsZTAPIWorkbenchNativeImage(item.PublicName) {
				contract, _, err := types.BuildZTAPIYunxinImageFullTierProtocol20261211(item.SourceModel)
				require.NoError(t, err)
				require.NotNil(t, item.ImageProtocolContract)
				require.Equal(t, contract, *item.ImageProtocolContract)
				require.True(t, item.ImageProtocolContract.Capabilities.SupportsEdits)
				matches++
			}
		}
		require.Equal(t, 3, matches)
		projected := 0
		for _, model := range buildZTAPIPublicCatalog(items) {
			if !IsZTAPIWorkbenchNativeImage(model.ModelName) {
				continue
			}
			require.NotNil(t, model.SupportedOptions)
			require.True(t, model.SupportedOptions.SupportsEdits)
			require.Len(t, model.SupportedOptions.RenderOptions, 9)
			require.NotNil(t, model.ImageCapabilities)
			require.True(t, model.ImageCapabilities.SupportsEdits)
			require.Equal(t, 1, model.ImageCapabilities.MaxInputFiles)
			projected++
		}
		require.Equal(t, 3, projected)
		return nil
	}
	count := func(row any) int64 {
		var result int64
		require.NoError(t, db.Model(row).Count(&result).Error)
		return result
	}
	beforeAudits := count(&ZTAPIAuditEvent{})
	baseline := func(*gorm.DB) error { return nil }
	result, err := applyZTAPIYunxinImageFullTierTransaction20261211(ctx, 1, proof, now, true, baseline, check)
	require.NoError(t, err)
	require.Equal(t, 36, result.Before)
	require.Equal(t, 36, result.After)
	require.Len(t, result.Models, 3)
	require.EqualValues(t, len(oldSnapshots), count(&ZTAPIModelPublicationSnapshot{}))
	require.EqualValues(t, len(oldVerifications), count(&ZTAPIModelVerification{}))
	require.Equal(t, beforeAudits, count(&ZTAPIAuditEvent{}))
	gateFailure := errors.New("cost gate denied")
	_, err = applyZTAPIYunxinImageFullTierTransaction20261211(ctx, 1, proof, now, false, baseline, func(*gorm.DB) error { return gateFailure })
	require.ErrorIs(t, err, gateFailure)
	require.EqualValues(t, len(oldSnapshots), count(&ZTAPIModelPublicationSnapshot{}))
	var configs []ZTAPIModelConfig
	require.NoError(t, db.Order("id").Find(&configs).Error)
	require.Equal(t, oldConfigs, configs)

	result, err = applyZTAPIYunxinImageFullTierTransaction20261211(ctx, 1, proof, now, false, baseline, check)
	require.NoError(t, err)
	require.Len(t, result.Models, 3)
	var snapshots []ZTAPIModelPublicationSnapshot
	var verifications []ZTAPIModelVerification
	var prices []ZTAPIModelPriceSource
	require.NoError(t, db.Order("id").Find(&snapshots).Error)
	require.NoError(t, db.Order("id").Find(&verifications).Error)
	require.NoError(t, db.Order("id").Find(&prices).Error)
	require.Len(t, snapshots, len(oldSnapshots)+3)
	require.Equal(t, oldSnapshots, snapshots[:len(oldSnapshots)])
	require.Equal(t, oldVerifications, verifications[:len(oldVerifications)])
	require.Equal(t, oldPrices, prices)
	require.Equal(t, beforeAudits+3, count(&ZTAPIAuditEvent{}))
	for _, item := range result.Models {
		require.Equal(t, item.OldVersion+1, item.NewVersion)
		var config ZTAPIModelConfig
		require.NoError(t, db.First(&config, item.ConfigID).Error)
		require.Equal(t, item.NewSnapshotID, config.PublicationSnapshotID)
		require.Equal(t, item.NewVersion, config.Version)
		var before, after ZTAPIModelPublicationSnapshot
		require.NoError(t, db.First(&before, item.OldSnapshotID).Error)
		require.NoError(t, db.First(&after, item.NewSnapshotID).Error)
		_, contract, err := types.BuildZTAPIYunxinImageFullTierProtocol20261211(config.SourceModel)
		require.NoError(t, err)
		require.Equal(t, contract, after.ImageProtocolContractJSON)
		require.NotEqual(t, before.VerificationIDs, after.VerificationIDs)
		require.Equal(t, before.PriceSourceID, after.PriceSourceID)
		before.ID, before.ModelVersion, before.ImageProtocolContractJSON = after.ID, after.ModelVersion, after.ImageProtocolContractJSON
		before.VerificationIDs, before.CreatedAt = after.VerificationIDs, after.CreatedAt
		require.Equal(t, before, after)
	}
	_, err = applyZTAPIYunxinImageFullTierTransaction20261211(ctx, 1, proof, now, false, baseline, check)
	require.Error(t, err)
	require.EqualValues(t, len(oldSnapshots)+3, count(&ZTAPIModelPublicationSnapshot{}))
}
