package model

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupZTAPIStabilityCleanup20261211(t *testing.T) (*gorm.DB, map[string]ZTAPIModelPublicationSnapshot, int64) {
	t.Helper()
	db := setupZTAPIPublicationGateFixture(t).db
	type publication struct {
		name, alias, provider string
		price                 ZTAPIModelPriceSource
		routes                []int
	}
	var publications []publication
	for _, name := range []string{"claude-opus-4-6", "claude-opus-4-7", "claude-opus-4-8", "claude-sonnet-4-6", "claude-sonnet-5"} {
		quote, err := ztapiXcloudQuote20261114(name)
		require.NoError(t, err)
		price, err := buildZTAPIXcloudSource20261114(name, 1)
		require.NoError(t, err)
		publications = append(publications, publication{name, quote.public, quote.family, price, []int{2, 4}})
	}
	for _, name := range []string{"claude-fable-5-1", "claude-haiku-5-5", "gpt-6.2-astra", "gpt-6.2-sol", "gpt-6.1-terra"} {
		spec := ztapiYunxinBTierSpecs20261210[name]
		price, err := BuildZTAPIYunxinBTierPriceSource20261210(name, spec.expectedConfigID, 1)
		require.NoError(t, err)
		publications = append(publications, publication{name, spec.publicName, spec.providerFamily, price, []int{2}})
	}
	for len(publications) < 33 {
		id := 1000 + len(publications)
		name := fmt.Sprintf("fixture-model-%d", id)
		price := validZTAPIPriceSourceForTest()
		price.ModelConfigID, price.SourceModel = id, name
		publications = append(publications, publication{name, "zt-" + name, ZTAPIProviderDeepSeek, price, []int{2}})
	}
	var all []string
	mapping := map[string]string{}
	for _, p := range publications {
		all = append(all, p.name)
		if spec, ok := ztapiYunxinBTierSpecs20261210[p.name]; ok {
			mapping[p.name] = spec.upstreamModel
		}
	}
	backup, xcloud := "https://ai.yunxinapi.com/hub", "https://www.xcloudtoken.com"
	backupPriority, xcloudPriority := int64(20), int64(30)
	encodedMapping, err := common.Marshal(mapping)
	require.NoError(t, err)
	rawMapping := string(encodedMapping)
	channels := []Channel{{Id: 2, BaseURL: &backup, Models: strings.Join(all, ","), ModelMapping: &rawMapping, Priority: &backupPriority}}
	for _, item := range ztapiStabilityCleanupTargets20261211 {
		names := append(append([]string{}, item.keep...), item.remove...)
		if item.disable {
			names = []string{"isolated-retired-fixture"}
		}
		channels = append(channels, Channel{Id: item.id, BaseURL: &xcloud, Models: strings.Join(names, ","), Priority: &xcloudPriority})
	}
	for _, ch := range channels {
		ch.Name, ch.Key, ch.Type, ch.Status, ch.Group, ch.ZTAPIManaged = "fixture", "fixture-key", constant.ChannelTypeOpenAI, common.ChannelStatusEnabled, "default", true
		require.NoError(t, db.Create(&ch).Error)
		require.NoError(t, ch.AddAbilities(db))
	}
	before := make(map[string]ZTAPIModelPublicationSnapshot, len(publications))
	var reused int64
	for _, p := range publications {
		config := ZTAPIModelConfig{ID: p.price.ModelConfigID, SourceModel: p.name, PublicName: &p.alias, Protocol: ZTAPIProtocolOpenAICompatible,
			ProviderFamily: p.provider, Family: ztapiLegacyFamilyForProvider(p.provider), EnabledGroups: `["default"]`, Version: 1}
		preview, err := BuildZTAPIModelPricePreview(&p.price)
		require.NoError(t, err, p.name)
		require.NoError(t, applyZTAPICommercialPreview(&config, preview), p.name)
		_, err = applyZTAPIDefaultPricingRatios(&config)
		require.NoError(t, err, p.name)
		require.NoError(t, db.Create(&config).Error)
		p.price.Version = 1
		require.NoError(t, db.Create(&p.price).Error)
		snapshot, err := createZTAPIModelPublicationSnapshotTx(db, &config, 1, ztapiPublicationEvidence{PriceSourceID: p.price.ID, AllowedChannelIDs: p.routes})
		require.NoError(t, err, p.name)
		require.NoError(t, db.Model(&config).Updates(map[string]any{"published": true, "publication_snapshot_id": snapshot.ID}).Error)
		before[p.name] = *snapshot
		if p.name == "claude-fable-5-1" {
			alt, err := BuildZTAPIXcloudPriceSource20261128(config, "claude-max", 1, "")
			require.NoError(t, err)
			alt.Version, alt.CreatedAt = 2, common.GetTimestamp()
			require.NoError(t, db.Create(&alt).Error)
			reused = alt.ID
		}
	}
	active, err := loadZTAPIActivePublications(db)
	require.NoError(t, err)
	require.Len(t, active, len(before), "fixture must satisfy normal catalog projection")
	return db, before, reused
}

func TestZTAPIStability20261211CleanupAtomicAttestationAndAlternatePrices(t *testing.T) {
	db, before, reused := setupZTAPIStabilityCleanup20261211(t)
	var beforeSources, beforeAudits int64
	require.NoError(t, db.Model(&ZTAPIModelPriceSource{}).Count(&beforeSources).Error)
	require.NoError(t, db.Model(&ZTAPIAuditEvent{}).Count(&beforeAudits).Error)
	assertRolledBack := func() {
		t.Helper()
		for name, snapshot := range before {
			var config ZTAPIModelConfig
			require.NoError(t, db.First(&config, snapshot.ModelConfigID).Error, name)
			require.Equal(t, snapshot.ID, config.PublicationSnapshotID, name)
		}
		var sourceCount, snapshotCount, auditCount, enabled int64
		require.NoError(t, db.Model(&ZTAPIModelPriceSource{}).Count(&sourceCount).Error)
		require.NoError(t, db.Model(&ZTAPIModelPublicationSnapshot{}).Count(&snapshotCount).Error)
		require.NoError(t, db.Model(&ZTAPIAuditEvent{}).Count(&auditCount).Error)
		require.NoError(t, db.Model(&Ability{}).Where("channel_id IN ? AND enabled = ?", []int{5, 6}, true).Count(&enabled).Error)
		require.EqualValues(t, 2, enabled)
		require.Equal(t, beforeSources, sourceCount)
		require.EqualValues(t, 33, snapshotCount)
		require.Equal(t, beforeAudits, auditCount)
	}
	calls := 0
	check := func(tx *gorm.DB) error {
		calls++
		proofs, err := BuildZTAPIStabilityPriceGateItems20261211(tx)
		require.NoError(t, err)
		proofInput := ZTAPIReferralPriceGateInput{CatalogComplete: true, CatalogEvidence: "fixture route and quote proof"}
		for name, approved := range ztapiStabilityClaudeRoutes20261211 {
			old := before[name]
			var config ZTAPIModelConfig
			var next ZTAPIModelPublicationSnapshot
			require.NoError(t, tx.First(&config, old.ModelConfigID).Error)
			require.NoError(t, tx.First(&next, config.PublicationSnapshotID).Error)
			require.Equal(t, old.PriceSourceID, next.PriceSourceID)
			require.Equal(t, old.TokenPriceRulesJSON, next.TokenPriceRulesJSON)
			require.JSONEq(t, `[4,2]`, next.AllowedChannelIDs)
			require.Positive(t, next.XcloudCostSourceID)
			if name == "claude-fable-5-1" {
				require.Equal(t, reused, next.XcloudCostSourceID)
			}
			var selected ZTAPIModelPriceSource
			require.NoError(t, ztapiStabilityRetailSourceQuery20261211(tx, &config).First(&selected).Error)
			require.Equal(t, old.PriceSourceID, selected.ID)
			var audit ZTAPIAuditEvent
			require.NoError(t, tx.Where("model_config_id = ? AND action = ?", config.ID, "model.stability_claude_dual_route_20261211").Take(&audit).Error)
			require.Contains(t, audit.Payload, approved.xcloudRequestID)
			require.Contains(t, audit.Payload, approved.yunxinRequestID)
			_, dimensions, cash, err := ztapiXcloudSourceQuotes20261128(name, "claude-max")
			require.NoError(t, err)
			require.Len(t, dimensions, 5)
			for _, channel := range []int{2, 4} {
				for _, dim := range dimensions {
					key := fmt.Sprintf("%s/%s/channel:%d/tier:1/%s", name, next.Protocol, channel, dim)
					proof, ok := proofs[key]
					require.True(t, ok, key)
					if channel == 4 {
						require.Equal(t, cash[dim].String(), proof.SupplierCostUpperBound)
						require.Contains(t, proof.Evidence, approved.xcloudRequestID)
						require.Contains(t, proof.Evidence, approved.yunxinRequestID)
					}
					proofInput.RequiredKeys = append(proofInput.RequiredKeys, key)
					proofInput.Items = append(proofInput.Items, proof)
				}
			}
		}
		gate, err := EvaluateZTAPIReferralPriceGate(proofInput)
		require.NoError(t, err)
		require.True(t, gate.Allowed, "%+v", gate.BlockedReasons)
		var retired int64
		require.NoError(t, tx.Model(&Channel{}).Where("id IN ? AND status = ?", []int{5, 6}, common.ChannelStatusManuallyDisabled).Count(&retired).Error)
		require.EqualValues(t, 2, retired)
		return nil
	}
	result, err := ApplyZTAPIStabilityChannelCleanup20261211(context.Background(), 1, true, check)
	require.NoError(t, err)
	require.False(t, result.Applied)
	require.Equal(t, 33, result.Published)
	require.Len(t, result.ChangedChannels, 5)
	require.Len(t, result.ChangedModels, 7)
	assertRolledBack()
	require.NoError(t, db.Model(&Channel{}).Where("id = ?", 2).Update("priority", 30).Error)
	_, err = ApplyZTAPIStabilityChannelCleanup20261211(context.Background(), 1, false, func(*gorm.DB) error {
		t.Fatal("attestation must not run for an invalid route")
		return nil
	})
	require.ErrorContains(t, err, "lower priority")
	assertRolledBack()
	require.NoError(t, db.Model(&Channel{}).Where("id = ?", 2).Update("priority", 20).Error)

	failure := errors.New("fixture rejected attestation")
	_, err = ApplyZTAPIStabilityChannelCleanup20261211(context.Background(), 1, false, func(tx *gorm.DB) error {
		require.NoError(t, check(tx))
		return failure
	})
	require.ErrorIs(t, err, failure)
	assertRolledBack()

	result, err = ApplyZTAPIStabilityChannelCleanup20261211(context.Background(), 1, false, check)
	require.NoError(t, err)
	require.True(t, result.Applied)
	require.Equal(t, 3, calls)
	var afterSources int64
	require.NoError(t, db.Model(&ZTAPIModelPriceSource{}).Count(&afterSources).Error)
	require.Equal(t, beforeSources+1, afterSources)
	result, err = ApplyZTAPIStabilityChannelCleanup20261211(context.Background(), 1, true, check)
	require.NoError(t, err)
	require.Empty(t, result.ChangedChannels)
	require.Empty(t, result.ChangedModels)
	_, err = ApplyZTAPIStabilityChannelCleanup20261211(context.Background(), 1, false, nil)
	require.ErrorContains(t, err, "attestation check")
}
